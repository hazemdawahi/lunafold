// A command on a server that another computer follows (contracts/jobs.md §8, §10, §14.5): computer A starts it and goes away,
// and computer B, which never saw it, finds it, reads its output from the first line, stops it or lets it end and has its
// results. Then A is updated or removed while its command runs, the server is killed whole, a command ignores the stop, and two
// computers start the same command at the same moment. One real hub, two real daemons, one real runner, the real command line.
//
// What is only played here. "Closed" is a killed program and a frozen one (SIGKILL, SIGSTOP): no lid was closed, and no system
// slept or woke. The server is a runner on this machine whose processes are all killed and started again, as after a crash of
// its container: no real server lost its power. The update puts another build of the program in the place of the first and
// starts it again, as setup does, without launchd or systemd (e2e/service has those). All of them share this machine's network.
//
// Everything that a computer is told is held against the disks at that moment: "in your folder" with the bytes of the server.
import { execFile, execFileSync } from "node:child_process";
import { copyFileSync, cpSync, existsSync, mkdirSync, readdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { JobsResponse } from "../../contracts/ts/src/jobs.ts";
import { freezeLaptop, killLaptop, thawLaptop } from "../chaos/lib/power-faults.ts";
import { requestJson } from "../src/http.ts";
import { runOnce, type Laptop } from "../src/instances.ts";
import { ownServer } from "../src/own-server.ts";
import { harnessEnv, REPO_ROOT } from "../src/paths.ts";
import { sha256 } from "../src/scenario.ts";
import { serverHolds } from "../src/server-holds.ts";
import { LAPTOP_NAME, MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const COUNTS = fileURLToPath(new URL("fixtures/counts.sh", import.meta.url));
const PROJECT = "search-model";
const B_NAME = "e2e-desktop";
const NEW_VERSION = "9.9.9";
const WAIT_MS = 90_000;
const SCENE_MS = 4 * 60_000;
/** A command that nobody lets end: each scene stops it, and it ends by itself after ten minutes. */
const LONG = 600;

const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;
const ENDED = /ended (?:on .+ )?after .+[,:] /;
const DONE = /ended (?:on .+ )?after .+[,:] done\./;
const STOPPED = /ended (?:on .+ )?after .+[,:] stopped\./;
const CUT_OFF = "cut off, nobody knows whether it finished";
const HERE = /(?:results|wrote)\b[^.]* (?:is|are) in your folder/;
/** Of the results that git ignores the same answer can say that they are not here yet. */
const COMING = / on (?:its|their) way here\b/;
/** What nobody may be told of a command that runs. */
const UNTRUE = /Nothing was started|never got it|does not know|nobody knows|was removed|\bfailed\b|did not start/;

if (gate.binaries === null) it.skip(`a command that another computer follows waits for: ${gate.missing.join("; ")}`, () => {});

const lines = (file: string): string[][] => (existsSync(file) ? readFileSync(file, "utf8").split("\n").filter((l) => l !== "").map((l) => l.split(" ")) : []);
const alive = (pid: number): boolean => {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
};

describe.skipIf(gate.binaries === null)("a command on a server, followed from another computer", () => {
  const t = ownServer(
    useStack(() =>
      startStack({
        env,
        binaries: gate.binaries,
        ownServer: { provider: "aws" },
        laptopRoom: true,
        // A has a program file of its own, which its update replaces.
        beforeLaptop: async (a) => {
          const own = join(a.o.dir, "lunafold");
          copyFileSync(gate.binaries!.lunafold, own);
          a.o.binaries = { ...a.o.binaries, lunafold: own };
        },
      })),
  );
  let a: Laptop;
  let b: Laptop;
  let aId: string;
  /** `lunafold run` can bring results that git ignores, when they are named (jobs.md §13.11). */
  let byName = false;
  /** Every command that began: its tag, and how often it may have begun. */
  const began: Record<string, number> = {};

  const home = (): string => t.parts().s.runner!.home;
  const starts = (tag: string): string[][] => lines(join(home(), "starts.log")).filter(([x]) => x === tag);
  const ends = (tag: string): string[][] => lines(join(home(), "ends.log")).filter(([x]) => x === tag);

  /** What a person types on that computer, in the project's folder. */
  const type = async (l: Laptop, ...args: string[]): Promise<{ code: number | null; said: string }> => {
    const { code, stdout, stderr } = await runOnce(l.o.binaries.lunafold, args, l.env(), "", join(l.spacePath, PROJECT), WAIT_MS);
    return { code, said: `${stdout}${stderr}` };
  };

  /** Starts it from that computer. It has begun on the server when this returns. */
  async function start(from: Laptop, tag: string, count: number, how = ""): Promise<string> {
    const line = `sh counts.sh ${tag} ${count}${how === "" ? "" : ` ${how}`}`;
    const { code, said } = await type(from, "run", MACHINE_NAME, ...(byName ? ["--results", "ignored/"] : []), "--", line);
    expect(code, said).toBe(0);
    began[tag] = (began[tag] ?? 0) + 1;
    return JOB_ID.exec(said)![0];
  }

  /** What the commands of a tag wrote into the project, by its path, with its bytes. */
  const wrote = (root: string, tag: string): Record<string, string> => {
    const dir = join(root, PROJECT, "results");
    const names = existsSync(dir) ? readdirSync(dir).filter((n) => n.startsWith(`${tag}-`)).sort() : [];
    return Object.fromEntries(names.map((n) => [n, sha256(readFileSync(join(dir, n)))]));
  };
  const ignored = (root: string, tag: string): string | null => {
    const file = join(root, PROJECT, "ignored", `${tag}.bin`);
    return existsSync(file) ? sha256(readFileSync(file)) : null;
  };

  /** Everything that the server has of a tag is on that computer, byte for byte. `coming`: what git ignores was said to be on its way. */
  function same(l: Laptop, tag: string, why: string, coming = false): void {
    const { root } = t.parts();
    const there = wrote(root, tag);
    expect(Object.keys(there).length, `the server has the results of ${tag}`).toBeGreaterThan(0);
    expect(wrote(l.spacePath, tag), why).toEqual(there);
    if (byName && !coming) expect(ignored(l.spacePath, tag), why).toBe(ignored(root, tag));
  }

  /** `lunafold jobs read` there. When it says that the results are in the folder, they are. */
  async function read(l: Laptop, id: string, tag: string): Promise<string> {
    const { code, said } = await type(l, "jobs", "read", id);
    expect(code, said).toBe(0);
    if (HERE.test(said)) same(l, tag, `${l.o.deviceName} was told: ${said}`, COMING.test(said));
    return said;
  }

  /** The numbered lines in an answer: from the first one, none left out and none twice. How many there are. */
  function counted(said: string, of: number): number {
    const all = [...said.matchAll(new RegExp(`^(\\d+) of ${of}$`, "gm"))].map((m) => Number(m[1]));
    expect(all, `the output from its first line:\n${said}`).toEqual(all.map((_, i) => i + 1));
    return all.length;
  }

  /** That computer follows a command that runs: it is in the list with how far it is, and its output grows. Nothing untrue is said. */
  async function follows(l: Laptop, id: string, tag: string, of: number, more = 2): Promise<number> {
    const line = await waitFor(`${l.o.deviceName} sees in the list how far ${tag} is`, async (seen) => {
      const { code, said } = await type(l, "jobs");
      seen.value = said;
      const mine = said.split("\n").find((x) => x.includes(id));
      return code === 0 && mine !== undefined && new RegExp(`\\d+ of ${of}`).test(mine) ? mine : undefined;
    }, { timeoutMs: WAIT_MS });
    expect(line).toContain(`counts.sh ${tag} ${of}`);
    expect(line).toContain(MACHINE_NAME);
    expect(line).not.toMatch(UNTRUE);
    expect(line).not.toMatch(ENDED);
    const first = await read(l, id, tag);
    const n = counted(first, of);
    return waitFor(`${l.o.deviceName} reads more of ${tag}`, async (seen) => {
      const said = await read(l, id, tag);
      seen.value = said.slice(0, 600);
      expect(said).not.toMatch(UNTRUE);
      expect(said).not.toMatch(ENDED);
      const now = counted(said, of);
      expect(now, "nothing that was read is gone").toBeGreaterThanOrEqual(n);
      return now >= n + more ? now : undefined;
    }, { timeoutMs: WAIT_MS });
  }

  /** What that computer reads once it is over and all that comes is in its folder. */
  const over = (l: Laptop, id: string, tag: string): Promise<string> =>
    waitFor(`${l.o.deviceName} has ${tag}, which is over, with its results`, async (seen) => {
      const said = await read(l, id, tag);
      seen.value = said.slice(0, 800);
      return ENDED.test(said) && HERE.test(said) && !COMING.test(said) ? said : undefined;
    }, { timeoutMs: WAIT_MS });

  const record = async (l: Laptop, id: string): Promise<JobsResponse["jobs"][number]> => {
    const { code, said } = await type(l, "jobs", "--json");
    expect(code, said).toBe(0);
    return (JSON.parse(said) as JobsResponse).jobs.find((j) => j.jobId === id)!;
  };

  /**
   * The list says at once what `jobs read` said before, since it asks the server itself (jobs.md §14.5). Its record (`--json`) is the
   * hub's, from the server's last status, and the server sends one at most every deviceStatusMinIntervalMs (§10). Three of these times
   * are the most that the record may take here, and the run prints how long it was.
   */
  async function listSays(l: Laptop, id: string, what: string, stoppedBy?: string): Promise<void> {
    const since = Date.now();
    const before: string[] = [];
    const older: string[] = [];
    await waitFor(`the list on ${l.o.deviceName} says "${what}"`, async (seen) => {
      const line = (await type(l, "jobs")).said.split("\n").find((x) => x.includes(id)) ?? "";
      if (!line.includes(what)) older.push(line);
      const now = await record(l, id);
      seen.value = { line, now };
      if (line.includes(what) && now.endedAt !== null) {
        expect(now.stoppedBy).toBe(stoppedBy);
        return true;
      }
      before.push(`${Date.now() - since} ms: ${now.silent === true ? "silent, " : ""}${line.slice(line.indexOf(id) + id.length)}`);
      return undefined;
    }, { timeoutMs: 3 * DEFAULTS.deviceStatusMinIntervalMs, intervalMs: 500 });
    if (before.length > 0) console.info(`[elsewhere] the list on ${l.o.deviceName} was behind for ${Date.now() - since} ms\n  ${before.join("\n  ")}`);
    expect(older, "what the list said before it was as new as the output").toEqual([]);
  }

  const presence = (deviceId: string, want: "online" | "offline"): Promise<true> =>
    waitFor(`the hub says ${want} of ${deviceId}`, async (seen) => {
      seen.value = (await t.parts().phone.devices()).find((d) => d.deviceId === deviceId)?.presence;
      return seen.value === want ? true : undefined;
    }, { timeoutMs: WAIT_MS });

  beforeAll(async () => {
    const { s, laptop } = t.parts();
    a = laptop;
    aId = s.boot.laptop.device.deviceId;
    byName = (await a.cli("run")).stderr.includes("--results");
    console.info(`[elsewhere] results that git ignores ${byName ? "come when they are named" : "stay on the server"}`);
    b = await s.addLaptop(B_NAME, { binaries: gate.binaries! });

    const fresh = join(a.home, PROJECT);
    mkdirSync(fresh);
    cpSync(COUNTS, join(fresh, "counts.sh"));
    writeFileSync(join(fresh, ".gitignore"), "ignored/\n");
    const git = (...args: string[]) => execFileSync("git", args, { cwd: fresh, env: { PATH: process.env.PATH ?? "", HOME: a.home, GIT_CONFIG_NOSYSTEM: "1" } });
    git("init", "-q", "-b", "main");
    git("add", ".");
    git("-c", "user.name=E2E", "-c", "user.email=e2e@example.invalid", "commit", "-q", "-m", "one");
    renameSync(fresh, join(a.spacePath, PROJECT));
    await serverHolds(s, `${PROJECT}/counts.sh`);
    await waitFor("the other computer has the project", () => (existsSync(join(b.spacePath, PROJECT, "counts.sh")) ? true : undefined), { timeoutMs: WAIT_MS });
  }, SCENE_MS);

  it("the computer that started it is killed: the other one sees it, reads it from its first line and stops it", async () => {
    const id = await start(a, "killed", LONG);
    await killLaptop(a);
    await presence(aId, "offline");
    const n = await follows(b, id, "killed", LONG);

    const stop = await type(b, "jobs", "stop", id);
    expect([stop.code, stop.said]).toEqual([0, expect.stringContaining("stopped")]);
    await waitFor("it ended there", () => (ends("killed").length > 0 ? true : undefined), { timeoutMs: 30_000 });
    expect(ends("killed").map((l) => l[2]), "it heard the stop and went by itself").toEqual(["143"]);
    const last = await over(b, id, "killed");
    expect(last).toMatch(STOPPED);
    expect(counted(last, LONG)).toBeGreaterThanOrEqual(n);

    await a.start();
    const later = await over(a, id, "killed");
    expect(later, "the first computer reads that it was stopped").toMatch(STOPPED);
    // Who stopped it: a person, and neither his agent nor the machine. The product does not keep on which computer he sat.
    await listSays(a, id, "stopped", "owner");
    expect((await record(a, id)).from?.deviceId).toBe(aId);
  }, SCENE_MS);

  it("the computer that started it is frozen: the other one lets it end, and has the results before it says so", async () => {
    const COUNT = 60; // twice as long as the hub takes to find out that a computer is silent
    const id = await start(a, "frozen", COUNT);
    const frozen = freezeLaptop(a);
    try {
      await presence(aId, "offline");
      expect(ends("frozen"), "it still runs when the hub gives the first computer up").toEqual([]);
      await follows(b, id, "frozen", COUNT);
      const last = await over(b, id, "frozen");
      expect(last).toMatch(DONE);
      expect(counted(last, COUNT)).toBe(COUNT);
      same(b, "frozen", "the results are here");
      const { root } = t.parts();
      expect(ignored(root, "frozen")).not.toBeNull();
      if (!byName) {
        expect(ignored(b.spacePath, "frozen")).toBeNull();
        expect(last, "what does not come is said").toContain(`What git ignores stays on ${MACHINE_NAME}.`);
      }
      expect(wrote(a.spacePath, "frozen"), "the first computer slept through all of it").not.toEqual(wrote(root, "frozen"));
    } finally {
      thawLaptop(a, frozen);
    }
    await a.waitConnected();
    const later = await over(a, id, "frozen");
    expect(later).toMatch(DONE);
    expect(counted(later, COUNT)).toBe(COUNT);
  }, SCENE_MS);

  it("the computer that started it gets a new version: it finds its command again, reads it from the first line and stops it", async () => {
    const id = await start(a, "updated", LONG);
    const program = a.o.binaries.lunafold;
    await promisify(execFile)("go", ["build", ...(env.goTags.trim() === "" ? [] : ["-tags", env.goTags]), "-ldflags", `-X main.version=${NEW_VERSION}`, "-o", `${program}.new`, "./cmd/lunafold"], {
      cwd: join(REPO_ROOT, "app"), timeout: SCENE_MS / 2,
    });
    renameSync(`${program}.new`, program); // under the program that runs, as setup writes it
    await a.stop();
    await a.start();
    expect((await a.control.status()).version).toBe(NEW_VERSION);
    expect(await record(a, id), "it is still its own").toMatchObject({ endedAt: null, from: { deviceId: aId } });
    await follows(a, id, "updated", LONG);
    await follows(b, id, "updated", LONG);
    const stop = await type(a, "jobs", "stop", id);
    expect([stop.code, stop.said]).toEqual([0, expect.stringContaining("stopped")]);
    for (const l of [a, b]) expect(await over(l, id, "updated")).toMatch(STOPPED);
  }, SCENE_MS);

  it("a command that ignores the stop, with a program that it started: both are gone after the time to save, and not before", async () => {
    const id = await start(a, "deaf", LONG, "deaf");
    await follows(b, id, "deaf", LONG);
    const pids = lines(join(home(), "pids-deaf"))[0]!.map(Number);
    expect([pids.length, pids.every(alive)]).toEqual([2, true]);
    const asked = Date.now();
    const stopping = type(b, "jobs", "stop", id);
    await sleep(DEFAULTS.jobStopGraceMs / 2);
    expect(pids.map(alive), "it has its time to save").toEqual([true, true]);
    const stop = await stopping;
    const took = Date.now() - asked;
    expect([stop.code, stop.said]).toEqual([0, expect.stringContaining("stopped")]);
    expect(pids.map(alive), "nothing of it is left").toEqual([false, false]);
    console.info(`[elsewhere] the deaf command was gone after ${took} ms`);
    expect(took).toBeGreaterThanOrEqual(DEFAULTS.jobStopGraceMs);
    for (const l of [b, a]) expect(await over(l, id, "deaf")).toMatch(STOPPED);
  }, SCENE_MS);

  it("both computers start at the same moment: two commands of one name are two, each with its id, and that name alone stops none", async () => {
    const COUNT = 30;
    // As two trainings that differ in an option: the name of a command ends before its first one (jobs.md §10).
    const ids = await Promise.all([start(a, "twin", COUNT, "--left"), start(b, "twin", COUNT, "--right")]);
    expect(new Set(ids).size).toBe(2);
    expect(starts("twin")).toHaveLength(2);
    for (const l of [a, b]) {
      await waitFor(`${l.o.deviceName} lists both`, async (seen) => {
        const { said } = await type(l, "jobs");
        seen.value = said;
        return ids.every((id) => said.split("\n").some((x) => x.includes(id) && x.includes(`counts.sh twin ${COUNT}`))) ? true : undefined;
      }, { timeoutMs: WAIT_MS });
    }
    const [one, two] = [await record(b, ids[0]!), await record(b, ids[1]!)];
    expect([one.from?.deviceId, two.from?.deviceId]).toEqual([aId, b.o.boot.laptop.device.deviceId]);
    expect(two.name).toBe(one.name);
    const stop = await type(b, "jobs", "stop", one.name!);
    expect(ends("twin"), "both ran when their name was tried: else count longer").toEqual([]);
    expect(stop.code, stop.said).toBe(1);
    for (const id of ids) expect(stop.said).toContain(id);
    await waitFor("both ended", () => (ends("twin").length === 2 ? true : undefined), { timeoutMs: WAIT_MS });
    expect(ends("twin").map((l) => l[2]), "neither was stopped").toEqual(["0", "0"]);
    for (const l of [a, b]) {
      for (const id of ids) {
        const last = await over(l, id, "twin");
        expect(last).toMatch(DONE);
        expect(counted(last, COUNT)).toBe(COUNT);
      }
    }
    expect(Object.keys(wrote(b.spacePath, "twin")), "each has its results").toHaveLength(2);
  }, SCENE_MS);

  it("both computers start the very same line at the same moment: it begins once, and the other one is told which it is", async () => {
    const both = await Promise.all([a, b].map(async (l) => ({ l, ...(await type(l, "run", MACHINE_NAME, "--", `sh counts.sh same ${LONG}`)) })));
    began.same = 1;
    const [got, refused] = [both.find((x) => x.code === 0), both.find((x) => x.code !== 0)];
    if (got === undefined || refused === undefined) throw new Error(`one of them has to begin, and one not: ${JSON.stringify(both.map((x) => [x.code, x.said]))}`);
    const id = JOB_ID.exec(got.said)![0];
    expect(refused.said).toMatch(new RegExp(`Nothing was started: It (is there|runs) already \\(${id}\\)`)); // §13.2, `same`
    await follows(refused.l, id, "same", LONG);
    const stop = await type(refused.l, "jobs", "stop", id);
    expect([stop.code, stop.said]).toEqual([0, expect.stringContaining("stopped")]);
    expect(starts("same")).toHaveLength(1);
  }, SCENE_MS);

  it("the server is killed whole: both read that nobody knows whether it finished, nothing starts again, and what was written is there", async () => {
    const { s, server, root } = t.parts();
    const id = await start(a, "power", LONG);
    const n = await follows(b, id, "power", LONG, 4);
    const pid = Number(starts("power")[0]![2]);
    const before = server.current?.pid;
    server.crashRunner();
    await waitFor("nothing of the command is left", () => (alive(pid) ? undefined : true), { timeoutMs: 30_000 });
    const left = readFileSync(join(root, PROJECT, "results", `power-${pid}.txt`), "utf8");
    await waitFor("the server's program runs again, as another process", () => {
      const now = server.current;
      return now?.running === true && now.pid !== before ? true : undefined;
    }, { timeoutMs: WAIT_MS });
    await serverHolds(s, PROJECT);
    for (const l of [a, b]) {
      const last = await waitFor(`${l.o.deviceName} hears how it went`, async (seen) => {
        const said = await read(l, id, "power");
        seen.value = said.slice(0, 600);
        return ENDED.test(said) ? said : undefined;
      }, { timeoutMs: WAIT_MS });
      expect(last).toContain(CUT_OFF);
      expect(counted(last, LONG), "what was read before is still there").toBeGreaterThanOrEqual(n);
      await listSays(l, id, CUT_OFF);
      await waitFor(`${l.o.deviceName} has what it wrote until then`, (seen) => {
        seen.value = wrote(l.spacePath, "power");
        return JSON.stringify(seen.value) === JSON.stringify(wrote(root, "power")) ? true : undefined;
      }, { timeoutMs: WAIT_MS });
      expect(readFileSync(join(l.spacePath, PROJECT, "results", `power-${pid}.txt`), "utf8")).toBe(left);
    }
    expect(counted(left, LONG), "each line that it had written").toBeGreaterThanOrEqual(n);
    expect(starts("power"), "nobody started it again").toHaveLength(1);
  }, SCENE_MS);

  it("the computer that started it is removed: its command goes on, the other one has the results, and the removed one reads and stops nothing", async () => {
    const COUNT = 45;
    const { s, machineId } = t.parts();
    const id = await start(a, "removed", COUNT);
    await follows(a, id, "removed", COUNT);
    const token = a.deviceToken();
    const had = new Map(
      readdirSync(a.spacePath, { recursive: true, withFileTypes: true }).filter((f) => f.isFile() && !f.name.startsWith("removed-")).map((f) => join(f.parentPath, f.name)).map((p) => [p, sha256(readFileSync(p))]),
    );
    // Signed on the other computer: the list of machines counts, and a removal by the page would leave it on that (trust.md).
    await b.yesTo(/It gets nothing new, and nothing that it sends counts any more\./, "remove", LAPTOP_NAME);

    for (const args of [["jobs"], ["jobs", "read", id], ["jobs", "stop", id]]) {
      const { code, said } = await type(a, ...args);
      expect(code, `${LAPTOP_NAME}, ${args.join(" ")}: ${said}`).not.toBe(0);
      expect(said).not.toMatch(/\d+ of \d+/);
    }
    const no = await type(a, "run", MACHINE_NAME, "--", "sh counts.sh refused 1");
    expect([no.code, no.said]).toEqual([1, expect.stringContaining("Nothing was started")]);
    began.refused = 0;
    // The hub itself, asked with the key that this computer had.
    const job = `${s.router.url}/v1/devices/${machineId}/jobs/${id}`;
    for (const [method, url] of [["GET", `${s.router.url}/v1/jobs`], ["GET", `${job}/output`], ["POST", `${job}/stop`]] as const) {
      await expect(requestJson(url, { method, headers: { authorization: `Bearer ${token}` } }), url).rejects.toMatchObject({ status: 401 });
    }

    expect(ends("removed"), "its command still runs").toEqual([]);
    await follows(b, id, "removed", COUNT);
    const last = await over(b, id, "removed");
    expect(last).toMatch(DONE);
    expect(counted(last, COUNT)).toBe(COUNT);
    expect(ends("removed").map((l) => l[2])).toEqual(["0"]);
    // It gets nothing new, and nothing of what it had is taken from it.
    expect(wrote(a.spacePath, "removed")).not.toEqual(wrote(t.parts().root, "removed"));
    for (const [path, bytes] of had) expect(existsSync(path) ? sha256(readFileSync(path)) : null, `${path} stays on the removed computer`).toBe(bytes);
  }, SCENE_MS);

  it("at the end: every command began as often as somebody started it", () => {
    for (const [tag, times] of Object.entries(began)) expect(starts(tag), tag).toHaveLength(times);
  });
});
