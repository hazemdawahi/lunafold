// The PATH that stays (config.md §7). `npx` and npm put the programs of a project first, and whoever wrote the project
// chose them. None of them may run as `git`, `gh` or an agent: not for setup itself, and not in the background later.
import { realpathSync } from "node:fs";
import { delimiter, isAbsolute, resolve, win32 } from "node:path";
import { type Env, onWindows, pathEntries, windir, windowsVar } from "./windows.ts";

const SYSTEM = ["/usr/bin", "/bin", "/usr/sbin", "/sbin"];
/** A project's or a package's own programs, npx's cache, and the helper folder that npm adds. */
const NPMS = /[\\/](?:node_modules[\\/]\.bin|_npx|node-gyp-bin)(?:[\\/]|$)/i;

/** Where `path` leads: a link outside the linked folder can end inside it, and the linked folder can be a link. */
export function realPath(path: string): string {
  try {
    return realpathSync.native(path);
  } catch {
    return path;
  }
}

const inside = (folder: string, path: string): boolean => path === folder || path.startsWith(`${folder}/`);

/**
 * `path` without npm's and npx's folders, entries that are empty or relative, and, once `linked` is known, every folder
 * inside it. Never empty: with an empty PATH the system looks in the folder it stands in.
 */
export function cleanPath(path: string | undefined, linked?: string): string {
  if (onWindows()) return cleanWindowsPath(path, windir(process.env), linked);
  const root = linked === undefined ? null : { typed: resolve(linked), real: realPath(linked) };
  const kept = (path ?? "").split(delimiter).filter((entry) => {
    if (!isAbsolute(entry)) return false;
    const dir = resolve(entry);
    if (NPMS.test(dir)) return false;
    return root === null || !(inside(root.typed, dir) || inside(root.real, realPath(dir)));
  });
  return (kept.length > 0 ? kept : SYSTEM).join(delimiter);
}

const insideOnWindows = (folder: string, path: string): boolean => {
  const [outer, inner] = [folder, path].map((p) => p.toLowerCase().replace(/\\+$/, "")) as [string, string];
  return inner === outer || inner.startsWith(`${outer}\\`);
};

/** The same for Windows: `;` between the entries, and no letter's case tells two folders apart. */
export function cleanWindowsPath(path: string | undefined, windowsDir: string, linked?: string, real: (p: string) => string = realPath): string {
  const roots = linked === undefined ? [] : [win32.resolve(linked), real(linked)];
  const kept = pathEntries(path).filter((entry) => {
    // `\tools` and `C:tools` depend on where a program stands.
    if (!/^(?:[a-z]:[\\/]|[\\/]{2})/i.test(entry)) return false;
    const dir = win32.resolve(entry);
    return !NPMS.test(dir) && !roots.some((root) => insideOnWindows(root, dir) || insideOnWindows(root, real(dir)));
  });
  return (kept.length > 0 ? kept : [win32.join(windowsDir, "System32"), windowsDir]).join(";");
}

/** The PATH of `env`, whatever it is written like. */
export const pathOf = (env: Env): string | undefined => (onWindows() ? windowsVar(env, "PATH") : env.PATH);

/** `env` with this PATH. On Windows a copy of `process.env` has it as `Path`, and with two of them nobody knows which holds. */
export function withPath(env: Env, path: string): Record<string, string | undefined> {
  const others = Object.entries(env).filter(([name]) => name !== "PATH" && !(onWindows() && name.toUpperCase() === "PATH"));
  return { ...Object.fromEntries(others), PATH: path };
}
