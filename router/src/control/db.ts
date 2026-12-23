import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DAY_MS, nextUtcMidnight, now, utcDay } from "../lib/clock.ts";
import { SCHEMA_SQL, SCHEMA_VERSION } from "./schema.ts";

export type SqlValue = ArrayBuffer | string | number | null;
export type Row = Record<string, SqlValue>;

/** Thin helpers over the DO's synchronous SQLite API; counts rows written for the Free plan's daily quota. */
export class Db {
  /** Rows written since the last `takeRowsWritten()`. */
  private written = 0;

  constructor(
    private readonly storage: DurableObjectStorage,
    readonly sql: SqlStorage = storage.sql,
  ) {}

  migrate(): void {
    this.sql.exec(SCHEMA_SQL);
    // A column that came later than its table (`CREATE TABLE IF NOT EXISTS` leaves a table as it is).
    if (!this.all<{ name: string }>("PRAGMA table_info(ns)").some((c) => c.name === "proj_seq")) this.sql.exec("ALTER TABLE ns ADD COLUMN proj_seq INTEGER NOT NULL DEFAULT 0");
    const row = this.one<{ v: string }>("SELECT v FROM meta WHERE k = 'schema_version'");
    if (row === null) this.run("INSERT INTO meta (k, v) VALUES ('schema_version', ?)", String(SCHEMA_VERSION));
  }

  all<T extends object = Row>(query: string, ...args: SqlValue[]): T[] {
    try {
      return this.sql.exec(query, ...args).toArray() as unknown as T[];
    } catch (err) {
      throw mapSqlError(err);
    }
  }

  /** The rows one at a time, for tables too large to hold at once. The loop over them must not wait or write. */
  *each<T extends object = Row>(query: string, ...args: SqlValue[]): Generator<T, void> {
    try {
      yield* this.sql.exec(query, ...args) as unknown as Iterable<T>;
    } catch (err) {
      throw mapSqlError(err);
    }
  }

  one<T extends object = Row>(query: string, ...args: SqlValue[]): T | null {
    return this.all<T>(query, ...args)[0] ?? null;
  }

  run(query: string, ...args: SqlValue[]): number {
    try {
      const cursor = this.sql.exec(query, ...args);
      cursor.toArray();
      this.written += cursor.rowsWritten;
      return cursor.rowsWritten;
    } catch (err) {
      throw mapSqlError(err);
    }
  }

  /** One SQLite transaction; everything or nothing. Nested calls join the outer transaction. */
  tx<T>(fn: () => T): T {
    if (this.depth > 0) return fn();
    this.depth += 1;
    try {
      return this.storage.transactionSync(fn);
    } catch (err) {
      throw mapSqlError(err);
    } finally {
      this.depth -= 1;
    }
  }

  private depth = 0;

  takeRowsWritten(): number {
    const n = this.written;
    this.written = 0;
    return n;
  }

  get databaseSize(): number {
    return this.sql.databaseSize;
  }

  getMeta<T>(key: string): T | null {
    const row = this.one<{ v: string }>("SELECT v FROM meta WHERE k = ?", key);
    return row === null ? null : (JSON.parse(row.v) as T);
  }

  setMeta(key: string, value: unknown): void {
    this.run("INSERT INTO meta (k, v) VALUES (?, ?) ON CONFLICT (k) DO UPDATE SET v = excluded.v", key, JSON.stringify(value));
  }

  deleteMeta(key: string): void {
    this.run("DELETE FROM meta WHERE k = ?", key);
  }
}

function mapSqlError(err: unknown): unknown {
  if (err instanceof FilesError) return err;
  const text = String((err as Error)?.message ?? err);
  if (/SQLITE_FULL|database or disk is full/i.test(text)) {
    return new FilesError("insufficient_storage", "the router's database is full", { limitName: "doStorage" });
  }
  if (/exceeded.*(rows|quota)|quota.*exceeded/i.test(text)) {
    const at = now();
    return new FilesError("platform_quota_exceeded", "a Cloudflare daily quota is used up", {
      quota: "doRowsWrittenPerDay",
      resetAt: nextUtcMidnight(at),
      retryAfterMs: nextUtcMidnight(at) - at,
    });
  }
  return err;
}

/** Free-plan row-write budget per UTC day (config.md §9 `doRowsWrittenPerDay`), persisted lazily in `meta`. */
export class RowQuota {
  private day = "";
  private used = 0;
  private unsaved = 0;

  constructor(
    private readonly db: Db,
    private readonly limit: number | null,
  ) {}

  private load(at: number): void {
    const day = utcDay(at);
    if (day === this.day) return;
    const saved = this.db.getMeta<{ day: string; used: number }>("rows_written");
    this.day = day;
    this.used = saved !== null && saved.day === day ? saved.used : 0;
    this.unsaved = 0;
  }

  /** Throws `platform_quota_exceeded` when today's budget is spent (writes refused before they start). */
  check(at: number): void {
    if (this.limit === null) return;
    this.load(at);
    if (this.used >= this.limit) {
      throw new FilesError("platform_quota_exceeded", "the Free plan's daily row-write quota is used up", {
        quota: "doRowsWrittenPerDay",
        resetAt: nextUtcMidnight(at),
        retryAfterMs: nextUtcMidnight(at) - at,
      });
    }
  }

  /** Adds the rows the DB wrote; persists every 1000 rows so a restart loses little. */
  record(at: number): void {
    const n = this.db.takeRowsWritten();
    if (this.limit === null || n === 0) return;
    this.load(at);
    this.used += n;
    this.unsaved += n;
    if (this.unsaved >= 1000) {
      this.unsaved = 0;
      this.db.setMeta("rows_written", { day: this.day, used: this.used });
      this.db.takeRowsWritten();
    }
  }

  /** Percent of the daily quota used (0 on Paid). */
  percent(at: number): number {
    if (this.limit === null) return 0;
    this.load(at);
    return Math.floor((this.used * 100) / this.limit);
  }
}

export const DAYS = (n: number) => n * DAY_MS;
