// What machines sign about files besides the changes themselves (state.md §18.7, §18.10, files-api.md §8.10). The same names in
// Go: app/internal/contract/signed_files.go.
import type { DeviceId, RelPath, Sha256, SpaceId, TimestampMs } from "./index.ts";

/** The text of purpose `deletes`: what the owner says yes to when many deletes wait on this computer. It never leaves it. */
export interface HeldDeletesText {
  spaceId: SpaceId;
  /** The files among them. */
  count: number;
  /** Of the lines `<K> <path>` and a line feed, in the byte order of the paths. */
  sha256: Sha256;
}

/** What the owner may allow on this computer alone (trust.md §5.1). */
export type HereKind = "review" | "sync-again" | "jobs-on" | "allow-secret" | "open-page" | "take-changes" | "bring-values";

/** The text of purpose `here`: what the owner allows on this computer, for exactly one thing. It never leaves it. */
export interface HereText {
  kind: HereKind;
  spaceId?: SpaceId;
  /** Of `review` the file that waits, of `sync-again` the project. */
  path?: RelPath;
  /** Of `allow-secret`: one line as in a .gitignore. */
  pattern?: string;
  /** Of `review` who wrote it, of `sync-again` the other computer that keeps the project, of `take-changes` the server. */
  from?: DeviceId;
  /** Of `take-changes`: how many files. */
  count?: number;
  /** Of `review`: the change that waits, by what it holds and its stamp. Absent for a file from before `--recover`. */
  contentId?: Sha256;
  stamp?: TimestampMs;
  /** That change deletes the file, or the files. */
  gone?: true;
  /** 16 random bytes, base64url: Lunafold's program gives them out, and takes them once. */
  nonce: string;
}

/** The body of `POST /v1/devices/{deviceId}/compare`. */
export interface CompareRequest {
  spaceId: SpaceId;
  /** 16 random bytes, base64url: the number of this question. */
  ask: string;
  /** Go on behind this path. */
  after?: RelPath;
}

/** A path with the stamp of the newest change there that the machine knows; with `gone` that was a delete. */
export type CompareLine = [RelPath, number] | [RelPath, number, "gone"];

export interface CompareResult {
  /** In the byte order of the paths, at most `stateCompareMax`. */
  lines: CompareLine[];
  more: boolean;
}

/** The text of the answer, purpose `answer`. It repeats the question. */
export interface CompareAnswer {
  ask: string;
  of: "compare";
  spaceId: SpaceId;
  after: string;
  /** The clock of the machine that answers. */
  at: TimestampMs;
  result: CompareResult;
}
