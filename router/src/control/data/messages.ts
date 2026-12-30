// What the rest of the router calls for big files (DataDesk): the messages of the devices, the two routes of the page, and the
// plan after each fact that changed (data-moves.md §3, §7, §8). host.ts connects it with the rest.
import {
  DEFAULTS,
  dataFolderIn,
  type Bytes,
  type DataBringRequest,
  type DataComing,
  type DataHoldResult,
  type DataLine,
  type DataMissing,
  type DataNews,
  type DataOnly,
  type DataOnlyFile,
  type DataSaid,
  type DataSet,
  type DataView,
  type DataWhy,
  type DeviceId,
  type GuardConfirmation,
  type RelPath,
  type RelPathOrRoot,
  type SpaceId,
} from "../../../../contracts/ts/src/index.ts";
import { FilesError, validatePath } from "../../../../contracts/ts/src/files-service.ts";
import { newId } from "../../lib/ids.ts";
import { isRecord, utf8Bytes } from "../../lib/json.ts";
import { WHY, dataLines } from "../data-lines.ts";
import { plan as planner } from "../data-plan.ts";
import { keyOf, projectRoot, type DataCommitted, type DataDesk, type DataHost, type DataPlace, type DataPut, type DataStart, type DataTreeOp, type Plan, type PlanLimits } from "../data-seams.ts";
import { cmpCodePoints } from "../files/tree.ts";
import { bodyOf, invalid, isDevice, reply, route, str, type Req, type Route } from "../http.ts";
import { takeBring, takeForget } from "./checks.ts";
import { DataRecords, type DataRecord, type LossLimits } from "./records.ts";
import { DataTransfers } from "./transfers.ts";

/** Whoever waits for one of these stops waiting (jobs.md §13.4), so none of them is said from a plan that is not the last word. */
export const ENDS: readonly (DataWhy | undefined)[] = ["refused", "no_path", "no_room", "month_limit"];
/** What waits longest first. What moves, or waits for its turn, comes behind all of them. */
const LONGEST: readonly (DataWhy | undefined)[] = [...ENDS, "asleep", "costly", "in_use", "day", "paced", undefined];

interface DeskOptions {
  plan?: Plan;
  limits?: PlanLimits;
  losses?: () => LossLimits;
  /** A device asks what is missing for a start in a project (§5.5); true when it did not wait there so far. */
  asks?: (deviceId: DeviceId, spaceId: SpaceId, root: RelPathOrRoot) => boolean;
  /** What the router passes on between computers in a day, on a free plan (§5.8). Absent: there is no such limit. */
  dayBytes?: Bytes;
}

export class Desk implements DataDesk {
  readonly records: DataRecords;
  readonly transfers: DataTransfers;
  /** The time that the host was last asked for, until it came. */
  private armed: number | null = null;
  /** The workspaces of which something changed since the last plan. */
  private due = new Set<SpaceId>();
  /** A fact changed since the last plan. */
  private stale = true;
  /** When a page last heard of a workspace, and whether it has to hear again. */
  private readonly told = new Map<SpaceId, { at: number; again: boolean }>();

  constructor(
    private readonly host: DataHost,
    private readonly options: DeskOptions = {},
  ) {
    this.records = new DataRecords(host, options.losses, (deviceId, rec) => this.alone(deviceId, rec));
    this.transfers = new DataTransfers(host, this.records, options.plan ?? planner, (spaceId) => this.replan([spaceId]), options.limits);
  }

  get asleep(): boolean {
    return this.host.asleep === true;
  }

  say(deviceId: DeviceId, body: unknown): DataSaid {
    const answers = this.records.say(deviceId, body);
    this.news(deviceId);
    return { answers };
  }

