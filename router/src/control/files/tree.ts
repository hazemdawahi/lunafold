// The index of a namespace, packed per directory (state.md §1): one row per (ns, dir, shard) holding a JSON object
// name → entry (without `path`). A directory row above DIR_ROW_MAX_BYTES splits into hash shards of the folded name,
// so names that differ only in case always share a shard (case checks read one directory). The signed deletes of a
// namespace are kept the same way in the table `gone` (state.md §18.2).
import type { Entry } from "../../../../contracts/ts/src/index.ts";
import { foldPath } from "../../../../contracts/ts/src/files-service.ts";
import { utf8Bytes } from "../../lib/json.ts";
import type { Db } from "../db.ts";

export const DIR_ROW_MAX_BYTES = 512 * 1024;
const CACHE_MAX_ENTRIES = 200_000;

/** The rows of a folder and all below it. As one search with OR, SQLite reads every row of the namespace (D-1127). */
const inFolder = (table: string) => `SELECT dir, data FROM ${table} WHERE ns = ? AND dir = ? UNION ALL SELECT dir, data FROM ${table} WHERE ns = ? AND dir >= ? AND dir < ?`;
const folder = (ns: string, root: string) => [ns, root, ns, root + "/", root + "0"] as const;

export interface Item {
  path: string;
}
type Stored<T extends Item> = Omit<T, "path">;
interface DirCache<T extends Item> {
  nshards: number;
  entries: Map<string, Stored<T>>;
}

export const parentOf = (path: string): string => {
  const i = path.lastIndexOf("/");
  return i < 0 ? "" : path.slice(0, i);
};
export const nameOf = (path: string): string => path.slice(path.lastIndexOf("/") + 1);
export const isAncestor = (a: string, b: string): boolean => (a === "" ? b !== "" : b.startsWith(a + "/"));
export const inSubtree = (root: string, p: string): boolean => p === root || isAncestor(root, p);
export const joinPath = (dir: string, name: string): string => (dir === "" ? name : `${dir}/${name}`);

/** Code point order (= UTF-8 byte order), not UTF-16 unit order. */
export function cmpCodePoints(a: string, b: string): number {
  const n = Math.min(a.length, b.length);
  for (let i = 0; i < n; i++) {
    const x = a.charCodeAt(i);
    const y = b.charCodeAt(i);
    if (x === y) continue;
    const xs = x >= 0xd800 && x <= 0xdfff;
    const ys = y >= 0xd800 && y <= 0xdfff;
    if (xs === ys) return x - y;
    return xs ? 1 : -1; // a surrogate (≥ U+10000) sorts after every BMP code unit
  }
  return a.length - b.length;
}

function shardOf(name: string, nshards: number): number {
  if (nshards === 1) return 0;
  let h = 0x811c9dc5;
  const f = foldPath(name);
  for (let i = 0; i < f.length; i++) {
    h ^= f.charCodeAt(i);
    h = Math.imul(h, 0x01000193) >>> 0;
  }
  return h % nshards;
}

const toEntry = <T extends Item>(dir: string, name: string, s: Stored<T>): T => ({ path: joinPath(dir, name), ...s }) as unknown as T;

function toStored<T extends Item>(e: T): Stored<T> {
  const { path: _path, ...rest } = e;
  return rest;
}

export class Tree<T extends Item = Entry> {
  private cache = new Map<string, DirCache<T>>();
  private cachedEntries = 0;

  constructor(
    private readonly db: Db,
    private readonly table: "dirent" | "gone" = "dirent",
  ) {}

  private key(ns: string, dir: string): string {
    return `${ns}\n${dir}`;
  }

  /** All entries of one directory (empty when it has none). */
  private dir(ns: string, dir: string): DirCache<T> {
    const key = this.key(ns, dir);
    const hit = this.cache.get(key);
    if (hit !== undefined) {
      this.cache.delete(key);
      this.cache.set(key, hit);
      return hit;
    }
    const rows = this.db.all<{ nshards: number; data: string }>(`SELECT nshards, data FROM ${this.table} WHERE ns = ? AND dir = ?`, ns, dir);
    const entries = new Map<string, Stored<T>>();
    for (const r of rows) for (const [name, s] of Object.entries(JSON.parse(r.data) as Record<string, Stored<T>>)) entries.set(name, s);
    const loaded: DirCache<T> = { nshards: rows[0]?.nshards ?? 1, entries };
    this.remember(key, loaded);
    return loaded;
  }

