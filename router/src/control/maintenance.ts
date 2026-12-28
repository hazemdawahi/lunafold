// Alarm housekeeping: pruning, history retention, blob GC and index checkpoints (state.md §7.2, §7.4, §7.5).
import { DEFAULTS, type CommitRequest } from "../../../contracts/ts/src/index.ts";
import { MovingStore } from "../blobs/moving.ts";
import { DAY_MS, HOUR_MS, nextUtcMidnight, now, utcDay } from "../lib/clock.ts";
import { addHashes, BLOB_URI, CHUNK_SHA } from "../lib/json.ts";
import { blobKey, KeptObjects, type BlobStore, type StoredObject } from "../lib/store.ts";
import type { App } from "./app.ts";
import { sessionExpiresAt } from "./auth.ts";
import { giveWay, historyIsDue } from "./history-room.ts";
import { idemPrune } from "./idem.ts";
import { bytesOf, Move } from "./move.ts";

const BLOBS = "blobs/";
const CHECKPOINTS = "checkpoints/";
/** state.md §2.1: one object for each deployment that uses the bucket. */
const HUBS = "hubs/";
/** The most keys that one call of R2 lists or deletes. */
const PAGE = 1000;
const CHECKPOINT_PART_MAX = 4 * 1024 * 1024;
const CHECKPOINTS_KEPT = 3;
/** state.md §7.4: the wait after a failed run, doubled for each failure in a row up to the maximum. */
const RETRY_FIRST_MS = 60_000;
const RETRY_MAX_MS = HOUR_MS;
/**
 * How long a deletion may still reach the bucket after it failed, or after the object of this hub that sent it was
 * replaced (`gone`). It takes seconds, and no limit is documented. A minute leaves room, and a writer can wait for it.
 */
const LATE_DELETION_MS = 60_000;
/** Cloudflare ends an alarm after this time, and with it the wait for a deletion. */
const ALARM_MAX_MS = 15 * 60_000;
/** A row of `blob_gone` takes no further deletion from this many blobs on (512 KiB). */
const ROW_BLOBS_MAX = 65_536;
/** Failures in a row after which the status says so (warning `cleanup_failing`, files-api.md §3.2): about 3 minutes in. */
const WARN_AFTER_FAILURES = 3;
const PART_TEXT = { prune: "pruning old records", gc: "removing unused data", checkpoints: "writing index checkpoints", move: "copying the files to the bucket", state: "storing its own state" } as const;
type Part = keyof typeof PART_TEXT;
type Wait = Required<Pick<MaintState, "failures" | "retryAt" | "failingSince">>;

interface MaintState {
  nextPrune: number;
  nextGc: number;
  /** R2 list cursor of a GC run in progress, and when that run began. */
  gcCursor: string | null;
  gcFrom?: number;
  /** The storage that the run is at, by its name in LUNAFOLD_STORAGE. */
  gcStore?: string | undefined;
  /** What the run listed in its last storage and left there, in bytes. */
  gcBytes?: number;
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
  /** The stored bytes that the last GC run left (state.md §7.4, `early`). */
  gcLeft?: number;
  /** Nothing of the history could give way for room: it is looked at again from this time on (state.md §7.2). */
  nextGive?: number;
  /** GC deletes nothing before this time: another hub used the bucket a while ago (`shared`). */
  sharedUntil?: number;
  /**
   * From this time on GC takes a blob that history released, however young its upload is. A deployment from before D-351
   * has none: a writer that met a young blob there left no touch and may still commit, so it gets blobRecheckAfterMs.
   */
  releaseFrom?: number;
}

/** One row of `blob_gone`: what the deletions of one GC run took, up to the last one, at `at`. */
interface Deletion {
  id: number;
  at: number;
  /** The blobs as `prefixOf` gives them, sorted. */
  blobs: Float64Array<ArrayBuffer>;
  /** Ends when the bucket has answered the last deletion; absent when another object of this hub sent it. */
  answered?: Promise<void>;
  /** Until this time the last deletion may still reach the bucket. */
  openUntil: number;
  /** The last deletion failed, or another object of this hub sent it and its answer is not known. */
  failed?: boolean;
}

