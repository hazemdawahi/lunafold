// Alarm housekeeping: pruning, history retention, blob GC and index checkpoints (state.md §7.2, §7.4, §7.5).
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { DAY_MS, HOUR_MS, utcDay } from "../lib/clock.ts";
import { blobKey } from "../lib/store.ts";
import type { App } from "./app.ts";
import { sessionExpiresAt } from "./auth.ts";
import { idemPrune } from "./idem.ts";

const SHA_IN_JSON = /"sha256":"([0-9a-f]{64})"/g;
const BLOB_URI = /lunafold-blob:([0-9a-f]{64})/g;
const CHECKPOINT_PART_MAX = 4 * 1024 * 1024;
const CHECKPOINTS_KEPT = 3;
/** state.md §7.4: the wait after a failed run, doubled for each failure in a row up to the maximum. */
const RETRY_FIRST_MS = 60_000;
const RETRY_MAX_MS = HOUR_MS;
/** Failures in a row after which the status says so (warning `cleanup_failing`, files-api.md §3.2): about 3 minutes in. */
const WARN_AFTER_FAILURES = 3;
const PART_TEXT = { prune: "pruning old records", gc: "removing unused data", checkpoints: "writing index checkpoints", state: "storing its own state" } as const;
type Part = keyof typeof PART_TEXT;
type Wait = Required<Pick<MaintState, "failures" | "retryAt" | "failingSince">>;

interface MaintState {
  nextPrune: number;
  nextGc: number;
  /** R2 list cursor of a GC run in progress. */
  gcCursor: string | null;
  gcRunning: boolean;
  nextCheckpoint: number;
  checkpoints: Record<string, number>;
  /**
   * Runs in a row that ended in an error, the time before which nothing runs again, and the time of the first of those
   * failures. Absent or 0 after a good run.
   */
  failures?: number;
  retryAt?: number;
  failingSince?: number;
}

export class Maintenance {
  /**
   * The wait after a failure whose state could not be stored. When the database is what fails (the Free plan's daily
   * rows are used up, the disk is full), the write that stores the wait fails too, and without this copy the next
   * alarm, 100 ms later, would run the same failing part again. It is lost with the instance: then the stored times
   * are due once more, the run fails once more, and the wait starts at its first step.
   */
  private unsaved: Wait | null = null;

  constructor(private readonly app: App) {}

  private state(at: number): MaintState {
    const s = this.app.db.getMeta<MaintState>("maint") ?? {
      nextPrune: at + HOUR_MS,
      nextGc: at + DEFAULTS.gcIntervalHours * HOUR_MS,
      gcCursor: null,
      gcRunning: false,
      nextCheckpoint: at + DEFAULTS.indexCheckpointIntervalHours * HOUR_MS,
      checkpoints: {},
    };
    return this.unsaved === null ? s : { ...s, ...this.unsaved };
  }

  private save(s: MaintState): void {
    this.app.db.setMeta("maint", s);
  }

  nextDeadline(at: number): number {
    const s = this.state(at);
    return Math.max(Math.min(s.nextPrune, s.gcRunning ? at + 1000 : s.nextGc, s.nextCheckpoint), s.retryAt ?? 0);
  }

