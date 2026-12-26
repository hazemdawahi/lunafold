// In-memory file system: setup never touches real paths in the end-to-end tests.
import { dirname, join } from "node:path/posix";
import type { FileStat, Fs, LinkStat } from "../../src/io/types.ts";

export interface FakeFile {
  data: Uint8Array;
  mode: number;
}

const enc = new TextEncoder();
const dec = new TextDecoder();

export class FakeFs implements Fs {
  files = new Map<string, FakeFile>();
  dirs = new Map<string, number>([["/", 0o755]]);
  writes: string[] = [];
  /** Renames, removals and syncs in order: `rename <from> <to>`, `remove <path>`, `syncDir <path>`, `syncTree <path>`. */
  ops: string[] = [];
  /** syncTree's path → the files under it when it was synced. */
  synced = new Map<string, string[]>();
  /** `<method> <path>` → the errno code that method fails with on that path and everything under it (`fault`). */
  faults = new Map<string, string>();
  /** Paths that are links: only `lstat`, `readdir` and `remove` know. */
  links = new Set<string>();
  /** path → its owner, where that is not the user of the run (501). */
  owners = new Map<string, number>();
  private seq = 0;
  /** path → `FileStat.id`, given when somebody first asks. */
  private ids = new Map<string, string>();
  private given = 0;
  private idOf(path: string): string {
    const id = this.ids.get(path) ?? `${++this.given}-0`;
    this.ids.set(path, id);
    return id;
  }

  /** Makes `method` fail with `code` (EACCES, ENOSPC...) on `path` and everything under it. */
  fault(method: keyof Fs, path: string, code: string): this {
    this.faults.set(`${method} ${path}`, code);
    return this;
  }

  private check(method: keyof Fs, path: string): void {
    for (const [key, code] of this.faults) {
      const at = key.indexOf(" ");
      const p = key.slice(at + 1);
      if (key.slice(0, at) === method && (path === p || path.startsWith(`${p}/`))) {
        throw Object.assign(new Error(`${code}: ${method} '${path}'`), { code });
      }
    }
  }

  isDir(path: string): boolean {
    if (this.dirs.has(path)) return true;
    const prefix = path.endsWith("/") ? path : `${path}/`;
    for (const k of this.files.keys()) if (k.startsWith(prefix)) return true;
    for (const k of this.dirs.keys()) if (k.startsWith(prefix)) return true;
    return false;
  }

  mkdirSync(path: string, mode = 0o755): void {
    let p = path;
    while (p !== "/" && !this.dirs.has(p)) {
      this.dirs.set(p, p === path ? mode : 0o755);
      p = dirname(p);
    }
    this.dirs.set(path, mode);
  }

  writeSync(path: string, data: string | Uint8Array, mode = 0o644): void {
    this.mkdirSync(dirname(path), this.dirs.get(dirname(path)) ?? 0o755);
    this.files.set(path, { data: typeof data === "string" ? enc.encode(data) : data, mode });
  }

  text(path: string): string | null {
    const f = this.files.get(path);
    return f === undefined ? null : dec.decode(f.data);
  }

  /** Every file's content as text, for "no secret on disk" checks. */
  /** Every file's path and text; files under `skipDir` (the package itself) left out. */
  allText(skipDir?: string): string {
    return [...this.files.entries()]
      .filter(([k]) => skipDir === undefined || !k.startsWith(`${skipDir}/`))
      .map(([k, f]) => `${k}\n${dec.decode(f.data)}`)
      .join("\n");
  }

