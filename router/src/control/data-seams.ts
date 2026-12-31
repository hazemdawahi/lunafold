// The seams of the router's part of big files (contracts/data-moves.md §4 to §8): what its records need of the rest of the
// router (DataHost), what the rest of the router calls (DataDesk), and what goes into the planner and comes out of it.
import type {
  Bytes,
  DataBringRequest,
  DataHoldResult,
  DataLine,
  DataMoveState,
  DataOnly,
  DataProject,
  DataReport,
  DataSaid,
  DataSet,
  DataTogether,
  DataTransferId,
  DataView,
  DataWhy,
  DeviceId,
  Entry,
  GuardConfirmation,
  RelPath,
  RelPathOrRoot,
  Seq,
  SpaceId,
  TimestampMs,
} from "../../../contracts/ts/src/index.ts";
import type { Db } from "./db.ts";
import type { OutMsg } from "./hub.ts";

/** A device that is there and may have big files. */
export interface DataDevice {
  deviceId: DeviceId;
  name: string;
  /** Else a server. */
  laptop: boolean;
  online: boolean;
  /** When its connection was opened. */
  since?: TimestampMs;
  /** It has the capability `data`. The others get nothing, and what they wait for is no line of the page. */
  capable: boolean;
  /** A computer with the capability `data_relay` (§5.8). */
  relay?: true;
  /** The workspaces that it has. */
  spaces: SpaceId[];
}
/** A project folder and the servers that the owner picked for it (§5.1). */
export interface DataProjectUse extends DataProject {
  on: {
    deviceId: DeviceId;
    /** A session of it runs there now, or a start waits there: it asked for what is missing within the last two `runDataAskMs`. */
    running: boolean;
    /** A start waits there: also a computer may be filled down to the reserve for it (§5.5). */
    waits?: true;
  }[];
}
/** A row of `data_start` (§4.1): `device` runs commands of the project that the computer `by` asked for, first at `since`. */
export interface DataStart extends DataProject {
  device: DeviceId;
  by: DeviceId;
  since: TimestampMs;
}

/** What the records need of the router. */
export interface DataHost extends DataIndexHost {
  /** `db.tx` runs a transaction. No answer of a device is waited for inside one. */
  readonly db: Db;
  /** The separate way for very large files is asleep (data-moves.md §2.1): no device is capable, and every file is an ordinary one. */
  readonly asleep?: boolean;
  now(): TimestampMs;
  devices(): DataDevice[];
  projects(spaceId: SpaceId): DataProjectUse[];
  /** The owner brought a file of this project to the server: it is picked for the project from now on (§5.1). */
  pick(deviceId: DeviceId, spaceId: SpaceId, root: RelPathOrRoot): void;
  /** With the project's present folder as `root`. Rows of a device or a computer that is gone are not given. */
  starts(spaceId: SpaceId): DataStart[];
  /** Until then the router passes no bytes on, since its free day is used up for that (§5.8); null: it does. */
  pausedUntil(): TimestampMs | null;
  /** The last commit of the workspace. */
  head(spaceId: SpaceId): Seq;
  /** Files of the workspace that are no big files, for the guard (§4.3). */
  ordinaryFiles(spaceId: SpaceId): number;
  /** Those of them that the device deleted since then, and the id under which more of its deletes wait for the owner (§4.3). */
  ordinaryDeletes(spaceId: SpaceId, deviceId: DeviceId, since: TimestampMs): { count: number; held: string | null };
  /** Throws `platform_quota_exceeded`, with `resetAt`, once the rest of the day's rows is for sessions and files (§4.2). */
  checkReserve(): void;
  /** The device's `ack`, or a FilesError: what it refused, or `unavailable` after `ms`. Goes out once, on an open connection. */
  ask(deviceId: DeviceId, msg: OutMsg, ms: number): Promise<Record<string, unknown>>;
  /** Without an answer. False: it is not connected, and it gets nothing later. */
  tell(deviceId: DeviceId, msg: OutMsg): boolean;
  /** False: no page shows the workspace now. */
  viewChanged(spaceId: SpaceId): boolean;
  /** The path is in a folder that is kept on one computer: its records stay as they are, and nobody hears of them (§3.3). */
  closed(spaceId: SpaceId, path: RelPath): boolean;
  /** Throws `locked`, with the lock of such a folder, when the path is in one. */
  mayTouch(spaceId: SpaceId, path: RelPath): void;
  /** The name of a device that the owner removed; null for any other. */
  removed(deviceId: DeviceId): string | null;
  /** Calls `DataDesk.tick` at that time or earlier. Only the last one counts; null: no more. */
  wakeAt(at: TimestampMs | null): void;
  /**
   * Calls `plan` once, now or soon: a fact changed, and many of them come together. `next`: a transfer has just ended, and the
   * one after it need not wait, so a thousand small files are there in a minute or two.
   */
  planSoon(plan: () => void, next: boolean): void;
}

