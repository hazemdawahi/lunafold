import { DEFAULTS, FREE_PLAN_DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DAY_MS, nextUtcMidnight, now, utcDay } from "../lib/clock.ts";
import { platformLimit } from "../lib/platform.ts";
import { SCHEMA_SQL, SCHEMA_VERSION } from "./schema.ts";

export type SqlValue = ArrayBuffer | string | number | null;
export type Row = Record<string, SqlValue>;

/** The columns that came later than their table. */
const LATER_COLUMNS = [
  ["ns", "proj_seq", "INTEGER NOT NULL DEFAULT 0"],
  ["ns", "changes", "INTEGER NOT NULL DEFAULT 0"],
  ["ns", "git_files", "INTEGER"], // stays NULL in a space from before: only a look at all of its files could say it
  ["log", "signs", "TEXT"],
  ["value_file", "edited", "INTEGER"],
  ["value_file", "stays", "TEXT"],
  ["value_copy", "edited", "INTEGER"],
] as const;

/** Thin helpers over the DO's synchronous SQLite API; counts rows written for the Free plan's daily quota. */
export class Db {
  /** Rows written since the last `takeRowsWritten()`. */
  private written = 0;

  constructor(
    private readonly storage: DurableObjectStorage,
    readonly sql: SqlStorage = storage.sql,
  ) {}

