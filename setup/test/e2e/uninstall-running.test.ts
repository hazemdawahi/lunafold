// An uninstall while a command of another computer runs here (config.md §7). The same on a PC: test/windows/setup.test.ts.
// And what the person reads before his yes and after it: work that is only on a server, and what still opens the hub.
import { dirname } from "node:path";
import { describe, expect, it } from "vitest";
import type { ExecResult, RunningJob } from "../../src/io/types.ts";
import { lunafoldCli } from "../../src/io/tools.ts";
import { fakeExec } from "../helpers/fake-exec.ts";
import { BIN, LinuxPc } from "../helpers/linux-pc.ts";
import { HOME, World } from "../helpers/world.ts";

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

describe("what is only on a server", () => {
  /** This Mac, whose hub names gpu-box, and one more computer when `second`, with these commands. */
  async function mac(jobs: (me: string) => Record<string, unknown>[], second = true): Promise<World> {
    const w = new World();
    await w.init();
    const io = w.io.bind(w);
    w.io = () => {
      const real = io();
      const hub: typeof real.look.hub = async (bin) => {
        const said = await real.look.hub(bin);
        if (typeof said !== "object" || said === null) return said;
        const me = said.devices.find((d) => d.kind === "laptop")!;
        const other = (deviceId: string, name: string, kind: string) => ({ ...me, deviceId, name, kind }) as typeof me;
        return { ...said, devices: [me, other("dev_gpu", "gpu-box", "machine"), ...(second ? [other("dev_air", "MacBook Air", "laptop")] : [])], jobs: jobs(me.deviceId) as never };
      };
      return { ...real, look: { ...real.look, hub } };
    };
    w.out.length = 0;
    return w;
  }
  const job = (me: string, more: Record<string, unknown>) => ({ jobId: "job_1", name: "train.py", deviceId: "dev_gpu", from: { deviceId: me }, endedAt: null, ...more });
  const ended = { endedAt: 1_800_000_000_000 };

  it("a command of this computer is named before the question, and the person can go on", async () => {
    const w = await mac((me) => [
      job(me, {}),
      job(me, { ...ended, name: "eval.py" }),
      job(me, { ...ended, name: "prep.py", endSeq: 7, results: { named: ["out/"], stays: { count: 5, files: ["a", "b", "c", "d"].map((f) => ({ path: `out/${f}.bin`, why: "too_large" })) } } }),
      // Home, never begun, another computer's, and one that ran here.
      job(me, { ...ended, name: "home.py", endSeq: 8 }),
      job(me, { ...ended, name: "never.py", notStarted: "expired" }),
      job("dev_air", { name: "hers.py" }),
      job(me, { deviceId: me, name: "here.py" }),
    ]);
    let said = "";
    w.prompt.on(/^Remove /, () => {
      said = w.output();
      return false;
    });
    await w.uninstall();
    expect(said).toContain(
      "! train.py still runs on gpu-box. It goes on, and without Lunafold here its results do not come to this computer.\n" +
        "Results of eval.py are only on gpu-box.\n" +
        "Results of prep.py are only on gpu-box: out/a.bin, out/b.bin, out/c.bin and 2 more.\n" +
        "`lunafold jobs` shows each of them, and how its results come home. Afterwards this computer cannot fetch them.",
    );
    expect(said).not.toMatch(/home\.py|never\.py|hers\.py|here\.py|only computer/);
    expect(w.output()).toContain("Nothing was removed.");
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.fs.files.has(BIN)).toBe(false);
  });

  it("nothing is said where nothing waits, or where the hub does not answer", async () => {
    const quiet = await mac(() => []);
    quiet.prompt.on(/^Remove /, true);
    await quiet.uninstall(["--purge"]);
    expect(quiet.output()).not.toMatch(/still runs|are only on|only computer/);
    const silent = new World();
    await silent.init();
    silent.out.length = 0;
    const io = silent.io.bind(silent);
    silent.io = () => ({ ...io(), look: { ...io().look, hub: async () => null } });
    silent.prompt.on(/^Remove /, true);
    await silent.uninstall(["--purge"]);
    expect(silent.output()).not.toMatch(/still runs|are only on|only computer/);
  });

  it("the only computer hears before --purge that the recovery code is what opens its hub", async () => {
    for (const [args, says] of [[["--purge"], true], [[], false]] as const) {
      const w = await mac(() => [], false);
      let said = "";
      w.prompt.on(/^Remove /, () => ((said = w.output()), true));
      await w.uninstall([...args]);
      expect(said.includes("This is the only computer of your hub. Afterwards only your recovery code opens it again, with the .env values in it.")).toBe(says);
    }
  });

  it("the lines that delete a server's data come after the one that saves what is only there", async () => {
    const w = new World();
    await w.init(["--own-one-liner"]);
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    const out = w.output();
    const save = out.indexOf("some files are only there, such as results that Git ignores, and they are gone after these lines. Copy what you need first:");
    expect(save).toBeGreaterThan(-1);
    expect(out).toContain("docker cp lunafold-machine:/Users old-users; docker cp lunafold-machine:/work old-work");
    for (const takes of ["compose.yaml down", "docker rm ", "docker volume rm"]) expect(out.indexOf(takes)).toBeGreaterThan(save);
  });
});

