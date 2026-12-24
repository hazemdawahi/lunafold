// What setup knows about a Windows PC without asking it: every fact is an argument, and paths are Windows' own on every
// system, so all of it runs in a test on a Mac. io/windows.ts asks the PC. No step uses either file yet (D-862).
import { win32 } from "node:path";
import { SetupError } from "../errors.ts";
import type { Problem } from "../io/types.ts";
import { realPath } from "./clean-path.ts";

const { dirname, isAbsolute, join, resolve } = win32;

export type Env = Readonly<Record<string, string | undefined>>;

/** The two files of a release's archive: the same program with a console, and without one for the start at sign-in. */
export const WINDOWS_PROGRAMS = ["lunafold.exe", "lunafoldw.exe"] as const;
/** `background`: what the start at sign-in runs, without a window (D-427). */
export const windowsPrograms = (binDir: string): { bin: string; background: string } => ({
  bin: join(binDir, WINDOWS_PROGRAMS[0]),
  background: join(binDir, WINDOWS_PROGRAMS[1]),
});

/** A variable by its name in any case: Windows tells `Path` and `PATH` not apart, but a copy of `process.env` does. */
export function windowsVar(env: Env, name: string): string | undefined {
  const same = Object.keys(env).find((key) => key.toUpperCase() === name.toUpperCase() && env[key] !== undefined);
  return same === undefined ? undefined : env[same];
}

const windir = (env: Env): string => windowsVar(env, "SystemRoot") ?? "C:\\Windows";
/** A program of Windows itself by its full path: one of the same name on `Path` is not asked. */
export const systemProgram = (env: Env, name: string): string => join(windir(env), "System32", name);

/** Beside wrangler's and npm's own lists: what programs on Windows need to run at all. */
export const WINDOWS_ENV = ["SystemRoot", "windir", "SystemDrive", "ComSpec", "PATHEXT", "TEMP", "TMP"] as const;

/**
 * Those variables, and `home` as the folder where a program keeps its own things. wrangler looks in `USERPROFILE` before
 * XDG_CONFIG_HOME: with the person's own there, it would take the login of their own wrangler.
 */
export function windowsEnv(owner: Env, home: string): Record<string, string> {
  const env: Record<string, string> = {};
  for (const name of WINDOWS_ENV) {
    const value = windowsVar(owner, name);
    if (value !== undefined) env[name] = value;
  }
  return { ...env, USERPROFILE: home, APPDATA: join(home, "AppData", "Roaming"), LOCALAPPDATA: join(home, "AppData", "Local") };
}

// ---- finding and starting programs --------------------------------------------------------------------------------

/** The kinds that can be started. PATHEXT also names scripts (.JS, .VBS), which only a shell opens. */
const STARTS = [".com", ".exe", ".bat", ".cmd"];

/** An entry of `Path` can stand in quotes. */
export const pathEntries = (path: string | undefined): string[] => (path ?? "").split(";").map((entry) => entry.trim().replace(/^"(.*)"$/, "$1"));

/**
 * The program that `cmd` names, as Windows finds it: folder by folder, in each by the order of PATHEXT. A file without
 * such an ending, like the script for a Unix shell that npm puts beside `npm.cmd`, is none.
 */
export function whichOnWindows(cmd: string, path: string | undefined, pathExt: string | undefined, isFile: (p: string) => boolean): string | null {
  const known = (pathExt ?? "").toLowerCase().split(";").map((ext) => ext.trim()).filter((ext) => STARTS.includes(ext));
  const exts = known.length > 0 ? known : STARTS;
  const names = exts.some((ext) => cmd.toLowerCase().endsWith(ext)) ? [cmd] : exts.map((ext) => cmd + ext);
  const places = isAbsolute(cmd) ? names : pathEntries(path).filter((dir) => isAbsolute(dir)).flatMap((dir) => names.map((name) => join(dir, name)));
  return places.find(isFile) ?? null;
}

/** What `spawn` gets. `verbatim`: `windowsVerbatimArguments`, since the line is quoted for cmd.exe already. */
export interface Start {
  file: string;
  args: string[];
  verbatim: boolean;
}

/** Windows takes dots and spaces off the end of a name. */
const BATCH = /\.(?:bat|cmd)[. ]*$/i;
/**
 * cmd.exe reads the line once, and a batch file reads its own folder and arguments again, often without quotes. No
 * quoting holds for both, so these signs never get there.
 */
