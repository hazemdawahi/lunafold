// The transfers of big files (data-moves.md §3.4, §3.5, §5): what the planner starts is told, the machine first; what the
// receiver says is followed; and one that nobody runs is ended. The secret of a transfer is in the two messages that tell it
// and nowhere else. No path and no message is logged here.
import {
  DEFAULTS,
  ID_PREFIXES,
  type Bytes,
  type DataKind,
  type DataMoved,
  type DataReport,
  type DataTogether,
  type DataTransferId,
  type DataTransferOrder,
  type DeviceId,
  type ErrorCode,
  type RelPath,
  type RelPathOrRoot,
  type Sha256,
  type SpaceId,
  type TimestampMs,
} from "../../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { newId } from "../../lib/ids.ts";
import type { LinesInput } from "../data-lines.ts";
import { keyOf, type DataDevice, type DataHost, type DataPlace, type Plan, type PlanFailed, type PlanInput, type PlanLeft, type PlanLimits, type PlanPace, type PlanStart, type PlanTransfer, type PlanWait } from "../data-seams.ts";
import { takeMoved, takeReport } from "./checks.ts";
import { isCurrent, type DataRecords, type Failure } from "./records.ts";

/** A row of `data_move`. */
interface Row extends DataPlace {
  kind: DataKind;
  version: number;
  manifestId: Sha256;
  size: Bytes;
  from: DeviceId;
  to: DeviceId;
  began: TimestampMs;
  background: boolean;
  asked?: true;
  /** Between two computers, through the router's tunnel (§5.8). */
  relay?: true;
  together?: DataTogether["id"];
  /** The results folder, or of a small result the project, whose pace it takes, until it is whole. */
  pace?: RelPathOrRoot;
  state?: PlanTransfer["state"];
  /** That the receiver said came over the line, and what was still to come. */
  bytes: Bytes;
  left?: Bytes;
  /** What of it left a server in which month. Absent: a laptop gives. */
  out?: Record<string, Bytes>;
  /** The receiver's last word, or when it came back. */
  at: TimestampMs;
}
/** What had come of it at a time. */
interface Word {
  at: TimestampMs;
  bytes: Bytes;
}
/** A transfer, with what only the memory has. */
interface Move extends Row {
  id: DataTransferId;
  /** Both sides know it. */
  told: boolean;
  /** As its row has it. Absent: it has no row, since it has not run for long. */
  saved?: Word;
  /** Those that took it: a report of theirs that lacks it says that it ended. */
  took: Set<DeviceId>;
  away: boolean;
  /** What was still to come when the last one of this version was cut. What is missing of that came without a word. */
  before?: Bytes;
  came: Word[];
}
/** What somebody asked for, a data set or a folder: the owner, or the device for itself. */
interface Wish extends DataPlace {
  device: DeviceId;
  owner: boolean;
  at: TimestampMs;
}
/** The bytes that left a server in a month, by the transfers that have ended. */
interface Sum {
  device: DeviceId;
  month: string;
  bytes: Bytes;
  /** As its row has them. */
  saved: Bytes;
}
/** A device's last report. `room`: something waits for room there, so a plan depends on its disks. */
type Said = DataReport & { room?: true };
/** What the tables have. They are read once, since each plan needs all of it. */
interface Known {
  moves: Map<DataTransferId, Move>;
  reports: Map<DeviceId, DataReport>;
  /** The reports as their rows have them. */
  rows: Map<DeviceId, Said>;
  wishes: Map<string, Wish>;
  paces: Map<string, PlanPace>;
  sums: Map<string, Sum>;
}

/** What a receiver refuses by its own rules: only another version can change that. */
const REFUSED: readonly ErrorCode[] = ["forbidden", "invalid_request", "invalid_path", "never_synced_path", "protected_path"];
/** What is in its way there now: another spelling of a name, or a link in place of a folder. Its owner can change that, so it is tried again. */
const IN_THE_WAY: readonly ErrorCode[] = ["case_conflict", "parent_not_dir"];
const monthOf = (at: TimestampMs): string => new Date(at).toISOString().slice(0, 7);
const hex = (bytes: Uint8Array): string => Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");

