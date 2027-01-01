// Who has which version of a big file: the table of data.md §4.2 and what it leaves open, what a device says it holds, and many
// deletes that wait for the owner (data-moves.md §3.2, §3.3, §4). The stand-in in Go is contract/fakes.DataHub, and both run the
// same stories. No path is logged here.
import {
  DEFAULTS,
  type Bytes,
  type DataAnswer,
  type DataChange,
  type DataHeldVersion,
  type DataHoldResult,
  type DataNews,
  type DataSet,
  type DeviceId,
  type ErrorCode,
  type GuardConfirmation,
  type RelPath,
  type Sha256,
  type SpaceId,
  type TimestampMs,
  dataFolderIn,
  dataHoldText,
} from "../../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { DAY_MS } from "../../lib/clock.ts";
import { newId } from "../../lib/ids.ts";
import { sha256HexSync } from "../../lib/sha256.ts";
import { projectRoot, type DataCommitted, type DataDevice, type DataHost, type DataPlace, type DataPut, type DataTreeOp } from "../data-seams.ts";
import { cmpCodePoints } from "../files/tree.ts";
import { invalid } from "../http.ts";
import { takeChange, takeHold, takeSay } from "./checks.ts";

/** A device's copy of a data set. */
export interface Copy {
  /** 0: it has none, but a file of its own there that met a `conflict`. It wants the current version (§4.4). */
  v: number;
  /** Its bytes, when they are not those of the record. */
  m?: Sha256;
  /** Since when, or since when it is `gone`. */
  at: TimestampMs;
  /** By a transfer. */
  came?: true;
  /** The device deleted this version: it is no copy, and does not come back by itself. */
  gone?: true;
  /** The data set was moved, and the copy is still at this path. */
  from?: RelPath;
}
/** The last transfer of a data set to a device failed. */
export interface Failure {
  v: number;
  from: DeviceId;
  /** How often for this version. */
  times: number;
  at: TimestampMs;
  code: ErrorCode;
  /** Bytes that were still to come. */
  left?: Bytes;
}
/** A record is never changed, only replaced. */
export interface DataRecord {
  set: DataSet;
  held: Record<DeviceId, Copy>;
  /** Since when there is a data set at this path. */
  born: TimestampMs;
  /** The time of the file itself, as its device said it, and never later than when it said it. */
  made?: TimestampMs;
  /**
   * The index entry that the first version here came from, and that version: below 0 when it had other bytes than the entry, and
   * 0 when it came by a move (§4.5).
   */
  from?: { entry: number; v: number };
  /** Where data sets went that were moved away from here, the last ones: a copy that has not followed is still here. */
  to?: RelPath[];
  failed?: Record<DeviceId, Failure>;
  /** A program on this computer, which asked for a start, has this database open (`opened`). The next version is a whole one again. */
  open?: DeviceId;
  /** It is deleted only because no other device was known to have a copy: one that turns up brings it back (§4.4). */
  alone?: true;
}
/** The records of a workspace. */
interface Space {
  recs: Map<RelPath, DataRecord>;
  /** The number of the last row of its log, and of the last one that its pages have. */
  last: number;
  paged: number;
  /** The highest version of a record that is forgotten: a path without a record begins above it, so no path gets a number twice. */
  forgot: number;
}

interface Held {
  id: string;
  spaceId: SpaceId;
  path: RelPath;
  device: DeviceId;
  change: DataChange;
  state: "pending" | "rejected";
  at: TimestampMs;
  /** The files of the window that were deleted before it, of both kinds, and those that this change takes. */
  before: number;
  lost: number;
  tracked: number;
  threshold: number;
}

/** The numbers of state.md §9, which the owner can set. */
export type LossLimits = Record<"massDeleteMinFiles" | "massDeletePercent", number>;

/** Paths that the owner sees of what waits for him, as for ordinary files (files/commit.ts). */
const SAMPLE_PATHS_MAX = 20;

const noSuch = (): FilesError => new FilesError("not_found", "no such data set");

export class DataRecords {
  private readonly loaded = new Map<SpaceId, Space>();
  /**
   * By device and workspace: when it began to say what it holds, and what of that it was told to say again. In memory alone:
   * without it a page counts as it stands, and such a copy gets a new number.
   */
  private readonly rounds = new Map<string, { since: TimestampMs; unknown: Map<RelPath, DataHeldVersion> }>();
  /** The records that were written since the last `takeChanged`. */
  private changed = new Map<string, DataPlace>();
  /** Those that had a copy when a big file became an ordinary one (§4.5), since the last `takeEnded`. */
  private ended: { set: DataSet; had: DeviceId[] }[] = [];
  /** What the open transaction replaced, in order. */
  private undo: (DataPlace & { old: DataRecord | undefined })[] = [];
  private depth = 0;

  constructor(
    private readonly host: Pick<DataHost, "asleep" | "closed" | "mayTouch" | "db" | "now" | "devices" | "projects" | "removed" | "ordinaryFiles" | "ordinaryDeletes" | "entryAt" | "checkReserve">,
    private readonly limits: () => LossLimits = () => DEFAULTS,
    /** No other device that has the file or wants it has a straight path to this one. */
    private readonly alone: (deviceId: DeviceId, rec: DataRecord) => boolean = () => false,
  ) {}

  // -- reading --------------------------------------------------------------------------------------

  private space(spaceId: SpaceId): Space {
    let space = this.loaded.get(spaceId);
    if (space !== undefined) return space;
    const { db } = this.host;
    space = { recs: new Map(), last: 0, paged: 0, forgot: db.one<{ version: number }>("SELECT version FROM data_forgot WHERE space = ?", spaceId)?.version ?? 0 };
    const take = (data: string): void => {
      for (const rec of JSON.parse(data) as DataRecord[]) space!.recs.set(rec.set.path, rec);
    };
    for (const page of db.each<{ upto: number; data: string }>("SELECT upto, data FROM data_page WHERE space = ? ORDER BY n", spaceId)) {
      space.last = space.paged = page.upto;
      take(page.data);
    }
    const log = db.all<{ n: number; data: string }>("SELECT n, data FROM data_log WHERE space = ?", spaceId);
    for (const { n, data } of log.sort((a, b) => a.n - b.n)) {
      if (n <= space.paged) continue;
      space.last = n;
      take(data);
    }
    this.loaded.set(spaceId, space);
    return space;
  }

  get(spaceId: SpaceId, path: RelPath): DataRecord | null {
    return this.space(spaceId).recs.get(path) ?? null;
  }

  /** Every record of a workspace, the deleted ones too. The loop over them must not write. */
  all(spaceId: SpaceId): Iterable<DataRecord> {
    return this.space(spaceId).recs.values();
  }

  /** The devices that have a copy, each with its version. */
  holders(spaceId: SpaceId, path: RelPath): Record<DeviceId, number> {
    const there = this.there(spaceId);
    const held = Object.entries(this.get(spaceId, path)?.held ?? {});
    return Object.fromEntries(held.filter(([d, c]) => there.has(d) && isCopy(c)).map(([d, c]) => [d, c.v]));
  }

