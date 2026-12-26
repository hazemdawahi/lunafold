import { randomBytes } from "node:crypto";
import type { Dirent, Stats } from "node:fs";
import { type FileHandle, chmod, cp, link, lstat, mkdir, mkdtemp, open, readdir, readFile, rename, rm, rmdir, stat, statfs, writeFile } from "node:fs/promises";
import { basename, dirname, join, sep } from "node:path";
import { DEFAULTS } from "../contract.ts";
import { onWindows } from "../lib/windows.ts";
import type { FileStat, Fs, LinkStat } from "./types.ts";
import { replaceHeld } from "./windows.ts";

const missing = (e: unknown) => (e as NodeJS.ErrnoException).code === "ENOENT";
/** The file beside `path` that becomes it once it is whole. A run that was killed can leave one (lib/temp.ts). */
const beside = (path: string) => join(dirname(path), `.${basename(path)}.${randomBytes(6).toString("hex")}.tmp`);

/** The number of a deleted one is given again soon, so the time it was made goes with it; 0 on a disk that keeps none. */
const idOf = ({ ino, birthtimeMs }: Pick<Stats, "ino" | "birthtimeMs">): string => `${ino}-${Math.trunc(birthtimeMs)}`;

const CLOCK = { now: () => Date.now(), sleep: (ms: number) => new Promise<void>((r) => setTimeout(r, ms)) };
const renamed = (from: string, to: string): Promise<void> => (onWindows() ? replaceHeld(rename, CLOCK, from, to) : rename(from, to));
/** Windows keeps no mode, and would make a file that nobody may write one that nobody may delete either. */
const modeHere = (mode: number): number => (onWindows() ? mode | 0o200 : mode);
/** A virus scanner holds a file for a moment longer than its folder has it. */
const AGAIN = () => (onWindows() ? { maxRetries: 10, retryDelay: DEFAULTS.windowsReplaceRetryMs } : {});

/** fsync(2) of a file or a folder. libuv's fsync is F_FULLFSYNC on macOS: through the drive's cache. */
async function syncPath(path: string): Promise<void> {
  // Windows writes down only what may be written, and no folder: NTFS keeps a log of its names.
  const fh = await open(path, onWindows() ? "r+" : "r").catch((e: unknown) => {
    if (onWindows() && ["EPERM", "EACCES", "EISDIR"].includes((e as NodeJS.ErrnoException).code ?? "")) return null;
    throw e;
  });
  if (fh === null) return;
  try {
    await fh.sync();
  } finally {
    await fh.close();
  }
}

/**
 * The fsyncs syncTree keeps going at once (libuv runs 4, the others wait their turn): the fastest of 1, 4, 8 and 16 on
 * a 105 MB node_modules tree of 3,041 files and 349 folders on this project's Apple-silicon Mac. The adapter's tree is
 * 80 MB of 9,731 files and 844 folders: 1.2 to 7.4 s at 8 while other tests ran.
 */
const SYNC_PARALLEL = 8;

/**
 * The batches syncTree fsyncs `root`'s tree in, one after another: every regular file, then the folders by depth,
 * deepest first, so that each folder comes after what it holds, and `root` last. Symlinks and other entries are only
 * their folder's.
 */
export function syncBatches(root: string, entries: readonly Pick<Dirent, "parentPath" | "name" | "isFile" | "isDirectory">[]): string[][] {
  const files: string[] = [];
  const byDepth = new Map<number, string[]>();
  for (const e of entries) {
    const path = join(e.parentPath, e.name);
    if (e.isFile()) files.push(path);
    else if (e.isDirectory()) {
      const depth = path.split(sep).length;
      const level = byDepth.get(depth);
      if (level === undefined) byDepth.set(depth, [path]);
      else level.push(path);
    }
  }
  const folders = [...byDepth.entries()].sort(([a], [b]) => b - a).map(([, paths]) => paths);
  return [files, ...folders, [root]];
}

