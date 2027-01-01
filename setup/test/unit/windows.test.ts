import { describe, expect, it } from "vitest";
import type { Ctx } from "../../src/context.ts";
import { DEFAULTS } from "../../src/contract.ts";
import { SetupError } from "../../src/errors.ts";
import type { Io } from "../../src/io/types.ts";
import {
  appControlOn,
  endTree,
  hasWsl,
  nativeArch,
  openLink,
  placeProgram,
  profileRoams,
  regValue,
  replaceHeld,
  takeKeys,
  takeOldPrograms,
  takePrograms,
  win32,
} from "../../src/io/windows.ts";
import { cleanWindowsPath } from "../../src/lib/clean-path.ts";
import * as windows from "../../src/lib/windows.ts";
import { platformOf } from "../../src/platform/index.ts";
import { argvOf, fakeClock, fakeDisk, fakePc, fakeProgram, PC_ENV } from "../helpers/fake-windows.ts";

const {
  carriesSignature,
  isWindowsProgram,
  npmByNode,
  startOf,
  tooOld,
  whichOnWindows,
  windowsEnv,
  windowsName,
  windowsVar,
} = windows;

const HOME = "C:\\Users\\John Smith";
const NPM = `${HOME}\\AppData\\Roaming\\npm`;
const BIN = `${HOME}\\.lunafold\\bin`;
const NODE = "C:\\Program Files\\nodejs";
const PATHEXT = ".COM;.EXE;.BAT;.CMD;.VBS;.JS;.MSC";
/** Windows tells no two names apart by case. */
const files = (...all: string[]) => (p: string) => all.some((f) => f.toLowerCase() === p.toLowerCase());
const failure = (work: () => unknown): SetupError => {
  try {
    work();
  } catch (e) {
    if (e instanceof SetupError) return e;
  }
  throw new Error("it was no SetupError");
};

describe("finding a program", () => {
  const path = `${NPM};"${NODE}"`;

  it("takes the first folder, and in it the order of PATHEXT", () => {
    const here = files(`${NPM}\\npm`, `${NPM}\\npm.cmd`, `${NPM}\\npm.exe`, `${NODE}\\npm.com`);
    expect(whichOnWindows("npm", path, PATHEXT, here)?.toLowerCase()).toBe(`${NPM}\\npm.exe`.toLowerCase());
    expect(whichOnWindows("npm", path, ".CMD;.EXE", here)).toBe(`${NPM}\\npm.cmd`);
    expect(whichOnWindows("NPM.CMD", path, PATHEXT, here)).toBe(`${NPM}\\NPM.CMD`);
    expect(whichOnWindows("npm.com", path, PATHEXT, here)).toBe(`${NODE}\\npm.com`);
  });

  it.each([
    ["a script for a Unix shell", "npm", path, files(`${NPM}\\npm`)],
    ["a script that only a shell opens", "tool", path, files(`${NPM}\\tool.js`, `${NPM}\\tool.vbs`)],
    ["the folder it stands in", "npm", ".;;npm;\\", files("npm.exe", ".\\npm.exe")],
    ["no Path", "npm", undefined, () => true],
  ])("is not fooled by %s", (_name, cmd, where, isFile) => {
    expect(whichOnWindows(cmd, where, PATHEXT, isFile)).toBeNull();
  });

  it("knows the usual endings without PATHEXT, and a full path", () => {
    expect(whichOnWindows("git", NODE, undefined, files(`${NODE}\\git.exe`))).toBe(`${NODE}\\git.exe`);
    expect(whichOnWindows(`${NPM}\\codex`, undefined, PATHEXT, files(`${NPM}\\codex.cmd`))).toBe(`${NPM}\\codex.cmd`);
  });

  it("reads a variable in any case", () => {
    expect(windowsVar({ Path: "x" }, "PATH")).toBe("x");
    expect(windowsVar({ PATH: undefined, Path: "x" }, "PATH")).toBe("x");
    expect(windowsVar({}, "PATH")).toBeUndefined();
  });
});

