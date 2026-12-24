import type { Entry } from "../contract.ts";
import { filesApi } from "../api/routes.ts";
import { withStepUp } from "../auth/stepUp.ts";
import { idempotencyKey } from "../lib/ulid.ts";
import { ownCopies, toast } from "../state/app.ts";
import { fileOf, loadTwoVersions, takeCopy } from "../state/needs.ts";
import { toastWithUndo } from "../state/optimistic.ts";
import { commitOne, deleteChange, resolveWithCopy } from "./fileOps.ts";
import { baseName } from "./paths.ts";
import { isProtectedPath } from "./pathRules.ts";

// Two machines changed a file at once: the hub keeps the second version as a copy beside the file (files-api.md §8.7).
// The owner picks one, on Home or on the file's page, and both call this. It is done at once and can be undone from the
// toast: nothing is lost either way, since the other version stays in the file's versions.

/** Puts the file back as it was right after the commit `seq`. */
async function fileAsItWas(ns: string, path: string, seq: number): Promise<void> {
  const run = () => filesApi.restore(ns, { idempotencyKey: idempotencyKey(), path, seq });
  await ((await isProtectedPath(ns, path)) ? withStepUp(run, { reason: "Restore a protected file" }) : run());
}

/**
 * Puts the copy beside the file again; the hub still has its contents. Not with a restore: that would bring back an
 * ordinary file, and nobody would be asked about it any more (files-api.md §8.4).
 */
async function copyAgain(ns: string, copy: Entry): Promise<void> {
  const same = { op: "put", path: copy.path, base: { absent: true }, size: copy.size, mtimeMs: copy.mtimeMs, contentId: copy.contentId!, conflictOf: copy.conflictOf! } as const;
  const own = `${ns}:${copy.path}`;
  ownCopies.add(own);
  try {
    await commitOne(ns, copy.kind === "symlink" ? { ...same, kind: "symlink", target: copy.target! } : { ...same, kind: "file", exec: copy.exec, chunks: copy.chunks ?? [], crc32: copy.crc32! }, "web undo");
  } catch (e) {
    ownCopies.delete(own);
    throw e;
  }
}

function settled(ns: string, copy: Entry, text: string, undo: () => Promise<void>): void {
  const again = () => void loadTwoVersions(ns).catch(() => undefined);
  takeCopy(ns, copy.path);
  again();
  toastWithUndo(text, async () => {
    await undo();
    again();
  });
}

/** Keeps the file as it is: the copy goes. Not when the file itself has gone since the owner was asked: the copy is all that is left. */
export async function keepThis(ns: string, copy: Entry): Promise<void> {
  if (!(await fileOf(ns, copy))) return void toast(`${baseName(copy.conflictOf?.path ?? copy.path)} is gone, and this version of it is left.`);
  const done = await commitOne(ns, deleteChange(copy), "web resolve conflict");
  if (!done) return void takeCopy(ns, copy.path);
  settled(ns, copy, `Kept ${baseName(copy.conflictOf?.path ?? copy.path)} as it is.`, () => copyAgain(ns, copy));
}

/** Uses the other machine's version: the copy takes the place of the file. */
export async function useOther(ns: string, copy: Entry): Promise<void> {
  const path = copy.conflictOf!.path;
  const original = await fileOf(ns, copy);
  const done = await commitOne(ns, resolveWithCopy(copy, original), "web resolve conflict");
  if (!done) return void takeCopy(ns, copy.path);
  settled(ns, copy, `${baseName(path)} is now the version from ${copy.conflictOf!.deviceName}.`, async () => {
    // The file as it was, then the copy beside it again.
    if (original) await fileAsItWas(ns, path, done.seq - 1);
    else await commitOne(ns, deleteChange(await filesApi.entry(ns, path)), "web undo");
    await copyAgain(ns, copy);
  });
}