export class DataTransfers {
  private known: Known | null = null;
  /** In memory alone, as all below: when a device connected, or had another path or network. A failure from before is tried again. */
  private readonly fresh = new Map<DeviceId, TimestampMs>();
  /** The last ones that ended: their last word still counts when it comes late. */
  private readonly ended = new Map<DataTransferId, Move>();
  /** What was still to come when a transfer was cut. */
  private readonly cut = new Map<string, PlanLeft>();
  private saving = false;
  /** What the last plan said of the rest; null: there was none yet. */
  waits: PlanWait[] | null = null;
  private next: TimestampMs | null = null;
  /** The day's rows are spent until then, and nothing new starts. */
  private spentUntil = 0;
  /** Hears that a transfer through the tunnel is over, whose sockets nobody needs any more (tunnel.ts). */
  relayEnded: (to: DeviceId, from: DeviceId) => void = () => {};

  constructor(
    private readonly host: Pick<DataHost, "closed" | "db" | "now" | "devices" | "projects" | "starts" | "pausedUntil" | "ask" | "tell" | "checkReserve">,
    private readonly records: DataRecords,
    private readonly plan: Plan,
    /** The devices answered, or did not: a fact changed while nobody called. */
    private readonly answered: (spaceId: SpaceId) => void,
    private readonly limits: PlanLimits = DEFAULTS,
  ) {}

  private get state(): Known {
    if (this.known !== null) return this.known;
    const { db } = this.host;
    const known: Known = { moves: new Map(), reports: new Map(), rows: new Map(), wishes: new Map(), paces: new Map(), sums: new Map() };
    for (const { id, data } of db.all<{ id: string; data: string }>("SELECT id, data FROM data_move")) {
      const row = JSON.parse(data) as Row;
      const saved: Word = { at: row.at, bytes: row.bytes };
      // Its last word can be younger than its row, which is written again when it is `dataStandstillMs` old. Taken for as old
      // as it can be, it ends also when the router slept all the time, and wakes up anew at each alarm.
      const at = Math.min(this.host.now(), Math.max(row.at + DEFAULTS.dataStandstillMs, this.host.devices().find((d) => d.deviceId === row.to)?.since ?? 0));
      known.moves.set(id, { ...row, id, told: true, took: new Set(row.state === "whole" || row.state === "later" ? [row.to] : [row.from, row.to]), at, away: false, saved, came: [saved] });
    }
    for (const r of db.all<{ device: string; data: string }>("SELECT device, data FROM data_device")) known.rows.set(r.device, JSON.parse(r.data) as Said);
    known.reports = new Map(known.rows);
    for (const { space: spaceId, path, device, owner, at } of db.all<{ space: string; path: string; device: string; owner: number; at: number }>("SELECT * FROM data_want")) {
      const w = { spaceId, path, device, owner: owner === 1, at };
      known.wishes.set(wishKey(w), w);
    }
    for (const { space: spaceId, path, device: to, kind, at } of db.all<{ space: string; path: string; device: string; kind: PlanPace["kind"]; at: number }>("SELECT * FROM data_pace")) known.paces.set(paceKey({ spaceId, path, to, kind }), { spaceId, path, to, kind, at });
    for (const s of db.all<{ device: string; month: string; bytes: number }>("SELECT * FROM data_out")) known.sums.set(`${s.device} ${s.month}`, { ...s, saved: s.bytes });
    return (this.known = known);
  }

  /** Saves the transfers that ran for a while and the sums of the month. The timer keeps the router awake until then. */
  private saveSoon(): void {
    if (this.saving) return;
    this.saving = true;
    setTimeout(() => {
      this.saving = false;
      this.host.db.note(() => {
        const long = this.host.now() - DEFAULTS.dataSaveAfterMs;
        const young = [...this.state.moves.values()].filter((m) => m.told && m.saved === undefined);
        for (const m of young) if (m.began <= long) this.save(m);
        for (const sum of this.state.sums.values()) {
          if (sum.bytes === sum.saved) continue;
          this.saveSum(sum, sum.bytes);
          sum.saved = sum.bytes;
        }
        if (young.some((m) => m.saved === undefined)) this.saveSoon();
      });
    }, DEFAULTS.dataSaveAfterMs);
  }

  private save(m: Move): void {
    const { id, told: _t, saved: _s, took: _k, away: _w, before: _b, came: _c, ...row } = m;
    this.host.db.run("INSERT INTO data_move (id, data) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data", id, JSON.stringify(row satisfies Row));
    m.saved = { at: m.at, bytes: m.bytes };
  }

  private saveSum({ device, month }: Sum, bytes: Bytes): void {
    this.host.db.run("INSERT INTO data_out (device, month, bytes) VALUES (?, ?, ?) ON CONFLICT (device, month) DO UPDATE SET bytes = excluded.bytes", device, month, bytes);
  }

