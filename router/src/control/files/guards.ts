// Mass-delete guard confirmations (state.md §9; files-api.md §8.8). Held commit bodies above 1 MiB go to the bucket.
import { DEFAULTS, type CommitRequest, type GuardConfirmation, type JsonObject } from "../../../../contracts/ts/src/index.ts";
import { FilesError, type FilesPrincipal } from "../../../../contracts/ts/src/files-service.ts";
import { DAY_MS } from "../../lib/clock.ts";
import { newId } from "../../lib/ids.ts";
import type { BlobStore } from "../../lib/store.ts";
import type { Db } from "../db.ts";

export interface GuardDraft {
  existing: JsonObject | null;
  ns: string;
  principal: FilesPrincipal;
  route: string;
  hash: string;
  req: CommitRequest;
  reason: GuardConfirmation["reason"];
  deleteCount: number;
  trackedCount: number;
  threshold: number;
  changeCount?: number | undefined;
  samplePaths: string[];
  at: number;
  /** Deletes of big files wait under this id already, and these are the same question (data-moves.md §4.3). */
  id?: string | undefined;
}

/** What one writer committed at a time: the contents that it deleted and put, and how many files it changed. */
export interface WindowRecord {
  d: string[];
  p: string[];
  c: number;
  /** Those of c outside a `.git`; a row from before this was counted has none. */
  o?: number;
}

/** The files that these commits deleted: a content that they also put was moved (state.md §9, CR-35). */
export function deletesIn(window: readonly Pick<WindowRecord, "d" | "p">[]): number {
  const net = new Map<string, number>();
  for (const { d, p } of window) {
    for (const x of d) net.set(x, (net.get(x) ?? 0) + 1);
    for (const x of p) net.set(x, (net.get(x) ?? 0) - 1);
  }
  let count = 0;
  for (const n of net.values()) count += Math.max(0, n);
  return count;
}

interface GuardRow {
  guard: GuardConfirmation;
  principal: FilesPrincipal;
  route: string;
  hash: string;
}

const BODY_INLINE_MAX = 1024 * 1024;

export class Guards {
  constructor(
    private readonly db: Db,
    /** `write`: something is about to be stored there. */
    private readonly store: (write?: true) => BlobStore,
    private readonly resolved: (row: { guard: GuardConfirmation; principal: FilesPrincipal }) => void,
    /** Runs bucket clean-up that synchronous callers cannot await (the DO's waitUntil). */
    private readonly background: (p: Promise<unknown>) => void,
  ) {}

  private load(id: string): (GuardRow & { body: string | null }) | null {
    const row = this.db.one<{ data: string; body: string | null }>("SELECT data, body FROM guard WHERE id = ?", id);
    return row === null ? null : { ...(JSON.parse(row.data) as GuardRow), body: row.body };
  }

  private save(r: GuardRow, body?: string | null): void {
    if (body === undefined) {
      this.db.run("UPDATE guard SET state = ?, data = ? WHERE id = ?", r.guard.state, JSON.stringify(r), r.guard.confirmationId);
    } else {
      this.db.run(
        "INSERT INTO guard (id, ns, state, req_hash, data, body) VALUES (?, ?, ?, ?, ?, ?)",
        r.guard.confirmationId,
        r.guard.namespace,
        r.guard.state,
        r.hash,
        JSON.stringify(r),
        body,
      );
    }
  }

  /** The pending confirmation stored for the same request hash (re-sends get the same id). */
  pendingFor(ns: string, hash: string, at: number): GuardConfirmation | null {
    const row = this.db.one<{ data: string }>("SELECT data FROM guard WHERE ns = ? AND req_hash = ? AND state = 'pending'", ns, hash);
    if (row === null) return null;
    const g = (JSON.parse(row.data) as GuardRow).guard;
    return g.expiresAt > at ? g : null;
  }

  has(id: string): boolean {
    return this.load(id) !== null;
  }

  /** The newest confirmation of a device's deletes since then that waits for the owner. */
  waiting(ns: string, deviceId: string, since: number): string | null {
    const rows = this.db.all<{ data: string }>("SELECT data FROM guard WHERE ns = ? AND state = 'pending'", ns).map((r) => (JSON.parse(r.data) as GuardRow).guard);
    const mine = rows.filter((g) => g.principal.id === deviceId && g.createdAt > since && (g.reason === "server_threshold" || g.reason === "client_batch_threshold"));
    return mine.sort((a, b) => b.createdAt - a.createdAt)[0]?.confirmationId ?? null;
  }

