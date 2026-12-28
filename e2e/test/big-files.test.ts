// Big files from end to end (contracts/data-moves.md), with the real hub, a daemon and a runner. The project's data folder
// goes to the server in which a session starts, and the session does not wait for it; a command that starts there does wait,
// and begins by itself once it is there. A checkpoint that a job writes again and again comes home once while the job runs,
// and the last one when it is over. What is deleted on the server stays on the computer; what is deleted on the computer
// waits in the server's trash. A computer of an earlier release sees nothing of all that. The files have holes: 40 GB of
// them take some megabytes, and each device is told that its disk is large.
import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync, renameSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { bigFiles, DataWay, GIB, lookNow, MIB, noise, SaidDisk, setAside, waitForLine, writeBig, writeOld, wrongWith, type BigFile } from "../src/big-files.ts";
import { releaseBinaries } from "../src/binaries.ts";
import type { Laptop } from "../src/instances.ts";
import { ended, listed, run, runs, starts } from "../src/job.ts";
import { harnessEnv } from "../src/paths.ts";
import { sessionsOn } from "../src/position.ts";
import { localTree, sha256, step } from "../src/scenario.ts";
import { serverIsUp } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** The release before big files. */
const OLDER = "v0.1.3";
const on = gate.binaries !== null;
const older = on ? await releaseBinaries(env, OLDER) : null;
/** A look comes dataLookAfterEventMs after a change, and what then still changes waits dataSettleMs more. */
const MOVE_MS = 8 * 60_000;
const SYNC_MS = 60_000;
/** What dataLookAfterEventMs and dataSettleMs are here (LUNAFOLD_TEST_DATA_QUIET_MS). */
const QUIET_MS = 3_000;