  private sumOf(device: DeviceId, month: string): Sum {
    const { sums } = this.state;
    const key = `${device} ${month}`;
    let sum = sums.get(key);
    if (sum === undefined) sums.set(key, (sum = { device, month, bytes: 0, saved: 0 }));
    return sum;
  }

  // -- starting -----------------------------------------------------------------------------------------

  private start(s: PlanStart): void {
    const device = (id: DeviceId) => this.host.devices().find((d) => d.deviceId === id);
    const from = device(s.from);
    const to = device(s.to);
    if (from === undefined || to === undefined || (from.laptop === to.laptop && !s.relay)) return; // the planner starts none without a path
    const { set, background, asked, relay, together, pace } = s;
    const { spaceId, path, kind, version, manifestId, size } = set;
    const at = this.host.now();
    const cut = this.cut.get(cutKey({ spaceId, path, version, to: s.to })) ?? this.records.get(spaceId, path)?.failed?.[s.to];
    const m: Move = {
      ...{ spaceId, path, kind, version, manifestId, size, from: s.from, to: s.to, began: at, background, bytes: 0 },
      ...(asked && { asked }),
      ...(relay && { relay }),
      ...(together && { together: together.id }),
      ...(pace !== undefined && { pace }),
      ...(!from.laptop && { out: {} }),
      ...{ id: newId(ID_PREFIXES.dataTransfer), told: false, took: new Set<DeviceId>(), at, away: false, came: [] },
      ...(cut?.left !== undefined && { before: cut.left }),
    };
    this.state.moves.set(m.id, m);
    const secret = hex(crypto.getRandomValues(new Uint8Array(32)));
    void this.tell(m, { transfer: { transferId: m.id, set, from: s.from, to: s.to, secret }, background, ...(asked && { asked }), ...(relay && { relay }), ...(together && { together }) }, from.laptop && !relay ? [s.to, s.from] : [s.from, s.to]);
  }

  /** The transfer of two computers that uses the router's tunnel now, whichever of the two asks. */
  relay(a: DeviceId, b: DeviceId): { from: DeviceId; to: DeviceId } | null {
    for (const m of this.state.moves.values()) {
      if (m.relay && comes(m) && ((m.from === a && m.to === b) || (m.from === b && m.to === a))) return { from: m.from, to: m.to };
    }
    return null;
  }

  /** The machine first, or the computer that gives: the other side calls it, and one that knows nothing would refuse. */
  private async tell(m: Move, order: DataTransferOrder, sides: DeviceId[]): Promise<void> {
    const ended = () => this.state.moves.get(m.id) !== m;
    try {
      for (const device of sides) {
        const result = await this.host.ask(device, { type: "data.transfer", ...order }, DEFAULTS.dataAnswerMs);
        if (ended()) return;
        m.took.add(device);
        if (device === m.to && result["whole"] === true) {
          this.count(m, { bytes: 0, left: 0 });
          this.whole(m);
          if (m.took.has(m.from)) this.cancel(m, [m.from]);
          break;
        }
      }
      m.told = true;
      m.at = this.host.now();
      this.saveSoon();
    } catch (err) {
      if (ended()) return;
      this.spent(err);
      this.over(m, { failed: err instanceof FilesError ? err.code : "internal" }, [m.from, m.to]);
    }
    this.answered(m.spaceId);
  }

  private spent(err: unknown): boolean {
    if (!(err instanceof FilesError) || err.code !== "platform_quota_exceeded") return false;
    this.spentUntil = Number(err.details?.["resetAt"] ?? 0);
    return true;
  }

  /** The day has rows for something new. */
  private hasRows(): boolean {
    if (this.host.now() < this.spentUntil) return false;
    try {
      this.host.checkReserve();
      return true;
    } catch (err) {
      if (!this.spent(err)) throw err;
      return false;
    }
  }

  // -- ending -------------------------------------------------------------------------------------------

