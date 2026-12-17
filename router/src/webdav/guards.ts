// Path rules for app passwords (state.md §10.3, §10.4), checked before a body is read or a commit is built.
// FilesService applies them again to every entry a change removes or creates.
import { FilesError, isNeverSyncedIn, isProtectedIn } from "../../../contracts/ts/src/files-service.ts";
import { joinPath } from "./paths.ts";

/** A member name no exception list mentions: probing with it tells whether a directory's members all match. */
const PROBE = "lunafold-probe";

/**
 * `path` matches, or names a directory whose members all would (`.vscode`, `.git`, `.ssh`, …). A case-insensitive
 * space compares folded (webdav.md §1): on the laptop's APFS `.VSCODE/tasks.json` is `.vscode/tasks.json`, and
 * `.git/Objects/ab` is `.git/objects/ab`, which the rules allow.
 */
const hits = (match: (p: string, ci: boolean) => boolean, space: { caseInsensitive: boolean }, path: string) =>
  path !== "" && (match(path, space.caseInsensitive) || match(joinPath(path, PROBE), space.caseInsensitive));

/** App passwords never change protected paths (`403 protected_path`, webdav.md §1), in any spelling the space treats as the same. */
export function refuseProtected(space: { caseInsensitive: boolean }, ...paths: string[]): void {
  for (const path of paths) {
    if (hits(isProtectedIn, space, path)) throw new FilesError("protected_path", "app passwords cannot change protected paths", { path });
  }
}

/** Never-synced paths cannot be created over WebDAV (`403 never_synced_path`, state.md §10.3). */
export function refuseNeverSynced(space: { caseInsensitive: boolean }, path: string): void {
  if (hits(isNeverSyncedIn, space, path)) throw new FilesError("never_synced_path", "this path is never synced", { path });
}