  /** What a device's copy needs without a byte: a delete or a move that it has not followed (data-moves.md §3.6). */
  newsFor(deviceId: DeviceId, rec: DataRecord): DataNews | null {
    const copy = rec.held[deviceId];
    const deleted = rec.set.deletedAt !== undefined;
    if (copy === undefined || !isCopy(copy)) return deleted && (copy === undefined ? this.leftover(deviceId, rec) : copy.v === 0) ? { set: rec.set } : null;
    if (copy.from === undefined) return deleted ? { set: rec.set } : null;
    if (!deleted && copy.m === undefined) return { set: rec.set, from: copy.from };
    const old = this.get(rec.set.spaceId, copy.from); // the bytes are no use at the new path
    return old?.set.deletedAt === undefined ? null : { set: old.set };
  }

  /**
   * The device can have the small file from before this one grew, at its marked entry, though it never had the big one, which is
   * deleted now. No feed says so, since the entry is as it was.
   */
  private leftover(deviceId: DeviceId, rec: DataRecord): boolean {
    const { home, deletedAt } = rec.set;
    return home !== deviceId && deletedAt! > this.host.now() - DEFAULTS.historyRetentionDays * DAY_MS && this.hasMarked(rec);
  }

  /** The transaction around all this failed: the tables are as before it, and so is what is read from them again. */
  reread(): void {
    this.loaded.clear();
    this.changed.clear();
    this.ended = [];
  }

  takeEnded(): { set: DataSet; had: DeviceId[] }[] {
    const out = this.ended;
    this.ended = [];
    return out;
  }

  takeChanged(): DataPlace[] {
    const places = [...this.changed.values()];
    this.changed = new Map();
    return places;
  }

  // -- writing --------------------------------------------------------------------------------------

  /** One transaction, or a part of one. After a failed one the records are as they were before it. */
  tx<T>(fn: () => T): T {
    const from = this.undo.length;
    this.depth += 1;
    try {
      return this.host.db.tx(() => {
        const out = fn();
        if (this.depth === 1) this.flush();
        return out;
      });
    } catch (err) {
      for (const { spaceId, path, old } of this.undo.splice(from).reverse()) {
        const { recs } = this.space(spaceId);
        if (old === undefined) recs.delete(path);
        else recs.set(path, old);
      }
      if (this.depth === 1) this.loaded.clear(); // the numbers of its rows too
      throw err;
    } finally {
      this.depth -= 1;
      if (this.depth === 0) this.undo = [];
    }
  }

  private save(rec: DataRecord): void {
    const { spaceId, path } = rec.set;
    const { recs } = this.space(spaceId);
    this.undo.push({ spaceId, path, old: recs.get(path) });
    recs.set(path, rec);
  }

  /** Writes what the transaction changed: a row of the log for each workspace, however many records it is. */
  private flush(): void {
    const changed = new Map<SpaceId, Set<RelPath>>();
    for (const { spaceId, path } of this.undo) changed.set(spaceId, (changed.get(spaceId) ?? new Set()).add(path));
    for (const [spaceId, paths] of changed) {
      const space = this.space(spaceId);
      const rows = textsOf([...paths].map((p) => space.recs.get(p)!));
      if (space.last + rows.length - space.paged > DEFAULTS.dataLogMaxRows) this.writePages(spaceId, space);
      else {
        for (const data of rows) {
          space.last += 1;
          this.host.db.run("INSERT INTO data_log (space, slot, n, data) VALUES (?, ?, ?, ?) ON CONFLICT (space, slot) DO UPDATE SET n = excluded.n, data = excluded.data", spaceId, space.last % DEFAULTS.dataLogMaxRows, space.last, data);
        }
      }
      for (const path of paths) this.changed.set(`${spaceId} ${path}`, { spaceId, path });
    }
  }

  private writePages(spaceId: SpaceId, space: Space): void {
    this.forgetDeleted(spaceId, space);
    const { db } = this.host;
    const pages = textsOf([...space.recs.values()]);
    for (const [n, data] of pages.entries()) {
      db.run("INSERT INTO data_page (space, n, upto, data) VALUES (?, ?, ?, ?) ON CONFLICT (space, n) DO UPDATE SET upto = excluded.upto, data = excluded.data", spaceId, n, space.last, data);
    }
    db.run("DELETE FROM data_page WHERE space = ? AND n >= ?", spaceId, pages.length);
    space.paged = space.last;
  }

  /** Lets go of deleted data sets that no device has a copy of, the oldest ones (§4.1). */
  private forgetDeleted(spaceId: SpaceId, space: Space): void {
    const { recs, forgot } = space;
    const there = this.there(spaceId);
    const waits = new Set<RelPath>(); // a copy that has not followed a move is found by its old path
    const deleted: DataRecord[] = [];
    for (const rec of recs.values()) {
      let some = false;
      for (const [d, c] of Object.entries(rec.held)) {
        if (!there.has(d) || !isCopy(c)) continue;
        some = true;
        if (c.from !== undefined) waits.add(c.from);
      }
      if (!some && rec.set.deletedAt !== undefined) deleted.push(rec);
    }
    const since = this.host.now() - DEFAULTS.historyRetentionDays * DAY_MS;
    deleted.sort((a, b) => b.set.deletedAt! - a.set.deletedAt!);
    for (const [i, rec] of deleted.entries()) {
      const { path, version, deletedAt } = rec.set;
      if ((i < DEFAULTS.dataDeletedMax && deletedAt! >= since) || waits.has(path)) continue;
      // Without the record the entry would count again, and bring back what was deleted.
      if (this.hasMarked(rec)) continue;
      recs.delete(path);
      space.forgot = Math.max(space.forgot, version);
    }
    if (space.forgot > forgot) this.host.db.run("INSERT INTO data_forgot (space, version) VALUES (?, ?) ON CONFLICT (space) DO UPDATE SET version = excluded.version", spaceId, space.forgot);
  }

  private setCopy(rec: DataRecord, deviceId: DeviceId, copy: Copy | undefined): void {
    const held = { ...rec.held };
    if (copy === undefined) delete held[deviceId];
    else held[deviceId] = copy;
    this.save(without(rec, deviceId, held));
  }

  /** `data.say`: an answer for each change. One that is refused stops no other; on a day without rows none is done. */
  say(deviceId: DeviceId, body: unknown): DataAnswer[] {
    const me = this.device(deviceId);
    const changes = takeSay(body);
    const spent = (err: FilesError) => err.code === "platform_quota_exceeded";
    const refused = (err: unknown, mine: (err: FilesError) => boolean): DataAnswer => {
      if (!(err instanceof FilesError) || !mine(err)) throw err;
      return { error: { code: err.code, message: err.message } };
    };
    try {
      this.host.checkReserve();
      return this.tx(() =>
        changes.map((raw) => {
          try {
            const c = takeChange(raw);
            this.open(me, c.spaceId);
            this.mayChange(c);
            if ((c.op === "put" || c.op === "move") && !(this.picked(me, c.spaceId, c.path) && (c.op === "put" || this.picked(me, c.spaceId, c.from)))) throw new FilesError("forbidden", "this server is not picked for the project");
            return this.tx(() => this.change(me, c));
          } catch (err) {
            return refused(err, (e) => !spent(e));
          }
        }),
      );
    } catch (err) {
      const answer = refused(err, spent);
      return changes.map(() => answer);
    }
  }

