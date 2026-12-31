// An uninstall while a command of another computer runs here (config.md §7). The same on a PC: test/windows/setup.test.ts.
import { describe, expect, it } from "vitest";
import type { ExecResult, RunningJob } from "../../src/io/types.ts";
import { lunafoldCli } from "../../src/io/tools.ts";
import { fakeExec } from "../helpers/fake-exec.ts";
import { BIN, LinuxPc } from "../helpers/linux-pc.ts";
import { World } from "../helpers/world.ts";

const TRAIN: RunningJob = { id: "job_1", name: "train.py" };
const files = (w: World) => Object.fromEntries([...w.fs.files].map(([path]) => [path, w.fs.text(path)]));

describe("uninstall while a command runs here", () => {
  it.each([[[]], [["--purge"]]])("a Mac changes nothing with %j, and asks nothing", async (args) => {
    const w = new World();
    await w.init();
    const before = [files(w), w.loaded.size, w.keychain.size];
    w.runningJobs = [TRAIN];
    w.prompt.asked.length = 0;
    await expect(w.uninstall(args)).rejects.toMatchObject({
      code: "program_runs",
      message: "train.py still runs on this computer.",
      hint: "wait for it, or stop it: `lunafold stop job_1`. Then run the same command again.",
    });
    expect([files(w), w.loaded.size, w.keychain.size]).toEqual(before);
    expect([w.prompt.asked, w.hooksUninstalled]).toEqual([[], 0]);
    w.runningJobs = [];
    w.prompt.on(/^Remove /, true);
    await w.uninstall(args);
    expect(w.fs.files.has(BIN)).toBe(false);
  });

  // A start waits for its files, and begins when they are here: also while somebody reads the question.
  it.each([[[]], [["--purge"]]])("one that began before the yes changes nothing either, with %j", async (args) => {
    const w = new World();
    await w.init();
    const before = [files(w), w.loaded.size, w.keychain.size];
    w.prompt.on(/^Remove /, () => {
      w.runningJobs = [TRAIN];
      return true;
    });
    await expect(w.uninstall(args)).rejects.toMatchObject({ code: "program_runs", message: "train.py still runs on this computer." });
    expect([files(w), w.loaded.size, w.keychain.size, w.hooksUninstalled]).toEqual([...before, 0]);
  });

  it("a Linux computer names all of them", async () => {
    const pc = new LinuxPc();
    await pc.background();
    const before = files(pc.w);
    pc.w.runningJobs = [TRAIN, { id: "job_2", name: "pytest" }];
    pc.ran();
    await expect(pc.uninstall()).rejects.toMatchObject({
      code: "program_runs",
      message: "train.py and pytest still run on this computer.",
      hint: "wait for them, or stop them: `lunafold stop job_1`, `lunafold stop job_2`. Then run the same command again.",
    });
    expect([files(pc.w), pc.runs, pc.ran()]).toEqual([before, true, []]);
    pc.w.runningJobs = [];
    await pc.uninstall();
    expect(pc.w.fs.files.has(BIN)).toBe(false);
  });

  const answers: [string, () => Partial<ExecResult>, RunningJob[]][] = [
    ["one runs", () => ({ stdout: '{"jobs":[{"id":"job_1","name":"train.py"}]}\n' }), [TRAIN]],
    ["nothing runs", () => ({ stdout: '{"jobs":[]}\n' }), []],
    ["it fails", () => ({ code: 1, stdout: '{"jobs":[{"id":"job_1","name":"train.py"}]}' }), []],
    ["it does not answer in time", () => ({ code: 0, timedOut: true }), []],
    ["it says something else", () => ({ stdout: "Segmentation fault" }), []],
    ["it says another list", () => ({ stdout: '{"jobs":[null,1,{"id":2,"name":"x"},{"id":"job_1","name":"train.py","more":1}]}' }), [TRAIN]],
    ["it cannot be started", () => { throw new Error("spawn EACCES"); }, []],
  ];
  it.each(answers)("the program is asked, and %s", async (_, answer, jobs) => {
    const { exec, ran } = fakeExec(answer);
    expect(await lunafoldCli(exec).running("/b")).toEqual(jobs);
    expect(ran).toMatchObject([{ cmd: "/b", args: ["__running"], opts: { reads: true, timeoutMs: expect.any(Number) } }]);
  });

  it("a program that is broken holds up no uninstall", async () => {
    const w = new World();
    await w.init();
    const io = w.io.bind(w);
    w.io = () => {
      const real = io();
      return { ...real, lunafold: { ...real.lunafold, running: lunafoldCli(fakeExec(() => ({ code: 139 })).exec).running } };
    };
    w.runningJobs = [TRAIN];
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.fs.files.has(BIN)).toBe(false);
  });
});
