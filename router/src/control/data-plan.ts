// Who gets which big file, from where and in which order, and what the rest waits for (contracts/data-moves.md §5, §6). One
// function of its input: no table, no clock, no memory. The order of the input's lists changes nothing.
import type { Bytes, DataDisk, DataSet, DataTogether, DataWhy, DeviceId, RelPath, RelPathOrRoot, SpaceId, TimestampMs } from "../../../contracts/ts/src/index.ts";
import { dataFolderIn, dataTogetherText } from "../../../contracts/ts/src/index.ts";
import { sha256HexSync } from "../lib/sha256.ts";
import type { DataPlace, DataStart, PlanCopy, PlanInput, PlanOutput, PlanStart, PlanTransfer, PlanWait } from "./data-seams.ts";
import { keyOf, projectRoot } from "./data-seams.ts";
import { cmpCodePoints } from "./files/tree.ts";

/** A disk, with what the plan puts on it. */
interface Room {
  disk: DataDisk;
  /** Came by transfers, also the part that is here of what is on its way. */
  brought: Bytes;
  /** Still to come of the transfers that run, and how much of it the receiver has promised already. */
  coming: Bytes;
  promised: Bytes;
  /** Taken by this plan. */
  taken: Bytes;
}
interface Device {
  id: DeviceId;
  /** Its place in lists that have one entry for each device. */
  n: number;
  laptop: boolean;
  online: boolean;
  costly: boolean;
  spaces: Set<SpaceId>;
  /** Those of them that the owner paused there. */
  paused: Set<SpaceId>;
  /** To `ownNetwork`. */
  reach: Map<DeviceId, boolean>;
  busy: Set<string>;
  /** It passes big files on through the router's tunnel (§5.8). */
  relay: boolean;
  rooms: Map<SpaceId, Room>;
  sent: Bytes;
  /** Still to go out of it, of the transfers that run and that a provider may bill. */
  leaving: Bytes;
}
/** A data set, and what follows from its path. */
interface Fact {
  set: DataSet;
  key: string;
  /** The file's own time, else when the router heard of this version. */
  at: TimestampMs;
  /** Those that have the current version, its maker first. */
  having: Device[];
  /** The copy and the want of each device, by `Device.n`. */
  copies: (PlanCopy | undefined)[];
  wants: (Want | undefined)[];
  /** Its project, as `Device.busy` names it. */
  project: string;
  /** The devices that want its project. */
  uses: Map<DeviceId, Use>;
  /** The commands of its project that a computer started on another device. */
  jobs: DataStart[];
  /** The input folder that it appears with. */
  input?: string;
  /**
   * While its project works on the server that made it: its results folder, and whether it is the newest there. `small`: it
   * goes on the share that the project's small results have of a day, and `folder` is the project.
   */
  paced?: { folder?: RelPathOrRoot; key: string; newest: boolean; small?: true };
}
type Use = PlanInput["projects"][number]["on"][number];
/** Something that a device wants and does not have. */
interface Want {
  fact: Fact;
  to: Device;
  /** By the owner. */
  asked: boolean;
  /** By somebody: also a server, for itself. */
  wished: boolean;
  /** A session of its project runs there now, or a start waits there (`waits`). */
  running: boolean;
  waits: boolean;
  rank: number;
  need: Bytes;
  row?: PlanTransfer;
  /** Where it can come from now, the best one first. */
  sources: Device[];
  /** It cannot start now; `never`: not before a fact changes that no waiting brings. */
  blocked?: { why?: DataWhy; device?: DeviceId; againAt?: TimestampMs; never?: true };
  together?: DataTogether;
}
/** What starts only when all of it has room: one data set, or an input folder. */
interface Unit {
  wants: Want[];
  rank: number;
  at: TimestampMs;
  /** A part of it is there or on its way. */
  begun: boolean;
}

