// Chaos, a cut reply and its message (contracts/handoff.md §11 rules 2, 5 and 7, modes.md §7, D-603, D-604): a reply that a
// closed lid or a dead machine cut always goes on, before anything from the queue, and a message is never gone because its
// machine died right after it. The stand-in agent speaks after every resume as claude-agent-acp does (D-609): before
// D-603 that first word made the hub forget the cut reply.
//
// - R1 The lid closes in the middle of a reply and a message waits behind it.
// - R2 The same, and the machine that goes on loses power in the seconds before it does.
// - R3 The laptop loses power when a message has just started and its conversation has not gone up, and the machine that
//   goes on loses power too.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import type { CanonicalEvent } from "../src/phone.ts";
import { continueOnMachine, eventsOf, findTranscript, transcriptRecords } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { expectPromptsRanOnce } from "./lib/network-checks.ts";
import { groupsOf, killLaptop, signalGroups } from "./lib/power-faults.ts";
import { EXPIRY_MS, laptopPresent, lidCloses, lidOpens, localUnder, machineUp, makeWorld, newSession, settled, storedConversation, summary, SYNC_MS, ticksIn, ticksPrompt, turnEnded, turnStarted, type World } from "./lib/power-world.ts";
import { recoverAfterFailure } from "./lib/recover.ts";
import { agentsOf } from "./lib/sessions-faults.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

if (gate.binaries === null) {
  it.skip(`the cut replies wait for: ${gate.missing.join("; ")}`, () => {});
}

/** Every reply that began on the machine, in order: `continuation <promptId>` or `viewer <promptId>`. */
const onMachine = (events: CanonicalEvent[], w: World) =>
  eventsOf(events, "turn.started").filter((e) => e.deviceId === w.machineId).map((e) => `${String(e.data.source)} ${String(e.data.promptId)}`);

describe.skipIf(gate.binaries === null)("a cut reply and its message", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  recoverAfterFailure(stack);
  let world: World | null = null;
  const theWorld = async (): Promise<World> => (world ??= await makeWorld(stack()));

  const ticks = (w: World, dir: string, n: number) =>
    waitFor(`${n} files of the reply on the laptop`, () => (ticksIn(localUnder(w.laptop.spacePath, dir), dir).regular.length >= n ? true : undefined), { timeoutMs: 60_000, intervalMs: 50 });

  /**
   * The events once the machine's reply to the last message `id` ended and the hub has the last line of the conversation,
   * which comes a little later. A session with nothing waiting reads idle for a moment too when a reply has just started:
   * the machine says `running` right after its `turn.started`.
   */
  const wholeConversation = (w: World, sid: string, id: string): Promise<CanonicalEvent[]> =>
    waitFor("the hub has the whole conversation", async () => {
      const events = await w.phone.allEvents(sid);
      const reply = eventsOf(events, "turn.started").findLast((e) => e.deviceId === w.machineId && e.data.promptId === id);
      if (reply === undefined || turnEnded(events, reply.data.turnId).length === 0) return undefined;
      const last = transcriptRecords(findTranscript(w.runner.claudeConfigDir, sid)!).at(-1)!.uuid;
      return JSON.stringify(events).includes(last) ? events : undefined;
    }, { timeoutMs: 60_000, intervalMs: 500 });

  /** The machine has the session and its agent, which resumed and spoke, but continuationDetectMs is not over. */
  async function theMachineDiesBeforeItGoesOn(w: World, sid: string): Promise<void> {
    await waitFor("the machine has the session and its agent", async (seen) => {
      const ss = await summary(w, sid);
      seen.value = ss;
      return ss.lease?.holderDeviceId === w.machineId && agentsOf(w.provider.current).length > 0 ? true : undefined;
    }, { timeoutMs: EXPIRY_MS, intervalMs: 50 });
    await sleep(1_000);
    const died = w.provider.current!;
    signalGroups(groupsOf(died.pid as number), "SIGKILL");
    await died.wait(); // the hub starts it again by itself
  }

  it("R1 the lid closes in a reply while a message waits: on the machine the reply goes on first, then the message runs", async () => {
    const w = await theWorld();
    await laptopPresent(w);
    const sid = await newSession(w, "r1");
    const first = (await w.phone.prompt(sid, ticksPrompt("cut/r1", 100, 300))).prompt.promptId;
    await ticks(w, "cut/r1", 3);
    // Longer than continuationDetectMs, as most replies: the cut one has no second chance behind it.
    const second = (await w.phone.prompt(sid, "fake:sleep 7000\nfake:echo the second message ran")).prompt.promptId;
    await lidCloses(w);
    await continueOnMachine(w.phone, sid, w.machineId);
    await settled(w, sid, "cloud");
    const events = await wholeConversation(w, sid, second);
    expect(onMachine(events, w), "the replies on the machine").toEqual([`continuation ${first}`, `viewer ${second}`]);
    expectPromptsRanOnce(events, [first, second]);
    await lidOpens(w);
  });

  it("R2 the machine loses power in the seconds before it goes on with a cut reply: it starts again and goes on, then the message runs", async () => {
    const w = await theWorld();
    await laptopPresent(w);
    const sid = await newSession(w, "r2");
    const first = (await w.phone.prompt(sid, ticksPrompt("cut/r2", 100, 300))).prompt.promptId;
    await ticks(w, "cut/r2", 3);
    const second = (await w.phone.prompt(sid, "fake:echo the second message ran")).prompt.promptId;
    await lidCloses(w);
    await continueOnMachine(w.phone, sid, w.machineId);
    await theMachineDiesBeforeItGoesOn(w, sid);
    await settled(w, sid, "cloud", EXPIRY_MS);
    const events = await wholeConversation(w, sid, second);
    expect(onMachine(events, w), "the replies on the machine").toEqual([`continuation ${first}`, `viewer ${second}`]);
    expectPromptsRanOnce(events, [first, second]);
    await lidOpens(w);
  });

  it("R3 the laptop loses power right after a message, then the machine that goes on does: the message is not gone and runs once", async () => {
    const w = await theWorld();
    await laptopPresent(w);
    await machineUp(w);
    const sid = await newSession(w, "r3");
    await waitFor("the hub has the conversation so far", async () => (await storedConversation(w, sid)) ?? undefined, { timeoutMs: SYNC_MS });
    const word = `PLEASE-${Date.now().toString(36)}`;
    const id = (await w.phone.prompt(sid, `fake:sleep 3000\nfake:echo ${word}`)).prompt.promptId;
    await waitFor("the phone shows that the message started", async () => turnStarted(await w.phone.allEvents(sid), id), { timeoutMs: 30_000, intervalMs: 20 });
    await killLaptop(w.laptop);
    expect((await w.phone.runOn(sid, w.machineId)).status, "the pick of the machine").toBe(202);
    await theMachineDiesBeforeItGoesOn(w, sid);
    await settled(w, sid, "cloud", EXPIRY_MS);
    const conversation = findTranscript(w.runner.claudeConfigDir, sid) as string;
    expect(readFileSync(conversation, "utf8"), "the machine's agent knows what was asked").toContain(word);
    const events = await wholeConversation(w, sid, id);
    expect(new Set(onMachine(events, w)), "the replies on the machine").toEqual(new Set([`continuation ${id}`]));
    expectPromptsRanOnce(events, [id]);
    await w.laptop.start();
  });
});