describe("starting a program", () => {
  it("starts a real program as it is, whatever its arguments hold", () => {
    const args = ['a "b"', "50% & more", "^"];
    expect(startOf("C:\\Tom & Jerry\\git.exe", args, PC_ENV)).toEqual({ file: "C:\\Tom & Jerry\\git.exe", args, verbatim: false });
  });

  it.each([["tool.cmd"], ["tool.BAT"], ["tool.cmd. "]])("starts %s through cmd.exe, and every word arrives", (name) => {
    const words = ["--prefix", `${HOME}\\my project (1)`, "C:\\", "C:\\a b\\\\", "", "it's", "a;b,c=d"];
    const { file, args, verbatim } = startOf(`${NPM}\\${name}`, words, PC_ENV);
    expect([file, verbatim, args.slice(0, 3)]).toEqual(["C:\\Windows\\System32\\cmd.exe", true, ["/d", "/s", "/c"]]);
    // With /s cmd.exe takes away the first and the last quote, and nothing else.
    const line = args[3] ?? "";
    expect([line.at(0), line.at(-1)]).toEqual(['"', '"']);
    expect(argvOf(line.slice(1, -1))).toEqual([`${NPM}\\${name}`, ...words]);
  });

  it.each(['"', "%", "!", "^", "&", "|", "<", ">", "\n", "\r", "\0"])("refuses the sign %j in a folder's name and in an argument", (sign) => {
    const inFolder = failure(() => startOf(`C:\\Users\\Tom${sign}Jerry\\npm.cmd`, [], PC_ENV));
    expect([inFolder.code, inFolder.message]).toEqual(["unsafe_command", "Setup cannot start npm.cmd safely: a sign in the name of its folder is a command to Windows."]);
    expect(inFolder.why).not.toMatch(/[\r\n\0]/);
    expect(failure(() => startOf(`${NPM}\\npm.cmd`, ["install", `a${sign}b`], PC_ENV)).code).toBe("unsafe_command");
  });

  it("finds npm's own script beside node.exe, so that no such sign matters", () => {
    const script = "D:\\R&D 100%\\nodejs\\node_modules\\npm\\bin\\npm-cli.js";
    expect(npmByNode("D:\\R&D 100%\\nodejs\\node.exe", files(script))).toBe(script);
    expect(npmByNode(`${NODE}\\node.exe`, () => false)).toBeNull();
  });

  it("ends the whole tree", async () => {
    const ran: [string, string[]][] = [];
    await endTree(4321, PC_ENV, async (file, args) => void ran.push([file, args]));
    expect(ran).toEqual([["C:\\Windows\\System32\\taskkill.exe", ["/pid", "4321", "/t", "/f"]]]);
  });
});

describe("a program's file", () => {
  it("is a program, not the text that npm can leave in its place", () => {
    expect(isWindowsProgram(fakeProgram())).toBe(true);
    expect(isWindowsProgram(new TextEncoder().encode("echo Error: claude native binary not installed."))).toBe(false);
    expect(isWindowsProgram(new Uint8Array())).toBe(false);
  });
});

describe("the variables of wrangler and npm", () => {
  it("hold what Windows needs, and never the person's own folders", () => {
    const owner = { ...PC_ENV, windir: "C:\\Windows", COMSPEC: "C:\\Windows\\System32\\cmd.exe", TEMP: "C:\\T", APPDATA: `${HOME}\\AppData\\Roaming`, USERPROFILE: HOME, CLOUDFLARE_API_TOKEN: "x" };
    expect(windowsEnv(owner, "C:\\T\\run")).toEqual({
      SystemRoot: "C:\\Windows",
      windir: "C:\\Windows",
      ComSpec: "C:\\Windows\\System32\\cmd.exe",
      TEMP: "C:\\T",
      USERPROFILE: "C:\\T\\run",
      APPDATA: "C:\\T\\run\\AppData\\Roaming",
      LOCALAPPDATA: "C:\\T\\run\\AppData\\Local",
    });
  });
});

