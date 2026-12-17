// Locks (state.md §11): one table shared by the syncer, the web page and WebDAV; tombstones of expired WebDAV locks.
import { DEFAULTS, type Lock } from "../../../../contracts/ts/src/index.ts";
import { FilesError, type FilesPrincipal, type LockRequest } from "../../../../contracts/ts/src/files-service.ts";
import { utcDay } from "../../lib/clock.ts";
import { newId } from "../../lib/ids.ts";
import type { Db } from "../db.ts";
import { isAncestor, inSubtree } from "./tree.ts";

export type StoredLock = Lock & { token: string };

export interface LockTarget {
  path: string;
  recursive: boolean;
}

const holds = (l: Lock, p: { kind: string; id: string }) => l.holder.kind === p.kind && l.holder.id === p.id;

export function overlaps(a: { path: string; depth: Lock["depth"] }, b: { path: string; depth: Lock["depth"] }): boolean {
  return a.path === b.path || (a.depth === "infinity" && isAncestor(a.path, b.path)) || (b.depth === "infinity" && isAncestor(b.path, a.path));
}

export class Locks {
  private cache: Map<string, StoredLock> | null = null;

  constructor(
    private readonly db: Db,
    private readonly onChange: (ns: string, path: string, lock: Lock | null) => void,
  ) {}

  private all(): Map<string, StoredLock> {
    if (this.cache === null) {
      this.cache = new Map();
      for (const r of this.db.all<{ data: string }>("SELECT data FROM lck")) {
        const l = JSON.parse(r.data) as StoredLock;
        this.cache.set(l.token, l);
      }
    }
    return this.cache;
  }

  reset(): void {
    this.cache = null;
  }

  /** Active locks of a namespace; expired ones are removed (webdav ones leave a tombstone). */
  active(ns: string, at: number): StoredLock[] {
    const out: StoredLock[] = [];
    for (const l of [...this.all().values()]) {
      if (l.expiresAt <= at) this.expire(l);
      else if (l.namespace === ns) out.push(l);
    }
    return out;
  }

  private expire(l: StoredLock): void {
    this.db.run("DELETE FROM lck WHERE id = ?", l.lockId);
    if (l.kind === "webdav") {
      this.db.run(
        "INSERT INTO lck_tomb (token, data, at) VALUES (?, ?, ?) ON CONFLICT (token) DO NOTHING",
        l.token,
        JSON.stringify(l),
        l.expiresAt,
      );
    }
    this.all().delete(l.token);
    this.onChange(l.namespace, l.path, null);
  }

  /** Alarm: expire every lock and drop tombstones older than webdavSeenTtlMs; returns the next expiry. */
  sweep(at: number): number | null {
    let next: number | null = null;
    for (const l of [...this.all().values()]) {
      if (l.expiresAt <= at) this.expire(l);
      else next = next === null ? l.expiresAt : Math.min(next, l.expiresAt);
    }
    this.db.run("DELETE FROM lck_tomb WHERE at <= ?", at - DEFAULTS.webdavSeenTtlMs);
    this.db.run("DELETE FROM lck_first WHERE at <= ?", at - 2 * 86_400_000);
    return next;
  }

  view(l: StoredLock, p: { kind: string; id: string } | null): Lock {
    const copy: Lock = structuredClone(l);
    if (p === null || !holds(l, p)) copy.token = null;
    return copy;
  }

  private save(l: StoredLock): void {
    this.db.run("INSERT INTO lck (id, data) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data", l.lockId, JSON.stringify(l));
    this.all().set(l.token, l);
  }

  private remove(l: StoredLock): void {
    this.db.run("DELETE FROM lck WHERE id = ?", l.lockId);
    this.all().delete(l.token);
  }