  /** No other device that has the file or wants it has a straight path to this one. A device that sleeps has its last one. */
  private alone(deviceId: DeviceId, { set, held }: DataRecord): boolean {
    const projects = this.host.projects(set.spaceId);
    const root = projectRoot(projects, set);
    const uses = projects.find((p) => p.root === root)?.on ?? [];
    const devices = this.host.devices();
    // Two computers have the way through the hub that a start gives them, in its direction (data-moves.md §5.8).
    const rows = devices.some((d) => d.deviceId === deviceId && d.laptop) ? this.host.starts(set.spaceId).filter((r) => r.root === root) : [];
    const result = dataFolderIn(root, set)?.is !== "inputs";
    const relayed = (to: DeviceId): boolean => rows.some((r) => r.device === to || (result && r.device === deviceId && r.by === to));
    return !devices.some(
      (d) => d.deviceId !== deviceId && d.capable && d.spaces.includes(set.spaceId) && (d.laptop || (held[d.deviceId] && !held[d.deviceId]!.gone) || uses.some((u) => u.deviceId === d.deviceId)) && (this.transfers.way(deviceId, d.deviceId) || (d.laptop && relayed(d.deviceId))),
    );
  }

  hold(deviceId: DeviceId, body: unknown): DataHoldResult {
    const { result, spaceId, first, done } = this.records.hold(deviceId, body);
    if (first) this.transfers.connected(deviceId);
    if (done) {
      this.tellNews(deviceId, this.records.all(spaceId));
      this.replan([spaceId]); // not after each page: what the device has is known at the last one
    }
    return result;
  }

  report(deviceId: DeviceId, body: unknown): void {
    // A job that writes changes the room every half minute: that alone makes a plan only where something waits for room.
    if (this.transfers.report(deviceId, body)) this.replan(this.host.devices().find((d) => d.deviceId === deviceId)?.spaces ?? []);
    else if (this.transfers.needsRoom(deviceId)) this.replan([]);
  }

  moved(deviceId: DeviceId, body: unknown): void {
    const about = this.transfers.moved(deviceId, body);
    if (about === null) return;
    if (about.plan) this.replan([about.spaceId], isRecord(body) && body["state"] === "placed");
    else {
      this.show([about.spaceId], DEFAULTS.dataProgressMs, false); // the next word comes soon, and the router sleeps until then
      this.arm();
    }
  }

  changed(): void {
    this.replan(this.host.devices().flatMap((d) => d.spaces));
  }

  opened(spaceId: SpaceId): void {
    for (const d of this.host.devices()) if (d.capable && d.online && d.spaces.includes(spaceId)) this.tellNews(d.deviceId, this.records.all(spaceId));
  }

  tick(): void {
    this.armed = null;
    this.plan();
  }

  forgetDevice(deviceId: DeviceId): void {
    this.transfers.forget({ deviceId });
    this.records.forgetDevice(deviceId);
    this.changed();
  }

  forgetSpace(spaceId: SpaceId): void {
    this.transfers.forget({ spaceId });
    this.records.forgetSpace(spaceId);
  }

  // -- files that change hands (§4.5) ------------------------------------------------------------------------

  marked(spaceId: SpaceId, paths: readonly RelPath[]): ReadonlySet<RelPath> {
    return this.records.marked(spaceId, paths);
  }

  ended(spaceId: SpaceId, path: RelPath): { version: number; entry: number } | null {
    return this.records.endOf(spaceId, path);
  }

  refused(by: DeviceId | null, spaceId: SpaceId, puts: readonly DataPut[], tree?: readonly DataTreeOp[]): RelPath[] {
    return this.records.refused(by, spaceId, puts, tree);
  }

  committed(by: DeviceId | null, spaceId: SpaceId, changes: readonly DataCommitted[], tree?: readonly DataTreeOp[]): void {
    this.records.committed(by, spaceId, changes, tree);
  }

  handedBack(): void {
    const ended = this.records.takeEnded();
    if (ended.length > 0) for (const d of this.host.devices()) this.tell(d.deviceId, ended.filter((e) => e.had.includes(d.deviceId)).map(({ set }) => ({ set })));
    this.news(null);
  }

  undone(): void {
    this.records.reread();
  }

  onlyOn(deviceId: DeviceId): DataSet[] {
    return this.records.onlyOn(deviceId);
  }

  // -- many deletes at once (§4.3) ---------------------------------------------------------------------------

  losses(spaceId: SpaceId, deviceId: DeviceId, since: number): { count: number; held: string | null; files: number } {
    const { records } = this;
    return { count: records.lossesOf(spaceId, deviceId, since), held: records.waiting(spaceId, deviceId, since), files: records.filesIn(spaceId) };
  }

