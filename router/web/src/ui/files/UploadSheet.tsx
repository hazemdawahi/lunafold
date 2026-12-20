import { useState } from "react";
import type { Base, Entry } from "../../contract.ts";
import { guessPasskeyName } from "../../auth/passkeys.ts";
import { joinPath } from "../../files/paths.ts";
import { uploadAll, type ConflictChoice, type ItemState, type UploadItem, type UploadSummary } from "../../files/uploadFlow.ts";
import { formatBytes, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { choose, confirm } from "../dialogs.tsx";
import { Button, Modal, ModalActions, reportError } from "../kit.tsx";
import { cn } from "@/lib/utils";

// Upload progress and the per-file conflict question (files-api.md §11.1 step 4).

export function webDeviceName(): string {
  return guessPasskeyName();
}

export async function askConflict(path: string, current: Entry | null): Promise<ConflictChoice> {
  const body = current ? (
    <p>
      <RemoteText text={path} /> was changed by <RemoteText text={current.deviceName} /> {relativeTime(current.committedAt)} ({formatBytes(current.size)}).
    </p>
  ) : (
    <p>
      <RemoteText text={path} /> was deleted or moved meanwhile.
    </p>
  );
  const choice = await choose<ConflictChoice>("This file changed", body, [
    { id: "keep_both", label: "Keep both (save mine as a copy)", kind: "primary" },
    { id: "overwrite", label: current ? "Replace theirs with mine" : "Save mine here", kind: "danger" },
    { id: "skip", label: "Keep theirs" },
  ]);
  return choice ?? "skip";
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
      </ul>
      <p>Continue only if you trust the content. Your passkey is needed.</p>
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

const STATUS_TEXT: Record<string, string> = {
  waiting: "waiting",
  hashing: "reading",
  uploading: "uploading",
  committing: "saving",
  done: "done",
  copied: "saved as a copy",
  skipped: "skipped",
  failed: "failed",
};

function UploadRow({ it }: { it: ItemState }) {
  const moving = it.status === "hashing" || it.status === "uploading";
  const percent = it.totalBytes ? Math.round((100 * it.doneBytes) / it.totalBytes) : 100;
  return (
    <div data-slot="upload-row" data-status={it.status} className="flex flex-col gap-1.5 rounded-xl border bg-card px-3.5 py-2.5">
      <span className="truncate text-sm leading-5 font-medium">
        <RemoteText text={it.path} />
      </span>
      {moving ? (
        <div role="progressbar" aria-label={`${STATUS_TEXT[it.status]} ${it.path}`} aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent} className="h-1.5 overflow-hidden rounded-full bg-muted">
          <div className="h-full rounded-full bg-primary transition-[width] duration-200" style={{ width: `${percent}%` }} />
        </div>
      ) : null}
      <span className={cn("text-[13px] leading-5 [overflow-wrap:anywhere]", it.status === "failed" ? "text-destructive" : "text-muted-foreground")}>
        {STATUS_TEXT[it.status]}
        {it.detail ? (
          <>
            {": "}
            <RemoteText text={it.detail} />
          </>
        ) : null}
      </span>
    </div>
  );
}

export function useUploader(ns: string, onDone: () => void) {
  const [items, setItems] = useState<ItemState[] | null>(null);
  const [summary, setSummary] = useState<UploadSummary | null>(null);

  const start = async (list: UploadItem[]): Promise<UploadSummary | null> => {
    if (list.length === 0) return null;
    setSummary(null);
    setItems(list.map((it) => ({ path: it.path, status: "waiting", doneBytes: 0, totalBytes: it.blob.size })));
    try {
      const res = await uploadAll(ns, list, {
        deviceName: webDeviceName(),
        missingQueryMax: app.get().status?.caps.blobMissingQueryMax,
        resolveConflict: askConflict,
        allowProtected: askProtected,
        onItem: (i, s) => setItems((prev) => (prev ? prev.map((x, j) => (j === i ? s : x)) : prev)),
      });
      setSummary(res);
      if (res.failed === 0 && res.skipped === 0) {
        toast(`Uploaded ${res.done + res.copied} file${res.done + res.copied === 1 ? "" : "s"}.`, "success");
        setItems(null);
      }
      return res;
    } catch (e) {
      reportError(e);
      setItems(null);
      return null;
    } finally {
      onDone();
    }
  };

  // While files are on their way the sheet stays: it closes once the upload has ended.
  const sheet =
    items && items.length ? (
      <Modal title={summary ? "Upload finished" : "Uploading"} onClose={() => (summary ? setItems(null) : undefined)}>
        <div data-slot="upload-list" className="flex flex-col gap-2">
          {items.map((it) => (
            <UploadRow key={it.path} it={it} />
          ))}
        </div>
        {summary ? (
          <ModalActions>
            <Button variant="outline" onClick={() => setItems(null)}>
              Done
            </Button>
          </ModalActions>
        ) : null}
      </Modal>
    ) : null;

  return { start, sheet, busy: !!items && !summary };
}
