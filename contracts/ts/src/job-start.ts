// The start of a command on another device of the owner (contracts/jobs.md §13, contracts/schema/job-start.json).
import type { HomeFiles, RelPath, RelPathOrRoot, Seq, SpaceId, TimestampMs } from "./index.ts";
import type { JobId, JobNote, JobWait } from "./jobs.ts";

/** The author that git uses in the folder on the computer that asks. One that breaks the rules is left out and refuses nothing. */
export interface JobGitAuthor {
  /** One line, 1 to 256 bytes, as `email`. */
  name: string;
  email: string;
}

/** `PUT /v1/devices/{deviceId}/jobs/{jobId}`, from a computer. */
export interface JobStartRequest {
  spaceId: SpaceId;
  /** Where the command runs. */
  cwd: RelPathOrRoot;
  /** At most `runCommandMaxChars`; no control character but tab and line feed. */
  command: string;
  /** The commit of the space that the device needs first: `FlushResponse.applied`. */
  seq: Seq;
  /** The name that the caller's agent gave; absent when a person typed the command. */
  agent?: string;
  /** Do not wait for a yes for the project's .env values. */
  withoutEnv?: true;
  /** The command has to see each change of its project while it runs (jobs.md §13.11). Absent: it keeps the files that it started with. */
  live?: true;
  /** The command may start with older files of its project, while newer ones wait on the device for another command (jobs.md §13.11). Absent: the start ends then. */
  olderFiles?: true;
  /** `FlushResponse.stays` without `ignored`: what of the project never leaves the caller. The output begins with it. */
  stays?: HomeFiles[];
  /** Only for a server. */
  git?: JobGitAuthor;
  /** Files and folders that come home when the command has ended although git ignores them, at most `runResultsMax` (jobs.md §13.12). */
  results?: RelPath[];
  /** `FlushResponse.bigDatabases`: for the router alone, which does not have the start wait for them (data-moves.md §8.1). */
  databases?: RelPath[];
}

/** Why the device refused (jobs.md §13.2). */
export const JOB_START_WHYS = ["off_here", "same", "full", "over", "itself", "space", "folder", "command", "disk", "stopping", "clock", "results"] as const;
export type JobStartWhy = (typeof JOB_START_WHYS)[number];

/** The answer to `job.start` and to the PUT: always the device's own word. */
export type JobStartResult =
  | {
      /** It is on the device's disk, and the command follows by itself. */
      state: "waits";
      jobId: JobId;
      waits: JobWait;
      /** The start needs no other computer any more. */
      canClose?: true;
      notes?: JobNote[];
      /** When the device said yes. */
      startedAt: TimestampMs;
      /** It has the results that the start named. */
      results?: true;
    }
  | {
      /** The command was started. It can have ended since: the job says so. */
      state: "runs";
      jobId: JobId;
      notes?: JobNote[];
      startedAt: TimestampMs;
      results?: true;
    }
  | {
      /** This start did nothing, and nothing of it is kept. */
      state: "refused";
      why: JobStartWhy;
      /** With `same` the job that is there already, and what that one waits for. */
      jobId: JobId;
      waits?: JobWait;
    };