describe("what still opens the hub", () => {
  it("without --purge the keys of this Mac stay, and the words say so; another account has its own command", async () => {
    for (const [args, stays] of [[[], true], [["--purge"], false]] as const) {
      const w = new World();
      await w.init();
      w.prompt.on(/^Remove /, true);
      w.out.length = 0;
      await w.uninstall([...args]);
      expect(w.output()).toContain("Your hub still lets this Mac in. To end that,");
      expect(w.output().includes("Until then the keys that stay in ~/.lunafold are enough to get in. `npx lunafold uninstall --purge` removes them.")).toBe(stays);
      expect(w.output().includes("To set up in another Cloudflare account instead: `npx lunafold init --new`. `npx lunafold` alone goes back into this hub.")).toBe(stays);
    }
  });

  const RECORD = `${HOME}/.lunafold/setup-state.json`;
  it.each([[[]], [["--purge"]]])("out of an older workspace it names a new hub and what the old one keeps, and no way back, with %j", async (args) => {
    for (const passkey of [1, undefined]) {
      const w = new World();
      await w.init();
      const s = w.state() as { done: Record<string, unknown> };
      delete s.done.trust;
      w.fs.writeSync(RECORD, JSON.stringify({ ...s, done: { ...s.done, passkey } }), 0o600);
      w.prompt.on(/^Remove /, true);
      w.out.length = 0;
      await w.uninstall(args);
      expect(w.output()).toContain("To set Lunafold up again: `npx lunafold init --new`. That makes a new hub, and this one keeps your older versions and deleted files until you delete it.");
      expect(w.output()).not.toContain("goes back into this hub");
    }
  });

  it("one that was cut after it had taken the hooks out does not say later that they stay", async () => {
    const w = new World();
    await w.init();
    w.prompt.on(/^Remove /, true);
    const remove = w.fs.remove.bind(w.fs);
    let then = "";
    w.fs.remove = async (path: string) => {
      if (path === dirname(BIN)) then = w.fs.text(RECORD) ?? "";
      return remove(path);
    };
    w.out.length = 0;
    await w.uninstall();
    expect(w.output()).toContain("Removed the hooks for Claude Code.");
    w.fs.writeSync(RECORD, then, 0o600); // the program is gone, and nothing after that was written down
    w.out.length = 0;
    await w.uninstall();
    expect(w.output()).not.toContain("the hooks for Claude Code stay");
  });

  it("after the wrong account: the command that it names makes a hub of its own", async () => {
    const w = new World();
    await w.init();
    const first = w.hub;
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    await w.init(["--new"]);
    expect(w.hub).not.toBe(first);
  });
});