  /**
   * Makes only what is missing. On a day whose free rows are used up Cloudflare refuses every statement that may write,
   * also CREATE TABLE IF NOT EXISTS for a table that is there, and then the object could not even start (D-504).
   */
  migrate(): void {
    const made = new Set(this.all<{ name: string }>("SELECT name FROM sqlite_master").map((r) => r.name));
    for (const [sql, name] of SCHEMA_SQL.matchAll(/CREATE (?:TABLE|(?:UNIQUE )?INDEX) IF NOT EXISTS (\w+)[^;]*/g)) if (!made.has(name!)) this.run(sql);
    for (const [table, column, type] of LATER_COLUMNS) {
      if (!this.all<{ name: string }>(`SELECT name FROM pragma_table_info('${table}')`).some((c) => c.name === column)) this.run(`ALTER TABLE ${table} ADD COLUMN ${column} ${type}`);
    }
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

  /** Whether the hub's own day is over; `RowQuota` answers it. */
  dayOver = (): boolean => false;

  /**
   * A write that only notes a time. On a day whose free rows are used up it is left out, and the request goes on (D-504);
   * then the answer is false. The hub's own day ends first (D-1126), and from there on only the count of the day is
   * written (`always`): an object that wakes up has to know that its day is over.
   */
  note(write: () => void, always = false): boolean {
    if (!always && this.dayOver()) return false;
    try {
      write();
      return true;
    } catch (err) {
      if (err instanceof FilesError && err.code === "platform_quota_exceeded") return false;
      throw err;
    }
  }

  /** Rows that Cloudflare counts beside those of the statements here: alarms, and the contents in the own storage. */
  addRows(n: number): void {
    this.written += n;
  }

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

const mapSqlError = (err: unknown): unknown => (err instanceof FilesError ? err : (platformLimit(err) ?? err));

/** Rows and requests between two saves of their count, which is a row itself. */
const SAVE_EVERY = 100;
/** Messages of a socket that are one request (files-api.md §3.3). */
const MESSAGES_A_REQUEST = 20;

/** The hub's own part of a daily quota. It ends its day before Cloudflare does, which then refuses reading too (D-1126). */
export const ownDay = (quota: number): number => Math.floor((quota * (100 - DEFAULTS.doDayMarginPercent)) / 100);

/**
 * What the hub used of the Free plan's UTC day (config.md §9 `doRowsWrittenPerDay`, `doRequestsPerDay`), saved in `meta`
 * now and then. Cloudflare does not say how much is left, so this is the hub's own count.
 */
export class RowQuota {
  private day = "";
  private used = 0;
  private requests = 0;
  private messages = 0;
  private unsaved = 0;
  /** The count as it was saved when the object woke up, until it saves one itself. */
  private woken: { used: number; requests: number; messages: number } | null = null;
  /** Whether the saved count says that the day is over. */
  private ended = false;

  /** `forwarded`: the tunnels' messages of the day, which have a count of their own (daycount.ts). */
  constructor(
    private readonly db: Db,
    private readonly limit: number | null,
    private readonly requestLimit: number = ownDay(FREE_PLAN_DEFAULTS.doRequestsPerDay),
    private readonly forwarded: (at: number) => number = () => 0,
  ) {
    db.dayOver = () => this.percent(now()) >= 100;
  }

  private load(at: number): void {
    const day = utcDay(at);
    if (day === this.day) return;
    const saved = this.db.getMeta<{ day: string; used: number; requests?: number; messages?: number }>("rows_written");
    const today = saved?.day === day ? saved : null;
    this.day = day;
    this.used = today?.used ?? 0;
    this.requests = today?.requests ?? 0;
    this.messages = today?.messages ?? 0;
    this.woken = { used: this.used, requests: this.requests, messages: this.messages };
    this.unsaved = Math.random() * SAVE_EVERY; // see record
    this.ended = this.percent(at) >= 100;
  }

  /** Throws `platform_quota_exceeded` when the hub's day is over: writes are refused before they start. */
  check(at: number): void {
    this.checkReserve(at, 0);
  }

  /** Throws it already when only this share of the day is left: uploads leave it to the rest of the hub (D-504, D-805). */
  checkReserve(at: number, reserve: number): void {
    const { percent, quota } = this.spent(at);
    if (percent >= 100 - reserve) throw this.exceeded(at, quota);
  }

  private exceeded(at: number, quota: string): FilesError {
    const resetAt = nextUtcMidnight(at);
    return new FilesError("platform_quota_exceeded", "the Free plan's daily quota is used up", { quota, resetAt, retryAfterMs: resetAt - at });
  }

  /**
   * Adds the rows that the DB wrote, requests, and messages of sockets. `Control` sleeps after ten quiet seconds and
   * forgets what it has not saved: with one person at work, nearly all. So its first save comes at a random point, and what
   * is added right then counts for a hundred. That makes up for what was forgotten: over a day the count is right. The end
   * of the day is saved at once, as it is: an object that wakes up after it has to know.
   */
  record(at: number, requests = 0, messages = 0): void {
    const rows = this.db.takeRowsWritten();
    const n = rows + requests + messages / MESSAGES_A_REQUEST;
    if (this.limit === null || n === 0) return;
    this.load(at);
    this.used += rows;
    this.requests += requests;
    this.messages += messages;
    this.unsaved += n;
    const ends = !this.ended && this.percent(at) >= 100;
    if (this.unsaved < SAVE_EVERY && !ends) return;
    this.unsaved = 0;
    if (this.woken !== null && !ends) {
      const times = Math.max(1, SAVE_EVERY / n);
      this.used = this.woken.used + Math.round(rows * times);
      this.requests = this.woken.requests + requests * times;
      this.messages = this.woken.messages + messages * times;
    }
    this.woken = null;
    this.used += 1; // this save
    this.ended = this.percent(at) >= 100;
    this.db.note(() => this.db.setMeta("rows_written", { day: this.day, used: this.used, requests: Math.ceil(this.requests), messages: Math.ceil(this.messages) }), true);
    this.db.takeRowsWritten();
  }

  /** The requests of the day with each message as one, but the tunnels' (stream.md §12.5). */
  entries(at: number): number {
    this.load(at);
    return this.requests + this.messages;
  }

  /** How much of the day is used, in percent, and of which quota: the one that ends first (0 on Paid). */
  spent(at: number): { percent: number; quota: "doRowsWrittenPerDay" | "doRequestsPerDay" } {
    if (this.limit === null) return { percent: 0, quota: "doRowsWrittenPerDay" };
    this.load(at);
    const rows = Math.floor((this.used * 100) / this.limit);
    const all = this.requests + (this.messages + this.forwarded(at)) / MESSAGES_A_REQUEST;
    const requests = Math.floor((all * 100) / this.requestLimit);
    return requests > rows ? { percent: requests, quota: "doRequestsPerDay" } : { percent: rows, quota: "doRowsWrittenPerDay" };
  }

  percent(at: number): number {
    return this.spent(at).percent;
  }
}

export const DAYS = (n: number) => n * DAY_MS;
