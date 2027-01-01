// Jobs: commands that Lunafold keeps and that outlive what started them (contracts/jobs.md, contracts/schema/jobs.json).
// The records come first and stay in files of the device that runs the job; what the router knows comes behind them.
import type { Signed } from "./signed.ts";
import type { AbsPath, AgentKind, Bytes, DeviceId, DeviceName, RelPath, RelPathOrRoot, Seq, SessionId, SpaceId, TimestampMs } from "./index.ts";

/** `job_<ulid>` */
export type JobId = string;
/** `run_<ulid>`: one agent process. */
export type RunId = string;

/** Who ended a job (jobs.md §8). */
export const JOB_STOPPERS = ["owner", "agent", "machine"] as const;
export type JobStopper = (typeof JOB_STOPPERS)[number];

/** What a run says of its agent now (jobs.md §2.2). */
export const JOB_WORDS = ["rest", "reply", "tool", "stop", "leave"] as const;
export type JobWord = (typeof JOB_WORDS)[number];

/** `job.json`: what was asked (jobs.md §2.1). The last four ids are null when no run is known. */
export interface JobRecord {
  v: 1;
  jobId: JobId;
  /** What the agent wrote. */
  command: string;
  /** What the shell runs. */
  line: string;
  shell: AbsPath;
  cwd: AbsPath;
  startedAt: TimestampMs;
  runId: RunId | null;
  sessionId: SessionId | null;
  conversationId: SessionId | null;
  agent: AgentKind | null;
  /** The agent's own id of the command. */
  agentTaskId?: string;
  /** The file that the reader writes into. */
  copy?: { path: AbsPath; dev: number; ino: number };
  /** The values that were secret when the command began, without any of them (jobs.md §6.2). */
  masked?: JobMasked;
}

/** Of each value its length, the sum of its bytes and its HMAC-SHA-256 with a random `key` of this job, in base64. */
export interface JobMasked {
  key: string;
  values: { bytes: number; sum: number; mac: string }[];
}

/** `main.json`: the command itself has ended; what it left behind can go on. */
export interface JobMain {
  v: 1;
  exitCode: number;
  endedAt: TimestampMs;
  /** What it left behind has run on for `jobMinMs`. */
  behind?: true;
}

/** `stop.json`: who ends the job, and how long it has between SIGTERM and SIGKILL. */
export interface JobStop {
  v: 1;
  by: JobStopper;
  graceMs: number;
  at: TimestampMs;
}

/** `seen-<sessionId>.json`: how far the session has read the output, and whether it read the end. */
export interface JobSeen {
  v: 1;
  upTo: Bytes;
  end: boolean;
  /** It knows how the command itself ended (`main.json`). */
  main?: true;
}

/** `end.json`, written last. */
export interface JobEnd {
  v: 1;
  endedAt: TimestampMs;
  /** 128 + n after signal n; null when it is not known. */
  exitCode: number | null;
  signal?: number;
  stoppedBy?: JobStopper;
  outOfMemory?: true;
  /** Programs that made a session of their own and go on, by their file's name. */
  left?: string[];
}

/** `counts.json`: what was counted in the output of a job that is over, so that nobody reads it again (jobs.md §2.1). 0: none. */
export interface JobCounts {
  v: 1;
  /** Of the output when it was counted. */
  size: Bytes;
  lines: number;
  /** The first and the last line with a failure, counted from 1. */
  first: number;
  last: number;
  /** The byte behind the last failure. */
  end: Bytes;
  /** How far the job got; `total` 0: it had no count. */
  done: number;
  total: number;
  /** They are tests. */
  tests: boolean;
}

/** The second line of a run's file (jobs.md §2.2). `sessionId` and `conversationId` are null until a new session has its id. */
export interface JobRunRecord {
  v: 1;
  runId: RunId;
  sessionId: SessionId | null;
  conversationId: SessionId | null;
  agent: AgentKind;
  /** The folder with the jobs of this run. */
  jobs: AbsPath;
  /** The session's folder. */
  cwd: AbsPath;
  /** The folder of the session's space. */
  space: AbsPath;
  /** The agent's own time limit for a command, 0 for none. */
  limitMs: number;
  startedAt: TimestampMs;
}

/** What a start waits for (jobs.md §13). */
export const JOB_WAITS = ["files", "env", "setup", "data"] as const;
export type JobWait = (typeof JOB_WAITS)[number];

/** Why a start ended without a command (jobs.md §13). */
export const JOB_NOT_STARTED = ["files", "env", "setup", "data", "unknown", "target"] as const;
export type JobNotStarted = (typeof JOB_NOT_STARTED)[number];

/**
 * What a person should know of a job (jobs.md §13): the first three of one on a computer, `left` once it ended. `changes` (§13.11): while it
 * runs, something that changed elsewhere in its project waits there; after the end, something did when it began, for another command.
 */
export const JOB_NOTES = ["sleeps", "packages", "env", "left", "changes", "deletes"] as const;
export type JobNote = (typeof JOB_NOTES)[number];

/** The computer that asked for a job, and its agent when it said its name. */
export interface JobFrom {
  deviceId: DeviceId;
  agent?: string;
}

