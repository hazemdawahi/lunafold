// How long a new computer takes, and what it costs the hub (state.md §13.8): 1 GB of projects and 18 sessions over a line
// of 50 Mbit/s that all its connections share. It prints the seconds to each state of `lunafold back`, the bytes on the
// line, the hub's requests, and the rows that the hub wrote. It is slow and takes about 4 GB of disk, so it runs only when
// it is asked for:
//
//   LUNAFOLD_E2E_MEASURE=1   run it
//   LUNAFOLD_E2E_MEASURE_MB  megabytes of projects (1000)
import { randomBytes } from "node:crypto";
import { mkdirSync, readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { afterAll, describe, expect, it } from "vitest";
import { GO_ON, WORK_HERE, type Wanted } from "../src/coming-back.ts";
import { DiskImage, DISK_IMAGES, space } from "../src/disk-image.ts";
import { comesBack, Hub, openRegistry, TOOLS, withPast } from "../src/new-laptop.ts";
import type { PublicRegistry } from "../src/npm-stand-in.ts";
import { atAnotherPath, put, work, writeSession } from "../src/old-laptop.ts";
import { harnessEnv, port } from "../src/paths.ts";
import { SlowLine } from "../src/slow-line.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";

const env = harnessEnv();
const wanted = process.env.LUNAFOLD_E2E_MEASURE === "1";
const gate = wanted ? await scenarioGate(env) : { binaries: null, missing: [] };
const TOTAL_MB = Number(process.env.LUNAFOLD_E2E_MEASURE_MB ?? 1_000);
const LINE_BYTES = 50_000_000 / 8;
const SESSIONS = 18;
const MB = 1024 * 1024;

/** Requests that the hub answered so far, by its log (wrangler dev writes a line for each). */
const requests = (s: Stack): Record<string, number> => {
  const out: Record<string, number> = {};
  for (const [, method, path] of readFileSync(join(s.logsDir, "router.log"), "utf8").matchAll(/\b(GET|PUT|POST|DELETE|PATCH|HEAD) (\/\S*) \d{3}\b/g)) {
    const what = `${method} ${(path as string).replace(/\?.*/, "").replace(/\/(blobs|devices|sessions)\/[^/]+/, "/$1/…").replace(/\/ns\/[^/]+/, "/ns/…")}`;
    out[what] = (out[what] ?? 0) + 1;
  }
  return out;
};

/** The hub's own count of the day: rows written and requests (config.md §9). It is saved about once in a hundred. */
function day(s: Stack): { used: number; requests: number } {
  const dir = join(s.runDir, "router", "state");
  let most = { used: 0, requests: 0 };
  for (const name of readdirSync(dir, { recursive: true }).map(String).filter((p) => p.endsWith(".sqlite"))) {
    const db = new DatabaseSync(join(dir, name), { readOnly: true });
    try {
      const row = db.prepare("SELECT v FROM meta WHERE k = 'rows_written'").get() as { v: string } | undefined;
      if (row !== undefined) most = JSON.parse(row.v) as typeof most;
    } catch {
      // another object's file has no such table
    } finally {
      db.close();
    }
  }
  return most;
}

const minus = (a: Record<string, number>, b: Record<string, number>) => Object.fromEntries(Object.entries(a).map(([k, n]) => [k, n - (b[k] ?? 0)]).filter(([, n]) => Number(n) > 0).sort((x, y) => Number(y[1]) - Number(x[1])));
const sum = (a: Record<string, number>) => Object.values(a).reduce((x, y) => x + y, 0);

describe.skipIf(gate.binaries === null)("how long a new computer takes", () => {
  let registry: PublicRegistry | null = null;
  let line: SlowLine | null = null;
  afterAll(async () => {
    await line?.close();
    await registry?.close();
  });
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: "dev", routerVars: { LUNAFOLD_ORIGIN: "https://localhost", LUNAFOLD_PLAN: "free" } }));

  it(`${TOTAL_MB} MB and ${SESSIONS} sessions at 50 Mbit/s`, async () => {
    const s = stack();
    expect(space(s.runDir).free, "room for four copies of the work").toBeGreaterThan((TOTAL_MB * 4 + 4_000) * MB);
    const hub = new Hub(s);
    registry = await openRegistry(s);
    const { old, sessions } = await withPast(s, registry);
    // Most of a developer's folder is small files. A few are big.
    for (let left = TOTAL_MB, i = 0; left > 0; i++) {
      const size = i % 10 === 0 ? Math.min(left, 25) : Math.min(left, 0.25 + (i % 5) * 0.5);
      put(old.spacePath, `${["lab", "api", "site", "shop"][i % 4]}/assets/${i % 50}/${i}.bin`, randomBytes(Math.ceil(size * MB)));
      left -= size;
    }
    while (sessions.length < SESSIONS) sessions.push(writeSession(old.claudeConfigDir, old.spacePath, { project: "lab", days: 30 + sessions.length * 4, title: `Long ${sessions.length}`, padding: 3 * MB, subagent: 5 * MB }));
    const sent = Date.now();
    const [asked0, day0] = [requests(s), day(s)];
    await hub.hasAll(old, sessions, Object.keys(TOOLS), 1_800_000);
    const [asked1, day1] = [requests(s), day(s)];
    const want: Wanted = { files: atAnotherPath(work(old.spacePath)), sessions: comesBack(sessions), tools: Object.keys(TOOLS) };
    const bytes = [...want.files.keys()].reduce((n, p) => n + statSync(join(old.spacePath, p), { throwIfNoEntry: false })!.size, 0);
    const up = (Date.now() - sent) / 1000;
    await old.stop();

    line = new SlowLine({ port: port(env.portBase, "line"), targetPort: env.portBase, bytesPerSecond: LINE_BYTES });
    await line.listen();
    const dir = join(s.runDir, "n");
    mkdirSync(dir);
    if (DISK_IMAGES) s.disks.push(new DiskImage(dir, TOTAL_MB * 2 + 2_000));
    const npm = registry.npm(join(dir, "node"));
    const next = s.newComputer("MacBook-Air.local", { dir, path: [npm.binDir], routerUrl: line.url });
    const { back } = await hub.join(next, npm, want);
    const start = next.daemon?.startedAt ?? Date.now();
    const seconds = async (at: Promise<number>) => Math.round(((await at) - start) / 100) / 10;
    const goOn = await seconds(back.says(GO_ON, 1_200_000));
    const workHere = await seconds(back.says(WORK_HERE, 1_200_000));
    const everything = await seconds(back.everything(1_200_000));
    const [asked2, day2] = [requests(s), day(s)];
    expect(back.wrong, back.text).toEqual([]);
    const down = minus(asked2, asked1);
    console.info(`[e2e] MEASURED ${JSON.stringify({
      projectsMB: Math.round(bytes / MB), files: want.files.size, sessions: sessions.length, lineMbit: 50,
      secondsTo: { goOn, workHere, everything }, lineMB: { down: Math.round(line.bytes.down / MB), up: Math.round((line.bytes.up / MB) * 10) / 10 },
      newComputer: { requests: sum(down), byRoute: down, hubDay: { rows: day2.used - day1.used, requests: day2.requests - day1.requests } },
      oldLaptop: { seconds: Math.round(up), requests: sum(minus(asked1, asked0)), hubDay: { rows: day1.used - day0.used, requests: day1.requests - day0.requests } },
    }, null, 1)}`);
    expect(everything).toBeGreaterThanOrEqual(workHere);
    expect(workHere).toBeGreaterThanOrEqual(goOn);
  }, 3_600_000);
});
