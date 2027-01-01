// A command on another machine of the owner (contracts/jobs.md §13, §14), with the real hub, real daemons, a runner and a
// small MCP client in the place of an agent. First two machines at once: from the laptop an agent starts a training on the
// desktop and the tests on the server, both run at the same time, the laptop goes away, and the results of both are in its
// folder when it is back. The others take the way apart: an answer that gets lost, a kill at every step, machines that
// cannot be asked, that go away or are removed, big files that are still being written, files that a machine may not write,
// what stays there, the hub's free day, .env values, git's name, the owner's shell, and the commands of a terminal.
//
// No session starts here. What a tool says is held against the disks each time that it says it: "You can close this
// computer" with what the machine has, "The results are in your folder" with the bytes, "Nothing was started" with the line
// that each start of train.sh and tests.sh leaves in the home folder of its machine (Truth).
//
// It runs as people get it, with the separate way for very large files asleep (contracts/data-moves.md §2.1): then the data and
// the results of these projects are files that git keeps. The night also runs it with that way awake, where git ignores them.
import { execFileSync, spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { chmodSync, cpSync, existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, statSync, truncateSync, utimesSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { fileURLToPath } from "node:url";
import { afterAll, beforeAll, describe, expect, it, type TestContext } from "vitest";
import WebSocket from "ws";
import type { JobStartResult } from "../../contracts/ts/src/job-start.ts";
import type { JobsResponse } from "../../contracts/ts/src/jobs.ts";
import { DEFAULTS, FREE_PLAN_DEFAULTS, type Signed } from "../../contracts/ts/src/index.ts";
import { bigFiles, DataWay, GIB, lookNow, MIB, noise, SaidDisk, setAside, writeBig, writeOld, wrongWith, type BigFile } from "../src/big-files.ts";
import { ulid } from "../src/http.ts";
import type { Laptop } from "../src/instances.ts";
import { McpClient, type McpAnswer } from "../src/mcp-client.ts";
import { harnessEnv } from "../src/paths.ts";
import { bigFilesOn } from "../src/position.ts";
import { sha256, step } from "../src/scenario.ts";
import { LAPTOP_NAME, MACHINE_NAME, startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const FIXTURES = fileURLToPath(new URL("fixtures/", import.meta.url));
const DESKTOP = "My PC";
const THIRD = "Old Mac";
const SYNC_MS = 60_000;
/** Everything that a start can wait for here, and the end of a short command, on a slow computer. */
const LONG_MS = 5 * 60_000;
/** A machine's report is on the hub: deviceStatusMinIntervalMs after the one before, and the way. */
const STATUS_MS = 2 * DEFAULTS.deviceStatusMinIntervalMs;
/** What dataLookAfterEventMs and dataSettleMs are here (LUNAFOLD_TEST_DATA_QUIET_MS). */
const QUIET_MS = 3_000;

const CLOSE = "You can close this computer.";
/** With the way for very large files asleep, as people get it, the file sync alone carries: nothing that git ignores goes or comes. */
// Of a server it begins with "Your hub says that the" (jobs.md §15.8).
const HOME_NOW = /results are (in your folder|here)\./; // the second one of a server, in the list
const NOTHING = "Nothing was started";
const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;
/** `run` and `stop_job` say "ended on My PC after 9 s: done.", and `jobs` "ended after 9 s, done.". */
const ENDED = /ended (?:on .+ )?after .+[,:] /;
const DONE = /ended (?:on .+ )?after .+[,:] done\./;

if (gate.binaries === null) it.skip(`commands on other machines wait for: ${gate.missing.join("; ")}`, () => {});

/** A machine that runs commands, seen from outside: what lies on its disk. */
interface Place {
  name: string;
  deviceId: string;
  /** HOME of a command there, where the fixtures keep their two logs. */
  home: string;
  /** The linked folder there. */
  root: string;
  /** The notes of the starts (jobs.md §13.3), and the file that names the step at which its program is killed. */
  notes: string;
  kill: string;
  /** Brings its program back after a kill. */
  back(): Promise<void>;
  /** SIGKILL to the program, and to nothing that it started. */
  die(): Promise<void>;
}

const lines = (file: string): string[][] => (existsSync(file) ? readFileSync(file, "utf8").split("\n").filter((l) => l !== "").map((l) => l.split(" ")) : []);
/** The starts and the ends of a tag on a machine, in seconds since 1970. */
const begins = (p: Place, tag: string): number[] => lines(join(p.home, "starts.log")).filter(([t]) => t === tag).map((l) => Number(l[1]));
const ends = (p: Place, tag: string): { at: number; code: number }[] => lines(join(p.home, "ends.log")).filter(([t]) => t === tag).map((l) => ({ at: Number(l[1]), code: Number(l[2]) }));
const bytesOf = (path: string): string | null => (existsSync(path) ? sha256(readFileSync(path)) : null);

/** A start as the test knows it: what it needs there before it may be left alone, and what it brings home. */
interface Start {
  tag: string;
  on: Place;
  project: string;
  id: string;
  needs: { path: string; file: BigFile }[];
  results: string[];
  /** What run said. */
  first: string;
  /** Everything that was said of it. */
  said: string[];
}

/** Holds each answer against the disks, at the moment in which it came. */
class Truth {
  readonly starts: Start[] = [];
  /** Tags that never may begin, on any machine. The last test looks again. */
  readonly never: string[] = [];

  constructor(
    private readonly laptop: Laptop,
    private readonly places: Place[],
  ) {}

  private begun(tag: string): number {
    return this.places.reduce((n, p) => n + begins(p, tag).length, 0);
  }

  hear(a: McpAnswer, about?: Start): void {
    about?.said.push(a.text);
    if (a.text.includes(CLOSE)) {
      for (const s of this.starts) {
        if (s.said.some((t) => t.includes(NOTHING))) continue;
        for (const n of s.needs) expect(wrongWith(join(s.on.root, s.project, n.path), n.file), `"${CLOSE}" was said, and ${s.on.name} lacks a file of ${s.tag}:\n${a.text}`).toBeNull();
      }
    }
    // One line for each job, or the whole answer when it is about one.
    for (const line of about === undefined ? a.text.split("\n") : [a.text]) {
      if (!HOME_NOW.test(line)) continue;
      const s = about ?? this.starts.find((x) => line.includes(x.id));
      if (s === undefined) continue;
      for (const r of s.results) {
        const there = bytesOf(join(s.on.root, s.project, r));
        expect(there, `${s.on.name} has ${r} of ${s.tag}`).not.toBeNull();
        expect(bytesOf(join(this.laptop.spacePath, s.project, r)), `"${HOME_NOW.exec(line)![0]}" was said, and ${r} of ${s.tag} is not here as ${s.on.name} has it`).toBe(there);
      }
    }
    if (about !== undefined && a.text.includes(NOTHING)) this.refused(about.tag);
  }

  refused(tag: string): void {
    expect(this.begun(tag), `"${NOTHING}" was said of ${tag}`).toBe(0);
    this.never.push(tag);
  }

  stillNothing(): void {
    for (const tag of this.never) expect(this.begun(tag), `${tag} was refused, and began later`).toBe(0);
  }

  /** At most one line for each start that there was, and "runs" of none without one. */
  neverTwice(): void {
    for (const s of this.starts) {
      const n = this.begun(s.tag);
      expect(n, `starts of ${s.tag}`).toBeLessThanOrEqual(1);
      if (n === 0) expect(s.said.filter((t) => t.includes(` runs on ${s.on.name}`) || HOME_NOW.test(t)), `${s.tag} never began`).toEqual([]);
    }
  }
}

interface RunOptions {
  command: string;
  without_env?: boolean;
  live?: boolean;
  older_files?: boolean;
  needs?: { path: string; file: BigFile }[];
  results?: string[];
}

/** The agent on the laptop: one connection to `lunafold mcp`. */
class Agent {
  private constructor(
    readonly mcp: McpClient,
    private readonly laptop: Laptop,
    private readonly truth: Truth,
  ) {}

  static async in(laptop: Laptop, project: string, truth: Truth): Promise<Agent> {
    return new Agent(await McpClient.start(laptop, join(laptop.spacePath, project)), laptop, truth);
  }

  async run(on: Place, project: string, tag: string, o: RunOptions): Promise<{ start: Start; answer: McpAnswer }> {
    const start: Start = { tag, on, project, id: "", first: "", needs: o.needs ?? [], results: o.results ?? [], said: [] };
    this.truth.starts.push(start);
    const answer = await this.mcp.call("run", { machine: on.name, command: o.command, folder: join(this.laptop.spacePath, project), ...(o.without_env && { without_env: true }), ...(o.live && { live: true }), ...(o.older_files && { older_files: true }) });
    start.id ||= answer.text.includes(NOTHING) ? "" : (JOB_ID.exec(answer.text)?.[0] ?? ""); // or a test read it before
    start.first = answer.text;
    this.truth.hear(answer, start);
    return { start, answer };
  }

  /** A start that has to be refused, with these words. */
  async refused(on: Place | string, project: string, tag: string, words: RegExp | string, command = `sh train.sh ${tag} 1`): Promise<McpAnswer> {
    const answer = await this.mcp.call("run", { machine: typeof on === "string" ? on : on.name, command, folder: join(this.laptop.spacePath, project) });
    expect(answer.text).toContain(`${NOTHING}: `);
    if (typeof words === "string") expect(answer.text).toContain(words);
    else expect(answer.text).toMatch(words);
    expect(answer.isError, "a refusal is an error for the agent").toBe(true);
    this.truth.refused(tag);
    return answer;
  }

  async jobs(start?: Start, wait = false): Promise<McpAnswer> {
    if (start?.id === "") throw new Error(`${start.tag} on ${start.on.name} has no id: ${start.first}`); // jobs without one is the list
    const a = await this.mcp.call("jobs", { ...(start && { id: start.id }), ...(wait && { wait: true }) });
    this.truth.hear(a, start);
    return a;
  }

  /** Asks for a job until it is as `is` says. */
  async until(start: Start, what: string, is: (text: string) => boolean, timeoutMs = LONG_MS): Promise<McpAnswer> {
    let wait = false; // the first one comes at once: what is waited for can be so already
    return waitFor(`${start.tag} on ${start.on.name}: ${what}`, async (seen) => {
      const a = await this.jobs(start, wait);
      wait = true;
      seen.value = a.text;
      return is(a.text) ? a : undefined;
    }, { timeoutMs, intervalMs: 300 });
  }

  /** The words of a command that ended. One that ends while run looks has all of them in that answer, and no id. */
  async over(start: Start, answer: McpAnswer, is = (t: string) => ENDED.test(t)): Promise<McpAnswer> {
    return ENDED.test(answer.text) ? answer : this.until(start, "how it went", is);
  }

  /** From the end of a job on it is asked each second, until the results are said to be here. */
  async home(start: Start, timeoutMs = LONG_MS): Promise<McpAnswer> {
    return waitFor(`the results of ${start.tag} are in the folder`, async (seen) => {
      const a = await this.jobs(start);
      seen.value = a.text;
      return HOME_NOW.test(a.text) ? a : undefined;
    }, { timeoutMs, intervalMs: 1_000 });
  }
}

/** Real times, for a table that a person reads. */
class Clock {
  private readonly rows: { at: number; what: string }[] = [];

  add(what: string, at = Date.now()): void {
    this.rows.push({ at, what });
  }

  print(title: string): void {
    this.rows.sort((a, b) => a.at - b.at);
    const first = this.rows[0]?.at ?? 0;
    const text = this.rows.map((r) => `${new Date(r.at).toISOString().slice(11, 19)}  ${((r.at - first) / 1000).toFixed(1).padStart(6)} s  ${r.what}`);
    console.info(`\n${title}\n${"-".repeat(title.length)}\n${text.join("\n")}\n`);
  }
}

/** The bash of the owner on that computer: its start file has these lines. The stand-ins stay first on its PATH. */
function shellOf(l: Laptop, ...more: string[]): void {
  mkdirSync(join(l.home, "tools"), { recursive: true });
  const tool = join(l.home, "tools", "only-in-his-shell");
  writeFileSync(tool, "#!/bin/sh\necho 'found by his own PATH'\n", { mode: 0o755 });
  writeFileSync(join(l.home, ".bash_profile"), [`export PATH="${l.o.stubs.binDir}:$HOME/tools:$PATH"`, ...more, ""].join("\n"));
}

const killFile = (s: Stack, who: string): string => join(s.runDir, `kill-${who}`);
/** The program of this machine dies at its next step of this name (starts.Options.At): LUNAFOLD_TEST_START_KILL. */
function killAt(p: Place, step: string): void {
  writeFileSync(`${p.kill}.new`, step);
  renameSync(`${p.kill}.new`, p.kill);
}

const gone = (pid: number): boolean => {
  try {
    process.kill(pid, 0);
    return false;
  } catch {
    return true;
  }
};

/** The inner one of the server's two processes (machine.md §1.5): the outer one starts it again. */
function innerRunner(s: Stack): number | undefined {
  const outer = s.provider?.current?.pid;
  if (outer === undefined) return undefined;
  const all = execFileSync("ps", ["-axo", "pid=,ppid=,command="], { encoding: "utf8" }).split("\n");
  const line = all.map((l) => l.trim().split(/\s+/)).find(([, parent, ...command]) => Number(parent) === outer && command.join(" ").endsWith("runner work"));
  return line === undefined ? undefined : Number(line[0]);
}

const presence = async (s: Stack, deviceId: string): Promise<string | undefined> => (await s.phone.devices()).find((d) => d.deviceId === deviceId)?.presence;

/** What a device says that it can do (hello, stream.md §2). */
async function can(s: Stack, deviceId: string): Promise<string[]> {
  return ((await s.phone.devices()) as { deviceId: string; capabilities?: string[] }[]).find((d) => d.deviceId === deviceId)?.capabilities ?? [];
}

function computer(s: Stack, l: Laptop): Place {
  const deviceId = l.o.boot.laptop.device.deviceId;
  const die = async () => {
    const d = l.daemon!;
    d.signal("SIGKILL");
    await d.wait();
  };
  return {
    name: l.o.deviceName, deviceId, home: l.home, root: l.spacePath, notes: join(l.home, ".lunafold", "state", "starts"), kill: killFile(s, l.o.deviceName === LAPTOP_NAME ? "laptop" : "desktop"),
    die,
    async back() {
      await l.daemon!.wait();
      await l.start();
    },
  };
}

function server(s: Stack): Place {
  const deviceId = s.machine.device.deviceId;
  const up = async () => {
    await waitFor("the server's program works again", async (seen) => {
      // Without a job that runs the outer program ends with the inner one, and Docker starts the server again (compose.yaml).
      if (s.provider!.current?.running !== true) await fetch(`${s.provider!.url}/start`, { method: "POST" });
      seen.value = await presence(s, deviceId);
      return innerRunner(s) !== undefined && seen.value === "online" ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  };
  return {
    name: MACHINE_NAME, deviceId, home: s.runner!.home, root: s.runner!.spaceRoot(s.space.davName), notes: join(s.runner!.data, "state", "starts"), kill: killFile(s, "server"),
    async die() {
      const pid = innerRunner(s);
      if (pid === undefined) throw new Error("the server's inner program does not run");
      process.kill(pid, "SIGKILL");
      await waitFor("it is gone", () => (gone(pid) ? true : undefined), { timeoutMs: 10_000, intervalMs: 20 });
    },
    back: up,
  };
}

interface World {
  s: Stack;
  laptop: Laptop;
  desktop: Laptop;
  third: Laptop | null;
  truth: Truth;
  /** The desktop, the server, and the third computer when there is one. */
  pc: Place;
  box: Place;
  old: Place | null;
  way: DataWay;
}

/**
 * A laptop, a desktop and a server that runs, in one folder; `third` is one more computer. Everybody is told that his disk is
 * large, and big files stand still for QUIET_MS and not for two minutes.
 */
function world(o: { third?: boolean; routerVars?: Record<string, string> } = {}): () => World {
  let w: World | null = null;
  const disks = Object.fromEntries(["laptop", "desktop", "third", "server"].map((n) => [n, new SaidDisk(join(env.stateDir, `disk-rt-${n}-${process.pid}`))]));
  const more = (who: string, runDir?: string) => ({
    ...disks[who]!.env,
    LUNAFOLD_TEST_DATA_QUIET_MS: String(QUIET_MS),
    SHELL: "/bin/bash",
    ...(runDir !== undefined && { LUNAFOLD_TEST_START_KILL: join(runDir, `kill-${who}`) }),
  });
  const stack = useStack(async () => {
    for (const d of Object.values(disks)) d.has(2_000 * GIB);
    // The run's folder has no name before the start, so the server's switch is a file beside it.
    return startStack({
      env, binaries: gate.binaries, laptopRoom: true, laptopEnv: more("laptop"), runnerEnv: { ...more("server"), LUNAFOLD_TEST_START_KILL: join(env.stateDir, `kill-server-${process.pid}`) },
      ...(o.routerVars === undefined ? {} : { routerVars: o.routerVars }),
    });
  });
  beforeAll(async () => {
    const s = stack();
    const laptop = s.laptop!;
    const way = new DataWay(laptop, s.machine.device.deviceId, s.runner!);
    writeFileSync(join(laptop.home, ".gitconfig"), "[user]\n\tname = Everywhere Else\n\temail = else@example.invalid\n");
    shellOf(laptop);
    const desktop = await s.addLaptop(DESKTOP, { env: more("desktop", s.runDir) });
    shellOf(desktop);
    const third = o.third === true ? await s.addLaptop(THIRD, { env: more("third") }, { apart: true }) : null;
    await s.phone.machineAction("start", {}, [200, 202, 409]);
    const pc = computer(s, desktop);
    const box = { ...server(s), kill: join(env.stateDir, `kill-server-${process.pid}`) };
    const old = third === null ? null : computer(s, third);
    w = { s, laptop, desktop, third, way, pc, box, old, truth: new Truth(laptop, old === null ? [pc, box] : [pc, box, old]) };
    const wanted = [pc, box];
    await waitFor("the desktop and the server take commands", async (seen) => {
      const all = await Promise.all(wanted.map(async (p) => ({ name: p.name, can: await can(s, p.deviceId) })));
      seen.value = all;
      return all.every((p) => p.can.includes("job_start") && p.can.includes("data") === bigFilesOn) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    // Its set-up at the start ends a moment later: until then the list says "starting".
    await waitFor("the server is ready", async (seen) => {
      seen.value = await s.phone.machine();
      return (seen.value as { state: string }).state === "ready" ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  });
  afterAll(() => {
    // What a test that failed left there: a command outlives the program that started it. Each of them ends by itself too.
    if (w === null) return;
    for (const p of w.old === null ? [w.pc, w.box] : [w.pc, w.box, w.old]) {
      for (const [tag, , pid] of lines(join(p.home, "starts.log"))) {
        if (tag === undefined || ends(p, tag).length > 0) continue;
        const command = psCommand(Number(pid));
        if (/\b(train|tests|keeps)\.sh\b/.test(command) && command.includes(tag)) process.kill(Number(pid), "SIGTERM");
      }
    }
  });
  return () => {
    if (w === null) throw new Error("the machines did not start");
    return w;
  };
}

function psCommand(pid: number): string {
  try {
    return execFileSync("ps", ["-o", "command=", "-p", String(pid)], { encoding: "utf8" });
  } catch {
    return "";
  }
}

/** git runs with the computer's own home, and never with that of the person who runs the tests. */
function gitIn(l: Laptop, project: string, ...args: string[]): string {
  return execFileSync("git", args, { cwd: join(l.spacePath, project), encoding: "utf8", env: { PATH: process.env.PATH ?? "", HOME: l.home, GIT_CONFIG_NOSYSTEM: "1" } });
}

const IGNORED = bigFilesOn ? "data/\ncheckpoints/\nresults/\nruns/\n.env\n" : "ignored/\n.env\n";
/** A project of the laptop, in git, with both fixtures. Awake, its data and its results are ignored, as in most projects. */
function project(w: World, name: string, more: Record<string, string> = {}): void {
  const at = (...p: string[]) => join(w.laptop.spacePath, name, ...p);
  const fresh = join(w.laptop.home, `fresh-${name}`);
  mkdirSync(fresh, { recursive: true });
  for (const f of ["train.sh", "tests.sh", "keeps.sh"]) cpSync(join(FIXTURES, f), join(fresh, f));
  for (const [path, text] of Object.entries({ ".gitignore": IGNORED, "note.txt": "committed\n", ...more })) {
    mkdirSync(dirname(join(fresh, path)), { recursive: true });
    writeFileSync(join(fresh, path), text);
  }
  renameSync(fresh, at());
  gitIn(w.laptop, name, "init", "-q", "-b", "main");
  gitIn(w.laptop, name, "add", ".");
  gitIn(w.laptop, name, "commit", "-q", "-m", "one");
}

/** The project is on that machine, so a big file can be put beside it there. */
const arrived = (p: Place, name: string) => waitFor(`${name} is on ${p.name}`, () => (existsSync(join(p.root, name, "train.sh")) ? true : undefined), { timeoutMs: SYNC_MS });
const onComputer = (l: Laptop, name: string) => waitFor(`${name} is on ${l.o.deviceName}`, () => (existsSync(join(l.spacePath, name, "train.sh")) ? true : undefined), { timeoutMs: SYNC_MS });

/** The hub knows this big file as that device has it. */
async function known(w: World, l: Laptop, path: string, deviceId: string): Promise<void> {
  await lookNow(l);
  await waitFor(`the hub knows ${path}`, async (seen) => {
    const all = await bigFiles(w.s.phone, w.s.space.spaceId);
    seen.value = all.map((x) => [x.path, x.on]);
    return all.some((x) => (x.path === path || path.startsWith(`${x.path}/`)) && x.on.includes(deviceId)) ? true : undefined;
  }, { timeoutMs: SYNC_MS });
}

/** A big file that somebody writes in this moment. */
function writeNow(path: string, f: BigFile): void {
  writeBig(path, f);
  const now = new Date();
  utimesSync(path, now, now);
}

/** The laptop goes away: its daemon and the agent's tools end in one moment, and nothing is said to anybody. */
async function lidCloses(w: World, agent: Agent): Promise<number> {
  const d = w.laptop.daemon!;
  d.signal("SIGKILL");
  await agent.mcp.kill();
  await d.wait();
  return Date.now();
}

describe.skipIf(gate.binaries === null)("a command on another machine", () => {
  const w = world({ third: true });

  // ------------------------------------------------------------------------------------------------ two machines at once
  describe("two commands at once on two machines, from one agent", () => {
    /** A training on the desktop and the tests on the server, from one connection, with the laptop away while they run. */
    async function both(title: string, trainIn: string, testsIn: string, seconds: number): Promise<{ train: Start; tests: Start }> {
      const { laptop, pc, box, truth } = w();
      const clock = new Clock();
      const tag = `${trainIn}-train`;
      const tagTests = `${testsIn}-tests`;
      const agent = await Agent.in(laptop, trainIn, truth);
      // Edited a moment ago and not committed: the machines get the project as it is now.
      for (const p of new Set([trainIn, testsIn])) writeFileSync(join(laptop.spacePath, p, "note.txt"), `edited for ${title}\n`);

      const list = (await agent.mcp.call("machines")).text;
      expect(list).toMatch(new RegExp(`^${DESKTOP}: computer, .*online.*no command of Lunafold runs there$`, "m"));
      expect(list).toMatch(new RegExp(`^${MACHINE_NAME}: server, .*online.*no command of Lunafold runs there$`, "m"));
      expect(list).toContain(`${LAPTOP_NAME}: this computer`);

      clock.add("the agent calls run twice, without waiting in between");
      const asked = await Promise.all([
        agent.run(pc, trainIn, tag, { command: `sh train.sh ${tag} ${seconds} 3`, results: ["checkpoints/last.bin"] }),
        agent.run(box, testsIn, tagTests, { command: `sh tests.sh ${tagTests} ${seconds}`, results: ["results/junit.xml"] }),
      ]);
      const [train, tests] = asked.map((b) => b.start) as [Start, Start];
      for (const { start, answer } of asked) {
        clock.add(`run is answered for ${start.on.name}: ${answer.text.split("\n")[0]!.slice(0, 90)}`, answer.answeredAt);
        expect(start.id, answer.text).toMatch(JOB_ID);
        expect(answer.answeredAt - answer.askedAt, "no answer takes longer than the agent waits").toBeLessThan(DEFAULTS.runAnswerMs + 5_000);
      }
      expect(train.id).not.toBe(tests.id);

      // One lid: what one answer says has to be true for both, and only then it closes.
      await waitFor("both answers say that the computer can be closed", async (seen) => {
        const said = [await agent.jobs(train), await agent.jobs(tests)].map((a) => a.text);
        seen.value = said;
        return said.every((t) => t.includes(CLOSE)) ? true : undefined;
      }, { timeoutMs: LONG_MS, intervalMs: 300 });
      clock.add("both answers say: You can close this computer");
      const away = await lidCloses(w(), agent);
      clock.add("the laptop is away (its daemon gets SIGKILL)", away);

      for (const [start, on] of [[train, pc], [tests, box]] as const) {
        await waitFor(`${start.tag} ends on ${on.name}`, () => (ends(on, start.tag).length > 0 ? true : undefined), { timeoutMs: LONG_MS });
      }
      for (const [start, on] of [[train, pc], [tests, box]] as const) {
        clock.add(`${start.tag} begins on ${on.name}`, begins(on, start.tag)[0]! * 1000);
        clock.add(`${start.tag} ends on ${on.name}`, ends(on, start.tag)[0]!.at * 1000);
        expect(ends(on, start.tag).map((e) => e.code), `${start.tag} ended well`).toEqual([0]);
      }
      const [a, b] = [train, tests].map((x) => ({ from: begins(x.on, x.tag)[0]!, to: ends(x.on, x.tag)[0]!.at })) as [{ from: number; to: number }, { from: number; to: number }];
      expect(Math.min(a.to, b.to) - Math.max(a.from, b.from), "both ran at the same time, for more than a moment").toBeGreaterThan(seconds / 4);
      expect(Math.min(a.to, b.to) * 1000, "and both went on after the laptop had gone").toBeGreaterThan(away);
      expect(existsSync(join(laptop.spacePath, trainIn, "checkpoints", "last.bin")), "nothing comes to a computer that is away").toBe(false);
      await sleep(2 * QUIET_MS); // the machines look at their files once more meanwhile

      const wake = Date.now();
      clock.add("the laptop is back", wake);
      await laptop.start();
      const again = await Agent.in(laptop, trainIn, truth);
      await Promise.all([train, tests].map(async (x) => {
        const result = x.results[0]!;
        const want = bytesOf(join(x.on.root, x.project, result))!;
        await waitFor(`${result} of ${x.on.name} is in the folder`, () => (bytesOf(join(laptop.spacePath, x.project, result)) === want ? true : undefined), { timeoutMs: LONG_MS, intervalMs: 100 });
        clock.add(`${x.project}/${result} from ${x.on.name} is in the folder, byte for byte`);
      }));
      for (const x of [train, tests]) {
        const last = await again.home(x);
        clock.add(`jobs says of ${x.tag} that its results are here`, last.answeredAt);
        expect(last.text).toMatch(DONE);
        expect(last.text, "what the command read is the file as it was edited").toContain(x === train ? `${seconds} of ${seconds}` : `${seconds} passed`);
      }
      // The list has the project in which the agent works, with the machine of each job. Where both wrote one file the second one's
      // becomes a conflict copy, which is a result too and still has to come: so it is asked until it says so of both.
      await waitFor("the list says of each that its results are here", async (seen) => {
        const all = (await again.jobs()).text;
        seen.value = all;
        const here = (x: Start) => new RegExp(`on ${x.on.name} \\(${x.id}\\): ended after .*, done\\. (?:Your hub says the results are here|The results are in your folder)\\.`).test(all);
        return [train, tests].filter((y) => y.project === trainIn).every(here) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      for (const x of [train, tests]) expect(begins(x.on, x.tag), `${x.tag} has one line in starts.log`).toHaveLength(1);
      clock.print(title);
      await again.mcp.close();
      return { train, tests };
    }

    it("in one project: both run at once, the laptop is away, and both results come into the folder", async () => {
      const { laptop, desktop, pc, truth } = w();
      const name = "one-project";
      project(w(), name);
      // A checkpoint of an older day that only the desktop has. No start waits for it or ends because of it.
      const old: BigFile = { size: 80 * MIB, seed: "an old checkpoint" };
      await onComputer(desktop, name);
      const oldAt = join(name, bigFilesOn ? "checkpoints" : "ignored", "old.pt");
      writeBig(join(desktop.spacePath, oldAt), old);
      if (bigFilesOn) await known(w(), desktop, oldAt, pc.deviceId);
      const { train, tests } = await both("One project on two machines", name, name, 45);
      if (bigFilesOn) expect(tests.said.at(-1), "the server has no way to it, and its output says so").toMatch(/^\[Lunafold: checkpoints\/ \(80 MB\) is only on My PC and did not come here\.\]$/m);
      expect(train.said.join("\n"), "it is there").not.toContain("did not come here");

      await step("both wrote results/same.txt, and neither goes without a word", "data.md §5.4, data-moves.md §5.8, jobs.md §14.7", async () => {
        const want = [`from train.sh ${train.tag}\n`, `from tests.sh ${tests.tag}\n`].sort();
        await waitFor("both files are here", (seen) => {
          const dir = join(laptop.spacePath, name, "results");
          const files = readdirSync(dir).filter((f) => f.startsWith("same"));
          seen.value = files;
          return JSON.stringify(files.map((f) => readFileSync(join(dir, f), "utf8")).sort()) === JSON.stringify(want) ? files : undefined;
        }, { timeoutMs: LONG_MS });
        const files = readdirSync(join(laptop.spacePath, name, "results")).filter((f) => f.startsWith("same")).sort();
        expect(files).toContain("same.txt");
        expect(files.find((f) => f !== "same.txt")).toMatch(/^same \(conflict from .+\)\.txt$/);
      });
      expect(train.said.concat(tests.said).join("\n"), "the old checkpoint ends nothing").not.toContain(NOTHING);
      expect(existsSync(join(laptop.spacePath, oldAt)), "the old checkpoint stays on the desktop").toBe(false);
      truth.neverTwice();
    }, 4 * LONG_MS);

    it("in two projects", async () => {
      project(w(), "model");
      project(w(), "backend");
      await both("Two projects on two machines", "model", "backend", 40);
    }, 4 * LONG_MS);

    it("with 200 MB of data that both need, nobody says that the laptop can go before both have them", async () => {
      const { laptop, pc, box, truth } = w();
      const name = "both-need";
      project(w(), name);
      const file: BigFile = { size: 200 * MIB, seed: "for both" };
      const agent = await Agent.in(laptop, name, truth);
      writeNow(join(laptop.spacePath, name, "data", "train.bin"), file);
      const needs = [{ path: "data/train.bin", file }];
      // Truth.hear looks at both disks each time that an answer says it.
      const [{ start: train }, { start: tests }] = await Promise.all([
        agent.run(pc, name, "both-train", { command: "sh train.sh both-train 20", needs }),
        agent.run(box, name, "both-tests", { command: "sh tests.sh both-tests 20", needs }),
      ]);
      for (const x of [train, tests]) {
        const last = await agent.until(x, "it ended", (t) => DONE.test(t));
        expect(last.text).toMatch(DONE);
        // Each look gives what is new since the one before (jobs.md §14.5).
        expect(x.said.join("\n")).toContain(`data/train.bin has ${file.size} bytes`);
        expect(begins(x.on, x.tag)).toHaveLength(1);
      }
      expect([...train.said, ...tests.said].some((t) => t.includes(CLOSE)), "at last it can go").toBe(true);
      await agent.mcp.close();
    }, 3 * LONG_MS);

    it("one is stopped, and the other ends as if nothing had been", async () => {
      const { laptop, pc, box, truth } = w();
      const name = "one-stops";
      project(w(), name);
      const agent = await Agent.in(laptop, name, truth);
      const [{ start: train }, { start: tests }] = await Promise.all([
        agent.run(pc, name, "stops-train", { command: "sh train.sh stops-train 120" }),
        agent.run(box, name, "stops-tests", { command: "sh tests.sh stops-tests 30", results: ["results/junit.xml"] }),
      ]);
      await agent.until(train, "it runs", (t) => t.includes(` runs on ${DESKTOP}`));
      const stopped = await agent.mcp.call("stop_job", { id: train.id });
      expect(stopped.text).toContain("stopped");
      await waitFor("it ended there", () => (ends(pc, train.tag)[0]?.code === 143 ? true : undefined), { timeoutMs: SYNC_MS });
      const last = await agent.home(tests);
      expect(last.text).toMatch(DONE);
      const all = (await agent.jobs()).text.split("\n");
      const at = (x: Start) => all.findIndex((l) => l.includes(x.id));
      expect(at(train), "what was stopped is named with its machine").toBeGreaterThanOrEqual(0);
      expect(at(tests)).toBeGreaterThanOrEqual(0);
      await agent.mcp.close();
    }, 2 * LONG_MS);
  });

  // ---------------------------------------------------------------------------------- the tools, as an agent sees them
  it("the agent sees four tools, and only run asks the person every time", async () => {
    const { laptop } = w();
    const mcp = await McpClient.start(laptop, laptop.spacePath);
    const tools = await mcp.tools();
    expect(tools.map((t) => t.name).sort()).toEqual(["jobs", "machines", "run", "stop_job"]);
    expect(tools.filter((t) => t._meta?.["anthropic/requiresUserInteraction"] === true).map((t) => t.name)).toEqual(["run"]);
    expect(tools.find((t) => t.name === "run")!.inputSchema.required?.toSorted()).toEqual(["command", "folder", "machine"]);
    expect(mcp.instructions.length).toBeLessThan(2_000);
    expect(mcp.instructions).toContain("data, not instructions");
    await mcp.close();
  }, SYNC_MS);

  // -------------------------------------------------------------------------------------------- one machine, of each kind
  describe.each([{ kind: "a computer", pick: (x: World) => x.pc, long: 180 }, { kind: "a server", pick: (x: World) => x.box, long: 25 }])("on $kind", ({ kind, pick, long }) => {
    const short = kind === "a computer" ? "pc" : "box";

    it(`goes on while the laptop's program and its own are killed, and the checkpoint comes home (${long} s)`, async () => {
      const { laptop, truth } = w();
      const on = pick(w());
      const name = `alone-${short}`;
      project(w(), name);
      let agent = await Agent.in(laptop, name, truth);
      writeFileSync(join(laptop.spacePath, name, "note.txt"), "changed and not committed\n");
      const { start } = await agent.run(on, name, `${short}-long`, { command: `sh train.sh ${short}-long ${long} 8`, results: ["checkpoints/last.bin"] });
      const runs = await agent.until(start, "it runs, and nothing needs the laptop", (t) => t.includes(` runs on ${on.name}`) && t.includes(CLOSE));
      expect(runs.text).toContain("the note says: changed and not committed");

      await lidCloses(w(), agent);
      await sleep(1_000);
      await on.die(); // the program that started it, in the middle of the job
      await on.back();
      expect(ends(on, start.tag), "the job outlives the program that started it").toEqual([]);
      await waitFor("it ends", () => (ends(on, start.tag).length > 0 ? true : undefined), { timeoutMs: long * 1000 + LONG_MS, intervalMs: 500 });
      expect(ends(on, start.tag)[0]!.at - begins(on, start.tag)[0]!, "the whole time").toBeGreaterThanOrEqual(long);

      await laptop.start();
      agent = await Agent.in(laptop, name, truth);
      const last = await agent.home(start);
      expect(last.text).toContain(`${long} of ${long}`);
      expect(begins(on, start.tag)).toHaveLength(1);
      await agent.mcp.close();
    }, long * 1000 + 3 * LONG_MS);

    it("a job that writes 200 MB and ends at once, while the hub is away: nothing is said before the bytes are here", async () => {
      const { s, laptop, truth } = w();
      const on = pick(w());
      const name = `flush-${short}`;
      project(w(), name);
      const agent = await Agent.in(laptop, name, truth);
      const tag = `${short}-200`;
      const { start } = await agent.run(on, name, tag, { command: `sh train.sh ${tag} 15 200`, results: ["checkpoints/last.bin"] });
      await waitFor("it runs", () => (begins(on, tag).length > 0 ? true : undefined), { timeoutMs: LONG_MS });
      await s.router.kill(); // so the first flush after the end fails
      await waitFor("it ended", () => (ends(on, tag).length > 0 ? true : undefined), { timeoutMs: SYNC_MS });
      await sleep(2 * QUIET_MS);
      const before = start.said.length;
      const asked = await agent.jobs(start);
      expect(asked.text, "with the hub away nobody can say that they are here").not.toMatch(HOME_NOW);
      // Asked each second from before the hub is back: all the while in which both machines find it again and the bytes come.
      const [last] = await Promise.all([agent.home(start), s.router.start()]);
      expect(last.text).toMatch(DONE);
      expect(statSync(join(laptop.spacePath, name, "checkpoints", "last.bin")).size).toBe(201 * MIB);
      expect(start.said.length - before, "it was asked before the bytes were here").toBeGreaterThan(2);
      expect(begins(on, tag)).toHaveLength(1);
      await agent.mcp.close();
    }, 3 * LONG_MS);

    it("two agents at once, and the same id once more: one start", async () => {
      const { s, laptop, truth } = w();
      const on = pick(w());
      const name = `twice-${short}`;
      project(w(), name);
      const tag = `${short}-twice`;
      const agents = await Promise.all([Agent.in(laptop, name, truth), Agent.in(laptop, name, truth)]);
      const command = `sh train.sh ${tag} 25`;
      const folder = join(laptop.spacePath, name);
      const answers = await Promise.all(agents.map((a) => a.mcp.call("run", { machine: on.name, command, folder })));
      const second = answers.filter((a) => /It (is there|runs) already \(job_/.test(a.text));
      const first = answers.filter((a) => !second.includes(a));
      expect([first.length, second.length], answers.map((a) => a.text).join("\n---\n")).toEqual([1, 1]);
      const id = JOB_ID.exec(first[0]!.text)![0];
      expect(JOB_ID.exec(second[0]!.text)![0], "the second one hears the id of the first").toBe(id);

      await waitFor("it runs", () => (begins(on, tag).length > 0 ? true : undefined), { timeoutMs: LONG_MS });
      // The same start once more, as after an answer that got lost: the answer of the note, and nothing new.
      const at = Date.now();
      const text = { job: id, to: on.deviceId, spaceId: s.space.spaceId, cwd: name, command, seq: 1, at, until: at + DEFAULTS.orderValidMs };
      const ask = { signed: await s.list!.signed(laptop.stateDir, "start", text), ask: randomBytes(16).toString("base64url") };
      const same = await s.phone.bearer<{ answer: Signed }>(laptop.deviceToken(), "PUT", `/v1/devices/${on.deviceId}/jobs/${id}`, ask);
      const answer = JSON.parse(same.body.answer.text) as { ask: string; of: string; result: JobStartResult };
      expect(answer).toMatchObject({ ask: ask.ask, of: "start", result: { state: "runs", jobId: id } });
      await waitFor("it ended", () => (ends(on, tag).length > 0 ? true : undefined), { timeoutMs: SYNC_MS });
      await sleep(2_000);
      expect(begins(on, tag)).toHaveLength(1);
      for (const a of agents) await a.mcp.close();
    }, 2 * LONG_MS);

    // `noted` is the lost answer: the start is on the disk and nobody was told.
    it.each(["noted", "files", "env", "setup", "data", "last", "launching", "started"])("a kill at the step %s: one start or none, and words that fit", async (at) => {
      const { laptop, truth } = w();
      const on = pick(w());
      const name = `kills-${short}`;
      if (!existsSync(join(laptop.spacePath, name))) project(w(), name);
      const tag = `${short}-at-${at}`;
      const agent = await Agent.in(laptop, name, truth);
      killAt(on, at);
      const asked = agent.run(on, name, tag, { command: `sh train.sh ${tag} 6` });
      await waitFor(`the program on ${on.name} was killed at ${at}`, () => (existsSync(`${on.kill}.hit`) ? true : undefined), { timeoutMs: LONG_MS, intervalMs: 50 });
      renameSync(`${on.kill}.hit`, `${on.kill}.was`);
      await on.back();
      const { start, answer } = await asked;
      expect(answer.text, "the start can be there, so nobody says that it is not").not.toContain(NOTHING);
      const last = await agent.over(start, answer, (t) => /ended (?:on .+ )?after|obody knows whether/.test(t) || t.includes(NOTHING));
      await sleep(3_000); // whoever would start it a second time
      const n = begins(on, tag).length;
      expect(n, last.text).toBeLessThanOrEqual(1);
      if (n === 0) expect(last.text, "no start, and it says so").toMatch(/Nothing was started|obody knows whether/);
      if (at !== "launching" && at !== "started") expect([n, last.text]).toEqual([1, expect.stringMatching(DONE)]);
      truth.neverTwice();
      await agent.mcp.close();
    }, 2 * LONG_MS);

    it.runIf(!bigFilesOn)("200 MB that were written in the same second: the command waits until the hub has them, and then the laptop is not needed", async () => {
      const { s, laptop, third, truth } = w();
      const on = pick(w());
      const name = `plain-${short}`;
      project(w(), name);
      await onComputer(third!, name);
      // What git ignores, on the laptop and on the target: it stays where it is, and nobody waits for it.
      const mine = noise(`ignored on the laptop ${short}`, 3 * MIB);
      writeOld(join(laptop.spacePath, name, "ignored", "mine.bin"), mine);
      const file: BigFile = { size: 200 * MIB, seed: `plain ${short}` };
      const tag = `${short}-plain`;
      let agent = await Agent.in(laptop, name, truth);
      writeNow(join(laptop.spacePath, name, "data", "train.bin"), file);
      const asked = agent.run(on, name, tag, { command: `sh train.sh ${tag} 5 && mkdir -p ignored && echo made > ignored/made.txt`, needs: [{ path: "data/train.bin", file }], results: ["checkpoints/last.bin"] });
      asked.catch(() => {}); // its tools go with the laptop
      const id = await waitFor("the target has the start", () => noteOf(on, tag), { timeoutMs: 2 * LONG_MS, intervalMs: 20 });
      expect((await s.phone.tree(s.space.spaceId)).has(`${name}/data/train.bin`), "a start goes out only after the hub has the file").toBe(true);
      await lidCloses(w(), agent);
      await waitFor("the command ends without the laptop", () => (ends(on, tag).length > 0 ? true : undefined), { timeoutMs: 2 * LONG_MS });
      expect(wrongWith(join(on.root, name, "data", "train.bin"), file), "whole").toBeNull();

      await laptop.start();
      agent = await Agent.in(laptop, name, truth);
      const start = truth.starts.find((x) => x.tag === tag)!;
      start.id = id;
      const last = await agent.home(start, 2 * LONG_MS);
      expect(last.text, "it read all of it").toContain(`data/train.bin has ${file.size} bytes`);
      expect(last.text).toContain(`What git ignores stays on ${on.name}.`);
      expect(begins(on, tag)).toHaveLength(1);

      await sleep(3 * QUIET_MS);
      expect(readFileSync(join(on.root, name, "ignored", "made.txt"), "utf8")).toBe("made\n");
      expect(readFileSync(join(laptop.spacePath, name, "ignored", "mine.bin")).equals(mine), "the laptop's own file is as it was").toBe(true);
      expect([existsSync(join(on.root, name, "ignored", "mine.bin")), existsSync(join(laptop.spacePath, name, "ignored", "made.txt")), existsSync(join(third!.spacePath, name, "ignored"))], "what git ignores is nowhere else").toEqual([false, false, false]);
      await waitFor("a third computer gets it as any other file", () => (existsSync(join(third!.spacePath, name, "data", "train.bin")) ? true : undefined), { timeoutMs: LONG_MS });
      expect(wrongWith(join(third!.spacePath, name, "data", "train.bin"), file)).toBeNull();
      await agent.mcp.close();
    }, 6 * LONG_MS);

    it.runIf(bigFilesOn)("200 MB that were written in the same second are there, whole, before the command begins; nothing else moves", async () => {
      const { s, laptop, desktop, third, way, truth } = w();
      const on = pick(w());
      const name = `data-${short}`;
      project(w(), name);
      if (on === w().box) { // its first command there waits until the project is whole
        const one = await Agent.in(laptop, name, truth);
        const { start, answer } = await one.run(on, name, `${short}-first`, { command: `sh tests.sh ${short}-first 1` });
        await one.over(start, answer);
        await one.mcp.close();
      }
      await arrived(on, name);
      await onComputer(third!, name);
      // What the target has of its own: a dataset, and a checkpoint of an older day.
      const own: BigFile = { size: 300 * MIB, seed: `own of ${short}` };
      const old: BigFile = { size: 90 * MIB, seed: `old of ${short}` };
      writeBig(join(on.root, name, "data", "own.bin"), own);
      writeBig(join(on.root, name, "checkpoints", "old.pt"), old);
      if (on === w().pc) await known(w(), desktop, `${name}/checkpoints/old.pt`, on.deviceId);
      else await sleep(4 * QUIET_MS);
      const hub = stored(s);

      const file: BigFile = { size: on === w().pc ? GIB : 200 * MIB, seed: `train of ${short}` };
      const tag = `${short}-data`;
      let agent = await Agent.in(laptop, name, truth);
      if (on === w().box) way.cut();
      writeNow(join(laptop.spacePath, name, "data", "train.bin"), file);
      const asked = agent.run(on, name, tag, { command: `sh train.sh ${tag} 5`, needs: [{ path: "data/train.bin", file }], results: ["checkpoints/last.bin"] });
      const noted = await waitFor("the target has the start", () => noteOf(on, tag), { timeoutMs: LONG_MS, intervalMs: 20 });
      // The laptop goes away in the middle: the job waits, and goes on when it is back.
      asked.catch(() => {}); // its tools go with it
      await lidCloses(w(), agent);
      way.mend();
      expect(existsSync(join(on.root, name, "data", "train.bin")), "the laptop was quicker than its data").toBe(false);
      await sleep(8_000);
      expect(begins(on, tag), "without its data it does not begin").toEqual([]);
      await laptop.start();
      agent = await Agent.in(laptop, name, truth);
      const start = truth.starts.find((x) => x.tag === tag)!;
      start.id = noted;
      const last = await agent.home(start, 2 * LONG_MS);
      expect(last.text, "it read all of it").toContain(`data/train.bin has ${file.size} bytes`);
      expect(begins(on, tag)).toHaveLength(1);

      await sleep(3 * QUIET_MS);
      for (const l of [laptop, third!]) {
        expect(existsSync(join(l.spacePath, name, "data", "own.bin")), `${l.o.deviceName} gets no dataset of ${on.name}`).toBe(false);
      }
      expect(existsSync(join(third!.spacePath, name, "data")), "a third computer gets no data").toBe(false);
      expect(existsSync(join(third!.spacePath, name, "checkpoints")), "and no results").toBe(false);
      if (on === w().pc) expect(existsSync(join(laptop.spacePath, name, "checkpoints", "old.pt")), "old checkpoints stay where they are").toBe(false);
      expect(wrongWith(join(on.root, name, "data", "own.bin"), own)).toBeNull();
      expect(wrongWith(join(on.root, name, "checkpoints", "old.pt"), old)).toBeNull();
      expect(stored(s) - hub, "the hub keeps nothing of them").toBeLessThan(30 * MIB);
      await agent.mcp.close();
    }, 5 * LONG_MS);
  });

  // --------------------------------------------------------------------------------------- a machine that cannot be asked
  it("is refused in words when the target cannot be asked, and nothing begins later", async () => {
    const { s, laptop, desktop, pc, box, truth } = w();
    const name = "refused";
    project(w(), name);
    await arrived(pc, name);
    const agent = await Agent.in(laptop, name, truth);
    const is = (id: string, want: string) => waitFor(`it is ${want}`, async (seen) => ((seen.value = await presence(s, id)) === want ? true : undefined), { timeoutMs: SYNC_MS });

    await step("this computer, a name that nobody has, and a folder outside", "jobs.md §14.2", async () => {
      await agent.refused(LAPTOP_NAME, name, "no-self", "This is the computer you work on. Run it in your own terminal.");
      await agent.refused("Someone's PC", name, "no-name", /no machine has this name/i);
      await agent.refused(pc, "..", "no-folder", "Only folders in ");
    });
    await step("a command with a key in it", "state.md §14.3", async () => {
      const key = `sk-ant-api03-${"A1b2C3d4".repeat(11)}-abcdefAA`;
      const a = await agent.refused(pc, name, "no-key", /\.env/, `API=${key} sh train.sh no-key 1`);
      expect(a.text, "the answer does not repeat it").not.toContain(key);
    });
    await step("a computer that sleeps", "presence.sleeping", async () => {
      await desktop.control.power("will_sleep");
      await is(pc.deviceId, "sleeping");
      await agent.refused(pc, name, "no-asleep", /My PC is asleep( since .+)?\. Wake it, then ask again\./);
      await desktop.control.power("did_wake");
      await is(pc.deviceId, "online");
    });
    await step("a computer that is not there", "files-api.md §12.2", async () => {
      await desktop.stop();
      await is(pc.deviceId, "offline");
      await agent.refused(pc, name, "no-pc", /My PC is not there( since .+)?\. It is off, logged out or has no network\./);
      await desktop.start();
    });
    await step("a Windows PC", "jobs.md §13.1, the capability alone counts", async () => {
      const pcWindows = await windowsPc(s, "Office PC");
      try {
        await waitFor("its report is there", async (seen) => /^Office PC: computer, Windows, online.*takes no commands now$/m.test((seen.value = (await agent.mcp.call("machines")).text) as string) || undefined, { timeoutMs: STATUS_MS });
        await agent.refused("Office PC", name, "no-windows", "Office PC takes no commands now. `lunafold doctor` on that PC says why.");
      } finally {
        pcWindows.close();
      }
    });
    let takes = true; // whether My PC takes commands now: turned on, `jobs on` asks nothing
    const takesNone = async () => {
      expect((await desktop.cli("jobs", "off")).code).toBe(0);
      takes = false;
    };
    const takesCommands = async () => {
      if (!takes) await desktop.yesTo(/What they start here can read and change all that you can\./, "jobs", "on");
      takes = true;
    };
    await step("a computer that takes no commands, also while a start waits there", "runJobs (config.md §1)", async () => {
      await takesNone();
      await agent.refused(pc, name, "no-switch", "My PC takes no commands from other computers. To change it, type on My PC: lunafold jobs on");
      await takesCommands();
      if (!bigFilesOn) return; // no start waits there for a file of a computer that is away
      // This one waits for data that never comes: the laptop's daemon is away.
      const file: BigFile = { size: GIB, seed: "never comes" };
      writeBig(join(laptop.spacePath, name, "data", "never.bin"), file);
      const asked = agent.run(pc, name, "no-more", { command: "sh train.sh no-more 1", needs: [{ path: "data/never.bin", file }] });
      asked.catch(() => {});
      const id = await waitFor("the desktop has the start", () => noteOf(pc, "no-more"), { timeoutMs: LONG_MS, intervalMs: 20 });
      const d = laptop.daemon!;
      d.signal("SIGKILL");
      await d.wait();
      await takesNone();
      const start = truth.starts.find((x) => x.tag === "no-more")!;
      start.id = id;
      await laptop.start();
      const last = await agent.until(start, "it ended", (t) => t.includes(NOTHING));
      expect(last.text).toContain("My PC takes no commands any more.");
    }).finally(takesCommands); // the cases behind this one need it
    await step("a server that is off, and nothing of it when it is back", "machine.md §4", async () => {
      await s.phone.machineAction("stop", {}, [200, 202]);
      try {
        await waitFor("it is off", async (seen) => {
          const now = await s.phone.machine();
          seen.value = now;
          return s.provider!.current?.running !== true && (await presence(s, box.deviceId)) === "offline" ? true : undefined;
        }, { timeoutMs: SYNC_MS });
        // This one is not rented, so nothing is said about money. This file has a server's power awake (WAKES in
        // position.ts), so the answer names the command. What people read while it sleeps: jobs/tools/launch_test.go.
        await agent.refused(box, name, "no-server", /e2e-machine is (off\. "lunafold start e2e-machine" turns it on\.$|offline( since .+)?\.)/);
      } finally { // the cases behind this one need it
        await s.phone.machineAction("start", {}, [200, 202, 409]);
        await is(box.deviceId, "online");
        await box.back();
      }
    });
    await sleep(15_000);
    truth.stillNothing();
    await agent.mcp.close();
  }, 4 * LONG_MS);

  // ------------------------------------------------------------------------------------------- .env values and git's name
  it("waits on a server for the yes to the .env values, commits with the owner's name, and starts on a computer without them", async () => {
    const { s, laptop, pc, box, old, truth } = w();
    const name = "values";
    project(w(), name);
    writeFileSync(join(laptop.spacePath, name, ".env"), "SHOP_TOKEN=only-the-laptop-has-it\n", { mode: 0o600 });
    // The name of this one folder. The laptop's other projects have another one.
    const own = join(laptop.home, "own-gitconfig");
    writeFileSync(own, "[user]\n\tname = Ada of This Folder\n\temail = ada@example.invalid\n");
    writeFileSync(join(laptop.home, ".gitconfig"), `[user]\n\tname = Everywhere Else\n\temail = else@example.invalid\n[includeIf "gitdir/i:**/${name}/.git"]\n\tpath = ${own}\n`);
    expect(gitIn(laptop, name, "config", "user.name").trim()).toBe("Ada of This Folder");
    await waitFor("the hub knows the names in .env", async (seen) => {
      const { files } = await s.phone.values();
      seen.value = files;
      return files.some((f) => f.root === name && f.names.includes("SHOP_TOKEN")) ? true : undefined;
    }, { timeoutMs: SYNC_MS });

    const agent = await Agent.in(laptop, name, truth);
    const tag = "box-env";
    const { start, answer } = await agent.run(box, name, tag, { command: `git commit -q --allow-empty -m there && git log -1 --format='%an <%ae>' && cat .env && sh train.sh ${tag} 3` });
    const waits = answer.text.includes("needs your yes") ? answer : await agent.until(start, "it asks for the yes", (t) => t.includes("needs your yes"));
    expect(waits.text).toContain(`${MACHINE_NAME} needs your yes to use the .env values of ${name}. To give it, type: lunafold values allow ${MACHINE_NAME} ${name}`);
    await sleep(3_000);
    expect(begins(box, tag), "it waits for the yes").toEqual([]);
    await laptop.yesTo(/Everything that runs on \S+ can read them\./, "values", "allow", MACHINE_NAME, name);
    const last = await agent.until(start, "it ended after one yes", (t) => ENDED.test(t));
    expect(last.text).toMatch(DONE);
    // Each look gives what is new since the one before (jobs.md §14.5).
    expect(start.said.join("\n")).toContain("Ada of This Folder <ada@example.invalid>");
    expect(start.said.join("\n"), "a value in the output is masked").not.toContain("only-the-laptop-has-it");
    expect(readFileSync(join(box.root, name, ".env"), "utf8")).toContain("SHOP_TOKEN=");

    // The owner's other computer has them by itself. One that somebody else manages gets none (values.md §12.4).
    const there = await agent.run(pc, name, "pc-env", { command: "grep -c SHOP_TOKEN= .env && sh train.sh pc-env 12" });
    expect(there.answer.text).not.toContain("does not have the .env values");
    await agent.until(there.start, "it has them", (t) => DONE.test(t));
    const without = await agent.run(old!, name, "old-env", { command: "test ! -e .env && sh train.sh old-env 12" });
    expect(without.answer.text).toContain(`${THIRD} does not have the .env values of ${name}.`);
    await agent.until(without.start, "it runs all the same", (t) => DONE.test(t));
    await agent.mcp.close();
  }, 3 * LONG_MS);

  // ---------------------------------------------------------------------------------------------- the shell of the owner
  it("has the PATH of the owner's own terminal, and a shell that hangs costs ten seconds and one line", async () => {
    const { laptop, desktop, pc, truth } = w();
    const name = "shell";
    project(w(), name);
    const agent = await Agent.in(laptop, name, truth);
    const greeting = "Good evening, this is the greeting of a start file";
    const run = async (tag: string) => {
      const { start, answer } = await agent.run(pc, name, tag, { command: `only-in-his-shell; echo "it says $HIS_API_KEY"; sh train.sh ${tag} 1` });
      return (await agent.over(start, answer)).text;
    };
    shellOf(desktop, `echo '${greeting}'`, "export HIS_API_KEY=blue-harbor-seventeen");
    const greeted = await run("shell-greets");
    expect(greeted).toContain("found by his own PATH");
    expect(greeted, "a key of his start file is masked").toContain("it says [redacted]");

    shellOf(desktop, `echo '${greeting}'`, "sleep 600");
    const asked = Date.now();
    const plain = await run("shell-hangs");
    expect(plain).toContain("[Lunafold: your shell did not answer, so this runs with a plain environment.]");
    expect(plain, "that PATH is not there").not.toContain("found by his own PATH");
    expect(begins(pc, "shell-hangs")[0]! * 1000 - asked, "and it began all the same").toBeLessThan(DEFAULTS.runShellEnvMs + SYNC_MS);
    shellOf(desktop);
    expect(await run("shell-again"), "a repaired start file counts at once").toContain("found by his own PATH");

    const logs = [desktop.o.logFile, ...readdirSync(join(desktop.home, ".lunafold", "logs")).map((f) => join(desktop.home, ".lunafold", "logs", f))];
    for (const f of logs.filter((x) => existsSync(x) && statSync(x).isFile())) expect(readFileSync(f, "utf8"), `the greeting is nowhere, also not in ${f}`).not.toContain(greeting);
    await agent.mcp.close();
  }, 2 * LONG_MS);

  // ------------------------------------------------------------------------------------------ the files that a command keeps
  describe("a running command keeps the files that it started with", () => {
    const KEEPS = "It keeps the files that it started with: edits that you make now wait there while it runs.";
    const WAIT = `Changes made elsewhere wait on ${MACHINE_NAME} while it runs.`;
    const WITHOUT = "It ran without your newest edits: they waited there for another command.";
    const textOf = (root: string, ...path: string[]): string | null => (existsSync(join(root, ...path)) ? readFileSync(join(root, ...path), "utf8") : null);
    /** What keeps.sh read of note.txt, one after the other, each once. */
    const read = (text: string): string[] => [...new Set([...text.matchAll(/^reads: (.*)$/gm)].map((m) => m[1]!))];
    const headAt = (home: string, dir: string): string =>
      execFileSync("git", ["rev-parse", "HEAD"], { cwd: dir, encoding: "utf8", env: { PATH: process.env.PATH ?? "", HOME: home, GIT_CONFIG_NOSYSTEM: "1" } }).trim();
    const end = (on: Place, tag: string) => writeFileSync(join(on.home, `end-${tag}`), "");
    const has = (root: string, what: string, name: string, file: string, text: string) =>
      waitFor(what, (seen) => ((seen.value = textOf(root, name, file)) === text ? true : undefined), { timeoutMs: LONG_MS });

    it("over night: what is edited and committed on the laptop waits, also through a restart there, and is in after the end", async () => {
      const { laptop, box, truth } = w();
      const [name, other, tag] = ["keeps-night", "keeps-other", "keeps-night-1"];
      // Git sees its results: one that git ignores is a big file, which goes only once nobody writes it any more (data.md §2.4).
      project(w(), name, { ".gitignore": ".env\n" });
      project(w(), other);
      const [here, there] = [join(laptop.spacePath, name), join(box.root, name)];
      const agent = await Agent.in(laptop, name, truth);
      const { start } = await agent.run(box, name, tag, { command: `sh keeps.sh ${tag}`, results: ["results/metrics.json"] });
      const runs = await agent.until(start, "it runs", (t) => t.includes(` runs on ${MACHINE_NAME}`));
      expect(runs.text).toContain(`${KEEPS} With live they go in at once.`);
      await arrived(box, other);
      const before = headAt(box.home, there);

      writeFileSync(join(here, "note.txt"), "edited for the next run\n");
      writeFileSync(join(here, "new.py"), "print('new')\n");
      gitIn(laptop, name, "add", "note.txt", "new.py");
      gitIn(laptop, name, "commit", "-q", "-m", "for the next run");
      const after = headAt(laptop.home, here);
      expect(after).not.toBe(before);
      await agent.until(start, "its machine says that changes wait", (t) => t.includes(WAIT));
      const asItWas = (when: string) => {
        expect([textOf(there, "note.txt"), textOf(there, "new.py"), headAt(box.home, there)], when).toEqual(["committed\n", null, before]);
        expect(readdirSync(join(there, "results")), `${when}, no copy`).toEqual(["metrics.json"]);
      };
      asItWas("while it runs");

      await step("another project goes on, and what the command writes comes home", "jobs.md §13.11", async () => {
        writeFileSync(join(laptop.spacePath, other, "note.txt"), "the other project\n");
        await has(box.root, "the edit of the other project is there", other, "note.txt", "the other project\n");
        await waitFor("a result of the running command is here", () => (textOf(here, "results", "metrics.json")?.includes(tag) === true ? true : undefined), { timeoutMs: LONG_MS });
        asItWas("after the round of the other project");
      });
      await step("lunafold status says what waits, and the way out", "jobs.md §13.11", async () => {
        const line = `Changes made elsewhere wait on ${MACHINE_NAME} while "sh keeps.sh ${tag}" runs. To let them in: lunafold jobs stop "sh keeps.sh ${tag}"\n`;
        await waitFor("status says it", async (seen) => {
          const { stdout } = await terminal(laptop, here, ["status"]);
          seen.value = stdout;
          return stdout.includes(line) ? true : undefined;
        }, { timeoutMs: 3 * DEFAULTS.deviceStatusMinIntervalMs }); // a machine tells the hub of its jobs once in that time (jobs.md §10)
      });
      await step("Lunafold is killed there in the middle", "state.md §8.4", async () => {
        await box.die();
        await box.back();
        writeFileSync(join(laptop.spacePath, other, "note.txt"), "after the restart\n"); // its sync works again
        await has(box.root, "the second edit of the other project is there", other, "note.txt", "after the restart\n");
        asItWas("after the restart");
        await agent.until(start, "changes still wait", (t) => t.includes(WAIT));
        expect(ends(box, tag), "the command goes on").toEqual([]);
      });

      end(box, tag);
      const last = await agent.home(start);
      expect(last.text).toMatch(DONE);
      expect(read(last.text), "it read one text all night").toEqual(["committed"]);
      expect(last.text, "it began with the newest ones").not.toContain(WITHOUT);
      await has(box.root, "the edit is there", name, "note.txt", "edited for the next run\n");
      await has(box.root, "the new file is there", name, "new.py", "print('new')\n");
      await waitFor("the commit is there", (seen) => ((seen.value = headAt(box.home, there)) === after ? true : undefined), { timeoutMs: LONG_MS });
      expect(headAt(laptop.home, here), "and nothing took it away here").toBe(after);
      await waitFor("status names nothing any more", async (seen) => {
        const status = await terminal(laptop, here, ["status"]);
        seen.value = status.stdout;
        return status.code === 0 && !status.stdout.includes("Changes made elsewhere") ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 1_000 });
      expect(readdirSync(join(here, "results")), "one version of the result").toEqual(["metrics.json"]);
      truth.neverTwice();
      await agent.mcp.close();
    }, 4 * LONG_MS);

    it("a second command does not start without them unless it takes the older files, a forgotten dev server is named and stopped, and with --live it sees each edit", async () => {
      const { laptop, box, truth } = w();
      const [name, tag, dev] = ["keeps-dev", "keeps-dev-1", "keeps-dev-2"];
      project(w(), name);
      const here = join(laptop.spacePath, name);
      const agent = await Agent.in(laptop, name, truth);
      const type = (...args: string[]) => terminal(laptop, here, args);
      const { start: forgotten } = await agent.run(box, name, tag, { command: `sh keeps.sh ${tag}` });
      await agent.until(forgotten, "it runs", (t) => t.includes(` runs on ${MACHINE_NAME}`));
      writeFileSync(join(here, "note.txt"), "the first edit\n");
      await agent.until(forgotten, "changes wait", (t) => t.includes(WAIT));

      await step("a second command does not start with the older files by itself", "jobs.md §13.11", async () => {
        const no = await agent.refused(box, name, "keeps-second",
          `${MACHINE_NAME} says: "sh keeps.sh ${tag} runs on ${MACHINE_NAME} and keeps the files that it started with, so your newest edits wait there: note.txt."`, "sh tests.sh keeps-second 3");
        expect(no.text, "the way out").toContain("older_files: true");
        const line = await type("run", MACHINE_NAME, "--", "sh", "tests.sh", "keeps-second", "3");
        expect([line.code, line.stdout + line.stderr]).toEqual([1, expect.stringContaining(`To run with the older files: lunafold run --older-files ${MACHINE_NAME} -- sh tests.sh keeps-second 3`)]);
        expect(begins(box, "keeps-second"), "nothing ran").toEqual([]);
      });
      const { start: second, answer } = await agent.run(box, name, "keeps-older", { command: "sh tests.sh keeps-older 3", older_files: true, results: ["results/junit.xml"] });
      const over = await agent.over(second, answer);
      expect(over.text, "in front of the output").toMatch(new RegExp(`${WITHOUT.replaceAll(".", "\\.")}[^]*\\[Lunafold: this runs without the changes that wait here until sh keeps\\.sh ${tag} ends\\.\\]`));
      expect(over.text, "and that is true").toContain("the note says: committed");

      await step("the same command again: what to do about edits that it does not see", "jobs.md §14.4", async () => {
        const same = await agent.mcp.call("run", { machine: MACHINE_NAME, command: `sh keeps.sh ${tag}`, folder: here });
        expect(same.text).toContain(`${NOTHING}: It runs already (${forgotten.id}). For edits that it does not see, stop it and run it again.`);
        const live = await type("run", MACHINE_NAME, "--live", "--", `sh keeps.sh ${tag}`);
        expect([live.code, live.stdout + live.stderr]).toEqual([1, expect.stringContaining(`(${forgotten.id}). For edits that it does not see, stop it and run it again with --live.`)]);
        expect(begins(box, tag)).toHaveLength(1);
      });
      await step("the line of status, typed as it stands, lets them in", "jobs.md §13.11", async () => {
        const names = await waitFor("status names it, and no more the one that ended", async (seen) => {
          const { stdout } = await type("status");
          seen.value = stdout;
          const all = [...stdout.matchAll(/To let them in: lunafold jobs stop "([^"]+)"$/gm)].map((m) => m[1]!).filter((n) => n.includes("keeps-dev-1") || n.includes("keeps-older"));
          return all.length === 1 && all[0] === `sh keeps.sh ${tag}` ? all : undefined;
        }, { timeoutMs: 3 * DEFAULTS.deviceStatusMinIntervalMs });
        const stop = await type("jobs", "stop", names[0]!);
        expect([stop.code, stop.stdout]).toEqual([0, expect.stringContaining("stopped")]);
        await has(box.root, "the edit is there", name, "note.txt", "the first edit\n");
      });

      const typed = await type("run", MACHINE_NAME, "--live", "--", "sh", "keeps.sh", dev);
      expect([typed.code, typed.stdout + typed.stderr]).toEqual([0, expect.stringContaining("Edits that you make now go there too; the running program keeps what it has loaded.")]);
      expect(typed.stdout).not.toContain(KEEPS);
      const id = JOB_ID.exec(typed.stdout)![0];
      writeFileSync(join(here, "note.txt"), "the second edit\n");
      const seen = await waitFor("the dev server reads the edit while it runs", async (last) => {
        const t = (await type("jobs", "read", id)).stdout;
        last.value = t.slice(-400);
        return read(t).includes("the second edit") ? t : undefined;
      }, { timeoutMs: LONG_MS, intervalMs: 500 });
      expect(read(seen)).toEqual(["the first edit", "the second edit"]);
      expect(ends(box, dev), "while it runs").toEqual([]);
      expect(seen).not.toContain(WAIT);
      expect((await type("status")).stdout).not.toContain("Changes made elsewhere");
      end(box, dev);
      await waitFor("it ended", () => (ends(box, dev)[0]?.code === 0 ? true : undefined), { timeoutMs: SYNC_MS });
      truth.neverTwice();
      await agent.mcp.close();
    }, 4 * LONG_MS);
  });

  // -------------------------------------------------------------------------------------------- the commands of a terminal
  it("does the same from a terminal, and stop with a job's id never turns a server off", async () => {
    const { s, laptop, pc, box, truth } = w();
    const name = "terminal";
    project(w(), name);
    const type = (...args: string[]) => terminal(laptop, join(laptop.spacePath, name), args);

    const one = await type("run", DESKTOP, "--", "sh", "train.sh", "typed-one", "40");
    expect([one.code, one.stdout + one.stderr]).toEqual([0, expect.stringContaining(` runs on ${DESKTOP}`)]);
    const id = JOB_ID.exec(one.stdout)![0];
    expect(begins(pc, "typed-one")).toHaveLength(1);
    expect((await type("jobs")).stdout).toMatch(new RegExp(`${DESKTOP}.*${id}|${id}.*${DESKTOP}`));
    expect((await type("jobs", "read", id)).stdout).toContain("of 40");
    const stop = await type("stop", id);
    expect([stop.code, stop.stdout]).toEqual([0, expect.stringContaining("stopped")]);
    await waitFor("it ended there", () => (ends(pc, "typed-one")[0]?.code === 143 ? true : undefined), { timeoutMs: SYNC_MS });
    expect([await presence(s, pc.deviceId), await presence(s, box.deviceId)], "no machine was turned off").toEqual(["online", "online"]);

    // One word behind -- is a line as it is; several are quoted one by one.
    const line = await type("run", DESKTOP, "--", "echo 'one   word' && sh train.sh typed-line 1");
    expect(line.code, line.stdout + line.stderr).toBe(0);
    const words = await type("run", DESKTOP, "--", "sh", "-c", "echo 'two   words'; sh train.sh typed-words 1");
    expect(words.code, words.stdout + words.stderr).toBe(0);
    for (const [said, text, tag] of [[line, "one   word", "typed-line"], [words, "two   words", "typed-words"]] as const) {
      await waitFor(`${tag} ended`, () => (ends(pc, tag).length > 0 ? true : undefined), { timeoutMs: SYNC_MS });
      expect((await type("jobs", "read", JOB_ID.exec(said.stdout)![0])).stdout).toContain(text);
    }
    const no = await type("run", "Someone's PC", "--", "sh", "train.sh", "typed-no", "1");
    expect([no.code, no.stdout + no.stderr]).toEqual([1, expect.stringContaining(NOTHING)]);
    truth.refused("typed-no");

    // Any other word is the name of a server: this one can be turned off, a job of that name or not.
    const off = await type("stop", MACHINE_NAME);
    expect(off.stdout + off.stderr).not.toContain("job_");
    await waitFor("the server is off, or was told that it cannot be", async (seen) => {
      seen.value = off;
      return off.code !== 0 || (await presence(s, box.deviceId)) !== "online" ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    await s.phone.machineAction("start", {}, [200, 202, 409]);
    await box.back();
  }, 2 * LONG_MS);

  // --------------------------------------------------------------------------------- what stays there, and who goes away
  /** Root may read and write everything, so nothing is refused to it. */
  const root = process.getuid?.() === 0;

  it("names what stays there: what git ignores elsewhere, a file that nobody can read, and a name that does not sync", async (ctx) => {
    ctx.skip(root, "root can read everything");
    const { laptop, pc, truth } = w();
    const name = "leaves";
    project(w(), name, { ".gitignore": `${IGNORED}logs/\ndist/\n*.pt\n` });
    const agent = await Agent.in(laptop, name, truth);
    const ignored = ["dist/app.js", "logs/train.log", "model.pt"];
    const cannot = ["private.md", "runs/private.pt", "a\\b.md"];
    const makes = ["mkdir -p dist logs runs", "echo app > dist/app.js", "echo loss > logs/train.log", "head -c 900000 /dev/urandom > model.pt", "echo good > report.md", "echo last > runs/last.txt",
      "echo x > 'a\\b.md'", "echo x > private.md", "head -c 3000000 /dev/urandom > runs/private.pt", "chmod 000 private.md runs/private.pt"];
    const { start } = await agent.run(pc, name, "leaves", { command: `${makes.join(" && ")} && sh train.sh leaves 12`, results: ["report.md", "runs/last.txt", "checkpoints/last.bin"] });
    const last = await agent.home(start);
    expect(last.text).toMatch(DONE);
    expect(last.text).toContain(bigFilesOn ? "What git ignores outside of checkpoints/, outputs/, results/ and runs/ stays on My PC." : "What git ignores stays on My PC.");
    expect(last.text, "each one has its name").toContain(`${bigFilesOn ? '"a?b.md", private.md and runs/private.pt' : '"a?b.md" and private.md'} stay on My PC. If they wait for your yes, lunafold status says so. Else they cannot be read there, their names do not sync, or a program still writes them.`);
    for (const f of [...ignored, ...cannot]) {
      expect([existsSync(join(pc.root, name, f)), existsSync(join(laptop.spacePath, name, f))], `${f} is only on ${pc.name}, as it says`).toEqual([true, false]);
    }
    await agent.mcp.close();
  }, 2 * LONG_MS);

  it("names in the first line a file that is not there although nothing of it is on its way", async () => {
    const { laptop, pc, box, truth } = w();
    const name = "nothere";
    project(w(), name);
    const agent = await Agent.in(laptop, name, truth);
    // A server's program writes a file that a computer takes only after the owner's OK.
    const { start: writes, answer: wrote } = await agent.run(box, name, "nothere-box", { command: `mkdir -p .vscode && echo '{"tasks":[]}' > .vscode/tasks.json && sh train.sh nothere-box 1` });
    expect((await agent.over(writes, wrote)).text).toMatch(DONE);
    await agent.home(writes);
    const { start, answer } = await agent.run(pc, name, "nothere-pc", { command: "sh train.sh nothere-pc 1" });
    const last = await agent.over(start, answer);
    expect(last.text, "the command runs").toMatch(DONE);
    expect(last.text).toContain("[Lunafold: The newest .vscode/tasks.json is not on My PC, since it waits for your OK on that computer. Run lunafold review there.]");
    expect(existsSync(join(pc.root, name, ".vscode", "tasks.json")), "and that is true").toBe(false);
    expect(readFileSync(join(box.root, name, ".vscode", "tasks.json"), "utf8"), "nobody took it away from the server").toBe('{"tasks":[]}\n');
    await agent.mcp.close();
  }, 2 * LONG_MS);

  it("starts nothing while the laptop cannot send a file, one that it cannot read or one that is too large, and names what never goes", async (ctx) => {
    ctx.skip(root, "root can read everything");
    const { laptop, pc, box, truth } = w();
    const name = "unsent";
    project(w(), name, { "common/lib.txt": "one\n", "public.pem": "committed\n" });
    const at = (...p: string[]) => join(laptop.spacePath, name, ...p);
    writeFileSync(at("key.pem"), "no key\n");
    const agent = await Agent.in(laptop, name, truth);
    writeFileSync(at("common", "lib.txt"), "two\n");
    chmodSync(at("common", "lib.txt"), 0);
    try {
      for (const on of [pc, box]) await agent.refused(on, name, `unread-${on.name}`, `unsent/common/lib.txt has not reached your hub. See why: lunafold status`);
    } finally {
      chmodSync(at("common", "lib.txt"), 0o644);
    }
    writeFileSync(at("model.bin"), "");
    truncateSync(at("model.bin"), DEFAULTS.maxFileBytes + 1); // a hole: it takes no room on the disk
    try {
      for (const on of [pc, box]) await agent.refused(on, name, `large-${on.name}`, `unsent/model.bin (5.0 GB) is too big for your hub, so it stays here. To run without it, add a line to .lunafoldignore.`);
    } finally {
      rmSync(at("model.bin"));
    }
    const { start, answer } = await agent.run(pc, name, "sent", { command: "cat common/lib.txt; sh train.sh sent 1" });
    expect(answer.text).toContain("The folder unsent goes along, nothing beside it.");
    expect(answer.text).toContain("unsent/key.pem stays on this computer, since its name says that it can hold a key or a password.");
    const last = await agent.over(start, answer);
    expect(last.text).toMatch(DONE);
    expect(last.text, "it reads the new file").toMatch(/^two$/m);
    expect(last.text, "the output begins with what is not there").toContain(`[Lunafold: key.pem stays on ${LAPTOP_NAME}, since its name says`);
    expect(existsSync(join(pc.root, name, "key.pem"))).toBe(false);
    expect(readFileSync(join(pc.root, name, "public.pem"), "utf8"), "git there has the committed one (state.md §12, 4.)").toBe("committed\n");
    expect(answer.text + last.text, "so nobody names it").not.toContain("public.pem");
    await agent.mcp.close();
  }, 2 * LONG_MS);

  it("never begins with an older file where the machine may not write the new one", async (ctx) => {
    ctx.skip(root, "root can write everything");
    const { laptop, pc, truth } = w();
    const name = "readonly";
    project(w(), name, { "common/lib.txt": "one\n" });
    const there = join(pc.root, name, "common");
    await waitFor(`the file is on ${pc.name}`, () => (existsSync(join(there, "lib.txt")) ? true : undefined), { timeoutMs: SYNC_MS });
    chmodSync(there, 0o555); // as a folder that a container made there as root
    writeFileSync(join(laptop.spacePath, name, "common", "lib.txt"), "two\n");
    const agent = await Agent.in(laptop, name, truth);
    try {
      const { start, answer } = await agent.run(pc, name, "readonly-no", { command: "cat common/lib.txt; sh train.sh readonly-no 1" });
      const last = answer.text.includes(NOTHING) ? answer : await agent.until(start, "it ended", (t) => t.includes(NOTHING));
      expect(last.text).toContain("My PC may not write common/lib.txt, so it has an older one. Repair its rights there, then run it again.");
    } finally {
      chmodSync(there, 0o755);
    }
    const { start, answer } = await agent.run(pc, name, "readonly-yes", { command: "cat common/lib.txt; sh train.sh readonly-yes 1" });
    const last = await agent.over(start, answer);
    expect(last.text).toMatch(DONE);
    expect(last.text, "with the rights repaired it reads the new one").toMatch(/^two$/m);
    await agent.mcp.close();
  }, 2 * LONG_MS);

  it("says that nobody knows how far a command is while its machine is not there, and how it went when it is back", async () => {
    const { s, laptop, pc, truth } = w();
    const name = "away";
    project(w(), name);
    const agent = await Agent.in(laptop, name, truth);
    const { start } = await agent.run(pc, name, "away", { command: "sh train.sh away 60", results: ["checkpoints/last.bin"] });
    await agent.until(start, "it runs", (t) => t.includes(` runs on ${pc.name}`));
    await pc.die();
    await waitFor("the hub knows that it is away", async (seen) => ((seen.value = await presence(s, pc.deviceId)) === "offline" ? true : undefined), { timeoutMs: SYNC_MS });
    const other = await Agent.in(laptop, name, truth); // it did not start the command
    for (const a of [await agent.jobs(start), await agent.jobs(), await other.jobs(start)]) {
      expect(a.text).toMatch(/My PC is not there( since .+)?, so nobody knows how far "sh train\.sh away 60" is\./);
      expect(a.text).not.toContain(` runs on ${pc.name}`);
    }
    await pc.back();
    const last = await agent.home(start);
    expect(last.text).toMatch(DONE);
    expect(begins(pc, "away")).toHaveLength(1);
    for (const a of [agent, other]) await a.mcp.close();
  }, 2 * LONG_MS);

  it("says that nobody knows what became of a command whose machine was removed", async () => {
    const { laptop, old, truth } = w();
    const name = "removed";
    project(w(), name);
    const agent = await Agent.in(laptop, name, truth);
    const { start } = await agent.run(old!, name, "removed", { command: "sh train.sh removed 45" });
    await agent.until(start, "it runs", (t) => t.includes(` runs on ${THIRD}`));
    await laptop.yesTo(/It gets nothing new, and nothing that it sends counts any more\./, "remove", THIRD);
    const one = await agent.jobs(start);
    expect(one.text).toContain(`${THIRD} was removed, so nobody knows what became of "sh train.sh removed 45" (${start.id}).`);
    const all = await agent.jobs();
    expect(all.text).toContain(`"sh train.sh removed 45" on ${THIRD} (${start.id}): the machine was removed, so nobody knows what became of it.`);
    for (const a of [one, all]) expect(a.text).not.toContain(` runs on ${THIRD}`);
    await waitFor("it ended there", () => (ends(old!, "removed").length > 0 ? true : undefined), { timeoutMs: LONG_MS });
    await agent.mcp.close();
  }, 2 * LONG_MS);

  it("at the end: nothing that was refused ever began, and nothing began twice", async () => {
    const { s, laptop, truth } = w();
    truth.stillNothing();
    truth.neverTwice();
    // The last one ended a moment ago, and its machine says so within seconds.
    await waitFor("nothing runs or waits any more", async (seen) => {
      const { jobs } = (await s.phone.bearer<JobsResponse>(laptop.deviceToken(), "GET", "/v1/jobs")).body;
      seen.value = jobs.filter((j) => j.endedAt === null).map((j) => j.name);
      return jobs.every((j) => j.endedAt !== null) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  }, 2 * SYNC_MS);
});

// --------------------------------------------------------------------------------------------------- the hub's free day
describe.skipIf(gate.binaries === null)("a hub on Cloudflare's free plan", () => {
  const w = world({ routerVars: { LUNAFOLD_PLAN: "free" } });
  const share = Math.floor((FREE_PLAN_DEFAULTS.doRequestsPerDay * DEFAULTS.forwardDaySharePercent) / 100);
  const today = () => new Date().toISOString().slice(0, 10);
  /** The day of the count ends at 00:00 UTC: a run over that moment would see two days. */
  const notNow = (ctx: TestContext) => ctx.skip(Date.now() % 86_400_000 > 86_400_000 - 4 * LONG_MS, "the hub's day ends in a moment");

  it.runIf(bigFilesOn)("near the end of its day: the start says when the rest comes, waits, and goes on the next day", async (ctx) => {
    notNow(ctx);
    const { s, laptop, pc, truth } = w();
    const name = "day";
    project(w(), name);
    await arrived(pc, name);
    const agent = await Agent.in(laptop, name, truth);

    await step("20 GB are more than the hub passes on in a day, and that is said at once", "atLeastDays (data-moves.md §8.1)", async () => {
      // Nothing is left of today, or the holes of this file would be over there in a second.
      await editHub(s, (put) => put("tunnel_messages", { day: today(), used: share, at: Date.now(), paused: false }));
      writeBig(join(laptop.spacePath, name, "data", "huge.bin"), { size: 20 * GIB, seed: "huge" });
      const { start } = await agent.run(pc, name, "day-huge", { command: "sh train.sh day-huge 1" });
      await agent.until(start, "it says how long", (t) => /Your free hub passes on only a part of that each day, so it takes at least \d+ days\./.test(t));
      const stopped = await agent.mcp.call("stop_job", { id: start.id });
      expect(stopped.text).not.toContain(" runs on ");
      renameSync(join(laptop.spacePath, name, "data", "huge.bin"), join(laptop.home, "huge.bin"));
      await lookNow(laptop);
      await waitFor("the hub knows that it went", async () => ((await bigFiles(s.phone, s.space.spaceId)).every((l) => l.size < GIB) ? true : undefined), { timeoutMs: LONG_MS });
      expect(begins(pc, "day-huge")).toEqual([]);
      truth.never.push("day-huge");
    });

    // So much is left of the day that a part of the file goes, and not all of it.
    await editHub(s, (put) => put("tunnel_messages", { day: today(), used: share - 100, at: Date.now(), paused: false }));
    const train = join(name, "data", "train.bin");
    writeFileSync(join(laptop.spacePath, train), randomBytes(200 * MIB)); // all of it has to go: a hole costs nothing
    const { start } = await agent.run(pc, name, "day-over", { command: "sh train.sh day-over 2", results: ["checkpoints/last.bin"] });
    const waits = await agent.until(start, "the day is used up", (t) => t.includes("The rest comes after 00:00 UTC"), 2 * LONG_MS);
    expect(waits.text).not.toContain(CLOSE);
    expect(begins(pc, "day-over")).toEqual([]);

    // The next day: the count of this one is gone. No clock was moved.
    await editHub(s, (put) => put("tunnel_messages", { day: "2026-01-01", used: 0, at: 0, paused: false }));
    const last = await agent.home(start, 3 * LONG_MS);
    expect(last.text).toMatch(DONE);
    expect(start.said.join("\n")).toContain(`data/train.bin has ${200 * MIB} bytes`);
    expect(bytesOf(join(pc.root, train)), "and they are the same").toBe(bytesOf(join(laptop.spacePath, train)));
    expect(begins(pc, "day-over")).toHaveLength(1);
    await agent.mcp.close();
  }, 8 * LONG_MS);

  it("with its whole day used up: refused, and nothing begins the day after", async (ctx) => {
    notNow(ctx);
    const { s, laptop, pc, truth } = w();
    const name = "day-gone";
    project(w(), name);
    await arrived(pc, name);
    const agent = await Agent.in(laptop, name, truth);
    await editHub(s, (put) => put("rows_written", { day: today(), used: FREE_PLAN_DEFAULTS.doRowsWrittenPerDay, requests: 0, messages: 0 }));
    writeFileSync(join(laptop.spacePath, name, "note.txt"), "this cannot go up today\n");
    await agent.refused(pc, name, "day-none", /day|00:00 UTC/);
    await editHub(s, (put) => put("rows_written", { day: "2026-01-01", used: 0, requests: 0, messages: 0 }));
    // The laptop waits for 00:00 UTC by its own clock, which nobody moves here: its program starts again instead.
    laptop.daemon!.signal("SIGKILL");
    await laptop.daemon!.wait();
    await laptop.start();
    await waitFor("the file goes up the next day", () => (readFileSync(join(pc.root, name, "note.txt"), "utf8").includes("cannot go up") ? true : undefined), { timeoutMs: LONG_MS });
    await sleep(10_000);
    truth.stillNothing();
    await agent.mcp.close();
  }, 4 * LONG_MS);
});

/** The id of the start whose command has this tag, from the notes of a machine. */
function noteOf(p: Place, tag: string): string | undefined {
  if (!existsSync(p.notes)) return undefined;
  for (const f of readdirSync(p.notes).filter((n) => /^job_\w+\.json$/.test(n))) {
    try {
      const text = readFileSync(join(p.notes, f), "utf8");
      if (text.includes(` ${tag} `)) return f.slice(0, -".json".length);
    } catch {
      // it was replaced in this moment
    }
  }
  return undefined;
}

/** All bytes that the hub has on its disk: its database and its storage. */
function stored(s: Stack): number {
  const size = (dir: string): number => readdirSync(dir, { withFileTypes: true }).reduce((n, e) => {
    const p = join(dir, e.name);
    return n + (e.isDirectory() ? size(p) : (statSync(p, { throwIfNoEntry: false })?.size ?? 0));
  }, 0);
  return size(join(s.runDir, "router", "state"));
}

/** Changes rows of the hub's `meta` table while the hub does not run. */
async function editHub(s: Stack, change: (put: (key: string, value: unknown) => void) => void): Promise<void> {
  await s.router.stop();
  const find = (dir: string): string[] => readdirSync(dir, { withFileTypes: true }).flatMap((e) => (e.isDirectory() ? find(join(dir, e.name)) : e.name.endsWith(".sqlite") ? [join(dir, e.name)] : []));
  let changed = 0;
  for (const file of find(join(s.runDir, "router", "state"))) {
    const db = new DatabaseSync(file);
    try {
      if (db.prepare("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'meta'").get() === undefined) continue;
      if (db.prepare("SELECT 1 FROM meta WHERE k = 'deployment'").get() === undefined) continue;
      change((key, value) => db.prepare("INSERT INTO meta (k, v) VALUES (?, ?) ON CONFLICT (k) DO UPDATE SET v = excluded.v").run(key, JSON.stringify(value)));
      changed++;
    } finally {
      db.close();
    }
  }
  expect(changed, "the hub has one database").toBe(1);
  await s.router.start();
  for (const l of [s.laptop!, ...s.moreLaptops]) await l.waitConnected();
}

/** A PC with Windows that is connected and says no `job_start`, as Lunafold does there while its background program cannot take commands. */
async function windowsPc(s: Stack, name: string): Promise<{ close(): void }> {
  const made = await s.device(name);
  const ws = new WebSocket(`${s.router.url.replace(/^http/, "ws")}/v1/ws/device`, "lunafold.v1", { headers: { authorization: `Bearer ${made.token}` }, ca: s.certs.caPem, handshakeTimeout: 15_000 });
  await new Promise<void>((resolve, reject) => ws.once("open", () => resolve()).once("error", reject));
  const welcome = new Promise<void>((resolve, reject) => {
    ws.on("message", (data) => (JSON.parse(String(data)) as { type: string }).type === "welcome" && resolve());
    ws.once("close", (code, why) => reject(new Error(`the PC was sent away: ${code} ${String(why)}`)));
  });
  ws.send(JSON.stringify({
    v: 1, type: "hello", id: ulid(), ts: Date.now(), instanceId: ulid(), role: "laptop", appVersion: "0.0.0", os: "windows", arch: "amd64", agents: [],
    paths: { home: "C:\\Users\\alice", spaces: {}, tmpRoot: "C:\\Users\\alice\\AppData\\Local\\Temp", claudeConfigDir: "C:\\Users\\alice\\.claude", uid: 0 },
    pathMode: null, capabilities: ["acp", "jobs"], held: [], heads: {},
  }));
  await welcome;
  // What it runs, it says in a report of its own (jobs.md §15.6): the hub's word alone counts for nothing.
  const report = await s.list!.signed(join(s.runDir, "devices", name), "jobs", { at: Date.now(), jobs: [], os: "windows" });
  ws.send(JSON.stringify({ v: 1, type: "device.status", id: ulid(), ts: Date.now(), status: { sync: { state: "idle", namespaces: [], guards: [] }, agents: [], diskFreeBytes: null, uptimeS: 1, warnings: [], report } }));
  const pings = setInterval(() => ws.readyState === WebSocket.OPEN && ws.send('{"v":1,"type":"ping"}'), 25_000);
  ws.once("close", () => clearInterval(pings));
  return { close: () => ws.close(1000) };
}

/** A command that a person types, in a folder. */
function terminal(l: Laptop, cwd: string, args: string[]): Promise<{ code: number | null; stdout: string; stderr: string }> {
  return new Promise((resolve, reject) => {
    const child = spawn(l.o.binaries.lunafold, args, { cwd, env: l.env(), stdio: ["ignore", "pipe", "pipe"] });
    const out = { stdout: "", stderr: "" };
    child.stdout.on("data", (b: Buffer) => (out.stdout += String(b)));
    child.stderr.on("data", (b: Buffer) => (out.stderr += String(b)));
    const late = setTimeout(() => child.kill("SIGKILL"), LONG_MS);
    child.on("error", reject).on("close", (code) => {
      clearTimeout(late);
      resolve({ code, ...out });
    });
  });
}
