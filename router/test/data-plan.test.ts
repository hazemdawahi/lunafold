// The planner of big files (contracts/data-moves.md §5, §6): a line for each rule, the same plan for every order of the same
// facts, and a week of a training with sleeps, cuts and full disks. Pure functions: no database and no clock.
import { describe, expect, it } from "vitest";
import type { DataDisk, DataReport, DataSet } from "../../contracts/ts/src/index.ts";
import { DEFAULTS, dataTogetherText } from "../../contracts/ts/src/index.ts";
import { plan } from "../src/control/data-plan.ts";
import type { PlanInput, PlanOutput, PlanTransfer } from "../src/control/data-seams.ts";
import { keyOf } from "../src/control/data-seams.ts";
import { sha256HexSync } from "../src/lib/sha256.ts";

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
const NOW = Date.UTC(2026, 11, 24, 12);
const S = "spc_a";

type Copies = Record<string, number | { v: number; came?: true; gone?: true; moves?: true }>;
interface SetUp extends Partial<Omit<DataSet, "path">> {
  /** Who has it. Absent: `home` has the current version. */
  on?: Copies;
  /** The file's own time, where its device said it. */
  made?: number;
}
type DeviceUp = Partial<Omit<PlanInput["devices"][number], "report">> & { report?: Partial<Omit<DataReport, "disks">> & { disks?: DataDisk[] } };
interface World extends Partial<Omit<PlanInput, "devices" | "sets" | "made" | "copies" | "transfers" | "limits" | "projects" | "starts" | "asks" | "failed" | "paces" | "left">> {
  devices?: Record<string, DeviceUp | null>;
  sets: Record<string, SetUp>;
  /** Root to the devices that want it; `!` behind one: a session runs there now; `~`: a start waits there. */
  projects?: Record<string, string[]>;
  /** `[<root> ]on <device> by <computer>`: a command that it started there an hour ago. */
  jobs?: string[];
  /** `<path> > <device>`: the owner asks. With ` by itself` behind it the server does. */
  asks?: string[];
  transfers?: (Partial<PlanTransfer> & Pick<PlanTransfer, "path" | "from" | "to">)[];
  failed?: (Partial<PlanInput["failed"][number]> & { path: string; to: string })[];
  paces?: (Partial<PlanInput["paces"][number]> & { path: string; to: string })[];
  left?: (Partial<PlanInput["left"][number]> & { path: string; to: string; left: number })[];
  limits?: Partial<PlanInput["limits"]>;
}

const disk = (d: Partial<DataDisk> = {}): DataDisk => ({ spaceIds: [S], free: 1000, total: 2000, reserve: 100, promised: 0, trash: 0, yields: 0, ...d });

/** `mac` has a key for `gpu` and `box`, `air` has none. `pc` is a third computer, where a line names it. A project at the root of the workspace, on `gpu`. */
function facts(w: World): PlanInput {
  const laptops = ["mac", "air", "pc"];
  const devices = ["mac", "air", "gpu", "box", "pc"].flatMap((deviceId) => {
    const up = w.devices?.[deviceId];
    if (up === null || (deviceId === "pc" && up === undefined)) return [];
    const reach = deviceId === "mac" ? ["gpu", "box"].map((id) => ({ deviceId: id, ownNetwork: false })) : [];
    const report = { disks: [disk()], reach, busy: [], costly: false, transfers: [], ...up?.report };
    return [{ deviceId, laptop: laptops.includes(deviceId), online: true, capable: true, spaces: [S], sent: 0, ...up, report }];
  });
  const sets: DataSet[] = Object.entries(w.sets).map(([path, { on: _, made: _m, ...s }]) => ({
    spaceId: S, path, kind: "file", version: 1, manifestId: sha256HexSync(`${path} ${s.version ?? 1}`), size: 10, files: 1,
    origin: s.home ?? "mac", home: "mac", changedAt: NOW - DAY, goneIn: 1, ...s,
  }));
  const copies = sets.flatMap((s) =>
    Object.entries(w.sets[s.path]!.on ?? { [s.home]: s.version }).map(([deviceId, c]) => {
      const { v, came = false, ...rest } = typeof c === "number" ? { v: c } : c;
      return { spaceId: S, path: s.path, deviceId, version: v, came, ...rest };
    }),
  );
  const version = (path: string) => sets.find((s) => s.path === path)?.version ?? 1;
  return {
    now: w.now ?? NOW,
    devices,
    projects: Object.entries(w.projects ?? { "": ["gpu"] }).map(([root, on]) => ({ spaceId: S, root, on: on.map((d) => ({ deviceId: d.replace(/[!~]/, ""), running: /[!~]$/.test(d), ...(d.endsWith("~") && { waits: true as const }) })) })),
    starts: (w.jobs ?? []).map((j) => {
      const [, root, device, by] = /^(?:(\S+) )?on (\S+) by (\S+)$/.exec(j)!;
      return { spaceId: S, root: root ?? "", device: device!, by: by!, since: NOW - HOUR };
    }),
    ...(w.pausedUntil !== undefined && { pausedUntil: w.pausedUntil }),
    sets,
    made: new Map(Object.entries(w.sets).flatMap(([path, s]) => (s.made === undefined ? [] : [[keyOf({ spaceId: S, path }), s.made] as const]))),
    copies,
    asks: (w.asks ?? []).map((a) => {
      const [path, to, by] = a.split(/ > | by /);
      return { spaceId: S, path: path!, to: to!, ...(by !== "itself" && { owner: true }) };
    }),
    transfers: (w.transfers ?? []).map((t, i) => ({ spaceId: S, transferId: `dtr_${i}`, version: version(t.path), background: true, state: "moving", ...t })),
    failed: (w.failed ?? []).map((f) => ({ spaceId: S, version: version(f.path), ...f })),
    paces: (w.paces ?? []).map((p) => ({ spaceId: S, kind: "file", at: NOW - HOUR, ...p })),
    left: (w.left ?? []).map((l) => ({ spaceId: S, version: version(l.path), ...l })),
    limits: { dataMinBytes: 5, machineSpaceMaxPercent: 40, dataResendMinMs: DAY, dataResultsDayBytes: 20, dataAutoOutboundMonthlyBytes: 1000, dataOutboundKeptPercent: 0, ...w.limits },
  };
}

/** `<path> <from>><to>`, with `front`, `with <folder>` and `pace <folder>`; `end <id>`; `<path> ><to> <why> <device>`. */
function words(o: PlanOutput): { start: string[]; end: string[]; waits: string[] } {
  return {
    start: o.start.map((s) => `${s.set.path} ${s.from}>${s.to}${s.background ? "" : " front"}${s.together ? ` with ${s.together.path} ${s.together.count}` : ""}${s.pace ? ` pace ${s.pace}` : ""}`),
    end: o.end,
    waits: o.waits.map((w) => `${w.path} >${w.to} ${w.why ?? "turn"}${w.device ? ` ${w.device}` : ""}`),
  };
}

interface Line extends World {
  rule: string;
  start?: string[];
  end?: string[];
  /** Absent: not looked at. */
  waits?: string[];
  next?: number | null;
}
const noAir = { air: null };
const noBox = { air: null, box: null };
const running = { "": ["gpu!"] };
const busy = (extra: DeviceUp = {}): DeviceUp => ({ ...extra, report: { ...extra.report, busy: [{ spaceId: S, root: "" }] } });
const together = (...paths: string[]): string => sha256HexSync(dataTogetherText(paths.map((path) => ({ path, manifestId: sha256HexSync(`${path} 1`) }))));
const JANUARY = Date.UTC(2027, 0, 1);
const through: DeviceUp = { relay: true };
/** Two computers with a way through the router, a third one, and no server. */
const two = { mac: through, air: through, gpu: null, box: null };
const three = { ...two, pc: through };
const onAir = { projects: { "": ["air~"] }, jobs: ["on air by mac"] };
const ran = { projects: { "": ["air"] }, jobs: ["on air by mac"] };
const made = { home: "air", changedAt: NOW - MIN };