describe("the Path that stays", () => {
  const clean = (path: string | undefined, linked?: string, real = (p: string) => p) => cleanWindowsPath(path, "C:\\Windows", linked, real);

  it("loses what npm and npx put in front, and what depends on a folder", () => {
    const npms = [`${HOME}\\AppData\\Local\\npm-cache\\_npx\\ab12\\node_modules\\.bin`, `${HOME}\\dev\\app\\NODE_MODULES\\.bin\\`, `${NODE}\\node_modules\\npm\\node_modules\\@npmcli\\run-script\\lib\\node-gyp-bin`];
    const own = [NODE, "C:\\Windows\\system32", "\\\\server\\tools", "C:\\a\\node_modules\\tool\\bin"];
    expect(clean([...npms, "", ".", "tools", "\\tools", "C:tools", ...own].join(";"))).toBe(own.join(";"));
  });

  it("loses every folder inside the linked one, in any case and by where a link leads", () => {
    const real = (p: string) => p.replace(/^D:\\link/i, `${HOME}\\dev`);
    const path = `c:\\users\\JOHN SMITH\\Dev\\bin;D:\\link\\tools;${HOME}\\dev-tools;${HOME}/dev/x;${NODE}`;
    expect(clean(path, `${HOME}\\dev\\`, real)).toBe(`${HOME}\\dev-tools;${NODE}`);
    expect(clean(path, "D:\\link", real)).toBe(`${HOME}\\dev-tools;${NODE}`);
  });

  it("is never empty", () => {
    for (const path of [undefined, "", ".;x"]) expect(clean(path)).toBe("C:\\Windows\\System32;C:\\Windows");
  });
});

describe("the PC", () => {
  it.each([
    ["10.0.17763", "Windows 10", true],
    ["10.0.19045", "Windows 10", true],
    ["10.0.26100", "Windows 11", true],
    ["10.0.17134", "Windows 10", false],
    ["6.1.7601", "Windows 10", false],
    ["10.0", "Windows 10", false],
  ])("%s", (release, name, fits) => {
    expect(tooOld(release) === null).toBe(fits);
    if (fits) expect(windowsName(release)).toBe(name);
  });

  it.each([
    ["ARM64", "arm64"],
    ["AMD64", "amd64"],
    ["x86", null],
  ])("has the processor that Windows names: %s", async (said, arch) => {
    const pc = fakePc({ registry: { "HKLM\\SYSTEM\\CurrentControlSet\\Control\\Session Manager\\Environment": { PROCESSOR_ARCHITECTURE: said } } });
    // As x64 Node on an Arm PC sees it.
    expect(await nativeArch({ exec: pc.exec, env: { ...PC_ENV, PROCESSOR_ARCHITECTURE: "AMD64" } })).toBe(arch);
    expect(pc.ran[0]?.cmd).toBe("C:\\Windows\\System32\\reg.exe");
    expect(pc.ran[0]?.opts.reads).toBe(true);
  });

  it("does not guess a processor when Windows gives no answer", async () => {
    expect(await nativeArch(fakePc())).toBeNull();
  });

  it("reads a value with spaces, and not one whose name only begins alike", async () => {
    const pc = fakePc({ registry: { K: { InstallPath: "C:\\Program Files\\Git", InstallPathOld: "no" } } });
    expect(await regValue(pc, "K", "InstallPath")).toBe("C:\\Program Files\\Git");
    expect(await regValue(pc, "K", "Install")).toBeNull();
  });

  it.each([
    [1, true],
    [2, false],
    [0, false],
    [undefined, false],
  ])("Smart App Control in state %s", async (state, on) => {
    const policy: Record<string, number> = state === undefined ? {} : { VerifiedAndReputablePolicyState: state };
    expect(await appControlOn(fakePc({ registry: { "HKLM\\SYSTEM\\CurrentControlSet\\Control\\CI\\Policy": policy } }))).toBe(on);
  });

  it("tells a signed program from one that is not", () => {
    for (const bits of [32, 64] as const) {
      expect(carriesSignature(fakeProgram({ bits, signature: 5000 }))).toBe(true);
      expect(carriesSignature(fakeProgram({ bits }))).toBe(false);
    }
    expect(carriesSignature(fakeProgram({ signature: 5000 }).subarray(0, 0x90))).toBe(false);
    expect(carriesSignature(new Uint8Array(2))).toBe(false);
  });

  it.each([
    [{ stdout: "2\r\n" }, true],
    [{ stdout: "0\r\n" }, false],
    [{ stdout: "" }, false],
    [{ code: 1, stdout: "2\r\n" }, false],
  ])("a profile that roams: %j", async (answer, roams) => {
    const pc = fakePc({ runs: () => answer });
    expect(await profileRoams(pc)).toBe(roams);
    // A double quote would need quoting on its way through two readers.
    expect(pc.ran[0]?.args.join(" ")).not.toContain('"');
  });
});

