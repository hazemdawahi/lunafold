// Folders that are kept on one computer (keep-here.md §5, §6): a row for each one that this router has closed, the no to every
// change at or below one, and the list that each device gets.
import { DEFAULTS, type KeepAnswer, type KeepReason, type KeptFolder, type KeptList, type Lock, type Space } from "../../../contracts/ts/src/index.ts";
import { FilesError, foldPath } from "../../../contracts/ts/src/files-service.ts";
import { DAY_MS, now } from "../lib/clock.ts";
import type { App } from "./app.ts";
import { ENDS } from "./data/messages.ts";
import type { StoredDevice } from "./devices.ts";
import type { LockTarget } from "./files/locks.ts";
import { cmpCodePoints, inSubtree, isAncestor, nameOf, parentOf } from "./files/tree.ts";
import type { Sight } from "./files/within.ts";
import { homeOf } from "./sessions/model.ts";

/** The device takes the list, and a computer the question of a page (stream.md §5). */
export const knowsKeep = (d: Pick<StoredDevice, "capabilities">): boolean => d.capabilities.includes("keep_here");

/** The closed folders of one space, by their path as the space compares names. */
interface Closed {
  fold: (path: string) => string;
  rows: Map<string, KeptFolder>;
}

/** A command that a device was asked to start (jobs.md §13), until its list has it. */
interface Begun {
  deviceId: string;
  jobId: string;
  spaceId: string;
  cwd: string;
  at: number;
}

export class Keep {
  private cache: KeptFolder[] | null = null;
  private readonly spaces = new Map<string, Closed>();
  private readonly begun = new Map<string, Begun>();
  /** What is in a row's folder, by its id: nothing in there changes while it is closed. */
  private readonly sizes = new Map<string, { files: number; bytes: number }>();

  constructor(private readonly app: App) {}

  /** Forgets the cache (after a rolled-back transaction). */
  reset(): void {
    this.cache = null;
    this.spaces.clear();
  }

  private all(): KeptFolder[] {
    return (this.cache ??= this.app.db
      .all<{ data: string }>("SELECT data FROM kept")
      .map((r) => JSON.parse(r.data) as KeptFolder)
      .sort((a, b) => cmpCodePoints(a.spaceId, b.spaceId) || cmpCodePoints(a.path, b.path)));
  }

  private of(ns: string): Closed {
    let closed = this.spaces.get(ns);
    if (closed === undefined) {
      const rows = this.all().filter((k) => k.spaceId === ns);
      const fold = this.foldOf(ns);
      this.spaces.set(ns, (closed = { fold, rows: new Map(rows.map((k) => [fold(k.path), k])) }));
    }
    return closed;
  }

  private foldOf(ns: string): (path: string) => string {
    return this.app.files.nsRow(ns)?.case_insensitive === 0 ? (path) => path : foldPath;
  }

  // -- what is closed ---------------------------------------------------------------------------------

  /** The closed folder that a path is, or is in. */
  private around(ns: string, path: string): KeptFolder | undefined {
    const { fold, rows } = this.of(ns);
    if (rows.size === 0) return undefined;
    for (let p = fold(path); p !== ""; p = parentOf(p)) {
      const row = rows.get(p);
      if (row !== undefined) return row;
    }
    return undefined;
  }

  closed(ns: string, path: string): boolean {
    return this.around(ns, path) !== undefined;
  }

  /**
   * THE ONE QUESTION of every door that gives out a path, a version or a text (keep-here.md §5): for a server there is nothing at
   * or below a closed folder, as if it had never been. Undefined: this caller sees everything. `FilesEngine.access` asks it.
   */
  sight(p: { kind: string; deviceKind?: string } | null, ns: string): Sight | undefined {
    if (p?.kind !== "device" || p.deviceKind !== "machine") return undefined;
    const { fold, rows } = this.of(ns);
    if (rows.size === 0) return undefined;
    const hides = (path: string): boolean => this.closed(ns, path);
    let before: { root: string; until: number }[] | undefined;
    const was: Sight["was"] = (e) => (before ??= this.app.projects.before(ns, hides, now())).some((f) => e.committedAt <= f.until && inSubtree(fold(f.root), fold(e.path)));
    return { hides, was, closed: [...rows.values()].map((k) => k.path) };
  }

  /** The sums of a space as this caller sees them. */
  sums<T extends { trackedFiles: number; totalBytes: number }>(p: Parameters<Keep["sight"]>[0], ns: string, all: T): T {
    if (this.sight(p, ns) === undefined) return all;
    const { files, bytes } = this.inClosed(ns);
    return { ...all, trackedFiles: all.trackedFiles - files, totalBytes: all.totalBytes - bytes };
  }

  /** What a new machine gets of a space: what a closed folder still has here goes to none (whole-folder.md §3). */
  bytesFor(space: Space | null): number {
    return space === null ? 0 : space.totalBytes - this.inClosed(space.spaceId).bytes;
  }