  /** The transfer is no more, with all that it leaves in the tables at once. Throws when they take nothing. */
  private end(m: Move, how: { placed?: true; failed?: ErrorCode }): void {
    const sums = m.saved === undefined ? [] : Object.entries(m.out ?? {}).map(([month, bytes]) => ({ sum: this.sumOf(m.from, month), bytes }));
    this.records.tx(() => {
      if (how.placed) this.records.placed(m.to, m, m.version, m.manifestId, m.began);
      if (how.placed) this.paced(m);
      // A cut of the tunnel after some bytes is no failure: nobody else comes back to it (§5.8), so it goes on at once.
      const cut = m.relay && how.failed === "unavailable" && m.bytes > 0;
      if (how.failed !== undefined && !cut) this.records.failed(m.to, m, m.version, m.from, how.failed, m.left);
      if (m.saved !== undefined) this.host.db.run("DELETE FROM data_move WHERE id = ?", m.id);
      for (const { sum, bytes } of sums) this.saveSum(sum, sum.bytes + bytes);
    });
    for (const { sum, bytes } of sums) sum.saved = sum.bytes + bytes;
    this.ends(m);
    if (how.placed) this.cut.delete(cutKey(m));
  }

  /** Of a transfer that is no more, what the memory has. */
  private ends(m: Move): void {
    const { version, to, left, spaceId, path } = m;
    if (left !== undefined) this.cut.set(cutKey(m), { spaceId, path, version, to, left });
    this.state.moves.delete(m.id);
    this.ended.set(m.id, m);
    if (this.ended.size > DEFAULTS.dataEndedMax) this.ended.delete(this.ended.keys().next().value!);
    for (const [month, bytes] of Object.entries(m.out ?? {})) this.add(m.from, month, bytes);
    // The next one of the two can have begun already, when this one was whole and waited for its place.
    if (m.relay && ![...this.state.moves.values()].some((o) => o.relay && comes(o) && o.to === m.to && o.from === m.from)) this.relayEnded(m.to, m.from);
  }

  private add(device: DeviceId, month: string, bytes: Bytes): void {
    const sum = this.sumOf(device, month);
    sum.bytes += bytes;
    if (sum.bytes !== sum.saved) this.saveSoon();
  }

  /** `end` for what the router itself found: on a day without rows it holds in memory. `tell`: who has to stop. */
  private over(m: Move, how: { failed?: ErrorCode }, tell: DeviceId[]): void {
    if (!this.host.db.note(() => this.end(m, how))) this.ends(m);
    this.cancel(m, tell);
  }

  private cancel({ id }: { id: DataTransferId }, devices: DeviceId[]): void {
    for (const d of devices) this.host.tell(d, { type: "data.cancel", id: newId("r"), transferId: id });
  }

  // -- what the devices say -------------------------------------------------------------------------------

  /** `data.moved`: the workspace that it is about, and whether a plan can be another one now. */
  moved(deviceId: DeviceId, body: unknown): { spaceId: SpaceId; plan: boolean } | null {
    const said = takeMoved(body);
    const { state } = said;
    const m = this.state.moves.get(said.transferId);
    if (m === undefined || (deviceId !== m.from && deviceId !== m.to)) {
      if (state === "moving") this.cancel({ id: said.transferId }, [deviceId]);
      const late = this.ended.get(said.transferId);
      if (late === undefined && state === "placed") throw new FilesError("not_found", "no such transfer: say what is here");
      if (late === undefined || deviceId !== late.to) return null;
      this.count(late, said);
      if (state !== "placed") return null;
      this.records.placed(late.to, late, late.version, late.manifestId, late.began);
      return { spaceId: late.spaceId, plan: true };
    }
    if (deviceId !== m.to && state !== "failed") throw new FilesError("invalid_request", "only the receiver says this");
    const first = m.left === undefined;
    if (deviceId === m.to) {
      m.at = this.host.now();
      this.count(m, said);
    }
    const place = { spaceId: m.spaceId, plan: state !== "moving" };
    if (state === "placed") {
      this.end(m, { placed: true });
      // Its folder is placed as one, and the same word comes for each of the others.
      if (m.together !== undefined) for (const o of this.state.moves.values()) if (o.to === m.to && o.together === m.together && (o.state ?? "moving") !== "moving") delete o.together;
    } else if (state === "failed") {
      this.end(m, { failed: said.code });
      this.cancel(m, [deviceId === m.to ? m.from : m.to]);
    } else if (state === "moving") {
      m.state ??= "moving";
      const { at, bytes, saved } = m;
      if (at - (m.came.at(-1)?.at ?? at) > 2 * DEFAULTS.dataStandstillMs) m.came = []; // it slept
      m.came = [...m.came.slice(Math.max(0, m.came.findLastIndex((c) => c.at <= at - DEFAULTS.dataSpeedWindowMs))), { at, bytes }];
      // Its row is never old: a router that slept between two words has the speed from there, and knows what came without a word.
      if (saved !== undefined && (first || bytes - saved.bytes >= DEFAULTS.dataOutSaveBytes || at - saved.at >= DEFAULTS.dataStandstillMs)) this.host.db.note(() => this.save(m));
    } else if (m.state !== state) {
      if (state === "whole") this.whole(m);
      else m.state = "later";
      if (m.saved !== undefined) this.host.db.note(() => this.save(m));
    }
    return place;
  }