export function nodeFs(): Fs {
  return {
    async readText(path) {
      try {
        return await readFile(path, "utf8");
      } catch (e) {
        if (missing(e)) return null;
        throw e;
      }
    },
    async readBytes(path) {
      try {
        return new Uint8Array(await readFile(path));
      } catch (e) {
        if (missing(e)) return null;
        throw e;
      }
    },
    async writeFileAtomic(path, data, mode) {
      const tmp = beside(path);
      try {
        const fh = await open(tmp, "wx", modeHere(mode));
        try {
          await fh.writeFile(data);
          await fh.chmod(modeHere(mode));
          await fh.sync();
        } finally {
          await fh.close();
        }
        await renamed(tmp, path);
      } catch (e) {
        await rm(tmp, { force: true, ...AGAIN() });
        throw e;
      }
    },
    async createExclusive(path, data, mode) {
      const tmp = beside(path);
      try {
        await writeFile(tmp, data, { mode, flag: "wx" });
        await link(tmp, path);
        return true;
      } catch (e) {
        if ((e as NodeJS.ErrnoException).code === "EEXIST") return false;
        throw e;
      } finally {
        await rm(tmp, { force: true, ...AGAIN() });
      }
    },
    async mkdir(path, mode) {
      await mkdir(path, { recursive: true, mode });
      if (mode !== undefined) await chmod(path, mode);
    },
    async remove(path) {
      await rm(path, { recursive: true, force: true, ...AGAIN() });
    },
    async removeEmpty(path) {
      await rmdir(path).catch(() => undefined);
    },
    async stat(path): Promise<FileStat | null> {
      try {
        const s = await stat(path);
        return { isFile: s.isFile(), isDirectory: s.isDirectory(), mode: s.mode & 0o7777, size: s.size, id: idOf(s) };
      } catch (e) {
        if (missing(e) || (e as NodeJS.ErrnoException).code === "ENOTDIR") return null;
        throw e;
      }
    },
    async lstat(path): Promise<LinkStat | null> {
      try {
        const s = await lstat(path);
        return { isFile: s.isFile(), isDirectory: s.isDirectory(), isLink: s.isSymbolicLink(), mode: s.mode & 0o7777, size: s.size, uid: s.uid, id: idOf(s) };
      } catch (e) {
        if (missing(e) || (e as NodeJS.ErrnoException).code === "ENOTDIR") return null;
        throw e;
      }
    },
    async writeInPlace(path, data, mode) {
      let fh: FileHandle;
      let created = false;
      try {
        fh = await open(path, "r+");
      } catch (e) {
        if (!missing(e)) throw e;
        fh = await open(path, "wx", mode);
        created = true;
      }
      try {
        // Written before the truncate: a failed write leaves the new text over the old, never an emptied file.
        await fh.writeFile(data);
        await fh.truncate(typeof data === "string" ? Buffer.byteLength(data) : data.byteLength);
        if (created) await fh.chmod(mode);
        await fh.sync();
      } finally {
        await fh.close();
      }
    },
    async readdir(path) {
      try {
        return await readdir(path);
      } catch (e) {
        if (missing(e)) return [];
        throw e;
      }
    },
    async mkdtemp(prefix) {
      const dir = await mkdtemp(prefix);
      await chmod(dir, 0o700);
      return dir;
    },
    async copyDir(src, dst) {
      await cp(src, dst, { recursive: true, errorOnExist: false, force: true });
    },
    async space(path) {
      try {
        const { blocks, bavail, bsize } = await statfs(path);
        return { total: blocks * bsize, free: bavail * bsize };
      } catch {
        return null;
      }
    },
    async rename(from, to) {
      await renamed(from, to);
    },
    async syncDir(path) {
      await syncPath(path);
    },
    async syncTree(path) {
      for (const batch of syncBatches(path, await readdir(path, { recursive: true, withFileTypes: true }))) {
        let next = 0;
        const worker = async () => {
          while (next < batch.length) await syncPath(batch[next++] as string);
        };
        await Promise.all(Array.from({ length: Math.min(SYNC_PARALLEL, batch.length) }, worker));
      }
    },
  };
}
