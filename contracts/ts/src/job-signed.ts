// What a computer and the machine it commands sign for each other (contracts/jobs.md §15, contracts/schema/job-signed.json).
// Each text is the `text` of a Signed. What stands beside it in a message counts for nothing.
import type { Bytes, DeviceId, ErrorCode, Hardware, HomeFiles, Os, RelPath, RelPathOrRoot, Seq, SpaceId, TimestampMs } from "./index.ts";
import type { JobGitAuthor, JobStartResult } from "./job-start.ts";
import type { JobId, JobReadResult, JobRef, JobStopResult } from "./jobs.ts";
import type { Signed } from "./signed.ts";

/** 16 random bytes as base64url, new for each question. */
export type Ask16 = string;

/** Purpose `start`. A target that finds a field that it does not know refuses the start with `update`. */
export interface StartText {
  job: JobId;
  /** The one machine that may take it. */
  to: DeviceId;
  spaceId: SpaceId;
  cwd: RelPathOrRoot;
  /** The whole line, quoted for the target's system. */
  command: string;
  /** The commit that the target needs first. */
  seq: Seq;
  withoutEnv?: true;
  /** The command has to see each change of its project while it runs (jobs.md §13.11). Absent: it keeps the files that it started with. */
  live?: true;
  /** The command may start with older files of its project, while newer ones wait on the device for another command (jobs.md §13.11). Absent: the start ends then. */
  olderFiles?: true;
  /** Files and folders that come home when the command has ended although git ignores them (jobs.md §13.12). */
  results?: RelPath[];
  /** What of the project never leaves the caller (jobs.md §14.3). */
  stays?: HomeFiles[];
  /** Only for a server. */
  git?: JobGitAuthor;
  agent?: string;
  /** The caller's clock. `until` is at most `orderValidMs` later. */
  at: TimestampMs;
  until: TimestampMs;
}

/** Purpose `stop`. It has no time: no job runs twice. */
export interface StopText {
  job: JobId;
  to: DeviceId;
}

/** Purpose `answer`: what the target says to a start, a stop or a read, with the question in it. */
export interface AnswerText {
  ask: Ask16;
  of: "start" | "stop" | "read";
  job: JobId;
  /** Exactly one of the three, only for a read. */
  tail?: Bytes;
  from?: Bytes;
  find?: string;
  /** The target's clock. */
  at: TimestampMs;
  /** One of the two. */
  result?: JobStartResult | JobStopResult | JobReadResult;
  error?: Extract<ErrorCode, "not_found" | "forbidden" | "unavailable">;
}

/** Purpose `jobs`: what a device says of itself without being asked. */
export interface ReportText {
  at: TimestampMs;
  /** Absent: not read yet. */
  jobs?: JobRef[];
  os?: Os;
  hardware?: Hardware;
  /** The kept end of the one job in `jobs`. A text with it is never a list. */
  end?: { from: Bytes; size: Bytes; text: string };
}

/** The body of a start and of a stop, from a computer. */
export interface SignedAsk {
  signed: Signed;
  ask: Ask16;
}

/** The answer to a start, a stop and a read with `ask`. `kept`: a ReportText with `end`, when the device cannot be asked. */
export type SignedAnswer = { answer: Signed } | { kept: Signed };

/** The second form of `job.start` and `job.stop`, the only one that a device takes (stream.md §13.2). */
export type JobOrder = SignedAsk & { v: 1; type: "job.start" | "job.stop"; id: string; ts: TimestampMs; jobId: JobId };
/** The second form of `job.ended`: a ReportText with `end`. */
export type JobEndedSigned = { v: 1; type: "job.ended"; id: string; ts: TimestampMs; jobId: JobId; signed: Signed };