  /**
   * Runs whatever is due; each part is bounded so one alarm stays short. A part that fails (the bucket answers with an
   * error, a limit is hit) is tried again after a wait, not at the next alarm: what is due stays due, and the parts
   * that were done before it keep their next time (state.md §7.4). From the third failure in a row on, the status
   * carries the warning `cleanup_failing` with the part and the error, until a run works again.
   */
  async run(at: number): Promise<void> {
    const s = this.state(at);
    if (at < (s.retryAt ?? 0)) return;
    let part: Part = "prune";
    try {
      if (at >= s.nextPrune) {
        this.prune(at);
        s.nextPrune = at + HOUR_MS;
      }
      part = "gc";
      if (s.gcRunning || at >= s.nextGc) {
        s.gcRunning = true;
        const done = await this.gcStep(at, s);
        if (done) {
          s.gcRunning = false;
          s.gcCursor = null;
          s.nextGc = at + DEFAULTS.gcIntervalHours * HOUR_MS;
        }
      }
      part = "checkpoints";
      if (at >= s.nextCheckpoint) {
        await this.checkpoints(at, s);
        s.nextCheckpoint = at + DEFAULTS.indexCheckpointIntervalHours * HOUR_MS;
      }
      part = "state";
      if ((s.failures ?? 0) >= WARN_AFTER_FAILURES) this.app.warnings.clear("cleanup_failing");
      this.save({ ...s, failures: 0, retryAt: 0, failingSince: 0 });
      this.unsaved = null;
    } catch (err) {
      const failures = (s.failures ?? 0) + 1;
      const wait: Wait = {
        failures,
        retryAt: at + Math.min(RETRY_FIRST_MS * 2 ** (failures - 1), RETRY_MAX_MS),
        failingSince: failures === 1 ? at : (s.failingSince ?? at),
      };
      // In memory first: the two writes below fail too when the database is what failed.
      this.unsaved = wait;
      try {
        if (failures >= WARN_AFTER_FAILURES) {
          // The reason as the platform gave it, cut short: it is shown to the owner.
          const error = (err instanceof Error ? err.message : String(err)).slice(0, 200);
          this.app.warnings.raise(
            "cleanup_failing",
            `The router's cleanup keeps failing while ${PART_TEXT[part]}: ${error}`,
            { part, failures, since: wait.failingSince, retryAt: wait.retryAt, error },
            at,
            { key: "cleanup_failing" },
          );
        }
        this.save({ ...s, ...wait });
        this.unsaved = null;
      } catch (notStored) {
        console.error("the maintenance state was not stored; its wait holds in memory", notStored);
      }
      throw err;
    }
  }

  /** Expired rows of every table, history retention (state.md §7.2) and per-day counters. */
  prune(at: number): void {
    const { app } = this;
    idemPrune(app.db, at);
    app.rate.prune(at);
    app.guards.pruneWindows(at);
    app.guards.expire(at);
    app.files.locks.sweep(at);
    app.hub.pruneRetired(at);
    app.files.props.pruneSeen(at);
    const today = utcDay(at);
    app.db.run("DELETE FROM upl WHERE substr(k, 1, 10) < ?", today);
    app.db.run("DELETE FROM lck_first WHERE at < ?", at - 2 * DAY_MS);
    app.db.run("DELETE FROM lck_tomb WHERE at < ?", at - DEFAULTS.webdavSeenTtlMs);
    app.db.run("DELETE FROM code WHERE expires_at <= ?", at);
    app.db.run("DELETE FROM ceremony WHERE created_at <= ?", at - DEFAULTS.webauthnChallengeTtlMs);
    // auth.md §5: expired web sessions go, and so do their viewer sockets (close 4401).
    for (const s of app.auth.webSessions()) {
      if (at < sessionExpiresAt(s.session)) continue;
      app.db.run("DELETE FROM websess WHERE hash = ?", s.hash);
      app.hub.closeViewer(s.session.webSessionId, 4401, "unauthorized");
    }
    const cutoff = at - app.settings().historyRetentionDays * DAY_MS;
    for (const n of app.files.namespaces()) app.files.log.prune(n.id, cutoff);
    app.db.run("DELETE FROM blob_touch WHERE at < ?", at - DEFAULTS.gcGraceDays * DAY_MS);
  }

  /** Every blob a live record references (state.md §7.4). */
  async liveRefs(): Promise<Set<string>> {
    const refs = new Set<string>();
    const { app } = this;
    for (const r of app.db.all<{ data: string }>("SELECT data FROM dirent")) for (const m of r.data.matchAll(SHA_IN_JSON)) refs.add(m[1]!);
    app.files.log.liveRefs(refs);
    for (const req of await app.guards.pendingRequests()) for (const m of JSON.stringify(req).matchAll(SHA_IN_JSON)) refs.add(m[1]!);
    app.sessions.events.blobRefs(refs);
    for (const s of app.sessions.store.list()) {
      const text = JSON.stringify([s.queue, s.request?.prompt ?? null]);
      for (const m of text.matchAll(BLOB_URI)) refs.add(m[1]!);
    }
    return refs;
  }