  /**
   * What came over the line since the receiver's last word, and what came unsaid before it started anew. Both sums only grow,
   * so a word that comes twice counts once.
   */
  private count(m: Move, { bytes, left }: Pick<DataMoved, "bytes" | "left">): void {
    const had = m.bytes;
    m.bytes = Math.max(had, bytes);
    m.left = left;
    const unsaid = Math.max(0, (m.before ?? 0) - left - m.bytes);
    if (unsaid > 0) m.before = left + m.bytes;
    const more = m.bytes - had + unsaid;
    if (m.out === undefined || more === 0) return;
    const month = monthOf(this.host.now());
    if (this.state.moves.has(m.id)) m.out = { ...m.out, [month]: (m.out[month] ?? 0) + more };
    else this.add(m.from, month, more);
  }

  private whole(m: Move): void {
    m.state = "whole";
    m.left = 0;
    this.paced(m);
  }

  private paced(m: Move): void {
    if (m.pace === undefined) return;
    const { spaceId, pace: path, to, size } = m;
    const small = size < this.limits.dataMinBytes;
    const kind = small ? "small" : m.kind;
    const now = this.host.now();
    // A small one takes its part of the day's share: the more there were, the longer it takes until the share is whole again.
    const had = small ? Math.max(now, this.state.paces.get(paceKey({ spaceId, path, to, kind }))?.at ?? 0) : now;
    const at = small ? had + Math.ceil((size / this.limits.dataResultsDayBytes) * this.limits.dataResendMinMs) : now;
    this.host.db.run("INSERT INTO data_pace (space, path, device, kind, at) VALUES (?, ?, ?, ?, ?) ON CONFLICT (space, path, device, kind) DO UPDATE SET at = excluded.at", spaceId, path, to, kind, at);
    const pace: PlanPace = { spaceId, path, to, kind, at };
    this.state.paces.set(paceKey(pace), pace);
    delete m.pace;
  }

  /** `data.report`: true when something else than the room of the disks changed. */
  report(deviceId: DeviceId, body: unknown): boolean {
    const said = takeReport(body);
    const me = this.host.devices().find((d) => d.deviceId === deviceId);
    if (me === undefined) throw new FilesError("not_found", "no such device");
    const mine = (id: SpaceId) => me.spaces.includes(id);
    const report: DataReport = {
      ...said,
      disks: said.disks.map((d) => ({ ...d, spaceIds: d.spaceIds.filter(mine) })).filter((d) => d.spaceIds.length > 0),
      reach: me.laptop ? said.reach : [],
      noReach: me.laptop ? said.noReach : undefined,
      busy: said.busy.filter((p) => mine(p.spaceId)),
      ...(said.paused && { paused: said.paused.filter(mine).sort() }),
    };
    const { moves, reports, rows } = this.state;
    const old = reports.get(deviceId);
    reports.set(deviceId, report);
    if (old === undefined || !same([old.reach, old.costly, old.paused], [report.reach, report.costly, report.paused])) this.fresh.set(deviceId, this.host.now());

    const names = new Set(report.transfers);
    let ended = false;
    for (const m of [...moves.values()]) {
      // A sender is done before the receiver says that it has all.
      const runs = deviceId === m.to || (deviceId === m.from && m.state !== "whole" && m.state !== "later");
      if (!runs || !m.took.has(deviceId) || names.has(m.id)) continue;
      this.over(m, {}, m.state === "whole" || m.state === "later" ? [] : [deviceId === m.to ? m.from : m.to]);
      ended = true;
    }
    for (const id of names) {
      if (moves.has(id)) continue;
      this.cancel({ id }, [deviceId]);
      ended = true; // the router forgot it, and with it what it was for
    }

    const row = rows.get(deviceId);
    if (row === undefined || !same(facts(row), facts(report)) || roomChanged(row, report)) {
      this.saveReport(deviceId, { ...report, ...(row?.room && { room: true }) });
    }
    return ended || old === undefined || !same(facts(old), facts(report));
  }