  private inClosed(ns: string): { files: number; bytes: number } {
    const n = this.app.files.nsRow(ns)!;
    const sum = { files: 0, bytes: 0 };
    for (const k of this.all()) {
      if (k.spaceId !== ns || this.closed(ns, parentOf(k.path))) continue;
      let size = this.sizes.get(k.id);
      if (size === undefined) {
        const files = this.app.files.subtree(n, k.path, Infinity, () => undefined as never).filter((e) => e.kind !== "dir");
        size = { files: files.length, bytes: files.reduce((all, e) => all + e.size, 0) };
        this.sizes.set(k.id, size);
      }
      sum.files += size.files;
      sum.bytes += size.bytes;
    }
    return sum;
  }

  /** state.md §11.3 (D-1039): `423 locked` for a change at or below a closed folder, or of one around it. Nothing opens it. */
  check(ns: string, targets: readonly LockTarget[], at: number): void {
    const { fold, rows } = this.of(ns);
    if (rows.size === 0) return;
    for (const t of targets) {
      const path = fold(t.path);
      const row = this.around(ns, t.path) ?? (t.recursive ? [...rows].find(([closed]) => isAncestor(path, closed))?.[1] : undefined);
      if (row !== undefined) throw new FilesError("locked", "the folder is kept on one computer", { path: t.path, lock: lockOf(row, at) });
    }
  }

  // -- the lists --------------------------------------------------------------------------------------

  private get rev(): number {
    return this.app.db.getMeta<number>("kept_rev") ?? 0;
  }

  /** `welcome.kept` and `folder.kept`: all of them, for a device that knows them. */
  keptFor(d: StoredDevice): KeptList | undefined {
    return knowsKeep(d) ? { rev: this.rev, folders: this.all() } : undefined;
  }

  /** Beside the projects of these spaces; nothing where none is closed. */
  shown(spaceIds: readonly string[]): { kept?: KeptFolder[] } {
    const kept = this.all().filter((k) => spaceIds.includes(k.spaceId));
    return kept.length === 0 ? {} : { kept };
  }

  /** After a change: every device that is there hears the whole list, and the pages the projects. */
  private tell(spaceId: string): void {
    for (const d of this.app.devices.active()) {
      const list = this.keptFor(d);
      if (list !== undefined) this.app.hub.toDevice(d.deviceId, { type: "folder.kept", ...list });
    }
    this.app.projects.shownAnew(spaceId);
    this.app.data.changed();
  }

  /** In a transaction. */
  private changed(): number {
    const rev = this.rev + 1;
    this.app.db.setMeta("kept_rev", rev);
    this.reset();
    return rev;
  }

  private save(k: KeptFolder): void {
    this.app.db.run("INSERT INTO kept (id, data) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data", k.id, JSON.stringify(k));
  }

  // -- changes ----------------------------------------------------------------------------------------

  /** `PUT /v1/ns/{ns}/keep/{id}` (files-api.md §6.2) of the computer `d`. */
  close(d: StoredDevice, id: string, spaceId: string, path: string, seenSeq: number, at: number): number {
    const same = this.all().find((k) => k.id === id);
    if (same !== undefined && (same.spaceId !== spaceId || same.path !== path)) throw new FilesError("invalid_request", "another folder has this id", { field: "id", reason: "taken" });
    // One folder has one row. A folder inside a closed one has its own, for the other one can open first.
    const { fold } = this.of(spaceId);
    const root = fold(path);
    const closed = this.around(spaceId, path);
    if (closed !== undefined && fold(closed.path) === root) return this.rev;
    if (this.all().length >= DEFAULTS.keepHereFoldersMax) {
      throw new FilesError("too_large", "too many folders are kept on one computer", { limitName: "keepHereFoldersMax", limit: DEFAULTS.keepHereFoldersMax });
    }
    const inside = (p: string): boolean => inSubtree(root, fold(p));
    if (this.app.files.log.changedSince(spaceId, seenSeq, inside)) {
      throw new FilesError("conflict", "the folder has newer changes", { headSeq: this.app.files.nsRow(spaceId)!.head_seq });
    }
    const why = this.busy(d.deviceId, spaceId, inside, at);
    if (why !== null) throw new FilesError("invalid_state", "another device works in the folder", why);
    const rev = this.app.run(() => {
      this.save({ id, spaceId, path, name: nameOf(path), deviceId: d.deviceId, deviceName: d.name, since: at });
      return this.changed();
    });
    this.tell(spaceId);
    return rev;
  }