  /** One bounded GC step: ≤ 1,000 listed keys. Returns true when the listing is done. */
  async gcStep(at: number, s: MaintState): Promise<boolean> {
    const { app } = this;
    const store = app.store();
    const refs = await this.liveRefs();
    const queued = new Set(app.db.all<{ sha: string }>("SELECT sha FROM gc_queue").map((r) => r.sha));
    const page = await store.list("blobs/", s.gcCursor, 1000);
    const doomed: { key: string; size: number }[] = [];
    const grace = DEFAULTS.gcGraceDays * DAY_MS;
    for (const o of page.objects) {
      const sha = o.key.slice("blobs/".length);
      if (refs.has(sha)) continue;
      if (!queued.has(sha)) {
        const touched = app.db.one<{ at: number }>("SELECT at FROM blob_touch WHERE sha = ?", sha)?.at ?? 0;
        if (at - Math.max(o.uploaded, touched) < grace) continue;
      }
      doomed.push({ key: o.key, size: o.size });
    }
    // Purged blobs (files-api.md §8.9) get no grace, wherever the listing is.
    for (const sha of queued) {
      if (refs.has(sha) || doomed.some((d) => d.key === blobKey(sha))) continue;
      const h = await store.head(blobKey(sha));
      if (h !== null) doomed.push({ key: h.key, size: h.size });
    }
    if (doomed.length > 0) {
      await store.delete(doomed.map((d) => d.key));
      app.blobsDeleted(doomed.reduce((n, d) => n + d.size, 0));
    }
    app.db.run("DELETE FROM gc_queue");
    s.gcCursor = page.cursor;
    return page.cursor === null;
  }

  /** state.md §7.5: full index snapshots per namespace, newest 3 kept. */
  async checkpoints(at: number, s: MaintState): Promise<void> {
    const { app } = this;
    const store = app.store();
    for (const n of app.files.namespaces()) {
      if ((s.checkpoints[n.id] ?? -1) === n.head_seq) continue;
      const entries = app.files.tree.descendants(n.id, "");
      const parts: string[] = [];
      let lines: string[] = [];
      let size = 0;
      const flush = async () => {
        const name = `index-${parts.length}.jsonl`;
        await store.put(`checkpoints/${n.id}/${n.head_seq}/${name}`, lines.join("\n") + (lines.length > 0 ? "\n" : ""));
        parts.push(name);
        lines = [];
        size = 0;
      };
      for (const e of entries) {
        const line = JSON.stringify(e);
        if (lines.length > 0 && size + line.length + 1 > CHECKPOINT_PART_MAX) await flush();
        lines.push(line);
        size += line.length + 1;
      }
      await flush();
      await store.put(`checkpoints/${n.id}/${n.head_seq}/manifest.json`, JSON.stringify({ namespace: n.id, seq: n.head_seq, parts, createdAt: at }));
      s.checkpoints[n.id] = n.head_seq;
      // Keep the newest CHECKPOINTS_KEPT snapshots.
      const keys: string[] = [];
      let cursor: string | null = null;
      do {
        const page = await store.list(`checkpoints/${n.id}/`, cursor, 1000);
        keys.push(...page.objects.map((o) => o.key));
        cursor = page.cursor;
      } while (cursor !== null);
      const seqs = [...new Set(keys.map((k) => Number(k.split("/")[2])))].filter(Number.isSafeInteger).sort((a, b) => b - a);
      const old = new Set(seqs.slice(CHECKPOINTS_KEPT));
      const doomed = keys.filter((k) => old.has(Number(k.split("/")[2])));
      for (let i = 0; i < doomed.length; i += 1000) await store.delete(doomed.slice(i, i + 1000));
    }
  }
}
