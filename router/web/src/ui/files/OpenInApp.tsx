import { useRef, useState } from "preact/hooks";
import { D, type Entry } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { triggerDownload } from "../../files/download.ts";
import type { FileKind } from "../../files/fileTypes.ts";
import { baseName } from "../../files/paths.ts";
import { openInApp, type OpenInAppRecord } from "../../files/records.ts";
import { relativeTime } from "../../lib/format.ts";
import { toast } from "../../state/app.ts";
import { ActionButton, Icon, reportError, Sheet, useAsync } from "../kit.tsx";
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
    <Sheet title="Open in app" onClose={onClose}>
      <p class="muted small-text" style={{ marginTop: 0 }}>
        Edit it in another app, then come back and use “Replace with new version” (or share the edited file back to Lunafold).
      </p>
      {prepared.error ? <p class="banner error">{String((prepared.error as Error).message ?? prepared.error)}</p> : null}
      <div class="actions">
        <ActionButton class="btn primary block" onClick={share} disabled={!prepared.data}>
          <Icon name="share" size={18} /> {prepared.data ? "Choose an app" : "Preparing…"}
        </ActionButton>
      </div>
    </Sheet>
  );
}

export function ReplaceButton({ ns, entry, onDone }: { ns: string; entry: Entry; onDone(): void }) {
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
      <button class="btn" onClick={() => setAsk(true)}>
        <Icon name="upload" size={18} /> Replace with new version
      </button>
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
        <Sheet title="Replace with new version" onClose={() => setAsk(false)}>
          <p class="small-text">
            {record.data
              ? `Based on the version you opened ${relativeTime(record.data.openedAt)}. If the file changed since, you choose what to keep.`
              : "Based on the current version."}
          </p>
          <div class="actions">
            <button
              class="btn primary block"
              onClick={() => {
                setAsk(false);
                input.current?.click();
              }}
            >
              Choose the edited file
            </button>
          </div>
        </Sheet>
      ) : null}
      {uploader.sheet}
    </>
  );
}

export function forgetOpenInApp(rec: OpenInAppRecord): Promise<void> {
  if (rec.lockId) void filesApi.releaseLock(rec.namespace, rec.lockId).catch(() => undefined);
  return openInApp.remove(rec.namespace, rec.path).then(() => toast("Removed."));
}