if (!on) it.skip(`big files wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(!on)("big files", () => {
  const disks = { laptop: new SaidDisk(join(env.stateDir, `disk-l-${process.pid}`)), machine: new SaidDisk(join(env.stateDir, `disk-m-${process.pid}`)) };
  const quick = { LUNAFOLD_TEST_DATA_QUIET_MS: String(QUIET_MS) };
  const stack = useStack(() => {
    for (const d of Object.values(disks)) d.has(2_000 * GIB);
    return startStack({ env, binaries: gate.binaries, laptopRoom: true, laptopEnv: { ...quick, ...disks.laptop.env }, runnerEnv: { ...quick, ...disks.machine.env } });
  });

  const PROJECT = "train";
  const SHARD: BigFile = { size: 4 * GIB, seed: "shard" };
  const shards = Array.from({ length: 10 }, (_, i) => ({ name: `shard-${i}.bin`, file: { ...SHARD, seed: `shard-${i}` } }));
  const checkpoint = (n: number): BigFile => ({ size: 512 * MIB, seed: `checkpoint-${n}` });
  const LABELS = 1_200; // more than dataPackMinFiles
  const label = (i: number) => `labels/${String(i).padStart(4, "0")}.txt`;
  let way: DataWay | undefined;
  let sessionId: string;

  function parts() {
    const s = stack();
    if (s.laptop === null || s.runner === null) throw new Error("the stack has no devices");
    return { s, laptop: s.laptop, runner: s.runner, phone: s.phone, spaceId: s.space.spaceId, laptopId: s.boot.laptop.device.deviceId, machineId: s.machine.device.deviceId };
  }
  const here = (l: Laptop, ...p: string[]) => join(l.spacePath, PROJECT, ...p);
  const there = (...p: string[]) => join(parts().runner.spaceRoot(parts().s.space.davName), PROJECT, ...p);
  const idle = () =>
    waitFor("the session is idle", async (seen) => {
      const ss = await parts().phone.session(sessionId);
      seen.value = { state: ss.state, error: ss.errorReason };
      return ss.state === "idle" ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  /** The server's data; the folder can be there without a file. */
  const dataThere = () => (existsSync(there("data")) ? readdirSync(there("data")) : []);
  /** What is wrong with a device's data folder; [] when it is there whole. */
  const wrongData = (dir: string): string[] => {
    const wrong = shards.map((x) => wrongWith(join(dir, x.name), x.file)).filter((w) => w !== null);
    for (let i = 0; i < LABELS; i++) {
      const p = join(dir, label(i));
      if (!existsSync(p) || readFileSync(p, "utf8") !== `label ${i}\n`) wrong.push(`${p} is not whole`);
    }
    return wrong;
  };

  afterEach(() => way?.mend());

  it(sessionsOn ? "a session starts at once, and 40 GB of its project's data follow" : "a command waits for 40 GB of its project's data, and starts by itself", async () => {
    const { s, laptop, runner, phone, spaceId, machineId, laptopId } = parts();
    if (sessionsOn) {
      way = new DataWay(laptop, machineId, runner);
      way.cut();
    }
    await step("both devices have big files", "the capability `data` (stream.md §2)", async () => {
      await phone.machineAction("start", {}, [200, 202, 409]);
      await waitFor("both say so", async (seen) => {
        const said = (await phone.devices()) as { deviceId: string; capabilities?: string[] }[];
        seen.value = said;
        return [laptopId, machineId].every((id) => said.find((d) => d.deviceId === id)?.capabilities?.includes("data")) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    });
    await step("the computer's project has 40 GB of data", "data.md §2, §5.2", async () => {
      // git runs with the computer's own home, and never with that of the person who runs the tests.
      const git = (...args: string[]) => execFileSync("git", args, { cwd: here(laptop), env: { PATH: process.env.PATH ?? "", HOME: laptop.home, GIT_CONFIG_NOSYSTEM: "1" } });
      writeOld(here(laptop, ".gitignore"), "data/\ncheckpoints/\n");
      writeOld(here(laptop, "train.py"), "print('training')\n");
      git("init", "-q", "-b", "main");
      git("add", ".");
      git("-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid", "commit", "-q", "-m", "one");
      // In one step, as a folder is dragged there. What a look finds of a folder that still grows is a data set for each file.
      const fresh = join(laptop.home, "fresh");
      for (const x of shards) writeBig(join(fresh, x.name), x.file);
      for (let i = 0; i < LABELS; i++) writeOld(join(fresh, label(i)), `label ${i}\n`);
      renameSync(fresh, here(laptop, "data"));
      await lookNow(laptop);
      await waitForLine(phone, spaceId, `${PROJECT}/data`, "the hub knows it", (l) => l?.on.includes(laptopId) === true && l.size > 40 * GIB, MOVE_MS);
    });
    let waits = "";
    if (!sessionsOn) {
      const command = "echo began > .git/began && cat train.py && echo $(ls data/shard-*.bin | wc -l) shards";
      await step("without a way for the data a command starts nothing and says so, and the code is there", "jobs.md §13.4, the step data", async () => {
        await serverIsUp(s);
        await run(laptop, PROJECT, command); // the first one there: it brings the project
        await listed(laptop, /it did not start/);
        const [id] = /job_[0-9a-z]{26}/.exec(await laptop.cliOk("jobs"))!;
        expect(await laptop.cliOk("jobs", "read", id)).toContain("does not come to e2e-machine by itself");
        expect(existsSync(there("train.py"))).toBe(true);
        expect([dataThere(), existsSync(there(".git", "began"))], "the data is not there: the computer has no key for the server").toEqual([[], false]);
      });
      await step("with a way it waits for the data", "jobs.md §13.4; data-moves.md §4.4", async () => {
        way = new DataWay(laptop, machineId, runner);
        // The computer says after its next look, dataProgressMs at most, that there is a way. Until then a start ends as the
        // one before. A line that is only cut is a way that the hub knows: a command waits for it.
        waits = await waitFor("a command that waits", async (seen) => {
          const { said } = await run(laptop, PROJECT, command);
          seen.value = said;
          const id = /job_[0-9a-z]{26}/.exec(said)?.[0] ?? "";
          return id !== "" && !/did not start|does not come/.test(await laptop.cliOk("jobs", "read", id)) ? id : undefined;
        }, { timeoutMs: MOVE_MS, intervalMs: 3_000 });
      });
    }
    else await step("a session on the server works before any of it is there", "data-moves.md §5.2", async () => {
      const req = await phone.createSession(spaceId, "fake:run cat train.py", PROJECT, undefined, machineId);
      sessionId = await waitFor("the session is there", async (seen) => {
        const r = await phone.sessionRequest(req.requestId);
        seen.value = r;
        if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
        return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
      }, { timeoutMs: SYNC_MS });
      await idle();
      expect(existsSync(there("train.py"))).toBe(true);
      expect(dataThere(), "the data is not there: the line is cut").toEqual([]);
    });
    await step("the data arrives, all of it at once", "data-moves.md §6", async () => {
      way!.mend();
      await waitFor("the data is there", () => (dataThere().length > 0 ? true : undefined), { timeoutMs: MOVE_MS, intervalMs: 50 });
      expect(wrongData(there("data")), "it appears whole").toEqual([]);
      await waitForLine(phone, spaceId, `${PROJECT}/data`, "the server has it", (l) => l?.on.includes(machineId) === true && l.coming.length === 0, SYNC_MS);
      expect(s.stubs!.calls().filter((c) => c.tool === "ssh").every((c) => /^-F \S+\/config data$/.test(c.args)), "ssh gets nothing but the way").toBe(true);
    });
    if (!sessionsOn)
      await step("and the command that waited has run, with all of it", "jobs.md §13.4", async () => {
        const said = await ended(laptop, waits, MOVE_MS);
        expect(said).toContain("print('training')");
        expect(said).toContain("10 shards");
      });
    await step("nothing of it went through the hub", "data-moves.md §1", async () => {
      expect([...(await phone.tree(spaceId)).keys()].filter((p) => p.startsWith(`${PROJECT}/data`))).toEqual([]);
    });
  }, 2 * MOVE_MS);

  it("a checkpoint that is written ten times comes home once while the job runs, and at its end", async () => {
    const { s, laptop, phone, spaceId, laptopId } = parts();
    const home = here(laptop, "checkpoints", "last.pt");
    // The job puts each checkpoint in place in one step, as a training does. It waits where the test says so, since only the
    // test knows when the first one is at home.
    const job = join(s.runDir, "job");
    for (let n = 1; n <= 10; n++) writeBig(join(job, `checkpoint-${n}`), checkpoint(n));
    writeFileSync(
      join(job, "job.sh"),
      [
        "set -e",
        "mkdir -p checkpoints",
        `write() { touch '${job}'/checkpoint-$1; mv '${job}'/checkpoint-$1 checkpoints/last.pt; }`,
        'wait_for() { while [ ! -e "$1" ]; do sleep 0.2; done; }',
        `wait_for '${job}/begin'`,
        "write 1",
        `wait_for '${job}/first-is-home'`,
        "for n in 2 3 4 5 6 7 8 9 10; do write $n; sleep 1; done",
        `: > '${job}/written'`,
        `wait_for '${job}/enough'`,
        "",
      ].join("\n"),
    );
    const say = (name: string) => writeFileSync(join(job, name), "");
    /** Every checkpoint that the computer ever had, by its number. Each is opened once: a file that a program has open waits. */
    const seen: number[] = [];
    let last = "";
    const looks = setInterval(() => {
      const st = statSync(home, { throwIfNoEntry: false });
      const now = st === undefined ? last : `${st.ino} ${st.mtimeMs}`;
      if (now === last) return;
      last = now;
      const n = Array.from({ length: 10 }, (_, i) => i + 1).find((i) => wrongWith(home, checkpoint(i)) === null) ?? 0;
      if (seen.at(-1) !== n) seen.push(n);
    }, 100);
    try {
      const command = `sh '${join(job, "job.sh")}'`;
      let jobId = "";
      if (sessionsOn) await phone.prompt(sessionId, `fake:run ${command}`);
      else jobId = (await starts(laptop, PROJECT, command)).id;
      // The server says what works there every dataProgressMs, which is less than dataLookAfterEventMs, but not less than QUIET_MS.
      await sleep(DEFAULTS.dataProgressMs + 2_000);
      say("begin");
      await step("the first one is at home while the job runs", "data-moves.md §5.6", () => waitFor("checkpoint 1 is on the computer", () => (seen.includes(1) ? true : undefined), { timeoutMs: MOVE_MS }));
      say("first-is-home");
      await waitFor("the job wrote all ten", () => (existsSync(join(job, "written")) ? true : undefined), { timeoutMs: SYNC_MS });
      await step("no other one comes before the job is over", "dataResendMinMs", async () => {
        await waitForLine(phone, spaceId, `${PROJECT}/checkpoints/last.pt`, "the last one waits, paced", (l) => l?.coming.some((c) => c.to === laptopId && c.state === "waits" && c.why === "paced") === true, MOVE_MS);
        await sleep(3 * QUIET_MS);
        expect(seen).toEqual([1]);
      });
      say("enough");
      await step("the last one comes when the job is over", "data-moves.md §5.6", async () => {
        if (sessionsOn) await idle();
        else expect(await ended(laptop, jobId), "the computer can ask how it went").toContain("done.");
        await waitFor("checkpoint 10 is on the computer", () => (seen.includes(10) ? true : undefined), { timeoutMs: MOVE_MS });
        expect(seen, "one while it ran, one after it, and never a half one").toEqual([1, 10]);
      });
    } finally {
      clearInterval(looks);
      for (const name of ["begin", "first-is-home", "enough"]) say(name);
    }
  }, 4 * MOVE_MS);

  it("what is deleted on the server stays on the computer", async () => {
    const { laptop, phone, spaceId, laptopId, machineId } = parts();
    if (sessionsOn) await phone.prompt(sessionId, "fake:run rm -rf data");
    else await runs(laptop, PROJECT, "rm -rf data");
    await waitForLine(phone, spaceId, `${PROJECT}/data`, "the server says that it has none", (l) => l?.on.includes(machineId) === false, MOVE_MS);
    await lookNow(laptop);
    await sleep(3 * QUIET_MS);
    expect(wrongData(here(laptop, "data")), "the computer has all of it").toEqual([]);
    const line = (await bigFiles(phone, spaceId)).find((l) => l.path === `${PROJECT}/data`);
    expect(line?.on).toEqual([laptopId]);
    expect(dataThere(), "and nobody brings it back to the server").toEqual([]);
  }, 2 * MOVE_MS);

  it("what is deleted on the computer waits in the server's trash", async () => {
    const { laptop, runner, phone, spaceId } = parts();
    const path = `${PROJECT}/checkpoints/last.pt`;
    const copy = there("checkpoints", "last.pt");
    expect(wrongWith(copy, checkpoint(10))).toBeNull();
    rmSync(here(laptop, "checkpoints", "last.pt"));
    await lookNow(laptop);
    await waitForLine(phone, spaceId, path, "the hub has it no more", (l) => l === undefined, MOVE_MS);
    await waitFor("it goes on the server too", () => (existsSync(copy) ? undefined : true), { timeoutMs: MOVE_MS });
    expect(setAside(runner.data, "keep").filter((p) => wrongWith(p, checkpoint(10)) === null), "the server keeps it for historyRetentionDays").not.toEqual([]);
  }, 3 * MOVE_MS);

  it.skipIf(older === null)("a computer of an earlier release sees nothing of it", async () => {
    const { s, laptop, phone, spaceId } = parts();
    const other = await s.addLaptop("e2e-old-laptop", { binaries: older!, env: {} });
    const own = noise("a file of the old computer", 3 * MIB);
    await step("it gets the project without its big files", "data-moves.md §2", () =>
      waitFor("the code is there", () => (existsSync(join(other.spacePath, PROJECT, "train.py")) ? true : undefined), { timeoutMs: SYNC_MS }));
    // The hub has room, so it is an ordinary file for every computer, whatever its name says.
    writeOld(join(other.spacePath, PROJECT, "own.bin"), own);
    await waitFor("its own file is on the new computer", () => (existsSync(here(laptop, "own.bin")) && sha256(readFileSync(here(laptop, "own.bin"))) === sha256(own) ? true : undefined), { timeoutMs: SYNC_MS });
    const mine = noise("changed on the new computer", 3 * MIB);
    writeOld(here(laptop, "own.bin"), mine);
    await waitFor("a change of it on the new computer is on the old one", () => (sha256(readFileSync(join(other.spacePath, PROJECT, "own.bin"))) === sha256(mine) ? true : undefined), { timeoutMs: SYNC_MS });
    expect((await bigFiles(phone, spaceId)).map((l) => l.path), "and no big file was made of it").not.toContain(`${PROJECT}/own.bin`);
    const project = () => [...localTree(join(other.spacePath, PROJECT))].filter(([p]) => !p.startsWith(".git/"));
    const before = project();
    expect(before.map(([p]) => p).sort()).toEqual([".gitignore", "own.bin", "train.py"]);

    await step("a big file comes, changes, moves and goes on the new computer, and the old one does not notice", "data-moves.md §2, §4.5", async () => {
      const at = (name: string) => here(laptop, "data", name);
      const known = async (what: string) => {
        const lines = () => bigFiles(phone, spaceId).then((all) => all.find((l) => l.path === `${PROJECT}/data`)?.size);
        const was = await lines();
        return () => waitFor(what, async (seen) => ((seen.value = await lines()) !== was ? true : undefined), { timeoutMs: MOVE_MS });
      };
      let told = await known("the hub knows the new one");
      writeBig(at("new.bin"), { size: 100 * MIB, seed: "new" });
      await lookNow(laptop);
      await told();
      told = await known("the hub knows the change");
      writeBig(at("new.bin"), { size: 101 * MIB, seed: "changed" });
      await lookNow(laptop);
      await told();
      renameSync(at("new.bin"), at("moved.bin"));
      await lookNow(laptop);
      told = await known("the hub knows that it went");
      rmSync(at("moved.bin"));
      await lookNow(laptop);
      await told();
      expect(project()).toEqual(before);
    });
    await step("and what it changes itself still reaches the others", "contracts/README.md §2", async () => {
      writeOld(join(other.spacePath, PROJECT, "notes.txt"), "from the old computer\n");
      await waitFor("the new computer has its text", () => (existsSync(here(laptop, "notes.txt")) ? true : undefined), { timeoutMs: SYNC_MS });
      rmSync(join(other.spacePath, PROJECT, "notes.txt"));
      await waitFor("its delete is done on the new computer", () => (existsSync(here(laptop, "notes.txt")) ? undefined : true), { timeoutMs: SYNC_MS });
      expect(wrongData(here(laptop, "data")), "and no big file went with it").toEqual([]);
      expect(readdirSync(join(other.spacePath, PROJECT)).sort()).toEqual([".git", ".gitignore", "own.bin", "train.py"]);
    });
  }, 5 * MOVE_MS);
});