const table: Record<string, Line[]> = {
  "who wants what": [
    { rule: "a server gets the data of a project in which a session was started there", devices: noAir, projects: { a: ["gpu"], b: [] }, sets: { "a/x.pt": {}, "b/y.pt": {}, "z.pt": {} }, start: ["a/x.pt mac>gpu"], waits: [] },
    { rule: "the innermost project counts, not one above it", devices: noAir, projects: { a: ["gpu"], "a/b": ["box"] }, sets: { "a/b/x.pt": {}, "a/bc/y.pt": {} }, start: ["a/b/x.pt mac>box", "a/bc/y.pt mac>gpu"], waits: [] },
    { rule: "a server gets nothing of a project that it only got a file of", devices: noAir, projects: {}, sets: { "x.pt": { version: 2, on: { mac: 2, gpu: { v: 1, came: true } } } }, start: [], waits: [] },
    { rule: "a computer gets everything of its workspaces", devices: noAir, projects: {}, sets: { "w/x.pt": { home: "gpu" }, "runs/y.pt": { home: "box" } }, start: ["runs/y.pt box>mac", "w/x.pt gpu>mac"], waits: [] },
    { rule: "but nothing of a workspace that it does not have", devices: { air: null, mac: { spaces: [] } }, projects: {}, sets: { "x.pt": { home: "gpu" } }, start: [], waits: [] },
    { rule: "what a server made in an input folder stays there", devices: noAir, projects: { "": ["gpu"] }, sets: { "data/x.npy": { home: "gpu" }, "Datasets/y.npy": { home: "gpu" } }, start: [], waits: [] },
    { rule: "until somebody asks", devices: noAir, sets: { "data/x.npy": { home: "gpu" }, "data/y.npy": { home: "gpu" } }, asks: ["data/x.npy > mac"], start: ["data/x.npy gpu>mac front"], waits: [] },
    { rule: "then it is as any other copy", devices: noAir, sets: { "data/x.npy": { home: "gpu", version: 2, on: { gpu: 2, mac: { v: 1, came: true } } } }, start: ["data/x.npy gpu>mac"] },
    { rule: "what a server changed in a folder from a computer comes back", devices: noAir, sets: { "data/x.npy": { origin: "mac", home: "gpu", version: 2, on: { gpu: 2, mac: 1 } } }, start: ["data/x.npy gpu>mac"] },
    { rule: "and what a computer changed there goes to the other computers", devices: { box: null, air: { report: { reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, sets: { "data/x.npy": { origin: "gpu", version: 2, on: { mac: 2, gpu: 2 } } }, start: ["data/x.npy gpu>air"] },
    { rule: "a conflict copy stays", devices: noAir, sets: { "x (conflict).pt": { home: "gpu", conflictOf: { path: "x.pt", deviceName: "gpu", at: 1 } } }, start: [], waits: [] },
    { rule: "until somebody asks for it", devices: noAir, sets: { "x (conflict).pt": { home: "gpu", conflictOf: { path: "x.pt", deviceName: "gpu", at: 1 } } }, asks: ["x (conflict).pt > mac"], start: ["x (conflict).pt gpu>mac front"] },
    { rule: "a server does not get back what it deleted", devices: noBox, sets: { "x.pt": { on: { mac: 1, gpu: { v: 1, gone: true } } } }, start: [], waits: [] },
    { rule: "but a newer version", devices: noBox, sets: { "x.pt": { version: 2, on: { mac: 2, gpu: { v: 1, gone: true } } } }, start: ["x.pt mac>gpu"] },
    { rule: "and what somebody asks for", devices: noBox, sets: { "x.pt": { on: { mac: 1, gpu: { v: 1, gone: true } } } }, asks: ["x.pt > gpu"], start: ["x.pt mac>gpu front"] },
    { rule: "a server that asks for itself gets nothing of a project that it does not have", devices: noBox, projects: { a: ["gpu"] }, sets: { "a/x.pt": { on: { mac: 1, gpu: { v: 1, gone: true } } }, "b/y.pt": {} }, asks: ["a/x.pt > gpu by itself", "b/y.pt > gpu by itself"], start: ["a/x.pt mac>gpu front"], waits: [] },
    { rule: "who met a conflict wants the version that it met: a computer, also of what a server got in an input folder", devices: noBox, sets: { "data/x.npy": { home: "gpu", on: { gpu: 1, mac: 0 } } }, start: ["data/x.npy gpu>mac"], waits: [] },
    { rule: "a server, also where it does not have the project", devices: noBox, projects: {}, sets: { "x.pt": { on: { mac: 1, gpu: 0 } } }, start: ["x.pt mac>gpu"], waits: [] },
    { rule: "a device without the capability gets nothing and gives nothing", devices: { ...noAir, gpu: { capable: false } }, projects: { "": ["gpu", "box"] }, sets: { "x.pt": {}, "y.pt": { home: "gpu" } }, start: ["x.pt mac>box"], waits: ["y.pt >box no_path", "y.pt >mac no_path"] },
  ],
  "from where": [
    { rule: "between two computers there is no path", devices: { box: null }, projects: {}, sets: { "x.pt": {} }, start: [], waits: ["x.pt >air no_path mac"], next: null },
    { rule: "nor between two servers", devices: { air: null, mac: null }, projects: { "": ["gpu", "box"] }, sets: { "x.pt": { home: "gpu" } }, start: [], waits: ["x.pt >box no_path gpu"] },
    { rule: "nor without a key", devices: { mac: null, box: null }, sets: { "x.pt": { home: "air" } }, start: [], waits: ["x.pt >gpu no_path air"] },
    { rule: "a device that sleeps keeps its path", devices: { ...noBox, mac: { online: false } }, sets: { "x.pt": {} }, start: [], waits: ["x.pt >gpu asleep mac"] },
    { rule: "also when it is the one that wants", devices: { ...noBox, gpu: { online: false } }, sets: { "x.pt": {} }, start: [], waits: ["x.pt >gpu asleep gpu"] },
    { rule: "of two that have it, the one that is there", devices: { box: null, mac: { online: false }, air: { report: { reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, sets: { "x.pt": { on: { mac: 1, air: 1 } } }, start: ["x.pt air>gpu"] },
    { rule: "and first the one in the server's own network", devices: { box: null, mac: { report: { reach: [{ deviceId: "gpu", ownNetwork: true }] } }, air: { report: { reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, sets: { "x.pt": { on: { mac: 1, air: 1 } } }, start: ["x.pt mac>gpu"] },
    { rule: "an old version is no source", devices: noAir, projects: { "": ["box"] }, sets: { "x.pt": { version: 2, home: "gpu", on: { mac: 1, gpu: 2 } } }, start: ["x.pt gpu>mac"], waits: ["x.pt >box no_path gpu"] },
    { rule: "a copy that only has to be renamed needs nothing and gives nothing", devices: noAir, projects: { "": ["gpu", "box"] }, sets: { "new.pt": { version: 2, home: "gpu", on: { gpu: 2, mac: { v: 1, moves: true } } } }, start: [], waits: ["new.pt >box no_path gpu"] },
  ],
  "a workspace that is paused on a device": [
    { rule: "takes nothing there", devices: { ...noBox, gpu: { report: { paused: [S] } } }, sets: { "x.pt": {} }, start: [], waits: ["x.pt >gpu paused gpu"], next: null },
    { rule: "and gives nothing", devices: { ...noBox, mac: { report: { reach: [{ deviceId: "gpu", ownNetwork: false }], paused: [S] } } }, sets: { "x.pt": {} }, asks: ["x.pt > gpu"], start: [], waits: ["x.pt >gpu paused mac"] },
    { rule: "also when the other one sleeps", devices: { ...noBox, gpu: { online: false, report: { paused: [S] } }, mac: { online: false } }, sets: { "x.pt": {} }, start: [], waits: ["x.pt >gpu paused gpu"] },
    { rule: "another device that has it gives it", devices: { box: null, mac: { report: { reach: [{ deviceId: "gpu", ownNetwork: false }], paused: [S] } }, air: { report: { reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, sets: { "x.pt": { on: { mac: 1, air: 1 } } }, start: ["x.pt air>gpu"], waits: [] },
    { rule: "what runs ends, also what the owner asked for", devices: { ...noBox, gpu: { report: { paused: [S] } } }, sets: { "x.pt": {} }, asks: ["x.pt > gpu"], transfers: [{ path: "x.pt", from: "mac", to: "gpu", background: false, asked: true }], end: ["dtr_0"], start: [], waits: ["x.pt >gpu paused gpu"] },
  ],
  "between two computers": [
    { rule: "a start gets the data of its project, in front", devices: two, ...onAir, sets: { "x.pt": {}, "data/y.bin": {} }, start: ["data/y.bin mac>air front"], waits: ["x.pt >air turn mac"], next: null },
    { rule: "also before the device asks for it", devices: two, projects: {}, jobs: ["on air by mac"], sets: { "x.pt": {} }, start: ["x.pt mac>air front"], waits: [] },
    { rule: "without one, nothing goes", devices: two, projects: {}, sets: { "x.pt": {} }, start: [], waits: ["x.pt >air no_path mac"] },
    { rule: "nor of another project", devices: two, projects: { a: ["air~"], b: [] }, jobs: ["a on air by mac"], sets: { "a/x.pt": {}, "b/y.pt": {}, "z.pt": {} }, start: ["a/x.pt mac>air front"], waits: ["b/y.pt >air no_path mac", "z.pt >air no_path mac"] },
    { rule: "nor with one that cannot pass it on", devices: { ...two, mac: {} }, ...onAir, sets: { "x.pt": {} }, start: [], waits: ["x.pt >air no_path mac"] },
    { rule: "nor the other way round", devices: two, ...onAir, sets: { "x.pt": { home: "air" }, "data/y.bin": { home: "air" } }, start: [], waits: ["data/y.bin >mac no_path air", "x.pt >mac no_path air"] },
    { rule: "a third computer that has it gives it too, and gets nothing", devices: three, ...onAir, sets: { "x.pt": { home: "pc" } }, start: ["x.pt pc>air front"], waits: ["x.pt >mac no_path pc"] },
    { rule: "a result goes to the computer that asked, and to no other", devices: three, ...ran, sets: { "runs/last.pt": made }, start: ["runs/last.pt air>mac"], waits: ["runs/last.pt >pc no_path air"] },
    { rule: "but not while something works there", devices: { ...two, air: busy(through) }, ...ran, sets: { "runs/last.pt": made }, start: [], waits: ["runs/last.pt >mac paced air"], next: null },
    { rule: "until the owner asks for it", devices: { ...two, air: busy(through) }, ...ran, sets: { "runs/last.pt": made }, asks: ["runs/last.pt > mac"], start: ["runs/last.pt air>mac front"], waits: [] },
    { rule: "an older one is none of this command", devices: two, ...ran, sets: { "runs/old.pt": { home: "air" } }, start: [], waits: ["runs/old.pt >mac no_path air"] },
    { rule: "nor is what it made in an input folder", devices: two, ...ran, sets: { "data/tokens.npy": made }, start: [], waits: ["data/tokens.npy >mac no_path air"] },
    { rule: "work in another project keeps nothing back", devices: { ...two, air: { relay: true, report: { busy: [{ spaceId: S, root: "b" }] } } }, projects: { a: ["air"], b: [] }, jobs: ["a on air by mac"], sets: { "a/runs/last.pt": made }, start: ["a/runs/last.pt air>mac"], waits: [] },
    { rule: "two devices get it one after the other", devices: three, projects: { "": ["air~", "pc~"] }, jobs: ["on air by mac", "on pc by mac"], sets: { "x.pt": {} }, start: ["x.pt mac>air front"], waits: ["x.pt >pc turn mac"] },
    { rule: "and the results of both come", devices: { ...three, mac: { ...through, report: {} } }, projects: { "": ["air", "pc"] }, jobs: ["on air by mac", "on pc by mac"], sets: { "runs/a.pt": { ...made, on: { air: 1, pc: 1 } }, "runs/b.pt": { ...made, home: "pc", changedAt: NOW, on: { air: 1, pc: 1 } } }, start: ["runs/b.pt pc>mac"], waits: ["runs/a.pt >mac turn air"] },
    { rule: "one goes at a time, whoever they are", devices: three, projects: { a: ["air~"], b: ["mac~"] }, jobs: ["a on air by mac", "b on mac by pc"], sets: { "a/x.pt": {}, "b/y.pt": { home: "pc" } }, transfers: [{ path: "b/y.pt", from: "pc", to: "mac", background: false }], start: [], end: [], waits: ["a/x.pt >air turn mac", "b/y.pt >air no_path pc", "a/x.pt >pc no_path mac"] },
    { rule: "a server with a straight path goes first", devices: { ...two, gpu: {}, air: { relay: true, report: { reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, ...onAir, sets: { "x.pt": { on: { mac: 1, gpu: 1 } } }, start: ["x.pt gpu>air front"], waits: [] },
    { rule: "the day is used up: nothing starts before the next", devices: two, ...onAir, pausedUntil: NOW + HOUR, sets: { "x.pt": {} }, start: [], waits: ["x.pt >air day mac"], next: NOW + HOUR },
    { rule: "also not what was asked for", devices: two, ...ran, pausedUntil: NOW + HOUR, sets: { "runs/last.pt": made }, asks: ["runs/last.pt > mac"], start: [], waits: ["runs/last.pt >mac day air"], next: NOW + HOUR },
    { rule: "and what runs ends", devices: two, ...onAir, pausedUntil: NOW + HOUR, sets: { "x.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "air", background: false }], start: [], end: ["dtr_0"], waits: ["x.pt >air day mac"], next: NOW + HOUR },
    { rule: "a server goes on that day", devices: { ...two, gpu: {}, air: { relay: true, report: { reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, ...onAir, pausedUntil: NOW + HOUR, sets: { "x.pt": { on: { mac: 1, gpu: 1 } } }, start: ["x.pt gpu>air front"], waits: [] },
    { rule: "that time is over", devices: two, ...onAir, pausedUntil: NOW, sets: { "x.pt": {} }, start: ["x.pt mac>air front"], waits: [], next: null },
    { rule: "what runs goes on", devices: two, ...onAir, sets: { "x.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "air", background: false }], start: [], end: [], waits: [] },
    { rule: "and ends with its command", devices: two, projects: {}, sets: { "x.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "air", background: false }], start: [], end: ["dtr_0"], waits: ["x.pt >air no_path mac"] },
    { rule: "a network that costs money", devices: { ...two, mac: { relay: true, report: { costly: true } } }, ...onAir, sets: { "x.pt": {} }, start: [], waits: ["x.pt >air costly mac"] },
    { rule: "a computer that sleeps keeps its way", devices: { ...two, mac: { relay: true, online: false } }, ...onAir, sets: { "x.pt": {} }, start: [], waits: ["x.pt >air asleep mac"] },
    { rule: "a start fills a disk up to the reserve", devices: { ...two, air: { relay: true, report: { disks: [disk({ free: 500 })] } } }, ...onAir, sets: { "x.pt": { size: 390 } }, start: ["x.pt mac>air front"], waits: [] },
    { rule: "and not further", devices: { ...two, air: { relay: true, report: { disks: [disk({ free: 500 })] } } }, ...onAir, sets: { "x.pt": { size: 410 } }, start: [], waits: ["x.pt >air no_room mac"] },
    { rule: "a result does not", devices: { ...two, mac: { relay: true, report: { disks: [disk({ free: 500 })] } } }, ...ran, sets: { "runs/last.pt": { ...made, size: 390 } }, start: [], waits: ["runs/last.pt >mac no_room air"] },
    { rule: "a result that lost its name to another device's comes too", devices: three, ...ran, sets: { "runs/last (conflict).pt": { ...made, conflictOf: { path: "runs/last.pt", deviceName: "air", at: 1 } } }, start: ["runs/last (conflict).pt air>mac"], waits: [] },
    { rule: "small files that both made in one folder meet before a start", devices: two, ...onAir, sets: { data: { kind: "pack", files: 9, home: "air", on: { air: 1, mac: 0 } } }, start: ["data air>mac"], waits: [] },
    { rule: "one file that both made does not", devices: two, ...onAir, sets: { "data/x.bin": { home: "air", on: { air: 1, mac: 0 } } }, start: [], waits: ["data/x.bin >mac no_path air"] },
  ],
  "in which order": [
    { rule: "git's own, then what was asked for, then the project of a session, then the newest", devices: { ...noBox, gpu: { report: { disks: [disk({ free: 9000 })] } } }, projects: { a: ["gpu!"], "": ["gpu"] },
      sets: { "new.pt": { changedAt: 9 }, "old.pt": { changedAt: 1 }, "a/run.pt": { changedAt: 2 }, "ask.pt": { changedAt: 3 }, "a/.git/lfs/objects/aa/bb/o": { changedAt: 0 } }, asks: ["ask.pt > gpu"],
      start: ["a/.git/lfs/objects/aa/bb/o mac>gpu front", "new.pt mac>gpu"], waits: ["a/run.pt >gpu turn mac", "ask.pt >gpu turn mac", "old.pt >gpu turn mac"] },
    { rule: "the newest by the file's own time, where one look found many", devices: noBox, sets: { "e1.pt": { changedAt: 7, made: 1 }, "e2.pt": { changedAt: 7, made: 3 }, "e3.pt": { changedAt: 8, made: 2 } }, start: ["e2.pt mac>gpu"], waits: ["e1.pt >gpu turn mac", "e3.pt >gpu turn mac"] },
    { rule: "what was asked for before a session's", devices: noBox, projects: { a: ["gpu!"] }, sets: { "a/x.pt": { changedAt: 9 }, "b.pt": { changedAt: 1 } }, asks: ["b.pt > gpu"], start: ["b.pt mac>gpu front"], waits: ["a/x.pt >gpu turn mac"] },
    { rule: "and what a server asked for itself", devices: noBox, projects: { a: ["gpu!"], b: ["gpu"] }, sets: { "a/x.pt": { changedAt: 9 }, "b/y.pt": { changedAt: 1 } }, asks: ["b/y.pt > gpu by itself"], start: ["b/y.pt mac>gpu front"], waits: ["a/x.pt >gpu turn mac"] },
    { rule: "what the owner asks for while it runs is told again", devices: noBox, projects: running, sets: { "x.pt": {}, "y.pt": {} }, asks: ["x.pt > gpu"], transfers: [{ path: "x.pt", from: "mac", to: "gpu", background: false }], end: ["dtr_0"], start: ["x.pt mac>gpu front"], waits: ["y.pt >gpu turn mac"] },
    { rule: "once", devices: noBox, sets: { "x.pt": {} }, asks: ["x.pt > gpu"], transfers: [{ path: "x.pt", from: "mac", to: "gpu", background: false, asked: true }], start: [], waits: [] },
    { rule: "and not what a server asks for", devices: noBox, sets: { "x.pt": {} }, asks: ["x.pt > gpu by itself"], transfers: [{ path: "x.pt", from: "mac", to: "gpu", background: false }], start: [], waits: [] },
    { rule: "one at a time on each connection, in both directions", devices: noBox, projects: running, sets: { "up.pt": {}, "up2.pt": {}, "down.pt": { home: "gpu", changedAt: 1 }, "down2.pt": { home: "gpu", changedAt: 2 } }, start: ["up.pt mac>gpu front", "down2.pt gpu>mac"], waits: ["up2.pt >gpu turn mac", "down.pt >mac turn gpu"] },
    { rule: "what runs has its connection", devices: noBox, sets: { "x.pt": {}, "y.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "gpu" }], start: [], waits: ["y.pt >gpu turn mac"] },
    { rule: "what is whole has left it", devices: noBox, sets: { "x.pt": {}, "y.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "gpu", state: "whole" }], start: ["y.pt mac>gpu"], waits: [] },
    { rule: "and what waits for a program too", devices: noBox, sets: { "x.pt": {}, "y.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "gpu", state: "later" }], start: ["y.pt mac>gpu"], waits: ["x.pt >gpu in_use mac"] },
    { rule: "another server has its own", devices: noAir, projects: { "": ["gpu", "box"] }, sets: { "x.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "gpu" }], start: ["x.pt mac>box"] },
    { rule: "what somebody waits for now goes on in front", devices: noBox, projects: running, sets: { "x.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "gpu" }], end: ["dtr_0"], start: ["x.pt mac>gpu front"] },
    { rule: "and leaves its connection to the next", devices: noBox, projects: { a: ["gpu!"], "": ["gpu"] }, sets: { "a/x.pt": {}, "y.pt": {} }, transfers: [{ path: "a/x.pt", from: "mac", to: "gpu" }], end: ["dtr_0"], start: ["a/x.pt mac>gpu front", "y.pt mac>gpu"] },
    { rule: "but not an older version, which could not go on", devices: noBox, projects: running, sets: { "x.pt": { version: 2 } }, transfers: [{ path: "x.pt", from: "mac", to: "gpu", version: 1 }], start: [], waits: [] },
    { rule: "when nothing else is there", devices: noBox, projects: running, sets: { "x.pt": {}, "y.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "gpu" }, { path: "y.pt", from: "mac", to: "gpu", background: false }], start: [], waits: [] },
  ],
  room: [
    { rule: "by itself up to 40 % of what is free", devices: noBox, sets: { "x.pt": { size: 400 } }, start: ["x.pt mac>gpu"] },
    { rule: "and no byte more", devices: noBox, sets: { "x.pt": { size: 401 } }, start: [], waits: ["x.pt >gpu no_room mac"], next: null },
    { rule: "what fits goes before what does not", devices: noBox, sets: { "x.pt": { size: 401, changedAt: 9 }, "y.pt": { size: 10, changedAt: 1 } }, start: ["y.pt mac>gpu"], waits: ["x.pt >gpu no_room mac"] },
    { rule: "with what it brought already", devices: noBox, sets: { "x.pt": { size: 200 }, "y.pt": { size: 300, on: { mac: 1, gpu: { v: 1, came: true } } } }, limits: { machineSpaceMaxPercent: 38 }, start: [], waits: ["x.pt >gpu no_room mac"] },
    { rule: "not with what was made there", devices: noBox, sets: { "x.pt": { size: 400 }, "y.pt": { size: 300, on: { mac: 1, gpu: 1 } } }, start: ["x.pt mac>gpu"] },
    { rule: "with the trash", devices: { ...noBox, gpu: { report: { disks: [disk({ trash: 200 })] } } }, sets: { "x.pt": { size: 300 } }, start: [], waits: ["x.pt >gpu no_room mac"] },
    { rule: "but for what of it gives way", devices: { ...noBox, gpu: { report: { disks: [disk({ trash: 200, yields: 200 })] } } }, sets: { "x.pt": { size: 300 } }, start: ["x.pt mac>gpu"] },
    { rule: "a new version takes the place of the old one", devices: noBox, sets: { "x.pt": { size: 400, version: 2, on: { mac: 2, gpu: { v: 1, came: true } } } }, start: ["x.pt mac>gpu"] },
    { rule: "what runs counts whole", devices: noAir, sets: { "x.pt": { size: 300 }, "y.pt": { size: 200, home: "mac" } }, projects: running, asks: [], transfers: [{ path: "x.pt", from: "mac", to: "gpu", background: false }], limits: { machineSpaceMaxPercent: 40 }, start: [], waits: ["y.pt >gpu turn mac"] },
    { rule: "down to the reserve for a session that runs there", devices: noBox, projects: running, sets: { "x.pt": { size: 900 } }, start: ["x.pt mac>gpu front"] },
    { rule: "and for what somebody asked for", devices: noBox, sets: { "x.pt": { size: 900 } }, asks: ["x.pt > gpu"], start: ["x.pt mac>gpu front"] },
    { rule: "not for a server that asks for itself", devices: noBox, sets: { "x.pt": { size: 401 } }, asks: ["x.pt > gpu by itself"], start: [], waits: ["x.pt >gpu no_room mac"] },
    { rule: "never below it", devices: noBox, projects: running, sets: { "x.pt": { size: 901 } }, asks: ["x.pt > gpu"], start: [], waits: ["x.pt >gpu no_room mac"] },
    { rule: "what is promised is taken", devices: { ...noBox, gpu: { report: { disks: [disk({ promised: 500 })] } } }, projects: running, sets: { "x.pt": { size: 500 } }, start: [], waits: ["x.pt >gpu no_room mac"] },
    { rule: "but not from what it was promised to", devices: { ...noBox, gpu: { report: { disks: [disk({ free: 500, promised: 350 })] } } }, projects: running, sets: { "x.pt": { size: 850 } }, left: [{ path: "x.pt", to: "gpu", left: 350 }], start: ["x.pt mac>gpu front"] },
    { rule: "what runs is not counted twice", devices: { ...noBox, gpu: { report: { disks: [disk({ promised: 400 })] } } }, sets: { "x.pt": { size: 400 }, "y.pt": { size: 450 } }, asks: ["y.pt > gpu"], transfers: [{ path: "x.pt", from: "mac", to: "gpu" }], start: ["y.pt mac>gpu front"] },
    { rule: "what this plan starts counts", devices: noBox, sets: { "x.pt": { size: 600 }, "y.pt": { size: 350 } }, asks: ["x.pt > gpu"], start: ["x.pt mac>gpu front"], waits: ["y.pt >gpu turn mac"] },
    { rule: "and what has come and is not in place", devices: { ...noBox, gpu: { report: { disks: [disk({ free: 600 })] } } }, sets: { "x.pt": { size: 400 }, "y.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "gpu", state: "whole" }], start: [], waits: ["y.pt >gpu no_room mac"] },
    { rule: "the trash gives way above the reserve", devices: { ...noBox, gpu: { report: { disks: [disk({ free: 300, trash: 700, yields: 700 })] } } }, projects: running, sets: { "x.pt": { size: 900 } }, start: ["x.pt mac>gpu front"] },
    { rule: "two workspaces on one disk share it", devices: { ...noBox, gpu: { report: { disks: [disk({ spaceIds: ["spc_b", S], promised: 400 })] } } }, sets: { "x.pt": { size: 10 } }, start: [], waits: ["x.pt >gpu no_room mac"] },
    { rule: "a device that has not said its room gets nothing yet", devices: { ...noBox, gpu: { report: { disks: [] } } }, sets: { "x.pt": {} }, start: [], waits: ["x.pt >gpu turn mac"] },
  ],
  "results come home": [
    { rule: "while the work goes on, the newest of each results folder", devices: { ...noBox, gpu: busy() }, sets: { "runs/a.pt": { home: "gpu", changedAt: 1 }, "runs/b.pt": { home: "gpu", changedAt: 2 }, "loose.pt": { home: "gpu", changedAt: 3 } }, start: ["runs/b.pt gpu>mac pace runs"], waits: ["loose.pt >mac paced gpu", "runs/a.pt >mac paced gpu"], next: null },
    { rule: "of each folder", devices: { ...noBox, gpu: busy() }, sets: { "ckpt/a.pt": { home: "gpu", changedAt: 1 }, "runs/b.pt": { home: "gpu", changedAt: 2 } }, start: ["runs/b.pt gpu>mac pace runs"], waits: ["ckpt/a.pt >mac turn gpu"] },
    { rule: "and its pack", devices: { ...noBox, gpu: busy() }, sets: { "runs/b.pt": { home: "gpu", changedAt: 2 }, runs: { kind: "pack", home: "gpu", changedAt: 1 } }, paces: [{ path: "runs", to: "mac" }], start: ["runs gpu>mac pace runs"], waits: ["runs/b.pt >mac paced gpu"], next: NOW - HOUR + DAY },
    { rule: "again after a day", devices: { ...noBox, gpu: busy() }, sets: { "runs/b.pt": { home: "gpu" } }, paces: [{ path: "runs", to: "mac", at: NOW - DAY }], start: ["runs/b.pt gpu>mac pace runs"] },
    { rule: "not while an earlier one is on its way", devices: { ...noBox, gpu: busy() }, sets: { "runs/a.pt": { home: "gpu", changedAt: 1 }, "runs/b.pt": { home: "gpu", changedAt: 2 } }, transfers: [{ path: "runs/a.pt", from: "gpu", to: "mac", state: "whole" }], start: [], waits: ["runs/b.pt >mac paced gpu"] },
    { rule: "a newest one that is here lets no older one through", devices: { ...noBox, gpu: busy() }, sets: { "runs/a.pt": { home: "gpu", changedAt: 1 }, "runs/b.pt": { home: "gpu", changedAt: 2, on: { gpu: 1, mac: 1 } } }, start: [], waits: ["runs/a.pt >mac paced gpu"] },
    { rule: "what is small at once", devices: { ...noBox, gpu: busy() }, sets: { "runs/log": { home: "gpu", size: 4 } }, paces: [{ path: "runs", to: "mac" }], start: ["runs/log gpu>mac"] },
    { rule: "and what somebody asked for", devices: { ...noBox, gpu: busy() }, sets: { "runs/a.pt": { home: "gpu" } }, paces: [{ path: "runs", to: "mac" }], asks: ["runs/a.pt > mac"], start: ["runs/a.pt gpu>mac front"] },
    { rule: "work in another project holds nothing back", devices: { ...noBox, gpu: { report: { busy: [{ spaceId: S, root: "b" }] } } }, projects: { a: ["gpu"], b: ["gpu"] }, sets: { "a/runs/a.pt": { home: "gpu" } }, paces: [{ path: "a/runs", to: "mac" }], start: ["a/runs/a.pt gpu>mac"] },
    { rule: "when it ends, everything", devices: noBox, sets: { "runs/a.pt": { home: "gpu", changedAt: 1 }, "runs/b.pt": { home: "gpu", changedAt: 2 }, "loose.pt": { home: "gpu", changedAt: 3 } }, paces: [{ path: "runs", to: "mac" }], start: ["loose.pt gpu>mac"], waits: ["runs/a.pt >mac turn gpu", "runs/b.pt >mac turn gpu"] },
    { rule: "small ones all come, also outside of a results folder", devices: { ...noBox, gpu: busy() }, sets: { "runs/log.txt": { home: "gpu", size: 4, changedAt: 2 }, "out.csv": { home: "gpu", size: 4, changedAt: 1 } }, start: ["runs/log.txt gpu>mac"], waits: ["out.csv >mac turn gpu"] },
    { rule: "as long as the share of the day has room", devices: { ...noBox, gpu: busy() }, sets: { "out.csv": { home: "gpu", size: 4 } }, paces: [{ path: "", to: "mac", kind: "small", at: NOW + (DAY * 16) / 20 }], start: ["out.csv gpu>mac"], waits: [] },
    { rule: "then they wait until there is enough of it again", devices: { ...noBox, gpu: busy() }, sets: { "out.csv": { home: "gpu", size: 4 } }, paces: [{ path: "", to: "mac", kind: "small", at: NOW + (DAY * 17) / 20 }], start: [], waits: ["out.csv >mac paced gpu"], next: NOW + DAY / 20 },
    { rule: "not when the work has ended", devices: noBox, sets: { "out.csv": { home: "gpu", size: 4 } }, paces: [{ path: "", to: "mac", kind: "small", at: NOW + DAY }], start: ["out.csv gpu>mac"], waits: [] },
    { rule: "two servers that work in one folder share its day", devices: { air: null, gpu: busy(), box: busy() }, sets: { "runs/a.pt": { home: "gpu", changedAt: 1 }, "runs/b.pt": { home: "box", changedAt: 2 } }, projects: { "": [] }, start: ["runs/b.pt box>mac pace runs"], waits: ["runs/a.pt >mac paced gpu"] },
  ],
  money: [
    { rule: "what leaves a server by itself stays below the limit of a month", devices: { ...noBox, gpu: { sent: 990 } }, sets: { "x.pt": { home: "gpu" } }, start: ["x.pt gpu>mac"] },
    { rule: "counted before it starts", devices: { ...noBox, gpu: { sent: 991 } }, sets: { "x.pt": { home: "gpu" } }, start: [], waits: ["x.pt >mac month_limit gpu"], next: JANUARY },
    { rule: "with what is left of it", devices: { ...noBox, gpu: { sent: 991 } }, sets: { "x.pt": { home: "gpu" } }, left: [{ path: "x.pt", to: "mac", left: 9 }], start: ["x.pt gpu>mac"] },
    { rule: "and with what is on its way", devices: { ...noBox, gpu: { sent: 985 } }, sets: { "x.pt": { home: "gpu" }, "y.pt": { home: "gpu" } }, asks: ["x.pt > mac"], transfers: [{ path: "x.pt", from: "gpu", to: "mac", background: false, asked: true }], start: [], waits: ["y.pt >mac month_limit gpu"] },
    { rule: "and with what this plan starts", devices: { box: null, gpu: { sent: 985 }, air: { report: { reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, sets: { "x.pt": { home: "gpu" } }, start: ["x.pt gpu>air"], waits: ["x.pt >mac month_limit gpu"] },
    { rule: "no limit in its own network", devices: { ...noBox, gpu: { sent: 5000 }, mac: { report: { reach: [{ deviceId: "gpu", ownNetwork: true }] } } }, sets: { "x.pt": { home: "gpu" } }, start: ["x.pt gpu>mac"] },
    { rule: "nor for what somebody asked for", devices: { ...noBox, gpu: { sent: 5000 } }, sets: { "x.pt": { home: "gpu" } }, asks: ["x.pt > mac"], start: ["x.pt gpu>mac front"] },
    { rule: "nor for what goes to a server", devices: { ...noBox, gpu: { sent: 5000 } }, sets: { "x.pt": {} }, start: ["x.pt mac>gpu"] },
    { rule: "a part of the month is kept while a project works", devices: { ...noBox, gpu: { ...busy(), sent: 795 } }, limits: { dataOutboundKeptPercent: 20 }, sets: { "runs/a.pt": { home: "gpu" } }, start: [], waits: ["runs/a.pt >mac paced gpu"], next: JANUARY },
    { rule: "also of one that runs", devices: { ...noBox, gpu: { ...busy(), sent: 795 } }, limits: { dataOutboundKeptPercent: 20 }, sets: { "runs/a.pt": { home: "gpu" } }, transfers: [{ path: "runs/a.pt", from: "gpu", to: "mac" }], left: [{ path: "runs/a.pt", to: "mac", left: 6 }], end: ["dtr_0"], start: [], waits: ["runs/a.pt >mac paced gpu"] },
    { rule: "for what it has at the end", devices: { ...noBox, gpu: { sent: 795 } }, limits: { dataOutboundKeptPercent: 20 }, sets: { "runs/a.pt": { home: "gpu" } }, start: ["runs/a.pt gpu>mac"], waits: [] },
    { rule: "one that runs ends at the limit", devices: { ...noBox, gpu: { sent: 1000 } }, sets: { "x.pt": { home: "gpu" } }, transfers: [{ path: "x.pt", from: "gpu", to: "mac" }], end: ["dtr_0"], start: [], waits: ["x.pt >mac month_limit gpu"] },
    { rule: "a network that costs money", devices: { ...noBox, mac: { report: { costly: true, reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, sets: { "x.pt": {}, "y.pt": { home: "gpu" }, "z.pt": {} }, asks: ["z.pt > gpu"], start: ["z.pt mac>gpu front"], waits: ["x.pt >gpu costly mac", "y.pt >mac costly gpu"] },
    { rule: "ends what runs, but for what somebody asked for", devices: { ...noBox, mac: { report: { costly: true, reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, sets: { "x.pt": {}, "z.pt": {} }, asks: ["z.pt > gpu"], transfers: [{ path: "x.pt", from: "mac", to: "gpu" }, { path: "z.pt", from: "mac", to: "gpu", background: false, asked: true }], end: ["dtr_0"], start: [], waits: ["x.pt >gpu costly mac"] },
    { rule: "and for a server that asks for itself", devices: { ...noBox, mac: { report: { costly: true, reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, sets: { "x.pt": {} }, asks: ["x.pt > gpu by itself"], transfers: [{ path: "x.pt", from: "mac", to: "gpu", background: false }], end: ["dtr_0"], start: [], waits: ["x.pt >gpu costly mac"] },
    { rule: "and a session waits as well", devices: { ...noBox, mac: { report: { costly: true, reach: [{ deviceId: "gpu", ownNetwork: false }] } } }, projects: running, sets: { "x.pt": {} }, start: [], waits: ["x.pt >gpu costly mac"] },
  ],
  "never twice": [
    { rule: "nothing to a device that has it", devices: noBox, sets: { "x.pt": { on: { mac: 1, gpu: 1 } } }, asks: ["x.pt > gpu"], start: [], waits: [] },
    { rule: "and what still runs there ends", devices: noBox, sets: { "x.pt": { on: { mac: 1, gpu: 1 } } }, transfers: [{ path: "x.pt", from: "mac", to: "gpu" }], end: ["dtr_0"], start: [], waits: [] },
    { rule: "no second one of what runs", devices: { box: null, air: { report: { reach: [{ deviceId: "gpu", ownNetwork: true }] } } }, sets: { "x.pt": { on: { mac: 1, air: 1 } } }, transfers: [{ path: "x.pt", from: "mac", to: "gpu" }], start: [], waits: [] },
    { rule: "a newer version does not end the one on its way", devices: noBox, sets: { "x.pt": { version: 2 } }, transfers: [{ path: "x.pt", from: "mac", to: "gpu", version: 1 }], start: [], waits: [] },
    { rule: "a delete or a move does", devices: noBox, sets: { "new.pt": { on: { mac: 1, gpu: 1 } } }, transfers: [{ path: "x.pt", from: "mac", to: "gpu" }], end: ["dtr_0"], start: [], waits: [] },
    { rule: "and a device that is gone", devices: { ...noBox, gpu: null }, sets: { "x.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "gpu" }], end: ["dtr_0"], start: [], waits: [] },
    { rule: "a sleep does not", devices: { ...noBox, mac: { online: false } }, sets: { "x.pt": {} }, transfers: [{ path: "x.pt", from: "mac", to: "gpu" }], start: [], waits: [] },
    { rule: "one that failed waits its time", devices: noBox, sets: { "x.pt": {} }, failed: [{ path: "x.pt", to: "gpu", againAt: NOW + 5 }], start: [], waits: ["x.pt >gpu turn mac"], next: NOW + 5 },
    { rule: "also when somebody asked for it", devices: noBox, sets: { "x.pt": {} }, asks: ["x.pt > gpu"], failed: [{ path: "x.pt", to: "gpu", againAt: NOW + 5 }], start: [] },
    { rule: "and goes on then", devices: noBox, sets: { "x.pt": {} }, failed: [{ path: "x.pt", to: "gpu", againAt: NOW }], start: ["x.pt mac>gpu"], next: null },
    { rule: "one that the ledger refused waits for room", devices: noBox, sets: { "x.pt": {} }, failed: [{ path: "x.pt", to: "gpu", why: "no_room" }], start: [], waits: ["x.pt >gpu no_room mac"], next: null },
    { rule: "one that is refused for ever waits for a new version", devices: noBox, sets: { "x.pt": { version: 2 } }, failed: [{ path: "x.pt", to: "gpu", version: 1 }], start: ["x.pt mac>gpu"] },
  ],
  "a folder that appears whole": [
    { rule: "its pack and its files come together, whatever else is newer", devices: noBox, sets: { "data/a.npy": { changedAt: 3 }, data: { kind: "pack", changedAt: 1 }, "other.pt": { changedAt: 2 } }, start: ["data/a.npy mac>gpu with data 2"], waits: ["data >gpu turn mac", "other.pt >gpu turn mac"] },
    { rule: "one alone is as any other", devices: noBox, sets: { "data/a.npy": {} }, start: ["data/a.npy mac>gpu"] },
    { rule: "only the first time", devices: noBox, sets: { "data/a.npy": { version: 2, on: { mac: 2, gpu: 1 } }, "data/b.npy": {} }, start: ["data/a.npy mac>gpu"], waits: ["data/b.npy >gpu turn mac"] },
    { rule: "none of it when it does not fit as a whole", devices: noBox, sets: { "data/a.npy": { size: 300 }, "data/b.npy": { size: 300 }, "small.pt": { changedAt: 1 } }, start: ["small.pt mac>gpu"], waits: ["data/a.npy >gpu no_room mac", "data/b.npy >gpu no_room mac"] },
    { rule: "what is whole of it takes no room a second time", devices: { ...noBox, gpu: { report: { disks: [disk({ free: 500 })] } } }, projects: running, sets: { "data/a.npy": { size: 500 }, "data/b.npy": { size: 400 } }, transfers: [{ path: "data/a.npy", from: "mac", to: "gpu", state: "whole", together: together("data/a.npy", "data/b.npy") }], start: ["data/b.npy mac>gpu front with data 2"], end: [], waits: [] },
    { rule: "what has begun keeps its room before a newer one", devices: noBox, sets: { "data/a.npy": { size: 200 }, "data/b.npy": { size: 200 }, "new.pt": { size: 100, changedAt: NOW } }, transfers: [{ path: "data/a.npy", from: "mac", to: "gpu", together: together("data/a.npy", "data/b.npy") }], start: [], waits: ["data/b.npy >gpu turn mac", "new.pt >gpu turn mac"] },
    { rule: "what is whole is told again when another member changed", devices: noBox, sets: { "data/a.npy": {}, "data/b.npy": { version: 2 } }, transfers: [{ path: "data/a.npy", from: "mac", to: "gpu", state: "whole", together: together("data/a.npy", "data/b.npy") }], end: ["dtr_0"], start: ["data/a.npy mac>gpu with data 2"], waits: ["data/b.npy >gpu turn mac"] },
    { rule: "and needs no room for it", devices: { ...noBox, gpu: { report: { disks: [disk({ free: 150 })] } } }, projects: running, sets: { "data/a.npy": { size: 500 }, "data/b.npy": { version: 2, size: 50 } }, transfers: [{ path: "data/a.npy", from: "mac", to: "gpu", state: "whole", together: together("data/a.npy", "data/b.npy") }], end: ["dtr_0"], start: ["data/a.npy mac>gpu front with data 2"] },
    { rule: "not even on a full disk", devices: { ...noBox, gpu: { report: { disks: [disk({ free: 50 })] } } }, sets: { "data/a.npy": {}, "data/b.npy": {} }, transfers: ["data/a.npy", "data/b.npy"].map((path) => ({ path, from: "mac", to: "gpu", state: "whole" as const, together: "of an older list" })), end: ["dtr_0", "dtr_1"], start: ["data/a.npy mac>gpu with data 2"] },
    { rule: "and when a part of the folder is in place, since it would wait for ever", devices: noBox, sets: { "data/a.npy": {}, "data/b.npy": { on: { mac: 1, gpu: { v: 1, came: true } } } }, transfers: [{ path: "data/a.npy", from: "mac", to: "gpu", state: "whole", together: together("data/a.npy", "data/b.npy") }], end: ["dtr_0"], start: ["data/a.npy mac>gpu"], waits: [] },
    { rule: "what waits for a program is told again as well when another member changed", devices: noBox, sets: { "data/a.npy": {}, "data/b.npy": { version: 2 } }, transfers: [{ path: "data/a.npy", from: "mac", to: "gpu", state: "later", together: together("data/a.npy", "data/b.npy") }], end: ["dtr_0"], start: ["data/a.npy mac>gpu with data 2"], waits: ["data/b.npy >gpu turn mac"] },
    { rule: "when the owner deleted the other one", devices: noBox, sets: { "data/a.npy": {} }, transfers: ["data/a.npy", "data/b.npy"].map((path) => ({ path, from: "mac", to: "gpu", state: "later" as const, together: together("data/a.npy", "data/b.npy") })), end: ["dtr_0", "dtr_1"], start: ["data/a.npy mac>gpu"], waits: [] },
    { rule: "and when a part of the folder is in place", devices: noBox, sets: { "data/a.npy": {}, "data/b.npy": { on: { mac: 1, gpu: { v: 1, came: true } } } }, transfers: [{ path: "data/a.npy", from: "mac", to: "gpu", state: "later", together: together("data/a.npy", "data/b.npy") }], end: ["dtr_0"], start: ["data/a.npy mac>gpu"], waits: [] },
    { rule: "else it waits on", devices: noBox, sets: { "data/a.npy": {}, "data/b.npy": {} }, transfers: ["data/a.npy", "data/b.npy"].map((path) => ({ path, from: "mac", to: "gpu", state: "later" as const, together: together("data/a.npy", "data/b.npy") })), end: [], start: [], waits: ["data/a.npy >gpu in_use mac", "data/b.npy >gpu in_use mac"] },
    { rule: "but not one that is being placed", devices: noBox, sets: { "data/a.npy": {}, "data/b.npy": { on: { mac: 1, gpu: { v: 1, came: true } } } }, transfers: [{ path: "data/a.npy", from: "mac", to: "gpu", state: "whole" }], end: [], start: [], waits: [] },
    { rule: "a file that no path can bring does not hold it up", devices: noAir, sets: { "data/a.npy": {}, "data/b.npy": {}, "data/c.npy": { home: "box" } }, start: ["data/a.npy mac>gpu with data 2"], waits: ["data/b.npy >gpu turn mac", "data/c.npy >gpu no_path box"] },
    { rule: "a conflict copy is none of it", devices: noBox, sets: { "data/a.npy": {}, "data/b.npy": {}, "data/b (conflict).npy": { conflictOf: { path: "data/b.npy", deviceName: "mac", at: 1 } } }, start: ["data/a.npy mac>gpu with data 2"], waits: ["data/b.npy >gpu turn mac"] },
  ],
};

for (const [part, lines] of Object.entries(table)) {
  describe(part, () => {
    for (const { rule, start, end, waits, next, ...world } of lines) {
      it(rule, () => {
        const f = facts(world);
        const out = plan(f);
        const got = words(out);
        for (const s of out.start) expect(s.asked === true).toBe(f.asks.some((a) => a.owner && a.path === s.set.path && a.to === s.to));
        expect(got.start).toEqual(start ?? []);
        expect(got.end).toEqual(end ?? []);
        if (waits) expect(got.waits).toEqual(waits);
        if (next !== undefined) expect(out.next).toBe(next);
      });
    }
  });
}

it("names a folder by its members in the order of their bytes", () => {
  const sets = { "data/\u{1f600}.npy": {}, "data/\uff5e.npy": {}, "data/a.npy": {} };
  const [first] = plan(facts({ devices: noBox, sets })).start;
  expect(first!.together).toEqual({ id: together("data/a.npy", "data/\uff5e.npy", "data/\u{1f600}.npy"), path: "data", count: 3 });
});

// -- the same facts, the same plan --------------------------------------------------------------------------------------

/** mulberry32 */
function random(seed: number) {
  let a = seed;
  const next = (): number => {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
  const below = (n: number): number => Math.floor(next() * n);
  return { chance: (p: number) => next() < p, below, shuffled: <T>(list: T[]): T[] => list.map((x) => [next(), x] as const).sort((x, y) => x[0] - y[0]).map(([, x]) => x) };
}
const frozen = <T>(x: T): T => {
  if (typeof x === "object" && x !== null) Object.values(Object.freeze(x)).forEach(frozen);
  return x;
};
const mixed = (r: ReturnType<typeof random>, f: PlanInput): PlanInput => {
  const lists = Object.fromEntries(Object.entries(f).map(([k, v]) => [k, Array.isArray(v) ? r.shuffled(v) : v])) as unknown as PlanInput;
  return { ...lists, devices: lists.devices.map((d) => ({ ...d, spaces: r.shuffled(d.spaces) })), projects: lists.projects.map((p) => ({ ...p, on: r.shuffled(p.on) })) };
};

it("gives the same plan for every order of its lists, and changes nothing of them", () => {
  const r = random(1);
  for (const { rule, start: _s, end: _e, waits: _w, next: _n, ...world } of Object.values(table).flat()) {
    const f = frozen(facts(world));
    const once = plan(f);
    for (let i = 0; i < 5; i++) expect(plan(mixed(r, f)), rule).toEqual(once);
  }
});

// -- a week -------------------------------------------------------------------------------------------------------------

const GB = 1e9;
const TICK = 30 * MIN;

interface SimDevice {
  id: string;
  laptop: boolean;
  online: boolean;
  costly: boolean;
  /** Without what Lunafold brought or keeps. */
  free: number;
  trash: number;
  sent: number;
}

/** A small Lunafold around the planner: the hub's rows, the disks and the lines. It checks each plan before it does it. */
class Sim {
  readonly r: ReturnType<typeof random>;
  now = Date.UTC(2026, 10, 27);
  readonly devices: Record<string, SimDevice>;
  readonly sets = new Map<string, DataSet>();
  /** By `<device> <path>`. */
  readonly copies = new Map<string, PlanInput["copies"][number]>();
  readonly rows = new Map<string, PlanTransfer & { pace?: string }>();
  readonly left = new Map<string, number>();
  readonly tries = new Map<string, { againAt: number; n: number; version: number; why?: "no_room" }>();
  readonly paces = new Map<string, PlanInput["paces"][number]>();
  readonly asks = new Set<string>();
  /** What a server asked for itself. */
  readonly wishes = new Set(["gpu other/weights/w.safetensors"]);
  /** Bytes over the line, by `<device> <path> <version>`. */
  readonly moved = new Map<string, number>();
  readonly arrived = new Set<string>();
  running = true;
  job = true;
  id = 0;
  plans = 0;
  last!: PlanOutput;
  /** Bytes in a millisecond, from half a megabyte a second to sixteen. */
  readonly speed: number;
  readonly limits: PlanInput["limits"];

  readonly seed: number;

  constructor(seed: number) {
    this.seed = seed;
    this.r = random(seed);
    this.speed = 500 * 2 ** this.r.below(6);
    const { dataMinBytes, machineSpaceMaxPercent, dataResendMinMs, dataResultsDayBytes, dataAutoOutboundMonthlyBytes, dataOutboundKeptPercent } = DEFAULTS;
    this.limits = { dataMinBytes, machineSpaceMaxPercent, dataResendMinMs, dataResultsDayBytes, dataOutboundKeptPercent, dataAutoOutboundMonthlyBytes: seed % 2 ? dataAutoOutboundMonthlyBytes : 12 * GB };
    const device = (id: string, laptop: boolean): SimDevice => ({ id, laptop, online: true, costly: false, free: (100 + this.r.below(900)) * GB, trash: 0, sent: 0 });
    this.devices = { mac: device("mac", true), air: device("air", true), gpu: device("gpu", false), box: device("box", false) };
    for (let i = 0; i < 3; i++) this.make("mac", `train/data/part-${i}.npy`, (1 + this.r.below(12)) * GB);
    this.make("mac", "train/data", 200e6, "pack");
    this.make("mac", "other/weights/w.safetensors", (1 + this.r.below(20)) * GB);
    this.make("air", "train/weights/air.bin", 2 * GB);
    this.make("gpu", "train/datasets/fetched.bin", 30 * GB);
  }

  put(id: string, path: string, version: number, came: boolean, gone?: true): void {
    this.copies.set(`${id} ${path}`, { spaceId: S, path, deviceId: id, version, came, ...(gone && { gone }) });
  }
  has = (id: string, path: string): boolean => {
    const c = this.copies.get(`${id} ${path}`);
    return c !== undefined && !c.gone && c.version === this.sets.get(path)?.version;
  };
  make(home: string, path: string, size: number, kind: DataSet["kind"] = "file"): void {
    const old = this.sets.get(path);
    const version = (old?.version ?? 0) + 1;
    this.sets.set(path, { spaceId: S, path, kind, version, manifestId: sha256HexSync(`${path} ${version}`), size, files: 1, origin: old?.origin ?? home, home, changedAt: this.now, goneIn: 1 });
    this.put(home, path, version, false);
    this.tries.forEach((_, key) => key.endsWith(` ${path}`) && this.tries.delete(key));
  }
  /** A training clears a checkpoint: its copy goes, and the record when nobody else has one. */
  clear(path: string): void {
    this.put("gpu", path, this.sets.get(path)!.version, false, true);
    if (![...this.copies.values()].some((c) => c.path === path && !c.gone)) this.sets.delete(path);
  }
  brought = (id: string): number => [...this.copies.values()].reduce((n, c) => n + (c.deviceId === id && c.came && !c.gone ? (this.sets.get(c.path)?.size ?? 0) : 0), 0);
  leftOf = (t: { to: string; path: string; version: number }): number => this.left.get(`${t.to} ${t.path} ${t.version}`) ?? this.sets.get(t.path)?.size ?? 0;
  /** When the share that small results have of a day is whole again. */
  shareAt = (to: string, project: string): number => Math.max(this.now, this.paces.get(`${to} ${project} small`)?.at ?? 0);
  reserve = 60 * GB;

  facts(): PlanInput {
    const rows = [...this.rows.values()];
    return {
      now: this.now,
      devices: Object.values(this.devices).map((d) => ({
        deviceId: d.id, laptop: d.laptop, online: d.online, capable: true, spaces: [S], sent: d.sent,
        report: {
          disks: [{ spaceIds: [S], free: d.free, total: 1000 * GB, reserve: this.reserve, trash: d.trash, yields: d.trash,
            promised: rows.reduce((n, t) => n + (t.to === d.id && t.state === "moving" ? this.leftOf(t) : 0), 0) } as DataDisk],
          reach: d.id === "mac" ? ["gpu", "box"].map((deviceId) => ({ deviceId, ownNetwork: this.seed % 3 === 0 })) : [],
          busy: d.id === "gpu" && this.job ? [{ spaceId: S, root: "train" }] : [],
          costly: d.costly,
          transfers: [],
        },
      })),
      projects: [{ spaceId: S, root: "train", on: [{ deviceId: "gpu", running: this.running }] }, { spaceId: S, root: "other", on: [{ deviceId: "box", running: false }] }],
      sets: [...this.sets.values()],
      copies: [...this.copies.values()].filter((c) => this.sets.has(c.path)),
      asks: [this.asks, this.wishes].flatMap((list, i) => [...list].map((a) => ({ spaceId: S, to: a.split(" ")[0]!, path: a.split(" ")[1]!, ...(i === 0 && { owner: true as const }) }))),
      transfers: rows.map(({ pace: _p, ...t }) => t),
      failed: [...this.tries].map(([key, f]) => ({ spaceId: S, to: key.split(" ")[0]!, path: key.split(" ")[1]!, version: f.version, againAt: f.againAt, ...(f.why && { why: f.why }) })),
      paces: [...this.paces.values()],
      left: [...this.left].map(([key, left]) => ({ spaceId: S, to: key.split(" ")[0]!, path: key.split(" ")[1]!, version: Number(key.split(" ")[2]), left })),
      limits: this.limits,
    };
  }

  /** Plans, checks the plan and does it. */
  plan(): void {
    this.plans++;
    const out = (this.last = plan(this.facts()));
    const say = `seed ${this.seed}, ${new Date(this.now).toISOString()}`;
    for (const id of out.end) if (!this.rows.delete(id)) throw new Error(`${say}: ended ${id}, which is none`);
    for (const s of out.start) {
      const { path, version, size } = s.set;
      const from = this.devices[s.from]!;
      const to = this.devices[s.to]!;
      const asked = this.asks.has(`${s.to} ${path}`);
      const wrong = (what: string) => new Error(`${say}: ${path} ${s.from}>${s.to}: ${what}`);
      if (!this.has(s.from, path) || this.has(s.to, path)) throw wrong("has it, or has it not");
      if (!from.online || !to.online || from.laptop === to.laptop || from.id === "air" || to.id === "air") throw wrong("no path");
      if ([...this.rows.values()].some((t) => t.to === s.to && t.path === path)) throw wrong("on its way already");
      if (this.tries.has(`${s.to} ${path}`) && this.tries.get(`${s.to} ${path}`)!.againAt > this.now) throw wrong("too early after it failed");
      if (!asked && this.devices.mac!.costly) throw wrong("costly");
      if (s.asked !== (asked || undefined)) throw wrong("who asked for it");
      if (s.to === "gpu" && !path.startsWith("train/")) throw wrong("of no project of the server");
      const more = asked || (s.to === "gpu" && this.running);
      if (s.background === (more || this.wishes.has(`${s.to} ${path}`))) throw wrong("on the wrong connection");
      const small = size < this.limits.dataMinBytes;
      if (s.pace && !small && (this.paces.get(`${s.to} ${s.pace}`)?.at ?? -Infinity) + DAY > this.now) throw wrong("not a day later");
      if (s.pace && small && ((this.shareAt(s.to, s.pace) - this.now) / DAY) * this.limits.dataResultsDayBytes + size > this.limits.dataResultsDayBytes) throw wrong("more than its share of a day");
      if (s.pace && !small && [...this.rows.values()].some((t) => t.pace === s.pace && t.to === s.to)) throw wrong("a second one of the folder");
      const need = this.leftOf({ to: s.to, path, version });
      const coming = [...this.rows.values()].reduce((n, t) => n + (t.to === s.to ? this.leftOf(t) : 0), 0);
      if (need > 0 && to.free + to.trash - this.reserve - coming < need) throw wrong("below the reserve");
      if (need > 0 && !more) {
        const here = this.brought(s.to) + [...this.rows.values()].reduce((n, t) => n + (t.to === s.to ? this.sets.get(t.path)!.size - this.leftOf(t) : 0), 0);
        const old = this.copies.get(`${s.to} ${path}`);
        const after = here - (old?.came && !old.gone ? size : 0) + coming + need;
        if (after > 0.4 * (to.free + here + to.trash) + 1) throw wrong("over 40 %");
      }
      const id = `dtr_${String(++this.id).padStart(6, "0")}`;
      this.rows.set(id, { transferId: id, spaceId: S, path, version, from: s.from, to: s.to, background: s.background, ...(asked && { asked }), ...(s.together && { together: s.together.id }), ...(s.pace && { pace: s.pace }) });
    }
    // Who waits for a turn has somebody before it, or failed a moment ago.
    if (this.rows.size === 0) for (const w of out.waits) if (!w.why && !this.tries.has(`${w.to} ${w.path}`)) throw new Error(`${say}: ${w.path} >${w.to} waits for nothing`);
    const lines = [...this.rows.values()].filter((t) => t.state === undefined || t.state === "moving").map((t) => `${[t.from, t.to].sort()} ${t.background}`);
    if (new Set(lines).size !== lines.length) throw new Error(`${say}: two on one connection: ${lines}`);
  }

  /** The bytes of `ms`. What nobody asked for goes first, so that the limit of a month is looked at before the rest. */
  move(ms: number, cuts: number): void {
    for (const t of [...this.rows.values()].sort((a, b) => Number(a.asked ?? 0) - Number(b.asked ?? 0))) {
      const to = this.devices[t.to]!;
      const from = this.devices[t.from]!;
      const key = `${t.to} ${t.path} ${t.version}`;
      if (t.state === "whole" || !from.online || !to.online) continue;
      t.state = "moving";
      const left = this.leftOf(t);
      if (this.r.chance(cuts)) {
        this.fail(t);
        continue;
      }
      const n = Math.min(left, ms * this.speed);
      if (to.free + to.trash - this.reserve < n) {
        this.fail(t, "no_room");
        continue;
      }
      if (!from.laptop && this.seed % 3 !== 0) {
        if (!t.asked && from.sent + n > this.limits.dataAutoOutboundMonthlyBytes) throw new Error(`seed ${this.seed}: over the limit of the month`);
        from.sent += n;
      }
      const freed = Math.max(0, n - (to.free - this.reserve));
      to.trash -= freed;
      to.free += freed - n;
      this.moved.set(key, (this.moved.get(key) ?? 0) + n);
      this.left.set(key, left - n);
      if (left - n > 0) continue;
      const { kind, size } = this.sets.get(t.path)!;
      if (t.pace && size < this.limits.dataMinBytes) {
        this.paces.set(`${t.to} ${t.pace} small`, { spaceId: S, path: t.pace, to: t.to, kind: "small", at: this.shareAt(t.to, t.pace) + (DAY * size) / this.limits.dataResultsDayBytes });
      } else if (t.pace) this.paces.set(`${t.to} ${t.pace}`, { spaceId: S, path: t.pace, to: t.to, kind, at: this.now });
      t.state = "whole";
      const folder = [...this.rows.values()].filter((o) => t.together !== undefined && o.to === t.to && o.together === t.together);
      // The members of a folder wait for each other.
      const count = [...this.sets.values()].filter((s) => s.path === "train/data" || s.path.startsWith("train/data/")).length;
      if (t.together !== undefined && folder.filter((o) => o.state === "whole").length < count) continue;
      for (const o of t.together === undefined ? [t] : folder) this.place(o);
    }
  }
  place(t: PlanTransfer): void {
    const key = `${t.to} ${t.path} ${t.version}`;
    if (this.arrived.has(key)) throw new Error(`seed ${this.seed}: ${key} came twice`);
    this.arrived.add(key);
    const old = this.copies.get(`${t.to} ${t.path}`);
    if (old && !old.gone) this.devices[t.to]!.trash += this.sets.get(t.path)!.size;
    this.put(t.to, t.path, t.version, true);
    this.rows.delete(t.transferId);
    this.tries.delete(`${t.to} ${t.path}`);
    if (this.has(t.to, t.path)) for (const list of [this.asks, this.wishes]) list.delete(`${t.to} ${t.path}`);
  }
  fail(t: PlanTransfer, why?: "no_room"): void {
    this.rows.delete(t.transferId);
    const n = (this.tries.get(`${t.to} ${t.path}`)?.n ?? 0) + 1;
    this.tries.set(`${t.to} ${t.path}`, { n, version: t.version, againAt: this.now + Math.min(HOUR, MIN * 2 ** n), ...(why && { why }) });
  }
  tick(ms: number, cuts = 0): void {
    this.plan();
    this.move(ms, cuts);
    this.goTo(this.now + ms);
  }
  goTo(at: number): void {
    if (new Date(this.now).getUTCMonth() !== new Date(at).getUTCMonth()) for (const d of Object.values(this.devices)) d.sent = 0;
    this.now = at;
  }
}

function week(seed: number): Sim {
  const sim = new Sim(seed);
  const { r } = sim;
  const { mac, gpu } = sim.devices as Record<"mac" | "gpu", SimDevice>;
  const kept: string[] = [];
  const every = 1 + r.below(4); // in ticks
  for (let i = 0; i < 5 * 48; i++) {
    if (i % every === 0) {
      const path = `train/runs/step-${i}.pt`;
      sim.make("gpu", path, (1 + r.below(8)) * GB);
      kept.push(path);
      if (kept.length > 3) sim.clear(kept.shift()!);
      sim.make("gpu", "train/runs", 1e6 + r.below(1e6), "pack");
    }
    if (r.chance(0.02)) sim.make("mac", `train/data/part-${r.below(3)}.npy`, (1 + r.below(12)) * GB);
    if (r.chance(0.02)) sim.make("mac", "other/weights/w.safetensors", (1 + r.below(20)) * GB);
    if (r.chance(0.05)) {
      mac.online = !mac.online;
      if (mac.online) sim.tries.clear(); // a new connection
    }
    if (r.chance(0.03)) mac.costly = !mac.costly;
    if (r.chance(0.05)) sim.running = !sim.running;
    if (r.chance(0.02)) sim.asks.add("mac train/datasets/fetched.bin");
    if (r.chance(0.02)) sim.wishes.add(`gpu train/data/part-${r.below(3)}.npy`);
    // Another program fills a disk, or cleans up.
    for (const d of [mac, gpu]) if (r.chance(0.04)) d.free = Math.max(20 * GB, d.free + (r.below(400) - 200) * GB);
    if (sim.has("mac", "train/datasets/fetched.bin")) sim.asks.clear();
    sim.tick(TICK, 0.1);
  }
  // The work ends, everybody is there, and there is room.
  sim.job = sim.running = false;
  Object.assign(mac, { online: true, costly: false, free: 2000 * GB });
  Object.assign(gpu, { free: 2000 * GB });
  sim.devices.box!.free = 2000 * GB;
  for (let i = 0; i < 2000; i++) {
    const busy = sim.rows.size > 0;
    sim.tick(TICK);
    if (busy || sim.last.start.length > 0) continue;
    // Nothing moves: only the time that the plan names can change it.
    if (sim.last.next === null) break;
    sim.goTo(Math.max(sim.now, sim.last.next));
  }
  return sim;
}

/** What is left to wish for, in words of its own and not in those of the planner. */
function missing(sim: Sim): string[] {
  const list: string[] = [];
  for (const { path } of sim.sets.values()) {
    const wanted = {
      mac: path !== "train/datasets/fetched.bin" || sim.asks.size > 0,
      gpu: path.startsWith("train/") && !sim.copies.get(`gpu ${path}`)?.gone,
      box: path.startsWith("other/"),
    };
    // Only air has it, and air has no key.
    if (path === "train/weights/air.bin") continue;
    for (const [id, wants] of Object.entries(wanted)) if (wants && !sim.has(id, path)) list.push(`${path} > ${id}`);
  }
  return list;
}

describe("a week of a training, with sleeps, cuts, full disks and a phone's network", () => {
  const PART = 50;
  for (let part = 0; part < 10; part++) {
    it(`seeds ${part * PART} to ${part * PART + PART - 1}`, () => {
      for (let seed = part * PART; seed < (part + 1) * PART; seed++) {
        const sim = week(seed);
        expect(missing(sim), `seed ${seed}`).toEqual([]);
        expect(sim.rows.size, `seed ${seed}`).toBe(0);
        expect([...new Set(sim.last.waits.map((w) => w.why))], `seed ${seed}`).toEqual(["no_path"]);
        for (const [key, bytes] of sim.moved) {
          const [, path, version] = key.split(" ");
          const set = sim.sets.get(path!);
          if (set?.version === Number(version)) expect(bytes, `seed ${seed}: ${key}`).toBeLessThanOrEqual(set.size);
        }
        // The same week in another order of the lists is the same week.
        if (seed % 25 === 0) expect(plan(mixed(sim.r, sim.facts()))).toEqual(plan(sim.facts()));
      }
    }, 300_000);
  }
});

it("plans 5,000 data sets, and not in the square of their number", async () => {
  const sets: Record<string, SetUp> = {};
  for (let i = 0; i < 5000; i++) sets[`p${i % 50}/${i % 3 === 0 ? "data" : "runs"}/deep/er/file-${i}.npy`] = { home: i % 2 ? "gpu" : "mac", changedAt: i };
  const projects = Object.fromEntries(Array.from({ length: 50 }, (_, i) => [`p${i}`, ["gpu!", "box"]]));
  const f = facts({ sets, projects });
  const out = plan(f);
  expect(out.start.length).toBeGreaterThan(0);
  expect(out.waits.length).toBeGreaterThan(5000);
  // About 20 ms each on a Mac. The clock of a Worker stands still until it waits.
  const before = Date.now();
  for (let i = 0; i < 10; i++) plan(f);
  await new Promise((done) => setTimeout(done, 1));
  expect(Date.now() - before).toBeLessThan(10_000);
});
