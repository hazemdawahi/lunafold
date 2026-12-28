// Big files between devices (contracts/data-moves.md, contracts/schema/data-moves.json): what a device and the router tell
// each other, and what the page gets. app/internal/contract/datamoves.go holds the same shapes and rules.
import type {
  Bytes,
  ConflictOf,
  Count,
  DataChange,
  DataKind,
  DataSet,
  DataTransfer,
  DataTransferId,
  DeviceId,
  ErrorCode,
  RelPath,
  RelPathOrRoot,
  Seq,
  Sha256,
  SpaceId,
  TimestampMs,
} from "./index.ts";

// -- from a device (data-moves.md §3) -----------------------------------------------------------------------------

/** `data.say`: at most `dataSayMax` changes, in the order in which they happened. */
export interface DataSay {
  changes: DataChange[];
}
/** The answer to one change. */
export interface DataAnswer {
  /** The record after the change, also with an `error`; absent when there is none. */
  set?: DataSet;
  /** It waits for the owner under this id: it is not done, and the device says it again after each look. */
  held?: string;
  /** The owner said no. The device brings its copy of `set` back. */
  rejected?: true;
  /** With `conflict`: the file here is an older version of the same file. The current one takes its place, without a conflict copy. */
  older?: true;
  error?: { code: ErrorCode; message: string };
  /**
   * Nothing was done, and the file stays where it is: no device that has it or wants it could fetch this version (§4.4). The
   * device says it again later. A reader takes a word that it does not know for this one.
   */
  waits?: "no_path";
}
/** The `ack` of `data.say`: one answer for each change, in the same order. */
export interface DataSaid {
  answers: DataAnswer[];
}
export interface DataHeldVersion {
  path: RelPath;
  version: number;
  /** The router can have given the number twice: once before its storage went back to an older state. */
  manifestId: Sha256;
}
/** `data.hold`: what a device holds in a space, or a page of it. */
export interface DataHold {
  spaceId: SpaceId;
  count: Count;
  /** SHA-256 of `dataHoldText`. */
  digest: Sha256;
  held?: DataHeldVersion[];
  /** The page begins behind this path. */
  after?: RelPath;
  last?: true;
}
export interface DataHoldResult {
  /** The router wants the pages, or the next one. */
  more: boolean;
  /** Paths of the page that the device says again as a `put`, with the version that it holds as `base`. */
  unknown?: RelPath[];
}
/** What `DataHold.digest` is about; `held` in the byte order of the paths, as SQLite orders text. */
export const dataHoldText = (held: Iterable<DataHeldVersion>): string => {
  let text = "";
  for (const h of held) text += `${h.version} ${h.manifestId} ${h.path}\n`;
  return text;
};

/** The room of a disk with spaces on it (data.md §5.5). */
export interface DataDisk {
  spaceIds: SpaceId[];
  free: Bytes;
  total: Bytes;
  reserve: Bytes;
  promised: Bytes;
  trash: Bytes;
  /** The part of `trash` at most that gives way when a version needs the room (data.md §5.6). */
  yields: Bytes;
}
/** A machine that a laptop has a key for. */
export interface DataReach {
  deviceId: DeviceId;
  /** No provider counts the bytes between them. */
  ownNetwork: boolean;
}
export interface DataProject {
  spaceId: SpaceId;
  root: RelPathOrRoot;
}
/** `data.report` */
export interface DataReport {
  disks: DataDisk[];
  reach: DataReach[];
  /** The projects where something works now. */
  busy: DataProject[];
  costly: boolean;
  /** The workspaces that its owner paused on it: nothing of them comes or goes there. */
  paused?: SpaceId[];
  /** All that this process knows: one that it took and that is not here has ended. */
  transfers: DataTransferId[];
  /** No server can fetch from this computer, whatever its owner does (a Windows PC). */
  noReach?: true;
}

export type DataMoveState = "moving" | "whole" | "placed" | "failed" | "later";
/** `data.moved`. Only the receiver says `moving`, `whole`, `placed` and `later`. */
export type DataMoved = {
  transferId: DataTransferId;
  /** That came over the line for this transfer. */
  pieces: Count;
  bytes: Bytes;
  /** Still to come. */
  left: Bytes;
} & ({ state: "moving" | "whole" | "placed" } | { state: "failed" | "later"; code: ErrorCode });

// -- from the router ----------------------------------------------------------------------------------------------