const keyTo = (to: DeviceId, at: DataPlace): string => `${to}\n${at.spaceId}\n${at.path}`;
const cmp = (a: string, b: string): number => (a < b ? -1 : a > b ? 1 : 0);
/** Newest first, then by name, so that two of the same time have one order. */
const byAge = (a: Fact, b: Fact): number => b.at - a.at || cmp(a.key, b.key);
/** The transfer uses its connection. */
const moves = (row: PlanTransfer): boolean => row.state === undefined || row.state === "moving";
const waited = (w: Want): boolean => w.wished || w.running;
/** The straight path between two: whether it stays in one network. Undefined: there is none. */
const own = (a: Device, b: Device): boolean | undefined => (a.laptop === b.laptop ? undefined : a.laptop ? a.reach.get(b.id) : b.reach.get(a.id));
const billed = (from: Device, to: Device): boolean => !from.laptop && own(from, to) !== true;
/** Two computers have no straight path: what goes between them goes through the router. */
const relayed = (a: Device, b: Device): boolean => a.laptop && b.laptop;
/** Both connections of a pair, and one for all relays together. */
const RELAY = -1;
/** Those of the same data set together. */
const byPlace = <T extends DataPlace>(list: T[]): Map<string, T[]> => Map.groupBy(list, keyOf);

/** `by` started `job`, and `job.device` made this version since, outside of an input folder: a result (§5.8). */
const madeBy = (job: DataStart, { set, input }: Fact): boolean => set.home === job.device && set.changedAt > job.since && input === undefined;

/**
 * Whether a data set has a way from one computer to another through the router (§5.8): to the device that runs a command of its
 * project, and as a result from there to the computer that asked. A pack that both made has one between the two in any case:
 * the second one cannot say its own before it has the first (§4.4).
 */
function relays(fact: Fact, from: Device, to: Device): boolean {
  if (!from.relay || !to.relay) return false;
  const met = fact.set.kind === "pack" && fact.copies[to.n]?.version === 0;
  return fact.jobs.some((j) => (j.device === to.id && (!fact.set.conflictOf || met)) || (j.device === from.id && j.by === to.id && (met || madeBy(j, fact))));
}

/** How good the way of a data set from one device to another is, 0 for none: the network that both are in, a straight path, the router. */
function way(fact: Fact, from: Device, to: Device): 0 | 1 | 2 | 3 {
  if (relayed(from, to)) return relays(fact, from, to) ? 1 : 0;
  const near = own(from, to);
  return near === undefined ? 0 : near ? 3 : 2;
}

