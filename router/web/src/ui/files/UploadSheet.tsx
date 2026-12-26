import type { ReactNode } from "react";
import type { Base, Entry } from "../../contract.ts";
import { guessPasskeyName } from "../../auth/passkeys.ts";
import { unlockName } from "../../auth/unlock.ts";
import { baseName, joinPath } from "../../files/paths.ts";
import { BIG_STAYS } from "../../state/bigFileWords.ts";
import type { ConflictChoice, UploadFlowDeps, UploadItem, UploadSummary } from "../../files/uploadFlow.ts";
import { startUpload } from "../../files/uploads.ts";
import { formatBytes, relativeTime } from "../../lib/format.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { choose, confirm } from "../dialogs.tsx";
import { Checkbox } from "../kit.tsx";

// What an upload asks the owner: what to do with a file that is there already (files-api.md §11.1 step 4), and whether to
// write to a protected one. How far it is shows in its folder (Uploads.tsx).

export function webDeviceName(): string {
  return guessPasskeyName();
}

/** Why the hub did not take a file at once: one with its name is there, or it is newer than the one it replaces. */
type Clash = "there" | "newer";

/** `more` stands under the words, over the answers. */
async function askConflict(path: string, current: Entry | null, big: boolean, clash: Clash, more: ReactNode): Promise<ConflictChoice> {
  const name = escapeRemote(baseName(path));
  const title = big ? `${name} is already there` : !current ? `${name} is gone` : clash === "there" ? `${name} is already there` : `${name} has changed`;
  const body = (
    <>
      {big ? (
        <p>{BIG_STAYS}</p>
      ) : current ? (
        <p>
          <RemoteText text={current.deviceName} /> wrote it {relativeTime(current.committedAt)} ({formatBytes(current.size)}).
        </p>
      ) : (
        <p>
          <RemoteText text={path} /> was deleted or moved meanwhile.
        </p>
      )}
      {more}
    </>
  );
  // Cancel leaves the file that is there as it is.
  const choice = await choose<ConflictChoice>(title, body, [
    { id: "keep_both", label: "Keep both, choose later", kind: "primary" },
    ...(big ? [] : [{ id: "overwrite" as const, label: current ? "Replace it with mine" : "Save mine there", kind: current ? ("danger" as const) : undefined }]),
  ]);
  return choice ?? "skip";
}

/** Asks for each file, or once for all that are left. */
function conflictAsker(items: readonly UploadItem[]): UploadFlowDeps["resolveConflict"] {
  let forAll: ConflictChoice | null = null;
  return async (path, current, big) => {
    if (forAll && !(big && forAll === "overwrite")) return forAll;
    let all = false;
    const base = items.find((it) => it.path === path)?.base;
    const clash = !base || "absent" in base ? "there" : "newer";
    const choice = await askConflict(path, current, big, clash, items.length > 1 ? <Checkbox onChange={(e) => void (all = e.currentTarget.checked)}>Do the same with the others</Checkbox> : null);
    if (all) forAll = choice;
    return choice;
  };
}

export async function askProtected(paths: string[]): Promise<boolean> {
  return confirm(
    "Write to protected files?",
    <>
      <p>These files can make tools run code or change how the agent behaves:</p>
      <ul className="font-mono text-[13px] [overflow-wrap:anywhere]">
        {paths.slice(0, 6).map((p) => (
          <li key={p}>
            <RemoteText text={p} />
          </li>
        ))}
        {paths.length > 6 ? <li>and {paths.length - 6} more</li> : null}
      </ul>
      <p>Continue only if you trust the content. It asks for {unlockName()}.</p>
    </>,
    "Continue",
    true,
  );
}

/** Files from an `<input type="file">` (folder uploads keep their relative paths). */
export function itemsFromFiles(dir: string, files: FileList | File[], base?: Base): UploadItem[] {
  return Array.from(files).map((f) => {
    const rel = (f as File & { webkitRelativePath?: string }).webkitRelativePath || f.name;
    return { blob: f, path: joinPath(dir, rel.normalize("NFC")), base };
  });
}

/** Sends files into a folder and asks what there is to ask; null when the owner stopped it. */
export function upload(ns: string, dir: string, items: UploadItem[]): Promise<UploadSummary | null> {
  return startUpload(ns, dir, items, { deviceName: webDeviceName(), resolveConflict: conflictAsker(items), allowProtected: askProtected });
}
