// The seams of the router's part of big files (contracts/data-moves.md §4 to §8): what its records need of the rest of the
// router (DataHost), what the rest of the router calls (DataDesk), and what goes into the planner and comes out of it.
// Not switched on: nothing calls any of it yet.
import type {
  Bytes,
  DataBringRequest,
  DataHoldResult,
  DataLine,
  DataMoveState,
  DataProject,
  DataReport,
  DataSaid,
  DataSet,
  DataTogether,
  DataTransferId,
  DataView,
  DataWhy,
  DeviceId,
  GuardConfirmation,
  RelPath,
  RelPathOrRoot,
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
  /** It has the capability `data`. The others get nothing, and what they wait for is no line of the page. */
  capable: boolean;
  /** The workspaces that it has. */
  spaces: SpaceId[];
}
/** A project folder and the servers in which a session was started, or to which one was moved by the owner's pick. */
export interface DataProjectUse extends DataProject {
  on: { deviceId: DeviceId; /** A session of it runs there now. */ running: boolean }[];
}

/** What the records need of the router. */
export interface DataHost {
  /** `db.tx` runs a transaction. No answer of a device is waited for inside one. */
  readonly db: Db;
  now(): TimestampMs;
  devices(): DataDevice[];
  projects(spaceId: SpaceId): DataProjectUse[];
  /** Files of the workspace that are no big files, for the guard (§4.3). */
  ordinaryFiles(spaceId: SpaceId): number;
  /** Throws `platform_quota_exceeded`, with `resetAt`, once the rest of the day's rows is for sessions and files (§4.2). */
  checkReserve(): void;
  /** The device's `ack`, or a FilesError: what it refused, or `unavailable` after `ms`. Goes out once, on an open connection. */
  ask(deviceId: DeviceId, msg: OutMsg, ms: number): Promise<Record<string, unknown>>;
  /** Without an answer. False: it is not connected, and it gets nothing later. */
  tell(deviceId: DeviceId, msg: OutMsg): boolean;
  viewChanged(spaceId: SpaceId): void;
  /** Calls `DataDesk.tick` at that time or earlier. Only the last one counts; null: no more. */
  wakeAt(at: TimestampMs | null): void;
}

/**
 * What the router calls. `body` is what a device or the page sent and nobody has checked. Each throws a FilesError for what
 * it refuses.
 */
export interface DataDesk {
  say(deviceId: DeviceId, body: unknown): DataSaid;
  hold(deviceId: DeviceId, body: unknown): DataHoldResult;
  report(deviceId: DeviceId, body: unknown): void;
  moved(deviceId: DeviceId, body: unknown): void;
  /** A device's connection opened or ended, or a fact of `devices()` or `projects()` changed. */
  changed(): void;
  view(spaceId: SpaceId): DataView;
  /** `by`: the machine that asks, or null for the owner and a laptop. */
  bring(by: DeviceId | null, request: DataBringRequest): DataLine;
  /** Many deletes that wait for the owner (§4.3), in the shape that the page has for those of ordinary files. */
  guards(): GuardConfirmation[];
  resolve(confirmationId: string, confirmed: boolean): GuardConfirmation;
  tick(): void;
  /** The device was removed: its copies, transfers and wishes go, the records stay. */
  forgetDevice(deviceId: DeviceId): void;
  forgetSpace(spaceId: SpaceId): void;
}

/** What names a data set. */
export interface DataPlace {
  spaceId: SpaceId;
  path: RelPath;
}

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
/** When the last paced result of a folder was whole on a computer (§5.6). */
export interface PlanPace extends DataPlace {
  to: DeviceId;
  kind: DataSet["kind"];
  at: TimestampMs;
}

/** The facts. Nothing else goes into a plan, not even the clock. */
export interface PlanInput {
  now: TimestampMs;
  /** Those that are capable, with the last report; one that never sent any has none. */
  devices: (Omit<DataDevice, "name"> & { report?: DataReport; /** Bytes that left this server in this month. */ sent: Bytes })[];
  projects: DataProjectUse[];
  /** The records that are not deleted. */
  sets: DataSet[];
  /** `version` 0: no copy, but a file of its own there that met a `conflict` (§4.4). */
  copies: PlanCopy[];
  asks: PlanAsk[];
  transfers: PlanTransfer[];
  /** What is not known here comes as a whole. */
  left: PlanLeft[];
  failed: PlanFailed[];
  /** `path` is the results folder. */
  paces: PlanPace[];
  limits: PlanLimits;
}
/** Numbers of config.md §9, given so that a table test can have small ones. */
export interface PlanLimits {
  dataMinBytes: Bytes;
  machineSpaceMaxPercent: number;
  dataResendMinMs: number;
  dataAutoOutboundMonthlyBytes: Bytes;
}

export interface PlanStart {
  set: DataSet;
  from: DeviceId;
  to: DeviceId;
  background: boolean;
  /** By the owner. */
  asked?: true;
  together?: DataTogether;
  /** The results folder whose pace this one takes: it becomes a `PlanPace` once it is whole. */
  pace?: RelPath;
}
/** Something that a device wants and does not have, and that does not move now. */
export interface PlanWait extends DataPlace {
  to: DeviceId;
  /** Absent: it waits for its turn. */
  why?: DataWhy;
  /** The device that sleeps, or that it would come from. */
  device?: DeviceId;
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