export function plan(input: PlanInput): PlanOutput {
  const { now, limits } = input;
  const devices = new Map<DeviceId, Device>();
  for (const d of [...input.devices].sort((a, b) => cmp(a.deviceId, b.deviceId))) {
    if (!d.capable) continue;
    const rooms = new Map<SpaceId, Room>();
    for (const disk of d.report?.disks ?? []) {
      const room: Room = { disk, brought: 0, coming: 0, promised: 0, taken: 0 };
      for (const spaceId of disk.spaceIds) rooms.set(spaceId, room);
    }
    devices.set(d.deviceId, {
      id: d.deviceId,
      n: devices.size,
      laptop: d.laptop,
      online: d.online,
      costly: d.laptop && d.report?.costly === true,
      spaces: new Set(d.spaces),
      paused: new Set(d.report?.paused),
      reach: new Map(d.laptop ? d.report?.reach.map((r) => [r.deviceId, r.ownNetwork]) : []),
      busy: new Set(d.report?.busy.map((b) => `${b.spaceId}\n${b.root}`)),
      relay: d.laptop && d.relay === true,
      rooms,
      sent: d.sent,
      leaving: 0,
    });
  }
  const facts = factsOf(input, devices);
  const transfers = [...input.transfers].sort((a, b) => cmp(a.transferId, b.transferId));
  const [asks, lefts, rows, failed] = [byPlace(input.asks), byPlace(input.left), byPlace(transfers), byPlace(input.failed)];
  const paces = new Map(input.paces.map((p) => [`${keyTo(p.to, p)}\n${p.kind}`, p.at]));

  const start: PlanStart[] = [];
  const end = new Set<string>();
  const waits: PlanWait[] = [];
  let next: TimestampMs | null = null;
  const again = (at: TimestampMs): void => {
    if (at > now && (next === null || at < next)) next = at;
  };

  const today = new Date(now);
  const nextMonth = Date.UTC(today.getUTCFullYear(), today.getUTCMonth() + 1, 1);
  /** Until then the router passes nothing on. */
  const nextDay = input.pausedUntil !== undefined && input.pausedUntil > now ? input.pausedUntil : undefined;
  const block = (w: Want, why: DataWhy | undefined, from: Device, at = why === "month_limit" ? nextMonth : why === "day" ? nextDay : undefined): void => {
    w.blocked = { why, device: from.id, againAt: at };
    if (at !== undefined) again(at);
  };

  // -- what each device wants (§5.1) --------------------------------------------------------------------------------
  const wants: Want[] = [];
  for (const fact of facts.values()) {
    const { set } = fact;
    const git = set.path.includes(".git/") && `/${set.path}`.includes("/.git/");
    const [asked, left, row] = [asks.get(fact.key), lefts.get(fact.key), rows.get(fact.key)];
    for (const to of devices.values()) {
      const copy = fact.copies[to.n];
      if (!to.spaces.has(set.spaceId) || (copy && !copy.gone && (copy.moves || copy.version >= set.version))) continue;
      const tapped = asked?.some((a) => a.to === to.id && a.owner) === true;
      const wished = tapped || asked?.some((a) => a.to === to.id && fact.uses.has(to.id)) === true;
      if (!wished && !wantsByItself(fact, to, devices)) continue;
      const use = fact.uses.get(to.id);
      const running = use?.running === true;
      const need = Math.min(set.size, left?.find((l) => l.to === to.id && l.version === set.version)?.left ?? set.size);
      const want: Want = { fact, to, asked: tapped, wished, running, waits: use?.waits === true, rank: git ? 0 : wished ? 1 : running ? 2 : 3, need, row: row?.find((t) => t.to === to.id), sources: [], blocked: undefined, together: undefined };
      fact.wants[to.n] = want;
      wants.push(want);
    }
  }

  // -- what runs: what nobody wants any more ends, the rest has its line, its room and its bytes (§5.2) ---------------
  /** One of the two connections of a pair, the same in both directions. Relays have one for all: the router passes on one at a time. */
  const lane = (a: Device, b: Device, background: boolean): number => relayed(a, b) ? RELAY : 2 * (Math.min(a.n, b.n) * devices.size + Math.max(a.n, b.n)) + Number(background);
  const lines = new Set<number>();
  const pacing = new Set<string>();
  const drop = (w: Want, row: PlanTransfer): void => {
    end.add(row.transferId);
    w.row = undefined;
  };
  /** What passes the month's limit, or, while its project works, the part that is kept for what it has at the end (§5.7). */
  const overMonth = (fact: Fact, bytes: Bytes): "month_limit" | "paced" | undefined => {
    const most = limits.dataAutoOutboundMonthlyBytes;
    return bytes > most ? "month_limit" : fact.paced && bytes > (most / 100) * (100 - limits.dataOutboundKeptPercent) ? "paced" : undefined;
  };
  const live: { w: Want; row: PlanTransfer; from: Device; left: Bytes }[] = [];
  for (const row of transfers) {
    const from = devices.get(row.from);
    const w = facts.get(keyOf(row))?.wants[devices.get(row.to)?.n ?? -1];
    if (!w || w.row !== row || !from?.spaces.has(row.spaceId)) {
      end.add(row.transferId);
      if (w?.row === row) w.row = undefined;
      continue;
    }
    // The day is used up, or the way is gone: a computer was removed, or the version is not the job's any more.
    if (relayed(from, w.to) && moves(row) && (nextDay !== undefined || !relays(w.fact, from, w.to))) {
      drop(w, row);
      continue;
    }
    const known = lefts.get(w.fact.key)?.find((l) => l.to === row.to && l.version === row.version)?.left;
    const left = moves(row) ? Math.min(w.fact.set.size, known ?? w.fact.set.size) : 0;
    if (from.paused.has(row.spaceId) || w.to.paused.has(row.spaceId)) {
      drop(w, row);
      continue;
    }
    if (moves(row) && !w.asked) {
      // Of one that nobody has said anything of yet, a byte is to come.
      const spent = billed(from, w.to) && overMonth(w.fact, from.sent + (known === undefined ? 1 : left)) !== undefined;
      if (spent || from.costly || w.to.costly) {
        drop(w, row);
        continue;
      }
    }
    live.push({ w, row, from, left });
  }
  const units = unitsOf(facts, wants, devices, look, (w) => {
    // It is whole and waits for a folder that has changed: it is told again, and nothing moves.
    if (w.row!.version === w.fact.set.version) w.need = 0;
    drop(w, w.row!);
  });
  for (const { w, row, from, left } of live) {
    if (end.has(row.transferId)) continue;
    if (moves(row)) {
      lines.add(lane(from, w.to, row.background));
      if (billed(from, w.to)) from.leaving += left;
    }
    const room = w.to.rooms.get(row.spaceId);
    if (room) {
      room.coming += left;
      room.brought += w.fact.set.size - left;
      if (row.state === "moving") room.promised += left;
    }
    if (w.fact.paced?.folder && !w.fact.paced.small && !w.asked) pacing.add(`${w.to.id}\n${w.fact.paced.key}`);
    if (row.state === "later") waits.push({ spaceId: row.spaceId, path: row.path, to: row.to, why: "in_use", device: row.from });
  }
  for (const fact of facts.values()) {
    for (const d of devices.values()) {
      const copy = fact.copies[d.n];
      const room = copy?.came && !copy.gone && d.rooms.get(fact.set.spaceId);
      if (room) room.brought += fact.set.size;
    }
  }

  // -- where each can come from, and what it waits for (§5.4, §5.6, §5.7) ------------------------------------------------
  /** Finds the sources of a want. What depends on what runs is asked later. */
  function look(w: Want): void {
    const { set, having } = w.fact;
    let path: Device | undefined;
    let paused = w.to.paused.has(set.spaceId) ? w.to : undefined;
    let sleeps: Device | undefined;
    for (const d of having) {
      if (way(w.fact, d, w.to) === 0) continue;
      path ??= d;
      if (d.paused.has(set.spaceId)) paused ??= d;
      else if (d.online) w.sources.push(d);
      else sleeps ??= d;
    }
    const awake = w.sources[0];
    if (w.sources.length > 1) w.sources.sort((a, b) => way(w.fact, b, w.to) - way(w.fact, a, w.to) || a.n - b.n);
    const fail = failed.get(w.fact.key)?.find((f) => f.to === w.to.id && f.version === set.version);
    if (!path) w.blocked = { why: "no_path", device: having[0]?.id, never: true };
    else if (fail && fail.againAt === undefined) w.blocked = { why: fail.why, device: path.id, never: true };
    else if (paused && (paused === w.to || (!awake && !sleeps))) block(w, "paused", paused);
    else if (!awake || !w.to.online) block(w, "asleep", awake ? w.to : (sleeps ?? path));
    else if (nextDay !== undefined && w.sources.every((d) => relayed(d, w.to))) block(w, "day", awake);
    else if (fail && fail.againAt! > now) block(w, fail.why, awake, fail.againAt);
  }
  /** What keeps it from coming from there now. */
  const stops = (w: Want, from: Device): DataWhy | undefined => {
    const relay = relayed(from, w.to);
    if (relay && nextDay !== undefined) return "day";
    if (w.asked) return undefined;
    if (from.costly || w.to.costly) return "costly";
    // A result of a job stays until nothing works there any more: its last checkpoint counts, and the day is short.
    if (relay && from.busy.has(w.fact.project) && w.fact.copies[w.to.n]?.version !== 0 && w.fact.jobs.some((j) => j.device === from.id && madeBy(j, w.fact))) return "paced";
    return billed(from, w.to) ? overMonth(w.fact, from.sent + from.leaving + w.need) : undefined;
  };
  /** The best source from which it can come now; with none, what it waits for is set. `line`: its connection has to be free. */
  const choose = (w: Want, line: boolean): Device | undefined => {
    let turn: Device | undefined;
    let stopped: { why: DataWhy; from: Device } | undefined;
    for (const from of w.sources) {
      const why = stops(w, from);
      if (why) stopped ??= { why, from };
      else if (!line || !lines.has(lane(from, w.to, !waited(w)))) return from;
      else turn ??= from;
    }
    block(w, turn ? undefined : stopped!.why, turn ?? stopped!.from);
    if (!turn && stopped!.why === "paced" && billed(stopped!.from, w.to)) again(nextMonth);
    return undefined;
  };
  for (const w of wants) {
    if (w.row || w.blocked) continue;
    const { paced } = w.fact;
    if (paced && w.to.laptop && !w.asked) {
      const key = `${w.to.id}\n${paced.key}`;
      const at = paces.get(key) ?? -Infinity;
      // The share fills up again as the day goes by, and is whole at `at`. It takes as long until there is enough of it.
      const small = (w.fact.set.size / limits.dataResultsDayBytes - 1) * limits.dataResendMinMs;
      const due = paced.newest ? at + (paced.small ? Math.min(0, small) : limits.dataResendMinMs) : Infinity;
      if (due > now || pacing.has(key)) {
        block(w, "paced", w.sources[0]!, due === Infinity ? undefined : due);
        continue;
      }
    }
    choose(w, false);
  }

  // -- room (§5.5): what has begun keeps its place, then in the order of §5.3 ------------------------------------------
  units.sort((a, b) => a.rank - b.rank || b.at - a.at || byAge(a.wants[0]!.fact, b.wants[0]!.fact) || a.wants[0]!.to.n - b.wants[0]!.to.n);
  for (const unit of [...units.filter((u) => u.begun), ...units.filter((u) => !u.begun)]) {
    const missing = unit.wants.some((w) => w.row) ? unit.wants.filter((w) => !w.row) : unit.wants;
    if (missing.every((w) => w.blocked)) continue;
    const { fact, to } = missing[0]!;
    const room = to.rooms.get(fact.set.spaceId);
    const need = missing.reduce((n, w) => n + w.need, 0);
    if (room && fits(room, missing, need, limits.machineSpaceMaxPercent, true)) {
      room.taken += need;
      continue;
    }
    const alone = !room || fits(room, missing, need, limits.machineSpaceMaxPercent, false);
    for (const w of missing) if (!w.blocked) block(w, alone ? undefined : "no_room", w.sources[0]!);
  }

  // -- one on each connection (§5.3) ----------------------------------------------------------------------------------
  const startNow = (w: Want, from: Device): void => {
    const { set, paced, jobs } = w.fact;
    const relay = relayed(from, w.to);
    // A relay to the device that runs the command is never told anew when the start asks for it, so it is in front from the first one on.
    const front = waited(w) || (relay && jobs.some((j) => j.device === w.to.id));
    lines.add(lane(from, w.to, !front));
    start.push({
      set,
      from: from.id,
      to: w.to.id,
      background: !front,
      ...(relay && { relay }),
      ...(w.asked && { asked: true }),
      ...(w.together && { together: w.together }),
      ...(paced?.folder !== undefined && w.to.laptop && !w.asked && { pace: paced.folder }),
    });
  };
  for (const unit of units) {
    for (const w of unit.wants) {
      if (w.row) {
        // Somebody waits now for what runs in the background: it goes on in front. And what the owner asks for is told again,
        // since a laptop stops all the rest by itself where its network costs money (§3.5).
        const { row } = w;
        const from = devices.get(row.from)!;
        const forward = row.background && waited(w) && !relayed(from, w.to); // relays have one connection for both
        if (!(forward || (w.asked && !row.asked)) || !moves(row) || row.version !== w.fact.set.version) continue;
        if (!from.online || !w.to.online || way(w.fact, from, w.to) === 0 || (forward && lines.has(lane(from, w.to, false)))) continue;
        lines.delete(lane(from, w.to, row.background));
        drop(w, row);
        startNow(w, from);
        continue;
      }
      const { paced } = w.fact;
      const pace = paced?.folder && !paced.small && w.to.laptop && !w.asked ? `${w.to.id}\n${paced.key}` : undefined;
      // The same folder on another server: this plan has started one of it.
      if (!w.blocked && pace && pacing.has(pace)) block(w, "paced", w.sources[0]!);
      if (!w.blocked) {
        const from = choose(w, true);
        if (from) {
          if (billed(from, w.to)) from.leaving += w.need;
          if (pace) pacing.add(pace);
          startNow(w, from);
          continue;
        }
      }
      const wait: PlanWait = { spaceId: w.fact.set.spaceId, path: w.fact.set.path, to: w.to.id };
      if (w.blocked?.why) wait.why = w.blocked.why;
      if (w.blocked?.device) wait.device = w.blocked.device;
      if (w.blocked?.againAt !== undefined) wait.againAt = w.blocked.againAt;
      waits.push(wait);
    }
  }
  waits.sort((a, b) => cmp(a.to, b.to) || cmp(a.spaceId, b.spaceId) || cmp(a.path, b.path));
  return { start, end: [...end].sort(cmp), waits, next };
}