  guards(ordinary: readonly GuardConfirmation[]): GuardConfirmation[] {
    return this.records.guards(ordinary);
  }

  waits(confirmationId: string): boolean {
    return this.records.guards().some((g) => g.confirmationId === confirmationId);
  }

  mayConfirm(confirmationId: string): void {
    this.records.mayConfirm(confirmationId);
  }

  resolve(confirmationId: string, confirmed: boolean): GuardConfirmation {
    const guard = confirmed ? this.records.confirmHeld(confirmationId) : this.records.rejectHeld(confirmationId);
    this.news(guard.principal.id);
    return guard;
  }

  // -- the page ---------------------------------------------------------------------------------------------

  view(spaceId: SpaceId): DataView {
    return { ...this.lines(spaceId, () => true, DEFAULTS.dataViewMax), ways: this.transfers.ways(spaceId) };
  }

  only(deviceId: DeviceId): DataOnly {
    if (!this.host.devices().some((d) => d.deviceId === deviceId)) throw new FilesError("not_found", "no such device");
    if (this.stale) this.plan(); // what it said a moment ago is on its way by the answer, or has its reason
    const all = this.records.onlyOn(deviceId).sort((a, b) => b.size - a.size || cmpCodePoints(a.path, b.path));
    const names = new Set(all.slice(0, DEFAULTS.dataViewMax).map(keyOf));
    const moves = Map.groupBy([...new Set(all.map((s) => s.spaceId))].flatMap((id) => this.transfers.facts(id).transfers).filter((t) => names.has(keyOf(t)) && t.state !== "later"), keyOf);
    const waits = Map.groupBy((this.transfers.waits ?? []).filter((w) => names.has(keyOf(w))), keyOf);
    const online = new Set(this.host.devices().filter((d) => d.online).map((d) => d.deviceId));
    const files = all.slice(0, DEFAULTS.dataViewMax).map((s): DataOnlyFile => {
      const { spaceId, path, size } = s;
      const [rows = [], reasons = []] = [moves.get(keyOf(s)), waits.get(keyOf(s))];
      const off = rows.map((t) => (online.has(t.to) ? (t.state === "whole" || online.has(t.from) ? undefined : t.from) : t.to));
      if (off.includes(undefined) || reasons.some((w) => w.why === undefined)) return { spaceId, path, size, coming: true };
      if (off.length > 0) return { spaceId, path, size, why: "asleep", device: off[0]! };
      const [first] = reasons.sort((a, b) => WHY.indexOf(a.why!) - WHY.indexOf(b.why!));
      return { spaceId, path, size, ...(first && { why: first.why, ...(first.device && { device: first.device }) }) };
    });
    let room = DEFAULTS.wsMessageMaxBytes / 2; // a thousand long paths are more than one message has
    const fit = files.filter((f) => (room -= utf8Bytes(JSON.stringify(f))) > 0);
    return { files: fit, ...(all.length > fit.length && { more: true }) };
  }

  forget(at: DataPlace): void {
    this.records.forget(at);
    this.handedBack();
  }

  private lines(spaceId: SpaceId, which: (set: DataSet) => boolean, max?: number): DataView {
    if (this.transfers.waits === null) this.plan();
    const facts = this.transfers.facts(spaceId);
    return dataLines({ ...facts, spaceId, sets: facts.sets.filter(which), waits: this.transfers.waits ?? [] }, max);
  }

