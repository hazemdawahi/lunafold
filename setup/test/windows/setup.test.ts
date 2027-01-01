// The whole of setup on a Windows PC: the first run, a run again, an update, and the uninstall that leaves a PC as it was.
import { expect, describe, it, vi } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { CLAUDE, look, sam } from "../helpers/sam.ts";
import { saved } from "../helpers/saved.ts";
import { CHOSEN, inside, lookOnPc, onPc, onWindowsHere, PC_BIN, PC_DIR, SID, WindowsPc } from "../helpers/windows-pc.ts";
import { World } from "../helpers/world.ts";

vi.mock("node:path", () => import("./paths.ts"));
onWindowsHere();

const PROGRAMS = ["lunafold.exe", "lunafoldw.exe"].map((name) => inside(`${PC_BIN}\\${name}`));
const RUN = "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run";
const pcOf = (w = new World()): WindowsPc => new WindowsPc(sam(w));
/** Every file of the person's home folder. */
const home = ({ w }: WindowsPc) => Object.fromEntries([...w.fs.files].filter(([path]) => path.startsWith("/Users/")).map(([path, f]) => [path, new TextDecoder().decode(f.data)]));
const stop = (work: Promise<unknown>) => work.then(() => expect.fail("it did not stop"), (e: unknown) => e);