  private remember(key: string, d: DirCache<T>): void {
    const old = this.cache.get(key);
    if (old !== undefined) this.cachedEntries -= old.entries.size;
    this.cache.delete(key);
    this.cache.set(key, d);
    this.cachedEntries += d.entries.size;
    while (this.cachedEntries > CACHE_MAX_ENTRIES && this.cache.size > 1) {
      const [oldest, value] = this.cache.entries().next().value as [string, DirCache<T>];
      this.cache.delete(oldest);
      this.cachedEntries -= value.entries.size;
    }
  }

  forget(ns?: string): void {
    if (ns === undefined) {
      this.cache.clear();
      this.cachedEntries = 0;
      return;
    }
    for (const [k, v] of this.cache) {
      if (k.startsWith(`${ns}\n`)) {
        this.cache.delete(k);
        this.cachedEntries -= v.entries.size;
      }
    }
  }

  get(ns: string, path: string): T | null {
    if (path === "") return null;
    const dir = parentOf(path);
    const s = this.dir(ns, dir).entries.get(nameOf(path));
    return s === undefined ? null : toEntry<T>(dir, nameOf(path), s);
  }

  /** Direct children of `dir` (unsorted). */
  children(ns: string, dir: string): T[] {
    const d = this.dir(ns, dir);
    return [...d.entries].map(([name, s]) => toEntry<T>(dir, name, s));
  }

  childCount(ns: string, dir: string): number {
    return this.dir(ns, dir).entries.size;
  }

  /** Names in `dir` whose fold equals `name`'s, other than `name` itself. */
  foldSiblings(ns: string, dir: string, name: string): string[] {
    const fold = foldPath(name);
    const out: string[] = [];
    for (const n of this.dir(ns, dir).entries.keys()) if (n !== name && foldPath(n) === fold) out.push(n);
    return out;
  }

  /**
   * Every entry strictly below `root` (not `root` itself), read straight from SQLite in one range scan. Throws through
   * `onTooMany` when more than `limit` entries exist.
   */
  descendants(ns: string, root: string, limit = Infinity, onTooMany?: (n: number) => never): T[] {
    const rows =
      root === ""
        ? this.db.all<{ dir: string; data: string }>(`SELECT dir, data FROM ${this.table} WHERE ns = ?`, ns)
        : this.db.all<{ dir: string; data: string }>(inFolder(this.table), ...folder(ns, root));
    const out: T[] = [];
    for (const r of rows) {
      for (const [name, s] of Object.entries(JSON.parse(r.data) as Record<string, Stored<T>>)) {
        out.push(toEntry<T>(r.dir, name, s));
        if (out.length > limit && onTooMany !== undefined) onTooMany(out.length);
      }
    }
    return out;
  }

  /**
   * Every entry of a namespace at this moment, one directory after the other. The rows are read at once and let go one by
   * one: as entries a large index does not fit into the object's memory.
   */
  *all(ns: string): Generator<T, void> {
    // As bytes: one name that is not Latin makes the text of its whole row take twice the room.
    const rows = this.db.all<{ dir: string; data: ArrayBuffer }>(`SELECT dir, CAST(data AS BLOB) AS data FROM ${this.table} WHERE ns = ? ORDER BY dir DESC, shard DESC`, ns);
    const utf8 = new TextDecoder();
    for (let r = rows.pop(); r !== undefined; r = rows.pop()) {
      for (const [name, s] of Object.entries(JSON.parse(utf8.decode(r.data)) as Record<string, Stored<T>>)) yield toEntry<T>(r.dir, name, s);
    }
  }

  /** The first path strictly below `root` that `match` takes. It holds one row at a time, so any size will do. */
  find(ns: string, root: string, match: (path: string) => boolean): string | null {
    const rows = this.db.sql.exec<{ dir: string; data: string }>(inFolder(this.table), ...folder(ns, root));
    for (const r of rows) {
      for (const name of Object.keys(JSON.parse(r.data) as Record<string, Stored<T>>)) if (match(joinPath(r.dir, name))) return joinPath(r.dir, name);
    }
    return null;
  }