  acquire(p: FilesPrincipal, ns: string, req: LockRequest, entry: { kind: string; etag: string | null } | null, at: number): StoredLock {
    if (req.kind === "webdav" && (req.reason !== "webdav" || req.informational)) {
      throw new FilesError("invalid_request", "webdav locks have reason webdav and are enforced", { field: "reason", reason: "kind_mismatch" });
    }
    if (req.kind === "advisory" && req.reason === "webdav") {
      throw new FilesError("invalid_request", "reason webdav needs kind webdav", { field: "reason", reason: "kind_mismatch" });
    }
    if (req.reason === "editing" && !req.informational) {
      throw new FilesError("invalid_request", "editing locks are informational", { field: "informational", reason: "editing" });
    }
    const active = this.active(ns, at);
    if (!req.informational) {
      for (const l of active) {
        if (l.informational || !overlaps(l, req)) continue;
        if (l.scope === "exclusive" || req.scope === "exclusive") {
          throw new FilesError("locked", "an overlapping lock exists", { path: req.path, lock: this.view(l, p) });
        }
      }
    }
    const mine = [...this.all().values()].filter((l) => holds(l, p) && l.expiresAt > at).length;
    if (mine >= DEFAULTS.locksPerPrincipalMax) {
      throw new FilesError("rate_limited", "too many live locks for this principal", { retryAfterMs: 60_000, limitName: "locksPerPrincipalMax" });
    }
    const max = req.kind === "webdav" ? DEFAULTS.webdavLockTimeoutMaxS : DEFAULTS.fileLockMaxTtlS;
    const timeoutS = Math.max(1, Math.min(Math.floor(req.timeoutS), max));
    const lock: StoredLock = {
      lockId: newId("lck_", at),
      token: `urn:uuid:${crypto.randomUUID()}`,
      namespace: ns,
      path: req.path,
      depth: req.depth,
      scope: req.scope,
      kind: req.kind,
      reason: req.reason,
      informational: req.informational,
      holder: { kind: p.kind, id: p.id, name: p.name },
      owner: req.owner,
      timeoutS,
      createdAt: at,
      expiresAt: at + timeoutS * 1000,
      lockNull: entry === null,
      baseEtag: entry !== null && entry.kind !== "dir" ? entry.etag : null,
    };
    this.save(lock);
    this.startBlockClock(lock, at);
    this.onChange(ns, lock.path, this.view(lock, null));
    return lock;
  }

  /**
   * state.md §11.3 (SEC-15): a WebDAV app-password lock blocks device commits for at most webdavLockBlockMaxS per
   * (app password, path, UTC day). The clock of a day starts at the first of: acquisition, a refresh, or the first
   * blocked device commit that day, so a lock kept alive across UTC midnight gets one bounded window per day.
   */
  private blockKey(l: StoredLock, at: number): string | null {
    if (l.kind !== "webdav" || l.holder.kind !== "app_password") return null;
    return `${l.holder.id}\n${l.namespace}\n${l.path}\n${utcDay(at)}`;
  }

  private startBlockClock(l: StoredLock, at: number): void {
    const k = this.blockKey(l, at);
    if (k !== null) this.db.run("INSERT INTO lck_first (k, at) VALUES (?, ?) ON CONFLICT (k) DO NOTHING", k, at);
  }

  find(ns: string, token: string, at: number): StoredLock | null {
    return this.active(ns, at).find((l) => l.token === token) ?? null;
  }

  findById(ns: string, lockId: string, at: number): StoredLock | null {
    return this.active(ns, at).find((l) => l.lockId === lockId) ?? null;
  }

  refresh(p: FilesPrincipal, l: StoredLock, timeoutS: number, at: number): StoredLock {
    if (!holds(l, p)) throw new FilesError("forbidden", "only the holder can refresh a lock");
    const max = l.kind === "webdav" ? DEFAULTS.webdavLockTimeoutMaxS : DEFAULTS.fileLockMaxTtlS;
    l.timeoutS = Math.max(1, Math.min(Math.floor(timeoutS), max));
    l.expiresAt = at + l.timeoutS * 1000;
    this.save(l);
    this.startBlockClock(l, at);
    this.onChange(l.namespace, l.path, this.view(l, null));
    return l;
  }

  release(p: FilesPrincipal, l: StoredLock, force: boolean): void {
    const ownerForce = force && p.kind === "web_session";
    if (!holds(l, p) && !ownerForce) throw new FilesError("forbidden", "only the holder can release a lock");
    this.remove(l);
    this.onChange(l.namespace, l.path, null);
  }