  private change(me: DataDevice, said: DataChange): DataAnswer {
    const c = this.onCurrent(me, said);
    const rec = this.get(c.spaceId, c.path);
    const lost = this.lostBy(me, c, rec);
    const held = this.heldOf(c.spaceId, c.path, me.deviceId);
    if (held !== null) {
      const { change } = held;
      const same = change.op === c.op && change.base === c.base && manifestOf(change) === manifestOf(c);
      if (same && rec !== null && this.stands(held)) {
        if (held.state === "pending") return { set: rec.set, held: held.id };
        if (rec.held[me.deviceId] !== undefined) this.setCopy(rec, me.deviceId, undefined);
        return { set: rec.set, rejected: true };
      }
      this.forgetHeld(held);
    }
    if (lost > 0 && !(c.op === "put" && this.unreachable(rec!, me.deviceId))) {
      const id = this.guard(me, c, lost);
      if (id !== null) return { set: rec!.set, held: id };
    }
    return this.apply(me, c);
  }

  /** Somebody changed the file and changed it back: a change of a copy from before is on top of the same bytes (§4.4). */
  private onCurrent(me: DataDevice, c: DataChange): DataChange {
    const rec = this.get(c.spaceId, c.op === "move" ? c.from : c.path);
    const had = rec?.held[me.deviceId];
    return had !== undefined && isCurrent(had) && had.from === undefined && had.v === c.base ? { ...c, base: rec!.set.version } : c;
  }

  /** The table of data.md §4.2. */
  private apply(me: DataDevice, c: DataChange): DataAnswer {
    const { deviceId } = me;
    const at = this.host.now();
    if (c.op === "put") return this.put(me, c, at);
    const path = c.op === "move" ? c.from : c.path;
    this.leaveMoved(me, c.spaceId, path, c.op !== "drop");
    const rec = this.get(c.spaceId, path);
    if (rec === null) throw noSuch();
    const live = rec.set.deletedAt === undefined;
    const current = live && c.base === rec.set.version;
    if (c.op === "move") {
      const to = this.get(c.spaceId, c.path);
      const free = (to === null || to.set.deletedAt !== undefined) && this.ordinary(c.spaceId, c.path) === null;
      if (current && free && (me.laptop || rec.set.origin === deviceId)) return this.move(me, rec, to, c.path, at);
      this.leave(me, rec, c.base, true, at);
      return this.put(me, { ...c, op: "put", base: 0 }, at);
    }
    const all = current && me.laptop;
    if (c.op === "delete" && live && (all || this.others(rec, deviceId) === 0)) {
      const { [deviceId]: _, ...held } = rec.held;
      const set = { ...this.next(me, rec.set, at), deletedAt: at };
      if (!me.laptop) held[deviceId] = { v: set.version, at, gone: true };
      this.save({ set, held, born: rec.born, ...(rec.from && { from: rec.from }), ...(rec.to && { to: rec.to }), ...(!all && { alone: true }) });
      return { set };
    }
    this.leave(me, rec, c.base, c.op === "delete", at);
    return { set: rec.set };
  }

  private put(me: DataDevice, c: Extract<DataChange, { op: "put" }>, at: TimestampMs): DataAnswer {
    const { deviceId } = me;
    const { spaceId, path, kind, manifestId, size, files, base, ageMs = 0 } = c;
    this.leaveMoved(me, spaceId, path, false);
    const now = this.get(spaceId, path);
    const had = now?.held[deviceId];
    const follows = had?.m === undefined && now?.set.version === base && now.set.manifestId === manifestId;
    // One that did not follow a move says another file at the new path.
    const rec = now !== null && had?.from !== undefined && !follows ? this.stayBehind(now, deviceId, at) : now;
    const live = rec !== null && rec.set.deletedAt === undefined;
    const version = rec?.set.version ?? this.space(spaceId).forgot;
    // The router gave this number, and its storage went back since: what the device has is newer (§4.4).
    const back = base > version;
    if (back && base > DEFAULTS.dataVersionMax) throw invalid("base", "number");
    // What the index has of this path (§4.5). Nobody asks for the bytes that a device would give up for them (§4.4).
    // A version that came after the end came after its entry too, and without a record nothing says that the entry is newer.
    const known = Math.max(c.entry?.version ?? 0, back ? (rec?.set.entry ?? Infinity) : 0);
    if (!(live && rec.set.manifestId === manifestId)) {
      if (rec !== null && base === 0 && c.entry?.same && known <= (rec.from?.entry ?? 0) && !rec.alone && !(live && this.lost(rec))) {
        if (live) this.wants(rec, now, deviceId, at);
        return { set: rec.set, older: true, error: { code: "conflict", message: "this is an older version of the file" } };
      }
      const first = rec?.from;
      if (live && base === 0 && first && Math.abs(first.v) === version && (known > first.entry || (known === first.entry && first.v > 0))) return this.put(me, { ...c, base: version }, at);
      const newer = !live && kind === "file" && known < (this.ordinary(spaceId, path) ?? 0);
      const end = rec?.set.entry;
      if (end !== undefined && (known < end ? newer || c.entry?.same : newer && base > 0)) {
        const set = { ...rec!.set, version: Math.max(version, base) }; // no version of the big file is newer than its end
        if (back) this.save({ ...rec!, set });
        return { set, error: { code: "conflict", message: "it is an ordinary file by now" } };
      }
      if (newer) return { error: { code: "invalid_state", message: "the index has a newer version of this file: take that first" } };
    }
    const again = this.rounds.get(`${deviceId} ${spaceId}`)?.unknown.get(path);
    const kept = back && again?.version === base && again.manifestId === manifestId;
    if (live && rec.set.manifestId === manifestId && !back) {
      this.has(rec, deviceId, version, manifestId, at);
      return { set: rec.set };
    }
    // The first time that a computer and a server meet in an input folder, the computer's file has the name on both (§4.4).
    const ours = live && base === 0 && me.laptop && this.madeBesideIt(rec);
    if (live && version !== base && !back && !ours && !this.lost(rec)) {
      this.wants(rec, now, deviceId, at);
      return { set: rec.set, error: { code: "conflict", message: "the data set has another version by now" } };
    }
    if (live && !back && this.unreachable(rec, deviceId)) return { set: rec.set, waits: "no_path" };
    // What was there before and is said again is no change, so it does not go to those that deleted it.
    const old = rec !== null && ((had !== undefined && isCopy(had) && (had.m ?? rec.set.manifestId) === manifestId) || (rec.alone === true && base > 0 && rec.set.manifestId === manifestId));
    const before: DataSet = {
      ...(live && !ours ? rec.set : { spaceId, path, origin: deviceId, home: deviceId, changedAt: at, goneIn: 1, ...(c.conflictOf && { conflictOf: c.conflictOf }) }),
      ...{ kind, manifestId, size, files, version: kept ? base - 1 : Math.max(version, base) },
    };
    // What a device finds in its first look can be from last week, and is no result of a command that began since (data-moves.md §3.2).
    const set = { ...this.next(me, before, at), changedAt: Math.max(live ? rec.set.changedAt : 0, at - ageMs) };
    const held: DataRecord["held"] = {};
    for (const [d, copy] of Object.entries(rec?.held ?? {})) {
      if (!copy.gone) held[d] = beside(copy, rec!.set.manifestId, manifestId);
      else if (old) held[d] = { ...copy, v: set.version };
    }
    held[deviceId] = { v: set.version, at };
    // Of two edits of one entry at the same time, the second one is a conflict (§4.5).
    const entry = kind === "file" ? this.host.entryAt(spaceId, path)?.version : undefined;
    const from = live ? rec.from : entry && { entry, v: c.entry?.same ? set.version : -set.version };
    this.save({ set, held, born: live ? rec.born : at, ...(c.changedAt !== undefined && { made: Math.min(c.changedAt, at) }), ...(from && { from }), ...(rec?.to && { to: rec.to }) });
    return { set };
  }

