// Chaos, an agent that the owner added (contracts/agents.md §3.12, agent-profiles.md §3), with the fake ACP agent as
// OpenCode. Its own files cannot carry a conversation: after a power cut a new agent goes on with the conversation as
// text (agent-profiles.md §6.4), no message runs twice, and the next one finds an agent that knows what was said.
//
// - O1 The server loses power in the middle of a reply.
// - O2 The computer's network goes in the middle of a move to the server, and comes back.
// - O3 Another agent and another machine at once, on a slow line: the new agent starts on the last one's files.
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { conversation, idle, OTHER, OtherAgent, ownersMessages, sessionOf } from "../src/other-agent.ts";
import { harnessEnv } from "../src/paths.ts";
import { agentText, CONFLICT_COPY, eventsOf } from "../src/scenario.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { useNetworkRig } from "./lib/network-stack.ts";
import { groupsOf, signalGroups } from "./lib/power-faults.ts";
import { EXPIRY_MS, machineUp, makeWorld, turnStarted, type World } from "./lib/power-world.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

if (gate.binaries === null) {
  it.skip(`an added agent under faults waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("an added agent under faults", () => {
  const rig = useNetworkRig(env, gate.binaries!);
  let made: { w: World; other: OtherAgent } | null = null;

  const ready = async (): Promise<{ w: World; other: OtherAgent }> => {
    if (made === null) {
      const w = await makeWorld(rig().stack);
      const other = new OtherAgent(w.s);
      await machineUp(w);
      await other.add(w.laptopId, w.machineId);
      made = { w, other };
    }
    await machineUp(made.w);
    return made;
  };

  /** The owner's next message is answered, by an agent that knows what was said before it. */
  const goesOn = async (w: World, other: OtherAgent, sid: string, home: string, words: string, knows: string): Promise<void> => {
    await w.phone.prompt(sid, `fake:echo ${words}`);
    await waitFor(`the answer "${words}"`, async () => agentText(await w.phone.allEvents(sid)).includes(words) || undefined, { timeoutMs: EXPIRY_MS });
    expect(other.chatWith(home, words).join("\n")).toContain(knows);
  };

  it("O1 the server loses power in a reply: an agent goes on once, no work is done twice, and the next message finds all that was said", async () => {
    const { w, other } = await ready();
    const sid = await sessionOf(w.s, OTHER, w.machineId, "fake:echo said before the power cut");
    const cut = (await w.phone.prompt(sid, `${other.work("cut-by-power", 200, 200)}\nfake:echo never said`)).prompt.promptId;
    await w.phone.prompt(sid, "fake:echo it waited");
    await waitFor("the reply works on the server", async () => (other.workedAlone().some((r) => r.label === "cut-by-power" && r.what === "wrote") && turnStarted(await w.phone.allEvents(sid), cut) !== undefined) || undefined, { timeoutMs: 60_000 });
    const server = w.provider.current!;
    signalGroups(groupsOf(server.pid as number), "SIGKILL");
    await server.wait();

    await machineUp(w);
    await waitFor("the waiting message is answered", async () => agentText(await w.phone.allEvents(sid)).includes("it waited") || undefined, { timeoutMs: EXPIRY_MS });
    await idle(w.s, sid, w.machineId, EXPIRY_MS);
    const events = await w.phone.allEvents(sid);
    const turn = turnStarted(events, cut)!;
    expect(eventsOf(events, "turn.ended").filter((e) => e.data.turnId === turn.data.turnId).map((e) => e.data.stopReason), "the hub ended the reply of the dead machine, once").toEqual(["lease_lost"]);
    expect(eventsOf(events, "turn.started").filter((e) => e.data.source === "continuation"), "the cut reply goes on once").toHaveLength(1);
    expect(await ownersMessages(w.s, sid), "each message once").toEqual(["said before the power cut", "never said", "it waited"].map((t) => `${OTHER}: fake:echo ${t}`));
    expect(other.workedAlone().filter((r) => r.label === "cut-by-power"), "its work was done once").toHaveLength(1);
    expect(agentText(events)).not.toContain("never said");
    await goesOn(w, other, sid, w.runner.home, "after the cut", "said before the power cut");
  }, 600_000);

  it("O2 the network goes in the middle of a move: the session is on one machine, and each message runs once", async () => {
    const { w, other } = await ready();
    const { laptopProxy } = rig();
    const sid = await sessionOf(w.s, OTHER, w.laptopId, "fake:echo said on the computer");
    // The reply runs when the owner picks the server. A basic agent moves between two replies, and the network goes as this one ends.
    await w.phone.prompt(sid, `${other.work("last-on-the-computer", 5, 200)}\nfake:echo the computer's last words`);
    await waitFor("the reply works on the computer", () => other.workedAlone().some((r) => r.label === "last-on-the-computer") || undefined, { timeoutMs: 60_000, intervalMs: 50 });
    expect((await w.phone.runOn(sid, w.machineId, "turn_end")).status).toBe(202);
    await w.phone.prompt(sid, `${other.work("first-on-the-server", 2, 100)}\nfake:echo the server's first words`);
    await waitFor("the reply to end", () => other.workedAlone().some((r) => r.label === "last-on-the-computer" && r.what === "done") || undefined, { timeoutMs: 60_000, intervalMs: 5 });
    laptopProxy.partition();
    await sleep(5_000);
    laptopProxy.heal();

    await idle(w.s, sid, w.machineId, EXPIRY_MS);
    expect(await ownersMessages(w.s, sid), "each message once").toEqual(["said on the computer", "the computer's last words", "the server's first words"].map((t) => `${OTHER}: fake:echo ${t}`));
    expect(other.workedAlone().filter((r) => r.label.includes("-on-the-")).map((r) => `${r.label} ${r.what}`), "never on two machines").toEqual(["last-on-the-computer done", "first-on-the-server done"]);
    await goesOn(w, other, sid, w.runner.home, "after the network came back", "the computer's last words");
  }, 600_000);

  it("O3 another agent on another machine, on a slow line: it changes the file that Claude wrote last, and no second copy of it is made", async () => {
    const { w } = await ready();
    const { laptopProxy } = rig();
    const file = (root: string): string => join(root, "both", "data.txt");
    const sid = await sessionOf(w.s, "claude", w.machineId, "fake:run mkdir -p both; printf the-old-text > both/data.txt\nfake:echo the old text");
    await waitFor("the old text on the computer", () => existsSync(file(w.laptop.spacePath)) || undefined, { timeoutMs: 60_000 });
    laptopProxy.setFlow("both", { mode: "slow", bytesPerSecond: 3_000_000 });
    let next: string;
    try {
      // The last work of the reply: 20 MB, some seconds on this line.
      await w.phone.prompt(sid, "fake:run yes claude-wrote-this-line | head -c 20000000 > both/new.txt; mv both/new.txt both/data.txt\nfake:echo the new text");
      await waitFor("the reply runs", async () => (await w.phone.session(sid)).state === "running" || undefined, { timeoutMs: 20_000, intervalMs: 20 });
      await w.phone.runOn(sid, w.laptopId, "turn_end", [200, 202, 409]);
      await w.phone.changeAgent(sid, OTHER, { when: "turn_end", prompt: "fake:write both/data.txt after-claude\nfake:echo the next agent" });
      next = await waitFor("the other agent answers", async (seen) => {
        const ss = await w.phone.session(sid);
        seen.value = ss.agentChange;
        if (ss.agentChange?.state === "failed") throw new Error(`the change failed: ${JSON.stringify(ss.agentChange)}`);
        return ss.continuedBy;
      }, { timeoutMs: EXPIRY_MS });
    } finally {
      laptopProxy.setFlow("both", { mode: "pass" });
    }
    await idle(w.s, next, w.laptopId, EXPIRY_MS);
    expect((await conversation(w.s, sid)).map((x) => x.agent)).toEqual(["claude", OTHER]);
    for (const root of [w.laptop.spacePath, w.machineRoot]) {
      await waitFor(`the next agent's text in ${root}`, () => readFileSync(file(root), "utf8").startsWith("after-claude") || undefined, { timeoutMs: 60_000 });
    }
    await sleep(5_000); // a copy would come with the next look at the folder
    for (const root of [w.laptop.spacePath, w.machineRoot]) {
      expect(readFileSync(file(root)).length, "Claude's text is over").toBeLessThan(100);
      expect(readdirSync(join(root, "both")).filter((f) => CONFLICT_COPY.test(f))).toEqual([]);
    }
  }, 600_000);
});