/** The data sets by their place, with their copies, their projects and their folders. */
function factsOf(input: PlanInput, devices: Map<DeviceId, Device>): Map<string, Fact> {
  const projects = new Map(input.projects.map((p) => [`${p.spaceId}\n${p.root}`, new Map(p.on.map((o) => [o.deviceId, o]))]));
  const jobs = Map.groupBy(input.starts ?? [], (j) => `${j.spaceId}\n${j.root}`);
  const facts = new Map<string, Fact>();
  const roots = new Map<string, string>(); // by the folder that a path is in
  const newest = new Map<string, Fact>(); // the newest result, by results folder, kind and server
  const none = new Map<DeviceId, Use>();
  for (const set of input.sets) {
    const above = `${set.spaceId}\n${set.path.slice(0, set.path.lastIndexOf("/") + 1)}`;
    let root = roots.get(above);
    if (root === undefined) roots.set(above, (root = projectRoot(input.projects, set)));
    const project = `${set.spaceId}\n${root}`;
    const place = keyOf(set);
    const fact: Fact = { set, key: place, at: input.made?.get(place) ?? set.changedAt, having: [], copies: new Array(devices.size), wants: new Array(devices.size), project, uses: projects.get(project) ?? none, jobs: jobs.get(project) ?? [] };
    facts.set(fact.key, fact);
    const folder = dataFolderIn(root, set);
    if (folder?.is === "inputs") fact.input = `${set.spaceId}\n${folder.path}`;
    const home = devices.get(set.home);
    if (!home || home.laptop || !home.busy.has(project)) continue;
    if (set.size < input.limits.dataMinBytes) {
      fact.paced = { folder: root, key: `${project}\nsmall`, newest: true, small: true };
      continue;
    }
    fact.paced = { key: "", newest: false };
    if (folder?.is !== "results" || set.conflictOf) continue;
    const key = `${set.spaceId}\n${folder.path}\n${set.kind}`;
    fact.paced = { folder: folder.path, key, newest: false };
    const last = newest.get(`${key}\n${set.home}`);
    if (last && byAge(last, fact) < 0) continue;
    if (last) last.paced!.newest = false;
    fact.paced.newest = true;
    newest.set(`${key}\n${set.home}`, fact);
  }
  for (const copy of input.copies) {
    const fact = facts.get(keyOf(copy));
    const device = devices.get(copy.deviceId);
    if (!fact || !device?.spaces.has(copy.spaceId)) continue;
    fact.copies[device.n] = copy;
    if (!copy.gone && !copy.moves && copy.version === fact.set.version) fact.having.push(device);
  }
  for (const { set, having } of facts.values()) if (having.length > 1) having.sort((a, b) => Number(b.id === set.home) - Number(a.id === set.home) || a.n - b.n);
  return facts;
}