  /** Another device has the current version, and none could fetch the next one from this device: it would wait for ever (§4.4). */
  private unreachable(rec: DataRecord, deviceId: DeviceId): boolean {
    const there = this.there(rec.set.spaceId);
    return Object.entries(rec.held).some(([d, c]) => d !== deviceId && isCurrent(c) && there.has(d)) && this.alone(deviceId, rec);
  }

  /** Only servers had this file of an input folder so far: a program there made it, or got it from its source. */
  private madeBesideIt({ set, held }: DataRecord): boolean {
    const servers = new Set(this.host.devices().filter((d) => !d.laptop).map((d) => d.deviceId));
    return [set.origin, set.home, ...Object.keys(held).filter((d) => isCopy(held[d]!))].every((d) => servers.has(d)) && dataFolderIn(projectRoot(this.host.projects(set.spaceId), set), set)?.is === "inputs";
  }

  /** A put of the device met a conflict: it wants the version that it met. `was` is the record before `rec`. */
  private wants(rec: DataRecord, was: DataRecord | null, deviceId: DeviceId, at: TimestampMs): void {
    const own = rec.held[deviceId];
    if (own === undefined || own.gone) this.setCopy(rec, deviceId, { v: 0, at });
    else if (rec !== was) this.save(rec);
  }

  /** A new version at the new path. The others have its bytes at the old one. `me` null: the page or a drive moved it, and `entry` went along. */
  private move(me: DataDevice | null, rec: DataRecord, there: DataRecord | null, path: RelPath, at: TimestampMs, entry: number | null = null): DataAnswer {
    const { conflictOf: _, ...old } = rec.set; // with a name of its own it is a file like any other (§4.4)
    const set = this.next(me, { ...old, path, version: Math.max(old.version, there?.set.version ?? this.space(old.spaceId).forgot) }, at);
    const held: DataRecord["held"] = {};
    for (const [d, copy] of Object.entries(there?.held ?? {})) if (!copy.gone) held[d] = beside(copy, there!.set.manifestId, set.manifestId);
    for (const [d, copy] of Object.entries(rec.held)) {
      if (copy.gone) {
        if (held[d] === undefined && copy.v === old.version) held[d] = { ...copy, v: set.version };
      } else if (copy.v > 0) {
        const { from = old.path, ...here } = copy;
        held[d] = from === path ? here : { ...here, from }; // moved back before it followed: an older version here
      }
    }
    if (me !== null) held[me.deviceId] = { v: set.version, at };
    const from = entry === null ? there?.from : { entry, v: 0 };
    this.save({ set, held, born: rec.born, ...(rec.made !== undefined && { made: rec.made }), ...(from && { from }), ...(there?.to && { to: there.to }) });
    // Who waits for the version at the old path, which never comes now, hears of its end (§3.6).
    const waits = Object.fromEntries(Object.entries(rec.held).filter(([, c]) => c.v === 0));
    const to = [...(rec.to ?? []).filter((p) => p !== path), path].slice(-DEFAULTS.dataMovedToMax);
    this.save({ set: { ...this.next(me, old, at), deletedAt: at }, held: waits, born: rec.born, ...(rec.from && { from: rec.from }), to });
    return { set };
  }

  /** The record with the next version, which `me` makes; null: the page or a drive, which changes no byte. */
  private next(me: DataDevice | null, set: DataSet, at: TimestampMs): DataSet {
    const version = set.version + 1;
    if (me === null) return { ...set, version, changedAt: at };
    return { ...set, version, home: me.deviceId, changedAt: at, ...((me.laptop || set.origin === me.deviceId) && { goneIn: version }) };
  }

  /** The device has no copy any more. A server that deleted it does not get that version again by itself. */
  private leave(me: DataDevice, rec: DataRecord, base: number, deleted: boolean, at: TimestampMs): void {
    const had = rec.held[me.deviceId];
    const gone = deleted && !me.laptop && rec.set.deletedAt === undefined && base > 0;
    if (had?.gone ? !gone || had.v >= base : had === undefined && !gone) return;
    this.setCopy(rec, me.deviceId, gone ? { v: base, at, gone: true } : undefined);
  }

  /** The device's copy at `path` is another one now, or none: it is no more the one of a data set that was moved away from there. */
  private leaveMoved(me: DataDevice, spaceId: SpaceId, path: RelPath, deleted: boolean): void {
    const seen = new Set<RelPath>();
    const next = [path];
    for (let p = next.pop(); p !== undefined; p = next.pop()) {
      if (seen.has(p)) continue;
      seen.add(p);
      const rec = this.get(spaceId, p);
      const copy = rec?.held[me.deviceId];
      if (rec !== null && copy?.from === path) return this.leave(me, rec, copy.m === undefined ? rec.set.version : copy.v, deleted, this.host.now());
      next.push(...(rec?.to ?? []));
    }
  }

  /**
   * What a server deleted itself comes to it again, as far as it is `wanted` and another device has it: a new start needs it
   * (§8.1). Gives what takes this back; null: there is nothing of the kind.
   */
  comeAgain(deviceId: DeviceId, spaceId: SpaceId, wanted: (set: DataSet) => boolean): (() => void) | null {
    const marks = [...this.all(spaceId)].filter((rec) => rec.set.deletedAt === undefined && rec.held[deviceId]?.gone && wanted(rec.set) && !this.lost(rec));
    if (marks.length === 0) return null;
    this.tx(() => {
      for (const rec of marks) this.setCopy(rec, deviceId, undefined);
    });
    return () =>
      this.tx(() => {
        for (const { set, held } of marks) {
          const rec = this.get(spaceId, set.path);
          if (rec !== null && rec.held[deviceId] === undefined) this.setCopy(rec, deviceId, held[deviceId]);
        }
      });
  }

  /** A copy that waited to follow a move counts at its old path again, since another one is at the new path. */
  private stayBehind(rec: DataRecord, deviceId: DeviceId, at: TimestampMs): DataRecord {
    const { v, m = rec.set.manifestId, from } = rec.held[deviceId]!;
    const old = this.get(rec.set.spaceId, from!);
    if (old !== null && old.held[deviceId] === undefined) this.setCopy(old, deviceId, beside({ v, at }, m, old.set.manifestId));
    const { [deviceId]: _, ...held } = rec.held;
    return { ...rec, held };
  }

  /** The device has this version in place. Writes nothing when that is known. */
  private has(rec: DataRecord, deviceId: DeviceId, v: number, manifestId: Sha256, at: TimestampMs, came?: boolean): void {
    const had = rec.held[deviceId];
    const copy = beside({ v, at }, manifestId, rec.set.manifestId);
    const known = had !== undefined && isCopy(had) && had.v === v && had.m === copy.m && had.from === undefined;
    if (!known || rec.failed?.[deviceId] !== undefined) {
      this.setCopy(rec, deviceId, { ...copy, at: known ? had.at : at, ...((came ?? (had?.came && !had.gone)) && { came: true }) });
    }
    if (v !== rec.set.version) return;
    const held = this.heldOf(rec.set.spaceId, rec.set.path, deviceId);
    if (held !== null) this.forgetHeld(held);
  }