describe("WSL", () => {
  it.each([
    [{}, false],
    [{ "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Lxss": { DefaultDistribution: "{0c1d}" } }, true],
  ])("%j", async (registry, there) => {
    expect(await hasWsl(fakePc({ registry }))).toBe(there);
  });
});

describe("opening a link", () => {
  it("gives it to Windows without a shell, `&` and all", async () => {
    const pc = fakePc();
    const link = "https://dash.cloudflare.com/oauth2/auth?a=1&b=%20^";
    expect(await openLink(pc, link)).toBe(true);
    expect(pc.ran.map((r) => [r.cmd, r.args])).toEqual([["C:\\Windows\\System32\\rundll32.exe", ["url.dll,FileProtocolHandler", link]]]);
  });

  it.each(["file:///C:/x.exe", "calc.exe", "https://a b", 'https://a"b', ""])("opens no %j", async (link) => {
    const pc = fakePc();
    expect(await openLink(pc, link)).toBe(false);
    expect(pc.ran).toEqual([]);
  });
});

describe("files that another program holds", () => {
  it.each(["EPERM", "EACCES", "EBUSY"])("tries a rename again after %s, each time later", async (code) => {
    const disk = fakeDisk({ a: "new", b: "old" });
    disk.held.set("b", { code, times: 3 });
    const clock = fakeClock();
    await replaceHeld(disk.rename, clock, "a", "b");
    expect(disk.files.get("b")).toBe("new");
    const first = DEFAULTS.windowsReplaceRetryMs;
    expect(clock.slept).toEqual([first, 2 * first, 4 * first]);
  });

  it("gives up in time with the error itself, and at once on any other", async () => {
    const disk = fakeDisk({ a: "new" });
    disk.held.set("b", { code: "EBUSY", times: 1_000 });
    const clock = fakeClock();
    await expect(replaceHeld(disk.rename, clock, "a", "b")).rejects.toMatchObject({ code: "EBUSY" });
    const waited = clock.slept.reduce((sum, ms) => sum + ms, 0);
    expect(waited).toBeLessThanOrEqual(DEFAULTS.windowsReplaceWaitMs);
    expect(waited).toBeGreaterThan(DEFAULTS.windowsReplaceWaitMs / 2);
    const other = fakeClock();
    await expect(replaceHeld(disk.rename, other, "none", "c")).rejects.toMatchObject({ code: "ENOENT" });
    expect(other.slept).toEqual([]);
  });
});

describe("putting the program in its place", () => {
  const [bin, background] = [`${BIN}\\lunafold.exe`, `${BIN}\\lunafoldw.exe`];
  const bytes = (text: string) => new TextEncoder().encode(text);

  it("puts a first one there", async () => {
    const disk = fakeDisk({});
    await placeProgram(disk, fakeClock(), bin, bytes("new"));
    expect([...disk.files]).toEqual([[bin, "new"]]);
  });

  it("moves one that runs aside, and takes it away the next time", async () => {
    const disk = fakeDisk({ [bin]: "old", [background]: "w", [`${BIN}\\lunafold.exe.txt`]: "mine" });
    const clock = fakeClock();
    const aside = `${bin}.old-${clock.now()}`;
    disk.held.set(aside, { code: "EPERM", times: 0 });
    await placeProgram(disk, clock, bin, bytes("new"));
    expect(disk.files.get(bin)).toBe("new");
    expect(disk.files.get(aside)).toBe("old");
    await takeOldPrograms(disk, BIN);
    expect(disk.files.has(aside)).toBe(true);
    disk.held.clear();
    await takeOldPrograms(disk, BIN);
    expect([...disk.files.keys()].sort()).toEqual([bin, `${BIN}\\lunafold.exe.txt`, background].sort());
  });

  it("leaves the old one in its place when the new one cannot go there", async () => {
    const disk = fakeDisk({ [bin]: "old" });
    const clock = fakeClock();
    const fresh = `${bin}.new-${clock.now()}`;
    const renamed = disk.rename;
    disk.rename = async (from, to) => {
      if (from === fresh) throw Object.assign(new Error("EPERM"), { code: "EPERM" });
      await renamed(from, to);
    };
    await expect(placeProgram(disk, clock, bin, bytes("new"))).rejects.toMatchObject({
      code: "program_held",
      message: "Another program holds lunafold.exe, so Lunafold could not be installed.",
      hint: "wait a minute, then run the same command again.",
    });
    expect([...disk.files]).toEqual([[bin, "old"]]);
  });
});