  /** `DELETE /v1/ns/{ns}/keep/{id}`: the same answer without such a row. */
  open(id: string, spaceId: string): number {
    const row = this.all().find((k) => k.id === id && k.spaceId === spaceId);
    if (row === undefined) return this.rev;
    const rev = this.app.run(() => {
      this.app.db.run("DELETE FROM kept WHERE id = ?", id);
      return this.changed();
    });
    this.tell(spaceId);
    // A device that met the lock holds the folder back until it hears that, or until the lock's `expiresAt`.
    this.app.hub.toDevices({ type: "lock.changed", namespace: spaceId, path: row.path, lock: null });
    this.app.data.desk.opened(spaceId);
    return rev;
  }

  /** The owner gave a device another name; in the caller's transaction or none. */
  renamed(d: StoredDevice): void {
    const rows = this.all().filter((k) => k.deviceId === d.deviceId && k.deviceName !== d.name);
    if (rows.length === 0) return;
    this.app.run(() => {
      for (const k of rows) this.save({ ...k, deviceName: d.name });
      this.changed();
    });
    for (const spaceId of new Set(rows.map((k) => k.spaceId))) this.tell(spaceId);
  }

  // -- who works there (keep-here.md §5) --------------------------------------------------------------

  /** A device was asked for a command in this folder; its next lists say what became of it. */
  asked(job: Begun): void {
    this.begun.set(job.jobId, job);
  }

  /** It said no: nothing runs. */
  refused(jobId: string): void {
    this.begun.delete(jobId);
  }

  /** Why another device than `mine` keeps the folder open, the first that holds. */
  private busy(mine: string, spaceId: string, inside: (path: string) => boolean, at: number): { state: KeepReason; deviceName: string } | null {
    const { app } = this;
    const says = (state: KeepReason, deviceId: string) => ({ state, deviceName: app.devices.get(deviceId)?.name ?? "" });
    for (const s of app.sessions.sessions()) {
      const holder = s.lease?.holderDeviceId;
      if (holder !== undefined && holder !== mine && s.spaceId === spaceId && (inside(homeOf(s).cwd) || inside(s.cwd))) return says("session", holder);
    }
    const jobs = app.jobs.view(at).filter((j) => j.deviceId !== mine && j.spaceId === spaceId && inside(j.cwd));
    const runs = jobs.find((j) => j.endedAt === null);
    if (runs !== undefined) return says("command", runs.deviceId);
    for (const [jobId, b] of this.begun) {
      if (at - b.at > DEFAULTS.deviceReportStaleMs || app.jobs.find(b.deviceId, jobId) !== null) this.begun.delete(jobId);
      else if (b.deviceId !== mine && b.spaceId === spaceId && inside(b.cwd)) return says("command", b.deviceId);
    }
    const away = jobs.find((j) => j.from !== undefined && j.lost === undefined && j.notStarted === undefined && (j.endSeq === undefined || this.comes(mine, spaceId, j.cwd, j.deviceId)));
    return away === undefined ? null : says("results", away.deviceId);
  }

  /** Whether big files that a command made on `on` are still to come to `mine`: one that cannot come is not waited for. */
  private comes(mine: string, spaceId: string, cwd: string, on: string): boolean {
    try {
      const { files, why } = this.app.data.desk.missing(mine, { spaceId, cwd, on });
      return files > 0 && !ENDS.includes(why);
    } catch (err) {
      if (err instanceof FilesError) return false; // one of the two knows no big files, or no start is known there
      throw err;
    }
  }
}

/** The lock that a change below a closed folder meets (state.md §11.3). It is in no table. */
function lockOf(k: KeptFolder, at: number): Lock {
  return {
    lockId: `lck_${k.id.slice("kep_".length)}` as Lock["lockId"],
    token: null,
    namespace: k.spaceId,
    path: k.path,
    depth: "infinity",
    scope: "exclusive",
    kind: "advisory",
    reason: "user",
    informational: false,
    holder: { kind: "device", id: k.deviceId, name: k.deviceName },
    owner: null,
    timeoutS: DEFAULTS.fileLockMaxTtlS,
    createdAt: k.since,
    expiresAt: at + DAY_MS,
    lockNull: false,
    baseEtag: null,
    kept: true,
  };
}

const STATES: readonly KeepAnswer["state"][] = ["kept", "stopping", "refused"];
const REASONS: readonly KeepReason[] = ["session", "command", "results", "review"];

/** The computer's answer with only the words that the contract names; null when it is none. */
export function takeAnswer(said: Record<string, unknown>): KeepAnswer | null {
  const state = STATES.find((s) => s === said["state"]);
  const reason = state === "kept" ? undefined : REASONS.find((r) => r === said["reason"]);
  if (state === undefined || (state === "refused" && reason === undefined)) return null;
  const name = said["deviceName"];
  return {
    state,
    ...(reason !== undefined && { reason }),
    ...(reason !== undefined && typeof name === "string" && name !== "" && [...name].length <= DEFAULTS.deviceNameMaxChars && { deviceName: name }),
    ...(said["hubCopy"] === true && { hubCopy: true as const }),
    ...(said["others"] === true && { others: true as const }),
  };
}
