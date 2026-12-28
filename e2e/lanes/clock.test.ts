// Lane "clock" (docs/integration/nightly.md): a device whose clock is wrong, or jumps, loses nothing. Files go both ways
// and the newest text stays, and a conversation goes to the other device and comes back whole: one that somebody types
// between two computers, and with sessions of our own one that goes to the server, which never has two holders. The lane
// builds its own `lunafold` with the clock of clock.go in it: the router runs on this computer too, so moving the
// computer's clock would move both and show nothing.
import { execFile } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, statSync, utimesSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { beforeAll, describe, expect, it } from "vitest";
import type { Laptop } from "../src/instances.ts";
import { E2E_ROOT, REPO_ROOT } from "../src/paths.ts";
import { sessionsOn } from "../src/position.ts";
import { findTranscript } from "../src/scenario.ts";
import { serverHolds } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { comesTo, knownAt, talks, withReplies } from "../src/talk.ts";
import { conversations, heard, sessionFiles, TypedClaude } from "../src/typed.ts";
import { useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { converged, local, sides, writeAt, type World as Files } from "../chaos/lib/files-world.ts";
import { turnSpans } from "../chaos/lib/network-checks.ts";
import { waitTurnStarted } from "../chaos/lib/network-stack.ts";
import {
  checkSession,
  EXPIRY_MS,
  laptopPresent,
  localUnder,
  machineUp,
  makeWorld,
  newSession,
  sameUnder,
  settled,
  SYNC_MS,
  tickName,
  ticksIn,
  ticksPrompt,
  tickText,
  writesIn,
  type World,
} from "../chaos/lib/power-world.ts";
import { recoverAfterFailure } from "../chaos/lib/recover.ts";
import { ask, chance, expectFiles, laneGate, restartServer, serverTakesOver, type Side } from "./lib/lane.ts";

const TWO_DAYS_MS = 2 * 24 * 3_600_000;
/** So soon a message goes through again after a lease that ran out (test/typed-sessions.test.ts). */
const FREE_MS = 15_000;

const { env, binaries } = await laneGate();
const lunafold = join(env.stateDir, "bin", "lunafold-clock");
const app = join(REPO_ROOT, "app");
const overlay = join(env.stateDir, "clock-overlay.json");
mkdirSync(env.stateDir, { recursive: true }); // the first run in a fresh folder
writeFileSync(overlay, JSON.stringify({ Replace: { [join(app, "cmd/lunafold/lane_clock.go")]: join(E2E_ROOT, "lanes/clock.go") } }));
await promisify(execFile)("go", ["build", "-overlay", overlay, "-o", lunafold, "./cmd/lunafold"], { cwd: app, timeout: 600_000 });

/** A device whose clock is `offset` ms off. */
interface Dev {
  name: string;
  root: string;
  offset: number;
  /** Its own log. */
  log: string;
}

/** Where a device looks how wrong its clock is (clock.go). */
const clockFileIn = (home: string): string => join(home, "clock-offset-ms");

/** Why a device's last upload failed, by its own log: `what` is the log's word for files or for conversations. */
const lastRefusal = (log: string, what: "sync round failed" | "agent state sync failed"): string | null =>
  [...readFileSync(log, "utf8").matchAll(new RegExp(`"${what}".*"err":"(\\w+)"`, "g"))].at(-1)?.[1] ?? null;

/** Moves the clock of a running computer, and waits until the computer has looked at it, which it says in its output `log`. */
async function moveClock(l: Laptop, log: string, offsetMs: number): Promise<void> {
  const from = statSync(log).size;
  writeFileSync(clockFileIn(l.home), String(offsetMs));
  await waitFor(`the laptop sees its clock ${offsetMs} ms off`, () => (readFileSync(log).subarray(from).includes(`"offsetMs":${offsetMs}}`) ? true : undefined), { timeoutMs: 30_000 });
}

/**
 * A file from each device and one that both change in turn, each with the time of the clock of its device. The newest text
 * is the last one, whatever its date says. Returns the files.
 */
async function filesBothWays(dir: string, one: Dev, two: Dev): Promise<string[]> {
  const save = (d: Dev, name: string, text: string): void => {
    writeAt(d.root, `${dir}/${name}`, text);
    const at = (Date.now() + d.offset) / 1000;
    utimesSync(local(d.root, `${dir}/${name}`), at, at);
  };
  for (const d of [one, two]) save(d, `from-${d.name}.md`, `from the ${d.name}`);
  for (const [i, from, to] of [[1, one, two], [2, two, one], [3, one, two], [4, two, one]] as const) {
    const text = `text ${i}`;
    save(from, "both.md", text);
    await waitFor(`${text} is on the ${to.name}`, (seen) => {
      const p = local(to.root, `${dir}/both.md`);
      const there = existsSync(p) ? readFileSync(p, "utf8") : null;
      seen.value = { there, refusal: lastRefusal(from.log, "sync round failed") };
      return there === text ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  }
  expect(readFileSync(local(one.root, `${dir}/both.md`), "utf8"), "the newest text stays").toBe("text 4");
  return ["both.md", ...[one, two].map((d) => `from-${d.name}.md`)].sort();
}

describe.skipIf(!sessionsOn)("a wrong clock", () => {
  const stack = useStack(() => startStack({ env, binaries: { ...binaries, lunafold } }));
  recoverAfterFailure(stack);
  const pick = chance("clock");
  let w: World;

  beforeAll(async () => {
    w = await makeWorld(stack());
  });

  const root = (side: Side): string => (side === "laptop" ? w.laptop.spacePath : w.machineRoot);
  const clockFile = (side: Side): string => clockFileIn(side === "laptop" ? w.laptop.home : w.runner.home);
  const logOf = (side: Side): string => (side === "laptop" ? join(w.laptop.home, ".lunafold", "logs", "daemon.log") : join(w.s.logsDir, "runner.log"));

  /**
   * Both devices with their clocks `offsets` off, from their first look on. The laptop starts again, so that it connects
   * with this clock; the server does when its clock was another.
   */
  async function startWithClocks(offsets: Record<Side, number>): Promise<void> {
    await w.laptop.stop();
    writeFileSync(clockFile("laptop"), String(offsets.laptop));
    await w.laptop.start();
    await laptopPresent(w);
    const now = existsSync(clockFile("cloud")) ? Number(readFileSync(clockFile("cloud"), "utf8")) : 0;
    if (now === offsets.cloud) await machineUp(w);
    else await restartServer(w, () => writeFileSync(clockFile("cloud"), String(offsets.cloud)));
  }

  const moveLaptopClock = (offsetMs: number): Promise<void> => moveClock(w.laptop, join(w.s.logsDir, "daemon.log"), offsetMs);

  async function bothWays(dir: string, offsets: Record<Side, number>): Promise<void> {
    const [laptop, cloud] = (["laptop", "cloud"] as const).map((side) => ({ name: side, root: root(side), offset: offsets[side], log: logOf(side) }));
    await expectFiles(w, dir, await filesBothWays(dir, laptop!, cloud!));
  }

  /** Waits until the router has the conversation of `sid` up to `text`, which `side` sends: the next machine needs it. */
  async function routerHas(sid: string, side: Side, text: string): Promise<void> {
    await waitFor(`the router has the conversation up to "${text}"`, async (seen) => {
      const res = await fetch(`${w.phone.url}/v1/ns/agt_claude/file?path=sessions/${sid}/transcript.jsonl`, { headers: { authorization: `Bearer ${w.laptop.deviceToken()}` }, signal: AbortSignal.timeout(30_000) });
      const stored = await res.text();
      seen.value = { status: res.status, refusal: lastRefusal(logOf(side), "agent state sync failed") };
      return res.status === 200 && stored.includes(text) ? true : undefined;
    }, { timeoutMs: 45_000, intervalMs: 500 });
  }

  /** One conversation: asked on the laptop, on the server and on the laptop again. The router has it after each answer. */
  async function conversationThereAndBack(dir: string): Promise<void> {
    const sid = await newSession(w, dir);
    const prompts: string[] = [];
    for (const [i, side] of (["laptop", "cloud", "laptop"] as const).entries()) {
      const answer = `answer ${i + 1} of ${dir}`;
      prompts.push(await ask(w, sid, side, `fake:write ${dir}/answer-${i + 1}.md ${answer}\nfake:echo ${answer}`));
      await routerHas(sid, side, answer);
    }
    await checkSession(w, sid, prompts);
    await expectFiles(w, dir, ["answer-1.md", "answer-2.md", "answer-3.md"]);
  }

  for (const side of ["laptop", "cloud"] as const) {
    for (const [when, offset] of [["ahead", TWO_DAYS_MS], ["behind", -TWO_DAYS_MS]] as const) {
      const name = `${side === "laptop" ? "laptop" : "server"} two days ${when}`;
      const dir = `clock/${name.replaceAll(" ", "-")}`;
      const offsets = { laptop: 0, cloud: 0, [side]: offset };
      it(`${name}: files go both ways and the newest text stays`, async () => {
        await startWithClocks(offsets);
        await bothWays(`${dir}/files`, offsets);
      });
      it(`${name}: a conversation goes to the server and comes back whole`, () => conversationThereAndBack(`${dir}/talk`));
    }
  }

  /** A long reply runs on the laptop: `n` small files, one every `everyMs`. */
  async function longReply(dir: string, n: number, everyMs: number): Promise<{ sid: string; promptId: string }> {
    const sid = await newSession(w, dir);
    const { prompt } = await w.phone.prompt(sid, ticksPrompt(dir, n, everyMs));
    await waitTurnStarted(w.phone, sid, prompt.promptId);
    await waitFor("the reply writes its files", () => (ticksIn(localUnder(root("laptop"), dir), dir).regular.length >= 2 ? true : undefined), { timeoutMs: 30_000, intervalMs: 50 });
    return { sid, promptId: prompt.promptId };
  }

  /**
   * After the clock moved, the session goes on at the laptop: every message ran once, one device after the other, and
   * each file that the agent wrote (`wrote`, by number) is on every side. What it wrote after the last renewal of a lease
   * that ended is there as a conflict copy (state.md §8.2). Returns how many are.
   */
  async function goesOn(sid: string, dir: string, promptId: string, wrote: number[]): Promise<number> {
    const next = await ask(w, sid, "laptop", `fake:echo and on after ${dir}`);
    turnSpans(await checkSession(w, sid, [promptId, next]));
    const ticks = ticksIn(await sameUnder(w, dir), dir);
    expect(ticks.bad).toEqual([]);
    expect([...new Set([...ticks.regular, ...ticks.conflicts.values()])].sort((a, b) => a - b), "the files that the agent wrote").toEqual(wrote);
    return ticks.conflicts.size;
  }

  // The laptop gives a session up when its clock passes the end of the lease, so the reply is cut and goes on.
  for (const [name, offset] of [["two days", TWO_DAYS_MS], ["45 s", 45_000], ["60 s", 60_000]] as const) {
    it(`the laptop's clock jumps ${name} forward while a reply runs`, async () => {
      await startWithClocks({ laptop: 0, cloud: 0 });
      const dir = `clock/forward-${offset}`;
      const { sid, promptId } = await longReply(dir, 40, 500);
      await sleep(pick() * 5_000);
      await moveLaptopClock(offset);
      await settled(w, sid, "laptop", EXPIRY_MS);
      const cut = turnSpans(await w.phone.allEvents(sid)).find((s) => s.promptId === promptId);
      expect(cut?.stopReason, "the laptop gave the session up").toBe("lease_lost");
      await goesOn(sid, dir, promptId, writesIn(findTranscript(w.laptop.claudeConfigDir, sid) as string, dir));
      await bothWays(`${dir}-files`, { laptop: offset, cloud: 0 });
    });
  }

  it("the laptop's clock goes back by 45 s and by 60 s while a reply runs, and nothing is cut", async () => {
    await startWithClocks({ laptop: 0, cloud: 0 });
    const dir = "clock/back";
    const { sid, promptId } = await longReply(dir, 60, 500);
    await sleep(pick() * 5_000);
    await moveLaptopClock(-45_000);
    await sleep(pick() * 5_000);
    await moveLaptopClock(-105_000);
    await settled(w, sid, "laptop");
    expect(await goesOn(sid, dir, promptId, Array.from({ length: 60 }, (_, i) => i + 1)), "conflict copies").toBe(0);
    await bothWays(`${dir}-files`, { laptop: -105_000, cloud: 0 });
  });

  it("the laptop's clock goes back by 60 s inside its lease and its network goes: it stops before the server goes on", async () => {
    await startWithClocks({ laptop: 0, cloud: 0 });
    const dir = "clock/two-holders";
    const { sid, promptId } = await longReply(dir, 300, 400);
    await routerHas(sid, "laptop", tickText(dir, 2));
    await moveLaptopClock(-60_000);
    await w.laptop.control.network(false);
    await serverTakesOver(w, sid);
    const wrote = ticksIn(localUnder(root("laptop"), dir), dir).regular;
    const lastWrite = Math.max(...wrote.map((i) => statSync(local(root("laptop"), `${dir}/${tickName(i)}`)).mtimeMs));
    const next = (await w.phone.allEvents(sid)).find((e) => e.type === "turn.started" && e.deviceId === w.machineId);
    expect(lastWrite, "the laptop's agent stopped before the server's began").toBeLessThan(Number(next?.ts));
    await w.laptop.control.network(true);
    await w.laptop.waitConnected();
    await goesOn(sid, dir, promptId, wrote);
  });

  // As when the time service corrects a laptop that woke with a wrong clock.
  it("a laptop that connected two days ahead has its clock put right: its files still go", async () => {
    await startWithClocks({ laptop: TWO_DAYS_MS, cloud: 0 });
    const dir = "clock/put-right";
    const { sid, promptId } = await longReply(dir, 40, 500);
    await sleep(pick() * 5_000);
    await moveLaptopClock(0);
    await settled(w, sid, "laptop");
    await bothWays(`${dir}-files`, { laptop: 0, cloud: 0 });
    await goesOn(sid, dir, promptId, Array.from({ length: 40 }, (_, i) => i + 1));
  });
});

/**
 * As people get it: two computers, of which one has a wrong clock. Claude reads the same clock, so the lines
 * of the conversation have its dates too. A copy that has more counts, never one with a newer date. Then a server with one,
 * which has files only.
 */
describe.skipIf(sessionsOn)("a wrong clock, and a conversation that somebody types", () => {
  const stack = useStack(() => startStack({ env, binaries: { ...binaries, lunafold } }));
  recoverAfterFailure(stack);
  const pick = chance("typed clock");
  const FOLDER = "clock";
  let f: Files;
  let a: Laptop;
  let b: Laptop;
  let offset = 0;

  beforeAll(async () => {
    f = await sides(stack());
    [a, b] = [f.laptop, f.s.moreLaptops[0]!];
    writeAt(f.laptopRoot, `${FOLDER}/README.md`, "the folder of the conversations\n");
    await converged(f, "the folder is on both computers", (t) => t.size === 1, undefined, FOLDER);
  });

  /** The first computer's clock is `ms` off from its first look on. */
  async function startWithClock(ms: number): Promise<void> {
    if (a.daemon?.running === true) await a.stop();
    writeFileSync(clockFileIn(a.home), String((offset = ms)));
    await a.start();
    await a.waitConnected();
  }

  async function jump(ms: number): Promise<void> {
    await moveClock(a, join(f.s.logsDir, "daemon.log"), ms);
    offset = ms;
  }

  const dev = (l: Laptop, name: string, off: number): Dev => ({ name, root: l.spacePath, offset: off, log: join(l.home, ".lunafold", "logs", "daemon.log") });

  async function bothWays(dir: string): Promise<void> {
    const files = await filesBothWays(dir, dev(a, "laptop", offset), dev(b, "other", 0));
    const there = await converged(f, `${dir} is the same on every side`, (t) => t.size === files.length, undefined, dir);
    expect([...there.keys()].sort(), "every file and no conflict copy").toEqual(files.map((name) => `${dir}/${name}`));
  }

  /** Both computers have the conversation with exactly these messages, and no other one that begins as it does. */
  function same(sid: string, said: string[]): void {
    for (const l of [a, b]) expect(conversations("claude", l).filter((c) => c.said[0] === said[0]).map((c) => [c.sid, c.said]), `the conversation on ${l.o.deviceName}`).toEqual([[sid, said]]);
  }

  /**
   * It goes on at the other computer and comes back. `cut`: a jump ended the lease of the last reply here, and it runs out at
   * the hub. From then on the hub holds a message there back until this computer has said that it has no more words (D-1098),
   * which takes a moment. Each try is a new window: none goes on without them.
   */
  async function thereAndBack(sid: string, said: string[], cut = false): Promise<void> {
    for (const [from, to] of [[a, b], [b, a]] as const) {
      const text = `${said[0]}, and on at ${to.o.deviceName}`;
      await comesTo(f.phone, "claude", sid, from, to);
      await waitFor(`"${text}" goes through`, (seen) => talks("claude", to, FOLDER, [text], sid).catch((e: Error) => {
        if (!cut || from !== a || !e.message.includes(`are still on ${a.o.deviceName}.`)) throw e;
        seen.value = e.message;
        return undefined;
      }), { timeoutMs: FREE_MS });
      said.push(...withReplies(text));
    }
    await comesTo(f.phone, "claude", sid, a, b);
    same(sid, said);
  }

  for (const [when, ms] of [["ahead", TWO_DAYS_MS], ["behind", -TWO_DAYS_MS]] as const) {
    it(`a computer two days ${when}: files go both ways and the newest text stays`, async () => {
      await startWithClock(ms);
      await bothWays(`files-${when}`);
    });
    it(`a computer two days ${when}: a conversation goes to the other computer and comes back whole`, async () => {
      const first = `begun two days ${when}`;
      await thereAndBack(await talks("claude", a, FOLDER, [first]), withReplies(first));
    });
  }

  for (const [name, longer, ms] of [["the longer copy is on the other computer", "b", TWO_DAYS_MS], ["the longer copy is on the computer that is two days behind", "a", -TWO_DAYS_MS]] as const) {
    it(`${name}, the shorter one has the newer date: the longer one counts`, async () => {
      await startWithClock(ms);
      const first = `short and long ${longer}`;
      const sid = await talks("claude", a, FOLDER, [first]);
      await comesTo(f.phone, "claude", sid, a, b);
      const [long, short] = longer === "a" ? [a, b] : [b, a];
      await short.stop();
      const more = ["one more", "and another one"].map((text) => `${first}, ${text}`);
      await talks("claude", long, FOLDER, more, sid);
      const [date, newer] = [long, short].map((l) => statSync(sessionFiles("claude", l).get(sid)!).mtimeMs) as [number, number];
      if (newer <= date) {
        const at = (date + 3_600_000) / 1000; // it was looked at after the other one went on
        utimesSync(sessionFiles("claude", short).get(sid)!, at, at);
      }
      await short.start();
      await comesTo(f.phone, "claude", sid, long, short);
      same(sid, withReplies(first, ...more));
    });
  }

  for (const [name, jumps] of [["two days forward", [TWO_DAYS_MS]], ["45 s forward", [45_000]], ["60 s forward", [60_000]], ["back by 45 s, then by 60 s more", [-45_000, -105_000]]] as const) {
    it(`the clock jumps ${name} in a typed reply: nothing is lost, and nothing becomes two`, async () => {
      await startWithClock(0);
      const said = withReplies(`before it jumps ${name}`);
      const sid = await talks("claude", a, FOLDER, [said[0]!]);
      await comesTo(f.phone, "claude", sid, a, b);
      const t = await TypedClaude.open(a, FOLDER, sid);
      try {
        const text = `it jumps ${name}`;
        expect(await t.begins(text)).toBeNull();
        // The reply calls a tool every second, long enough that its lease is renewed after the last jump.
        const at = jumps.map((_, i) => 1 + Math.floor((i + pick()) * 5));
        for (let i = 0; i < 30; i++) {
          if (at.includes(i)) await jump(jumps[at.indexOf(i)]!);
          await t.calls(`step ${i}`);
          await sleep(1_000);
        }
        await t.ends(heard(text));
        await t.exit();
        said.push(...withReplies(text));
      } finally {
        t.kill();
      }
      expect(knownAt("claude", a, sid)).toEqual(said);
      await thereAndBack(sid, said, jumps[0] > 0);
      await bothWays(`files-${jumps.join("-")}`);
    });
  }

  // As when the time service corrects a computer that woke with a wrong clock.
  it("a computer that connected two days ahead has its clock put right: its files and conversations still go", async () => {
    await startWithClock(TWO_DAYS_MS);
    const first = "said two days ahead";
    const sid = await talks("claude", a, FOLDER, [first]);
    await jump(0);
    await thereAndBack(sid, withReplies(first));
    await bothWays("files-put-right");
  });

  it("a conversation that came while the clock was ahead goes on here once the clock is put right", async () => {
    await startWithClock(TWO_DAYS_MS);
    const said = withReplies("came two days ahead");
    const sid = await talks("claude", b, FOLDER, [said[0]!]);
    await comesTo(f.phone, "claude", sid, b, a);
    await jump(0);
    const text = `${said[0]}, and on at ${a.o.deviceName}`;
    await talks("claude", a, FOLDER, [text], sid);
    said.push(...withReplies(text));
    await comesTo(f.phone, "claude", sid, a, b);
    same(sid, said);
  });

  for (const [when, ms] of [["ahead", TWO_DAYS_MS], ["behind", -TWO_DAYS_MS]] as const) {
    it(`a server two days ${when}: files go both ways and the newest text stays`, async () => {
      await startWithClock(0);
      await serverHolds(f.s, FOLDER);
      await restartServer(f, () => writeFileSync(clockFileIn(f.runner.home), String(ms)));
      const log = join(f.s.logsDir, "runner.log");
      expect(readFileSync(log, "utf8"), "the server looks at its clock").toContain(`"offsetMs":${ms}}`);
      const dir = `server-${when}`;
      await expectFiles(f, dir, await filesBothWays(dir, dev(a, "laptop", 0), { name: "server", root: f.machineRoot, offset: ms, log }));
    });
  }
});
