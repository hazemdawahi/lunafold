import { useRef, useState } from "react";
import { Share, Upload } from "lucide-react";
import { D, type Entry } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { triggerDownload } from "../../files/download.ts";
import type { FileKind } from "../../files/fileTypes.ts";
import { baseName } from "../../files/paths.ts";
import { openInApp, type OpenInAppRecord } from "../../files/records.ts";
import { relativeTime } from "../../lib/format.ts";
import { toast } from "../../state/app.ts";
import { ActionButton, Button, Modal, ModalActions, Notice, reportError, useAsync } from "../kit.tsx";
import { itemsFromFiles, useUploader } from "./UploadSheet.tsx";

// Open in app and "Replace with new version" (files-api.md §11.3): the record keeps the version that was shared, and
// the save-back commit uses it as its base so an edit made meanwhile gives a 409, never a silent loss.

/** Prepares the share: the bytes, the record and the informational `open_in_app` lock. */
export async function prepareOpenInApp(ns: string, entry: Entry, kind: FileKind): Promise<{ file: File; record: OpenInAppRecord }> {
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
  return { file: new File([bytes as BlobPart], name, { type: kind.mime }), record };
}

export function canShareFile(file: File): boolean {
  const nav = navigator as Navigator & { canShare?: (d: ShareData) => boolean };
  return typeof nav.share === "function" && typeof nav.canShare === "function" && nav.canShare({ files: [file] });
}

export function OpenInAppSheet({ ns, entry, kind, onClose }: { ns: string; entry: Entry; kind: FileKind; onClose(): void }) {
  // Prepared once for the file the sheet opened on: a newer version that arrives meanwhile is not shared unseen.
  const prepared = useAsync(() => prepareOpenInApp(ns, entry, kind), [ns, entry.path]);
  const share = async () => {
    const p = prepared.data;
    if (!p) return;
    if (canShareFile(p.file)) {
      try {
        await navigator.share({ files: [p.file], title: p.file.name });
      } catch (e) {
        if ((e as { name?: string }).name !== "AbortError") throw e;
        return;
      }
    } else {
      triggerDownload(filesApi.fileUrl(ns, entry.path), p.file.name);
    }
    onClose();
  };
  return (
    <Modal title="Open in app" description="Edit it in another app, then come back and use “Replace with new version” (or share the edited file back to Lunafold)." onClose={onClose}>
      {prepared.error ? (
        <Notice tone="error" role="alert">
          {describeError(prepared.error)}
        </Notice>
      ) : null}
      <ModalActions className={prepared.error ? undefined : "mt-1"}>
        <ActionButton variant="default" onClick={share} disabled={!prepared.data}>
          <Share aria-hidden="true" className="size-[18px]" />
          {prepared.data ? "Choose an app" : "Preparing…"}
        </ActionButton>
      </ModalActions>
    </Modal>
  );
}

/** `className` draws the button as something else than the outline button: a row of the file screen's list of actions. */
export function ReplaceButton({ ns, entry, onDone, className }: { ns: string; entry: Entry; onDone(): void; className?: string }) {
  const input = useRef<HTMLInputElement>(null);
  const record = useAsync(() => openInApp.get(ns, entry.path), [ns, entry.path]);
  const [ask, setAsk] = useState(false);
  const uploader = useUploader(ns, onDone);
  const dir = entry.path.includes("/") ? entry.path.slice(0, entry.path.lastIndexOf("/")) : "";

  const pick = async (file: File) => {
    const rec = record.data ?? null;
    const version = rec ? rec.version : entry.version;
    const [item] = itemsFromFiles(dir, [file], { version });
    // The new bytes replace this file whatever the picked file is called.
    const res = await uploader.start([{ ...item!, path: entry.path }]);
    if (rec && res && res.failed === 0 && res.skipped === 0) {
      if (rec.lockId) void filesApi.releaseLock(ns, rec.lockId).catch(() => undefined);
      await openInApp.remove(ns, entry.path);
      record.reload();
    }
  };

  return (
    <>
      {className ? (
        <button type="button" className={className} onClick={() => setAsk(true)}>
          <Upload aria-hidden="true" />
          Replace with new version
        </button>
      ) : (
        <Button variant="outline" onClick={() => setAsk(true)}>
          <Upload aria-hidden="true" className="size-[18px]" />
          Replace with new version
        </Button>
      )}
      <input
        ref={input}
        type="file"
        hidden
        onChange={(e) => {
          const f = e.currentTarget.files?.[0];
          e.currentTarget.value = "";
          if (f) void pick(f).catch(reportError);
        }}
      />
      {ask ? (
        <Modal
          title="Replace with new version"
          description={record.data ? `Based on the version you opened ${relativeTime(record.data.openedAt)}. If the file changed since, you choose what to keep.` : "Based on the current version."}
          onClose={() => setAsk(false)}
        >
          <ModalActions className="mt-1">
            <Button
              onClick={() => {
                setAsk(false);
                input.current?.click();
              }}
            >
              Choose the edited file
            </Button>
          </ModalActions>
        </Modal>
      ) : null}
      {uploader.sheet}
    </>
  );
}

export function forgetOpenInApp(rec: OpenInAppRecord): Promise<void> {
  if (rec.lockId) void filesApi.releaseLock(rec.namespace, rec.lockId).catch(() => undefined);
  return openInApp.remove(rec.namespace, rec.path).then(() => toast("Removed."));
}