describe("taking the programs away", () => {
  const [bin, background] = [`${BIN}\\lunafold.exe`, `${BIN}\\lunafoldw.exe`];

  it("waits for one that is ending", async () => {
    const disk = fakeDisk({ [bin]: "a", [background]: "w", [`${bin}.old-7`]: "b" });
    disk.held.set(bin, { code: "EPERM", times: 0 });
    const clock = fakeClock();
    const { sleep } = clock;
    clock.sleep = async (ms) => {
      await sleep(ms);
      if (clock.slept.length === 3) disk.held.clear();
    };
    expect(await takePrograms(disk, clock, BIN)).toBeNull();
    expect([...disk.files.keys()]).toEqual([]);
    expect(clock.slept).toHaveLength(3);
  });

  it("names the one that still runs when its time is over, and only that one is left", async () => {
    const disk = fakeDisk({ [bin]: "a", [background]: "w" });
    disk.held.set(bin, { code: "EPERM", times: 0 });
    const clock = fakeClock();
    expect(await takePrograms(disk, clock, BIN)).toBe("lunafold.exe");
    expect([...disk.files.keys()]).toEqual([bin]);
    const waited = clock.slept.reduce((sum, ms) => sum + ms, 0);
    expect(waited).toBeLessThanOrEqual(DEFAULTS.setupProgramsEndMs);
    expect(waited).toBeGreaterThan(DEFAULTS.setupProgramsEndMs - 2 * DEFAULTS.cliPollIntervalMs);
  });

  it("does not call another error a program that runs", async () => {
    const disk = fakeDisk({ [bin]: "a" });
    disk.remove = async () => {
      throw Object.assign(new Error("EIO"), { code: "EIO" });
    };
    await expect(takePrograms(disk, fakeClock(), BIN)).rejects.toMatchObject({ code: "EIO" });
  });
});

describe("the keys", () => {
  const cmdkey = "C:\\Windows\\System32\\cmdkey.exe";
  it.each([
    [0, true],
    [1, false],
    [127, false],
  ])("this computer's goes by Windows' own program: status %i", async (code, ours) => {
    const pc = fakePc({ runs: () => ({ code }) });
    expect(await takeKeys(pc, false)).toEqual({ ours, stay: false });
    expect(pc.ran.map((r) => [r.cmd, r.args])).toEqual([[cmdkey, ["/list"]], [cmdkey, ["/delete:lunafold:device-token"]]]);
  });

  it("those of agents go only with all, and nobody else's ever", async () => {
    const list = ["lunafold:device-token", "lunafold:agent-key-opencode-OPENAI_API_KEY", "git:https://github.com", "my-lunafold-notes"].map((name) => `    Target: LegacyGeneric:target=${name}\r\n    Type: Generic\r\n`);
    const pc = fakePc({ runs: (r) => (r.args[0] === "/list" ? { stdout: list.join("\r\n") } : {}) });
    const deleted = () => pc.ran.splice(0).map((r) => r.args[0]).filter((arg) => arg !== "/list");
    expect(await takeKeys(pc, false)).toEqual({ ours: true, stay: true });
    expect(deleted()).toEqual(["/delete:lunafold:device-token"]);
    expect(await takeKeys(pc, true)).toEqual({ ours: true, stay: false });
    expect(deleted()).toEqual(["/delete:lunafold:agent-key-opencode-OPENAI_API_KEY", "/delete:lunafold:device-token"]);
  });
});