describe("the first run", () => {
  it("has the screens of a Mac and asks nothing", () =>
    saved("windows-pc", async (w) => {
      const pc = new WindowsPc(w);
      expect(await w.run()).toBe(0);
      expect(w.prompt.asked).toEqual([]);
      expect(w.downloaded.some((url) => url.endsWith("windows-amd64.tar.gz"))).toBe(true);
      expect([pc.runs, pc.task, w.hooksInstalled]).toEqual([true, true, 1]);
      expect(pc.registry[RUN]?.Lunafold).toBe(`"${PC_BIN}\\lunafoldw.exe" daemon --supervise`);
      expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
      for (const path of PROGRAMS) expect(w.fs.files.has(path)).toBe(true);
      // A key goes to a program only on its stdin.
      expect(JSON.stringify(w.exec.ran)).not.toMatch(/lf[a-z]_/);
      expect(w.text).not.toMatch(/\bnpx (?!lunafold@)|\bMac\b|~\/|Keychain/);
      const first = w.text;
      const { length } = w.out;
      expect(await w.run()).toBe(0);
      expect(w.out.slice(length).filter((line) => !line.startsWith(".. "))).toEqual(["Lunafold 0.4.0", `ok Lunafold is set up here: C:\\Users\\owner\\dev, ${w.hubUrl}`]);
      w.text = first;
    }));

  it("as people get it (launch.md)", () =>
    saved("launch-first-pc", async (w) => {
      new WindowsPc(w);
      for (const name of ["LUNAFOLD_SESSIONS", "LUNAFOLD_TEST_HOOKS", "LUNAFOLD_AWAKE"]) delete w.env[name];
      expect(await w.run()).toBe(0);
      expect([w.prompt.asked, w.hooksInstalled]).toEqual([[], 0]);
    }));

  it("takes the archive of the PC's own processor", async () => {
    const pc = pcOf();
    pc.arm();
    await pc.w.init();
    expect(pc.w.downloaded.filter((url) => url.includes("windows"))).toEqual([expect.stringMatching(/windows-arm64\.tar\.gz$/)]);
  });

  it("says that the other computers can run commands here, and what a PC needs for it", async () => {
    const pc = pcOf();
    await pc.w.init();
    const line = "Your other computers can run commands here. While this PC sleeps they cannot. Set it to never sleep while plugged in: Settings, System, Power.";
    expect(pc.w.out).toContain(line);
    pc.w.fs.writeSync(inside(`${PC_DIR}\\config.json`), JSON.stringify({ ...JSON.parse(pc.w.fs.text(inside(`${PC_DIR}\\config.json`)) ?? ""), runJobs: false }));
    pc.w.fs.writeSync(inside(`${PC_DIR}\\setup-state.json`), JSON.stringify({ ...pc.w.state(), lastLines: { here: false } }));
    const from = pc.w.out.length;
    await pc.w.init();
    const again = pc.w.out.slice(from).join("\n");
    expect(again).toContain("Your other computers cannot run commands here. To allow it: `lunafold jobs on` in a new window");
    expect(again).not.toContain("never sleep");
  });

  it("--dry-run changes nothing, and npm's line names no `/dev/null`: a PC has none", async () => {
    const pc = pcOf();
    const files = new Map(pc.w.fs.files);
    await pc.w.init(["--dry-run"]);
    expect(pc.w.fs.files).toEqual(files);
    expect(pc.w.output()).toContain("--userconfig <empty file> --globalconfig <empty file>");
  });

  it("leaves `Path` alone with --no-modify-path, and says what to add", async () => {
    const pc = pcOf();
    await pc.w.init(["--no-modify-path"]);
    expect(pc.registry["HKCU\\Environment"]?.Path).not.toContain("lunafold");
    expect(pc.w.output()).toContain(`add this folder to your \`Path\` in Windows' settings:\n  ${PC_BIN}`);
    expect(pc.w.output()).not.toContain("one folder in your `Path`");
  });

  it("says what the person can type: this window knows no `lunafold`, and an agent's installer can leave `Path` alone", async () => {
    const last = async (change: (pc: WindowsPc) => void, args: string[] = []) => {
      const pc = pcOf();
      change(pc);
      await pc.w.init(args);
      return pc.w.out.filter((line) => /^Next: |You can use|Sign in later/.test(line)).join("\n");
    };
    const unknown = (pc: WindowsPc) => void delete pc.w.onPath.claude;
    const silent = (pc: WindowsPc) => void (pc.w.online = () => false);
    const without = (pc: WindowsPc) => (delete pc.w.env.LUNAFOLD_SESSIONS, unknown(pc));
    expect(await last(without)).toBe("Next: work in C:\\Users\\owner\\dev as always. It syncs by itself.");
    const meanwhile = ".. Making your hub. You can use `claude` in another window.\n";
    expect(await last(() => undefined)).toBe(`${meanwhile}Next: type \`claude\` here and ask something. Your dashboard shows the reply.`);
    expect(await last(unknown)).toBe("Next: open a new window, run `cd C:\\Users\\owner\\dev`, type `lunafold claude` and ask something. Your dashboard shows the reply.");
    expect(await last(unknown, ["--no-modify-path"])).toContain(`type \`${PC_BIN}\\lunafold.exe claude\` and ask`);
    expect(await last(silent)).toBe(`${meanwhile}Next: run \`lunafold doctor\` in a new window. It says what is wrong.`);
    expect(await last(silent, ["--no-modify-path"])).toBe(`${meanwhile}Next: run \`${PC_BIN}\\lunafold.exe doctor\`. It says what is wrong.`);
    const signedOut = (path: string) => (pc: WindowsPc) => {
      pc.w.firstLook = look([{ ...CLAUDE, state: "signed_out", signIn: { program: onPc("~/.local/bin/claude.exe"), args: ["auth", "login"] } }]);
      pc.w.firstLook = lookOnPc(pc.w.firstLook);
      pc.w.env.Path += path;
      pc.w.prompt.interactive = false;
    };
    expect(await last(signedOut(""), ["--folder", onPc("~/dev")])).toContain("Sign in later: `C:\\Users\\owner\\.local\\bin\\claude.exe auth login`");
    expect(await last(signedOut(";c:\\users\\owner\\.LOCAL\\bin\\"), ["--folder", onPc("~/dev")])).toContain("Sign in later: `claude auth login`");
  });

  it("names WSL once, where a PC has no agent and a Linux in it", async () => {
    for (const [agents, wsl, said] of [[[], true, true], [[], false, false], [[CLAUDE], true, false]] as const) {
      const pc = pcOf();
      if (wsl) pc.wsl();
      pc.w.firstLook = lookOnPc(look([...agents]));
      await pc.w.init();
      const lines = pc.w.out.filter((line) => line.includes("WSL"));
      expect(lines).toHaveLength(said ? 1 : 0);
      if (said) expect(lines[0]).toMatch(/Lunafold does not sync folders in WSL\. Are your projects there\? Move them to a folder on this PC's own drive, such as C:\\Users\\\S+\\dev\./);
    }
  });
});

describe("a PC that cannot have it", () => {
  const release = (pc: WindowsPc, name: string, sum?: string) => {
    if (sum === undefined) delete pc.w.digests.archives[name];
    else pc.w.digests.archives[name] = sum;
  };
  it.each<[string, (pc: WindowsPc) => void, string]>([
    ["this version has no signed program", (pc) => release(pc, "lunafold-1.2.3-windows-amd64.tar.gz"), "This version of Lunafold is not there for Windows yet."],
    ["another processor", (pc) => void ((pc.registry["HKLM\\SYSTEM\\CurrentControlSet\\Control\\Session Manager\\Environment"] = {}), (pc.w.sys.arch = "ia32")), "Lunafold needs a PC with a 64-bit processor"],
    ["a profile that roams", (pc) => void (pc.roams = true), "Your Windows profile moves between PCs"],
    ["an old Windows", (pc) => void (pc.w.sys.osRelease = "10.0.17134"), "Lunafold needs Windows 11, or Windows 10"],
  ])("%s: it stops before anything is changed", async (_name, change, what) => {
    const pc = pcOf();
    change(pc);
    const [files, outside] = [home(pc), pc.outsideFiles()];
    expect(await stop(pc.w.init())).toMatchObject({ code: "unsupported_platform", message: expect.stringContaining(what) });
    expect(home(pc)).toEqual(files);
    expect(pc.outsideFiles()).toEqual(outside);
    expect([pc.w.downloaded, pc.w.cf.calls, pc.w.fs.writes]).toEqual([[], [], []]);
  });

  it("a program with another hash is not installed", async () => {
    const pc = pcOf();
    release(pc, "lunafold-1.2.3-windows-amd64.tar.gz", "0".repeat(64));
    expect(await stop(pc.w.init())).toMatchObject({ code: "digest_mismatch" });
    expect(PROGRAMS.filter((path) => pc.w.fs.files.has(path))).toEqual([]);
  });

  it("a program that Windows does not let start: it stops before a hub is made for it, and the same command goes on", async () => {
    const pc = pcOf();
    pc.blocks = true;
    const blocked = { code: "program_blocked", message: "Windows did not let Lunafold's program start.", hint: expect.stringContaining("Protection history") };
    expect(await stop(pc.w.init())).toMatchObject(blocked);
    // Now it is taken away as well: nothing says so but the next start of it.
    pc.blocks = false;
    const { onExec } = pc.w;
    pc.w.onExec = (r) => {
      if (r.args[0] === "version") pc.w.fs.files.delete(PROGRAMS[0] as string);
      return onExec(r);
    };
    expect(await stop(pc.w.init())).toMatchObject(blocked);
    expect([pc.w.cf.calls, pc.w.cf.deployCalls]).toEqual([[], []]);
    pc.w.onExec = onExec;
    await pc.w.init();
    expect(pc.w.output()).toContain("(full) setup is done.");
  });

  it("Smart App Control stops Cloudflare's tool: it says so, and what helps", async () => {
    const pc = pcOf();
    pc.w.toolStarts = false;
    expect(await stop(pc.w.init())).toMatchObject({ code: "cloudflare_tool_missing", why: "it does not start on this computer." });
    pc.smartAppControl(1);
    expect(await stop(pc.w.init())).toMatchObject({
      code: "cloudflare_tool_missing",
      why: "Smart App Control of Windows is on and blocks a part of it.",
      hint: "set up Lunafold on another computer. This one can join when Smart App Control is off in Windows Security.",
    });
  });

  it("Smart App Control stops only what is not signed", async () => {
    const pc = new WindowsPc(sam(), { signed: false }).release(0);
    pc.smartAppControl(1);
    expect(await stop(pc.w.init())).toMatchObject({ code: "app_control" });
    expect(PROGRAMS.filter((path) => pc.w.fs.files.has(path))).toEqual([]);
    pc.release();
    await pc.w.init();
    expect(PROGRAMS.every((path) => pc.w.fs.files.has(path))).toBe(true);
  });

  it.each([
    ["disk", "~/OneDrive/dev", "is not in an ordinary folder on a disk of this PC."],
    ["library", "~/AppData/dev", "belongs to Windows and your apps"],
  ] as const)("a folder that is refused, %s: one fix", async (why, path, what) => {
    const pc = pcOf();
    pc.w.fs.mkdirSync(inside(onPc(path)));
    pc.w.firstLook = lookOnPc(look([CLAUDE], [], { refused: { path: inside(onPc(path)), why } }));
    expect(await stop(pc.w.init(["--folder", onPc(path)]))).toMatchObject({ code: "folder_invalid", message: expect.stringContaining(what), hint: expect.stringContaining("--folder <path>") });
    expect(pc.w.cf.deployCalls).toEqual([]);
  });
});

describe("an update", () => {
  it("replaces programs that run, and the next run takes the old ones away", async () => {
    const pc = pcOf();
    await pc.w.init();
    pc.open.add(PROGRAMS[0] as string);
    pc.w.publish("1.3.0");
    pc.release();
    await pc.w.init();
    for (const path of PROGRAMS) expect(pc.w.fs.text(path)).toContain("1.3.0");
    const old = () => [...pc.w.fs.files.keys()].filter((path) => path.includes(".old-")).sort();
    // The daemon ended for its new version, the window did not.
    expect(old()).toEqual([expect.stringContaining("lunafold.exe.old-"), expect.stringContaining("lunafoldw.exe.old-")]);
    expect(pc.runs).toBe(true);
    pc.open.clear();
    await pc.w.init();
    expect(old()).toEqual([]);
    expect(pc.w.output()).toContain("Updating from 1.2.3 to 1.3.0.");
  });

  it("that is not there for Windows yet leaves the one that is here at work", async () => {
    const pc = pcOf();
    await pc.w.init();
    pc.w.publish("1.3.0");
    expect(await stop(pc.w.init())).toMatchObject({
      code: "unsupported_platform",
      message: "This version of Lunafold is not there for Windows yet. The one that you have goes on working.",
      hint: "wait for the next release, then run `npx lunafold@latest`",
    });
    expect(pc.runs).toBe(true);
    for (const path of PROGRAMS) expect(pc.w.fs.text(path)).toContain("1.2.3");
  });

  it("puts a program that is gone back in its place", async () => {
    const pc = pcOf();
    await pc.w.init();
    // It ended, and a virus scanner took it.
    pc.stopped();
    pc.w.fs.files.delete(PROGRAMS[1] as string);
    await pc.w.init();
    expect(PROGRAMS.every((path) => pc.w.fs.files.has(path))).toBe(true);
  });
});

describe("a run that is cut", () => {
  // Each time one more of them works: the run after it goes on from there.
  it.each(["startup add", "daemon start --quiet"])("at `lunafold %s`", async (line) => {
    const pc = pcOf();
    const { onExec } = pc.w;
    pc.w.onExec = (r) => (r.args.join(" ") === line ? { code: 1, stderr: "access is denied" } : onExec(r));
    expect(await stop(pc.w.init())).toMatchObject({ code: "service_failed" });
    pc.w.onExec = onExec;
    await pc.w.init();
    expect(pc.w.output()).toContain("(full) setup is done.");
    expect([pc.runs, pc.task]).toEqual([true, true]);
    expect(pc.w.cf.workers.size).toBe(1);
  });

  it("between the two programs: neither counts as installed", async () => {
    const pc = pcOf();
    pc.w.fs.fault("rename", `${PROGRAMS[0]}.new-${pc.w.t}`, "EIO");
    const write = pc.w.fs.writeFileAtomic.bind(pc.w.fs);
    pc.w.fs.writeFileAtomic = async (path, data, mode) => {
      if (path.startsWith(`${PROGRAMS[0]}.new-`)) throw Object.assign(new Error("EIO: write"), { code: "EIO" });
      await write(path, data, mode);
    };
    await stop(pc.w.init());
    expect(PROGRAMS.map((path) => pc.w.fs.files.has(path))).toEqual([false, true]);
    pc.w.fs.writeFileAtomic = write;
    pc.w.fs.faults.clear();
    await pc.w.init();
    expect(PROGRAMS.every((path) => pc.w.fs.files.has(path))).toBe(true);
  });
});

describe("the uninstall", () => {
  const yes = (pc: WindowsPc) => (pc.w.prompt.on(/^Remove /, true), pc);
  /** What others have beside it. */
  const others = (pc: WindowsPc) => {
    pc.w.fs.writeSync(inside(onPc("~/.claude/settings.json")), '{ "hooks": {} }\n');
    pc.w.fs.writeSync(inside(onPc("~/dev/app/README.md")), "mine\r\n");
    return pc;
  };

  it("leaves the PC as it was before, and can run twice", async () => {
    const pc = yes(others(pcOf()));
    const [files, outside] = [home(pc), pc.outsideFiles()];
    await pc.w.init();
    expect(pc.outsideFiles()).not.toEqual(outside);
    await pc.w.uninstall(["--purge"]);
    expect(home(pc)).toEqual(files);
    expect(pc.outsideFiles()).toEqual(outside);
    expect([pc.runs, pc.w.fs.isDir(inside(PC_DIR))]).toEqual([false, false]);
    expect(pc.w.output()).toContain("npx wrangler delete --name");
    expect(pc.w.output()).not.toMatch(/CLOUDFLARE_ACCOUNT_ID=|stays in Windows Credential Manager/);
    // Its key is gone, and it stands in the list all the same.
    expect(pc.w.output()).toContain("Your hub still lists this PC. To end that, run this on another computer of yours: `lunafold remove ");
    expect(pc.w.output()).not.toContain("still lets");
    await pc.w.uninstall(["--purge"]);
    expect(pc.w.output()).toContain("There was nothing of Lunafold to remove on this computer.");
  });

  it("without --purge the key of the list stays, and with it this PC gets in again: the words say so", async () => {
    const pc = yes(others(pcOf()));
    await pc.w.init();
    await pc.w.uninstall();
    expect(pc.w.output()).toContain("Your hub still lets this computer in. To end that, run this on another computer of yours: `lunafold remove ");
    expect(pc.w.output()).not.toContain("still lists");
  });

  it("without --purge it keeps only its own notes", async () => {
    const pc = yes(others(pcOf()));
    const outside = pc.outsideFiles();
    await pc.w.init();
    await pc.w.uninstall();
    expect(pc.outsideFiles()).toEqual(outside);
    expect(Object.keys(home(pc)).filter((path) => path.startsWith(inside(PC_DIR))).sort()).toEqual([inside(`${PC_DIR}\\config.json`), inside(`${PC_DIR}\\setup-state.json`)]);
  });

  // A virus scanner or a hand took them, or Windows does not let them start: neither `daemon stop` nor `startup remove` can run.
  it.each<[string, (pc: WindowsPc) => void]>([
    ["is gone", (pc) => PROGRAMS.forEach((path) => pc.w.fs.files.delete(path))],
    ["may not start", (pc) => void (pc.blocks = true)],
  ])("takes the start away itself when the program %s", async (_, change) => {
    const pc = yes(pcOf());
    const outside = pc.outsideFiles();
    await pc.w.init();
    pc.registry[CHOSEN] = { Lunafold: Uint8Array.of(3) };
    pc.stopped();
    change(pc);
    await pc.w.uninstall(["--purge"]);
    expect({ ...pc.outsideFiles(), hooks: 0 }).toEqual({ ...outside, registry: { ...outside.registry, [CHOSEN]: {} } });
    expect(pc.w.fs.isDir(inside(PC_DIR))).toBe(false);
    if (!pc.blocks) expect(pc.w.output()).toContain("Lunafold's program is gone, so the hooks for Claude Code stay.\nRemove the lunafold entries");
  });

  it("goes on without a task that only an administrator may delete, and names it", async () => {
    const pc = yes(pcOf());
    await pc.w.init();
    pc.taskOfAdmin = true;
    await pc.w.uninstall(["--purge"]);
    expect([pc.task, pc.w.keychain.size, pc.w.hooksUninstalled, pc.w.fs.isDir(inside(PC_DIR))]).toEqual([true, 0, 1, false]);
    expect(pc.w.output()).toContain(`It does nothing without the program:\n  the scheduled task Lunafold-${SID}: delete it in Task Scheduler, opened as administrator`);
  });

  it("takes the keys of agents only with --purge, and says that they stay", async () => {
    const pc = yes(pcOf());
    await pc.w.init();
    pc.w.keychain.set("agent-key-opencode-OPENAI_API_KEY", "of the person");
    await pc.w.uninstall();
    expect([...pc.w.keychain.keys()]).toEqual(["agent-key-opencode-OPENAI_API_KEY"]);
    expect(pc.w.output()).toContain("A key that you gave an agent stays in Windows Credential Manager.");
    await pc.w.uninstall(["--purge"]);
    expect(pc.w.keychain.size).toBe(0);
  });

  it("ends with an error while a program still runs, and the same command finishes it", async () => {
    const pc = yes(pcOf());
    const outside = pc.outsideFiles();
    await pc.w.init();
    pc.open.add(PROGRAMS[0] as string);
    const before = pc.w.t;
    expect(await stop(pc.w.uninstall(["--purge"]))).toMatchObject({
      code: "program_runs",
      message: "lunafold.exe still runs, so it is still here.",
      hint: expect.stringMatching(/^close every agent .*or sign out of Windows and in again\./),
    });
    expect(pc.w.t - before).toBeGreaterThan(DEFAULTS.setupProgramsEndMs / 2);
    // All else is gone.
    expect(Object.keys(home(pc)).filter((path) => path.startsWith(inside(PC_DIR)))).toEqual([PROGRAMS[0]]);
    expect(pc.outsideFiles()).toEqual(outside);
    pc.open.clear();
    await pc.w.uninstall(["--purge"]);
    expect(pc.w.fs.isDir(inside(PC_DIR))).toBe(false);
  });

  it("changes nothing while a command of another computer runs here", async () => {
    const pc = yes(pcOf());
    await pc.w.init();
    const before = [home(pc), pc.outsideFiles(), pc.runs];
    pc.w.runningJobs = [{ id: "job_1", name: "train.py" }];
    pc.w.prompt.asked.length = 0;
    expect(await stop(pc.w.uninstall(["--purge"]))).toMatchObject({
      code: "program_runs",
      message: "train.py still runs on this PC.",
      hint: "wait for it, or stop it: `lunafold stop job_1`. Then run the same command again.",
    });
    expect([home(pc), pc.outsideFiles(), pc.runs]).toEqual(before);
    expect(pc.w.prompt.asked).toEqual([]);
    pc.w.runningJobs = [];
    await pc.w.uninstall(["--purge"]);
    expect(pc.w.fs.isDir(inside(PC_DIR))).toBe(false);
  });

  it("says how to delete a key that Windows did not let go", async () => {
    const pc = yes(pcOf());
    await pc.w.init();
    const { onExec } = pc.w;
    pc.w.onExec = (r) => (r.cmd.endsWith("cmdkey.exe") ? { code: 1 } : onExec(r));
    await pc.w.uninstall();
    expect(pc.w.output()).toContain("cmdkey /delete:lunafold:device-token");
  });
});
