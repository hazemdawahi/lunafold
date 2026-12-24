import { app, toast, whenSignedOut } from "../state/app.ts";
import { createStore, Emitter } from "../state/store.ts";
import { baseName } from "./paths.ts";
import { uploadAll, type ItemState, type UploadFlowDeps, type UploadItem, type UploadSummary } from "./uploadFlow.ts";

// The uploads of this page, by the folder they go into. They belong to the page and not to a screen: an upload goes on
// while the owner looks at something else, its folder shows it, and a toast says when it has ended somewhere out of
// sight. Nothing is saved before every file of an upload has reached the hub, so one that is stopped leaves nothing.

export interface UploadingFile extends ItemState {
  /** The file's own size: `totalBytes` counts what a phase has to do. */
  size: number;
}

export interface UploadBatch {
  id: number;
  ns: string;
  dir: string;
  files: readonly UploadingFile[];
  /** It has ended, and the files in it did not get there. */
  ended: boolean;
}

export const uploads = createStore<{ batches: readonly UploadBatch[] }>({ batches: [] });
/** An upload has ended: its folder reads itself again at once. */
export const uploadEnded = new Emitter<{ ns: string; dir: string }>();

/** What the upload asks the owner (ui/files/UploadSheet.tsx). */
export type UploadQuestions = Pick<UploadFlowDeps, "resolveConflict" | "allowProtected" | "deviceName">;

interface Running {
  given: readonly UploadItem[];
  ask: UploadQuestions;
  stop: AbortController;
}
const running = new Map<number, Running>();
let nextId = 1;

const change = (id: number, to: (b: UploadBatch) => UploadBatch | null) =>
  uploads.set((s) => ({ batches: s.batches.flatMap((b) => (b.id === id ? (to(b) ?? []) : [b])) }));

/** Folders on the screen now: what ends there is seen and needs no toast. */
const inView = new Map<string, number>();
const keyOf = (ns: string, dir: string) => `${ns}:${dir}`;

export function folderInView(ns: string, dir: string): () => void {
  const key = keyOf(ns, dir);
  inView.set(key, (inView.get(key) ?? 0) + 1);
  return () => {
    const n = (inView.get(key) ?? 1) - 1;
    if (n > 0) inView.set(key, n);
    else inView.delete(key);
  };
}

/** Leaving the page would end an upload: the browser asks first, as long as one goes on. */
const askBeforeLeaving = (e: BeforeUnloadEvent) => e.preventDefault();
function guardThePage(): void {
  if (typeof window === "undefined") return;
  if (running.size > 0) window.addEventListener("beforeunload", askBeforeLeaving);
  else window.removeEventListener("beforeunload", askBeforeLeaving);
}

const files = (n: number) => `${n} file${n === 1 ? "" : "s"}`;

/** Sends files into a folder. Resolves with what became of them, or with null when the owner stopped it. */
export async function startUpload(ns: string, dir: string, given: readonly UploadItem[], ask: UploadQuestions): Promise<UploadSummary | null> {
  if (given.length === 0) return null;
  const id = nextId++;
  const stop = new AbortController();
  running.set(id, { given, ask, stop });
  guardThePage();
  const waiting = given.map((it): UploadingFile => ({ path: it.path, size: it.blob.size, status: "waiting", doneBytes: 0, totalBytes: it.blob.size }));
  uploads.set((s) => ({ batches: [...s.batches, { id, ns, dir, files: waiting, ended: false }] }));
  try {
    const summary = await uploadAll(ns, [...given], {
      ...ask,
      signal: stop.signal,
      missingQueryMax: app.get().status?.caps.blobMissingQueryMax,
      onItem: (i, state) => change(id, (b) => ({ ...b, files: b.files.map((f, n) => (n === i ? { ...f, ...state } : f)) })),
    });
    // Signed out meanwhile: there is no folder to show it in.
    if (!running.has(id)) return null;
    const failed = (f: ItemState) => f.status === "failed";
    change(id, (b) => (summary.failed > 0 ? { ...b, ended: true, files: b.files.filter(failed) } : null));
    keepForRetry(id, failed);
    said(ns, dir, summary);
    return summary;
  } catch (e) {
    change(id, () => null);
    running.delete(id);
    if (stop.signal.aborted) return null;
    throw e;
  } finally {
    guardThePage();
    uploadEnded.emit({ ns, dir });
  }
}

/** The files that did not get there stay, so that one tap sends them again. */
function keepForRetry(id: number, failed: (f: ItemState) => boolean): void {
  const r = running.get(id);
  running.delete(id);
  const left = new Set(uploads.get().batches.find((b) => b.id === id)?.files.filter(failed).map((f) => f.path));
  if (r && left.size > 0) again.set(id, { ...r, given: r.given.filter((it) => left.has(it.path)) });
}
const again = new Map<number, Running>();

function said(ns: string, dir: string, { done, copied, failed }: UploadSummary): void {
  const there = done + copied;
  if (inView.has(keyOf(ns, dir)) || there + failed === 0) return;
  const where = dir ? ` to ${baseName(dir)}` : "";
  if (failed > 0) toast(`${files(failed)} not uploaded${where}.`, "error");
  else toast(`Uploaded ${files(there)}${where}.`, "success");
}

/** Stops an upload that goes on: nothing of it is saved. */
export function stopUpload(id: number): void {
  running.get(id)?.stop.abort();
}

/** Sends the files again that did not get there. */
export function retryUpload(id: number): Promise<UploadSummary | null> {
  const batch = uploads.get().batches.find((b) => b.id === id);
  const r = again.get(id);
  dropUpload(id);
  return batch && r ? startUpload(batch.ns, batch.dir, r.given, r.ask) : Promise.resolve(null);
}

/** Takes an upload that has ended off the screen. */
export function dropUpload(id: number): void {
  again.delete(id);
  change(id, (b) => (b.ended ? null : b));
}

/** How much of the work each phase is, in the eye of the one who waits. */
const PHASE = { read: 0.08, sent: 0.95 };

/** How far one file is, from 0 to 1. */
export function shareOf(f: UploadingFile): number {
  const part = f.totalBytes > 0 ? Math.min(1, f.doneBytes / f.totalBytes) : 1;
  switch (f.status) {
    case "waiting":
      return 0;
    case "hashing":
      return PHASE.read * part;
    case "uploading":
      return PHASE.read + (PHASE.sent - PHASE.read) * part;
    case "committing":
      return PHASE.sent;
    default:
      return 1;
  }
}

/** How far an upload is, by the size of its files; an empty file counts as a small one. */
export function shareOfBatch(list: readonly UploadingFile[]): number {
  const weight = (f: UploadingFile) => Math.max(1024, f.size);
  const all = list.reduce((n, f) => n + weight(f), 0);
  return all === 0 ? 1 : list.reduce((n, f) => n + weight(f) * shareOf(f), 0) / all;
}

whenSignedOut(() => {
  for (const r of running.values()) r.stop.abort();
  running.clear();
  again.clear();
  uploads.set({ batches: [] });
  guardThePage();
});
