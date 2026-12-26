// Another agent goes on with a conversation (contracts/handoff.md §13), through the real router and daemon with the fake
// ACP agent as Claude and as OpenCode: from Claude to OpenCode and back with a message in the queue, a change that fails
// because nobody is signed in, one that the owner takes back, and the hub killed in each step of a change. Two things
// hold every time: two agents never work in the folder at the same time, and each message of the owner runs once.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { conversation, idle, OTHER, OtherAgent, ownersMessages, sessionOf, startMachine } from "../src/other-agent.ts";
import { harnessEnv } from "../src/paths.ts";
import type { SessionSummary } from "../src/phone.ts";
import { agentText, findTranscript, step } from "../src/scenario.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const CHANGE_MS = 90_000;
/** A step whose answer was lost with the hub is over at the latest after the time that a change has. */
const AFTER_A_KILL_MS = DEFAULTS.agentChangeTimeoutMs + CHANGE_MS;

if (gate.binaries === null) {
  it.skip(`a change of the agent waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("another agent goes on", () => {
  let other: OtherAgent;
  const stack = useStack(async () => {
    const s = await startStack({ env, binaries: gate.binaries });
    try {
      other = new OtherAgent(s);
      await other.add(s.boot.laptop.device.deviceId);
    } catch (err) {
      s.markFailed();
      await s.stop();
      throw err;
    }
    return s;
  });
  const laptopId = (s: Stack): string => s.boot.laptop.device.deviceId;

  const session = (s: Stack, id: string, what: string, is: (ss: SessionSummary) => boolean, timeoutMs = CHANGE_MS): Promise<SessionSummary> =>
    waitFor(`session ${id} ${what}`, async (seen) => {
      const ss = await s.phone.session(id);
      seen.value = ss;
      return is(ss) ? ss : undefined;
    }, { timeoutMs, intervalMs: 50 });

  /** The session that goes on after `id`, once its agent has answered and rests. */
  async function goneOn(s: Stack, id: string, timeoutMs = CHANGE_MS): Promise<string> {
    const next = (await session(s, id, "goes on in another one", (ss) => {
      if (ss.agentChange?.state === "failed") throw new Error(`the change failed: ${JSON.stringify(ss.agentChange)}`);
      return ss.continuedBy !== undefined;
    }, timeoutMs)).continuedBy!;
    await idle(s, next, laptopId(s), timeoutMs);
    return next;
  }

  it("goes from Claude to OpenCode and back with a message in the queue, and each knows what was said before", async () => {
    const s = stack();
    const { phone, laptop } = s;
    if (laptop === null) throw new Error("the stack has no computer");
    const claudes = await sessionOf(s, "claude", laptopId(s), "fake:echo first words");

    const others = await step("OpenCode waits for Claude's reply, and the queued message runs behind its own", "handoff.md §13 steps 1 to 5", async () => {
      await phone.prompt(claudes, `${other.work("claude-works", 10, 300)}\nfake:echo second words`);
      await session(s, claudes, "works", (ss) => ss.state === "running");
      await phone.prompt(claudes, `${other.work("queued", 2, 100)}\nfake:echo queued words`);
      const key = `the-same-tap-${Date.now()}`;
      const change = { when: "turn_end" as const, prompt: `${other.work("opencode-works", 2, 100)}\nfake:echo third words`, key };
      const res = await phone.changeAgent(claudes, OTHER, change);
      expect([res.status, res.body.session?.agentChange]).toMatchObject([202, { agent: OTHER, state: "waiting" }]);
      await phone.changeAgent(claudes, OTHER, change); // the tap comes twice, as after a lost answer
      const next = await goneOn(s, claudes);
      expect(await ownersMessages(s, next)).toEqual(["claude: fake:echo first words", "claude: fake:echo second words", `${OTHER}: fake:echo third words`, `${OTHER}: fake:echo queued words`]);
      expect(other.workedAlone().map((r) => `${r.label} ${r.what}`)).toEqual(["claude-works done", "opencode-works done", "queued done"]);
      const given = other.chatWith(laptop.home, "third words").filter((said) => said.startsWith("user: "));
      expect(given[0], "the whole conversation stands before its first message").toContain("second words");
      expect(given.slice(1).join("\n"), "and only once").not.toContain("second words");
      const shown = JSON.stringify((await phone.allEvents(next)).filter((e) => JSON.stringify(e.data).includes("user_message_chunk")));
      expect(shown, "the handover is not the owner's words").not.toContain("first words");
      return next;
    });

    await step("the earlier session takes nothing more, and names the one that does", "409 invalid_state not_current (files-api.md §10.10)", async () => {
      const refused = await phone.web<{ error: { code: string; details?: Record<string, unknown> } }>("POST", `/v1/sessions/${claudes}/prompt`, { idempotencyKey: `too-late-${Date.now()}`, content: [{ type: "text", text: "fake:echo lost" }] }, [409]);
      expect([refused.status, refused.body.error.code, refused.body.error.details]).toMatchObject([409, "invalid_state", { state: "not_current", sessionId: others }]);
    });

    await step("Claude goes on again, and knows both parts", "a change back is a change like any other (D-739)", async () => {
      expect((await phone.changeAgent(others, "claude", { prompt: "fake:echo fourth words" })).status).toBe(202);
      const back = await goneOn(s, others);
      expect((await conversation(s, back)).map((x) => x.agent)).toEqual(["claude", OTHER, "claude"]);
      const transcript = readFileSync(findTranscript(laptop.claudeConfigDir, back)!, "utf8");
      for (const words of ["first words", "second words", "third words", "queued words"]) expect(transcript, `Claude knows of the ${words}`).toContain(words);
      expect((await ownersMessages(s, back)).at(-1)).toBe("claude: fake:echo fourth words");
      expect(await ownersMessages(s, back)).toHaveLength(5);
      expect((await phone.session(back)).title ?? "", "the conversation is not named after the handover").not.toMatch(/handover/i);
    });
  }, 300_000);

  it("gives the session back as it was when nobody is signed in, and goes on after the sign-in", async () => {
    const s = stack();
    const { phone } = s;
    const sid = await sessionOf(s, "claude", laptopId(s), "fake:echo kept words");
    other.does("signed-out");
    try {
      await step("the change fails, and Claude answers the next messages in their order", "handoff.md §13 step 6", async () => {
        const res = await phone.changeAgent(sid, OTHER, { prompt: "fake:echo words that wait" }, [409]);
        if (res.status === 409) expect(res.body.error?.code).toBe("agent_not_signed_in"); // the device has noticed already
        else {
          await phone.prompt(sid, "fake:echo sent during the change");
          const failed = await session(s, sid, "says that the change failed", (ss) => ss.agentChange?.state === "failed");
          expect(failed.agentChange?.error?.code).toBe("agent_not_signed_in");
        }
        await phone.prompt(sid, "fake:echo sent after it");
        await waitFor("Claude's answer", async () => agentText(await phone.allEvents(sid)).includes("sent after it") || undefined, { timeoutMs: CHANGE_MS });
        const after = await idle(s, sid, laptopId(s));
        expect([after.agent, after.continuedBy]).toEqual(["claude", undefined]);
        const during = res.status === 202 ? ["claude: fake:echo sent during the change"] : [];
        expect(await ownersMessages(s, sid)).toEqual(["claude: fake:echo kept words", ...during, "claude: fake:echo sent after it"]);
      });
    } finally {
      other.does("works");
    }
    await step("once somebody is signed in the same change works", "the agent's state on the device (agents.md §3.12)", async () => {
      await other.on(laptopId(s), (a) => a.state === "ready");
      expect((await phone.changeAgent(sid, OTHER, { prompt: "fake:echo at last" })).status).toBe(202);
      const next = await goneOn(s, sid);
      expect((await ownersMessages(s, next)).at(-1)).toBe(`${OTHER}: fake:echo at last`);
    });
  }, 300_000);

  it("gives the session back when the owner cancels a change to an agent that never answers", async () => {
    const s = stack();
    const { phone } = s;
    const sid = await sessionOf(s, "claude", laptopId(s), "fake:echo before the change");
    other.does("mute");
    try {
      expect((await phone.changeAgent(sid, OTHER, { prompt: "fake:echo never answered" })).status).toBe(202);
      await phone.prompt(sid, "fake:echo sent meanwhile");
      await session(s, sid, "starts the other agent", (ss) => ss.agentChange?.state === "starting");
      expect((await phone.cancelAgentChange(sid)).agentChange).toBeUndefined();
      await waitFor("Claude's answer", async () => agentText(await phone.allEvents(sid)).includes("sent meanwhile") || undefined, { timeoutMs: CHANGE_MS });
      await idle(s, sid, laptopId(s));
      expect((await conversation(s, sid)).map((x) => x.agent), "one session, and nothing left of the other").toEqual(["claude"]);
      expect(await ownersMessages(s, sid)).toEqual(["claude: fake:echo before the change", "claude: fake:echo sent meanwhile"]);
    } finally {
      other.does("works");
    }
  }, 300_000);

  it.each(["waiting", "starting", "answered"] as const)("goes on after the hub was killed while the change is %s", async (at) => {
    const s = stack();
    const { phone, laptop } = s;
    if (laptop === null) throw new Error("the stack has no computer");
    const before = other.workedAlone().length;
    const sid = await sessionOf(s, "claude", laptopId(s), `fake:echo begin ${at}`);
    other.does("slow"); // so that the step `starting` lasts
    try {
      await phone.prompt(sid, `${other.work(`claude-${at}`, 10, 300)}\nfake:echo claude ${at}`);
      await session(s, sid, "works", (ss) => ss.state === "running");
      await phone.prompt(sid, `${other.work(`queued-${at}`, 2, 100)}\nfake:echo queued ${at}`);
      expect((await phone.changeAgent(sid, OTHER, { prompt: `${other.work(`opencode-${at}`, 10, 300)}\nfake:echo opencode ${at}` })).status).toBe(202);
      await session(s, sid, `is at the step ${at}`, (ss) => (at === "answered" ? ss.continuedBy !== undefined : ss.agentChange?.state === at));
      await s.router.kill();
      // The other agent is there before the hub is back: the computer then tells of all its sessions and answers the request
      // in one moment (D-986).
      if (at === "starting") await new Promise((r) => setTimeout(r, 6_000));
      await s.router.start();
      await laptop.waitConnected();
      const next = await goneOn(s, sid, AFTER_A_KILL_MS);
      expect(await ownersMessages(s, next), "each message once, in its order").toEqual([
        `claude: fake:echo begin ${at}`, `claude: fake:echo claude ${at}`, `${OTHER}: fake:echo opencode ${at}`, `${OTHER}: fake:echo queued ${at}`,
      ]);
      expect((await conversation(s, next)).map((x) => x.agent), "one session goes on").toEqual(["claude", OTHER]);
      // Its message is there as its work begins.
      await waitFor("the end of the last work", async () => other.workedAlone().find((r) => r.label === `queued-${at}`)?.what === "done" || undefined, { timeoutMs: CHANGE_MS });
      expect(other.workedAlone().slice(before).map((r) => `${r.label} ${r.what}`), "one agent at a time").toEqual([`claude-${at} done`, `opencode-${at} done`, `queued-${at} done`]);
    } finally {
      other.does("works");
    }
  }, AFTER_A_KILL_MS + 180_000);

  it("goes to the server and back after a change, and its agent there knows both parts", async () => {
    const s = stack();
    const { phone, laptop, runner } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    const machineId = s.machine.device.deviceId;
    await startMachine(s);
    await other.on(machineId, (a) => a.state === "ready");
    const sid = await sessionOf(s, "claude", laptopId(s), "fake:echo said to Claude");
    expect((await phone.changeAgent(sid, OTHER, { prompt: "fake:echo said to the other" })).status).toBe(202);
    const next = await goneOn(s, sid);

    /** The session goes to a device, and its agent answers `words` there. */
    const goesOnAt = async (deviceId: string, words: string): Promise<void> => {
      expect((await phone.runOn(next, deviceId)).status).toBe(202);
      await idle(s, next, deviceId);
      await phone.prompt(next, `fake:echo ${words}`);
      await waitFor(`the answer "${words}"`, async () => agentText(await phone.allEvents(next)).includes(words) || undefined, { timeoutMs: CHANGE_MS });
      await idle(s, next, deviceId);
    };
    await step("the server's agent begins with the whole conversation", "agent-profiles.md §7: also what an earlier agent of it heard", async () => {
      await goesOnAt(machineId, "said on the server");
      const [given] = other.chatWith(runner.home, "said on the server");
      for (const words of ["said to Claude", "said to the other"]) expect(given, `it knows what was ${words}`).toContain(words);
    });
    await step("and back on the computer it knows what came since", "the handover both ways", async () => {
      await goesOnAt(laptopId(s), "said back home");
      const chat = other.chatWith(laptop.home, "said back home").join("\n");
      for (const words of ["said to Claude", "said to the other", "said on the server"]) expect(chat, `it knows what was ${words}`).toContain(words);
    });
    expect(await ownersMessages(s, next), "each message once").toEqual(["claude: fake:echo said to Claude", ...["said to the other", "said on the server", "said back home"].map((w) => `${OTHER}: fake:echo ${w}`)]);
  }, 420_000);
});
