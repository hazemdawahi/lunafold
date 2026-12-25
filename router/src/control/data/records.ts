// Who has which version of a big file: the table of data.md §4.2 and what it leaves open, what a device says it holds, and many
// deletes that wait for the owner (data-moves.md §3.2, §3.3, §4). The stand-in in Go is contract/fakes.DataHub, and both run the
// same stories. Not switched on. No path is logged here.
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
  dataHoldText,
} from "../../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { DAY_MS } from "../../lib/clock.ts";
import { newId } from "../../lib/ids.ts";
import { sha256HexSync } from "../../lib/sha256.ts";
import type { DataDevice, DataHost, DataPlace } from "../data-seams.ts";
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
  /** Where data sets went that were moved away from here, the last ones: a copy that has not followed is still here. */
  to?: RelPath[];
  failed?: Record<DeviceId, Failure>;
  /** It is deleted only because no other device was known to have a copy: one that turns up brings it back (§4.4). */
  alone?: true;
}
/** The records of a workspace. */
interface Space {
  recs: Map<RelPath, DataRecord>;
  /** The number of the last row of its log, and of the last one that its pages have. */
  last: number;
  paged: number;
}

interface Held {
  id: string;
  spaceId: SpaceId;
  path: RelPath;
  device: DeviceId;
  change: DataChange;
  state: "pending" | "rejected";
  at: TimestampMs;
  count: number;
  tracked: number;
  threshold: number;
}