  bring(by: DeviceId | null, request: DataBringRequest): DataLine {
    const { spaceId, path, deviceId } = request;
    const to = this.host.devices().find((d) => d.deviceId === deviceId);
    if (by !== null && by !== deviceId) throw new FilesError("forbidden", "a machine asks for itself only");
    const nothing = () => new FilesError("not_found", "there is no such file for this device");
    if (to === undefined || !to.spaces.includes(spaceId)) throw nothing();
    const projects = this.host.projects(spaceId);
    /** A machine gets by it only what is of its own projects (§5.1). */
    const mine = (at: DataPlace) => by === null || projects.some((p) => p.root === projectRoot(projects, at) && p.on.some((o) => o.deviceId === by));
    const wanted = (s: DataSet) => (s.path === path || s.path.startsWith(`${path}/`)) && !this.host.closed(spaceId, s.path) && mine(s);
    const sets = [...this.records.all(spaceId)].map((r) => r.set).filter((s) => s.deletedAt === undefined && wanted(s));
    if (sets.length === 0) {
      if (!mine(request)) throw new FilesError("forbidden", "this machine does not have the project");
      throw nothing();
    }
    if (!to.capable) throw new FilesError("not_supported", "this device needs a newer version of Lunafold for this");
    if (by === null && !to.laptop) {
      for (const root of new Set(sets.map((s) => projectRoot(projects, s) || folderOf(s, path)))) if (root !== "") this.host.pick(deviceId, spaceId, root);
    }
    this.transfers.bring(request, deviceId, by === null);
    this.due.add(spaceId);
    this.plan(); // the answer has what comes of it
    return oneLine(path, this.lines(spaceId, wanted, Infinity).lines);
  }

  // -- for a start on another device (§8.1) ----------------------------------------------------------------------

  /** What the device lacks of the project of `cwd`; with `on`, what that one made there since its start. */
  missing(deviceId: DeviceId, about: { spaceId: SpaceId; cwd: RelPathOrRoot; on?: DeviceId }): DataMissing {
    // What became an ordinary file is counted no more, and came with a commit up to this one.
    return { ...this.lacking(deviceId, about), seq: this.host.head(about.spaceId) };
  }

  private lacking(deviceId: DeviceId, { spaceId, cwd, on }: { spaceId: SpaceId; cwd: RelPathOrRoot; on?: DeviceId }): DataMissing {
    const device = (id: DeviceId) => this.host.devices().find((d) => d.deviceId === id && d.spaces.includes(spaceId));
    const me = device(deviceId);
    if (me === undefined) throw new FilesError("not_found", "this device does not have the workspace");
    // An earlier program asks this before each command. While that way is asleep nothing comes by it, so nobody waits for anything.
    if (this.host.asleep) {
      if (on === undefined || on === deviceId) return { files: 0, bytes: 0 };
      throw bigFilesAsleep();
    }
    if (!me.capable) throw new FilesError("not_supported", "this device needs a newer version of Lunafold for this");
    const root = projectRoot(this.host.projects(spaceId), { spaceId, path: `${cwd}/.` });
    if (on === undefined) {
      if (this.options.asks?.(deviceId, spaceId, root)) this.plan(); // its room and its turn are other ones from now on
      return this.lacks(spaceId, root, deviceId);
    }
    const rows = this.host.starts(spaceId).filter((r) => r.root === root && r.device === on);
    if (rows.length === 0) throw new FilesError("not_found", "no start of this project is known there");
    if (on !== deviceId) {
      const row = rows.find((r) => r.by === deviceId) ?? rows.reduce((a, b) => (b.since < a.since ? b : a));
      return this.lacks(spaceId, root, deviceId, row);
    }
    // One that knows no big files gets none, so nothing waits for it.
    const all = rows.filter((r) => device(r.by)?.capable).map((r) => this.lacks(spaceId, root, r.by, r));
    return all.reduce((a, b) => (b.bytes > a.bytes || (b.bytes === a.bytes && b.files > a.files) ? b : a), { files: 0, bytes: 0 });
  }

  private lacks(spaceId: SpaceId, root: RelPathOrRoot, to: DeviceId, start?: DataStart): DataMissing {
    if (this.transfers.waits === null) this.plan();
    const said = this.count(spaceId, root, to, start);
    if ((!ENDS.includes(said.why) && said.elsewhere === undefined) || !this.due.has(spaceId)) return said;
    this.plan();
    return this.count(spaceId, root, to, start);
  }

