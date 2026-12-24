// The PATH that stays (config.md §7). `npx` and npm put the programs of a project first, and whoever wrote the project
// chose them. None of them may run as `git`, `gh` or an agent: not for setup itself, and not in the background later.
import { realpathSync } from "node:fs";
import { delimiter, isAbsolute, resolve } from "node:path";

const SYSTEM = ["/usr/bin", "/bin", "/usr/sbin", "/sbin"];
/** A project's or a package's own programs, npx's cache, and the helper folder that npm adds. */
const NPMS = /\/(?:node_modules\/\.bin|_npx|node-gyp-bin)(?:\/|$)/;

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
  const root = linked === undefined ? null : { typed: resolve(linked), real: realPath(linked) };
  const kept = (path ?? "").split(delimiter).filter((entry) => {
    if (!isAbsolute(entry)) return false;
    const dir = resolve(entry);
    if (NPMS.test(dir)) return false;
    return root === null || !(inside(root.typed, dir) || inside(root.real, realPath(dir)));
  });
  return (kept.length > 0 ? kept : SYSTEM).join(delimiter);
}