  private saveReport(deviceId: DeviceId, said: Said): void {
    this.host.db.note(() => {
      this.host.db.run("INSERT INTO data_device (device, data) VALUES (?, ?) ON CONFLICT (device) DO UPDATE SET data = excluded.data", deviceId, JSON.stringify({ ...said, transfers: [] }));
      this.state.rows.set(deviceId, said);
    });
  }

  /** Something waits for room there. It is in the device's row, so a router that starts anew needs no plan to know it. */
  needsRoom(deviceId: DeviceId): boolean {
    return this.state.rows.get(deviceId)?.room === true;
  }

  /** The servers that a computer of this workspace has a key for. */
  ways(spaceId: SpaceId): DeviceId[] {
    const devices = this.host.devices();
    const named = new Set(devices.flatMap((d) => (d.laptop && d.spaces.includes(spaceId) ? (this.state.reports.get(d.deviceId)?.reach.map((r) => r.deviceId) ?? []) : [])));
    return devices.filter((d) => !d.laptop && named.has(d.deviceId)).map((d) => d.deviceId);
  }

  /** There is a straight path between the two: one is a computer whose last report names the other. */
  way(a: DeviceId, b: DeviceId): boolean {
    const { reports } = this.state;
    const names = (x: DeviceId, y: DeviceId) => reports.get(x)?.reach.some((r) => r.deviceId === y) === true;
    return names(a, b) || names(b, a);
  }

  /** The device connected: what failed before is tried again (data-moves.md §5.4). */
  connected(deviceId: DeviceId): void {
    this.fresh.set(deviceId, this.host.now());
  }

  /** Ends what a receiver that is there says nothing of any more. The answer is the workspaces of these. */
  private endSilent(): Set<SpaceId> {
    const ended = new Set<SpaceId>();
    const at = this.host.now();
    const online = new Set(this.host.devices().filter((d) => d.online).map((d) => d.deviceId));
    for (const m of [...this.state.moves.values()]) {
      if (!online.has(m.to)) {
        if (m.saved !== undefined && m.saved.bytes !== m.bytes) this.host.db.note(() => this.save(m));
        m.away = true;
      } else if (m.away) {
        m.away = false;
        m.at = at;
      } else if (silent(m) && at - m.at >= DEFAULTS.dataStandstillMs) {
        this.over(m, { failed: "unavailable" }, [m.from, m.to]);
        ended.add(m.spaceId);
      }
    }
    return ended;
  }

  /** The device was removed, or the workspace: its transfers end, and what is kept of it goes. */
  forget(gone: { deviceId: DeviceId } | { spaceId: SpaceId }): void {
    const { moves, reports, rows, wishes, paces, sums } = this.state;
    const [deviceId, spaceId] = "deviceId" in gone ? [gone.deviceId, undefined] : [undefined, gone.spaceId];
    for (const m of [...moves.values()]) {
      if (m.spaceId === spaceId || m.from === deviceId || m.to === deviceId) this.over(m, {}, [m.from, m.to].filter((d) => d !== deviceId));
    }
    for (const [key, w] of wishes) if (w.spaceId === spaceId || w.device === deviceId) wishes.delete(key);
    for (const [key, p] of paces) if (p.spaceId === spaceId || p.to === deviceId) paces.delete(key);
    for (const [key, c] of this.cut) if (c.spaceId === spaceId || c.to === deviceId) this.cut.delete(key);
    const { db } = this.host;
    for (const table of ["data_want", "data_pace"]) db.run(`DELETE FROM ${table} WHERE ${deviceId === undefined ? "space" : "device"} = ?`, deviceId ?? spaceId!);
    if (deviceId === undefined) return;
    reports.delete(deviceId);
    rows.delete(deviceId);
    for (const [key, sum] of sums) if (sum.device === deviceId) sums.delete(key);
    for (const table of ["data_device", "data_out"]) db.run(`DELETE FROM ${table} WHERE device = ?`, deviceId);
  }

  // -- the plan -------------------------------------------------------------------------------------------

  /** Somebody asked for it: until the device has what was there then (data-moves.md §8). */
  bring({ spaceId, path }: DataPlace, device: DeviceId, owner: boolean): void {
    const w: Wish = { spaceId, path, device, owner, at: this.host.now() };
    this.host.db.run("INSERT INTO data_want (space, path, device, owner, at) VALUES (?, ?, ?, ?, ?) ON CONFLICT (space, path, device, owner) DO UPDATE SET at = excluded.at", spaceId, path, device, Number(owner), w.at);
    this.state.wishes.set(wishKey(w), w);
  }