/** The numbers of state.md §9, which the owner can set. */
export type LossLimits = Record<"massDeleteMinFiles" | "massDeletePercent", number>;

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
  /** What the open transaction replaced, in order. */
  private undo: (DataPlace & { old: DataRecord | undefined })[] = [];
  private depth = 0;

  constructor(
    private readonly host: Pick<DataHost, "db" | "now" | "devices" | "ordinaryFiles" | "checkReserve">,
    private readonly limits: () => LossLimits = () => DEFAULTS,
  ) {}

  // -- reading --------------------------------------------------------------------------------------

  private space(spaceId: SpaceId): Space {
    let space = this.loaded.get(spaceId);
    if (space !== undefined) return space;
    const { db } = this.host;
    space = { recs: new Map(), last: 0, paged: 0 };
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
    if (copy === undefined || !isCopy(copy)) return null;
    const deleted = rec.set.deletedAt !== undefined;
    if (copy.from === undefined) return deleted ? { set: rec.set } : null;
    if (!deleted && copy.m === undefined) return { set: rec.set, from: copy.from };
    const old = this.get(rec.set.spaceId, copy.from); // the bytes are no use at the new path
    return old?.set.deletedAt === undefined ? null : { set: old.set };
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
  private forgetDeleted(spaceId: SpaceId, { recs }: Space): void {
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
    for (const [i, { set }] of deleted.entries()) if ((i >= DEFAULTS.dataDeletedMax || set.deletedAt! < since) && !waits.has(set.path)) recs.delete(set.path);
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
    if (lost > 0) {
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
      if (current && (to === null || to.set.deletedAt !== undefined) && (me.laptop || rec.set.origin === deviceId)) return this.move(me, rec, to, c.path, at);
      this.leave(me, rec, c.base, true, at);
      return this.put(me, { ...c, op: "put", base: 0 }, at);
    }
    const all = current && me.laptop;
    if (c.op === "delete" && live && (all || this.others(rec, deviceId) === 0)) {
      const { [deviceId]: _, ...held } = rec.held;
      const set = { ...this.next(me, rec.set, at), deletedAt: at };
      if (!me.laptop) held[deviceId] = { v: set.version, at, gone: true };
      this.save({ set, held, born: rec.born, ...(rec.to && { to: rec.to }), ...(!all && { alone: true }) });
      return { set };
    }
    this.leave(me, rec, c.base, c.op === "delete", at);
    return { set: rec.set };
  }

  private put(me: DataDevice, c: Extract<DataChange, { op: "put" }>, at: TimestampMs): DataAnswer {
    const { deviceId } = me;
    const { spaceId, path, kind, manifestId, size, files, base } = c;
    this.leaveMoved(me, spaceId, path, false);
    const now = this.get(spaceId, path);
    const had = now?.held[deviceId];
    const follows = had?.m === undefined && now?.set.version === base && now.set.manifestId === manifestId;
    // One that did not follow a move says another file at the new path.
    const rec = now !== null && had?.from !== undefined && !follows ? this.stayBehind(now, deviceId, at) : now;
    const live = rec !== null && rec.set.deletedAt === undefined;
    const version = rec?.set.version ?? 0;
    // The router gave this number, and its storage went back since: what the device has is newer (§4.4).
    const back = base > version;
    if (back && base > DEFAULTS.dataVersionMax) throw invalid("base", "number");
    const again = this.rounds.get(`${deviceId} ${spaceId}`)?.unknown.get(path);
    const kept = back && again?.version === base && again.manifestId === manifestId;
    if (live && rec.set.manifestId === manifestId && !back) {
      this.has(rec, deviceId, version, manifestId, at);
      return { set: rec.set };
    }
    if (live && version !== base && !back && !this.lost(rec)) {
      const own = rec.held[deviceId];
      if (own === undefined || own.gone) this.setCopy(rec, deviceId, { v: 0, at });
      else if (rec !== now) this.save(rec);
      return { set: rec.set, error: { code: "conflict", message: "the data set has another version by now" } };
    }
    // What was there before and is said again is no change, so it does not go to those that deleted it.
    const old = rec !== null && ((had !== undefined && isCopy(had) && (had.m ?? rec.set.manifestId) === manifestId) || (rec.alone === true && base > 0 && rec.set.manifestId === manifestId));
    const before: DataSet = {
      ...(live ? rec.set : { spaceId, path, origin: deviceId, home: deviceId, changedAt: at, goneIn: 1, ...(c.conflictOf && { conflictOf: c.conflictOf }) }),
      ...{ kind, manifestId, size, files, version: kept ? base - 1 : Math.max(version, base) },
    };
    const set = this.next(me, before, at);
    const held: DataRecord["held"] = {};
    for (const [d, copy] of Object.entries(rec?.held ?? {})) {
      if (!copy.gone) held[d] = beside(copy, rec!.set.manifestId, manifestId);
      else if (old) held[d] = { ...copy, v: set.version };
    }
    held[deviceId] = { v: set.version, at };
    this.save({ set, held, born: live ? rec.born : at, ...(rec?.to && { to: rec.to }) });
    return { set };
  }

  /** A new version at the new path. The others have its bytes at the old one. */
  private move(me: DataDevice, rec: DataRecord, there: DataRecord | null, path: RelPath, at: TimestampMs): DataAnswer {
    const { conflictOf: _, ...old } = rec.set; // with a name of its own it is a file like any other (§4.4)
    const set = this.next(me, { ...old, path, version: Math.max(old.version, there?.set.version ?? 0) }, at);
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
    held[me.deviceId] = { v: set.version, at };
    this.save({ set, held, born: rec.born, ...(there?.to && { to: there.to }) });
    const to = [...(rec.to ?? []).filter((p) => p !== path), path].slice(-DEFAULTS.dataMovedToMax);
    this.save({ set: { ...this.next(me, old, at), deletedAt: at }, held: {}, born: rec.born, to });
    return { set };
  }

  /** The record with the next version, which `me` makes. */
  private next(me: DataDevice, set: DataSet, at: TimestampMs): DataSet {
    const version = set.version + 1;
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
      for (const h of said.values()) if (!this.holds(me, spaceId, h)) again(h);
    });
    if (paths.length > 0) this.rounds.set(round, { since, unknown });
    return { result: { more: !last, ...(paths.length > 0 && { unknown: paths }) }, spaceId, first: false, done: last === true };
  }

  /** Takes the word of a page for one path. False: the device has to say it as a `put` (§3.3). */
  private holds(me: DataDevice, spaceId: SpaceId, { path, version, manifestId }: DataHeldVersion): boolean {
    const rec = this.get(spaceId, path);
    if (rec === null || version > rec.set.version || rec.alone) return false;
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
      if (copy !== undefined && isCopy(copy) && !waits.has(rec.set.path)) mine.push({ path: copy.from ?? rec.set.path, version: copy.v, manifestId: copy.m ?? rec.set.manifestId, rec });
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

  /** The id under which the change waits, or null when it may be done: then it counts from now on. */
  private guard(me: DataDevice, change: DataChange, lost: number): string | null {
    const { spaceId, path } = change;
    const { db } = this.host;
    const at = this.host.now();
    const row = db.one<{ data: string }>("SELECT data FROM data_lost WHERE space = ? AND device = ?", spaceId, me.deviceId);
    const window = (row === null ? [] : (JSON.parse(row.data) as [TimestampMs, number][])).filter(([t]) => t > at - DEFAULTS.massDeleteWindowMs);
    const count = window.reduce((n, [, files]) => n + files, lost);
    const { massDeleteMinFiles, massDeletePercent } = this.limits();
    if (count > massDeleteMinFiles) {
      let tracked = this.host.ordinaryFiles(spaceId);
      for (const { set } of this.all(spaceId)) if (set.deletedAt === undefined) tracked += set.files;
      const threshold = Math.max(massDeleteMinFiles, Math.ceil((massDeletePercent / 100) * tracked));
      if (count > threshold) {
        const held: Held = { id: newId("cnf_", at), spaceId, path, device: me.deviceId, change, state: "pending", at, count, tracked, threshold };
        this.saveHeld(held);
        return held.id;
      }
    }
    const second = at - (at % 1000); // at most 600 pairs in the window
    const now = window.at(-1);
    if (now?.[0] === second) now[1] += lost;
    else window.push([second, lost]);
    db.run("INSERT INTO data_lost (space, device, data) VALUES (?, ?, ?) ON CONFLICT (space, device) DO UPDATE SET data = excluded.data", spaceId, me.deviceId, JSON.stringify(window));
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

  guards(): GuardConfirmation[] {
    const waits = this.readHeld("1").filter((h) => h.state === "pending" && this.stands(h));
    return waits.sort((a, b) => b.at - a.at).map((h) => this.guardOf(h, "pending"));
  }

  /** Nothing overtook the change: its version is still the one it was said of. */
  private stands({ spaceId, path, change }: Held): boolean {
    const set = this.get(spaceId, path)?.set;
    return set !== undefined && set.deletedAt === undefined && set.version === change.base;
  }

  confirmHeld(id: string): GuardConfirmation {
    const h = this.pending(id);
    const me = this.device(h.device);
    const good = this.stands(h);
    this.tx(() => {
      this.forgetHeld(h);
      if (good) this.apply(me, h.change);
    });
    return this.guardOf(h, good ? "confirmed" : "failed");
  }

  rejectHeld(id: string): GuardConfirmation {
    const h = this.pending(id);
    this.saveHeld({ ...h, state: "rejected" });
    return this.guardOf(h, "rejected");
  }

  private pending(id: string): Held {
    const [h] = this.readHeld("id = ?", id);
    if (h === undefined || h.state !== "pending") throw new FilesError("not_found", "nothing waits under this id");
    return h;
  }

  private guardOf(h: Held, state: GuardConfirmation["state"]): GuardConfirmation {
    return {
      confirmationId: h.id,
      namespace: h.spaceId,
      principal: { kind: "device", id: h.device, name: this.device(h.device).name },
      reason: "server_threshold",
      deleteCount: h.count,
      trackedCount: h.tracked,
      threshold: h.threshold,
      samplePaths: [h.path],
      state,
      createdAt: h.at,
      expiresAt: h.at + DEFAULTS.guardConfirmationTtlDays * DAY_MS,
      resolvedSeq: null,
    };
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
      for (const table of ["data_page", "data_log", "data_held", "data_lost"]) db.run(`DELETE FROM ${table} WHERE space = ?`, spaceId);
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
  /** A device speaks only of the workspaces that it has. */
  private open(me: DataDevice, spaceId: SpaceId): void {
    if (!me.spaces.includes(spaceId)) throw noSuch();
  }
}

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
