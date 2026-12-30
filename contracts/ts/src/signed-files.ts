// What machines sign about files besides the changes themselves (state.md §18.7, §18.10, files-api.md §8.10). The same names in
// Go: app/internal/contract/signed_files.go.
import type { RelPath, Sha256, SpaceId, TimestampMs } from "./index.ts";

/** The text of purpose `deletes`: what the owner says yes to when many deletes wait on this computer. It never leaves it. */
export interface HeldDeletesText {
  spaceId: SpaceId;
  /** The files among them. */
  count: number;
  /** Of the lines `<K> <path>` and a line feed, in the byte order of the paths. */
  sha256: Sha256;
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
