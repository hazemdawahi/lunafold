import type { CommitResult, DeletedItem, HistoryVersion } from "../contract.ts";
import { filesApi } from "../api/routes.ts";
import { withStepUp } from "../auth/stepUp.ts";
import { idempotencyKey } from "../lib/ulid.ts";
import { toast } from "../state/app.ts";
import { toastWithUndo } from "../state/optimistic.ts";
import { dayAndTime } from "./fileWords.ts";
import { isProtectedPath } from "./pathRules.ts";

// Restore (state.md §7.1, §7.3): a new commit that puts a path as it was after `seq`. Nothing is lost by it, since what
// stood there stays in the versions, so a version is restored at once and the toast has the way back.

/** Puts one file back as it was right after the commit `seq`; null when it already was so. */
async function putBack(ns: string, path: string, seq: number): Promise<CommitResult | null> {
  const run = () => filesApi.restore(ns, { idempotencyKey: idempotencyKey(), path, seq });
  const result = await ((await isProtectedPath(ns, path)) ? withStepUp(run, { reason: "Restore a protected file" }) : run());
  // Said from what the hub put back (files-api.md §8.4): nothing, when the file already was that version.
  return result.results.some((r) => r.path === path && r.entry !== null) ? result : null;
}

/** Makes an earlier version the current one. True when that changed the file. */
export async function restoreVersion(ns: string, path: string, v: Pick<HistoryVersion, "seq" | "committedAt">, now: number = Date.now()): Promise<boolean> {
  const done = await putBack(ns, path, v.seq);
  if (!done) {
    toast("Nothing to restore: the file already is this version.");
    return false;
  }
  toastWithUndo(`Restored the version of ${dayAndTime(v.committedAt, now)}.`, () => putBack(ns, path, done.seq - 1));
  return true;
}

/** Brings a deleted file or folder back as its delete found it (files-api.md §8.5), only if the path is still free. */
export async function restoreDeleted(ns: string, item: DeletedItem): Promise<CommitResult> {
  // The commit before the delete; a folder comes back with what that delete removed below it.
  const run = () =>
    filesApi.restore(ns, { idempotencyKey: idempotencyKey(), path: item.path, seq: item.deletedSeq - 1, base: { absent: true }, recursive: item.lastEntry.kind === "dir" });
  // A folder's protected members need a fresh step-up too (state.md §10.4); the hub says so with step_up_required.
  const inside = { reason: "Restore protected files inside this folder", precheck: false };
  return withStepUp(run, (await isProtectedPath(ns, item.path)) ? { reason: "Restore a protected file" } : inside);
}

/** Erases paths with every version of them (files-api.md §8.9), after the unlock. The caller has asked the owner. */
export async function eraseForGood(ns: string, paths: string[]): Promise<void> {
  const key = idempotencyKey();
  const res = await withStepUp(() => filesApi.purge(ns, paths, key), { reason: "Erase files from history" });
  toast(`Erased ${res.purgedVersions} version${res.purgedVersions === 1 ? "" : "s"}.`, "success");
}