/** The first 52 bits of a hash, which a number holds exactly. Two blobs that share them count as one (state.md §7.4). */
const prefixOf = (sha256: string): number => Number.parseInt(sha256.slice(0, 13), 16);

/** Whether the deletion took a blob with these first bits (a binary search). */
function took(d: Deletion, prefix: number): boolean {
  let lo = 0;
  let hi = d.blobs.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (d.blobs[mid]! < prefix) lo = mid + 1;
    else hi = mid;
  }
  return d.blobs[lo] === prefix;
}

export class Maintenance {
  /**
   * The wait after a failure whose state could not be stored. When the database is what fails (the Free plan's daily
   * rows are used up, the disk is full), the write that stores the wait fails too, and without this copy the next
   * alarm, 100 ms later, would run the same failing part again. It is lost with the instance: then the stored times
   * are due once more, the run fails once more, and the wait starts at its first step.
   */
  private unsaved: Wait | null = null;
  /** `blob_gone`, oldest first; read once, when a writer or GC first needs it. */
  private deletions: Deletion[] | null = null;
  readonly move: Move;

  constructor(private readonly app: App) {
    this.move = new Move(app);
  }

  private state(at: number): MaintState {
    const s = this.app.db.getMeta<MaintState>("maint") ?? {
      nextPrune: at + HOUR_MS,
      nextGc: at + DEFAULTS.gcIntervalHours * HOUR_MS,
      gcCursor: null,
      gcRunning: false,
      nextCheckpoint: at + DEFAULTS.indexCheckpointIntervalHours * HOUR_MS,
      checkpoints: {},
      releaseFrom: at,
    };
    s.releaseFrom ??= at + DEFAULTS.blobRecheckAfterMs;
    return this.unsaved === null ? s : { ...s, ...this.unsaved };
  }

  private save(s: MaintState): void {
    this.app.db.setMeta("maint", s);
  }

  /** While a run is on it is that of a run that fails now: an object that dies in the middle leaves no other trace of it. */
  nextDeadline(at: number, running = false): number {
    if (running) return at + RETRY_FIRST_MS;
    const s = this.state(at);
    return Math.max(Math.min(s.nextPrune, s.gcRunning ? this.gcDue(at) + 1000 : Math.min(s.nextGc, s.nextCheckpoint), this.move.due(at) + 1000), s.retryAt ?? 0);
  }

