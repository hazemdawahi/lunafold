import { randomBytes } from "node:crypto";
import { type FileHandle, chmod, cp, mkdir, mkdtemp, open, readdir, readFile, rename, rm, stat } from "node:fs/promises";
import { basename, dirname, join } from "node:path";
import type { FileStat, Fs } from "./types.ts";

const missing = (e: unknown) => (e as NodeJS.ErrnoException).code === "ENOENT";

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
      const tmp = join(dirname(path), `.${basename(path)}.${randomBytes(6).toString("hex")}.tmp`);
      const fh = await open(tmp, "wx", mode);
      try {
        await fh.writeFile(data);
        await fh.chmod(mode);
        await fh.sync();
      } finally {
        await fh.close();
      }
      try {
        await rename(tmp, path);
      } catch (e) {
        await rm(tmp, { force: true });
        throw e;
      }
    },
    async createExclusive(path, data, mode) {
      try {
        const fh = await open(path, "wx", mode);
        try {
          await fh.writeFile(data);
        } finally {
          await fh.close();
        }
        return true;
      } catch (e) {
        if ((e as NodeJS.ErrnoException).code === "EEXIST") return false;
        throw e;
      }
    },
    async mkdir(path, mode) {
      await mkdir(path, { recursive: true, mode });
      await chmod(path, mode);
    },
    async remove(path) {
      await rm(path, { recursive: true, force: true });
    },
    async stat(path): Promise<FileStat | null> {
      try {
        const s = await stat(path);
        return { isFile: s.isFile(), isDirectory: s.isDirectory(), mode: s.mode & 0o7777, size: s.size };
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
        await fh.truncate(Buffer.byteLength(data));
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
    async rename(from, to) {
      await rename(from, to);
    },
    async syncDir(path) {
      // libuv's fsync is F_FULLFSYNC on macOS: through the drive's cache.
      const fh = await open(path, "r");
      try {
        await fh.sync();
      } finally {
        await fh.close();
      }
    },
  };
}