  /** The folders with rows at or below `root`. */
  dirs(ns: string, root: string): string[] {
    const rows =
      root === ""
        ? this.db.all<{ dir: string }>(`SELECT DISTINCT dir FROM ${this.table} WHERE ns = ?`, ns)
        : this.db.all<{ dir: string }>(`SELECT DISTINCT dir FROM (${inFolder(this.table)})`, ...folder(ns, root));
    return rows.map((r) => r.dir);
  }

  /** Directories that have rows (for walking the index in path order). */
  hasRows(ns: string, dir: string): boolean {
    return this.db.one(`SELECT 1 AS x FROM ${this.table} WHERE ns = ? AND dir = ? LIMIT 1`, ns, dir) !== null;
  }

  /**
   * Writes the staged changes (path → entry, or null to delete) and returns the hook that updates the cache; call it
   * only after the surrounding transaction committed.
   */
  write(ns: string, staged: Map<string, T | null>): () => void {
    const byDir = new Map<string, Map<string, T | null>>();
    for (const [path, e] of staged) {
      const dir = parentOf(path);
      let m = byDir.get(dir);
      if (m === undefined) byDir.set(dir, (m = new Map()));
      m.set(nameOf(path), e);
    }
    const updates: [string, DirCache<T>][] = [];
    for (const [dir, changes] of byDir) {
      const current = this.dir(ns, dir);
      const entries = new Map(current.entries);
      for (const [name, e] of changes) {
        if (e === null) entries.delete(name);
        else entries.set(name, toStored(e));
      }
      const nshards = this.writeDir(ns, dir, current.nshards, entries, new Set(changes.keys()));
      updates.push([this.key(ns, dir), { nshards, entries }]);
    }
    return () => {
      for (const [key, d] of updates) this.remember(key, d);
    };
  }

  private writeDir(ns: string, dir: string, oldShards: number, entries: Map<string, Stored<T>>, changed: Set<string>): number {
    if (entries.size === 0) {
      this.db.run(`DELETE FROM ${this.table} WHERE ns = ? AND dir = ?`, ns, dir);
      return 1;
    }
    const json = new Map<string, string>();
    for (const [name, s] of entries) json.set(name, JSON.stringify(s));
    const fits = (n: number) => {
      const sizes = new Array<number>(n).fill(2);
      for (const [name, j] of json) sizes[shardOf(name, n)]! += utf8Bytes(name) + j.length + 4;
      return sizes.every((x) => x <= DIR_ROW_MAX_BYTES);
    };
    let nshards = oldShards;
    if (!fits(nshards)) {
      nshards = 1;
      while (!fits(nshards) && nshards < 1 << 16) nshards *= 2;
    }
    const dirty = new Set<number>();
    if (nshards !== oldShards) for (let i = 0; i < nshards; i++) dirty.add(i);
    else for (const name of changed) dirty.add(shardOf(name, nshards));
    const parts = new Map<number, string[]>();
    for (const [name, j] of json) {
      const shard = shardOf(name, nshards);
      if (!dirty.has(shard)) continue;
      let list = parts.get(shard);
      if (list === undefined) parts.set(shard, (list = []));
      list.push(`${JSON.stringify(name)}:${j}`);
    }
    if (nshards !== oldShards) this.db.run(`DELETE FROM ${this.table} WHERE ns = ? AND dir = ?`, ns, dir);
    for (const shard of dirty) {
      const list = parts.get(shard);
      if (list === undefined) {
        this.db.run(`DELETE FROM ${this.table} WHERE ns = ? AND dir = ? AND shard = ?`, ns, dir, shard);
        continue;
      }
      this.db.run(
        `INSERT INTO ${this.table} (ns, dir, shard, nshards, data) VALUES (?, ?, ?, ?, ?) ON CONFLICT (ns, dir, shard) DO UPDATE SET nshards = excluded.nshards, data = excluded.data`,
        ns,
        dir,
        shard,
        nshards,
        `{${list.join(",")}}`,
      );
    }
    return nshards;
  }

  /** Removes every row of a namespace (purge of a whole tree is done by commits; this is for tests and resets). */
  dropNamespace(ns: string): void {
    this.db.run(`DELETE FROM ${this.table} WHERE ns = ?`, ns);
    this.forget(ns);
  }
}
