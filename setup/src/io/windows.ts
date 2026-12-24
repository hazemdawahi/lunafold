// What setup asks of a Windows PC, and what it does there. What needs no PC is in lib/windows.ts. No step uses either
// file yet: platform/index.ts still gives a PC no platform (D-862).
import { win32 as paths32 } from "node:path";
import { KEYCHAIN } from "../constants-keychain.ts";
import { type Arch, DEFAULTS, type FolderRefusal } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { archiveName } from "../lib/release.ts";
import { systemProgram, tooOld, windowsName, windowsPrograms } from "../lib/windows.ts";
import type { Platform } from "../platform/index.ts";
import { lastUsefulLine } from "../ui/look.ts";
import type { Clock, Exec, ExecResult, Fs, Look } from "./types.ts";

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

/** Status 2 of Win32_UserProfile: this profile roams. No double quote is in it, so it arrives as it is. */
const ROAMS =
  "$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value; " +
  "(Get-CimInstance Win32_UserProfile -Filter ('SID=''{0}''' -f $sid)).Status -band 2";

/** Whether the person's profile moves between PCs. No answer counts as no. */
export async function profileRoams({ exec, env }: { exec: Exec; env: Env }): Promise<boolean> {
  const powershell = join(systemProgram(env, "WindowsPowerShell"), "v1.0", "powershell.exe");
  const r = await exec.run(powershell, ["-NoProfile", "-NonInteractive", "-Command", ROAMS], { reads: true, timeoutMs: DEFAULTS.setupWindowsAskMs });
  return r.code === 0 && r.stdout.trim() === "2";
}

/** Why the installed program does not take `folder`, by the rules of the daemon; `no_answer`: it did not say. */
export async function folderRefused(look: Pick<Look, "first">, bin: string, folder: string): Promise<FolderRefusal | "no_answer" | null> {
  const seen = await look.first(bin, { cwd: folder, folder });
  if (seen?.refused !== undefined) return seen.refused.why;
  return seen !== null && seen.folders.length > 0 ? null : "no_answer";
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

// ---- the platform -----------------------------------------------------------------------------------------------------

const CURRENT = "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion";
/** The start at sign-in, and what the person chose for it under Startup apps in Settings. */
const [RUN_KEY, CHOSEN_KEY] = [`${CURRENT}\\Run`, `${CURRENT}\\Explorer\\StartupApproved\\Run`];

export type Win32 = Omit<Platform, "tokenPlace"> & { readonly tokenPlace: "Windows Credential Manager" };

export const win32: Win32 = {
  os: "windows",
  thisComputer: "this computer",
  tokenPlace: "Windows Credential Manager",

  line: async ({ sys }) => `This computer: ${windowsName(sys.osRelease)}, ${sys.arch === "arm64" ? "Arm64" : "x64"}`,
  setsUp: (sys) => tooOld(sys.osRelease),
  archive: (version, arch) => archiveName(version, "windows", arch),

  display: () => true,
  open: (exec, link) => openLink({ exec, env: process.env }, link),
  // Another user of a PC cannot read the arguments of a program.
  openSecret: ({ exec }, link) => openLink({ exec, env: process.env }, link),

  startsIt: (_, paths) => windowsPrograms(paths.binDir).background,

  async service({ io, opts, paths, state }) {
    const { bin } = windowsPrograms(paths.binDir);
    const failed = (what: string, args: string[], r: ExecResult) =>
      new SetupError("service_failed", what, `see ${paths.logsDir}, then run the same command again.`, {
        why: `\`lunafold ${args.join(" ")}\` ended with status ${r.code}. ${lastUsefulLine(`${r.stdout}\n${r.stderr}`) ?? ""}`.trim(),
      });
    async function must(what: string, ...args: string[]): Promise<void> {
      const r = await io.exec.run(bin, args);
      if (r.code !== 0) throw failed(what, args, r);
    }
    /** No error when the program itself is gone. */
    async function quit(): Promise<void> {
      const args = ["daemon", "stop"];
      const r = await io.exec.run(bin, args);
      if (r.code !== 0 && r.code !== 127) throw failed("Lunafold still runs in the background.", args, r);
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
        const args = ["startup", "remove"];
        const r = await io.exec.run(bin, args);
        if (r.code !== 0 && r.code !== 127) throw failed("Lunafold's start at sign-in could not be taken away.", args, r);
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
    `  cmdkey /delete:${KEYCHAIN.service}:${KEYCHAIN.deviceTokenAccount}`,
  ],

  async watches() {
    // One watch covers a whole folder (D-426).
  },
};
