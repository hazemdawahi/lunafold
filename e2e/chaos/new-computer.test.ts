// A new computer gets everything back while everything goes wrong (state.md §7.2, §13.7, §13.8; agents.md §5.1): its
// daemon is killed at twenty random moments of the first copy, its line is cut for a minute, and the hub starts again in
// the middle. Each time it goes on where it was. The end is as if nothing had happened: the same files, sessions, setup
// and tools, nothing sent to the hub, no half file and no half tool, and `lunafold back` said nothing that was not true.
// Then the values of forty projects (values.md §10), while the computer that gets them, the one that seals them and the hub
// are killed: each file is there once and whole, or not yet.
//
//   LUNAFOLD_CHAOS_SEED      the moments of the kills (random by default, and printed)
import { randomBytes } from "node:crypto";
import { mkdirSync, readdirSync, rmSync } from "node:fs";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { here, type Wanted } from "../src/coming-back.ts";
import { roomFor } from "../src/disk-image.ts";
import { AGENT_NS, comesBack, holding, Hub, hubText, openRegistry, SYNC_MS, TOOLS, withPast } from "../src/new-laptop.ts";
import type { PublicRegistry } from "../src/npm-stand-in.ts";
import { atAnotherPath, differences, git, put, SECRETS, setupOf, work, writeSession } from "../src/old-laptop.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { allRight, arrive, computerView, countIn, halfFiles, joinPlain, leaks, makeValueProjects, NAME_MARK, namesAtHub, textOf, VALUE_MARK, written } from "../src/values-world.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { PROXY_SLOTS } from "./lib/network-stack.ts";
import { startProxy, type FaultProxy } from "./lib/proxy.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SEED = Number(process.env.LUNAFOLD_CHAOS_SEED ?? randomBytes(3).readUIntBE(0, 3));
const TOOL_LIST = "tooling/manifest.json";
const KILLS = 20;
const CUT_MS = 60_000;
/** The first copy has to last longer than the faults: each connection gets this much a second. */
const LINE_BYTES = 250_000;
const MB = 1024 * 1024;

if (gate.binaries === null) {
  it.skip(`a new computer under faults waits for: ${gate.missing.join("; ")}`, () => {});
}

/** Numbers from 0 to 1, the same ones for the same seed (mulberry32). */
let state = SEED;
function random(): number {
  state = (state + 0x6d2b79f5) | 0;
  let t = Math.imul(state ^ (state >>> 15), 1 | state);
  t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
  return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
}