/** What the router knows of a job by itself (jobs.md §10): no command, no output. */
export interface JobRef {
  jobId: JobId;
  /** Absent for a job that no session started. */
  sessionId?: SessionId;
  spaceId: SpaceId;
  cwd: RelPathOrRoot;
  startedAt: TimestampMs;
  /** Null while it waits or runs; for a lost job, when it was last heard of. */
  endedAt: TimestampMs | null;
  failed?: true;
  /** The machine or the keeper went away, and nobody knows whether the command finished. */
  lost?: true;
  /** An agent of the conversation has read the end, or has read beyond the last failure. */
  read?: true;
  /** The command's words before its first option or quote, without assignments, at most `jobNameMaxChars`. Made by the device. */
  name?: string;
  /** How far it is: whole numbers, 0 <= done <= total, total >= 1; both or neither. */
  done?: number;
  total?: number;
  /** They are tests, as the test runner itself said; else steps, or a percentage. Only with both numbers. */
  tests?: true;
  /** It runs, but gave no sign of life since then. */
  quietSince?: TimestampMs;
  /** Who ended it; while it runs, who asked for its end. */
  stoppedBy?: JobStopper;
  /** Its start waits for this; `startedAt` is the time of the yes. */
  waits?: JobWait;
  /** The start needs no other computer any more. */
  canClose?: true;
  notes?: JobNote[];
  /** It ended without a command. */
  notStarted?: JobNotStarted;
  /** With `notStarted`: newer files of its project wait there for another command, and a start with `olderFiles` would run without them. */
  olderFiles?: true;
  from?: JobFrom;
  /** The device's last commit of this space after the end, once every result was told to the router. */
  endSeq?: Seq;
  /** Those that were still open when the results were sent. Only with `endSeq`. */
  databases?: JobDatabases;
  results?: JobResults;
  /** Files that it wrote, that nobody named, and that the router does not have (jobs.md §13.9): without `endSeq` some of them wait for the router, with it all stay there. */
  behind?: JobResultStays;
}

/**
 * Why a file of a command did not go home (jobs.md §13.12). `no_room` and `day` wait, the others do not go. `key`: it looks like a key, and only
 * the folder around it was named. `missing`: the named path is not there.
 */
export const JOB_RESULT_WHYS = ["no_room", "day", "too_large", "private", "key", "unreadable", "database", "taken", "link", "repository", "rule", "missing"] as const;
export type JobResultWhy = (typeof JOB_RESULT_WHYS)[number];

/** Files that did not go: `files` are the first of `count`, at most `flushPendingMax`. A folder ends in `/`. */
export interface JobResultStays {
  count: number;
  files: { path: RelPath; size?: Bytes; why: JobResultWhy }[];
}

/** The results that a start named (jobs.md §13.12). A folder ends in `/`. */
export interface JobResults {
  /** At most `runResultsMax`. */
  named: RelPath[];
  /** After the end: how many files below them the router has from this device, and their size. Both or neither. */
  files?: number;
  bytes?: Bytes;
  stays?: JobResultStays;
}

/** The databases that changed while a command ran and that a program on its machine had open at its end (jobs.md §13.9). */
export interface JobDatabases {
  count: number;
  /** The first of them, at most `flushPendingMax`. One that ends in `/` is the folder of a database server. */
  files: RelPath[];
  /** Those of `files` that no program had open: the command was killed in the middle of a change to them. */
  unfinished?: RelPath[];
  /** Files that are no database stayed there too, for the reasons of the note `left`. */
  others?: true;
}

/** A job as the router shows it (jobs.md §12): `asOf` is when its device was last heard of with it. */
export interface JobView extends JobRef {
  deviceId: DeviceId;
  asOf: TimestampMs;
  /** Its device sends no list now: it was so at `asOf`. */
  silent?: true;
  /** When the router first heard of the end: later than `endedAt` for a device that was away. */
  endHeardAt?: TimestampMs;
}

export interface JobSpan {
  from: Bytes;
  to: Bytes;
}

/** A part of an output, masked: `text` stands for the bytes `from` to `to` of `size`. All three are 0 for a start without a job. */
interface JobPart extends JobSpan {
  size: Bytes;
  text: string;
  /** What is kept no more of `from` to `to`, and of what stands between the byte that was asked for and `from`. */
  gone?: JobSpan;
}

/** The answer of a device to `job.read`. */
export interface JobReadResult extends JobPart {
  job: JobRef;
}
/** The answer of a device to `job.stop`: `endedAt` is still null when the job runs on after its time. */
export interface JobStopResult {
  job: JobRef;
}

/** `GET /v1/jobs`: what needs the owner's yes, what went wrong, what waits or runs, then the rest; in each the newest first. */
export interface JobsResponse {
  jobs: JobView[];
  /** For a computer: the last ReportText of each device. It believes these and not `jobs` (jobs.md §15.6). */
  reports?: Signed[];
}
/** `GET /v1/devices/{deviceId}/jobs/{jobId}/output` */
export interface JobOutputResponse extends JobPart {
  job: JobView;
  /** The end that the router kept: the device could not be asked. */
  kept?: true;
}
/** `POST /v1/devices/{deviceId}/jobs/{jobId}/stop` */
export interface JobStopResponse {
  job: JobView;
}

/** A job of the granted session on another device, from that device's last list of `asOf` (`lease.granted`). */
export interface JobElsewhere extends JobRef {
  deviceName: DeviceName;
  asOf: TimestampMs;
}