  /** The device has a version in place, and has not said that it is the one from before a move. */
  private hasNew(me: DataDevice, rec: DataRecord, v: number, manifestId: Sha256, came?: boolean): void {
    const at = this.host.now();
    const { spaceId, path } = rec.set;
    this.leaveMoved(me, spaceId, path, false);
    const now = this.get(spaceId, path)!;
    this.has(now.held[me.deviceId]?.from === undefined ? now : this.stayBehind(now, me.deviceId, at), me.deviceId, v, manifestId, at, came);
  }

  /** A transfer that began at `since` ended with this version in place. */
  placed(deviceId: DeviceId, { spaceId, path }: DataPlace, v: number, manifestId: Sha256, since: TimestampMs): void {
    const rec = this.get(spaceId, path);
    if (rec === null || v > rec.set.version) return; // the next `data.hold` says it
    const had = rec.held[deviceId];
    if (had?.gone ? had.v >= v && had.at >= since : had !== undefined && had.v > v) return; // it was changed or deleted there since
    const me = this.device(deviceId);
    this.tx(() => {
      if (!rec.alone) this.hasNew(me, rec, v, manifestId, true);
      else if (rec.set.manifestId === manifestId) {
        const { kind, size, files } = rec.set;
        this.put(me, { spaceId, op: "put", path, kind, base: v, manifestId, size, files }, this.host.now());
      }
    });
  }

  /** A transfer to the device failed. */
  failed(deviceId: DeviceId, { spaceId, path }: DataPlace, v: number, from: DeviceId, code: ErrorCode, left?: Bytes): void {
    const rec = this.get(spaceId, path);
    if (rec === null || rec.set.deletedAt !== undefined || rec.set.version !== v) return;
    const times = (rec.failed?.[deviceId]?.times ?? 0) + 1;
    const failed = { ...rec.failed, [deviceId]: { v, from, times, at: this.host.now(), code, ...(left !== undefined && { left }) } };
    this.tx(() => this.save({ ...rec, failed }));
  }

  /**
   * A computer asks for a start, and a program there has these databases open, and no other one of the project (`ours`). SQLite writes
   * into the file, so on a disk that keeps no copy of its own this version is whole nowhere any more. A file of a pack is no data set
   * here, and is left out.
   */
  opened(spaceId: SpaceId, by: DeviceId, paths: RelPath[], ours: (set: DataSet) => boolean): void {
    for (const { open, ...rec } of [...this.all(spaceId)]) {
      const is = paths.includes(rec.set.path) && rec.set.kind === "file" && rec.set.deletedAt === undefined;
      if (is ? open === undefined : open === by && ours(rec.set)) this.tx(() => this.save(is ? { ...rec, open: by } : rec));
    }
  }

  // -- what a device holds (data-moves.md §3.3) ---------------------------------------------------------

  /** `done`: nothing more of this device is to come. */
  hold(deviceId: DeviceId, body: unknown): { result: DataHoldResult; spaceId: SpaceId; first: boolean; done: boolean } {
    const me = this.device(deviceId);
    const { spaceId, count, digest, held: page, after, last } = takeHold(body);
    this.open(me, spaceId);
    const round = `${deviceId} ${spaceId}`;
    const mine = this.copiesOf(deviceId, spaceId);
    if (page === undefined) {
      this.rounds.set(round, { since: this.host.now(), unknown: new Map() });
      const same = mine.length === count && digestOf(mine) === digest && !mine.some((c) => this.isNewest(c.rec, deviceId));
      return { result: { more: !same }, spaceId, first: true, done: same };
    }
    const { since, unknown } = this.rounds.get(round) ?? { since: Infinity, unknown: new Map<RelPath, DataHeldVersion>() };
    const again = (h: DataHeldVersion): void => {
      unknown.set(h.path, h);
      paths.push(h.path);
    };
    const paths: RelPath[] = [];
    const end = last ? null : page.at(-1)!.path;
    const said = new Map(page.map((h) => [h.path, h]));
    this.tx(() => {
      for (const { path, version, manifestId, rec } of mine) {
        if ((after !== undefined && cmpCodePoints(path, after) <= 0) || (end !== null && cmpCodePoints(path, end) > 0)) continue;
        const newer = rec.held[deviceId]!.at >= since; // said, or placed, after the device made its list
        const h = said.get(path);
        const same = h?.version === version && h.manifestId === manifestId;
        if (newer || same) said.delete(path);
        else this.setCopy(this.get(spaceId, rec.set.path)!, deviceId, undefined);
        if (same && !newer && this.isNewest(rec, deviceId)) again(h);
      }
      for (const h of said.values()) if (!this.host.closed(spaceId, h.path) && !this.holds(me, spaceId, h)) again(h);
    });
    if (paths.length > 0) this.rounds.set(round, { since, unknown });
    return { result: { more: !last, ...(paths.length > 0 && { unknown: paths }) }, spaceId, first: false, done: last === true };
  }

  /** Takes the word of a page for one path. False: the device has to say it as a `put` (§3.3). */
  private holds(me: DataDevice, spaceId: SpaceId, { path, version, manifestId }: DataHeldVersion): boolean {
    const rec = this.get(spaceId, path);
    if (rec === null || version > rec.set.version || rec.alone || !this.picked(me, spaceId, path)) return false;
    const { set } = rec;
    const same = set.manifestId === manifestId;
    if (set.deletedAt !== undefined ? version === set.version : same && version < set.version) return false;
    if (version === set.version && !same) {
      // The number was given twice. With a higher one here, the device's put meets a conflict and not its own base.
      const goneIn = set.goneIn === version ? version + 1 : set.goneIn;
      const { failed: _, ...rest } = rec;
      this.save({ ...rest, set: { ...set, version: version + 1, goneIn } });
      return false;
    }
    this.hasNew(me, rec, version, manifestId);
    return !this.isNewest(this.get(spaceId, path)!, me.deviceId);
  }

  /** The copies of a device at the paths where it has them. One whose delete waits for the owner is on no disk. */
  private copiesOf(deviceId: DeviceId, spaceId: SpaceId): (DataHeldVersion & { rec: DataRecord })[] {
    const waits = new Set(this.heldBy(spaceId, deviceId).filter((h) => h.state === "pending" && h.change.op === "delete").map((h) => h.path));
    const mine: (DataHeldVersion & { rec: DataRecord })[] = [];
    for (const rec of this.all(spaceId)) {
      const copy = rec.held[deviceId];
      if (copy !== undefined && isCopy(copy) && !waits.has(rec.set.path) && ![rec.set.path, copy.from ?? rec.set.path].some((p) => this.host.closed(spaceId, p))) mine.push({ path: copy.from ?? rec.set.path, version: copy.v, manifestId: copy.m ?? rec.set.manifestId, rec });
    }
    return mine;
  }

  // -- many deletes at once (data-moves.md §4.3) ------------------------------------------------------------

  /** How many files the change takes away from other devices. */
  private lostBy(me: DataDevice, c: DataChange, rec: DataRecord | null): number {
    if (!me.laptop || rec === null || rec.set.deletedAt !== undefined || rec.set.version !== c.base || this.others(rec, me.deviceId) === 0) return 0;
    if (c.op === "delete") return rec.set.files;
    return c.op === "put" && c.manifestId !== rec.set.manifestId ? Math.max(0, rec.set.files - c.files) : 0;
  }

  /** The files that a device's changes took from others since then. */
  lossesOf(spaceId: SpaceId, deviceId: DeviceId, since: TimestampMs): number {
    return this.windowOf(spaceId, deviceId, since).reduce((n, [, files]) => n + files, 0);
  }

