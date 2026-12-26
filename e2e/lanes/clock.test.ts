// Lane "clock" (docs/integration/nightly.md): a device whose clock is wrong, or jumps, loses nothing. Files go both ways
// and the newest text stays, a conversation goes to the server and comes back whole, and a session never has two
// holders. The lane builds its own `lunafold` with the clock of clock.go in it: the router runs on this computer too, so
// moving the computer's clock would move both and show nothing.
import { execFile } from "node:child_process";
import { existsSync, readFileSync, statSync, utimesSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { beforeAll, describe, expect, it } from "vitest";
import { E2E_ROOT, REPO_ROOT } from "../src/paths.ts";
import { findTranscript } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { local, writeAt } from "../chaos/lib/files-world.ts";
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
import { ask, chance, expectFiles, known, laneGate, restartServer, serverTakesOver, type Side } from "./lib/lane.ts";

const TWO_DAYS_MS = 2 * 24 * 3_600_000;

const { env, binaries } = await laneGate();
const lunafold = join(env.stateDir, "bin", "lunafold-clock");
const app = join(REPO_ROOT, "app");
const overlay = join(env.stateDir, "clock-overlay.json");
writeFileSync(overlay, JSON.stringify({ Replace: { [join(app, "cmd/lunafold/lane_clock.go")]: join(E2E_ROOT, "lanes/clock.go") } }));
await promisify(execFile)("go", ["build", "-overlay", overlay, "-o", lunafold, "./cmd/lunafold"], { cwd: app, timeout: 600_000 });

describe("a wrong clock", () => {
  const stack = useStack(() => startStack({ env, binaries: { ...binaries, lunafold } }));
  recoverAfterFailure(stack);
  const pick = chance("clock");
  let w: World;

  beforeAll(async () => {
    w = await makeWorld(stack());
  });

  const root = (side: Side): string => (side === "laptop" ? w.laptop.spacePath : w.machineRoot);
  const clockFile = (side: Side): string => join(side === "laptop" ? w.laptop.home : w.runner.home, "clock-offset-ms");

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

  /** Moves the clock of the running laptop, and waits until the laptop has looked at it, which it says in its output. */
  async function moveLaptopClock(offsetMs: number): Promise<void> {
    const log = join(w.s.logsDir, "daemon.log");
    const from = statSync(log).size;
    writeFileSync(clockFile("laptop"), String(offsetMs));
    await waitFor(`the laptop sees its clock ${offsetMs} ms off`, () => (readFileSync(log).subarray(from).includes(`"offsetMs":${offsetMs}}`) ? true : undefined), { timeoutMs: 30_000 });
  }

  /** Why a device's last upload failed, by its own log: `what` is the log's word for files or for conversations. */
  function lastRefusal(side: Side, what: "sync round failed" | "agent state sync failed"): string | null {
    const log = side === "laptop" ? join(w.laptop.home, ".lunafold", "logs", "daemon.log") : join(w.s.logsDir, "runner.log");
    return [...readFileSync(log, "utf8").matchAll(new RegExp(`"${what}".*"err":"(\\w+)"`, "g"))].at(-1)?.[1] ?? null;
  }

  /** A file from each side and one that both change in turn, each with the time of the clock of its device. */
  async function filesBothWays(dir: string, offsets: Record<Side, number>): Promise<void> {
    const save = (side: Side, name: string, text: string): void => {
      writeAt(root(side), `${dir}/${name}`, text);
      const at = (Date.now() + offsets[side]) / 1000;
      utimesSync(local(root(side), `${dir}/${name}`), at, at);
    };
    save("laptop", "from-laptop.md", "from the laptop");
    save("cloud", "from-server.md", "from the server");
    for (const [i, side] of (["laptop", "cloud", "laptop", "cloud"] as const).entries()) {
      const text = `text ${i + 1}`;
      const other = side === "laptop" ? "cloud" : "laptop";
      save(side, "both.md", text);
      await waitFor(`${text} is on the ${other}`, (seen) => {
        const p = local(root(other), `${dir}/both.md`);
        const there = existsSync(p) ? readFileSync(p, "utf8") : null;
        seen.value = { there, refusal: lastRefusal(side, "sync round failed") };
        return there === text ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    }
    await expectFiles(w, dir, ["both.md", "from-laptop.md", "from-server.md"]);
    expect(readFileSync(local(root("laptop"), `${dir}/both.md`), "utf8"), "the newest text stays").toBe("text 4");
  }

  /** Waits until the router has the conversation of `sid` up to `text`, which `side` sends: the next machine needs it. */
  async function routerHas(sid: string, side: Side, text: string): Promise<void> {
    await waitFor(`the router has the conversation up to "${text}"`, async (seen) => {
      const res = await fetch(`${w.phone.url}/v1/ns/agt_claude/file?path=sessions/${sid}/transcript.jsonl`, { headers: { authorization: `Bearer ${w.laptop.deviceToken()}` }, signal: AbortSignal.timeout(30_000) });
      const stored = await res.text();
      seen.value = { status: res.status, refusal: lastRefusal(side, "agent state sync failed") };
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
        await filesBothWays(`${dir}/files`, offsets);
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
      await filesBothWays(`${dir}-files`, { laptop: offset, cloud: 0 });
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
    await filesBothWays(`${dir}-files`, { laptop: -105_000, cloud: 0 });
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
  known("a laptop that connected two days ahead sends no file once its clock is put right, until it connects again", /text 1 is on the cloud.*"internal"/s, async () => {
    await startWithClocks({ laptop: TWO_DAYS_MS, cloud: 0 });
    const dir = "clock/put-right";
    const { sid, promptId } = await longReply(dir, 40, 500);
    await sleep(pick() * 5_000);
    await moveLaptopClock(0);
    await settled(w, sid, "laptop");
    await filesBothWays(`${dir}-files`, { laptop: 0, cloud: 0 });
    await goesOn(sid, dir, promptId, Array.from({ length: 40 }, (_, i) => i + 1));
  });
});
