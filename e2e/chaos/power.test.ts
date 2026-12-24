// Chaos, power (docs/PLAN.md "Chaos test", Agent 1; docs/chaos/chaos-power.md): the laptop closes mid-task, mid-sync
// and mid-handoff, in three ways (a clean sleep through the power hook; frozen with SIGSTOP past the lease timeout,
// then SIGCONT; power loss with SIGKILL and a restart on the same HOME). Its session waits for it, until the wake or the
// owner's Continue on the machine (modes.md §1, D-450), which the last cases press hard. One stack for the file; each
// scenario has its own session and folder. Every scenario waits for a proven point, injects the fault, checks from the
// router's state or events that the fault landed there, then checks the invariants after recovery.
import { randomBytes } from "node:crypto";
import { existsSync, mkdirSync, readdirSync, readFileSync, renameSync, statSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { harnessEnv } from "../src/paths.ts";
import { Phone, type CanonicalEvent } from "../src/phone.ts";
import { continueOnMachine, findTranscript, sha256, step, waitsForLaptop } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { chunksOfFile } from "./lib/files-world.ts";
import { aliveIn, freezeLaptop, groupsOf, killLaptop, signalGroups, thawLaptop } from "./lib/power-faults.ts";
import { recoverAfterFailure } from "./lib/recover.ts";
import {
  agentTexts,
  checkSession,
  entriesUnder,
  EXPIRY_MS,
  expectCleanFor,
  finishedText,
  HANDOFF_MS,
  laptopPresent,
  lidCloses,
  lidOpens,
  localUnder,
  machineUp,
  makeWorld,
  newSession,
  presence,
  routerUnder,
  sameUnder,
  settled,
  staysOnMachine,
  summary,
  switchBack,
  SYNC_MS,
  tickName,
  ticksIn,
  ticksPrompt,
  turnEnded,
  turnStarted,
  warnings,
  writesIn,
  type Ticks,
  type World,
} from "./lib/power-world.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** A night, as the hub and the devices see it: longer than any lease, grant, revoke or connection lasts (config.md §9). */
const NIGHT_MS = DEFAULTS.leaseTtlMs + 15_000;

if (gate.binaries === null) {
  it.skip(`chaos power waits for: ${gate.missing.join("; ")}`, () => {});
}

/** Waits until the tick turn runs on `side` (router: running, lease held there) with at least `min` ticks on its disk. */
async function runningOn(w: World, sid: string, side: "laptop" | "cloud", dir: string, min: number): Promise<{ epoch: number; ticks: Ticks }> {
  const id = side === "laptop" ? w.laptopId : w.machineId;
  const root = side === "laptop" ? w.laptop.spacePath : w.machineRoot;
  return waitFor(
    `the tick turn of ${dir} runs on the ${side}`,
    async (seen) => {
      const ss = await summary(w, sid);
      const t = ticksIn(localUnder(root, dir), dir);
      seen.value = { state: ss.state, lease: ss.lease, ticks: t.regular.length };
      return ss.state === "running" && ss.lease?.holderDeviceId === id && t.regular.length >= min ? { epoch: ss.epoch, ticks: t } : undefined;
    },
    { timeoutMs: 60_000, intervalMs: 100 },
  );
}

/** The turn of a viewer prompt, once the router has it. */
async function turnOf(w: World, sid: string, promptId: string): Promise<CanonicalEvent> {
  return waitFor(
    `the turn of prompt ${promptId}`,
    async () => turnStarted(await w.phone.allEvents(sid), promptId),
    { timeoutMs: 30_000 },
  );
}

/** Waits for the router's turn.ended of `turnId` with `stopReason` (the proof that a fault cut the turn there). */
async function cutWith(w: World, sid: string, turnId: unknown, stopReason: string, timeoutMs = 30_000): Promise<CanonicalEvent> {
  return waitFor(
    `turn ${String(turnId)} ended with ${stopReason}`,
    async (seen) => {
      const ends = turnEnded(await w.phone.allEvents(sid), turnId);
      seen.value = ends.map((e) => ({ seq: e.seq, deviceId: e.deviceId, data: e.data }));
      return ends.find((e) => e.data.stopReason === stopReason);
    },
    { timeoutMs, intervalMs: 250 },
  );
}

/** A continuation turn of the session on `deviceId` in an epoch after `epoch`. */
async function continuedOn(w: World, sid: string, deviceId: string, epoch: number, timeoutMs = HANDOFF_MS): Promise<CanonicalEvent> {
  return waitFor(
    `a continuation turn on ${deviceId} after epoch ${epoch}`,
    async (seen) => {
      const ev = await w.phone.allEvents(sid);
      seen.value = ev.filter((e) => e.type === "turn.started" || e.type === "turn.ended" || e.type === "handoff").map((e) => [e.seq, e.type, e.deviceId, e.epoch, e.data.source ?? e.data.stopReason ?? null]);
      return ev.find((e) => e.type === "turn.started" && e.data.source === "continuation" && e.deviceId === deviceId && Number(e.epoch) > epoch);
    },
    { timeoutMs, intervalMs: 250 },
  );
}

/** Events of `deviceId` in `epoch` that the router stored after `seq` (a fenced runner must have none). */
function lateEvents(events: CanonicalEvent[], deviceId: string, epoch: number, seq: number): CanonicalEvent[] {
  return events.filter((e) => e.deviceId === deviceId && e.epoch === epoch && e.seq > seq);
}

/**
 * How many of the chunks `hashes` the router has stored (`POST /v1/blobs/missing` with the laptop's device token, which
 * probes the bucket): the proof that a big file's own upload is in flight.
 */
async function storedOf(w: World, hashes: string[]): Promise<number> {
  const r = await w.phone.bearer<{ missing: string[] }>(w.laptop.deviceToken(), "POST", "/v1/blobs/missing", { sha256s: hashes });
  return hashes.length - r.body.missing.length;
}

/** A file of `size` random bytes in the laptop's space (written whole, then renamed in, as an app saves). */
function writeBig(root: string, rel: string, size: number): string {
  const data = randomBytes(size);
  const path = join(root, rel);
  mkdirSync(dirname(path), { recursive: true });
  // `name~` is never synced (state.md §10.2), so the folder only ever sees the whole file.
  const tmp = `${path}~`;
  writeFileSync(tmp, data);
  renameSync(tmp, path);
  return sha256(data);
}

/** Temp files of A1's downloads in a space (state.md: `.lunafold-tmp-*`). */
function syncTempFiles(root: string): string[] {
  const out: string[] = [];
  const walk = (d: string): void => {
    if (!existsSync(d)) return;
    for (const e of readdirSync(d, { withFileTypes: true })) {
      if (e.name.startsWith(".lunafold-tmp-")) out.push(join(d, e.name));
      else if (e.isDirectory()) walk(join(d, e.name));
    }
  };
  walk(root);
  return out;
}

describe.skipIf(gate.binaries === null)("chaos power: the laptop closes mid-task, mid-sync, mid-handoff; the owner's picks", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  recoverAfterFailure(stack);
  let world: World | null = null;
  const theWorld = async (): Promise<World> => {
    world ??= await makeWorld(stack());
    return world;
  };

  it("P1 clean sleep mid-turn: the session waits, one Continue moves it to the machine with every file, and Switch to laptop brings it back", async () => {
    const w = await theWorld();
    const dir = "chaos/p1";
    await laptopPresent(w);
    const sid = await newSession(w, "p1");
    const tp = await w.phone.prompt(sid, ticksPrompt(dir, 40, 300));
    const run = await step("P1: the tick turn runs on the laptop", "router prompt delivery; daemon ACP", () => runningOn(w, sid, "laptop", dir, 3));
    const turn = await turnOf(w, sid, tp.prompt.promptId);
    const cut = await step("P1: will_sleep mid-turn, then the network goes", "test hooks (A3); handoff.md §3 R1-R6", async () => {
      await lidCloses(w);
      return ticksIn(localUnder(w.laptop.spacePath, dir), dir);
    });
    expect(cut.regular.length).toBeGreaterThan(run.ticks.regular.length - 1);
    await step("P1: the release cut the turn on the laptop", "handoff.md §2.1 R2", () => cutWith(w, sid, turn.data.turnId, "handoff"));
    await step("P1: after one Continue the machine goes on with the session", "modes.md §4.1 (run-on, D-452); handoff.md §3, §2.2, §11", async () => {
      await continueOnMachine(w.phone, sid, w.machineId);
      await continuedOn(w, sid, w.machineId, run.epoch);
      await settled(w, sid, "cloud", HANDOFF_MS);
      const ev = await w.phone.allEvents(sid);
      expect(ev.filter((e) => e.type === "handoff").at(-1)?.data).toMatchObject({ from: { deviceId: w.laptopId }, to: { deviceId: w.machineId }, continued: true });
      // A2 applied the release's resumeFrom before resuming: every tick of the cut turn is there, nothing after it.
      expect(ticksIn(localUnder(w.machineRoot, dir), dir).regular).toEqual(cut.regular);
    });
    await step("P1: the laptop wakes; the session stays on the machine; Switch to laptop brings it back", "D-450 (modes.md §1); handoff.md §5, §6, §9", async () => {
      await lidOpens(w);
      await staysOnMachine(w, sid);
      await switchBack(w, sid);
    });
    const back = await w.phone.prompt(sid, "fake:echo p1 back on the laptop");
    await settled(w, sid, "laptop");
    const files = await sameUnder(w, dir);
    const t = ticksIn(files, dir);
    expect(t.bad).toEqual([]);
    expect(t.regular).toEqual(cut.regular);
    const events = await checkSession(w, sid, [tp.prompt.promptId, back.prompt.promptId]);
    expect(agentTexts(events)).not.toContain(finishedText(dir));
    const lt = findTranscript(w.laptop.claudeConfigDir, sid);
    expect(writesIn(lt as string, dir), "the transcript keeps every write of the cut turn").toEqual(cut.regular);
    await expectCleanFor(w, dir, sid, [files, localUnder(w.laptop.spacePath, dir), localUnder(w.machineRoot, dir)]);
  });

  it("P4 a night: the lid closes mid-turn and two prompts wait, over a restart of the hub and a maintenance wake; never the machine; in the morning all of it runs on the laptop, once and in order", async () => {
    const w = await theWorld();
    const dir = "chaos/p4";
    await machineUp(w);
    await laptopPresent(w);
    const sid = await newSession(w, "p4");
    const tp = await w.phone.prompt(sid, ticksPrompt(dir, 40, 300));
    const run = await runningOn(w, sid, "laptop", dir, 3);
    const turn = await turnOf(w, sid, tp.prompt.promptId);
    await w.laptop.control.power("will_sleep");
    const morning = Date.now() + NIGHT_MS;
    let asleep = freezeLaptop(w.laptop);
    const cut = ticksIn(localUnder(w.laptop.spacePath, dir), dir);
    const ended = await cutWith(w, sid, turn.data.turnId, "handoff");
    const waits = async (queued: number): Promise<void> => {
      const ss = await waitsForLaptop(w.phone, sid, w.machineId);
      expect([ss.lease, ss.epoch, ss.queueLength], "it waits, granted to nobody").toEqual([null, run.epoch, queued]);
    };
    const first = await w.phone.prompt(sid, "fake:echo p4 the first prompt of the night");
    const second = await step("P4: the session waits with what the phone sent, also once the hub started again from its storage", "modes.md §3.2, §5.1, §7 (D-453)", async () => {
      await waits(1);
      await w.s.router.restart();
      await w.v.connect();
      await w.v.subscribeSession(sid, 0);
      await waits(1);
      return w.phone.prompt(sid, "fake:echo p4 the second prompt of the night");
    });
    await step("P4: a maintenance wake takes nothing", "modes.md §2 (dark wake, CR-36)", async () => {
      thawLaptop(w.laptop, asleep);
      await w.laptop.control.power("dark_wake");
      await sleep(5_000);
      expect(await presence(w, w.laptopId), "the laptop claims no presence").not.toBe("online");
      await waits(2);
      await w.laptop.control.power("will_sleep");
      asleep = freezeLaptop(w.laptop);
    });
    await step("P4: nothing moves for the rest of the night", "modes.md §1 (D-450)", async () => {
      while (Date.now() < morning) {
        await waits(2);
        await sleep(2_000);
      }
    });
    await step("P4: the laptop wakes and goes on with the cut turn, then with both prompts", "modes.md §3.2 (cleared: laptop present), §7; handoff.md §3, §11", async () => {
      thawLaptop(w.laptop, asleep);
      await lidOpens(w);
      const last = await turnOf(w, sid, second.prompt.promptId);
      await cutWith(w, sid, last.data.turnId, "end_turn");
      await settled(w, sid, "laptop");
    });
    const ev = await w.phone.allEvents(sid);
    const after = ev.filter((e) => e.type === "turn.started" && e.seq > ended.seq);
    expect(after.map((e) => [e.deviceId, e.data.source, e.data.promptId]), "what ran after the cut").toEqual([
      [w.laptopId, "continuation", tp.prompt.promptId],
      [w.laptopId, "viewer", first.prompt.promptId],
      [w.laptopId, "viewer", second.prompt.promptId],
    ]);
    expect(ev.filter((e) => e.type === "handoff" && (e.data.to as { deviceId?: string } | undefined)?.deviceId === w.machineId), "no grant to the machine").toEqual([]);
    expect(ev.some((e) => e.deviceId === w.machineId), "the machine never ran the session").toBe(false);
    const files = await sameUnder(w, dir);
    const t = ticksIn(files, dir);
    expect(t.bad).toEqual([]);
    expect(t.regular).toEqual(cut.regular);
    await checkSession(w, sid, [tp.prompt.promptId, first.prompt.promptId, second.prompt.promptId]);
    await expectCleanFor(w, dir, sid, [files, localUnder(w.laptop.spacePath, dir)]);
  });

  it("P10 two phones tap Continue at once, and the laptop wakes before the machine is up: one move, nothing taken back, nothing run twice", async () => {
    const w = await theWorld();
    const dir = "chaos/p10";
    await laptopPresent(w);
    await w.phone.machineAction("stop", { force: true }, [202, 409]);
    await waitFor("the machine is stopped", async () => ((await w.phone.machine()).state === "stopped" && w.provider.current === null ? true : undefined), { timeoutMs: HANDOFF_MS });
    await w.phone.stepUp();
    const { code } = (await w.phone.web<{ code: string }>("POST", "/v1/setup-codes", {})).body;
    const secondPhone = new Phone(w.s.router.url, w.s.router.origin);
    await secondPhone.registerPasskey(code, "E2E second phone");
    const sid = await newSession(w, "p10");
    const tp = await w.phone.prompt(sid, ticksPrompt(dir, 40, 300));
    const run = await runningOn(w, sid, "laptop", dir, 3);
    const turn = await turnOf(w, sid, tp.prompt.promptId);
    await lidCloses(w);
    const cut = ticksIn(localUnder(w.laptop.spacePath, dir), dir);
    const ended = await cutWith(w, sid, turn.data.turnId, "handoff");
    const waiting = await w.phone.prompt(sid, "fake:echo p10 sent while the laptop sleeps");
    const starts = (): number => w.provider.requests.filter((r) => r.path === "/start").length;
    const startsBefore = starts();
    await step("P10: both taps arrive; one moves the session, the other finds it there", "modes.md §4.1 (run-on, D-452)", async () => {
      expect((await waitsForLaptop(w.phone, sid, w.machineId)).queueLength, "the prompt waits too").toBe(1);
      w.provider.crashNextStarts = 1; // the machine is up only after its first retry (machineStartRetryDelaysMs)
      const taps = await Promise.all([w.phone, secondPhone].map((p) => p.runOn(sid, w.machineId)));
      expect(taps.map((t) => t.status).sort()).toEqual([200, 202]);
    });
    await step("P10: the laptop wakes while the machine still starts; the session is not taken back", "D-450 (modes.md §1); handoff.md §9", async () => {
      await lidOpens(w);
      const ss = await summary(w, sid);
      expect([(await w.phone.machine()).state, ss.state, ss.where, ss.lease, ss.canSwitchToLaptop]).toEqual(["starting", "handoff", "cloud", null, true]);
    });
    await step("P10: the machine goes on with the cut turn, then runs the prompt, each once", "modes.md §7, §8; handoff.md §2.2, §11", async () => {
      await continuedOn(w, sid, w.machineId, run.epoch);
      const last = await turnOf(w, sid, waiting.prompt.promptId);
      await cutWith(w, sid, last.data.turnId, "end_turn");
      await settled(w, sid, "cloud");
      await staysOnMachine(w, sid);
      const ev = (await w.phone.allEvents(sid)).filter((e) => e.seq > ended.seq);
      expect(ev.filter((e) => e.type === "turn.started").map((e) => [e.deviceId, e.data.source, e.data.promptId])).toEqual([
        [w.machineId, "continuation", tp.prompt.promptId],
        [w.machineId, "viewer", waiting.prompt.promptId],
      ]);
      expect(ev.filter((e) => e.type === "handoff").map((e) => (e.data.to as { deviceId?: string }).deviceId), "one move").toEqual([w.machineId]);
      expect(starts() - startsBefore, "the start that crashed and its retry").toBe(2);
    });
    const files = await sameUnder(w, dir);
    const t = ticksIn(files, dir);
    expect(t.bad).toEqual([]);
    expect(t.regular).toEqual(cut.regular);
    await checkSession(w, sid, [tp.prompt.promptId, waiting.prompt.promptId], "cloud");
    await expectCleanFor(w, dir, sid, [files, localUnder(w.laptop.spacePath, dir), localUnder(w.machineRoot, dir)]);
  });

  it("P9 the owner picks the other device during a turn, before the laptop sleeps, and rapidly, from the phone and the CLI", async () => {
    const w = await theWorld();
    const dir = "chaos/p9";
    await laptopPresent(w);
    const sid = await newSession(w, "p9");
    const prompts: string[] = [];
    // Ticks of each folder when its turn was cut (or settled): a runner still writing after that is a second runner.
    const cuts = new Map<string, number[]>();
    const ticksAt = (root: string, sub: string): number[] => ticksIn(localUnder(root, `${dir}/${sub}`), `${dir}/${sub}`).regular;
    const p1 = await w.phone.prompt(sid, ticksPrompt(`${dir}/a`, 200, 250));
    prompts.push(p1.prompt.promptId);
    const run = await runningOn(w, sid, "laptop", `${dir}/a`, 2);
    const t1 = await turnOf(w, sid, p1.prompt.promptId);
    await step("P9: phone → machine now during the laptop's turn: cut and continued on the machine", "modes.md §4.1 (run-on {when: now}); handoff.md §6", async () => {
      expect((await w.phone.runOn(sid, w.machineId, "now")).status).toBe(202);
      await cutWith(w, sid, t1.data.turnId, "handoff");
      cuts.set("a", ticksAt(w.laptop.spacePath, "a"));
      await continuedOn(w, sid, w.machineId, run.epoch);
    });
    await step("P9: CLI → laptop now during the machine's turn: revoked now, the laptop continues", "handoff.md §6 (lunafold bring-back --now)", async () => {
      await settled(w, sid, "cloud", HANDOFF_MS);
      const p = await w.phone.prompt(sid, ticksPrompt(`${dir}/b`, 200, 250));
      prompts.push(p.prompt.promptId);
      const onMachine = await runningOn(w, sid, "cloud", `${dir}/b`, 2);
      const t = await turnOf(w, sid, p.prompt.promptId);
      await w.laptop.cliOk("bring-back", sid, "--now");
      await cutWith(w, sid, t.data.turnId, "handoff");
      cuts.set("b", ticksAt(w.machineRoot, "b"));
      await continuedOn(w, sid, w.laptopId, onMachine.epoch);
      await settled(w, sid, "laptop", HANDOFF_MS);
    });
    await step("P9: rapid picks during a turn, phone and CLI alternating, ending on the machine", "modes.md §4.1; handoff.md §12 (each step repeatable)", async () => {
      const p = await w.phone.prompt(sid, ticksPrompt(`${dir}/c`, 200, 250));
      prompts.push(p.prompt.promptId);
      await runningOn(w, sid, "laptop", `${dir}/c`, 2);
      await w.phone.runOn(sid, w.machineId);
      await w.laptop.cliOk("bring-back", sid);
      await w.phone.runOn(sid, w.machineId, "now");
      await w.laptop.cliOk("bring-back", sid, "--now");
      await w.phone.runOn(sid, w.machineId, "now");
      // The session settles idle (its cut turn continued somewhere); the last pick decides where the next turn runs.
      await waitFor("the session settles after the picks", async (seen) => {
        const ss = await summary(w, sid);
        seen.value = ss;
        if (ss.state === "error") throw new Error(`session in error: ${JSON.stringify(ss)}`);
        return ss.state === "idle" && ss.queueLength === 0 ? true : undefined;
      }, { timeoutMs: HANDOFF_MS, intervalMs: 250 });
      // Idle: whatever either side wrote of the cut turn is on its own disk now, and nothing may add to it.
      cuts.set("c", [...new Set([...ticksAt(w.laptop.spacePath, "c"), ...ticksAt(w.machineRoot, "c")])].sort((x, y) => x - y));
      const next = await w.phone.prompt(sid, "fake:echo p9 the last pick is the machine");
      prompts.push(next.prompt.promptId);
      await settled(w, sid, "cloud", HANDOFF_MS);
      expect((await turnOf(w, sid, next.prompt.promptId)).deviceId).toBe(w.machineId);
    });
    await step("P9: the laptop sleeps right after the pick that cut the machine's turn: the pick stands and the session waits; Continue resumes it on the machine", "modes.md §4.1 (D-452)", async () => {
      const p2 = await w.phone.prompt(sid, ticksPrompt(`${dir}/d`, 200, 250));
      prompts.push(p2.prompt.promptId);
      const onMachine = await runningOn(w, sid, "cloud", `${dir}/d`, 2);
      expect((await w.phone.runOn(sid, w.laptopId, "now")).status).toBe(202);
      await lidCloses(w);
      const t2 = await turnOf(w, sid, p2.prompt.promptId);
      await cutWith(w, sid, t2.data.turnId, "handoff");
      cuts.set("d", ticksAt(w.machineRoot, "d"));
      await waitsForLaptop(w.phone, sid, w.machineId);
      expect((await w.phone.runOn(sid, w.laptopId, "now", [409])).body.error?.code, "no pick of a sleeping laptop").toBe("laptop_not_present");
      await continueOnMachine(w.phone, sid, w.machineId);
      await continuedOn(w, sid, w.machineId, onMachine.epoch);
      await settled(w, sid, "cloud", HANDOFF_MS);
    });
    await step("P9: the laptop wakes; the session stays on the machine; Switch to laptop brings it back", "D-450 (modes.md §1); handoff.md §5, §6", async () => {
      await lidOpens(w);
      await staysOnMachine(w, sid);
      await switchBack(w, sid);
    });
    const back = await w.phone.prompt(sid, "fake:echo p9 settled on the laptop");
    prompts.push(back.prompt.promptId);
    await settled(w, sid, "laptop");
    const files = await sameUnder(w, dir);
    for (const sub of ["a", "b", "c", "d"]) {
      const t = ticksIn(files, `${dir}/${sub}`);
      expect(t.bad).toEqual([]);
      expect(t.conflicts.size).toBe(0);
      // Gap-free: every tick up to the last one exists once (no lost write in any handoff).
      expect(t.regular).toEqual(t.regular.map((_, i) => i + 1));
      // One runner: no side wrote a tick of the cut turn after its cut (a continuation writes none).
      expect(t.regular, `${sub}: the ticks at its cut, nothing after`).toEqual(cuts.get(sub));
    }
    const events = await checkSession(w, sid, prompts);
    expect(agentTexts(events)).not.toContain(finishedText(`${dir}/a`));
    await expectCleanFor(w, dir, sid, [files, localUnder(w.laptop.spacePath, dir), localUnder(w.machineRoot, dir)]);
  });

  it("P6 mid-sync upload: power loss while many files and a big one upload; nothing partial, all converge", async () => {
    const w = await theWorld();
    const dir = "chaos/p6";
    await laptopPresent(w);
    await machineUp(w);
    const expected = new Map<string, string>();
    const BIG = 64 * 1024 * 1024;
    expected.set(`${dir}/big.bin`, writeBig(w.laptop.spacePath, `${dir}/big.bin`, BIG));
    const bigChunks = chunksOfFile(join(w.laptop.spacePath, `${dir}/big.bin`)).map((c) => c.sha256);
    for (let i = 0; i < 120; i++) {
      const rel = `${dir}/small/s${String(i).padStart(3, "0")}.txt`;
      const body = randomBytes(2048);
      mkdirSync(dirname(join(w.laptop.spacePath, rel)), { recursive: true });
      writeFileSync(join(w.laptop.spacePath, rel), body);
      expected.set(rel, sha256(body));
    }
    await step("P6: power loss while the upload is in flight", "A1 upload (state.md §4)", async () => {
      await waitFor("some of the big file's chunks reach the bucket", async (seen) => {
        const stored = await storedOf(w, bigChunks);
        const st = await w.laptop.control.status();
        seen.value = { stored, of: bigChunks.length, pending: st.spaces.map((s) => s.pendingUploads) };
        return stored > 0 ? true : undefined;
      }, { timeoutMs: 30_000, intervalMs: 50 });
      await killLaptop(w.laptop);
      const stored = await storedOf(w, bigChunks);
      console.info(`[chaos] P6: ${String(stored)} of ${String(bigChunks.length)} chunks of the big file stored at the kill`);
      expect(stored, "the kill landed before every chunk of the big file was stored").toBeLessThan(bigChunks.length);
      const entries = await entriesUnder(w.phone, w.s.spaceNs, dir);
      expect(entries.has(`${dir}/big.bin`), "the kill landed before the big file was committed").toBe(false);
      expect(entries.size, "the kill landed mid-upload").toBeLessThan(expected.size);
    });
    await step("P6: while the laptop is dead nothing partial is visible", "state.md §2 (commit after the blobs)", async () => {
      for (let i = 0; i < 3; i++) {
        const r = await routerUnder(w.phone, w.s.spaceNs, dir);
        for (const [p, h] of r) expect(h, `${p} in the router`).toBe(expected.get(p));
        for (const [p, h] of localUnder(w.machineRoot, dir)) expect(h, `${p} on the machine`).toBe(expected.get(p));
        await sleep(500);
      }
    });
    await w.laptop.start();
    const files = await sameUnder(w, dir, 120_000);
    expect([...files.keys()].sort()).toEqual([...expected.keys()].sort());
    for (const [p, h] of files) expect(h, p).toBe(expected.get(p));
    expect(syncTempFiles(w.laptop.spacePath)).toEqual([]);
    const cs = await w.phone.web<{ items: unknown[] }>("GET", `/v1/ns/${w.s.spaceNs}/conflicts`);
    expect(cs.body.items.filter((i) => JSON.stringify(i).includes(dir))).toEqual([]);
  });

  it("P7 mid-sync download: power loss while the laptop applies the phone's uploads; nothing partial, all converge", async () => {
    const w = await theWorld();
    const dir = "chaos/p7";
    await laptopPresent(w);
    await machineUp(w);
    const expected = new Map<string, string>();
    for (const c of ["chaos", dir, `${dir}/small`]) {
      const st = await w.s.dav.mkcol(`/${c}`);
      expect([201, 405]).toContain(st);
    }
    for (let i = 0; i < 30; i++) {
      const body = randomBytes(1024);
      const r = await w.s.dav.put(`/${dir}/small/d${String(i).padStart(3, "0")}.txt`, body);
      expect([201, 204]).toContain(r.status);
      expected.set(`${dir}/small/d${String(i).padStart(3, "0")}.txt`, sha256(body));
    }
    // The big one comes last: the laptop would have it before the small ones are up.
    const big = randomBytes(48 * 1024 * 1024);
    const put = await w.s.dav.put(`/${dir}/big.bin`, big);
    expect([201, 204]).toContain(put.status);
    expected.set(`${dir}/big.bin`, sha256(big));
    await step("P7: power loss while the laptop downloads", "A1 download and apply (state.md §6)", async () => {
      await waitFor("the laptop is applying the download (a sync temp file exists, the big file is not complete)", (seen) => {
        const tmp = syncTempFiles(w.laptop.spacePath);
        const have = localUnder(w.laptop.spacePath, dir);
        seen.value = { tmp: tmp.length, have: have.size };
        return tmp.length > 0 && have.get(`${dir}/big.bin`) !== expected.get(`${dir}/big.bin`) ? true : undefined;
      }, { timeoutMs: 30_000, intervalMs: 20 });
      await killLaptop(w.laptop);
      const have = localUnder(w.laptop.spacePath, dir);
      expect(have.get(`${dir}/big.bin`), "the kill landed before the big file was in place").toBeUndefined();
    });
    for (const [p, h] of localUnder(w.laptop.spacePath, dir)) expect(h, `${p} on the dead laptop`).toBe(expected.get(p));
    await w.laptop.start();
    await step("P7: the restarted laptop converges, never showing a partial file", "A1 restart (state.md §6)", async () => {
      await waitFor("the laptop has every acknowledged write", async (seen) => {
        const have = localUnder(w.laptop.spacePath, dir);
        for (const [p, h] of have) if (h !== expected.get(p)) throw new Error(`partial or wrong file on the laptop: ${p}`);
        seen.value = { have: have.size, daemon: (await w.laptop.control.status()).spaces };
        return have.size === expected.size ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 50 });
    });
    const files = await sameUnder(w, dir, 120_000);
    for (const [p, h] of files) expect(h, p).toBe(expected.get(p));
    await waitFor("no sync temp file left in the laptop's space", () => (syncTempFiles(w.laptop.spacePath).length === 0 ? true : undefined), { timeoutMs: 30_000 });
  });

  it("P3 power loss mid-turn and a restart at once on the same HOME: the laptop takes the session back, nothing lost", async () => {
    const w = await theWorld();
    const dir = "chaos/p3";
    await machineUp(w);
    await laptopPresent(w);
    const sid = await newSession(w, "p3");
    const tp = await w.phone.prompt(sid, ticksPrompt(dir, 60, 400));
    const run = await runningOn(w, sid, "laptop", dir, 3);
    const turn = await turnOf(w, sid, tp.prompt.promptId);
    const killed = await killLaptop(w.laptop);
    const atKill = ticksIn(localUnder(w.laptop.spacePath, dir), dir);
    expect(aliveIn(killed.groups), "nothing of the laptop survives the power loss").toEqual([]);
    const ss0 = await summary(w, sid);
    expect([ss0.lease?.holderDeviceId, ss0.lease?.epoch], "the router still believes the laptop runs it").toEqual([w.laptopId, run.epoch]);
    const oldExpiry = ss0.lease?.expiresAt as number;
    await w.laptop.start();
    await step("P3: the new instance ends the old lease; the laptop continues", "modes.md §2 Instances, §5.5; handoff.md §9, §2.2 A3", async () => {
      const lost = await cutWith(w, sid, turn.data.turnId, "lease_lost", HANDOFF_MS);
      // The new instance's hello ended it (CR-4), not the TTL: the dead process's lease had not expired yet.
      expect(lost.ts as number, "lease_lost before the old lease's expiresAt").toBeLessThan(oldExpiry);
      await continuedOn(w, sid, w.laptopId, run.epoch);
      await settled(w, sid, "laptop");
    });
    const back = await w.phone.prompt(sid, "fake:echo p3 after the restart");
    await settled(w, sid, "laptop");
    const files = await sameUnder(w, dir);
    const t = ticksIn(files, dir);
    expect(t.bad).toEqual([]);
    expect(t.regular).toEqual(atKill.regular);
    await checkSession(w, sid, [tp.prompt.promptId, back.prompt.promptId]);
    const lt = findTranscript(w.laptop.claudeConfigDir, sid);
    expect(writesIn(lt as string, dir), "the transcript keeps every write made before the power loss").toEqual(atKill.regular);
    await expectCleanFor(w, dir, sid, [files, localUnder(w.laptop.spacePath, dir), localUnder(w.machineRoot, dir)]);
  });

  it("P5 power loss mid-turn: paused(laptop_away) while dead; continues after the restart", async () => {
    const w = await theWorld();
    const dir = "chaos/p5";
    await machineUp(w);
    await laptopPresent(w);
    const sid = await newSession(w, "p5");
    const tp = await w.phone.prompt(sid, ticksPrompt(dir, 60, 400));
    const run = await runningOn(w, sid, "laptop", dir, 3);
    const turn = await turnOf(w, sid, tp.prompt.promptId);
    await killLaptop(w.laptop);
    const atKill = ticksIn(localUnder(w.laptop.spacePath, dir), dir);
    await step("P5: paused(laptop_away) once the laptop is offline; the machine never gets it", "modes.md §2, §3.1, §4", async () => {
      await waitFor("paused(laptop_away)", async (seen) => {
        const ss = await summary(w, sid);
        seen.value = ss;
        expect(ss.lease?.holderDeviceId ?? w.laptopId).toBe(w.laptopId);
        return ss.state === "paused" && ss.pausedReason === "laptop_away" ? true : undefined;
      }, { timeoutMs: 60_000, intervalMs: 500 });
    });
    // The point: the dead process's lease still stands when the new instance starts (modes.md §2 Instances).
    const before = await summary(w, sid);
    expect([before.lease?.holderDeviceId, before.lease?.epoch], "the old lease stands at the restart").toEqual([w.laptopId, run.epoch]);
    const oldExpiry = before.lease?.expiresAt as number;
    await w.laptop.start();
    const lost = await cutWith(w, sid, turn.data.turnId, "lease_lost", HANDOFF_MS);
    expect(lost.ts as number, "the new instance ended the old lease before its expiresAt (CR-4)").toBeLessThan(oldExpiry);
    await continuedOn(w, sid, w.laptopId, run.epoch);
    await settled(w, sid, "laptop");
    const back = await w.phone.prompt(sid, "fake:echo p5 after the restart");
    await settled(w, sid, "laptop");
    const ev = await w.phone.allEvents(sid);
    expect(ev.some((e) => e.deviceId === w.machineId), "the machine never ran the session").toBe(false);
    const files = await sameUnder(w, dir);
    const t = ticksIn(files, dir);
    expect(t.bad).toEqual([]);
    expect(t.regular).toEqual(atKill.regular);
    await checkSession(w, sid, [tp.prompt.promptId, back.prompt.promptId]);
    const lt = findTranscript(w.laptop.claudeConfigDir, sid);
    expect(writesIn(lt as string, dir)).toEqual(atKill.regular);
    await expectCleanFor(w, dir, sid, [files, localUnder(w.laptop.spacePath, dir)]);
  });

  it("P8a mid-handoff: power loss during the release flush of a cut turn; nothing partial or lost", async () => {
    const w = await theWorld();
    const dir = "chaos/p8a";
    await machineUp(w);
    await laptopPresent(w);
    const sid = await newSession(w, "p8a");
    const tp = await w.phone.prompt(sid, ticksPrompt(dir, 60, 300));
    const run = await runningOn(w, sid, "laptop", dir, 2);
    const turn = await turnOf(w, sid, tp.prompt.promptId);
    const bigHash = writeBig(w.laptop.spacePath, `${dir}/big.bin`, 64 * 1024 * 1024);
    const bigChunks = chunksOfFile(join(w.laptop.spacePath, `${dir}/big.bin`)).map((c) => c.sha256);
    const sleeping = w.laptop.control.power("will_sleep").then(
      () => "released",
      (e: unknown) => String(e),
    );
    const atKill = await step("P8a: power loss while the release flush uploads", "handoff.md §2.1 R4 (flush before R6)", async () => {
      await waitFor("the flush is uploading the big file and the laptop still holds the lease", async (seen) => {
        const ss = await summary(w, sid);
        const stored = await storedOf(w, bigChunks);
        seen.value = { lease: ss.lease, stored, of: bigChunks.length };
        return stored > 0 && ss.lease?.holderDeviceId === w.laptopId ? true : undefined;
      }, { timeoutMs: 30_000, intervalMs: 50 });
      await killLaptop(w.laptop);
      const ss = await summary(w, sid);
      expect(ss.lease?.holderDeviceId, "the kill landed before the release (R6)").toBe(w.laptopId);
      const stored = await storedOf(w, bigChunks);
      console.info(`[chaos] P8a: ${String(stored)} of ${String(bigChunks.length)} chunks of the big file stored at the kill`);
      expect(stored, "the kill landed before every chunk of the big file was stored").toBeLessThan(bigChunks.length);
      expect((await entriesUnder(w.phone, w.s.spaceNs, dir)).has(`${dir}/big.bin`), "the kill landed before the big file was committed").toBe(false);
      return ticksIn(localUnder(w.laptop.spacePath, dir), dir);
    });
    expect(await sleeping).not.toBe("released");
    await w.laptop.start();
    await step("P8a: the restarted laptop takes the session back and finishes the upload", "modes.md §2 Instances; handoff.md §9", async () => {
      await cutWith(w, sid, turn.data.turnId, "handoff", HANDOFF_MS).catch(() => cutWith(w, sid, turn.data.turnId, "lease_lost", HANDOFF_MS));
      await settled(w, sid, "laptop", HANDOFF_MS);
    });
    const back = await w.phone.prompt(sid, "fake:echo p8a after the restart");
    await settled(w, sid, "laptop");
    const files = await sameUnder(w, dir, 120_000);
    expect(files.get(`${dir}/big.bin`)).toBe(bigHash);
    const t = ticksIn(new Map([...files].filter(([p]) => !p.endsWith("big.bin"))), dir);
    expect(t.bad).toEqual([]);
    expect(t.regular).toEqual(atKill.regular);
    expect(run.ticks.regular.length).toBeGreaterThan(0);
    await checkSession(w, sid, [tp.prompt.promptId, back.prompt.promptId]);
    await expectCleanFor(w, dir, sid, [files, localUnder(w.laptop.spacePath, dir), localUnder(w.machineRoot, dir)]);
  });

  it("P8b the machine loses power mid-turn while the session stays on it after the wake: restarted, it continues there; then Switch to laptop", async () => {
    const w = await theWorld();
    const dir = "chaos/p8b";
    await laptopPresent(w);
    const sid = await newSession(w, "p8b");
    await lidCloses(w);
    const tp = await w.phone.prompt(sid, ticksPrompt(dir, 200, 300));
    await continueOnMachine(w.phone, sid, w.machineId);
    const onMachine = await runningOn(w, sid, "cloud", dir, 3);
    const turn = await turnOf(w, sid, tp.prompt.promptId);
    await lidOpens(w);
    const runnerProc = w.provider.current;
    if (runnerProc === null || runnerProc.pid === undefined) throw new Error("no runner process");
    await step("P8b: the session stays on the busy machine after the wake (no revoke); the machine dies then", "D-450 (modes.md §1); machine crash", async () => {
      // The busy machine keeps an active lease (no revoke at the wake) while its turn runs, and the router has the
      // prompt's transcript copy (a holder dying before it sent that copy is the gap "Not covered" names: no device can
      // give the next holder's copy the prompt id).
      await waitFor("the machine runs the turn under an active lease and the session offers Switch to laptop", async (seen) => {
        const ss = await summary(w, sid);
        const ev = await w.phone.allEvents(sid);
        const ended = turnEnded(ev, turn.data.turnId).length;
        const copy = ev.some((e) => e.type === "acp.update" && e.data.promptId === tp.prompt.promptId);
        seen.value = { state: ss.state, lease: ss.lease, canSwitchToLaptop: ss.canSwitchToLaptop, ended, copy };
        return ss.state === "running" && ss.lease?.holderDeviceId === w.machineId && ss.lease.status === "active" && ss.canSwitchToLaptop === true && ended === 0 && copy ? true : undefined;
      }, { timeoutMs: 30_000, intervalMs: 100 });
      signalGroups(groupsOf(runnerProc.pid as number), "SIGKILL");
      await runnerProc.wait();
    });
    const atKill = ticksIn(localUnder(w.machineRoot, dir), dir);
    await step("P8b: the crash moves nothing: the machine starts again and continues the session there", "D-450 (modes.md §1, §4), §5.5, §8; handoff.md §4", async () => {
      await cutWith(w, sid, turn.data.turnId, "lease_lost", EXPIRY_MS);
      await continuedOn(w, sid, w.machineId, onMachine.epoch, HANDOFF_MS);
      await settled(w, sid, "cloud", HANDOFF_MS);
      expect(w.provider.current, "a new runner process runs the session").not.toBe(runnerProc);
      const ev = await w.phone.allEvents(sid);
      expect(ev.filter((e) => e.type === "handoff" && (e.data.to as { deviceId?: string } | undefined)?.deviceId === w.laptopId && e.seq > turn.seq), "no move to the laptop").toEqual([]);
      await staysOnMachine(w, sid);
    });
    await step("P8b: Switch to laptop brings the session to the laptop", "bring-back (handoff.md §6)", async () => {
      await switchBack(w, sid);
      const ev = await w.phone.allEvents(sid);
      expect(ev.filter((e) => e.type === "handoff").at(-1)?.data).toMatchObject({ from: { deviceId: w.machineId }, to: { deviceId: w.laptopId }, reason: "bring_back" });
    });
    const back = await w.phone.prompt(sid, "fake:echo p8b back on the laptop");
    await settled(w, sid, "laptop");
    // The router and the laptop converge; the ticks the router took are on the laptop.
    const r = await waitFor("the laptop has every tick the router holds", async (seen) => {
      const rt = await routerUnder(w.phone, w.s.spaceNs, dir);
      const lt = localUnder(w.laptop.spacePath, dir);
      seen.value = { router: rt.size, laptop: lt.size };
      return rt.size === lt.size && [...rt].every(([p, h]) => lt.get(p) === h) ? rt : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 1_000 });
    const t = ticksIn(r, dir);
    expect(t.bad).toEqual([]);
    expect(t.regular.every((n) => atKill.regular.includes(n)), "no tick from nowhere").toBe(true);
    expect(t.regular).toEqual(t.regular.map((_, i) => i + 1));
    await checkSession(w, sid, [tp.prompt.promptId, back.prompt.promptId], "laptop", { killedMachine: true });
  });

  it("P2 SIGSTOP mid-turn past the lease timeout, then SIGCONT: the session waits, one Continue moves it to the machine with every file; the woken laptop stops", async () => {
    const w = await theWorld();
    const dir = "chaos/p2";
    await laptopPresent(w);
    const sid = await newSession(w, "p2");
    const tp = await w.phone.prompt(sid, ticksPrompt(dir, 120, 1_500));
    const run = await runningOn(w, sid, "laptop", dir, 3);
    const turn = await turnOf(w, sid, tp.prompt.promptId);
    // The machine finds the message in the conversation then. One that is not there yet runs once more from its start
    // (cut-reply.test.ts, R3), and these 120 files take three minutes.
    await waitFor("the message is in the hub's conversation", async () => {
      const ev = await w.phone.allEvents(sid);
      return ev.some((e) => e.type === "acp.update" && e.data.promptId === tp.prompt.promptId) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    const frozen = freezeLaptop(w.laptop);
    const atFreeze = ticksIn(localUnder(w.laptop.spacePath, dir), dir);
    // state.md §8.2 compares each edit's write time with the laptop's last acknowledged renew.
    const writtenAt = new Map(atFreeze.regular.map((n) => [n, statSync(join(w.laptop.spacePath, dir, tickName(n))).mtimeMs]));
    let thawed = false;
    try {
      // The router's last accepted renew of the frozen laptop's lease (expiresAt - leaseTtlMs), read once a renew the
      // laptop sent just before the freeze has arrived. The laptop's last acknowledged renew is no later.
      await sleep(2_000);
      const held = (await summary(w, sid)).lease;
      expect(held?.holderDeviceId, "the frozen laptop still holds the lease").toBe(w.laptopId);
      const lastRenew = Number(held?.expiresAt) - DEFAULTS.leaseTtlMs;
      expect(Number.isFinite(lastRenew), "the lease's expiresAt").toBe(true);
      console.info(`[chaos] P2: ticks written at ${JSON.stringify([...writtenAt])}; the router's last renew at ${lastRenew}`);
      const expiry = await step("P2: frozen past the lease timeout, the router expires the lease", "modes.md §5.5 expiry; handoff.md §4", () => cutWith(w, sid, turn.data.turnId, "lease_lost", EXPIRY_MS));
      expect(expiry.epoch).toBe(run.epoch);
      await step("P2: after one Continue the machine goes on while the laptop is still frozen", "modes.md §4.1 (run-on, D-452); handoff.md §4, §2.2", async () => {
        await continueOnMachine(w.phone, sid, w.machineId);
        await continuedOn(w, sid, w.machineId, run.epoch);
        await settled(w, sid, "cloud", HANDOFF_MS);
      });
      const atExpiry = ticksIn(await routerUnder(w.phone, w.s.spaceNs, dir), dir);
      expect(atExpiry.regular.every((n) => atFreeze.regular.includes(n))).toBe(true);
      expect(ticksIn(localUnder(w.machineRoot, dir), dir).regular).toEqual(atExpiry.regular);
      thawLaptop(w.laptop, frozen);
      thawed = true;
      const lostSeq = expiry.seq;
      await step("P2: the woken laptop stops: its agent exits, it writes at most the tick already due", "modes.md §5.5 self-fence; state.md §8.2", async () => {
        await waitFor("the woken laptop's agent stopped", () => (aliveIn(frozen.agents.map((p) => p.pgid)).length === 0 ? true : undefined), { timeoutMs: 30_000 });
        const after = ticksIn(localUnder(w.laptop.spacePath, dir), dir);
        const all = new Set([...after.regular, ...after.conflicts.values()]);
        const extra = [...all].filter((n) => !atFreeze.regular.includes(n));
        expect(extra.length, `ticks the woken laptop wrote: ${extra.join(", ")}`).toBeLessThanOrEqual(1);
        // The daemon's own log (config.md §3): on wake the laptop learns of the loss by its own fence (§5.5) or from the
        // lease.lost {expired} the router sent while it was frozen, whichever it reads first (as in S1b); both stop the
        // agent, and the lease manager logs either before the session stops.
        const how = await waitFor("the daemon logged how it lost the lease", () => {
          for (const line of readFileSync(join(w.laptop.home, ".lunafold", "logs", "daemon.log"), "utf8").split("\n")) {
            if (!line.includes(sid)) continue;
            let r: { msg?: string; component?: string; sessionId?: string };
            try {
              r = JSON.parse(line) as typeof r;
            } catch {
              continue; // a line the daemon is still writing
            }
            if (r.component === "leases" && r.sessionId === sid && (r.msg === "lease self-fenced" || r.msg === "lease lost")) return r.msg;
          }
          return undefined;
        }, { timeoutMs: 5_000 });
        console.info(`[chaos] P2: the woken laptop logged "${how}"`);
      });
      await w.laptop.waitConnected();
      await laptopPresent(w);
      await step("P2: the session stays on the machine; Switch to laptop brings it back", "D-450 (modes.md §1); handoff.md §5, §6, §9", async () => {
        await staysOnMachine(w, sid);
        await switchBack(w, sid);
      });
      const back = await w.phone.prompt(sid, "fake:echo p2 after the wake");
      await settled(w, sid, "laptop");
      const files = await sameUnder(w, dir);
      const t = ticksIn(files, dir);
      expect(t.bad).toEqual([]);
      // The new holder's versions stay current (state.md §8.2): what the router had at the expiry stays, and a tick the
      // fenced laptop committed later is a regular file only if it was written before its last acknowledged renew (no
      // later than the router's last renew); every later one is a conflict copy ...
      expect(atExpiry.regular.filter((n) => !t.regular.includes(n)), "the router's ticks at the expiry").toEqual([]);
      const lateRegular = t.regular.filter((n) => !atExpiry.regular.includes(n) && !((writtenAt.get(n) ?? Infinity) <= lastRenew));
      expect(lateRegular, "regular ticks the fenced laptop wrote after its last renew").toEqual([]);
      // ... and nothing it wrote is lost: every tick is a file or a conflict copy.
      const kept = new Set([...t.regular, ...t.conflicts.values()]);
      expect(atFreeze.regular.filter((n) => !kept.has(n)), "ticks lost").toEqual([]);
      // The warning reaches the phone with the laptop's next device.status (a lease change or the 60 s status tick).
      if (t.conflicts.size > 0) {
        await waitFor("the phone shows lease_lost_edits", async () => ((await warnings(w)).some((x) => x.code === "lease_lost_edits") ? true : undefined), { timeoutMs: HANDOFF_MS, intervalMs: 1_000 });
      }
      const events = await checkSession(w, sid, [tp.prompt.promptId, back.prompt.promptId]);
      expect(lateEvents(events, w.laptopId, run.epoch, lostSeq), "events of the fenced epoch after lease_lost").toEqual([]);
      expect(agentTexts(events)).not.toContain(finishedText(dir));
      // Nor did the woken agent write it locally: no assistant record of the laptop's transcript says it (the prompt
      // itself quotes the text).
      const lt = findTranscript(w.laptop.claudeConfigDir, sid);
      const said = readFileSync(lt as string, "utf8").split("\n").filter((l) => l.trim() !== "").map((l) => JSON.parse(l) as { type?: string; message?: { content?: unknown } });
      expect(said.filter((r) => r.type === "assistant" && JSON.stringify(r.message?.content ?? null).includes(finishedText(dir))), "assistant records of the finished turn").toEqual([]);
    } finally {
      if (!thawed) thawLaptop(w.laptop, frozen);
    }
  });
});