/**
 * What the router calls. `body` is what a device or the page sent and nobody has checked. Each throws a FilesError for what
 * it refuses.
 */
export interface DataDesk extends DataHandOver {
  say(deviceId: DeviceId, body: unknown): DataSaid;
  hold(deviceId: DeviceId, body: unknown): DataHoldResult;
  report(deviceId: DeviceId, body: unknown): void;
  moved(deviceId: DeviceId, body: unknown): void;
  /** A device's connection opened or ended, or a fact of `devices()` or `projects()` changed. */
  changed(): void;
  /** A folder of the workspace is kept on one computer no more: the devices hear what they missed of it. */
  opened(spaceId: SpaceId): void;
  view(spaceId: SpaceId): DataView;
  /** What only this device has, and whether it is on its way to another one (§7). */
  only(deviceId: DeviceId): DataOnly;
  /** The owner takes a line off the list whose last copy went with a device (§8). */
  forget(at: DataPlace): void;
  /** `by`: the machine that asks, or null for the owner and a laptop. */
  bring(by: DeviceId | null, request: DataBringRequest): DataLine;
  /** Throws `423 locked` when something that waits under this id is in a folder that is kept on one computer. */
  mayConfirm(confirmationId: string): void;
  /** Those of ordinary files, with the many deletes of big ones that wait for the owner (§4.3). */
  guards(ordinary: readonly GuardConfirmation[]): GuardConfirmation[];
  /** Whether deletes of big files wait under this id. */
  waits(confirmationId: string): boolean;
  resolve(confirmationId: string, confirmed: boolean): GuardConfirmation;
  /** For the guard of ordinary deletes: what the device deleted of big files, what of it waits, and how many files there are. */
  losses(spaceId: SpaceId, deviceId: DeviceId, since: TimestampMs): { count: number; held: string | null; files: number };
  tick(): void;
  /** The device was removed: its copies, transfers and wishes go, the records stay. */
  forgetDevice(deviceId: DeviceId): void;
  forgetSpace(spaceId: SpaceId): void;
}

/**
 * What the records need of the index of ordinary files, which is in the same database: with this and `DataHandOver` a path
 * changes hands in one transaction (§4.5).
 */
export interface DataIndexHost {
  /** The index entry at a path, of a file, a folder or a link; null: there is none. */
  entryAt(spaceId: SpaceId, path: RelPath): Pick<Entry, "version" | "kind"> | null;
}
/** A path that a commit writes, or moves away from. `fromData` is what a put said. */
export interface DataPut {
  path: RelPath;
  fromData?: number;
}
/** What a page or a network drive does to a file or a folder of the index, with all that is in it. */
export type DataTreeOp = { op: "move" | "copy"; from: RelPath; to: RelPath } | { op: "delete"; path: RelPath };
/** A change of a commit, as the records hear it. */
export interface DataCommitted {
  path: RelPath;
  /** The version of the entry after the commit; null: it was deleted or moved away. */
  entry: number | null;
  /** What the put said. */
  fromData?: number;
}
/** What the files' part of the router asks the records. */
export interface DataHandOver {
  /** Of these paths, those whose index entry says `data` (§4.5 rule 6). Asked for each page of the index and of the feed. */
  marked(spaceId: SpaceId, paths: readonly RelPath[]): ReadonlySet<RelPath>;
  /** The version with which the big file at a path ended, and the first ordinary entry after it. null: no file there ended so. */
  ended(spaceId: SpaceId, path: RelPath): { version: number; entry: number } | null;
  /**
   * Before a commit is applied: the big files in its way, which this writer may not replace, copy or delete. A device without
   * the capability may, a page and WebDAV may not. `tree` is what those two do to whole folders.
   */
  refused(by: DeviceId | null, spaceId: SpaceId, puts: readonly DataPut[], tree?: readonly DataTreeOp[]): RelPath[];
  /** Inside the transaction of a commit, before the index is written. `by`: the device, or null for a page and WebDAV. */
  committed(by: DeviceId | null, spaceId: SpaceId, changes: readonly DataCommitted[], tree?: readonly DataTreeOp[]): void;
  /** After a commit: those whose copy is an ordinary file now, or has another path, hear of it. */
  handedBack(): void;
  /** A transaction of the router failed that may have had `committed` in it. */
  undone(): void;
  /** The current versions that no other device has: they are gone when this one goes. */
  onlyOn(deviceId: DeviceId): DataSet[];
}

/** What names a data set. */
export interface DataPlace {
  spaceId: SpaceId;
  path: RelPath;
}
export const keyOf = (at: DataPlace): string => `${at.spaceId}\n${at.path}`;

