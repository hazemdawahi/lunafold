// What setup asks of a Windows PC, and what it does there. What needs no PC is in lib/windows.ts.
import { win32 as paths32 } from "node:path";
import { KEYCHAIN } from "../constants-keychain.ts";
import { type Arch, DEFAULTS } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { archiveName } from "../lib/release.ts";
import { started, systemProgram, tooOld, windowsName, WINDOWS_PROGRAMS } from "../lib/windows.ts";
import type { Platform } from "../platform/index.ts";
import { lastUsefulLine } from "../ui/look.ts";
import type { Clock, Exec, ExecResult, Fs } from "./types.ts";

type Env = Readonly<Record<string, string | undefined>>;
const { basename, join } = paths32;

// ---- questions to the PC --------------------------------------------------------------------------------------------

/** One value of the registry as `reg.exe` prints it, a number as `0x1`; null: there is none, or no answer. */
export async function regValue({ exec, env }: { exec: Exec; env: Env }, key: string, name: string): Promise<string | null> {
  const r = await exec.run(systemProgram(env, "reg.exe"), ["query", key, "/v", name, "/reg:64"], { reads: true, timeoutMs: DEFAULTS.setupWindowsAskMs });
  if (r.code !== 0) return null;
  const line = r.stdout.split(/\r?\n/).find((l) => l.trim().toLowerCase().startsWith(`${name.toLowerCase()} `));
  return line === undefined ? null : (/\sREG_[A-Z_]+\s+(.*?)\s*$/.exec(line)?.[1] ?? null);
}

/** The PC's own processor. Node says for which one Node was built, and on an Arm PC that can be x64. null: neither. */
export async function nativeArch(io: { exec: Exec; env: Env }): Promise<Arch | null> {
  const said = await regValue(io, "HKLM\\SYSTEM\\CurrentControlSet\\Control\\Session Manager\\Environment", "PROCESSOR_ARCHITECTURE");
  return ({ ARM64: "arm64", AMD64: "amd64" } as const)[said?.toUpperCase() ?? ""] ?? null;
}

/** Smart App Control blocks what is not signed. While it only watches (2) it blocks nothing. */
export const appControlOn = async (io: { exec: Exec; env: Env }): Promise<boolean> =>
  (await regValue(io, "HKLM\\SYSTEM\\CurrentControlSet\\Control\\CI\\Policy", "VerifiedAndReputablePolicyState")) === "0x1";

/** A Linux of WSL is installed for this user. */
export const hasWsl = async (io: { exec: Exec; env: Env }): Promise<boolean> =>
  (await regValue(io, "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Lxss", "DefaultDistribution")) !== null;

/**
 * Status 2 of Win32_UserProfile: this profile roams. No double quote is in it, so it arrives as it is, and no command of a
 * module: from a window of PowerShell 7 it gets that one's folders of modules, and it cannot load all of them.
 */
const ROAMS =
  "$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value; " +
  "([wmi]('Win32_UserProfile.SID=''{0}''' -f $sid)).Status -band 2";

const POWERSHELL = ["WindowsPowerShell\\v1.0\\powershell.exe", "-NoProfile", "-NonInteractive", "-Command"] as const;

/** Whether the person's profile moves between PCs. No answer counts as no. */
export async function profileRoams({ exec, env }: { exec: Exec; env: Env }): Promise<boolean> {
  const [powershell, ...args] = POWERSHELL;
  const r = await exec.run(systemProgram(env, powershell), [...args, ROAMS], { reads: true, timeoutMs: DEFAULTS.setupWindowsAskMs });
  return r.code === 0 && r.stdout.trim() === "2";
}

// ---- programs --------------------------------------------------------------------------------------------------------

/** Ends a program and all that it started. `run` starts taskkill: exec.ts has its own way for it. */
export const endTree = (pid: number, env: Env, run: (file: string, args: string[]) => Promise<void>): Promise<void> =>
  run(systemProgram(env, "taskkill.exe"), ["/pid", String(pid), "/t", "/f"]);