  /** From the records as they are now. Only why something waits, and what it comes from, are the last plan's. */
  private count(spaceId: SpaceId, root: RelPathOrRoot, to: DeviceId, start?: DataStart): DataMissing {
    const facts = this.transfers.facts(spaceId);
    const mine = <T extends DataPlace & { to: DeviceId }>(list: T[]) => new Map(list.filter((x) => x.to === to && x.spaceId === spaceId).map((x) => [x.path, x]));
    const [waits, moving] = [mine(this.transfers.waits ?? []), mine(facts.transfers)];
    const left = new Map(facts.left.filter((l) => l.to === to).map((l) => [`${l.version} ${l.path}`, l.left]));
    const having = Map.groupBy(facts.copies.filter((c) => !c.gone && !c.moves), (c) => c.path);
    const own = new Map(facts.copies.filter((c) => c.deviceId === to).map((c) => [c.path, c]));
    const me = facts.devices.find((d) => d.deviceId === to);
    const gives = (d: DeviceId) => askers.includes(d) && facts.devices.find((x) => x.deviceId === d)?.report?.noReach !== true;
    const straight = new Set(me?.laptop ? me.report?.reach.map((r) => r.deviceId) : []);

    // A start gets the project of the computers that asked for it. One from which no server can fetch gives it nothing.
    const askers = start === undefined ? this.host.starts(spaceId).filter((r) => r.device === to && r.root === root).map((r) => r.by) : [];

    const out: DataMissing = { files: 0, bytes: 0 };
    let worst: { set: DataSet; need: Bytes; rank: number; why?: DataWhy; againAt?: number; from?: DeviceId } | undefined;
    let relayed = 0;
    const stays = new Map<RelPath, Bytes>();
    const elsewhere = new Map<RelPath, { files: number; bytes: Bytes; from?: DeviceId }>();
    for (const set of facts.sets) {
      const { path, version } = set;
      if (root !== "" && !path.startsWith(`${root}/`)) continue;
      if (start === undefined ? set.conflictOf !== undefined : set.home !== start.device || set.changedAt <= start.since) continue;
      const copy = own.get(path);
      if (copy !== undefined && copy.version >= version && !copy.moves) continue; // it is here, or this device deleted it
      if (projectRoot(facts.projects, set) !== root) continue;
      const wait = waits.get(path);
      const move = moving.get(path);
      const folder = dataFolderIn(root, set);
      if (start !== undefined && folder?.is === "inputs") {
        const comes = move !== undefined || (wait !== undefined && wait.why !== "no_path"); // a server's version of a file that a computer made
        if (!comes) stays.set(folder.path, (stays.get(folder.path) ?? 0) + set.size);
        continue;
      }
      const need = copy?.moves ? 0 : Math.min(set.size, left.get(`${version} ${path}`) ?? set.size);
      const has = (having.get(path) ?? []).filter((c) => c.version === version).map((c) => c.deviceId);
      if (askers.length > 0 && wait?.why === "no_path" && !has.some(gives)) {
        const at = folder?.path ?? path;
        const so = elsewhere.get(at);
        const from = so?.from ?? has[0];
        elsewhere.set(at, { files: (so?.files ?? 0) + 1, bytes: (so?.bytes ?? 0) + need, ...(from !== undefined && { from }) });
        continue;
      }
      const { why, againAt } = wait ?? {};
      // Its next version comes when that program closes it, which can take days. The one before it is waited for only while it can come.
      if (start === undefined && move === undefined && (why !== undefined || againAt !== undefined) && this.records.get(spaceId, path)?.open) continue;
      out.files += 1;
      out.bytes += need;
      if (why !== "no_path" && me?.laptop && !has.some((d) => straight.has(d))) relayed += need;
      const rank = LONGEST.indexOf(why);
      const longer = worst === undefined || rank < worst.rank || (rank === worst.rank && ((againAt ?? 0) > (worst.againAt ?? 0) || ((againAt ?? 0) === (worst.againAt ?? 0) && need > worst.need)));
      if (longer) worst = { set, need, rank, why, againAt, from: wait?.device ?? move?.from ?? has.find((d) => d === set.home) ?? has[0] };
    }
    if (worst !== undefined) {
      const { set, why, againAt, from } = worst;
      out.folder = (why !== "refused" && dataFolderIn(root, set)?.path) || set.path;
      if (from !== undefined && from !== to) out.from = from;
      if (why !== undefined) out.why = why;
      if (why !== undefined && againAt !== undefined) out.againAt = againAt;
    }
    const days = this.options.dayBytes === undefined ? 0 : Math.ceil(relayed / this.options.dayBytes);
    if (days >= 2) out.atLeastDays = days;
    if (stays.size > 0) {
      const [folder] = [...stays].reduce((a, b) => (b[1] > a[1] ? b : a));
      out.stays = { folder, bytes: [...stays.values()].reduce((n, b) => n + b, 0) };
    }
    if (elsewhere.size > 0) {
      const all = [...elsewhere];
      const [folder, { from }] = all.reduce((a, b) => (b[1].bytes > a[1].bytes ? b : a));
      const sum = (n: "files" | "bytes") => all.reduce((m, [, x]) => m + x[n], 0);
      out.elsewhere = { files: sum("files"), bytes: sum("bytes"), folder, ...(from !== undefined && { from }) };
    }
    return out;
  }

