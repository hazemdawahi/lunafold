import { useRef, type ReactNode } from "react";
import { Download, Share } from "lucide-react";
import { D, type Entry } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { triggerDownload } from "../../files/download.ts";
import { fileKind } from "../../files/fileTypes.ts";
import { baseName, parentOf } from "../../files/paths.ts";
import { openInApp, type OpenInAppRecord } from "../../files/records.ts";
import { toast } from "../../state/app.ts";
import { ActionButton, Modal, ModalActions, reportError, useModalClose } from "../kit.tsx";
import { useAsync } from "../useAsync.ts";
import { SlowLine } from "../shared/Lines.tsx";
import { Failed } from "../shared/Page.tsx";
import { upload } from "./UploadSheet.tsx";

// Open in another app and "Replace with a new version" (files-api.md §11.3): the record keeps the version that was
// shared, and the save-back commit uses it as its base, so an edit made meanwhile gives a 409, never a silent loss.

/** Prepares the share: the bytes, the record and the informational `open_in_app` lock. */
export async function prepareOpenInApp(ns: string, entry: Entry): Promise<{ file: File; record: OpenInAppRecord }> {
  let { bytes, etag } = await filesApi.readFile(ns, entry.path);
  let current = entry;
  if (etag && entry.etag && etag !== entry.etag) {
    // The file changed between the listing and the read: record the version of the bytes we share.
    current = await filesApi.entry(ns, entry.path);
    if (current.etag !== etag) ({ bytes, etag } = await filesApi.readFile(ns, entry.path));
  }
  const name = baseName(entry.path);
  let lockId: string | null = null;
  try {
    lockId = (await filesApi.createLock(ns, { path: entry.path, reason: "open_in_app", informational: true, timeoutS: D.fileLockDefaultTtlS })).lockId;
  } catch (e) {
    if (!isApiError(e)) throw e; // informational: sharing goes on without it
  }
  const record: OpenInAppRecord = { namespace: ns, path: entry.path, version: current.version, contentId: current.contentId ?? "", name, openedAt: Date.now(), lockId };
  await openInApp.put(record);
  return { file: new File([bytes as BlobPart], name, { type: fileKind(name).mime }), record };
}

export function canShareFile(file: File): boolean {
  const nav = navigator as Navigator & { canShare?: (d: ShareData) => boolean };
  return typeof nav.share === "function" && typeof nav.canShare === "function" && nav.canShare({ files: [file] });
}

function Prepared({ ns, entry }: { ns: string; entry: Entry }) {
  const close = useModalClose();
  // Prepared once for the file the sheet opened on: a newer version that arrives meanwhile is not shared unseen.
  const prepared = useAsync(() => prepareOpenInApp(ns, entry), [ns, entry.path]);
  const file = prepared.data?.file;
  // A browser that shares no files saves it, and the other app opens it from there.
  const shares = !file || canShareFile(file);
  const go = async () => {
    if (!file) return;
    if (shares) {
      try {
        await navigator.share({ files: [file], title: file.name });
      } catch (e) {
        if ((e as { name?: string }).name !== "AbortError") throw e;
        return;
      }
    } else {
      triggerDownload(filesApi.fileUrl(ns, entry.path), file.name);
    }
    close();
  };
  if (prepared.error) return <Failed error={prepared.error} onRetry={prepared.reload} />;
  return (
    <>
      <SlowLine active={!file} />
      <ModalActions className="mt-1">
        <ActionButton variant="default" onClick={go} disabled={!file}>
          {shares ? <Share aria-hidden="true" className="size-[18px]" /> : <Download aria-hidden="true" className="size-[18px]" />}
          {!file ? "Getting it ready…" : shares ? "Choose an app" : "Download it"}
        </ActionButton>
      </ModalActions>
    </>
  );
}

export function OpenInAppSheet({ ns, entry, onClose }: { ns: string; entry: Entry; onClose(): void }) {
  return (
    <Modal title="Open in another app" description="Edit it there, then come back here and replace this file with the new version." onClose={onClose}>
      <Prepared ns={ns} entry={entry} />
    </Modal>
  );
}

/** The new version of a file that was opened in another app is here: it is not in use there any more. */
export function cameBack(rec: OpenInAppRecord): Promise<unknown> {
  if (rec.lockId) void filesApi.releaseLock(rec.namespace, rec.lockId).catch(() => undefined);
  return openInApp.remove(rec.namespace, rec.path);
}

/** Its new version will not come back: a row of Settings (ui/more/OpenedInApps.tsx). */
export function forgetOpenInApp(rec: OpenInAppRecord): Promise<void> {
  return cameBack(rec).then(() => void toast("Removed."));
}

/**
 * Replaces a file with one that the owner picks: `choose` opens the picker, and `field` stands anywhere on the page. A
 * file that was opened in another app from here is replaced as it was then; if it has changed since, the owner is asked.
 */
export function useReplace(ns: string, entry: Entry | null, opened: OpenInAppRecord | null, onDone: () => void): { choose: () => void; field: ReactNode } {
  const input = useRef<HTMLInputElement>(null);
  const replace = async (file: File) => {
    if (!entry) return;
    // The new bytes replace this file, whatever the picked file is called.
    const res = await upload(ns, parentOf(entry.path), [{ blob: file, path: entry.path, base: { version: opened?.version ?? entry.version } }]);
    if (!res || res.failed > 0) return;
    if (opened && res.skipped === 0) await cameBack(opened);
    if (res.done > 0) toast("Replaced. The version before stays in its versions.", "success");
    onDone();
  };
  return {
    choose: () => input.current?.click(),
    field: (
      <input
        ref={input}
        type="file"
        hidden
        data-slot="replace-with"
        onChange={(e) => {
          const f = e.currentTarget.files?.[0];
          e.currentTarget.value = "";
          if (f) void replace(f).catch(reportError);
        }}
      />
    ),
  };
}