const UNSAFE = /["%!^&|<>\u0000-\u001f]/;

/** A batch file runs through cmd.exe, since Windows cannot start it by itself; any other program is started as it is. */
export function startOf(file: string, args: readonly string[], env: Env): Start {
  if (!BATCH.test(file)) return { file, args: [...args], verbatim: false };
  const name = win32.basename(file);
  if (UNSAFE.test(file)) {
    throw new SetupError("unsafe_command", `Setup cannot start ${name} safely: a sign in the name of its folder is a command to Windows.`, `install it in a folder without the signs " % ! ^ & | < >, then run the same command again.`, {
      why: `it is in ${dirname(file).replace(/[\u0000-\u001f]/g, " ")}`,
    });
  }
  if (args.some((arg) => UNSAFE.test(arg))) {
    throw new SetupError("unsafe_command", `Setup cannot start ${name} safely: a sign in what it gets is a command to Windows.`, `use names and folders without the signs " % ! ^ & | < >, then run the same command again.`);
  }
  // A `\` before the closing quote would take it away from the program that reads the line in the end.
  const line = [file, ...args].map((word) => `"${word.replace(/\\+$/, "$&$&")}"`).join(" ");
  return { file: systemProgram(env, "cmd.exe"), args: ["/d", "/s", "/c", `"${line}"`], verbatim: true };
}

/** npm's own script beside `node.exe`: node runs it without cmd.exe, whatever signs a folder has. null: npm is elsewhere. */
export function npmByNode(node: string, exists: (p: string) => boolean): string | null {
  const script = join(dirname(node), "node_modules", "npm", "bin", "npm-cli.js");
  return exists(script) ? script : null;
}

/** A program for Windows starts with these two letters; npm 12 can leave a text in the place of one. */
export const isWindowsProgram = (head: Uint8Array): boolean => head[0] === 0x4d && head[1] === 0x5a;

// ---- the Path that stays --------------------------------------------------------------------------------------------

/** As in lib/clean-path.ts: a project's or a package's own programs, npx's cache, and the helper folder that npm adds. */
const NPMS = /\\(?:node_modules\\\.bin|_npx|node-gyp-bin)(?:\\|$)/i;

const inside = (folder: string, path: string): boolean => {
  const [outer, inner] = [folder, path].map((p) => p.toLowerCase().replace(/\\+$/, "")) as [string, string];
  return inner === outer || inner.startsWith(`${outer}\\`);
};

/** `cleanPath` (lib/clean-path.ts) for Windows: `;` between the entries, and no letter's case tells two folders apart. */
export function cleanWindowsPath(path: string | undefined, windowsDir: string, linked?: string, real: (p: string) => string = realPath): string {
  const roots = linked === undefined ? [] : [resolve(linked), real(linked)];
  const kept = pathEntries(path).filter((entry) => {
    // `\tools` and `C:tools` depend on where a program stands.
    if (!/^(?:[a-z]:[\\/]|[\\/]{2})/i.test(entry)) return false;
    const dir = resolve(entry);
    return !NPMS.test(dir) && !roots.some((root) => inside(root, dir) || inside(root, real(dir)));
  });
  return (kept.length > 0 ? kept : [join(windowsDir, "System32"), windowsDir]).join(";");
}

// ---- the PC ----------------------------------------------------------------------------------------------------------

/** Windows 10 version 1809: the first with a pseudoconsole (D-428). */
const OLDEST_BUILD = 17763;
const WINDOWS_11 = 22000;

/** The build in `os.release()`, "10.0.26100"; NaN when it is not there. */
export const windowsBuild = (release: string): number => Number.parseInt(release.split(".")[2] ?? "", 10);
export const windowsName = (release: string): string => (windowsBuild(release) >= WINDOWS_11 ? "Windows 11" : "Windows 10");

export function tooOld(release: string): Problem | null {
  if (windowsBuild(release) >= OLDEST_BUILD) return null;
  return {
    what: `Lunafold needs Windows 11, or Windows 10 from version 1809 on. This PC has an older Windows (${release}).`,
    fix: "update Windows in Settings, then run the same command again.",
  };
}

/** Whether a program carries a signature (the certificate table of its PE header); whether Windows trusts it is not asked. */
export function carriesSignature(program: Uint8Array): boolean {
  const view = new DataView(program.buffer, program.byteOffset, program.byteLength);
  const u32 = (at: number): number => (at + 4 <= view.byteLength ? view.getUint32(at, true) : 0);
  if (!isWindowsProgram(program)) return false;
  const pe = u32(0x3c);
  if (u32(pe) !== 0x4550) return false;
  // The optional header is after the signature and the file header; its list of tables is further back in a 64-bit program.
  const optional = pe + 24;
  const tables = optional + ((u32(optional) & 0xffff) === 0x20b ? 112 : 96);
  return u32(tables - 4) > 4 && u32(tables + 4 * 8 + 4) > 0;
}

// ---- words -------------------------------------------------------------------------------------------------------------

export const ROAMING: Problem = {
  what: "Your Windows profile moves between PCs, and this PC's own Lunafold settings would move with it.",
  fix: "use Lunafold in an account whose profile stays on this PC.",
};

/** Only when it is on and the program carries no signature. */
export const APP_CONTROL: Problem = {
  what: "Smart App Control is on and can block this Lunafold, since it is not signed.",
  fix: "install the newest release: `npx.cmd lunafold@latest`",
};

export const NOT_64_BIT: Problem = {
  what: "Lunafold needs a PC with a 64-bit processor from Intel, AMD or Arm, and a 64-bit Windows.",
  fix: "set it up on another computer.",
};

/** `folder` as the person knows it. */
export const wrongDisk = (folder: string): Problem => ({
  what: `${folder} is not in an ordinary folder on a disk of this PC.`,
  why: "a workspace cannot be in OneDrive or another cloud folder, on a network drive, in WSL, on a FAT disk or a whole drive.",
  fix: "name a folder such as C:\\Users\\you\\dev: `npx.cmd lunafold init --folder <path>`",
});