/** Opens a page in the person's browser without a shell, which would read the `&` of a link. false: it is no page. */
export async function openLink({ exec, env }: { exec: Exec; env: Env }, link: string): Promise<boolean> {
  if (!/^https?:\/\/[^\s"]+$/.test(link)) return false;
  const r = await exec.run(systemProgram(env, "rundll32.exe"), ["url.dll,FileProtocolHandler", link], { letGoAfterMs: DEFAULTS.setupLinkOpenerMs });
  return r.code === 0;
}

// ---- files -----------------------------------------------------------------------------------------------------------

/** What the program keeps this computer's key under (config.md §2). */
const CREDENTIAL = `${KEYCHAIN.service}:${KEYCHAIN.deviceTokenAccount}`;

const HELD = ["EPERM", "EACCES", "EBUSY"];
const held = (e: unknown): boolean => HELD.includes((e as NodeJS.ErrnoException).code ?? "");

/** Renames, and tries again while another program (a virus scanner, mostly) holds one of the two files (D-433). */
export async function replaceHeld(rename: (from: string, to: string) => Promise<void>, clock: Clock, from: string, to: string): Promise<void> {
  const until = clock.now() + DEFAULTS.windowsReplaceWaitMs;
  for (let wait: number = DEFAULTS.windowsReplaceRetryMs; ; wait *= 2) {
    try {
      return await rename(from, to);
    } catch (e) {
      if (!held(e) || clock.now() + wait > until) throw e;
      await clock.sleep(wait);
    }
  }
}

type ProgramFs = Pick<Fs, "writeFileAtomic" | "rename" | "remove" | "readdir" | "stat">;
/** A program that was replaced while it ran, or a new one of a run that was cut. */
const LEFT = /^lunafoldw?\.exe\.(?:old|new)-\d+$/i;

/** Puts a program in its place. Windows does not replace one that runs, but lets it be renamed: that one goes aside. */
export async function placeProgram(fs: ProgramFs, clock: Clock, path: string, bytes: Uint8Array): Promise<void> {
  const now = clock.now();
  const [fresh, old] = [`${path}.new-${now}`, `${path}.old-${now}`];
  const move = (from: string, to: string) => replaceHeld((a, b) => fs.rename(a, b), clock, from, to);
  await fs.writeFileAtomic(fresh, bytes, 0o755);
  let aside = false;
  try {
    if ((await fs.stat(path)) !== null) {
      await move(path, old);
      aside = true;
    }
    await move(fresh, path);
  } catch (e) {
    if (aside) await move(old, path).catch(() => undefined);
    await fs.remove(fresh).catch(() => undefined);
    if (!held(e)) throw e;
    throw new SetupError("program_held", `Another program holds ${basename(path)}, so Lunafold could not be installed.`, "wait a minute, then run the same command again.", { cause: e });
  }
  // The one that still runs stays until the next time.
  await fs.remove(old).catch(() => undefined);
}

/** Deletes what `placeProgram` left; one that still runs stays. */
export async function takeOldPrograms(fs: ProgramFs, binDir: string): Promise<void> {
  for (const name of await fs.readdir(binDir)) if (LEFT.test(name)) await fs.remove(join(binDir, name)).catch(() => undefined);
}

/** Deletes the programs once nothing runs them any more, for `setupProgramsEndMs` at most (D-869). Answers one that still runs, or null. */
export async function takePrograms(fs: ProgramFs, clock: Clock, binDir: string): Promise<string | null> {
  for (const until = clock.now() + DEFAULTS.setupProgramsEndMs; ; await clock.sleep(DEFAULTS.cliPollIntervalMs)) {
    let runs: string | null = null;
    for (const name of await fs.readdir(binDir)) {
      await fs.remove(join(binDir, name)).catch((e: unknown) => {
        if (!held(e)) throw e;
        runs = name;
      });
    }
    if (runs === null || clock.now() + DEFAULTS.cliPollIntervalMs > until) return runs;
  }
}

/**
 * Deletes this computer's key, and with `all` those that an agent was given here. `ours` false: there was none, or Windows
 * did not say. `stay`: keys of agents that are left.
 */
export async function takeKeys({ exec, env }: { exec: Exec; env: Env }, all: boolean): Promise<{ ours: boolean; stay: boolean }> {
  const cmdkey = (arg: string) => exec.run(systemProgram(env, "cmdkey.exe"), [arg], { timeoutMs: DEFAULTS.setupWindowsAskMs });
  // Its own words are in the PC's language, the names of the credentials are not.
  const agents = (await cmdkey("/list")).stdout.match(new RegExp(`${KEYCHAIN.service}:agent-key-\\S+`, "g")) ?? [];
  if (all) for (const name of agents) await cmdkey(`/delete:${name}`);
  return { ours: (await cmdkey(`/delete:${CREDENTIAL}`)).code === 0, stay: !all && agents.length > 0 };
}

// ---- the start ---------------------------------------------------------------------------------------------------------

const CURRENT = "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion";
/** The start at sign-in, and what the person chose for it under Startup apps in Settings. */
const [RUN_KEY, CHOSEN_KEY] = [`${CURRENT}\\Run`, `${CURRENT}\\Explorer\\StartupApproved\\Run`];

/** `Path` as it is stored, without the entries that name Lunafold's folder. No double quote is in it either. */
const PATH_WITHOUT =
  "$k = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true); " +
  "$p = $k.GetValue('Path', '', 'DoNotExpandEnvironmentNames') -split ';' -notmatch '\\\\\\.lunafold\\\\bin\\\\?$'; " +
  "$k.SetValue('Path', ($p -join ';'), $k.GetValueKind('Path'))";

/**
 * All of `lunafold startup add`, taken away by Windows' own programs: for an uninstall whose own program is gone, blocked or
 * not allowed to (D-869). Answers what stays.
 */
async function takeStart(io: { exec: Exec; env: Env }, binDir: string): Promise<string[]> {
  const ask = (name: string, ...args: string[]) => io.exec.run(systemProgram(io.env, name), args, { timeoutMs: DEFAULTS.setupWindowsAskMs });
  const has = async (key: string, name: string, what: RegExp) => what.test((await regValue(io, key, name)) ?? "");
  const value = (key: string, what: RegExp) => ({
    there: () => has(key, "Lunafold", what),
    take: () => ask("reg.exe", "delete", key, "/v", "Lunafold", "/f"),
    stays: `the value Lunafold in ${key}`,
  });
  const task = `Lunafold-${/S-1-[\d-]+/.exec((await ask("whoami.exe", "/user", "/fo", "csv", "/nh")).stdout)?.[0]}`;
  const parts = [
    value(RUN_KEY, /lunafoldw\.exe"/i),
    value(CHOSEN_KEY, /./),
    {
      there: async () => (await ask("schtasks.exe", "/query", "/tn", task)).code === 0,
      take: () => ask("schtasks.exe", "/delete", "/tn", task, "/f"),
      stays: `the scheduled task ${task}: delete it in Task Scheduler, opened as administrator`,
    },
    {
      there: () => has("HKCU\\Environment", "Path", /\\\.lunafold\\bin\\?(?:;|$)/i),
      take: () => ask(...POWERSHELL, PATH_WITHOUT),
      stays: `${binDir} in your \`Path\``,
    },
  ];
  const left: string[] = [];
  for (const { there, take, stays } of parts) {
    if (!(await there())) continue;
    await take();
    if (await there()) left.push(stays);
  }
  return left;
}

// ---- the platform -----------------------------------------------------------------------------------------------------

export const win32: Platform = {
  os: "windows",
  thisComputer: "this computer",
  tokenPlace: "Windows Credential Manager",

  line: async ({ sys }) => `This computer: ${windowsName(sys.osRelease)}, ${sys.arch === "arm64" ? "Arm64" : "x64"}`,
  setsUp: (sys) => tooOld(sys.osRelease),
  archive: (version, arch) => archiveName(version, "windows", arch),
  programs: WINDOWS_PROGRAMS,

  display: () => true,
  open: (exec, link) => openLink({ exec, env: process.env }, link),
  // Another user of a PC cannot read the arguments of a program.
  openSecret: ({ exec }, link) => openLink({ exec, env: process.env }, link),

  startsIt: (_, paths) => join(paths.binDir, WINDOWS_PROGRAMS[1]),

  async service({ io, opts, paths, state }) {
    const { bin } = paths;
    const failed = (what: string, args: string[], r: ExecResult) =>
      new SetupError("service_failed", what, `see ${paths.logsDir}, then run the same command again.`, {
        why: `\`lunafold ${args.join(" ")}\` ended with status ${r.code}. ${lastUsefulLine(`${r.stdout}\n${r.stderr}`) ?? ""}`.trim(),
      });
    async function must(what: string, ...args: string[]): Promise<void> {
      const r = started(await io.exec.run(bin, args));
      if (r.code !== 0) throw failed(what, args, r);
    }
    /** No error when the program itself is gone: one that keeps it running reads the mark, and starts it no more. */
    async function quit(): Promise<void> {
      const args = ["daemon", "stop"];
      const r = await io.exec.run(bin, args);
      if (r.code === 0) return;
      if (r.code !== 127) throw failed("Lunafold still runs in the background.", args, r);
      const run = join(paths.dir, "run");
      if ((await io.fs.stat(run)) !== null) await io.fs.writeFileAtomic(join(run, "supervisor.stop"), "", 0o600);
    }
    const start = () => must("Lunafold does not run in the background.", "daemon", "start", "--quiet");
    const ours = (key: string) => regValue({ exec: io.exec, env: io.sys.env }, key, "Lunafold");
    return {
      // Its PATH is not needed: Windows gives a program at sign-in the person's own (D-861).
      async install() {
        const before = await ours(RUN_KEY);
        const byHand = !opts.modifyPath || state.noModifyPath === true;
        await must("Lunafold's start at sign-in could not be set up.", "startup", "add", ...(byHand ? ["--no-modify-path"] : []));
        return (await ours(RUN_KEY)) !== before;
      },
      start,
      async restart() {
        await quit();
        await start();
      },
      stop: quit,
      async remove() {
        await quit();
        const { code } = await io.exec.run(bin, ["startup", "remove"]);
        return code === 0 ? [] : takeStart({ exec: io.exec, env: io.sys.env }, paths.binDir);
      },
      running: async () => (await io.exec.run(bin, ["status", "--json"], { reads: true })).code === 0,
      // No page of Microsoft describes the value: an odd first byte is "off", and there is none before the first choice.
      startsAtLogin: async () => !/^.[13579BDF]/i.test((await ours(CHOSEN_KEY)) ?? ""),
    };
  },

  async lastWords() {
    // The supervisor keeps it running (D-427).
  },

  keyStays: () => [
    "This computer's key stays in Windows Credential Manager. To delete it:",
    `  cmdkey /delete:${CREDENTIAL}`,
  ],

  async watches() {
    // One watch covers a whole folder (D-426).
  },
};