  // -- after a fact changed -------------------------------------------------------------------------------------

  private spacesOf(places: DataPlace[]): SpaceId[] {
    return places.map((p) => p.spaceId);
  }

  /** What `by` changed goes to the others whose copies need no byte for it, and the rest is planned. */
  private news(by: DeviceId | null): void {
    const places = this.records.takeChanged();
    if (places.length === 0 && by === null) return;
    const recs = places.map((p) => this.records.get(p.spaceId, p.path)).filter((r) => r !== null);
    if (recs.length > 0) for (const d of this.host.devices()) if (d.deviceId !== by && d.capable && d.online) this.tellNews(d.deviceId, recs);
    this.replan(this.spacesOf(places));
  }

  private tellNews(deviceId: DeviceId, recs: Iterable<DataRecord>): void {
    const sets: DataNews[] = [];
    for (const rec of recs) {
      if (this.host.closed(rec.set.spaceId, rec.set.path)) continue;
      const news = this.records.newsFor(deviceId, rec);
      if (news !== null) sets.push(news);
    }
    this.tell(deviceId, sets);
  }

  private tell(deviceId: DeviceId, sets: DataNews[]): void {
    for (let i = 0; i < sets.length; i += DEFAULTS.dataSayMax) this.host.tell(deviceId, { type: "data.changed", id: newId("r"), sets: sets.slice(i, i + DEFAULTS.dataSayMax) });
  }

  private replan(spaces: Iterable<SpaceId>, next = false): void {
    for (const spaceId of spaces) this.due.add(spaceId);
    this.stale = true;
    this.host.planSoon(this.plan, next);
  }

  private readonly plan = (): void => {
    const { due } = this;
    this.due = new Set();
    this.stale = false;
    const touched = this.transfers.run();
    this.records.takeChanged(); // a failure that was noted is news for no device
    this.show([...due, ...touched]);
    this.arm();
  };

  /** The alarm is a row each time, so an earlier one that is set already stays, and comes for nothing at worst. */
  private arm(): void {
    const next = this.transfers.wakeAt();
    if (next === null || (this.armed !== null && this.armed <= next)) return;
    this.armed = next;
    this.host.wakeAt(next);
  }

  /**
   * A page hears of a workspace at once, and then at most `every` so often: what is new, such as an end or a sleep, does not
   * wait for the next word of progress. `later`: also of what came too soon for that.
   */
  private show(spaces: Iterable<SpaceId>, every: number = DEFAULTS.dataPlanEveryMs, later = true): void {
    const at = this.host.now();
    for (const spaceId of new Set(spaces)) {
      const last = this.told.get(spaceId);
      if (last === undefined || at - last.at >= every) {
        // With no page there, no timer keeps the router awake.
        if (this.host.viewChanged(spaceId)) this.told.set(spaceId, { at, again: false });
        else this.told.delete(spaceId);
      } else if (later && !last.again) {
        last.again = true;
        setTimeout(() => {
          this.told.delete(spaceId);
          this.show([spaceId]);
        }, last.at + every - at);
      }
    }
  }
}

/** The project of a file that is in none: the folder of its data folder, else the one that was asked for, or that it is in. */
function folderOf(set: DataSet, asked: RelPath): RelPathOrRoot {
  const path = dataFolderIn("", set)?.path ?? (set.path === asked ? asked : `${asked}/x`);
  return path.slice(0, Math.max(0, path.lastIndexOf("/")));
}

