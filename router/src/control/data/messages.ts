// What the rest of the router calls for big files (DataDesk): the messages of the devices, the two routes of the page, and the
// plan after each fact that changed (data-moves.md §3, §7, §8). Not switched on: ws.ts has no case for these messages, app.ts
// makes no desk, and no list of routes has the two.
import {
  DEFAULTS,
  type DataBringRequest,
  type DataComing,
  type DataHoldResult,
  type DataLine,
  type DataNews,
  type DataSaid,
  type DataSet,
  type DataView,
  type DeviceId,
  type GuardConfirmation,
  type RelPath,
  type SpaceId,
} from "../../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { newId } from "../../lib/ids.ts";
import { dataLines } from "../data-lines.ts";
import { plan as planner } from "../data-plan.ts";
import { projectRoot, type DataDesk, type DataHost, type DataPlace, type Plan, type PlanLimits } from "../data-seams.ts";
import { bodyOf, invalid, isDevice, reply, route, str, type Req, type Route } from "../http.ts";
import { takeBring } from "./checks.ts";
import { DataRecords, type DataRecord, type LossLimits } from "./records.ts";
import { DataTransfers } from "./transfers.ts";

export class Desk implements DataDesk {
  readonly records: DataRecords;
  readonly transfers: DataTransfers;
  /** The time that the host was last asked for, until it came. */
  private armed: number | null = null;
  /** When a page last heard of a workspace, and whether it has to hear again. */
  private readonly told = new Map<SpaceId, { at: number; again: boolean }>();

  constructor(
    private readonly host: DataHost,
    options: { plan?: Plan; limits?: PlanLimits; losses?: () => LossLimits } = {},
  ) {
    this.records = new DataRecords(host, options.losses);
    this.transfers = new DataTransfers(host, this.records, options.plan ?? planner, (spaceId) => this.replan([spaceId]), options.limits);
  }

  say(deviceId: DeviceId, body: unknown): DataSaid {
    const answers = this.records.say(deviceId, body);
    this.news(deviceId);
    return { answers };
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
    const changed = this.transfers.report(deviceId, body);
    this.replan(changed ? (this.host.devices().find((d) => d.deviceId === deviceId)?.spaces ?? []) : []);
  }

  moved(deviceId: DeviceId, body: unknown): void {
    const about = this.transfers.moved(deviceId, body);
    if (about === null) return;
    if (about.plan) this.replan([about.spaceId]);
    else {
      this.show([about.spaceId]);
      this.arm();
    }
  }

  changed(): void {
    this.replan(this.host.devices().flatMap((d) => d.spaces));
  }

  tick(): void {
    this.armed = null;
    this.replan([]);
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

  guards(): GuardConfirmation[] {
    return this.records.guards();
  }

  resolve(confirmationId: string, confirmed: boolean): GuardConfirmation {
    const guard = confirmed ? this.records.confirmHeld(confirmationId) : this.records.rejectHeld(confirmationId);
    this.news(guard.principal.id);
    return guard;
  }

  // -- the page ---------------------------------------------------------------------------------------------

  view(spaceId: SpaceId): DataView {
    return this.lines(spaceId, () => true, DEFAULTS.dataViewMax);
  }

  private lines(spaceId: SpaceId, which: (set: DataSet) => boolean, max?: number): DataView {
    if (this.transfers.waits === null) this.replan([]);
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
    const wanted = (s: DataSet) => (s.path === path || s.path.startsWith(`${path}/`)) && mine(s);
    if (![...this.records.all(spaceId)].some(({ set }) => set.deletedAt === undefined && wanted(set))) {
      if (!mine(request)) throw new FilesError("forbidden", "this machine does not have the project");
      throw nothing();
    }
    if (!to.capable) throw new FilesError("not_supported", "this device needs a newer version of Lunafold for this");
    this.transfers.bring(request, deviceId, by === null);
    this.replan([spaceId]);
    return oneLine(path, this.lines(spaceId, wanted, Infinity).lines);
  }

  // -- after a fact changed -------------------------------------------------------------------------------------

  private spacesOf(places: DataPlace[]): SpaceId[] {
    return places.map((p) => p.spaceId);
  }

  /** What `by` changed goes to the others whose copies need no byte for it, and the rest is planned. */
  private news(by: DeviceId): void {
    const places = this.records.takeChanged();
    const recs = places.map((p) => this.records.get(p.spaceId, p.path)).filter((r) => r !== null);
    if (recs.length > 0) for (const d of this.host.devices()) if (d.deviceId !== by && d.capable && d.online) this.tellNews(d.deviceId, recs);
    this.replan(this.spacesOf(places));
  }

  private tellNews(deviceId: DeviceId, recs: Iterable<DataRecord>): void {
    const sets: DataNews[] = [];
    for (const rec of recs) {
      const news = this.records.newsFor(deviceId, rec);
      if (news !== null) sets.push(news);
    }
    for (let i = 0; i < sets.length; i += DEFAULTS.dataSayMax) this.host.tell(deviceId, { type: "data.changed", id: newId("r"), sets: sets.slice(i, i + DEFAULTS.dataSayMax) });
  }

  private replan(spaces: Iterable<SpaceId>): void {
    const touched = this.transfers.run();
    this.records.takeChanged(); // a failure that was noted is news for no device
    this.show([...spaces, ...touched]);
    this.arm();
  }

  /** The alarm is a row each time, so an earlier one that is set already stays, and comes for nothing at worst. */
  private arm(): void {
    const next = this.transfers.wakeAt();
    if (next === null || (this.armed !== null && this.armed <= next)) return;
    this.armed = next;
    this.host.wakeAt(next);
  }

  /** A page hears of a workspace at once, and then at most every `dataProgressMs`. */
  private show(spaces: Iterable<SpaceId>): void {
    const at = this.host.now();
    for (const spaceId of new Set(spaces)) {
      const last = this.told.get(spaceId);
      if (last === undefined || at - last.at >= DEFAULTS.dataProgressMs) {
        this.told.set(spaceId, { at, again: false });
        this.host.viewChanged(spaceId);
      } else if (!last.again) {
        last.again = true;
        setTimeout(() => {
          this.told.delete(spaceId);
          this.show([spaceId]);
        }, last.at + DEFAULTS.dataProgressMs - at);
      }
    }
  }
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
export function onDataMessage(desk: DataDesk, deviceId: DeviceId, msg: Record<string, unknown>): DataSaid | DataHoldResult | undefined {
  switch (msg["type"]) {
    case "data.say":
      return desk.say(deviceId, msg);
    case "data.hold":
      return desk.hold(deviceId, msg);
    case "data.report":
      desk.report(deviceId, msg);
      return undefined;
    case "data.moved":
      desk.moved(deviceId, msg);
      return undefined;
    default:
      throw invalid("type", "value");
  }
}

/** `GET /v1/data` and `POST /v1/data/bring` (data-moves.md §7, §8). */
export function dataRoutes(desk: DataDesk, hasSpace: (spaceId: SpaceId) => boolean): Route[] {
  const machine = (req: Req): DeviceId | null => (isDevice(req.principal) && req.principal.deviceKind === "machine" ? req.principal.id : null);
  return [
    route("GET", "/v1/data", ["laptop", "web"], (req) => {
      const spaceId = str(req.query, "spaceId");
      if (!hasSpace(spaceId)) throw new FilesError("not_found", "no such workspace");
      return reply(200, desk.view(spaceId));
    }),
    route("POST", "/v1/data/bring", ["laptop", "machine", "web"], (req) => reply(200, desk.bring(machine(req), takeBring(bodyOf(req))))),
  ];
}
