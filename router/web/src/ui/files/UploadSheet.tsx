import { useState } from "preact/hooks";
import type { Base, Entry } from "../../contract.ts";
import { guessPasskeyName } from "../../auth/passkeys.ts";
import { joinPath } from "../../files/paths.ts";
import { uploadAll, type ConflictChoice, type ItemState, type UploadItem, type UploadSummary } from "../../files/uploadFlow.ts";
import { formatBytes, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { choose, confirm } from "../dialogs.tsx";
import { reportError, Sheet } from "../kit.tsx";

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
      <ul class="small-text mono">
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

  const sheet =
    items && items.length ? (
      <Sheet title={summary ? "Upload finished" : "Uploading"} onClose={() => (summary ? setItems(null) : undefined)}>
        <div class="list">
          {items.map((it) => (
            <div key={it.path} class="list-item" style={{ flexDirection: "column", alignItems: "stretch", gap: "4px" }}>
              <span class="title small-text">
                <RemoteText text={it.path} />
              </span>
              {it.status === "hashing" || it.status === "uploading" ? (
                <div class="progress" aria-label={`${STATUS_TEXT[it.status]} ${it.path}`}>
                  <div style={{ width: `${it.totalBytes ? Math.round((100 * it.doneBytes) / it.totalBytes) : 100}%` }} />
                </div>
              ) : null}
              <span class={it.status === "failed" ? "meta" : "meta"} style={it.status === "failed" ? { color: "var(--danger)" } : undefined}>
                {STATUS_TEXT[it.status]}
                {it.detail ? (
                  <>
                    {": "}
                    <RemoteText text={it.detail} />
                  </>
                ) : null}
              </span>
            </div>
          ))}
        </div>
        {summary ? (
          <div class="actions">
            <button class="btn block" onClick={() => setItems(null)}>
              Close
            </button>
          </div>
        ) : null}
      </Sheet>
    ) : null;

  return { start, sheet, busy: !!items && !summary };
}