/** A device's copy of a data set. */
export interface PlanCopy extends DataPlace {
  deviceId: DeviceId;
  version: number;
  /** It came by a transfer. */
  came: boolean;
  /** The device deleted it: it does not get this version again by itself. */
  gone?: true;
  /** It has the current bytes at an older path and only has to rename them (§3.6). */
  moves?: true;
}
/** What of a version has still to come to a device, from a transfer that runs or was cut. */
export interface PlanLeft extends DataPlace {
  version: number;
  to: DeviceId;
  left: Bytes;
}
/** A path that somebody wants on a device: one data set. A folder is as many as are in it. */
export interface PlanAsk extends DataPlace {
  to: DeviceId;
  /** The owner wants it, or a computer. Absent: the server itself, which gets by it no more than order (§5.3). */
  owner?: true;
}
/** A transfer that has not ended. */
export interface PlanTransfer extends DataPlace {
  transferId: DataTransferId;
  version: number;
  from: DeviceId;
  to: DeviceId;
  background: boolean;
  /** Its devices were told that the owner asked for it. */
  asked?: true;
  /** `DataTogether.id` */
  together?: string;
  /** Absent: no word of the receiver yet. `whole` and `later` have ended their use of the line. */
  state?: Exclude<DataMoveState, "placed" | "failed">;
}
/** A transfer that failed. Rows that no longer count (§5.4) are not given. */
export interface PlanFailed extends DataPlace {
  version: number;
  to: DeviceId;
  /** What it reads as while it waits; absent: a try that comes. */
  why?: DataWhy;
  /** Absent: only a new version is tried. */
  againAt?: TimestampMs;
}
/**
 * When the last paced result of a folder was whole on a computer (§5.6). `small`: `path` is a project, and `at` is when the
 * share of a day of its small results is whole again.
 */
export interface PlanPace {
  spaceId: SpaceId;
  path: RelPathOrRoot;
  to: DeviceId;
  kind: DataSet["kind"] | "small";
  at: TimestampMs;
}

/** The facts. Nothing else goes into a plan, not even the clock. */
export interface PlanInput {
  now: TimestampMs;
  /** Those that are capable, with the last report; one that never sent any has none. */
  devices: (Omit<DataDevice, "name"> & { report?: DataReport; /** Bytes that left this server in this month. */ sent: Bytes })[];
  projects: DataProjectUse[];
  /** Absent: none. */
  starts?: DataStart[];
  /** `DataHost.pausedUntil`; absent: relays go. */
  pausedUntil?: TimestampMs;
  /** The records that are not deleted. */
  sets: DataSet[];
  /** The files' own times, where a device said them, by `keyOf`: the clock of the router says only when it heard of them. */
  made?: ReadonlyMap<string, TimestampMs>;
  /** `version` 0: no copy, but a file of its own there that met a `conflict` (§4.4). */
  copies: PlanCopy[];
  asks: PlanAsk[];
  transfers: PlanTransfer[];
  /** What is not known here comes as a whole. */
  left: PlanLeft[];
  failed: PlanFailed[];
  paces: PlanPace[];
  limits: PlanLimits;
}
/** Numbers of config.md §9, given so that a table test can have small ones. */
export interface PlanLimits {
  dataMinBytes: Bytes;
  machineSpaceMaxPercent: number;
  dataResendMinMs: number;
  dataResultsDayBytes: Bytes;
  dataAutoOutboundMonthlyBytes: Bytes;
  dataOutboundKeptPercent: number;
}

export interface PlanStart {
  set: DataSet;
  from: DeviceId;
  to: DeviceId;
  background: boolean;
  /** By the owner. */
  asked?: true;
  /** Through the router's tunnel (§5.8). */
  relay?: true;
  together?: DataTogether;
  /** The results folder whose pace this one takes, of a small one its project: it becomes a `PlanPace` once it is whole. */
  pace?: RelPathOrRoot;
}
/** Something that a device wants and does not have, and that does not move now. */
export interface PlanWait extends DataPlace {
  to: DeviceId;
  /** Absent: it waits for its turn. */
  why?: DataWhy;
  /** The device that sleeps, or that it would come from. */
  device?: DeviceId;
  /** When it goes on, where that is known: with `day`, `month_limit` and `paced`. */
  againAt?: TimestampMs;
}
export interface PlanOutput {
  /** In the order in which they are told. */
  start: PlanStart[];
  end: DataTransferId[];
  waits: PlanWait[];
  /** The next time at which the same facts give another plan; null: never. */
  next: TimestampMs | null;
}
/** `data-plan.ts` exports it as `plan`. */
export type Plan = (input: PlanInput) => PlanOutput;

/** The project that a path belongs to: the innermost folder above it, else the workspace itself. */
export function projectRoot(projects: Iterable<DataProject>, at: DataPlace): RelPathOrRoot {
  let root = "";
  for (const p of projects) {
    if (p.spaceId === at.spaceId && p.root.length > root.length && at.path.startsWith(`${p.root}/`)) root = p.root;
  }
  return root;
}
