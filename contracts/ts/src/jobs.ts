// Jobs: commands of an agent that outlive it (contracts/jobs.md, contracts/schema/jobs.json). Not switched on: no device
// sends a JobRef and no router a JobElsewhere yet. The records below stay in files of the device that runs the job.
import type { AbsPath, AgentKind, Bytes, DeviceName, RelPathOrRoot, SessionId, SpaceId, TimestampMs } from "./index.ts";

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

/** All that the router knows of a job (jobs.md §10): no command, no output. */
export interface JobRef {
  jobId: JobId;
  sessionId: SessionId;
  spaceId: SpaceId;
  cwd: RelPathOrRoot;
  startedAt: TimestampMs;
  /** Null while it runs; for a lost job, when it was last heard of. */
  endedAt: TimestampMs | null;
  failed?: true;
  /** The machine or the keeper went away, and nobody knows whether the command finished. */
  lost?: true;
  /** An agent of the conversation has read the end, or has read beyond the last failure. */
  read?: true;
}

/** A job of the granted session on another device, from that device's last list of `asOf` (`lease.granted`). */
export interface JobElsewhere extends JobRef {
  deviceName: DeviceName;
  asOf: TimestampMs;
}