/** `data.changed`: deletes and moves that this device's copies have not followed, at most `dataSayMax`. */
export interface DataChanged {
  sets: DataNews[];
}
export interface DataNews {
  set: DataSet;
  /** Where this device's copy of a moved data set is. */
  from?: RelPath;
}
/** The folder that a data set appears with (data-moves.md §6). */
export interface DataTogether {
  /** SHA-256 of `dataTogetherText`. */
  id: Sha256;
  path: RelPath;
  /** How many data sets belong to it. */
  count: number;
}
/** What `DataTogether.id` is about; `sets` in the byte order of the paths. */
export const dataTogetherText = (sets: Iterable<Pick<DataSet, "manifestId" | "path">>): string => {
  let text = "";
  for (const s of sets) text += `${s.manifestId} ${s.path}\n`;
  return text;
};
/** `data.transfer`. Never log it: `transfer` has the secret. */
export interface DataTransferOrder {
  transfer: DataTransfer;
  /** Nobody waits for it. */
  background: boolean;
  /** The owner asked for it, so it goes on where the laptop's network costs money. */
  asked?: true;
  /** Between two computers, through the router's tunnel (data-moves.md §5.8). */
  relay?: true;
  together?: DataTogether;
}
/** The `ack` of `data.transfer`. */
export interface DataTransferResult {
  /** The receiver has all of it already: there is no transfer. */
  whole?: true;
}
/** `data.cancel` */
export interface DataCancel {
  transferId: DataTransferId;
}

/** The names of data.md §2.2 that make a folder a data folder, compared folded; the same as examples/data/DataNames.json. */
export const DATA_FOLDERS = {
  inputs: ["data", "dataset", "datasets"],
  results: ["checkpoints", "ckpt", "ckpts", "runs", "outputs", "output", "results", "wandb", "mlruns", "lightning_logs"],
  others: ["weights", "models"],
} as const;

/** The data folder that a data set belongs to, and what it is for: the outermost below the project's folder `root`. */
export function dataFolderIn(root: RelPathOrRoot, set: { path: RelPath; kind: DataKind }): { path: RelPath; is: keyof typeof DATA_FOLDERS } | null {
  const below = root !== "" && set.path.startsWith(`${root}/`) ? root.length + 1 : 0;
  const names = set.path.slice(below).split("/");
  if (set.kind === "file") names.pop();
  let end = below;
  for (const name of names) {
    end += name.length;
    for (const is of ["inputs", "results", "others"] as const) {
      if ((DATA_FOLDERS[is] as readonly string[]).includes(name.toLowerCase())) return { path: set.path.slice(0, end), is };
    }
    end += 1;
  }
  return null;
}

// -- for the page (data-moves.md §7, §8) ----------------------------------------------------------------------------

/** What a file that somebody wants waits for (data-moves.md §5.4). */
export type DataWhy = "asleep" | "no_path" | "no_room" | "in_use" | "costly" | "paced" | "month_limit" | "paused" | "day" | "refused";
/** A device that wants a file and does not have its current version. */
export type DataComing = {
  to: DeviceId;
  left: Bytes;
  /** Where it comes from, or the device that sleeps. */
  device?: DeviceId;
} & (
  | { state: "moving"; /** Absent while nobody knows. */ secondsLeft?: number }
  | { state: "waits"; /** Absent when it waits for its turn. */ why?: DataWhy }
);
/** A big file, or an input folder. */
export interface DataLine {
  path: RelPath;
  size: Bytes;
  /** The devices that have the current version. */
  on: DeviceId[];
  coming: DataComing[];
  conflictOf?: ConflictOf;
  /** The name of the device that had the only copy, and was removed; `on` is empty. */
  wasOn?: string;
}
/** `GET /v1/data?spaceId=` */
export interface DataView {
  spaceId: SpaceId;
  /** What is on its way first, then the largest. */
  lines: DataLine[];
  /** There are more than `dataViewMax`. */
  more?: true;
  /** The machines to which some laptop has a straight path, also one that sleeps. */
  ways?: DeviceId[];
}
/** The answer to `data.only`, and `GET /v1/data/only?deviceId=`: the files whose current version no other device has. */
export interface DataOnly {
  /** The largest first. */
  files: DataOnlyFile[];
  /** There are more than `dataViewMax`. */
  more?: true;
}
export type DataOnlyFile = {
  spaceId: SpaceId;
  path: RelPath;
  size: Bytes;
} & (
  | { /** It is on its way to another device, or starts at once. */ coming: true }
  | { coming?: undefined; /** Absent when nobody asked for it. */ why?: DataWhy; /** The one that it waits for. */ device?: DeviceId }
);
/** `POST /v1/data/forget`: takes away the line of a file that no device has any more. */
export interface DataForgetRequest {
  spaceId: SpaceId;
  path: RelPath;
}
/** `POST /v1/data/bring`; the answer is the `DataLine` of the path. */
export interface DataBringRequest {
  spaceId: SpaceId;
  /** A big file, or a folder above some. */
  path: RelPath;
  deviceId: DeviceId;
}
/** `data.view_changed` */
export interface DataViewChanged {
  spaceId: SpaceId;
}

