// Chaos, an old terminal (contracts/state.md §13.4, D-600; modes.md §5.2, D-606): the owner leaves `claude` open in a
// terminal of his computer, goes on from the phone on another machine, comes back and does what people do with an old
// terminal. Whatever that is, the work of the other machine stays in the conversation, nobody is asked or warned, and a
// session that waits for the terminal waits quietly instead of going back and forth.
//
// The nine cases share one course: nine terminals are open when the lid closes, each session goes on elsewhere (eight on
// the machine, one on a second computer), and the lid opens again. Then each case runs beside the others:
//
// - typed after the pick, typed without a pick, typed after the second computer had it, only closed, nothing at all,
//   a line that Claude wrote by itself;
// - a cut reply, a message, and a reply that the hub knows a terminal for, each waiting for the terminal to close.
//
// Before D-600 the old copy went up as the newest version (1,862 bytes became 935), and before D-606 a waiting session
// was granted and given back about three times a second. Not covered: what the real Claude Code writes at its exit; the
// lines here are the ones that docs/research/claude-state.md §4 and §5.3 describe.
import { beforeAll, describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { agentText, eventsOf, findTranscript } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { HANDOFF_MS, laptopPresent, lidCloses, lidOpens, machineUp, makeWorld, storedConversation, summary, SYNC_MS, warnings, type World } from "./lib/power-world.ts";
import { lastContext } from "./lib/sessions-checks.ts";
import { Terminal } from "./lib/terminal.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** transcriptSyncDebounceMs and a few passes: by then a copy that is allowed to go up went up. */
const PASSES_MS = 12_000;
/** How long a session waits for an open terminal while its grants are counted, and how many it may take. */
const WATCH_MS = 20_000;
const GRANTS = 4;

if (gate.binaries === null) {
  it.skip(`the old terminals wait for: ${gate.missing.join("; ")}`, () => {});
}

const NAMES = ["typed", "typed-no-pick", "typed-two-computers", "closed", "untouched", "away-note", "cut-reply", "message", "known"] as const;
type Name = (typeof NAMES)[number];

interface Old {
  t: Terminal;
  /** What the other machine said while the lid was closed. */
  work: string;
  /** The machine that said it. */
  device: string;
  /** How long the stored conversation was when the lid opened. */
  size: number;
}

describe.skipIf(gate.binaries === null).concurrent("a terminal that stayed open while its session went on elsewhere", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  const old = new Map<Name, Old>();
  let w!: World;
  let second = "";

  /** The last machine of the session is `device`, it is idle there and its lease is given back. */
  const rests = (sid: string, device: string, said: string) =>
    waitFor(`the session said ${said} and rests`, async (seen) => {
      const ss = await summary(w, sid);
      seen.value = ss;
      return ss.state === "idle" && ss.lease === null && ss.lastHolderDeviceId === device && agentText(await w.phone.allEvents(sid)).includes(said) ? true : undefined;
    }, { timeoutMs: HANDOFF_MS + 60_000, intervalMs: 1_000 });

  beforeAll(async () => {
    const s = stack();
    w = await makeWorld(s);
    const two = await s.addLaptop("e2e-laptop-2");
    second = two.o.boot.laptop.device.deviceId;
    await machineUp(w);
    await laptopPresent(w);
    await Promise.all(NAMES.map(async (name) => {
      const t = new Terminal(w.laptop, gate.binaries!.lunafold);
      old.set(name, { t, work: `WORK-ELSEWHERE-${name}`, device: name === "typed-two-computers" ? second : w.machineId, size: 0 });
      await t.start();
      await t.turn("build it", `built on the laptop: ${name}`, true);
    }));
    for (const [name, { t }] of old) {
      await waitFor(`the hub has the conversation of ${name}`, async (seen) => {
        const ss = (await w.phone.session(t.sid)) as { stateSync?: string };
        seen.value = ss;
        return ss.stateSync !== "metadata" && agentText(await w.phone.allEvents(t.sid)).includes(name) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    }
    await lidCloses(w);
    await Promise.all([...old.values()].map(async (o) => {
      await waitFor("the laptop gave the session back", async () => ((await summary(w, o.t.sid)).lease === null ? true : undefined), { timeoutMs: SYNC_MS });
      expect((await w.phone.runOn(o.t.sid, o.device)).status, "the pick of the other machine").toBe(202);
      await w.phone.prompt(o.t.sid, `fake:echo ${o.work}`);
      await rests(o.t.sid, o.device, o.work);
      o.size = (await storedConversation(w, o.t.sid))!.size;
    }));
    await lidOpens(w);
  }, 300_000);

  /** The laptop saw that the terminal is closed, and said so. */
  const terminalGone = (o: Old) =>
    waitFor("the hub knows that the terminal is closed", async (seen) => {
      const ss = await w.phone.session(o.t.sid);
      seen.value = ss.attached;
      return ss.attached == null ? true : undefined;
    }, { timeoutMs: 60_000, intervalMs: 250 });

  /** Whatever runs next knows what the other machine did, and nothing was put in front of the owner. */
  async function nothingLost(o: Old): Promise<void> {
    const { sid } = o.t;
    expect((await storedConversation(w, sid))?.size, "the stored conversation has not become shorter").toBeGreaterThanOrEqual(o.size);
    await terminalGone(o);
    const { prompt } = await w.phone.prompt(sid, "fake:context");
    const ran = await waitFor("the next message ran", async (seen) => {
      const events = await w.phone.allEvents(sid);
      const start = eventsOf(events, "turn.started").find((e) => e.data.promptId === prompt.promptId);
      seen.value = await summary(w, sid);
      return start !== undefined && eventsOf(events, "turn.ended").some((e) => e.data.turnId === start.data.turnId) ? start : undefined;
    }, { timeoutMs: HANDOFF_MS, intervalMs: 500 });
    const dir = { [w.laptopId]: w.laptop.claudeConfigDir, [w.machineId]: w.runner.claudeConfigDir, [second]: w.s.moreLaptops[0]!.claudeConfigDir }[String(ran.deviceId)] ?? "";
    const knows = (lastContext(findTranscript(dir, sid) ?? "") ?? []).map((r) => r.text).join("\n");
    expect(knows, "the next agent knows the work of the other machine").toContain(o.work);
    expect((await warnings(w)).filter((x) => JSON.stringify(x).includes(sid)), "warnings about the session").toEqual([]);
  }

  const theCase = (name: Name, title: string, f: (o: Old) => Promise<void>) =>
    it(title, async () => {
      const o = old.get(name)!;
      try {
        await f(o);
        await nothingLost(o);
      } finally {
        o.t.close();
      }
    });
  const pickTheLaptop = async (o: Old) => void (await w.phone.runOn(o.t.sid, w.laptopId, "now"));

  theCase("typed", "he picks the laptop on the phone, types in the old terminal and closes it", async (o) => {
    await pickTheLaptop(o);
    await sleep(4_000);
    await o.t.typedInVain("go on");
    await sleep(3_000);
    await o.t.exit();
    await sleep(PASSES_MS);
  });

  theCase("typed-no-pick", "he types in the old terminal and closes it, and picks nothing", async (o) => {
    await o.t.typedInVain("go on");
    await sleep(3_000);
    await o.t.exit();
    await sleep(PASSES_MS);
  });

  theCase("typed-two-computers", "his second computer had the session: he types in the old terminal and closes it", async (o) => {
    await o.t.typedInVain("go on");
    await sleep(3_000);
    await o.t.exit();
    await sleep(PASSES_MS);
  });

  theCase("closed", "he picks the laptop and only closes the old terminal", async (o) => {
    await pickTheLaptop(o);
    await sleep(5_000);
    await o.t.exit();
    await sleep(PASSES_MS);
  });

  theCase("untouched", "he picks the laptop, and nothing at all is written in the old terminal", async (o) => {
    await pickTheLaptop(o);
    await sleep(PASSES_MS);
    expect((await storedConversation(w, o.t.sid))?.size, "the stored conversation while the terminal is open").toBeGreaterThanOrEqual(o.size);
    await o.t.exit();
  });

  theCase("away-note", "Claude wrote a line of its own in the old terminal before he picked the laptop", async (o) => {
    o.t.awayNote();
    await sleep(3_000);
    await pickTheLaptop(o);
    await sleep(PASSES_MS);
    await o.t.exit();
    await sleep(PASSES_MS);
  });

  /** The session waits for the open terminal: it rests there instead of going round, and goes on once it is closed. */
  async function waitsForTheTerminal(o: Old): Promise<void> {
    const { sid } = o.t;
    const first = await summary(w, sid);
    await sleep(WATCH_MS);
    const last = await summary(w, sid);
    expect(last.epoch - first.epoch, `grants while the terminal was open (${last.state} ${last.pausedReason ?? ""})`).toBeLessThanOrEqual(GRANTS);
    const closed = Date.now();
    await o.t.exit();
    await waitFor("the session goes on at the laptop", async (seen) => {
      seen.value = await summary(w, sid);
      return eventsOf(await w.phone.allEvents(sid), "turn.started").find((e) => e.deviceId === w.laptopId && Number(e.ts) >= closed);
    }, { timeoutMs: HANDOFF_MS, intervalMs: 500 });
  }

  async function worksOnTheMachine(o: Old): Promise<void> {
    await w.phone.prompt(o.t.sid, "fake:sleep 120000");
    await waitFor("the machine works on the reply", async (seen) => {
      const ss = await summary(w, o.t.sid);
      seen.value = ss;
      return ss.state === "running" && ss.lease?.holderDeviceId === w.machineId ? true : undefined;
    }, { timeoutMs: HANDOFF_MS, intervalMs: 250 });
  }
  const givenBack = (o: Old) => waitFor("the machine gave the session back", async () => ((await summary(w, o.t.sid)).lease?.holderDeviceId === w.machineId ? undefined : true), { timeoutMs: 60_000, intervalMs: 100 });

  theCase("cut-reply", "he picks the laptop right in a reply: the cut reply waits for the terminal, then goes on", async (o) => {
    await worksOnTheMachine(o);
    await pickTheLaptop(o);
    await givenBack(o);
    await waitsForTheTerminal(o);
  });

  theCase("message", "he picks the laptop and sends a message: he hears that a terminal has the session, and once it is closed the message runs", async (o) => {
    await pickTheLaptop(o);
    await sleep(4_000);
    const before = await summary(w, o.t.sid);
    await expect(w.phone.prompt(o.t.sid, "fake:echo after the terminal"), "a message to a session that is open in a terminal (modes.md §5.2, CR-6)").rejects.toThrow("open_in_terminal");
    await sleep(WATCH_MS);
    expect((await summary(w, o.t.sid)).epoch - before.epoch, "grants while the terminal was open").toBeLessThanOrEqual(GRANTS);
    await o.t.exit();
    await terminalGone(o);
    await w.phone.prompt(o.t.sid, "fake:echo after the terminal");
    await waitFor("the message ran at the laptop", async (seen) => {
      seen.value = await summary(w, o.t.sid);
      return agentText(await w.phone.allEvents(o.t.sid)).includes("after the terminal") ? true : undefined;
    }, { timeoutMs: HANDOFF_MS, intervalMs: 500 });
  });

  theCase("known", "the hub knows of the open terminal: the cut reply waits for it, then goes on", async (o) => {
    await worksOnTheMachine(o);
    o.t.awayNote(); // a new line changes the laptop's report about the session
    await waitFor("the hub knows of the terminal", async (seen) => {
      const ss = await w.phone.session(o.t.sid);
      seen.value = ss.attached;
      return ss.attached != null ? true : undefined;
    }, { timeoutMs: 60_000, intervalMs: 500 });
    await pickTheLaptop(o);
    await givenBack(o);
    await waitsForTheTerminal(o);
  });
});