  /** Plans, ends and starts. The answer is the workspaces in which something began or ended. */
  run(): Set<SpaceId> {
    const touched = this.endSilent();
    const { moves, rows } = this.state;
    const facts = this.facts();
    const out = this.plan(facts);
    for (const id of out.end) {
      const m = moves.get(id);
      if (m === undefined) continue;
      touched.add(m.spaceId);
      this.over(m, {}, [m.from, m.to]);
    }
    this.waits = out.waits;
    this.next = out.next;
    const rowsLeft = out.start.length > 0 && this.hasRows();
    for (const s of out.start) {
      const { spaceId, path } = s.set;
      if (rowsLeft) {
        touched.add(spaceId);
        this.start(s);
      } else this.waits.push({ spaceId, path, to: s.to, device: s.from }); // its turn comes with the next day
    }
    for (const [deviceId, { room, ...said }] of rows) {
      const waits = this.waits.some((w) => w.to === deviceId && w.why === "no_room");
      if (waits !== (room === true)) this.saveReport(deviceId, { ...said, ...(waits && { room: true }) });
    }
    return touched;
  }

  /** When something has to be looked at again, though nothing happens. */
  wakeAt(): TimestampMs | null {
    const times = [...this.state.moves.values()].filter((m) => !m.away && silent(m)).map((m) => m.at + DEFAULTS.dataStandstillMs);
    if (this.next !== null) times.push(this.next);
    if (this.spentUntil > this.host.now()) times.push(this.spentUntil);
    return times.length === 0 ? null : Math.min(...times);
  }

  /** All that a plan and the page are made of; of one workspace for the page. */
  facts(only?: SpaceId): PlanInput & Pick<LinesInput, "came" | "wasOn"> {
    const { db } = this.host;
    const now = this.host.now();
    const { moves, reports, wishes, paces } = this.state;
    const pausedUntil = this.host.pausedUntil();
    const devices = this.host.devices().filter((d) => d.capable);
    const byId = new Map(devices.map((d) => [d.deviceId, d]));
    const spaces = only === undefined ? [...new Set(devices.flatMap((d) => d.spaces))] : [only];
    const left = new Map<string, PlanLeft>(); // the last one that is said of a version counts
    const leaves = (l: PlanLeft) => left.set(cutKey(l), l);

    const made = new Map<string, TimestampMs>();
    const wasOn = new Map<RelPath, string>();
    const input: ReturnType<DataTransfers["facts"]> = {
      now,
      devices: devices.map((d) => ({ ...d, ...(reports.has(d.deviceId) && { report: reports.get(d.deviceId)! }), sent: d.laptop ? 0 : this.sent(d.deviceId, now) })),
      projects: spaces.flatMap((s) => this.host.projects(s)),
      starts: spaces.flatMap((s) => this.host.starts(s)),
      ...(pausedUntil !== null && { pausedUntil }),
      sets: [],
      made,
      copies: [],
      asks: [],
      transfers: [],
      failed: [],
      paces: [...paces.values()],
      limits: this.limits,
      left: [],
      came: [],
      wasOn,
    };
    for (const spaceId of spaces) {
      const here = [...wishes.values()].filter((w) => w.spaceId === spaceId && byId.has(w.device));
      const open = new Set<Wish>();
      for (const rec of this.records.all(spaceId)) {
        const { set, held } = rec;
        const { path, version } = set;
        if (set.deletedAt !== undefined || this.host.closed(spaceId, path)) continue;
        input.sets.push(set);
        if (rec.made !== undefined) made.set(keyOf(set), rec.made);
        const last = only === undefined ? null : this.records.lastOn(rec);
        if (last !== null) wasOn.set(path, last);
        for (const [deviceId, c] of Object.entries(held)) {
          if (!byId.has(deviceId)) continue;
          const moved = c.from !== undefined && c.m === undefined;
          const same = isCurrent(c) && !moved; // perhaps under an older number
          input.copies.push({ spaceId, path, deviceId, version: same ? version : c.v, came: c.came === true, ...(c.gone && { gone: true }), ...(moved && { moves: true }) });
        }
        const asked = new Map<DeviceId, TimestampMs>(); // by the owner
        for (const w of here) {
          const copy = held[w.device];
          if ((path !== w.path && !path.startsWith(`${w.path}/`)) || rec.born > w.at) continue;
          if (copy !== undefined && copy.v > 0 && (copy.at > w.at || isCurrent(copy))) continue;
          open.add(w);
          input.asks.push({ spaceId, path, to: w.device, ...(w.owner && { owner: true }) });
          if (w.owner) asked.set(w.device, Math.max(w.at, asked.get(w.device) ?? 0));
        }
        for (const [to, f] of Object.entries(rec.failed ?? {})) {
          if (!byId.has(to)) continue;
          if (f.left !== undefined) leaves({ spaceId, path, version, to, left: f.left });
          const failed = this.failure(set, to, f, asked.get(to) ?? 0);
          if (failed !== null) input.failed.push(failed);
        }
      }
      for (const w of here) {
        if (open.has(w) || this.host.closed(spaceId, w.path)) continue;
        wishes.delete(wishKey(w));
        db.note(() => db.run("DELETE FROM data_want WHERE space = ? AND path = ? AND device = ? AND owner = ?", spaceId, w.path, w.device, Number(w.owner)));
      }
    }
    for (const [key, c] of this.cut) {
      if (this.records.get(c.spaceId, c.path)?.set.version !== c.version) this.cut.delete(key);
      else if (only === undefined || c.spaceId === only) leaves(c);
    }
    for (const m of moves.values()) {
      if (only !== undefined && m.spaceId !== only) continue;
      const { id: transferId, spaceId, path, version, from, to, background, asked, together, state } = m;
      input.transfers.push({ transferId, spaceId, path, version, from, to, background, ...(asked && { asked }), ...(together !== undefined && { together }), ...(state !== undefined && { state }) });
      if (m.left !== undefined) leaves({ spaceId, path, version, to, left: m.left });
      input.came.push(...m.came.map((c) => ({ transferId, ...c })));
    }
    input.left.push(...left.values());
    return input;
  }

