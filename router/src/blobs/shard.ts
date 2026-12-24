// One of the objects that hold the router's own storage (state.md §2.4): what a bucket would hold, under the same keys.
import { DurableObject } from "cloudflare:workers";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import type { Result } from "../control/types.ts";
import type { Env } from "../env.ts";
import { now } from "../lib/clock.ts";
import { sha256Hex } from "../lib/crypto.ts";
import { toFilesError } from "../lib/http.ts";
import { platformLimit } from "../lib/platform.ts";
import type { StoredObject } from "../lib/store.ts";

/** A part of a stored object, at most doPieceMaxBytes. */
export interface Piece {
  key: string;
  offset: number;
  /** Bytes of the whole object. */
  size: number;
  data: Uint8Array;
}

export type Written = "stored" | "existed" | "digest_mismatch";

/** `obj` has the first row of each object and `rest` the others: a check or a listing never reads those. */
const TABLES = ["obj", "rest"] as const;
type Table = (typeof TABLES)[number];
const COLUMNS =
  "(place INTEGER PRIMARY KEY, key TEXT NOT NULL, offset INTEGER NOT NULL, size INTEGER NOT NULL, at INTEGER NOT NULL, data BLOB NOT NULL)";

const PLACES = 64;
const NUMBERS = 2 ** 46;

/**
 * The first of the 64 places that the rows of a key can take in a table; it never changes (D-501). Two keys may have the
 * same number, so each row names its key. Blobs lie from 0 on and every other key below: a listing of one kind does not
 * read the other.
 */
export function placeOf(key: string): number {
  let n = 0;
  for (let i = 0; i < key.length; i++) n = (n * 31 + key.charCodeAt(i)) % NUMBERS;
  return (key.startsWith("blobs/") ? n : n - NUMBERS) * PLACES;
}

export class Blobs extends DurableObject<Env> {
  private readonly sql = this.ctx.storage.sql;
  /** The tables there are. Nothing is made before the first write: a used-up free day refuses every statement that may write. */
  private readonly tables = new Set(this.sql.exec<{ name: string }>("SELECT name FROM sqlite_master").toArray().map((t) => t.name));

  /** Errors travel as values, as those of `Control` do. */
  private async answer<T>(fn: () => T | Promise<T>): Promise<Result<T>> {
    try {
      return { ok: true, value: await fn() };
    } catch (err) {
      return { ok: false, error: toFilesError(platformLimit(err) ?? err).toBody() };
    }
  }

  private make(table: string, columns: string): void {
    if (!this.tables.has(table)) this.sql.exec(`CREATE TABLE ${table} ${columns}`);
    this.tables.add(table);
  }

  /** Runs a statement on the rows of one key; `more` are further conditions. */
  private rows<T extends object>(verb: string, table: Table, key: string, more = "", ...args: number[]): T[] {
    if (!this.tables.has(table)) return [];
    const from = placeOf(key);
    return this.sql.exec(`${verb} FROM ${table} WHERE place BETWEEN ? AND ? AND key = ? ${more}`, from, from + PLACES - 1, key, ...args).toArray() as T[];
  }

  /** Those of the keys that are stored. */
  heads(keys: string[]): Promise<Result<StoredObject[]>> {
    return this.answer(() => keys.flatMap((key) => this.rows<StoredObject>("SELECT key, size, at AS uploaded", "obj", key)));
  }

  /** The bytes [offset, offset + length) of each object, as far as it goes; null for one that is not stored. */
  read(parts: { key: string; offset: number; length: number }[]): Promise<Result<({ size: number; data: Uint8Array } | null)[]>> {
    return this.answer(() => parts.map((p) => this.slice(p.key, p.offset, p.length)));
  }

  private slice(key: string, offset: number, length: number): { size: number; data: Uint8Array } | null {
    const [head] = this.rows<{ size: number }>("SELECT size", "obj", key);
    if (head === undefined) return null;
    const end = Math.min(offset + length, head.size);
    const rows = TABLES.flatMap((table) => this.rows<{ offset: number; data: ArrayBuffer }>("SELECT offset, data", table, key, "AND offset < ? AND offset + length(data) > ?", end, offset));
    // The usual call asks for exactly one row: its bytes go as they are.
    if (rows.length === 1 && rows[0]!.offset === offset && rows[0]!.data.byteLength === end - offset) return { size: head.size, data: new Uint8Array(rows[0]!.data) };
    const data = new Uint8Array(Math.max(0, end - offset));
    let filled = 0;
    for (const r of rows) {
      const part = new Uint8Array(r.data).subarray(Math.max(offset - r.offset, 0), end - r.offset);
      data.set(part, Math.max(r.offset - offset, 0));
      filled += part.byteLength;
    }
    if (filled !== data.byteLength) throw new FilesError("blob_missing", "a part of a stored object is missing", { key });
    return { size: head.size, data };
  }

  /** Create-only, and all of the pieces or none. The first piece of an object comes last: with it the object exists. */
  write(pieces: Piece[]): Promise<Result<Written[]>> {
    return this.insert(pieces, () => {
      // The files move to a bucket, and a Worker from before that deploy asks: the move may be past what it stores now.
      if (this.env.LUNAFOLD_STORAGE !== "do" || this.tables.has("sealed")) throw new FilesError("unavailable", "the files move to a bucket; try again");
    });
  }

