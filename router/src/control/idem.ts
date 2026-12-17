// Idempotency records (files-api.md §1): (principal kind, principal id, route, key) → request hash, status, body.
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { ulidTime } from "../lib/ids.ts";
import type { Db } from "./db.ts";

export interface IdemScope {
  principalKind: string;
  principalId: string;
  route: string;
  key: string;
}

export const idemRecordKey = (s: IdemScope) => `${s.principalKind}:${s.principalId}\n${s.route}\n${s.key}`;

/**
 * The stored answer of an earlier request with this key and body, or null. Throws `idempotency_mismatch` for another
 * body and `idempotency_expired` for a ULID key older than idempotencyTtlMs.
 */
export function idemLookup(db: Db, s: IdemScope, hash: string, at: number): { status: number; body: unknown } | null {
  const row = db.one<{ hash: string; status: number; body: string; at: number }>("SELECT hash, status, body, at FROM idem WHERE k = ?", idemRecordKey(s));
  if (row !== null && at - row.at < DEFAULTS.idempotencyTtlMs) {
    if (row.hash !== hash) throw new FilesError("idempotency_mismatch", "this idempotency key was used with another body");
    return { status: row.status, body: JSON.parse(row.body) as unknown };
  }
  const t = ulidTime(s.key);
  if (t !== null && at - t > DEFAULTS.idempotencyTtlMs) {
    throw new FilesError("idempotency_expired", "the idempotency key is older than the router keeps records; rebuild the request");
  }
  return null;
}

/** Only successful (2xx) answers are stored. */
export function idemStore(db: Db, s: IdemScope, hash: string, status: number, body: unknown, at: number): void {
  db.run(
    "INSERT INTO idem (k, hash, status, body, at) VALUES (?, ?, ?, ?, ?) ON CONFLICT (k) DO UPDATE SET hash = excluded.hash, status = excluded.status, body = excluded.body, at = excluded.at",
    idemRecordKey(s),
    hash,
    status,
    JSON.stringify(body ?? null),
    at,
  );
}

export function idemPrune(db: Db, at: number): void {
  db.run("DELETE FROM idem WHERE at <= ?", at - DEFAULTS.idempotencyTtlMs);
}