  /** The failure as the plan has it; null when it does not count any more (data-moves.md §5.4). */
  private failure(set: DataPlace & { version: number }, to: DeviceId, f: Failure, askedAt: TimestampMs): PlanFailed | null {
    const row = { spaceId: set.spaceId, path: set.path, version: set.version, to };
    if (REFUSED.includes(f.code)) return { ...row, why: "refused" };
    if (Math.max(askedAt, this.fresh.get(f.from) ?? 0, this.fresh.get(to) ?? 0) > f.at) return null;
    const againAt = f.at + Math.min(DEFAULTS.dataRetryMs * 2 ** (f.times - 1), DEFAULTS.dataRetryMaxMs);
    return { ...row, againAt, ...(f.code === "insufficient_storage" && { why: "no_room" }), ...(IN_THE_WAY.includes(f.code) && { why: "refused" }) };
  }

  /** Bytes that left a server in this month, also those of transfers that run. */
  sent(deviceId: DeviceId, at: TimestampMs): Bytes {
    const month = monthOf(at);
    let bytes = this.state.sums.get(`${deviceId} ${month}`)?.bytes ?? 0;
    for (const m of this.state.moves.values()) if (m.from === deviceId) bytes += m.out?.[month] ?? 0;
    return bytes;
  }
}

const wishKey = (w: Omit<Wish, "at">): string => `${w.spaceId}\n${w.path}\n${w.device}\n${w.owner}`;
const paceKey = (p: Omit<PlanPace, "at">): string => `${p.spaceId}\n${p.path}\n${p.to}\n${p.kind}`;
const cutKey = (l: Omit<PlanLeft, "left">): string => `${l.spaceId}\n${l.path}\n${l.to}\n${l.version}`;

/** Its bytes are not all there yet. */
const comes = (m: Move): boolean => m.state === undefined || m.state === "moving";
/** The receiver has to say something again and again. */
const silent = (m: Move): boolean => m.told && comes(m);

const same = (a: unknown, b: unknown): boolean => JSON.stringify(a) === JSON.stringify(b);
const facts = ({ reach, busy, costly, paused = [], noReach }: DataReport): unknown[] => [reach, busy, costly, paused, noReach];
/**
 * The room changed so much that a router which starts anew should know. Not each time: a transfer of 40 GB says it a thousand
 * times, and each is a row. A receiver looks at its own disk anyway.
 */
function roomChanged(a: DataReport, b: DataReport): boolean {
  const room = (r: DataReport) => r.disks.map((d) => Math.max(0, d.free - d.promised - d.reserve));
  const [x, y] = [room(a), room(b)];
  return !same(a.disks.map((d) => [d.spaceIds, d.total]), b.disks.map((d) => [d.spaceIds, d.total])) || x.some((n, i) => Math.abs(n - y[i]!) > Math.max(n / 4, DEFAULTS.dataBatchBytes));
}