  tombstone(p: FilesPrincipal, ns: string, path: string, token: string, at: number): { baseEtag: string | null } | null {
    this.active(ns, at);
    const row = this.db.one<{ data: string; at: number }>("SELECT data, at FROM lck_tomb WHERE token = ?", token);
    if (row === null || at - row.at >= DEFAULTS.webdavSeenTtlMs) return null;
    const l = JSON.parse(row.data) as StoredLock;
    if (l.namespace !== ns || l.path !== path || !holds(l, p)) return null;
    return { baseEtag: l.baseEtag };
  }

  tombstoned(p: FilesPrincipal, ns: string, token: string): boolean {
    const row = this.db.one<{ data: string }>("SELECT data FROM lck_tomb WHERE token = ?", token);
    if (row === null) return false;
    const l = JSON.parse(row.data) as StoredLock;
    return l.namespace === ns && holds(l, p);
  }

  /**
   * state.md §11.3: throws `423 locked` when an enforced lock covers a target and the writer is not exempt. A WebDAV
   * lock blocks device commits for at most webdavLockBlockMaxS per (app password, path, UTC day).
   */
  check(p: FilesPrincipal, ns: string, targets: LockTarget[], lockTokens: readonly string[], force: boolean, at: number): void {
    for (const l of this.active(ns, at)) {
      if (l.informational) continue;
      const exempt = (holds(l, p) && (p.kind === "device" || p.kind === "web_session")) || lockTokens.includes(l.token) || force;
      if (exempt) continue;
      const capped = p.kind === "device" ? this.blockKey(l, at) : null;
      if (capped !== null) {
        const first = this.db.one<{ at: number }>("SELECT at FROM lck_first WHERE k = ?", capped);
        if (first !== null && at - first.at >= DEFAULTS.webdavLockBlockMaxS * 1000) continue;
      }
      for (const t of targets) {
        const covers = l.path === t.path || (l.depth === "infinity" && isAncestor(l.path, t.path)) || (t.recursive && isAncestor(t.path, l.path));
        if (!covers) continue;
        // Commits are not one SQLite transaction at this step: the clock start survives the 423.
        if (capped !== null) this.startBlockClock(l, at);
        throw new FilesError("locked", "an enforced lock covers the path", { path: t.path, lock: this.view(l, p) });
      }
    }
  }

  /** After a commit: drop locks under removed roots; move `baseEtag` of submitted locks to the new etag (D-70). */
  afterCommit(ns: string, droppedRoots: string[], written: Map<string, { kind: string; etag: string | null }>, lockTokens: readonly string[], at: number): void {
    for (const l of this.active(ns, at)) {
      if (droppedRoots.some((root) => inSubtree(root, l.path))) {
        this.remove(l);
        this.onChange(ns, l.path, null);
        continue;
      }
      const e = written.get(l.path);
      if (e !== undefined && lockTokens.includes(l.token)) {
        l.baseEtag = e.kind === "dir" ? null : e.etag;
        l.lockNull = false;
        this.save(l);
      }
    }
  }

  /** Deletes every lock (and lock-null record) of a principal (CR-25, SEC-15). */
  dropHolder(kind: string, id: string): void {
    for (const l of [...this.all().values()]) {
      if (l.holder.kind === kind && l.holder.id === id) {
        this.remove(l);
        this.onChange(l.namespace, l.path, null);
      }
    }
    for (const r of this.db.all<{ token: string; data: string }>("SELECT token, data FROM lck_tomb")) {
      const l = JSON.parse(r.data) as StoredLock;
      if (l.holder.kind === kind && l.holder.id === id) this.db.run("DELETE FROM lck_tomb WHERE token = ?", r.token);
    }
  }

  list(ns: string, at: number, filter: (l: StoredLock) => boolean, p: { kind: string; id: string } | null): Lock[] {
    return this.active(ns, at)
      .filter(filter)
      .map((l) => this.view(l, p));
  }
}
