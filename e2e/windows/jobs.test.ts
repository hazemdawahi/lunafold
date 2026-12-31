// One day of a PC that takes commands (contracts/jobs.md §13, §14), with the real hub, setup's own join and uninstall, the real
// programs and a real Python (train.py). From MacBook Air a training starts on the PC with data that git ignores, the laptop
// goes away, and jobs says how it went and where the checkpoints are when it is back. The training goes on when Lunafold on the PC is
// stopped, killed and updated; a stop lets it save; two run at once; and no save of a training may fail because Lunafold
// reads its files (D-1144): neither one that Lunafold started nor one that the person starts in his own terminal.
//
// GitHub's Windows machine runs it (.github/workflows/windows.yml). As people get it, what git ignores stays where it is
// (jobs.md §14.3): the person has put his data on the PC himself, and the checkpoints that git ignores stay there. At night the
// separate way for very large files is awake: then the checkpoints come home, and the data goes unless the first computer is a
// PC as well, which there it is. On a Mac or on
// Linux the PC is one more computer in a folder of the run: that proves the scenes, and nothing about Windows.
//
// While a training runs, this file never opens or even looks at what it saves on the PC: Windows would then refuse a save, and
// the test would be the one that broke it. What a training did stands in its notes, in the home folder.
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { afterAll, afterEach, describe, expect, it } from "vitest";
import type { JobsResponse, JobView } from "../../contracts/ts/src/jobs.ts";
import { GIB, lookNow, MIB, noise, SaidDisk, writeOld } from "../src/big-files.ts";
import type { Laptop } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import { E2E_ROOT, harnessEnv, WINDOWS } from "../src/paths.ts";
import { bigFilesOn } from "../src/position.ts";
import { sha256 } from "../src/scenario.ts";
import { serverIsUp } from "../src/server-holds.ts";
import { LAPTOP_NAME, MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { Pc, windowsSays } from "./pc.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const PC = "Work-PC";
/** The round in which somebody is signed in, so that Windows starts the background program from its task (tools/windows/tests.ps1). */
const SIGNED_IN = process.env.LUNAFOLD_PC_ROUND === "jobs-signed-in";
const SYNC_MS = 60_000;
/** Everything that a start can wait for here, and the way home of its results, on a slow computer. */
const LONG_MS = 5 * 60_000;
/** What dataLookAfterEventMs and dataSettleMs are here (LUNAFOLD_TEST_DATA_QUIET_MS). */
const QUIET_MS = 3_000;

const CLOSE = "You can close this computer.";
const HOME_NOW = /(The results are|What it wrote is|The results that git does not ignore are) in your folder\./;
/** The person has put what git ignores on the PC himself. */
const BY_HAND = WINDOWS || !bigFilesOn;
const RESTS = "(nothing|no command of Lunafold) runs there";
const NOTHING = "Nothing was started";
const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;
const ENDED = /ended (?:on .+ )?after .+[,:] /;
const DONE = /ended (?:on .+ )?after .+[,:] done\./;
const RUNS = ` runs on ${PC}`;

if (gate.binaries === null) it.skip(`the day of a PC that takes commands waits for: ${gate.missing.join("; ")}`, () => {});

// ------------------------------------------------------------------------------------------------- what train.py noted
interface Start { at: number; name: string; pid: number; python: string; own: boolean; data: { files: number; bytes: number; sha256: string }; key: string | null }
interface Save { at: number; name: string; way: "over" | "replace" | "folder" | "small"; step: number; error: string | null }
interface End { at: number; name: string; code: number }

/** The whole lines of a log: the last one can still be on its way. */
function notes<T extends { name: string }>(home: string, log: string, name: string): T[] {
  const at = join(home, log);
  if (!existsSync(at)) return [];
  const lines = readFileSync(at, "utf8").split("\n").slice(0, -1);
  return lines.filter((l) => l !== "").map((l) => JSON.parse(l) as T).filter((l) => l.name === name);
}

/** Every file below a folder with its bytes, by its path. */
function tree(dir: string, below = ""): Record<string, string> {
  if (!existsSync(join(dir, below))) return {};
  return Object.assign({}, ...readdirSync(join(dir, below), { withFileTypes: true }).map((e) => {
    const path = below === "" ? e.name : `${below}/${e.name}`;
    if (e.name.startsWith(".lunafold-tmp")) return {};
    return e.isDirectory() ? tree(dir, path) : { [path]: sha256(readFileSync(join(dir, path))) };
  })) as Record<string, string>;
}

/** Real times, for a table that a person reads. */
class Clock {
  private readonly rows: { at: number; what: string }[] = [];

  add(what: string, at = Date.now()): void {
    this.rows.push({ at, what });
  }

  print(): void {
    this.rows.sort((a, b) => a.at - b.at);
    const first = this.rows[0]?.at ?? 0;
    console.info(`\nThe day of ${PC}\n${this.rows.map((r) => `${new Date(r.at).toISOString().slice(11, 19)}  ${((r.at - first) / 1000).toFixed(1).padStart(7)} s  ${r.what}`).join("\n")}\n`);
  }
}

/** A command that somebody types on the first computer, and all that it prints. */
class Typed {
  text = "";
  readonly askedAt = Date.now();
  readonly end: Promise<number | null>;
  private readonly child: ChildProcess;
  private over = false;

  constructor(l: Laptop, project: string, args: string[]) {
    this.child = spawn(l.o.binaries.lunafold, args, { cwd: join(l.spacePath, project), env: l.env(), stdio: ["ignore", "pipe", "pipe"], windowsHide: true });
    for (const out of [this.child.stdout!, this.child.stderr!]) out.setEncoding("utf8").on("data", (t: string) => (this.text += t));
    const late = setTimeout(() => this.child.kill("SIGKILL"), 2 * LONG_MS);
    this.end = new Promise((resolve) => {
      this.child.on("error", (err) => (this.text += String(err)));
      this.child.on("close", (code) => {
        clearTimeout(late);
        this.over = true;
        resolve(code);
      });
    });
  }

  says(what: string): Promise<number> {
    return waitFor(`the command prints "${what}"`, (seen) => {
      seen.value = this.text;
      if (this.text.includes(what)) return Date.now();
      if (this.over) throw new Error(`it ended without "${what}":\n${this.text}`);
      return undefined;
    }, { timeoutMs: LONG_MS, intervalMs: 20 });
  }

  async kill(): Promise<void> {
    this.child.kill("SIGKILL");
    await this.end;
  }
}

describe.skipIf(gate.binaries === null)("one day of a PC that takes commands", () => {
  const disk = new SaidDisk(join(env.stateDir, `disk-jobs-${process.pid}`));
  const quick = {
    LUNAFOLD_TEST_DATA_QUIET_MS: String(QUIET_MS),
    // A Windows machine of GitHub has room, and what its disk really says is a part of the proof there.
    ...(!WINDOWS && { ...disk.env, SHELL: "/bin/bash" }),
  };
  const stack = useStack(() => {
    disk.has(2_000 * GIB);
    return startStack({ env, binaries: gate.binaries, laptopFolder: "dev", laptopEnv: quick, runnerEnv: quick });
  });
  const clock = new Clock();
  const trainings = new Set<string>();
  let pc: Pc;

  const first = (): Laptop => {
    const { laptop } = stack();
    if (laptop === null) throw new Error("the stack has no first computer");
    return laptop;
  };
  const started = (name: string): Start[] => notes<Start>(pc.home, "starts.log", name);
  const saves = (name: string): Save[] => notes<Save>(pc.home, "saves.log", name);
  const failed = (name: string): Save[] => saves(name).filter((s) => s.error !== null);
  const ended = (name: string): End[] => notes<End>(pc.home, "ends.log", name);

  /** A project of the first computer, in git, with the training in it. Its data, its results and its .env are ignored. */
  function project(name: string, more: Record<string, string | Buffer> = {}): void {
    const fresh = join(first().home, `fresh-${name}`);
    mkdirSync(fresh, { recursive: true });
    cpSync(join(E2E_ROOT, "windows", "train.py"), join(fresh, "train.py"));
    for (const [path, data] of Object.entries({ ".gitignore": ".venv/\ndata/\nmodels/\ncheckpoints/\nresults/\n.env\n", "note.txt": "written on the first computer\n", ...more })) {
      if (path.startsWith("data/")) writeOld(join(fresh, path), data);
      else writeFileSync(join(fresh, path), data);
    }
    const git = (...args: string[]) => execFileSync("git", ["-c", "user.name=e2e", "-c", "user.email=e2e@example.com", ...args], { cwd: fresh, env: first().env(), stdio: "pipe", windowsHide: true });
    git("init", "--quiet", "--initial-branch=main");
    git("add", ".");
    git("commit", "--quiet", "-m", "one");
    renameSync(fresh, join(first().spacePath, name));
  }

  const type = (where: string, ...args: string[]): Typed => new Typed(first(), where, args);
  /** The same, to its end. */
  async function said(where: string, ...args: string[]): Promise<{ code: number | null; text: string }> {
    const t = type(where, ...args);
    return { code: await t.end, text: t.text };
  }

  /** One text behind `--`, and the command runs. */
  async function run(where: string, name: string, line: string): Promise<string> {
    trainings.add(name);
    const t = type(where, "run", PC, "--", line);
    const at = await t.says(RUNS);
    expect(await t.end, t.text).toBe(0);
    clock.add(`run is asked for "${name}"`, t.askedAt);
    clock.add(`run is answered for "${name}": it runs`, at);
    return JOB_ID.exec(t.text)![0];
  }
  const training = (name: string, out = `checkpoints/${name}`, mib = 1): string => `python train.py --name ${name} --out ${out} --mib ${mib}`;

  /** It trains, and saves in all its ways `more` times from now on. */
  async function goesOn(name: string, more = 3): Promise<void> {
    const steps = (): number => new Set(saves(name).filter((s) => s.way === "small").map((s) => s.step)).size;
    const from = steps();
    await waitFor(`"${name}" goes on training`, (seen) => {
      seen.value = [from, steps(), ended(name)];
      if (ended(name).length > 0) throw new Error(`"${name}" ended: ${JSON.stringify(ended(name))}`);
      return steps() >= from + more ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  }

  /** Its last step comes, and it ends by itself. */
  const finish = (name: string): void => writeFileSync(join(pc.home, `finish-${name}`), "");
  async function over(name: string): Promise<number> {
    const [end] = await waitFor(`"${name}" ended`, () => (ended(name).length > 0 ? ended(name) : undefined), { timeoutMs: LONG_MS });
    clock.add(`"${name}" begins on ${PC}`, started(name)[0]!.at);
    clock.add(`"${name}" ends on ${PC}`, end!.at);
    return end!.code;
  }

  /** What `jobs` says of a job, once it is as `is` wants it. */
  const jobs = (where: string, id: string, what: string, is: (text: string) => boolean): Promise<string> =>
    waitFor(`jobs says of ${id}: ${what}`, async (seen) => {
      const { text } = await said(where, "jobs", "read", id);
      seen.value = text;
      return is(text) ? text : undefined;
    }, { timeoutMs: LONG_MS, intervalMs: 500 });

  /** `jobs` says that the results are here, and from that moment each file is here as the PC has it. */
  async function home(where: string, name: string, id: string, out = `checkpoints/${name}`): Promise<string> {
    const text = await jobs(where, id, "the results are in your folder", (t) => HOME_NOW.test(t));
    clock.add(`the results of "${name}" are on ${LAPTOP_NAME}`);
    const there = tree(join(pc.spacePath, where, out));
    expect(Object.keys(there), `${PC} has what "${name}" saved`).toEqual(expect.arrayContaining(["last.bin", "best.bin", "state.json"]));
    if (!bigFilesOn && out.startsWith("checkpoints")) {
      expect(text, "it says where they are").toContain(`What git ignores stays on ${PC}.`);
      expect(existsSync(join(first().spacePath, where, "checkpoints")), "nothing that git ignores comes").toBe(false);
      return text;
    }
    expect(tree(join(first().spacePath, where, out)), `jobs said that the results of "${name}" are here`).toEqual(there);
    return text;
  }

  /** One start, and not one save that failed. */
  function wentWell(name: string): void {
    expect(started(name), `"${name}" was started once`).toHaveLength(1);
    expect(saves(name).length, `"${name}" saved`).toBeGreaterThan(0);
    expect(failed(name), `saves of "${name}" that failed`).toEqual([]);
  }

  afterEach(async () => {
    // What a test that failed left there, so that the next one says something too.
    if (pc !== undefined) for (const name of trainings) finish(name);
    if (first().daemon?.running !== true) await first().start();
  });
  afterAll(() => clock.print());

  const values = { TRAIN_KEY: "only-the-first-computer-had-it" };
  const data = Object.fromEntries(["a", "b", "c", "d"].map((n) => [`data/${n}.bin`, noise(`train/${n}`, 50 * MIB)]));
  const set = { "data/set.bin": noise("train/set", MIB) };

  it("the PC joins, and machines says what it has", async () => {
    project("my model", { ...data, ".env": `TRAIN_KEY=${values.TRAIN_KEY}\n` });
    project("search-model", set);
    pc = await Pc.add(stack(), PC);
    if (!WINDOWS) {
      // Both have Python. Here it has another name, and the owner's shell says where his programs are.
      writeFileSync(join(pc.o.stubs.binDir, "python"), '#!/bin/sh\nexec /usr/bin/python3 "$@"\n', { mode: 0o755 });
      writeFileSync(join(pc.home, ".bash_profile"), `export PATH="${pc.o.stubs.binDir}:$PATH"\n`);
    }
    await pc.joins(stack(), "dev");
    if (SIGNED_IN) expect(pc.task(), "Windows starts it from its task").not.toBeNull();
    for (const p of ["my model", "search-model"]) {
      await waitFor(`${p} is on the PC`, () => (existsSync(join(pc.spacePath, p, "train.py")) ? true : undefined), { timeoutMs: SYNC_MS });
    }
    await waitFor("the values of .env are on the PC", () => (existsSync(join(pc.spacePath, "my model", ".env")) ? true : undefined), { timeoutMs: SYNC_MS });
    if (BY_HAND) {
      for (const [p, its] of Object.entries({ "my model": data, "search-model": set })) {
        const at = (path: string): string => join(pc.spacePath, p, path);
        await waitFor(`the PC knows what git ignores in ${p}`, () => ([".gitignore", ".git/index"].every((f) => existsSync(at(f))) ? true : undefined), { timeoutMs: SYNC_MS });
        for (const [path, bytes] of Object.entries(its)) writeOld(at(path), bytes);
      }
    }

    // What the agent reads. A person's `lunafold machines` is a table with the same values.
    const agent = await McpClient.start(first(), first().spacePath);
    const text = await waitFor("the PC says what it has and that it takes commands", async (seen) => {
      const { text } = await agent.call("machines");
      seen.value = text;
      return new RegExp(`^${PC}: computer, .*online.*${RESTS}$`, "m").test(text) ? text : undefined;
    }, { timeoutMs: SYNC_MS });
    await agent.close();
    const typed = await said("my model", "machines");
    console.info(`[pc] the agent reads:\n${text}\n[pc] lunafold machines:\n${typed.text}`);
    expect(typed.text).toMatch(new RegExp(`^${PC} +Online +\\d+ CPUs? +.*GB RAM.*free`, "m"));
    expect(text).toContain(`${LAPTOP_NAME}: this computer`);
    expect(text).toMatch(new RegExp(`^${PC}: .*\\d+ cores?, .*GB memory, .*free, ${RESTS}$`, "m"));
    if (WINDOWS) {
      expect(text).toMatch(new RegExp(`^${PC}: computer, Windows, online, `, "m"));
      expect(text).toContain(`Commands for ${PC} run in cmd.exe: one line, double quotes only`);
      expect(text, "it has no card").not.toContain("PyTorch");
    } else expect(text).not.toContain("cmd.exe");
  }, LONG_MS);

  it("reads what was saved on the first computer right before the start: a changed file, a new one and a large one", async () => {
    const where = "search-model";
    const paths = ["note.txt", "right-before.txt", "set.dat"];
    const read = `python -c "import hashlib; print('read', *[hashlib.sha256(open(p, 'rb').read()).hexdigest() for p in ('${paths.join("', '")}')])"`;
    for (const round of [1, 2, 3]) {
      const texts = [Buffer.from(`changed in round ${round}\n`), Buffer.from(`round ${round}, and in no commit\n`), noise(`right before/${round}`, 8 * MIB)];
      for (const [i, path] of paths.entries()) writeFileSync(join(first().spacePath, where, path), texts[i]!);
      const asked = Date.now();
      const { code, text } = await said(where, "run", PC, "--", read); // at once: nothing waits for the sync here
      expect(code, text).toBe(0);
      const all = DONE.test(text) ? text : await jobs(where, JOB_ID.exec(text)![0], "it ended", (t) => ENDED.test(t));
      clock.add(`round ${round}: the command has read what was saved right before it`, Date.now());
      console.info(`[pc] round ${round}: saved, started and read in ${Date.now() - asked} ms`);
      expect(all, "never an older file").toContain(`read ${texts.map((t) => sha256(t)).join(" ")}`);
    }
  }, 2 * LONG_MS);

  it("trains with 200 MB of data while the first computer is away, and says where the checkpoints are when it is back", async () => {
    const name = "a b";
    trainings.add(name);
    const t = type("my model", "run", PC, "--", 'python -m venv .venv && python train.py --name "a b"');
    clock.add(`run is asked for "${name}", with 200 MB of data`, t.askedAt);
    clock.add(`run is answered for "${name}": the computer can be closed`, await t.says(CLOSE));
    // At once: everything that the command needs has to be there now.
    first().daemon!.signal("SIGKILL");
    await t.kill();
    await first().daemon!.wait();
    clock.add(`${LAPTOP_NAME} is away`);
    console.info(`[pc] run said:\n${t.text}`);
    expect(t.text.includes("Files that git ignores, such as data/, do not go from this PC."), "what a PC keeps for itself").toBe(WINDOWS && bigFilesOn);
    expect(t.text.includes("What git ignores, such as data/, stays on this computer."), "what each computer keeps for itself").toBe(!bigFilesOn);
    const id = JOB_ID.exec(t.text)![0];

    const [start] = await waitFor("the training begins", () => (started(name).length > 0 ? started(name) : undefined), { timeoutMs: LONG_MS });
    const all = Object.values(data);
    expect(start!.data, "it reads all of its data").toEqual({ files: 4, bytes: 200 * MIB, sha256: sha256(Buffer.concat(all)) });
    expect(start!.key, "and its value of .env").toBe(sha256(Buffer.from(values.TRAIN_KEY)));
    console.info(`[pc] the training runs with ${start!.python}${start!.own ? ", which the first half of the line made" : ""}`);
    if (WINDOWS) expect(start!.own, "the second half of the line takes the Python that the first half made").toBe(true);

    await goesOn(name, 10);
    finish(name);
    expect(await over(name)).toBe(0);
    expect(existsSync(join(first().spacePath, "my model", "checkpoints")), "nothing comes to a computer that is away").toBe(false);
    await sleep(2 * QUIET_MS); // the PC looks at its files once more meanwhile

    await first().start();
    clock.add(`${LAPTOP_NAME} is back`);
    const text = await home("my model", name, id, "checkpoints");
    expect(text).toMatch(DONE);
    expect(text, "its output is UTF-8").toContain("of 1000 \u2192 loss");
    wentWell(name);
  }, 3 * LONG_MS);

  it("goes on while Lunafold on the PC is stopped, ended and updated", async () => {
    const [where, name] = ["search-model", "long"];
    const id = await run(where, name, training(name));
    const stop = async (): Promise<void> => {
      await pc.cliOk("daemon", "stop");
      await pc.daemon?.wait();
    };
    /** Its supervisor, which only a start from the task has. */
    const supervisor = async (): Promise<number> => {
      if (pc.running(/ --supervise/).length === 0) {
        await stop();
        await pc.start();
      }
      const [pid] = pc.running(/ --supervise/);
      if (pid === undefined) throw new Error("the task started no supervisor");
      return pid;
    };
    const ways: [string, () => Promise<void>][] = [["lunafold daemon stop", stop]];
    const task = pc.task();
    if (SIGNED_IN || (task !== null && pc.running(/ --supervise/).length > 0)) {
      ways.push(
        ["the end of its supervisor", async () => void windowsSays("taskkill.exe", "/F", "/PID", String(await supervisor()))],
        ["the end of its task", async () => {
          await supervisor();
          windowsSays("schtasks.exe", "/end", "/tn", task!);
        }],
      );
    } else console.info("[pc] no task runs here, so neither its supervisor nor the task is ended");
    ways.push(["the end of all its programs at once", () => pc.cut()], ["an update", async () => {
      pc.newPrograms();
      await stop();
    }]);
    for (const [what, how] of ways) {
      await goesOn(name);
      await how();
      clock.add(`${what}, while "${name}" runs`);
      await goesOn(name);
      await pc.start(); // it looks at the workspace at once
      await lookNow(pc);
      await goesOn(name, 5);
      const text = await jobs(where, id, "it still runs", (t) => t.includes(RUNS));
      expect(text, what).not.toMatch(ENDED);
      expect([what, started(name).length, failed(name)]).toEqual([what, 1, []]);
    }
    finish(name);
    expect(await over(name)).toBe(0);
    expect(await home(where, name, id)).toMatch(DONE);
    wentWell(name);
  }, 4 * LONG_MS);

  it("a stop lets it save, and its last checkpoint is there", async () => {
    const [where, name] = ["search-model", "stopped"];
    const id = await run(where, name, training(name));
    await goesOn(name);
    const asked = Date.now();
    const stop = await said(where, "stop", id);
    clock.add(`stop is asked for "${name}"`, asked);
    clock.add(`stop is answered for "${name}"`);
    expect([stop.code, stop.text]).toEqual([0, expect.stringContaining("stopped")]);
    expect(await over(name), "it heard the interrupt and went by itself").toBe(130);
    expect(await home(where, name, id)).toContain("stopped");
    expect(readFileSync(join((bigFilesOn ? first() : pc).spacePath, where, "checkpoints", name, "interrupted.txt"), "utf8")).toMatch(/^saved at step \d+\s*$/);
    wentWell(name);
  }, 2 * LONG_MS);

  it("two at once in one project: the second waits for nothing, and both get their results when nothing runs there", async () => {
    const where = "search-model";
    const one = await run(where, "one", training("one"));
    await goesOn("one");
    const asked = Date.now();
    const two = await run(where, "two", training("two"));
    await goesOn("two");
    expect(ended("one"), "the first one still runs").toEqual([]);
    console.info(`[pc] the second one began ${started("two")[0]!.at - asked} ms after it was asked for`);
    finish("two");
    expect(await over("two")).toBe(0);
    if (WINDOWS) await jobs(where, two, "they come later", (t) => t.includes(`The results come when nothing runs in ${where} on ${PC} any more.`));
    await goesOn("one", 5);
    finish("one");
    expect(await over("one")).toBe(0);
    for (const [name, id] of [["one", one], ["two", two]] as const) {
      expect(await home(where, name, id)).toMatch(DONE);
      wentWell(name);
    }
  }, 3 * LONG_MS);

  it("trains once more with changed data and over older checkpoints: it reads the new data, and the newer ones are there", async () => {
    const [where, name, out] = ["search-model", "again", "checkpoints/long"];
    const here = join((bigFilesOn ? first() : pc).spacePath, where, out);
    const before = tree(here);
    expect(before["best.bin"], "the training of before is here").toBeDefined();
    const changed = noise("train/changed", 2 * MIB);
    writeFileSync(join((BY_HAND ? pc : first()).spacePath, where, "data", "set.bin"), changed);
    const id = await run(where, name, training(name, out));
    expect(started(name)[0]!.data, "never the data of the last time").toEqual({ files: 1, bytes: changed.length, sha256: sha256(changed) });
    await goesOn(name);
    finish(name);
    expect(await over(name)).toBe(0);
    await home(where, name, id, out);
    expect(tree(here)["best.bin"]).not.toBe(before["best.bin"]);
    wentWell(name);
  }, 2 * LONG_MS);

  // jobs.md §14.7. lunafold runner is a server, and a server runs Linux: with a PC as the desktop router/test/data-missing.test.ts
  // has the same three machines.
  it(`train the model on my desktop${WINDOWS ? "" : " and run the backend tests on my cloud server"}: old files that only the desktop has hold nothing up`, async () => {
    const [where, name] = ["backend", "sentence"];
    trainings.add(name);
    project(where, { "tests.sh": readFileSync(join(E2E_ROOT, "test", "fixtures", "tests.sh")) });
    await waitFor("the project is on the PC", () => (existsSync(join(pc.spacePath, where, "train.py")) ? true : undefined), { timeoutMs: SYNC_MS });
    // His own, from before. More than one piece each, and nobody else has them.
    const old = ["checkpoints/old/last.bin", "models/old.bin"];
    for (const path of old) writeOld(join(pc.spacePath, where, path), noise(path, 20 * MIB));
    await lookNow(pc);
    if (!WINDOWS) await serverIsUp(stack());
    const agent = await McpClient.start(first(), join(first().spacePath, where));
    const folder = join(first().spacePath, where);
    const asked = Date.now();
    clock.add("the agent asks for both, without waiting in between", asked);
    const [train, tests] = await Promise.all([
      agent.call("run", { machine: PC, command: training(name), folder }),
      WINDOWS ? null : agent.call("run", { machine: MACHINE_NAME, command: "sh tests.sh sentence 20", folder }),
    ]);
    const all = [train, ...(tests === null ? [] : [tests])];
    for (const a of all) {
      clock.add(`run is answered: ${a.text.split("\n")[0]!.slice(0, 90)}`, a.answeredAt);
      expect(a.text, "nobody waits for a file that only the desktop has").not.toMatch(/Nothing was started|waiting for data/);
      expect(a.text).toMatch(JOB_ID);
    }
    await goesOn(name);
    if (tests !== null) {
      const box = stack().runner!;
      const log = (file: string): number => Number(/^sentence (\d+)/m.exec(existsSync(join(box.home, file)) ? readFileSync(join(box.home, file), "utf8") : "")?.[1] ?? 0) * 1000;
      await waitFor("the tests ended", () => (log("ends.log") > 0 ? true : undefined), { timeoutMs: LONG_MS });
      clock.add(`the tests begin on ${MACHINE_NAME}`, log("starts.log"));
      clock.add(`the tests end on ${MACHINE_NAME}`, log("ends.log"));
      expect(ended(name), "and the training still runs: both ran at once").toEqual([]);
      const id = JOB_ID.exec(tests.text)![0];
      // The harness gives this server no ssh, so its big files have no way to the first computer, and jobs says where they are.
      // How they come home over ssh is proved in app/internal/runtime/datapipe.
      expect(await jobs(where, id, "where the results are", (t) => (bigFilesOn ? t.includes(`results/ (`) && t.includes(`is on ${MACHINE_NAME}`) : t.includes(`What git ignores stays on ${MACHINE_NAME}.`)))).toMatch(DONE);
      expect(readFileSync(join(box.spaceRoot(stack().space.davName), where, "results", "junit.xml"), "utf8")).toContain('tests="20" failures="0"');
    }
    finish(name);
    expect(await over(name)).toBe(0);
    await home(where, name, JOB_ID.exec(train.text)![0]);
    await agent.close();
    wentWell(name);
    for (const path of old) {
      expect(sha256(readFileSync(join(pc.spacePath, where, path))), `${path} stays on the desktop as it was`).toBe(sha256(noise(path, 20 * MIB)));
      expect(existsSync(join(folder, path)), `${path} is no result of this training`).toBe(false);
    }
  }, 3 * LONG_MS);

  it("says in words what does not go, and what failed", async () => {
    const where = "search-model";
    const hint = `Commands for ${PC} run in cmd.exe: one line, double quotes only, \`python\` or \`py\` instead of \`python3\``;
    const list = async (): Promise<JobView[]> => (JSON.parse((await said(where, "jobs", "--json")).text) as JobsResponse).jobs;
    const before = (await list()).length;

    const lines = await said(where, "run", PC, "--", "echo one\necho two");
    const word = await said(where, "run", PC, "--", "python", "-c", "print('this & that')");
    if (WINDOWS) {
      expect([lines.code, lines.text]).toEqual([1, expect.stringContaining(`${NOTHING}: on ${PC} a command is one line. Join the parts with &&.`)]);
      expect([word.code, word.text]).toEqual([1, expect.stringContaining(`${NOTHING}: write the command for ${PC} as one text in quotes.`)]);
      expect(await list(), "nothing was sent").toHaveLength(before);
    } else {
      expect([lines.code, lines.text]).toEqual([0, expect.stringMatching(/one\s+two/)]);
      expect([word.code, word.text]).toEqual([0, expect.stringContaining("this & that")]);
    }

    const three = await said(where, "run", PC, "--", 'python3 -c "print(6 * 7)"');
    console.info(`[pc] python3:\n${three.text}`);
    if (!(DONE.test(three.text) && three.text.includes("42"))) expect(three.text, "a PC without python3 is told what to write").toContain(hint);

    const none = await said(where, "run", PC, "--", "no-such-program --fast");
    expect(none.text).toMatch(/failed\./);
    expect(none.text).toMatch(WINDOWS ? /'no-such-program' is not recognized/ : /no-such-program.*not found/);
    expect(none.text.includes(hint), "the line for cmd.exe").toBe(WINDOWS);

    const code = await said(where, "run", PC, "--", 'python -c "raise SystemExit(3)"');
    expect(code.text).toMatch(/failed\./);
    expect((await pc.cli("jobs", "read", JOB_ID.exec(code.text)![0])).stdout, "the PC says it with its number").toContain("exit code 3");
  }, 2 * LONG_MS);

  it("in a folder that git does not ignore, no save of a large file fails", async () => {
    const [where, name] = ["search-model", "weights"];
    const id = await run(where, name, training(name, "weights", 5));
    await goesOn(name, 20);
    await lookNow(pc);
    await goesOn(name, 5);
    finish(name);
    expect(await over(name)).toBe(0);
    const count = (way: Save["way"]): string => `${failed(name).filter((s) => s.way === way).length} of ${saves(name).filter((s) => s.way === way).length}`;
    console.info(`[pc] saves that failed in a folder that git does not ignore: 5 MiB over the last one ${count("over")}, 5 MiB with os.replace ${count("replace")}, the small state.json ${count("small")}, a new folder ${count("folder")}`);
    for (const s of failed(name)) console.info(`[pc]   ${s.way}, step ${s.step}: ${s.error}`);
    expect(failed(name).filter((s) => s.way === "over" || s.way === "replace"), "saves of the large file that failed").toEqual([]);
    await home(where, name, id, "weights");
  }, 3 * LONG_MS);

  // `run` names results in some builds only (jobs.md §14.3): its own line of usage says so, and the log of a run says which it was.
  it("results that git ignores come home when they are named, and the others stay", async () => {
    const [where, name] = ["search-model", "named"];
    const byName = (await first().cli("run")).stderr.includes("--results");
    console.info(`[pc] run ${byName ? "takes" : "does not take"} --results`);
    trainings.add(name);
    const t = type(where, "run", PC, ...(byName ? ["--results", `checkpoints/${name}`] : []), "--", `${training(name)} && echo stays> checkpoints/unnamed.txt`);
    await t.says(RUNS);
    expect(await t.end, t.text).toBe(0);
    await goesOn(name);
    finish(name);
    expect(await over(name)).toBe(0);
    const text = await jobs(where, JOB_ID.exec(t.text)![0], "it ended, and where the results are", (said) => (byName ? new RegExp(`checkpoints/${name}/? is here[:.]`).test(said) : said.includes(`stays on ${PC}.`) || HOME_NOW.test(said)));
    expect(text).toMatch(DONE);
    const [here, there] = [first(), pc].map((l) => tree(join(l.spacePath, where, "checkpoints", name)));
    expect(Object.keys(there!)).toEqual(expect.arrayContaining(["last.bin", "best.bin", "state.json"]));
    if (byName || bigFilesOn) expect(here, "each file as the PC has it").toEqual(there);
    else expect(here, "nobody named them, so they stay there").toEqual({});
    if (!bigFilesOn) expect(existsSync(join(first().spacePath, where, "checkpoints", "unnamed.txt")), "nobody named this one").toBe(false);
    wentWell(name);
  }, 3 * LONG_MS);

  it(`a training that he starts on the PC himself is left alone${BY_HAND ? ", and nothing of it goes anywhere" : ""}`, async () => {
    const [where, name] = ["my model", "by hand"];
    trainings.add(name);
    const [here, there] = [join(first().spacePath, where, "checkpoints"), join(pc.spacePath, where)];
    const before = tree(here);
    if (bigFilesOn) expect(Object.keys(before).length, "the first training left its checkpoints here").toBeGreaterThan(3);
    const python = join(there, ".venv", ...(WINDOWS ? ["Scripts", "python.exe"] : ["bin", "python"]));
    // Python writes UTF-8 to a terminal window. Where nobody reads along it takes the PC's old code page, which has no arrow.
    const child = spawn(python, ["train.py", "--name", name], { cwd: there, env: { ...pc.env(), PYTHONIOENCODING: "utf-8" }, stdio: "ignore", windowsHide: true });
    const gone = new Promise((resolve) => child.on("close", resolve).on("error", resolve));
    for (let i = 0; i < 4; i++) {
      await goesOn(name, 5);
      await lookNow(pc);
      await pc.control.flush();
    }
    finish(name);
    expect(await over(name)).toBe(0);
    await gone;
    wentWell(name);
    await lookNow(pc);
    await sleep(4 * QUIET_MS);
    // A Mac or a Linux computer sends its big files also without a command. A PC opens none of them then (data.md §5.2).
    if (BY_HAND) expect(tree(here), "the first computer keeps what it had").toEqual(before);
    expect(tree(join(there, "checkpoints")), "and the PC has the newer ones").not.toEqual(before);
  }, 2 * LONG_MS);

  it("is not taken off the PC while a command runs, and leaves nothing but the folder afterwards", async () => {
    const [where, name] = ["search-model", "last"];
    const id = await run(where, name, training(name));
    await goesOn(name);
    const refused = pc.uninstalls("--purge");
    expect(await refused.end(), refused.screen).not.toBe(0);
    expect(refused.screen).toMatch(/train\.py still runs on this /);
    expect(refused.screen).toContain(`lunafold stop ${id}`);
    expect(refused.screen).not.toMatch(/Removed|Stopped/);
    expect([existsSync(pc.lunafold), existsSync(pc.configPath), pc.running().length > 0], "nothing changed").toEqual([true, true, true]);
    if (SIGNED_IN) expect(pc.task()).not.toBeNull();
    expect((await pc.control.status()).router.connected).toBe(true);
    await goesOn(name);
    finish(name);
    expect(await over(name)).toBe(0);
    await home(where, name, id);
    wentWell(name);

    await pc.uninstall("--purge");
    expect(existsSync(join(pc.home, ".lunafold"))).toBe(false);
    expect(pc.running(/./), "no program of it runs, also none that kept a command").toEqual([]);
    pc.nothingStarts();
    expect(existsSync(join(pc.spacePath, where, "checkpoints", name, "last.bin")), "the folder stays").toBe(true);
    expect(readdirSync(pc.spacePath).filter((n) => n.startsWith(".lunafold")), "and nothing of Lunafold is in it").toEqual([]);
  }, 2 * LONG_MS);
});