describe.skipIf(gate.binaries === null)("a new computer under faults", () => {
  let registry: PublicRegistry | null = null;
  let line: FaultProxy | null = null;
  afterAll(async () => {
    await line?.close();
    await registry?.close();
  });
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: "dev", routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } }));

  it("killed twenty times, cut off for a minute, and the hub starts again: the end is the same", async () => {
    console.info(`[e2e] LUNAFOLD_CHAOS_SEED=${SEED}`);
    const s = stack();
    const hub = new Hub(s);
    registry = await openRegistry(s);
    const { old, sessions } = await withPast(s, registry);
    for (let i = 0; i < 40; i++) put(old.spacePath, `lab/data/${i}.bin`, randomBytes(MB));
    for (const days of [4, 40]) sessions.push(writeSession(old.claudeConfigDir, old.spacePath, { project: "lab", days, title: `A long one, ${days} days ago`, padding: 6 * MB, subagent: 3 * MB }));
    await hub.hasAll(old, sessions, Object.keys(TOOLS));
    const want: Wanted = { files: atAnotherPath(work(old.spacePath)), sessions: comesBack(sessions), tools: Object.keys(TOOLS) };
    const servers = setupOf(old).servers as Record<string, { env?: Record<string, string> }>;
    delete servers.issues?.env?.ISSUES_TOKEN;
    const setup = { ...setupOf(old), servers };
    const versions = async (by: typeof old, but: string | null) => {
      const all = [...(await hub.files(s.spaceNs, by)), ...(await hub.files(AGENT_NS, by))];
      // The list of all the computers' tools is written by each that adds its own: what it says is looked at below.
      return all.filter(([p]) => p !== TOOL_LIST && (but === null || !p.startsWith(`config/devices/${but}/`))).map(([p, e]) => `${p} ${e.version}`).sort();
    };
    const tools = async (by: typeof old) => (JSON.parse(await hubText(s, by, TOOL_LIST)) as { npmGlobals: unknown }).npmGlobals;
    const before = await versions(old, null);
    const toolsBefore = await tools(old);
    await old.stop();

    line = await startProxy({ port: env.portBase + PROXY_SLOTS.laptop, targetPort: env.portBase });
    line.setFlow("down", { mode: "slow", bytesPerSecond: LINE_BYTES }, { future: true });
    const dir = join(s.runDir, "n");
    mkdirSync(dir);
    roomFor(s, dir);
    const npm = registry.npm(join(dir, "node"));
    const next = s.newComputer("MacBook-Air.local", { dir, npm, routerUrl: line.httpsUrl() });
    const { back } = await hub.join(next, npm, want);
    const complete = (): boolean => {
      const now = here(next, npm, want);
      return now.projects.length === 7 && now.sessions.length === want.sessions.length && now.rest.length === 0 && now.tools.length === want.tools.length;
    };

    let early = 0;
    await step(`${KILLS} kills, a cut line and a hub that starts again`, "state.md §7.2; D-876", async () => {
      for (let n = 1; n <= KILLS; n++) {
        await sleep(200 + random() * 2_800);
        if (!complete()) early++;
        next.daemon?.signal("SIGKILL");
        await next.daemon?.wait();
        next.launch();
        if (n === 7) {
          await next.waitConnected();
          line?.partition();
          await sleep(CUT_MS);
          line?.heal();
          line?.setFlow("down", { mode: "slow", bytesPerSecond: LINE_BYTES }, { future: true, existing: true });
        }
        if (n === 14) {
          await next.waitConnected();
          await sleep(500);
          await s.router.restart();
        }
      }
    });
    expect(early, "kills that came before everything was there").toBeGreaterThanOrEqual(KILLS / 2);
    line.setFlow("down", { mode: "pass" }, { future: true, existing: true });

    await step("everything is there all the same", "state.md §13.8", async () => {
      await waitFor("the new computer has it all", (seen) => {
        seen.value = { ...here(next, npm, want), differ: differences(want.files, work(next.spacePath)).slice(0, 8) };
        return complete() && differences(want.files, work(next.spacePath)).length === 0 && JSON.stringify(setupOf(next)) === JSON.stringify(setup) ? true : undefined;
      }, { timeoutMs: SYNC_MS * 2, intervalMs: 500 });
      await back.everything(60_000);
      expect(back.wrong, `lunafold back said:\n${back.text}`).toEqual([]);
      expect(npm.tools()).toEqual(TOOLS);
      expect([npm.runs("tidynotes"), npm.runs("greet")]).toEqual(["tidynotes 2.0.1", "greet 1.4.0"]);
    });
    await step("nothing half is left, nothing went up and no key came", "D-725, D-876, D-878", async () => {
      const left = [next.spacePath, next.claudeConfigDir].flatMap((d) => readdirSync(d, { recursive: true }).map(String)).filter((p) => /\.lunafold-tmp-/.test(p));
      expect(left).toEqual([]);
      for (const p of ["shop", "api"]) expect(git(next.home, join(next.spacePath, p), "fsck")).toBe(git(old.home, join(old.spacePath, p), "fsck"));
      expect(await versions(next, next.deviceId)).toEqual(before);
      expect(await tools(next), "the tools of all are as they were").toEqual(toolsBefore);
      expect(holding(dir, Object.values(SECRETS))).toEqual([]);
    });
  }, 900_000);
});

const PROJECT_COUNT = 40;
const ROUNDS = 16;