/** §5.1, for what nobody asked for. */
function wantsByItself(fact: Fact, to: Device, devices: Map<DeviceId, Device>): boolean {
  const { set } = fact;
  const copy = fact.copies[to.n];
  if (copy?.gone && copy.version >= set.version) return false;
  const older = copy !== undefined && !copy.gone;
  if (copy?.version === 0) return true;
  // Two machines can make one file at once: what a job lost its name for comes home as well.
  if (set.conflictOf && !older) return fact.jobs.some((j) => j.by === to.id && madeBy(j, fact));
  if (!to.laptop) return fact.uses.has(to.id);
  if (fact.jobs.some((j) => j.device === to.id)) return true; // as a server, also what another server got in an input folder
  const server = (id: DeviceId): boolean => devices.get(id)?.laptop === false;
  return older || fact.input === undefined || !server(set.origin) || !server(set.home);
}

/**
 * The wants in the parts that start as one (§6). `look` finds the sources of a want: one that can never come does not hold
 * up its folder. `retell` ends the transfer of one that is whole, also one that waits for a program, when its folder is
 * another one by now or will never be whole at once, since a part of it is in place.
 */
function unitsOf(facts: Map<string, Fact>, wants: Want[], devices: Map<DeviceId, Device>, look: (w: Want) => void, retell: (w: Want) => void): Unit[] {
  const units: Unit[] = [];
  const unit = (list: Want[], begun: boolean): void => {
    list.sort((a, b) => a.rank - b.rank || byAge(a.fact, b.fact));
    units.push({ wants: list, rank: list[0]!.rank, at: list.reduce((at, w) => Math.max(at, w.fact.at), 0), begun: begun || list.some((w) => w.need < w.fact.set.size) });
  };
  const folders = new Map<string, Fact[]>();
  for (const fact of facts.values()) {
    if (fact.input === undefined || fact.set.conflictOf) continue;
    const list = folders.get(fact.input);
    if (list) list.push(fact);
    else folders.set(fact.input, [fact]);
  }
  for (const w of wants) look(w);
  for (const [folder, all] of folders) {
    let whole: DataTogether | undefined; // most servers that want the folder want all of it
    for (const to of devices.values()) {
      const members: Fact[] = [];
      const missing: Want[] = [];
      let first = true;
      for (const fact of all) {
        const w = fact.wants[to.n];
        const copy = fact.copies[to.n];
        const here = copy !== undefined && !copy.gone;
        if (here) first = false;
        if (w ? !w.row && w.blocked?.never : !here) continue;
        members.push(fact);
        if (w) missing.push(w);
      }
      if (missing.length === 0 || (!first && !missing.some((w) => w.row?.together))) continue;
      let together: DataTogether | undefined;
      if (members.length > 1) {
        const full = members.length === all.length;
        const text = (): string => dataTogetherText(members.map((f) => f.set).sort((a, b) => cmpCodePoints(a.path, b.path)));
        together = (full && whole) || { id: sha256HexSync(text()), path: folder.slice(folder.indexOf("\n") + 1), count: members.length };
        if (full) whole = together;
      }
      for (const w of missing) if (w.row && !moves(w.row) && w.row.together && (!first || w.row.together !== together?.id)) retell(w);
      if (!first || !together) continue;
      for (const w of missing) w.together = together;
      unit(missing, missing.some((w) => w.row));
    }
  }
  for (const w of wants) if (!w.together) unit([w], false);
  return units;
}

/** Whether `need` bytes for these fit (§5.5); `beside`: beside what is on its way and what this plan has taken. */
function fits(room: Room, wants: Want[], need: Bytes, percent: number, beside: boolean): boolean {
  if (need === 0) return true;
  const { free, reserve, promised, trash, yields } = room.disk;
  // What came in part has its room promised already.
  const mine = wants.reduce((n, w) => n + (w.need < w.fact.set.size ? w.need : 0), 0);
  const used = Math.max(0, promised - room.promised - mine) + (beside ? room.coming + room.taken : 0);
  if (free + yields - reserve - used < need) return false;
  if (wants.some((w) => w.asked || (w.running && (!w.to.laptop || w.waits)))) return true;
  // A copy that a new version replaces goes to the trash.
  const old = (w: Want): PlanCopy | undefined => w.fact.copies[w.to.n];
  const replaced = wants.reduce((n, w) => n + (old(w)?.came && !old(w)?.gone ? w.fact.set.size : 0), 0);
  const most = Math.floor(((free + room.brought + trash) / 100) * percent);
  return room.brought - replaced + trash - yields + used + need <= most;
}