  /**
   * Runs whatever is due; each part is bounded so one alarm stays short. A part that fails (the bucket answers with an
   * error, a limit is hit) is tried again after a wait, not at the next alarm: what is due stays due, and the parts
   * that were done before it keep their next time (state.md §7.4). From the third failure in a row on, the status
   * carries the warning `cleanup_failing` with the part and the error, until a run works again.
   */
  async run(at: number): Promise<void> {
    const { app } = this;
    const s = this.state(at);
    if (at < (s.retryAt ?? 0)) return;
    let part: Part = "prune";
    try {
      const hourly = at >= s.nextPrune;
      if (hourly) {
        this.prune(at);
        s.nextPrune = at + HOUR_MS;
      }
      part = "gc";
      let begin = at >= s.nextGc || (!s.gcRunning && this.early(at, s));
      if (hourly && !begin && !s.gcRunning && this.canGive(at, s)) {
        begin = giveWay(app, await app.guards.pendingRequests(), at);
        if (!begin) s.nextGive = at + DAY_MS;
      }
      if (begin) {
        // Also a run that still waits for the bucket after a day begins again, with the own storage.
        s.gcRunning = true;
        s.gcStore = undefined;
        s.nextGc = at + DEFAULTS.gcIntervalHours * HOUR_MS;
      }
      if (s.gcRunning && at >= this.gcDue(at)) {
        const done = await this.gcStep(at, s);
        if (done) {
          s.gcRunning = false;
          await this.app.recount(s.gcBytes ?? 0);
          s.gcLeft = this.app.storageBytes();
          s.nextGc = at + DEFAULTS.gcIntervalHours * HOUR_MS;
          // The newest index copy may name what this run deleted (state.md §7.5).
          s.nextCheckpoint = at;
        }
      }
      part = "checkpoints";
      // While a GC run is on no copy is made: the end of the run makes one, and this one would name what the run deletes.
      if (at >= s.nextCheckpoint && !s.gcRunning) {
        // An object that dies in the middle, out of memory, tries again in an hour and not at every alarm.
        this.save({ ...s, nextCheckpoint: at + RETRY_MAX_MS });
        await this.checkpoints(at, s);
        s.nextCheckpoint = at + DEFAULTS.indexCheckpointIntervalHours * HOUR_MS;
      }
      part = "move";
      if (hourly) await this.move.look(at);
      if (at >= this.move.due(at)) await this.move.step((bucket) => this.shared(this.app.deployment()!.deploymentId, bucket, s));
      part = "state";
      if ((s.failures ?? 0) >= WARN_AFTER_FAILURES) this.app.warnings.clear("cleanup_failing");
      const next: MaintState = { ...s, failures: 0, retryAt: 0, failingSince: 0 };
      // At most alarms nothing was due: a row of the free day for each of them would be for nothing.
      if (JSON.stringify(next) !== JSON.stringify(this.app.db.getMeta("maint"))) this.save(next);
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
    app.notify.prune(at);
    app.jobs.prune(at);
    const cutoff = at - app.settings().historyRetentionDays * DAY_MS;
    for (const n of app.files.namespaces()) app.files.log.prune(n.id, cutoff);
    app.projects.prune(at, cutoff);
    app.data.prune();
    app.db.run("DELETE FROM blob_touch WHERE at < ?", at - DEFAULTS.gcGraceDays * DAY_MS);
    // As long as the log can hold a version of a deleted blob, which a purge may list again (state.md §7.2), and never
    // shorter than the default: a writer may sleep that long.
    const goneCutoff = Math.min(cutoff, at - DEFAULTS.historyRetentionDays * DAY_MS);
    app.db.run("DELETE FROM blob_gone WHERE at < ?", goneCutoff);
    this.deletions = this.deletions?.filter((d) => d.at >= goneCutoff) ?? null;
  }

  /**
   * state.md §7.4: near the storage budget GC does not wait for its daily time. Every step reads the whole index and
   * log, so the next run comes gcEarlyIntervalHours later at the soonest, and only for gcEarlyStepPercent of the budget
   * in new bytes. A hub that stays over its budget would else run it every hour, for nothing. While history can still give
   * way, it begins there: the hourly part then goes by stored bytes without what a run takes anyway.
   */
  private early(at: number, s: MaintState): boolean {
    const budget = this.app.settings().storageBudgetBytes;
    const used = this.app.storageBytes();
    const lastRun = s.nextGc - DEFAULTS.gcIntervalHours * HOUR_MS;
    return (
      (used * 100 >= budget * DEFAULTS.gcEarlyPercent || this.canGive(at, s)) &&
      at >= lastRun + DEFAULTS.gcEarlyIntervalHours * HOUR_MS &&
      (used - (s.gcLeft ?? 0)) * 100 >= budget * DEFAULTS.gcEarlyStepPercent
    );
  }

  /** The history was not found to have nothing left to give in the last day. */
  private canGive(at: number, s: MaintState): boolean {
    return at >= (s.nextGive ?? 0) && historyIsDue(this.app);
  }

  /** When the next GC step may run. Each blob that the own storage loses is a row of the free day, as where the move drops them. */
  private gcDue(at: number): number {
    const { env, quota } = this.app;
    return env.BLOBS === undefined || quota.percent(at) < DEFAULTS.doDropRowsPercent ? at : nextUtcMidnight(at);
  }

  /** The blobs that something other than the log names: the index, `held` (the requests of pending guards), events and prompts. */
  namedNow(held: CommitRequest[]): Set<string> {
    const refs = new Set<string>();
    const { app } = this;
    for (const r of app.db.each<{ data: string }>("SELECT data FROM dirent")) addHashes(refs, r.data, CHUNK_SHA);
    for (const req of held) addHashes(refs, JSON.stringify(req), CHUNK_SHA);
    app.sessions.events.blobRefs(refs);
    // The prompt of a started turn is in no event until its device sends one.
    for (const s of app.sessions.store.list()) addHashes(refs, JSON.stringify([s.queue, s.request?.prompt ?? null, s.turnPrompts, s.pendingContinuation?.prompt ?? null, s.changing?.prompt ?? null]), BLOB_URI);
    return refs;
  }

  /**
   * Every blob a live record references (state.md §7.4). `held` are the requests of pending guards. `released` gets the
   * blobs that a version that history hides (§7.2) names, with the time of the last such commit.
   */
  liveRefs(held: CommitRequest[], released: Map<string, number>): Set<string> {
    const refs = this.namedNow(held);
    this.app.files.log.liveRefs(refs, released);
    return refs;
  }

  /**
   * The storages that a GC run goes through, one after the other. The router's own comes first: beside a bucket it is
   * cleaned also while the bucket refuses. Each goes by its own list, because a blob can be old in the one and new in
   * the other.
   */
  private storages(): Map<string, BlobStore> {
    const store = this.app.store();
    const name = this.app.env.LUNAFOLD_STORAGE;
    return store instanceof MovingStore ? new Map([["do", store.own], [name, store.bucket]]) : new Map([[name, store]]);
  }

  /**
   * One GC step. It decides about gcStepBlobs blobs with one reading of the index, the log and the events, which is what a
   * step costs. Returns true when the listing is done, in the last storage.
   */
  async gcStep(at: number, s: MaintState): Promise<boolean> {
    const { app } = this;
    const hub = app.deployment();
    if (hub === null) return true; // not set up yet: nothing in the bucket is its own
    const storages = this.storages();
    const names = [...storages.keys()];
    if (s.gcStore === undefined || !storages.has(s.gcStore)) {
      s.gcStore = names[0]!;
      s.gcCursor = null; // it means nothing to another storage
      s.gcFrom = at;
      s.gcBytes = 0;
    }
    const store = storages.get(s.gcStore)!;
    const next = names[names.indexOf(s.gcStore) + 1];
    // Beside a bucket the own storage is not signed: no other hub can use it, and a full object would refuse the signature.
    if (next === undefined && (await this.shared(hub.deploymentId, store, s))) return true;
    const blobs: StoredObject[] = [];
    let cursor = s.gcCursor;
    do {
      const page = await store.list(BLOBS, cursor, PAGE);
      blobs.push(...page.objects);
      cursor = page.cursor;
    } while (cursor !== null && blobs.length < DEFAULTS.gcStepBlobs);
    const held = await app.guards.pendingRequests();
    // The bucket keeps what the router's own storage still has: what is there should be in the bucket too (state.md §2.4).
    const own = storages.get("do");
    const here = own === undefined || own === store ? [] : await own.heads!(blobs.map((o) => o.key));
    // Nothing waits from here to the deletion: a commit or a touch is either seen now, or its writer is told what is gone.
    const released = new Map<string, number>();
    const refs = this.liveRefs(held, released);
    const timeOf = (table: "gc_queue" | "blob_touch", sha: string) => app.db.one<{ at: number }>(`SELECT at FROM ${table} WHERE sha = ?`, sha)?.at;
    const doomed = blobs.filter((o, i) => {
      const sha = o.key.slice(BLOBS.length);
      if (refs.has(sha)) return false;
      if (timeOf("gc_queue", sha) !== undefined) return true; // purged (files-api.md §8.9): no grace, in no storage
      if (here[i]) return false;
      const touched = timeOf("blob_touch", sha) ?? 0;
      // D-351: a commit named this blob after its upload, and history released it: only a touch keeps it now. A blob
      // that was uploaded after the last commit that named it waits for its next commit, like any new upload.
      const isReleased = o.uploaded < (released.get(sha) ?? 0) && at >= s.releaseFrom!;
      return at - (isReleased ? touched : Math.max(o.uploaded, touched)) >= DEFAULTS.gcGraceDays * DAY_MS;
    });
    if (doomed.length > 0) await this.sweep(doomed, next === undefined ? [...storages.values()] : [store], next === undefined);
    s.gcCursor = cursor;
    if (next === undefined) s.gcBytes = (s.gcBytes ?? 0) + bytesOf(blobs) - bytesOf(doomed);
    if (cursor === null) s.gcStore = next;
    if (s.gcStore !== undefined) return false;
    // The run listed every blob, so what was purged before it began is done. A later purge waits for the next run.
    app.db.run("DELETE FROM gc_queue WHERE at < ?", s.gcFrom ?? 0);
    return true;
  }

  /**
   * state.md §2.1 (D-353): to this hub's GC the files of another hub are blobs that nothing needs. So each hub signs the
   * bucket, and none deletes anything while another one is there: this throws. A hub from before the signatures shows by
   * its index copies, which lie under the ids of its spaces. Once the owner took both away because that hub is gone, GC
   * still waits (true): a hub that is alive after all signs again meanwhile.
   */
  private async shared(me: string, store: BlobStore, s: MaintState): Promise<boolean> {
    const mine = `${HUBS}${me}.json`;
    const hubs = (await store.list(HUBS, null, PAGE)).objects.map((o) => o.key);
    if (!hubs.includes(mine)) {
      await store.put(mine, JSON.stringify({ deploymentId: me, origin: this.app.origin }));
      s.checkpoints = {}; // the bucket may be new to this hub: copy every index once
    }
    const spaces = new Set(this.app.files.namespaces().map((n) => n.id));
    const space = (await store.list(CHECKPOINTS, null, PAGE)).objects.map((o) => o.key.split("/")[1]!).find((id) => !spaces.has(id));
    const other = hubs.find((key) => key !== mine);
    const at = now();
    if (other === undefined && space === undefined) return at < (s.sharedUntil ?? 0);
    s.sharedUntil = at + 2 * DEFAULTS.gcIntervalHours * HOUR_MS;
    const text = other === undefined ? null : await store.getText(other);
    const name = (text === null ? undefined : (JSON.parse(text) as { origin?: string }).origin) ?? space ?? other!;
    // The status shows 200 characters of this (`run`): the name is cut, so that the last step is not.
    throw new Error(`another hub (${name.slice(0, 40)}) uses this bucket too. Give one of the two its own bucket, with a copy of blobs/. Once that hub has left, delete hubs/ and checkpoints/ here`);
  }

  private deletionList(): Deletion[] {
    if (this.deletions === null) {
      const at = now();
      // A row without an answer: only the object that sent the deletion knew more, and it may have been replaced a moment ago.
      const open = (r: { at: number; open: number }) => r.open === 1 && at - r.at < ALARM_MAX_MS + LATE_DELETION_MS;
      this.deletions = this.app.db
        .all<{ id: number; at: number; open: number; shas: ArrayBuffer }>("SELECT id, at, open, shas FROM blob_gone ORDER BY id")
        .map((r) => ({ id: r.id, at: r.at, blobs: new Float64Array(r.shas), openUntil: open(r) ? at + LATE_DELETION_MS : 0, failed: r.open === 1 }));
    }
    return this.deletions;
  }

  /** The deletions that took this blob, oldest first; none once somebody stored it again (`gone`). */
  private deletionsOf(sha256: string): Deletion[] {
    const prefix = prefixOf(sha256);
    return this.deletionList().filter((d) => took(d, prefix));
  }

  /** state.md §2.2 (D-352): GC deleted this blob and nobody stored it again, so no commit may name it. */
  isGone(sha256: string): boolean {
    return this.deletionsOf(sha256).length > 0;
  }

  /**
   * Deletes blobs from these storages; `last`: no other one has them. The runtime holds the deletion until the row that
   * lists them is stored.
   */
  private async sweep(doomed: StoredObject[], from: BlobStore[], last: boolean): Promise<void> {
    const { app } = this;
    const send = async () => {
      let failed: KeptObjects | null = null;
      for (let i = 0; i < doomed.length; i += PAGE) {
        const part = doomed.slice(i, i + PAGE);
        try {
          for (const store of from) await store.delete(part.map((o) => o.key));
        } catch (err) {
          if (!(err instanceof KeptObjects)) throw err;
          failed = err; // the step fails for what the bucket kept, once the rest is gone and counted
        }
        const kept = new Set(failed?.keys);
        const sizes = part.filter((o) => !kept.has(o.key)).map((o) => o.size);
        if (last) app.blobsDeleted(sizes);
        else app.countRows(sizes);
      }
      if (failed !== null) throw failed;
    };
    const list = this.deletionList();
    const at = now();
    const row = list.at(-1);
    // The steps of a run share a row: an object that starts reads every row, and a run in a large bucket has many steps.
    // So do the tries after a failed one, however late they come, each blob once: a bucket that refuses for weeks would else
    // add its blobs to the list with every try, and an object holds the whole list.
    const recent = row !== undefined && (row.failed === true || at - row.at < DEFAULTS.gcEarlyIntervalHours * HOUR_MS);
    const shared = recent && row.openUntil <= at && row.blobs.length < ROW_BLOBS_MAX;
    const blobs = Float64Array.from(new Set([...(shared ? row.blobs : []), ...doomed.map((o) => prefixOf(o.key.slice(BLOBS.length)))])).sort();
    const d: Deletion = { id: (row?.id ?? 0) + (shared ? 0 : 1), at, blobs, openUntil: at + LATE_DELETION_MS };
    app.db.run("INSERT INTO blob_gone (id, at, open, shas) VALUES (?, ?, 1, ?) ON CONFLICT (id) DO UPDATE SET at = excluded.at, open = 1, shas = excluded.shas", d.id, at, blobs.buffer);
    if (shared) list.pop();
    list.push(d);
    const sent = send();
    d.answered = sent.then(
      () => void (d.openUntil = 0),
      () => void Object.assign(d, { openUntil: now() + LATE_DELETION_MS, failed: true }),
    );
    await sent;
    app.db.run("UPDATE blob_gone SET open = 0 WHERE id = ?", d.id);
  }

  /**
   * state.md §2.2: a Worker met or stored these blobs, and their touches are recorded. Returns those that GC deleted. A
   * blob that the bucket shows after every deletion that took it was stored again, and leaves the list; as long as one
   * of them may still come, it counts as gone, and the writer asks again.
   */
  async gone(met: string[]): Promise<string[]> {
    const unsure = met.map((sha) => ({ sha, by: this.deletionsOf(sha) })).filter((u) => u.by.length > 0);
    if (unsure.length === 0) return [];
    await Promise.all(unsure.flatMap((u) => u.by.map((d) => d.answered)));
    const at = now();
    // Beside a bucket that has everything, a blob that only the own storage has now is to be sent again.
    const store = this.app.store();
    const look = store instanceof MovingStore && !this.app.moving ? store.bucket : store;
    const found = await Promise.all(unsure.map((u) => (u.by.some((d) => at < d.openUntil) ? null : look.head(blobKey(u.sha)))));
    // A deletion that is not in `by` came while this waited, and the look may be older than it.
    const back = unsure.filter((u, i) => found[i] !== null && this.deletionsOf(u.sha).every((d) => u.by.includes(d)));
    const prefixes = new Set(back.map((u) => prefixOf(u.sha)));
    for (const d of new Set(back.flatMap((u) => this.deletionsOf(u.sha)))) {
      const blobs = d.blobs.filter((p) => !prefixes.has(p));
      this.app.db.run("UPDATE blob_gone SET shas = ? WHERE id = ?", blobs.buffer, d.id);
      d.blobs = blobs;
    }
    return unsure.filter((u) => !back.includes(u)).map((u) => u.sha);
  }

  /** state.md §7.5: full index snapshots per namespace, newest 3 kept. */
  async checkpoints(at: number, s: MaintState): Promise<void> {
    const { app } = this;
    const store = app.store();
    app.files.tree.forget(); // what the object holds of the index and the copy of a large one do not fit into its memory together
    for (const { id } of app.files.namespaces()) {
      const n = app.files.nsRow(id); // as it is now: the copy before this one waited for the bucket
      if (n === null || (s.checkpoints[n.id] ?? -1) === n.head_seq) continue;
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
      for (const e of app.files.tree.all(n.id)) {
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