  private windowOf(spaceId: SpaceId, deviceId: DeviceId, since: TimestampMs): [TimestampMs, number][] {
    const row = this.host.db.one<{ data: string }>("SELECT data FROM data_lost WHERE space = ? AND device = ?", spaceId, deviceId);
    return (row === null ? [] : (JSON.parse(row.data) as [TimestampMs, number][])).filter(([t]) => t > since);
  }

  /** The files of the data sets of a workspace. */
  filesIn(spaceId: SpaceId): number {
    let files = 0;
    for (const { set } of this.all(spaceId)) if (set.deletedAt === undefined) files += set.files;
    return files;
  }

  /** The id under which changes of the device since then wait, if any do. */
  waiting(spaceId: SpaceId, deviceId: DeviceId, since: TimestampMs): string | null {
    return this.heldBy(spaceId, deviceId).find((h) => h.state === "pending" && h.at > since && this.stands(h))?.id ?? null;
  }

  /** The id under which the change waits, or null when it may be done: then it counts from now on. */
  private guard(me: DataDevice, change: DataChange, lost: number): string | null {
    const { spaceId, path } = change;
    const at = this.host.now();
    const since = at - DEFAULTS.massDeleteWindowMs;
    const window = this.windowOf(spaceId, me.deviceId, since);
    const ordinary = this.host.ordinaryDeletes(spaceId, me.deviceId, since);
    const before = ordinary.count + window.reduce((n, [, files]) => n + files, 0);
    const { massDeleteMinFiles, massDeletePercent } = this.limits();
    const hold = (id: string): string => {
      const tracked = this.host.ordinaryFiles(spaceId) + this.filesIn(spaceId);
      const threshold = Math.max(massDeleteMinFiles, Math.ceil((massDeletePercent / 100) * tracked));
      this.saveHeld({ id, spaceId, path, device: me.deviceId, change, state: "pending", at, before, lost, tracked, threshold });
      return id;
    };
    const waits = this.waiting(spaceId, me.deviceId, since) ?? ordinary.held; // one question for all of it (§4.3)
    if (waits !== null) return hold(waits);
    if (before + lost > massDeleteMinFiles && before + lost > Math.ceil((massDeletePercent / 100) * (this.host.ordinaryFiles(spaceId) + this.filesIn(spaceId)))) return hold(newId("cnf_", at));
    const second = at - (at % 1000); // at most 600 pairs in the window
    const now = window.at(-1);
    if (now?.[0] === second) now[1] += lost;
    else window.push([second, lost]);
    this.host.db.run("INSERT INTO data_lost (space, device, data) VALUES (?, ?, ?) ON CONFLICT (space, device) DO UPDATE SET data = excluded.data", spaceId, me.deviceId, JSON.stringify(window));
    return null;
  }

  private saveHeld(h: Held): void {
    const { id, spaceId, path, device, ...data } = h;
    this.host.db.run("INSERT INTO data_held (space, path, device, id, data) VALUES (?, ?, ?, ?, ?) ON CONFLICT (space, path, device) DO UPDATE SET id = excluded.id, data = excluded.data", spaceId, path, device, id, JSON.stringify(data));
  }
  private forgetHeld(h: Held): void {
    this.host.db.run("DELETE FROM data_held WHERE space = ? AND path = ? AND device = ?", h.spaceId, h.path, h.device);
  }
  private readHeld(where: string, ...args: string[]): Held[] {
    const rows = this.host.db.all<{ space: string; path: string; device: string; id: string; data: string }>(`SELECT * FROM data_held WHERE ${where}`, ...args);
    return rows.map(({ space, path, device, id, data }) => {
      const h: Held = { ...(JSON.parse(data) as Held), id, spaceId: space, path, device };
      return h.at + DEFAULTS.guardConfirmationTtlDays * DAY_MS > this.host.now() ? h : { ...h, state: "rejected" };
    });
  }
  private heldOf(spaceId: SpaceId, path: RelPath, device: DeviceId): Held | null {
    return this.readHeld("space = ? AND path = ? AND device = ?", spaceId, path, device)[0] ?? null;
  }
  private heldBy(spaceId: SpaceId, device: DeviceId): Held[] {
    return this.readHeld("space = ? AND device = ?", spaceId, device);
  }

  /**
   * What waits, one confirmation for each device and workspace, beside those of ordinary files. One of theirs under the same
   * id counts both kinds.
   */
  guards(ordinary: readonly GuardConfirmation[] = []): GuardConfirmation[] {
    const waits = Map.groupBy(this.readHeld("1").filter((h) => h.state === "pending" && this.stands(h)), (h) => h.id);
    const out: GuardConfirmation[] = [];
    for (const g of ordinary) {
      const all = waits.get(g.confirmationId);
      if (all === undefined) out.push(g);
      else if (g.state === "pending") {
        waits.delete(g.confirmationId);
        const samplePaths = [...this.guardOf(all, "pending").samplePaths, ...g.samplePaths].slice(0, SAMPLE_PATHS_MAX);
        out.push({ ...g, deleteCount: g.deleteCount + all.reduce((n, h) => n + h.lost, 0), samplePaths });
      }
    }
    return [...out, ...[...waits.values()].map((all) => this.guardOf(all, "pending"))].sort((a, b) => b.createdAt - a.createdAt);
  }

  /** Nothing overtook the change: its version is still the one it was said of. */
  private stands({ spaceId, path, change }: Held): boolean {
    const set = this.get(spaceId, path)?.set;
    return set !== undefined && set.deletedAt === undefined && set.version === change.base;
  }

  /** A folder that is kept on one computer takes no change (keep-here.md §5). */
  private mayChange(c: DataChange): void {
    for (const path of c.op === "move" ? [c.path, c.from] : [c.path]) this.host.mayTouch(c.spaceId, path);
  }

  mayConfirm(id: string): void {
    for (const h of this.pending(id)) this.mayChange(h.change);
  }

  confirmHeld(id: string): GuardConfirmation {
    const all = this.pending(id);
    const me = this.device(all[0]!.device);
    const good = all.filter((h) => this.stands(h));
    this.tx(() => {
      for (const h of all) this.forgetHeld(h);
      for (const h of good) this.apply(me, h.change);
    });
    return this.guardOf(all, good.length > 0 ? "confirmed" : "failed");
  }

  rejectHeld(id: string): GuardConfirmation {
    const all = this.pending(id);
    this.tx(() => {
      for (const h of all) this.saveHeld({ ...h, state: "rejected" });
    });
    return this.guardOf(all, "rejected");
  }

  private pending(id: string): Held[] {
    const all = this.readHeld("id = ?", id).filter((h) => h.state === "pending");
    if (all.length === 0) throw new FilesError("not_found", "nothing waits under this id");
    return all;
  }

  private guardOf(all: Held[], state: GuardConfirmation["state"]): GuardConfirmation {
    const h = all.reduce((first, x) => (x.at < first.at ? x : first));
    return {
      confirmationId: h.id,
      namespace: h.spaceId,
      principal: { kind: "device", id: h.device, name: this.device(h.device).name },
      reason: "server_threshold",
      deleteCount: h.before + all.reduce((n, x) => n + x.lost, 0),
      trackedCount: h.tracked,
      threshold: h.threshold,
      samplePaths: all.map((x) => x.path).sort(cmpCodePoints).slice(0, SAMPLE_PATHS_MAX),
      state,
      createdAt: h.at,
      expiresAt: h.at + DEFAULTS.guardConfirmationTtlDays * DAY_MS,
      resolvedSeq: null,
    };
  }