  /** The same for a Worker that has a bucket too, as long as this object has not used its part of the room (D-509). */
  keep(pieces: Piece[]): Promise<Result<Written[]>> {
    return this.insert(pieces, () => {
      if (this.sql.databaseSize >= DEFAULTS.doRoomBytes / DEFAULTS.doShards) throw new FilesError("insufficient_storage", "the router's own storage is full", { limitName: "doStorage" });
    });
  }

  private insert(pieces: Piece[], check: () => void): Promise<Result<Written[]>> {
    return this.answer(async () => {
      // Who has all bytes of a blob checks them: this object for a blob of one row, the Worker for a longer one.
      const wrong = await Promise.all(pieces.map(async (p) => p.data.byteLength === p.size && p.key.startsWith("blobs/") && p.key !== `blobs/${await sha256Hex(p.data)}`));
      // Nothing waits from here on.
      check();
      for (const table of TABLES) this.make(table, COLUMNS);
      return this.ctx.storage.transactionSync(() => pieces.map((p, i) => (wrong[i] ? "digest_mismatch" : this.store(p))));
    });
  }

  private store(p: Piece): Written {
    const from = placeOf(p.key);
    const near = (table: Table) =>
      this.sql.exec<{ place: number; key: string; offset: number; n: number }>(`SELECT place, key, offset, length(data) AS n FROM ${table} WHERE place BETWEEN ? AND ?`, from, from + PLACES - 1).toArray();
    const firsts = near("obj");
    if (firsts.some((r) => r.key === p.key)) return "existed";
    // Rows of an upload that broke off, maybe cut in another way: those under this one go, so rows never overlap.
    const others = near("rest");
    const end = p.offset + p.data.byteLength;
    let total = p.data.byteLength;
    for (const r of others) {
      if (r.key !== p.key) continue;
      if (r.offset < end && r.offset + r.n > p.offset) this.sql.exec("DELETE FROM rest WHERE place = ?", r.place);
      else total += r.n;
    }
    if (p.offset === 0 && total !== p.size) throw new FilesError("unavailable", "a part of this upload did not arrive; try again");
    const taken = (p.offset === 0 ? firsts : others).map((r) => r.place);
    let place = from;
    while (taken.includes(place)) place++;
    if (place === from + PLACES) throw new FilesError("internal", "no place is left for this object", { key: p.key });
    this.sql.exec(`INSERT INTO ${p.offset === 0 ? "obj" : "rest"} (place, key, offset, size, at, data) VALUES (?, ?, ?, ?, ?, ?)`, place, p.key, p.offset, p.size, now(), p.data);
    return "stored";
  }

  /** The keys below a prefix that lie after the key `after`: first those that are not blobs, then the blobs. */
  list(prefix: string, after: string, limit: number): Promise<Result<StoredObject[]>> {
    return this.answer(() => {
      if (!this.tables.has("obj")) return [];
      const blobs = prefix.startsWith("blobs/");
      const [last] = this.rows<{ place: number }>("SELECT place", "obj", after);
      const from = after !== "" ? (last?.place ?? placeOf(after) - 1) : blobs ? -1 : Number.MIN_SAFE_INTEGER;
      const to = blobs || "blobs/".startsWith(prefix) ? Number.MAX_SAFE_INTEGER : 0;
      return this.sql
        .exec("SELECT key, size, at AS uploaded FROM obj WHERE place > ? AND place < ? AND key >= ? AND key < ? ORDER BY place LIMIT ?", from, to, prefix, `${prefix}\uffff`, limit)
        .toArray() as object[] as StoredObject[];
    });
  }

  /** The objects that are here longest, as many as have `bytes` together. */
  oldest(bytes: number): Promise<Result<StoredObject[]>> {
    return this.answer(() => {
      const all = this.tables.has("obj") ? (this.sql.exec("SELECT key, size, at AS uploaded FROM obj ORDER BY at").toArray() as object[] as StoredObject[]) : [];
      let n = 0;
      for (let sum = 0; n < all.length && sum < bytes; n++) sum += all[n]!.size;
      return all.slice(0, n);
    });
  }

  remove(keys: string[]): Promise<Result<null>> {
    return this.answer(() => {
      for (const key of keys) for (const table of TABLES) this.rows("DELETE", table, key);
      return null;
    });
  }

  /** Deletes what an upload that broke off long ago left, and returns the bytes in use: pages that deletes freed do not count. */
  tidy(): Promise<Result<number>> {
    return this.answer(() => {
      if (this.tables.has("rest")) {
        this.sql.exec(
          `DELETE FROM rest WHERE at < ? AND NOT EXISTS (SELECT 1 FROM obj WHERE obj.place BETWEEN rest.place & ${-PLACES} AND rest.place | ${PLACES - 1} AND obj.key = rest.key)`,
          now() - DEFAULTS.doLeftoverMaxAgeMs,
        );
      }
      return this.sql.databaseSize;
    });
  }

  /**
   * The move to a bucket is about to list this object: it takes no more pieces, for good. `write` cannot leave that to the
   * variable alone, because after a deploy a busy object may go on with the version and the variables from before (D-506).
   */
  seal(): Promise<Result<null>> {
    return this.answer(() => {
      this.make("sealed", "(at INTEGER)");
      return null;
    });
  }
}