// -- the stories (examples/data-moves/DataStories*.json) -----------------------------------------------------------------

/** `mac` and `air` are laptops, `gpu` and `box` are machines. */
export type StoryDevice = "mac" | "air" | "gpu" | "box";
/** A word that stands for the manifest id that is its SHA-256. */
export type StoryManifest = string;
export interface StoryRecord {
  version: number;
  manifest?: StoryManifest;
  /** Absent: 1, or the record is deleted. */
  files?: number;
  origin: StoryDevice;
  home: StoryDevice;
  goneIn: number;
  deleted?: true;
  conflictOf?: RelPath;
  /** It is deleted only as a big file: an ordinary one since this version of its index entry. */
  entry?: number;
  held: Partial<Record<StoryDevice, number>>;
}
export interface StoryAnswer {
  path?: RelPath;
  version?: number;
  /** Absent: it was done. */
  says?: "conflict" | "not_found" | "held" | "rejected" | "older" | "invalid_state";
}
/** A change that a device says, a version that it placed, the owner's answer to what is held, or a commit to the index. */
export type StoryStep = {
  /** Those that the step changed; a path that is not named is as before. */
  records: Record<RelPath, StoryRecord>;
  /** Every index entry that says `data` after the step; absent: as before. */
  marked?: RelPath[];
} & (
  | {
      by: StoryDevice;
      op: DataChange["op"];
      path: RelPath;
      from?: RelPath;
      /** Absent: `file`. */
      kind?: DataKind;
      base: number;
      manifest?: StoryManifest;
      /** Absent: 1. */
      files?: number;
      conflictOf?: RelPath;
      /** The version of the index entry that the device knows, and whether the file has its bytes. */
      entry?: number;
      same?: true;
      answer: StoryAnswer;
    }
  | { by: StoryDevice; placed: RelPath }
  | { owner: "confirms" | "rejects" }
  /** A device that knows no big files commits this file, which makes this version of its entry. `is`: what it is when it is no file. */
  | { index: RelPath; entry: number; is?: "dir" | "symlink" }
  /** One that knows them commits it with `fromData`, or as a new file. */
  | { by: StoryDevice; back: RelPath; entry: number; is?: "dir" | "symlink" }
);
/** Normative: the router and the fakes in Go both run them. */
export interface DataStories {
  stories: {
    name: string;
    /** Files of the space that are no big files. Absent: 0. */
    ordinaryFiles?: number;
    steps: StoryStep[];
  }[];
}

/** `GET /v1/data/missing` (data-moves.md §8.1). `folder`, `from`, `why` and `againAt` are those of the one that waits longest. */
export interface DataMissing {
  files: number;
  /** What is still to come of them. */
  bytes: Bytes;
  /** The input or results folder, or the file itself; with `refused` always the file itself, or its pack. */
  folder?: RelPath;
  from?: DeviceId;
  /** Absent while it moves or waits for its turn. */
  why?: DataWhy;
  /** When it goes on: always with `day`, with `paced` when it is known. */
  againAt?: TimestampMs;
  /** The days that a free router needs to pass these bytes on, from two on. */
  atLeastDays?: number;
  /** With `on`: what that device made in input folders since its start. Not counted, and nobody brings it. */
  stays?: { folder: RelPath; bytes: Bytes };
  /** Without `on`: what only devices without a path to this one have. Not counted, so a start does not wait for it. */
  elsewhere?: DataElsewhere;
  /** The last commit of the space at the answer: a file that is no big one any more came with a commit up to it. */
  seq?: Seq;
}
export interface DataElsewhere {
  files: number;
  /** Of all of it. */
  bytes: Bytes;
  /** The largest of it: an input or results folder, or the file itself. */
  folder: RelPath;
  /** The device that has the largest. Absent: none has it any more. */
  from?: DeviceId;
}
