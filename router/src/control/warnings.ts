// Router-raised status warnings (files-api.md §3.2 warning codes; deviceId null). Device warnings live with devices.
import type { JsonObject, Warning, WarningCode } from "../../../contracts/ts/src/index.ts";
import { DAY_MS } from "../lib/clock.ts";
import type { Db } from "./db.ts";

interface StoredWarning {
  key: string;
  code: WarningCode;
  message: string;
  details: JsonObject | null;
  at: number;
  until: number;
}

const MAX_WARNINGS = 50;

export class Warnings {
  private cache: StoredWarning[] | null = null;

  constructor(
    private readonly db: Db,
    private readonly onChange: () => void,
  ) {}

  private load(): StoredWarning[] {
    this.cache ??= this.db.getMeta<StoredWarning[]>("warnings") ?? [];
    return this.cache;
  }

  private save(list: StoredWarning[]): void {
    this.cache = list;
    this.db.setMeta("warnings", list);
  }

  /** Raises (or refreshes) a warning; `key` dedupes, default code + details. */
  raise(code: WarningCode, message: string, details: JsonObject | null, at: number, opts: { key?: string; ttlMs?: number } = {}): void {
    const key = opts.key ?? `${code}:${JSON.stringify(details)}`;
    const list = this.load().filter((w) => w.key !== key && w.until > at);
    list.push({ key, code, message, details, at, until: at + (opts.ttlMs ?? 7 * DAY_MS) });
    while (list.length > MAX_WARNINGS) list.shift();
    this.save(list);
    this.onChange();
  }

  clear(code: WarningCode, key?: string): void {
    const list = this.load();
    const kept = list.filter((w) => !(w.code === code && (key === undefined || w.key === key)));
    if (kept.length !== list.length) {
      this.save(kept);
      this.onChange();
    }
  }

  has(code: WarningCode, at: number, key?: string): boolean {
    return this.load().some((w) => w.code === code && w.until > at && (key === undefined || w.key === key));
  }

  list(at: number): Warning[] {
    return this.load()
      .filter((w) => w.until > at)
      .map((w) => ({ code: w.code, message: w.message, details: w.details, deviceId: null }));
  }

  /** `security_event` (auth.md §4.4, §11). `only`: the newest one with it takes the place of the one before, so many push nothing else out. */
  security(event: string, details: JsonObject, at: number, only?: string): void {
    this.raise("security_event", `Security event: ${event}`, { event, ...details }, at, { key: `security_event:${event}:${only ?? at}` });
  }
}