  async readText(path: string) {
    this.check("readText", path);
    return this.text(path);
  }
  async readBytes(path: string) {
    this.check("readBytes", path);
    return this.files.get(path)?.data ?? null;
  }
  async writeFileAtomic(path: string, data: string | Uint8Array, mode: number) {
    this.check("writeFileAtomic", path);
    if (!this.isDir(dirname(path))) throw Object.assign(new Error(`ENOENT: ${dirname(path)}`), { code: "ENOENT" });
    this.writes.push(path);
    this.files.set(path, { data: typeof data === "string" ? enc.encode(data) : new Uint8Array(data), mode });
  }
  async createExclusive(path: string, data: string, mode: number) {
    if (this.files.has(path)) return false;
    await this.writeFileAtomic(path, data, mode);
    return true;
  }
  /** The disk; null: it does not say. */
  disk: { total: number; free: number } | null = { total: 1e12, free: 5e11 };
  async space(path: string) {
    this.check("space", path);
    return this.disk;
  }
  async mkdir(path: string, mode?: number) {
    this.check("mkdir", path);
    if (mode !== undefined || !this.isDir(path)) this.mkdirSync(path, mode);
  }
  async removeEmpty(path: string) {
    const prefix = `${path}/`;
    if ([...this.files.keys(), ...this.dirs.keys(), ...this.links.keys()].some((k) => k.startsWith(prefix))) return;
    this.ops.push(`rmdir ${path}`);
    this.dirs.delete(path);
  }
  async remove(path: string) {
    this.check("remove", path);
    this.ops.push(`remove ${path}`);
    const prefix = `${path}/`;
    for (const k of [...this.files.keys()]) if (k === path || k.startsWith(prefix)) this.files.delete(k);
    for (const k of [...this.dirs.keys()]) if (k === path || k.startsWith(prefix)) this.dirs.delete(k);
    for (const k of [...this.ids.keys()]) if (k === path || k.startsWith(prefix)) this.ids.delete(k);
    this.links.delete(path);
  }
  async stat(path: string): Promise<FileStat | null> {
    this.check("stat", path);
    const f = this.files.get(path);
    if (f) return { isFile: true, isDirectory: false, mode: f.mode, size: f.data.byteLength, id: this.idOf(path) };
    if (this.isDir(path)) return { isFile: false, isDirectory: true, mode: this.dirs.get(path) ?? 0o755, size: 0, id: this.idOf(path) };
    return null;
  }
  async lstat(path: string): Promise<LinkStat | null> {
    this.check("lstat", path);
    const uid = this.owners.get(path) ?? 501;
    if (this.links.has(path)) return { isFile: false, isDirectory: false, isLink: true, mode: 0o755, size: 0, uid, id: this.idOf(path) };
    const s = await this.stat(path);
    return s === null ? null : { ...s, isLink: false, uid };
  }
  /** An existing file keeps its mode; one without the owner's write bit fails as for a user who is not root. */
  async writeInPlace(path: string, data: string | Uint8Array, mode: number) {
    const f = this.files.get(path);
    if (f === undefined) return this.writeFileAtomic(path, data, mode);
    if ((f.mode & 0o200) === 0) throw Object.assign(new Error(`EACCES: permission denied, open '${path}'`), { code: "EACCES" });
    this.writes.push(path);
    f.data = typeof data === "string" ? enc.encode(data) : new Uint8Array(data);
  }
  async readdir(path: string) {
    this.check("readdir", path);
    const prefix = path.endsWith("/") ? path : `${path}/`;
    const names = new Set<string>();
    for (const k of [...this.files.keys(), ...this.dirs.keys(), ...this.links]) {
      if (k.startsWith(prefix) && k.length > prefix.length) names.add(k.slice(prefix.length).split("/")[0] as string);
    }
    return [...names];
  }
  async mkdtemp(prefix: string) {
    const dir = `${prefix}${String(++this.seq).padStart(6, "0")}`;
    this.mkdirSync(dir, 0o700);
    return dir;
  }
  async copyDir(src: string, dst: string) {
    const prefix = `${src}/`;
    for (const [k, f] of [...this.files.entries()]) {
      if (k.startsWith(prefix)) this.writeSync(join(dst, k.slice(prefix.length)), f.data, f.mode);
    }
    this.mkdirSync(dst);
  }
  /** rename(2): a file or a whole directory; fails onto a directory that is not empty. */
  async rename(from: string, to: string) {
    this.check("rename", from);
    if (!this.files.has(from) && !this.isDir(from)) throw Object.assign(new Error(`ENOENT: rename '${from}'`), { code: "ENOENT" });
    if ((await this.readdir(to)).length > 0) throw Object.assign(new Error(`ENOTEMPTY: rename '${from}' -> '${to}'`), { code: "ENOTEMPTY" });
    if (!this.isDir(dirname(to))) throw Object.assign(new Error(`ENOENT: ${dirname(to)}`), { code: "ENOENT" });
    const move = <V>(m: Map<string, V>) => {
      for (const [k, v] of [...m.entries()]) {
        if (k !== from && !k.startsWith(`${from}/`)) continue;
        m.delete(k);
        m.set(to + k.slice(from.length), v);
      }
    };
    move(this.files);
    move(this.dirs);
    move(this.ids);
    this.ops.push(`rename ${from} ${to}`);
  }
  async syncDir(path: string) {
    this.check("syncDir", path);
    if (!this.isDir(path)) throw Object.assign(new Error(`ENOENT: open '${path}'`), { code: "ENOENT" });
    this.ops.push(`syncDir ${path}`);
  }
  async syncTree(path: string) {
    this.check("syncTree", path);
    if (!this.isDir(path)) throw Object.assign(new Error(`ENOENT: scandir '${path}'`), { code: "ENOENT" });
    this.synced.set(path, [...this.files.keys()].filter((k) => k.startsWith(`${path}/`)).sort());
    this.ops.push(`syncTree ${path}`);
  }
}
