// Own copies on one device (contracts/copies.md, contracts/schema/copies.json). Not switched on: no part of the router or
// the web page uses them yet. `lunafold copies --json` prints these shapes.
import type { AbsPath, Sha256, TimestampMs } from "./index.ts";

/** `cpy_<ulid>` */
export type CopyId = string;
/** A full git object id, SHA-1 or SHA-256. */
export type GitCommit = string;
/** A path as git names it, relative to the project's top folder; a folder ends with `/`. */
export type GitPath = string;

/** Where a copy stands (copies.md §14). */
export const COPY_STATES = [
  "making", "working", "conflicts", "checking", "check_failed", "review", "ready", "waiting", "merged", "kept", "saved",
] as const;
export type CopyState = (typeof COPY_STATES)[number];

/** `details.reason` of an `invalid_state` error (copies.md §4, §14). */
export const COPY_REFUSALS = [
  "no_git", "git_too_old", "no_repository", "no_commit", "no_branch", "submodules", "no_place", "disk_full",
  "in_progress", "other_branch", "folder_gone", "nothing_new", "no_check", "busy",
  "not_merged", "undo_conflicts", "undo_waits",
] as const;
export type CopyRefusal = (typeof COPY_REFUSALS)[number];

/** Why a copy waits for the owner (copies.md §7). */
export const COPY_REASONS = [
  "check_new", "no_copy_script", "checks_changed", "tests_changed", "build_changed", "runs_code", "key", "left_out",
] as const;
export type CopyReason = (typeof COPY_REASONS)[number];

export interface LocalCopy {
  copyId: CopyId;
  /** The project's folder on this device. */
  project: AbsPath;
  /** The copy's folder. */
  path: AbsPath;
  title: string;
  /** Last part of `branch`, unique in the project. */
  name: string;
  branch: string;
  /** The branch the copy merges into. */
  target: string;
  /** The target's commit that the copy was made from. */
  base: GitCommit;
  state: CopyState;
  /** First of the copy's `copyPortBlockSize` ports. */
  portBase: number;
  /** Files of the project's folder that were not committed when the copy was made. */
  uncommitted: number;
  /** Folders a command makes again that the project's folder had and the copy had not, such as `node_modules`. */
  lacks: string[];
  /** Files of the copy that Lunafold does not commit (copies.md §5). */
  leftOut: GitPath[];
  /** What the copy has that its target lacks; only from `list`, while it has a folder. */
  work?: { commits: number; files: number };
  /** State `conflicts` only: merge `commit` into the copy to go on; `paths` can be empty. */
  conflicts?: { commit: GitCommit; paths: GitPath[] };
  check?: CopyCheck;
  review?: CopyReview;
  /** State `waiting` only. */
  waiting?: { reason: "files" | "busy" | "target_moves"; paths: GitPath[] };
  /** Lunafold's newest merge of the copy. */
  merge?: CopyMerge;
  /** Until when `restore` brings back what went with the copy's folder. */
  savedUntil?: TimestampMs;
  createdAt: TimestampMs;
  updatedAt: TimestampMs;
}

/** The newest run of the project's check (copies.md §6). */
export interface CopyCheck {
  commit: GitCommit;
  /** SHA-256 of the texts of check.sh and copy.sh that ran. */
  scripts: Sha256;
  result: "running" | "passed" | "failed";
  /** With `failed` only. */
  failure?: "exit" | "timeout" | "prepare" | "changed_files";
  exitCode?: number;
  /** With `changed_files`: the files. */
  paths?: GitPath[];
  startedAt: TimestampMs;
  /** Absent while it runs. */
  endedAt?: TimestampMs;
}

/** What waits for the owner (copies.md §7). */
export interface CopyReview {
  /** Names exactly the changes and the scripts that were shown; the answer carries it. */
  id: Sha256;
  reasons: { reason: CopyReason; paths: GitPath[] }[];
  /** With `check_new`: the scripts that the owner has not seen, by path. Show these: another file can have another text. */
  texts?: Record<GitPath, string>;
  approvedAt?: TimestampMs;
}

/** A merge commit that Lunafold put on the target (copies.md §8). */
export interface CopyMerge {
  commit: GitCommit;
  /** The target's commit before it. */
  into: GitCommit;
  at: TimestampMs;
  /** The commit that took it back (copies.md §9), and the target's commit before that. */
  undone?: { commit: GitCommit; onto: GitCommit; at: TimestampMs };
}

/** `lunafold copies list --json` */
export interface CopyList {
  copies: LocalCopy[];
}

/** The files whose change waits for the owner (copies.md §7); examples/copies/CopyReviewRules.json is normative. */
export interface CopyReviewRules {
  checks: string[];
  tests: string[];
  testSettings: string[];
  build: string[];
  runs: string[];
}
