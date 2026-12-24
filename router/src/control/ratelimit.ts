// Failure counters per (kind, client IP or IPv6 /64) over rateWindowMs (auth.md §10). Only failures write rows.
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { clientIpKey } from "../lib/http.ts";
import type { Db } from "./db.ts";
import type { Warnings } from "./warnings.ts";

export type FailureKind = "app_password" | "login" | "code" | "token";

const LIMITS: Record<FailureKind, number | null> = {
  app_password: DEFAULTS.appPasswordFailuresMax,
  login: DEFAULTS.loginFailuresMax,
  code: DEFAULTS.codeFailuresMax,
  token: null,
};

const keyOf = (kind: FailureKind, ip: string | null): string => `${kind}:${clientIpKey(ip)}`;

export class RateLimiter {
  constructor(
    private readonly db: Db,
    private readonly warnings: Warnings,
  ) {}

  private bump(key: string, at: number): { n: number; until: number } {
    const row = this.db.one<{ n: number; until: number }>("SELECT n, until FROM rate WHERE k = ?", key);
    const next = row === null || row.until <= at ? { n: 1, until: at + DEFAULTS.rateWindowMs } : { n: row.n + 1, until: row.until };
    this.db.run(
      "INSERT INTO rate (k, n, until) VALUES (?, ?, ?) ON CONFLICT (k) DO UPDATE SET n = excluded.n, until = excluded.until",
      key,
      next.n,
      next.until,
    );
    return next;
  }

  /** When this address may try again, once it used up its failures of this kind; until then what it sends counts for nothing. */
  spent(kind: FailureKind, ip: string | null, at: number): number | null {
    const limit = LIMITS[kind];
    if (limit === null) return null;
    const row = this.db.one<{ n: number; until: number }>("SELECT n, until FROM rate WHERE k = ?", keyOf(kind, ip));
    return row !== null && row.n >= limit && at < row.until ? row.until : null;
  }

  /**
   * Records one failed attempt and returns the error to answer: `429 rate_limited` above the limit, else `fallback`.
   * Callers check the presented credential first, so a valid credential is never refused here (auth.md §10). Above the
   * limit nothing is written: whoever goes on would use up the rows that a day has.
   * Total failures of all IPs above authFailuresWarnPerWindow raise `auth_failures_high` (SEC-17).
   */
  fail(kind: FailureKind, ip: string | null, at: number, fallback: FilesError): FilesError {
    const until = this.spent(kind, ip, at);
    if (until !== null) return limited(until - at);
    const total = this.bump("total", at);
    if (total.n === DEFAULTS.authFailuresWarnPerWindow + 1) {
      this.warnings.raise(
        "auth_failures_high",
        "Many failed sign-in attempts",
        { failures: total.n, windowMs: DEFAULTS.rateWindowMs },
        at,
        { key: "auth_failures_high", ttlMs: DEFAULTS.rateWindowMs },
      );
    }
    if (LIMITS[kind] !== null) this.bump(keyOf(kind, ip), at);
    return fallback;
  }

  /** Drops expired counters (alarm). */
  prune(at: number): void {
    this.db.run("DELETE FROM rate WHERE until <= ?", at);
  }
}

export function limited(retryAfterMs: number): FilesError {
  return new FilesError("rate_limited", "too many attempts; try again later", { retryAfterMs: Math.max(1000, retryAfterMs) });
}