  async hold(d: GuardDraft): Promise<GuardConfirmation> {
    if (d.existing !== null) return d.existing as unknown as GuardConfirmation;
    const guard: GuardConfirmation = {
      confirmationId: d.id !== undefined && !this.has(d.id) ? d.id : newId("cnf_", d.at),
      namespace: d.ns,
      principal: { kind: d.principal.kind, id: d.principal.id, name: d.principal.name },
      reason: d.reason,
      deleteCount: d.deleteCount,
      trackedCount: d.trackedCount,
      threshold: d.threshold,
      samplePaths: d.samplePaths,
      state: "pending",
      createdAt: d.at,
      expiresAt: d.at + DEFAULTS.guardConfirmationTtlDays * DAY_MS,
      resolvedSeq: null,
    };
    if (d.changeCount !== undefined) guard.changeCount = d.changeCount;
    const body = JSON.stringify(d.req);
    let inline: string | null = body;
    if (body.length > BODY_INLINE_MAX) {
      await this.store(true).put(`guards/${guard.confirmationId}.json`, body);
      inline = null;
    }
    const again = this.pendingFor(d.ns, d.hash, d.at);
    if (again !== null) {
      // A concurrent re-send stored the same request meanwhile: drop the copy written above.
      if (inline === null) this.background(this.store().delete([`guards/${guard.confirmationId}.json`]));
      return again;
    }
    this.save({ guard, principal: d.principal, route: d.route, hash: d.hash }, inline);
    return guard;
  }

  list(state: "pending" | "all", at: number): GuardConfirmation[] {
    this.expire(at);
    const rows = state === "pending" ? this.db.all<{ data: string }>("SELECT data FROM guard WHERE state = 'pending'") : this.db.all<{ data: string }>("SELECT data FROM guard");
    return rows.map((r) => (JSON.parse(r.data) as GuardRow).guard).sort((a, b) => b.createdAt - a.createdAt);
  }

  get(id: string, at: number): GuardRow | null {
    this.expire(at);
    return this.load(id);
  }

  /** What a guard that waits for its answer holds. */
  async request(id: string): Promise<CommitRequest> {
    const row = this.load(id);
    if (row === null) throw new FilesError("not_found", "no such guard confirmation");
    const text = row.body ?? (await this.store().getText(`guards/${id}.json`));
    const state = this.load(id)?.guard.state; // somebody may have answered meanwhile
    if (state !== "pending") throw new FilesError("already_resolved", "the guard was already resolved", { resolvedBy: state ?? "expired" });
    if (text === null) throw new FilesError("internal", "the held commit body is missing");
    return JSON.parse(text) as CommitRequest;
  }

  /** Moves a guard to a final state and notifies the writing device through the outbox. */
  async resolve(id: string, state: "confirmed" | "rejected" | "expired" | "failed", seq: number | null): Promise<GuardConfirmation> {
    const row = this.load(id);
    if (row === null) throw new FilesError("not_found", "no such guard confirmation");
    row.guard.state = state;
    row.guard.resolvedSeq = seq;
    this.save(row);
    if (row.body === null) await this.store().delete([`guards/${id}.json`]).catch(() => undefined);
    this.db.run("UPDATE guard SET body = NULL WHERE id = ?", id);
    this.resolved({ guard: row.guard, principal: row.principal });
    return row.guard;
  }

  /**
   * Expired pending guards become `expired` (and tell the writer); held bodies stored in the bucket are deleted
   * (state.md §1: `guards/<id>.json` goes after resolution). Returns how many expired.
   */
  expire(at: number): number {
    const rows = this.db.all<{ id: string; data: string; body: string | null }>("SELECT id, data, body FROM guard WHERE state = 'pending'");
    let n = 0;
    const stored: string[] = [];
    for (const r of rows) {
      const g = JSON.parse(r.data) as GuardRow;
      if (g.guard.expiresAt > at) continue;
      g.guard.state = "expired";
      this.save(g);
      if (r.body === null) stored.push(`guards/${r.id}.json`);
      this.db.run("UPDATE guard SET body = NULL WHERE id = ?", r.id);
      this.resolved({ guard: g.guard, principal: g.principal });
      n++;
    }
    // An expired guard can never be confirmed again, so its body may go even if the caller's transaction rolls back.
    if (stored.length > 0) this.background(Promise.resolve().then(() => this.store().delete(stored)));
    return n;
  }

  /** Window records of (ns, principal) since `since` (state.md §9, CR-11). */
  window(ns: string, principal: string, since: number): WindowRecord[] {
    return this.db
      .all<{ data: string }>("SELECT data FROM gwin WHERE ns = ? AND principal = ? AND at > ?", ns, principal, since)
      .map((r) => JSON.parse(r.data) as WindowRecord);
  }

  pruneWindows(at: number): void {
    this.db.run("DELETE FROM gwin WHERE at <= ?", at - Math.max(DEFAULTS.massDeleteWindowMs, DEFAULTS.massChangeWindowMs));
  }

  /** Commit requests of pending guards (GC keeps their chunks). */
  async pendingRequests(): Promise<CommitRequest[]> {
    const out: CommitRequest[] = [];
    for (const r of this.db.all<{ id: string }>("SELECT id FROM guard WHERE state = 'pending'")) out.push(await this.request(r.id));
    return out;
  }
}