describe("the platform", () => {
  const bin = `${BIN}\\lunafold.exe`;
  const RUN = "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run";

  /** `runs` answers for lunafold.exe. */
  function world({ code = 0, modifyPath = true, there = false } = {}) {
    const run: Record<string, string> = there ? { Lunafold: "x" } : {};
    const pc = fakePc({
      registry: { [RUN]: run },
      runs: ({ args }) => {
        if (code === 0 && args[0] === "startup") run.Lunafold = "x";
        return { code, stderr: code === 0 ? "" : "Error: access is denied\r\n" };
      },
    });
    const disk = fakeDisk({});
    const io = { exec: pc.exec, fs: disk, sys: { env: PC_ENV } } as unknown as Io;
    const dir = `${HOME}\\.lunafold`;
    const ctx = { io, opts: { modifyPath }, state: {}, paths: { dir, bin, binDir: BIN, logsDir: `${dir}\\logs` } } as unknown as Ctx;
    const own = () => pc.ran.filter((r) => r.cmd === bin).map((r) => r.args.join(" "));
    return { service: win32.service(ctx), own, disk, run: `${dir}\\run` };
  }

  it("lets the program write its own start, and says whether that was new", async () => {
    const fresh = world();
    expect(await (await fresh.service).install("ignored")).toBe(true);
    expect(fresh.own()).toEqual(["startup add"]);
    const again = world({ there: true, modifyPath: false });
    expect(await (await again.service).install("ignored")).toBe(false);
    expect(again.own()).toEqual(["startup add --no-modify-path"]);
  });

  it("starts, stops and removes it", async () => {
    const { service, own } = world();
    const s = await service;
    await s.restart();
    await s.remove();
    expect(own()).toEqual(["daemon stop", "daemon start --quiet", "daemon stop", "startup remove"]);
  });

  it.each([
    ["nothing was chosen", undefined, true],
    ["it is on in Settings", new Uint8Array(12).fill(2, 0, 1), true],
    ["it is off in Settings", Uint8Array.of(3, 0, 0, 0, 0x6d, 0x2c, 0xb1, 9, 0x5e, 0x31, 0xdc, 1), false],
  ])("starts at sign-in: %s", async (_name, chosen, starts) => {
    const { exec } = fakePc({ registry: { "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Explorer\\StartupApproved\\Run": chosen ? { Lunafold: chosen } : {} } });
    const ctx = { io: { exec, sys: { env: PC_ENV } }, opts: {}, state: {}, paths: { bin, binDir: BIN } } as unknown as Ctx;
    expect(await (await win32.service(ctx)).startsAtLogin()).toBe(starts);
  });

  it("says what failed, but not when the program is gone", async () => {
    await expect((await world({ code: 1 }).service).start()).rejects.toMatchObject({
      code: "service_failed",
      message: "Lunafold does not run in the background.",
      why: "`lunafold daemon start --quiet` ended with status 1. access is denied",
    });
    const { service, disk } = world({ code: 127 });
    await expect((await service).remove()).resolves.toEqual([]);
    expect([...disk.files]).toEqual([]);
    await expect((await service).start()).rejects.toMatchObject({ code: "program_blocked", message: "Windows did not let Lunafold's program start." });
  });

  it("without its program, leaves the mark for the one that starts it again and again", async () => {
    const { service, disk, run } = world({ code: 127 });
    disk.files.set(run, "");
    await (await service).remove();
    expect(disk.files.has(`${run}\\supervisor.stop`)).toBe(true);
  });

  it("names the PC and its archive", async () => {
    const io = { sys: { osRelease: "10.0.26100", arch: "arm64" } } as unknown as Io;
    expect(await win32.line(io)).toBe("This computer: Windows 11, Arm64");
    expect(win32.archive("0.2.0", "arm64")).toBe("lunafold-0.2.0-windows-arm64.tar.gz");
    expect(win32.programs).toEqual(["lunafold.exe", "lunafoldw.exe"]);
    expect(platformOf({ sys: { platform: "win32" } })).toBe(win32);
  });
});

describe("the words for a PC", () => {
  const said = [
    windows.ROAMING,
    windows.noRelease(false),
    windows.noRelease(true),
    windows.APP_CONTROL,
    windows.NOT_64_BIT,
    windows.wrongDisk(`${HOME}\\OneDrive`),
    tooOld("10.0.17134"),
  ];

  it("say what happened and one fix, and never name a Mac", () => {
    for (const problem of said) {
      expect(problem?.what).toMatch(/\.$/);
      expect(problem?.fix).toBeTruthy();
    }
    const all = JSON.stringify([said, win32.keyStays(true, true), win32.tokenPlace, win32.thisComputer]);
    expect(all).not.toMatch(/\bMac\b|Keychain|launchd|\u2014/);
  });
});