/** One line for a path that is a file, a folder, or a part of an input folder. */
function oneLine(path: RelPath, lines: DataLine[]): DataLine {
  const [first, ...rest] = lines;
  if (first === undefined) throw new FilesError("not_found", "there is no such file");
  if (rest.length === 0) return { ...first, path };
  const coming = new Map<DeviceId, DataComing>();
  for (const c of lines.flatMap((l) => l.coming)) {
    const had = coming.get(c.to);
    if (had === undefined) coming.set(c.to, c);
    else {
      const [a, b] = had.state === "waits" && c.state === "moving" ? [c, had] : [had, c];
      const left = a.left + b.left;
      // The rest comes one after the other over the same line, as fast as what moves now.
      coming.set(c.to, a.state === "moving" && a.secondsLeft !== undefined && a.left > 0 ? { ...a, left, secondsLeft: Math.ceil((a.secondsLeft * left) / a.left) } : { ...a, left });
    }
  }
  return { path, size: lines.reduce((n, l) => n + l.size, 0), on: first.on.filter((d) => rest.every((l) => l.on.includes(d))), coming: [...coming.values()] };
}

// -- the lines that ws.ts and app.ts get ------------------------------------------------------------------------------

/** A message of data-moves.md §3 from a device. The answer is the `result` of its `ack`; a refusal is thrown. */
export function onDataMessage(desk: DataDesk, deviceId: DeviceId, msg: Record<string, unknown>): DataSaid | DataHoldResult | DataOnly | undefined {
  switch (msg["type"]) {
    case "data.say":
      return desk.say(deviceId, msg);
    case "data.hold":
      return desk.hold(deviceId, msg);
    case "data.report":
      desk.report(deviceId, msg);
      return undefined;
    case "data.only":
      return desk.only(deviceId);
    case "data.moved":
      desk.moved(deviceId, msg);
      return undefined;
    default:
      throw invalid("type", "value");
  }
}

const ID = /^[a-z]{3}_[0-7][0-9a-hjkmnp-tv-z]{25}$/;

/** What a hub answers in which the way for big files is asleep (data-moves.md §2.1). */
export const bigFilesAsleep = (): FilesError => new FilesError("not_supported", "this hub syncs every file as an ordinary one", { capability: "data" });

/** The routes of `/v1/data` (data-moves.md §7, §8). While that way is asleep only what reads the records for a computer, or says which files one machine alone has, answers. */
export function dataRoutes(desk: Desk, hasSpace: (spaceId: SpaceId) => boolean): Route[] {
  const awake = (): void => {
    if (desk.asleep) throw bigFilesAsleep();
  };
  const machine = (req: Req): DeviceId | null => (isDevice(req.principal) && req.principal.deviceKind === "machine" ? req.principal.id : null);
  return [
    route("GET", "/v1/data", ["laptop", "web"], (req) => {
      if (!isDevice(req.principal)) awake(); // a computer that keeps a project to itself still asks what the records name (keep-here.md §4)
      const spaceId = str(req.query, "spaceId");
      if (!hasSpace(spaceId)) throw new FilesError("not_found", "no such workspace");
      return reply(200, desk.view(spaceId));
    }),
    route("GET", "/v1/data/only", ["laptop", "web"], (req) => reply(200, desk.only(str(req.query, "deviceId")))),
    route("POST", "/v1/data/forget", ["laptop", "web"], (req) => {
      awake();
      const at = takeForget(bodyOf(req));
      if (!hasSpace(at.spaceId)) throw new FilesError("not_found", "no such workspace");
      desk.forget(at);
      return reply(204);
    }),
    route("POST", "/v1/data/bring", ["laptop", "machine", "web"], (req) => {
      awake();
      return reply(200, desk.bring(machine(req), takeBring(bodyOf(req))));
    }),
    route("GET", "/v1/data/missing", ["laptop", "machine"], (req) => {
      const { cwd, on } = req.query;
      try {
        validatePath(cwd!, true);
      } catch {
        throw invalid("cwd", "path");
      }
      const spaceId = str(req.query, "spaceId", { pattern: ID });
      if (on !== undefined && !ID.test(on)) throw invalid("on", "format");
      return reply(200, desk.missing(req.principal!.id, { spaceId, cwd: cwd!, ...(on !== undefined && { on }) }));
    }),
  ];
}