describe.skipIf(gate.binaries === null)("the values of forty projects under faults", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: "dev", routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } }));

  it("whoever is killed: each file comes once and whole, and the count is true", async () => {
    console.info(`[e2e] LUNAFOLD_CHAOS_SEED=${SEED}`);
    const s = stack();
    const old = s.laptop;
    if (old === null) throw new Error("the stack has no laptop");
    const files: Record<string, string> = {};
    for (let i = 0; i < PROJECT_COUNT; i++) {
      for (const [n, file] of [".env", "server/.env.local"].entries()) files[`p${i}/${file}`] = `${NAME_MARK}_P${i}_${n}_TOKEN=${VALUE_MARK}${i}x${n}\n`.repeat(1 + (i % 5) * 40);
    }
    makeValueProjects(old, files);
    await namesAtHub(s, files);
    const mine = written(old, files);
    // It is off until the first round. So the first kill comes right behind the first file, however fast this machine is.
    await old.stop();
    const next = s.newComputer("MacBook-Air.local");
    const { run } = await joinPlain(s, next);
    await waitFor("the join made the folder", () => (next.spacePath === "" || next.daemon === null ? undefined : true), { timeoutMs: SYNC_MS });

    const there = () => Object.keys(files).filter((p) => textOf(join(next.spacePath, p)) !== null);
    const broken: string[] = [];
    let early = 0;
    await step(`${ROUNDS} rounds of kills`, "values.md §10.2, §10.5", async () => {
      for (let n = 1; n <= ROUNDS; n++) {
        if (n === 1) {
          old.launch();
          await waitFor("the first file", () => (there().length > 0 ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 1 });
        } else await sleep(100 + random() * 1_900);
        next.daemon?.signal("SIGKILL");
        await next.daemon?.wait();
        const here = there();
        broken.push(...here.filter((p) => textOf(join(next.spacePath, p)) !== files[p]));
        if (here.length < Object.keys(files).length) early++;
        next.launch();
        if (n % 4 === 2) {
          old.daemon?.signal("SIGKILL");
          await old.daemon?.wait();
          old.launch();
        }
        if (n === 7) {
          await s.router.kill();
          await sleep(3_000); // longer than anybody's first try again
          await s.router.start();
        }
      }
    });
    expect(broken, "a file that was there and not whole").toEqual([]);
    expect(early, "kills that came before everything was there").toBeGreaterThan(0);

    await step("everything is there once", "values.md §10.5, §10.6", async () => {
      await arrive(next, files, SYNC_MS * 2);
      // Not about values: a kill in the instant in which the file sync writes a branch leaves git's lock on it, and only the
      // owner can take that away. He does so here, and the branch comes.
      const locks = readdirSync(next.spacePath, { recursive: true }).map(String).filter((p) => /\.git\/.*\.lock$/.test(p));
      if (locks.length > 0) console.info(`[e2e]   ${locks.length} files of git had a lock of a killed daemon`);
      for (const p of locks) rmSync(join(next.spacePath, p), { force: true });
      await waitFor("no write is under way", () => (halfFiles(next).length === 0 ? true : undefined), { timeoutMs: SYNC_MS });
      await allRight(next, files);
      const count = await waitFor("the terminal counts them all", async (seen) => {
        const text = (seen.value = (await next.cli("back")).stdout) as string;
        return countIn(text)?.here === PROJECT_COUNT ? countIn(text) : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 500 });
      expect(count).toEqual({ here: PROJECT_COUNT, of: PROJECT_COUNT });
      expect(await computerView(s, next.deviceId)).toMatchObject({ projects: PROJECT_COUNT, here: PROJECT_COUNT, waits: [] });
      const once = written(next, files);
      for (const c of [next, old]) {
        await c.stop();
        await c.start();
      }
      await sleep(10_000);
      expect(written(next, files), "and nothing writes them again").toEqual(once);
      expect(written(old, files), "nor on the computer that had them").toEqual(mine);
    });
    await run.process.stop();
    expect(leaks(s, [old, next])).toEqual([]);
  }, 900_000);
});