  // -- a file that changes hands (data-moves.md §4.5) ------------------------------------------------------

  /** The index entry at the path of this record says `data`, when there is one. */
  private isMarked(rec: DataRecord | null): boolean {
    return rec !== null && rec.set.kind === "file" && rec.set.entry === undefined;
  }

  /** There is one. A link or a folder is never marked. */
  private hasMarked(rec: DataRecord): boolean {
    return this.isMarked(rec) && this.host.entryAt(rec.set.spaceId, rec.set.path)?.kind === "file";
  }

  /** The version of the index entry at a path, a file, a folder or a link; null: there is none, or a marked one, which no device applies. */
  private ordinary(spaceId: SpaceId, path: RelPath): number | null {
    const rec = this.get(spaceId, path);
    return rec !== null && this.hasMarked(rec) ? null : (this.host.entryAt(spaceId, path)?.version ?? null);
  }

  marked(spaceId: SpaceId, paths: readonly RelPath[]): Set<RelPath> {
    return new Set(paths.filter((p) => this.isMarked(this.get(spaceId, p))));
  }

  /**
   * While the way for big files is asleep (data-moves.md §2.1): the name of a machine that has a newer version of this file than its
   * entry, when none of those that have it brings it by itself. `before` names a machine of which that is so.
   */
  onlyNewerOn(spaceId: SpaceId, path: RelPath, before: (id: DeviceId) => string | null): string | null {
    const rec = this.get(spaceId, path);
    if (rec === null || !this.isMarked(rec) || rec.set.deletedAt !== undefined) return null;
    const names = Object.entries(rec.held).filter(([, c]) => isCurrent(c)).map(([d]) => before(d));
    return names.includes(null) ? null : (names[0] ?? null);
  }

  endOf(spaceId: SpaceId, path: RelPath): { version: number; entry: number } | null {
    const set = this.get(spaceId, path)?.set;
    return set?.kind === "file" && set.deletedAt !== undefined && set.entry !== undefined ? { version: set.version, entry: set.entry } : null;
  }

  /** `by`: null is a page or WebDAV, which may write no big file. */
  refused(by: DeviceId | null, spaceId: SpaceId, puts: readonly DataPut[], tree: readonly DataTreeOp[] = []): RelPath[] {
    if (this.host.asleep || (by !== null && this.capable(by) === null) || this.space(spaceId).recs.size === 0) return [];
    const big = (path: RelPath): boolean => {
      const set = this.get(spaceId, path)?.set;
      return set?.kind === "file" && set.deletedAt === undefined;
    };
    const paths = puts.flatMap(({ path, fromData }) => {
      const rec = this.get(spaceId, path);
      if (big(path)) return by === null || fromData !== rec!.set.version ? [path] : [];
      // It was deleted since the device had that version, as a big file or as the ordinary one that it became.
      if (fromData !== undefined && rec?.set.kind === "file" && this.ordinary(spaceId, path) === null) return [path];
      for (let end = path.indexOf("/"); end >= 0; end = path.indexOf("/", end + 1)) if (big(path.slice(0, end))) return [path];
      return [];
    });
    if (by !== null || tree.length === 0) return paths;
    // The router has no byte that it could copy, and what is deleted for everyone is deleted on a device, which keeps it in its trash.
    const live = [...this.all(spaceId)].filter((rec) => rec.set.deletedAt === undefined);
    const above = new Set(live.flatMap(({ set: { path } }) => [path, ...[...path.matchAll(/\//g)].map((m) => path.slice(0, m.index))]));
    for (const t of tree) {
      const from = t.op === "delete" ? t.path : t.from;
      if (!above.has(from) && !(t.op !== "delete" && above.has(t.to))) continue;
      for (const rec of live) {
        const { path } = rec.set;
        const taken = t.op !== "delete" && isIn(path, t.to);
        if (taken || (t.op !== "move" && isIn(path, from) && this.hasMarked(rec))) paths.push(path);
      }
    }
    return paths;
  }

  /** In the transaction of a commit, while the index still has what was there before it. */
  committed(by: DeviceId | null, spaceId: SpaceId, changes: readonly DataCommitted[], tree: readonly DataTreeOp[] = []): void {
    if (this.space(spaceId).recs.size === 0) return;
    const me = by === null ? null : this.capable(by);
    this.tx(() => {
      const follow = new Set<RelPath>();
      if (by === null) {
        const entries = new Map(changes.map((c) => [c.path, c.entry]));
        for (const t of tree) if (t.op !== "delete") for (const path of this.carry(spaceId, t, entries)) follow.add(path);
      }
      for (const { path, entry, fromData } of changes) {
        const rec = this.get(spaceId, path);
        if (entry === null || rec === null || !this.isMarked(rec) || follow.has(path)) continue;
        const { set, held } = rec;
        if (this.host.asleep) {
          // This is the file from now on, unless another device has a newer one, which the entry goes on to name (§2.1).
          const there = this.there(spaceId);
          const newer = Object.entries(held).some(([d, c]) => d !== by && isCurrent(c) && there.has(d));
          if (newer && !(by !== null && held[by] && isCurrent(held[by]))) continue;
        } else {
          if (set.deletedAt === undefined && (me === null || fromData !== set.version)) continue;
          // A device that does not know big files writes on top of the entry that it has. Its version comes when its program is new.
          if (by !== null && me === null && this.hasMarked(rec)) continue;
        }
        const at = this.host.now();
        const ended: DataSet = { ...this.next(me, set, at), deletedAt: at, entry };
        this.save({ set: ended, held: {}, born: rec.born, ...(rec.to && { to: rec.to }) });
        const had = Object.entries(held).filter(([d, c]) => d !== by && isCopy(c)).map(([d]) => d);
        if (had.length > 0) this.ended.push({ set: ended, had });
      }
    });
  }

  /**
   * The page or a drive moves or copies a folder: its big files move along, and an entry that is marked stays marked, also one
   * whose big file is deleted. The new paths.
   */
  private carry(spaceId: SpaceId, { op, from, to }: Extract<DataTreeOp, { from: RelPath }>, entries: ReadonlyMap<RelPath, number | null>): RelPath[] {
    const at = this.host.now();
    const out: RelPath[] = [];
    for (const rec of [...this.all(spaceId)]) {
      const { set } = rec;
      const live = set.deletedAt === undefined;
      if (!isIn(set.path, from) || (live ? op === "copy" : !this.hasMarked(rec))) continue;
      const path = to + set.path.slice(from.length);
      const there = this.get(spaceId, path);
      const entry = entries.get(path) ?? null;
      if (live) this.move(null, rec, there, path, at, entry);
      else this.save({ set: { ...this.next(null, { ...set, path, version: Math.max(set.version, there?.set.version ?? this.space(spaceId).forgot) }, at), deletedAt: at }, held: {}, born: at, ...(entry !== null && { from: { entry, v: 0 } }), ...(there?.to && { to: there.to }) });
      out.push(path);
    }
    return out;
  }

  /** The current versions of which only this device has a copy. */
  onlyOn(deviceId: DeviceId): DataSet[] {
    const sets: DataSet[] = [];
    for (const spaceId of this.device(deviceId).spaces) {
      const there = this.there(spaceId);
      for (const { set, held } of this.all(spaceId)) {
        if (set.deletedAt !== undefined || !held[deviceId] || !isCurrent(held[deviceId])) continue;
        if (!Object.entries(held).some(([d, c]) => d !== deviceId && isCurrent(c) && there.has(d))) sets.push(set);
      }
    }
    return sets;
  }

  /** No device has a copy any more: the name of the last one that had it, when the owner removed that one. */
  lastOn(rec: DataRecord): string | null {
    if (rec.set.deletedAt !== undefined || this.others(rec, "") > 0) return null;
    const last = Object.entries(rec.held).filter(([, c]) => isCurrent(c)).sort(([, a], [, b]) => b.at - a.at);
    for (const [d] of last) {
      const name = this.host.removed(d);
      if (name !== null) return name;
    }
    return null;
  }

  /**
   * The owner takes a line off the list of which no device has a copy (data-moves.md §8). A small file from before it grew is an
   * ordinary one again, so no device deletes that one.
   */
  forget({ spaceId, path }: DataPlace): void {
    const recs = [...this.all(spaceId)].filter((r) => r.set.deletedAt === undefined && isIn(r.set.path, path));
    if (recs.length === 0) throw noSuch();
    for (const r of recs) this.host.mayTouch(spaceId, r.set.path);
    if (recs.some((r) => this.others(r, "") > 0)) throw new FilesError("conflict", "a device still has it");
    if (recs.some((r) => this.lastOn(r) === null)) throw noSuch();
    this.tx(() => {
      const at = this.host.now();
      for (const rec of recs) {
        const entry = rec.set.kind === "file" ? (this.host.entryAt(spaceId, rec.set.path)?.version ?? null) : null;
        const set: DataSet = { ...this.next(null, rec.set, at), deletedAt: at, ...(entry !== null && { entry }) };
        const waits = Object.fromEntries(Object.entries(rec.held).filter(([, c]) => c.v === 0));
        this.save({ set, held: entry === null ? waits : {}, born: rec.born, ...(rec.to && { to: rec.to }) });
        if (entry !== null) this.ended.push({ set, had: [...this.there(spaceId)] });
      }
    });
  }

  // -- what is there no more ------------------------------------------------------------------------------

  /** The device was removed. Its copies count no more, and their names stay: a file that was only there is still a line of the page. */
  forgetDevice(deviceId: DeviceId): void {
    for (const table of ["data_held", "data_lost"]) this.host.db.run(`DELETE FROM ${table} WHERE device = ?`, deviceId);
  }

  /** The workspace is no more. */
  forgetSpace(spaceId: SpaceId): void {
    const { db } = this.host;
    db.tx(() => {
      for (const table of ["data_page", "data_log", "data_held", "data_lost", "data_forgot"]) db.run(`DELETE FROM ${table} WHERE space = ?`, spaceId);
    });
    this.loaded.delete(spaceId);
  }

  // -- helpers -------------------------------------------------------------------------------------------

  /** The devices that have the workspace. A copy of any other one counts for nothing. */
  private there(spaceId: SpaceId): Set<DeviceId> {
    return new Set(this.host.devices().filter((d) => d.spaces.includes(spaceId)).map((d) => d.deviceId));
  }
  private others(rec: DataRecord, deviceId: DeviceId): number {
    const there = this.there(rec.set.spaceId);
    return Object.entries(rec.held).filter(([d, c]) => d !== deviceId && isCopy(c) && there.has(d)).length;
  }
  /** No device has the current bytes any more (§4.4). */
  private lost(rec: DataRecord): boolean {
    const there = this.there(rec.set.spaceId);
    return rec.set.deletedAt === undefined && !Object.entries(rec.held).some(([d, c]) => isCurrent(c) && there.has(d));
  }
  /** The device's copy is an older one, and there is none that is newer. */
  private isNewest(rec: DataRecord, deviceId: DeviceId): boolean {
    const copy = rec.held[deviceId];
    if (copy?.m === undefined || copy.from !== undefined || !this.lost(rec)) return false;
    const there = this.there(rec.set.spaceId);
    return !Object.entries(rec.held).some(([d, c]) => isCopy(c) && c.v > copy.v && there.has(d));
  }
  private device(deviceId: DeviceId): DataDevice {
    const me = this.host.devices().find((d) => d.deviceId === deviceId);
    if (me === undefined) throw new FilesError("not_found", "no such device");
    return me;
  }
  /** Null: it knows no big files, or it is gone and the owner said yes to its commit only now. */
  private capable(deviceId: DeviceId): DataDevice | null {
    return this.host.devices().find((d) => d.deviceId === deviceId && d.capable) ?? null;
  }
  /** A server makes files only in the projects that the owner picked it for, and in what lies in their folders, and changes what came to it (§5.1). */
  private picked(me: DataDevice, spaceId: SpaceId, path: RelPath): boolean {
    if (me.laptop || this.get(spaceId, path)?.held[me.deviceId]?.came) return true;
    const projects = this.host.projects(spaceId);
    return projects.some((p) => p.on.some((o) => o.deviceId === me.deviceId) && (p.root === "" ? projectRoot(projects, { spaceId, path }) === "" : path.startsWith(`${p.root}/`)));
  }
  /** A device speaks only of the workspaces that it has. */
  private open(me: DataDevice, spaceId: SpaceId): void {
    if (!me.spaces.includes(spaceId)) throw noSuch();
  }
}

/** The path is this folder's or file's own, or below it. */
const isIn = (path: RelPath, top: RelPath): boolean => path === top || path.startsWith(`${top}/`);
/** The device has bytes of it, of this version or an older one. */
const isCopy = (c: Copy): boolean => c.v > 0 && c.gone === undefined;
/** The device has the bytes of the current version, perhaps at an older path or under an older number. */
export const isCurrent = (c: Copy): boolean => isCopy(c) && c.m === undefined;

/** The copy, whose bytes are `was` when it says nothing, in a record with the bytes `now`. */
function beside({ m, ...copy }: Copy, was: Sha256, now: Sha256): Copy {
  const bytes = m ?? was;
  return copy.v === 0 || bytes === now ? copy : { ...copy, m: bytes };
}

/** Records as lists, each short enough for a row. */
function textsOf(recs: DataRecord[]): string[] {
  const lists: string[][] = [[]];
  let chars = 0;
  for (const rec of recs) {
    const text = JSON.stringify(rec);
    if (chars > 0 && chars + text.length > DEFAULTS.dataPageMaxChars) {
      lists.push([]);
      chars = 0;
    }
    lists.at(-1)!.push(text);
    chars += text.length + 1;
  }
  return lists.map((l) => `[${l.join(",")}]`);
}

/** The record with these holders, and without a failure of the device: something new is known of it. */
function without(rec: DataRecord, deviceId: DeviceId, held: DataRecord["held"]): DataRecord {
  const { failed: { [deviceId]: _, ...failed } = {}, ...rest } = rec;
  return { ...rest, held, ...(Object.keys(failed).length > 0 && { failed }) };
}

const manifestOf = (c: DataChange): string | undefined => ("manifestId" in c ? c.manifestId : undefined);

/** `DataHold.digest`. The text goes into the hash in one piece: of 50,000 copies it is seven megabytes. */
function digestOf(copies: DataHeldVersion[]): string {
  return sha256HexSync(dataHoldText(copies.sort((a, b) => cmpCodePoints(a.path, b.path))));
}
