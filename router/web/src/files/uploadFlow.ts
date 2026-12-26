import { D, isNeverSyncedIn, isProtectedIn, type Base, type Entry } from "../contract.ts";
import { describeError } from "../api/errors.ts";
import { withStepUp } from "../auth/stepUp.ts";
import { caseInsensitiveOf } from "./pathRules.ts";
import { pathProblem } from "./paths.ts";
import { ruleText } from "./ruleText.ts";
import {
  commit,
  conflictsOf,
  isCurrentPerConflict,
  overwriteBase,
  prepareFile,
  putChange,
  recheckIfStale,
  runPool,
  saveAsConflictCopy,
  splitCommits,
  TooLargeError,
  type PreparedFile,
} from "./upload.ts";

// The whole web upload (files-api.md §11.1): validate, hash and store chunks, commit in batches of commitMaxChanges,
// and resolve `409 conflict` per file (keep both / overwrite / skip). Protected paths need the owner's consent and a
// step-up (`allowProtected`, state.md §10.4).

export type ConflictChoice = "keep_both" | "overwrite" | "skip";

export interface UploadItem {
  blob: Blob;
  path: string;
  /** Default `{absent: true}` (new file); "Replace with new version" passes the recorded version. */
  base?: Base;
}

export type ItemStatus = "waiting" | "hashing" | "uploading" | "committing" | "done" | "copied" | "skipped" | "failed";

export interface ItemState {
  path: string;
  status: ItemStatus;
  doneBytes: number;
  totalBytes: number;
  /** Failure reason, or the conflict-copy path. */
  detail?: string;
  /** It failed for what it is (its name, its size): sent again it fails the same way. */
  never?: boolean;
  /** The owner is asked about it, and it waits for the answer. */
  asks?: boolean;
}

export interface UploadFlowDeps {
  /** `big`: a big file is there, which nothing from this page takes the place of (contracts/data-moves.md §4.5). */
  resolveConflict(path: string, current: Entry | null, big: boolean): Promise<ConflictChoice>;
  /** Asked once per upload when a change touches a protected path; true = go ahead (step-up follows). */
  allowProtected(paths: string[]): Promise<boolean>;
  onItem(index: number, state: ItemState): void;
  deviceName: string;
  missingQueryMax?: number;
  signal?: AbortSignal;
}

export interface UploadSummary {
  done: number;
  copied: number;
  skipped: number;
  failed: number;
}

const TOO_LARGE = "It is larger than 5 GB, the most a browser can send.";

/** Why a path cannot be uploaded from the page, or null; `caseInsensitive` is the space's flag. */
export function uploadProblem(path: string, size: number, caseInsensitive: boolean): string | null {
  const rule = pathProblem(path);
  if (rule) return ruleText(rule, "path");
  if (isNeverSyncedIn(path, caseInsensitive)) return "It never syncs: secrets stay on their own machine.";
  if (size > D.maxFileBytes) return TOO_LARGE;
  return null;
}

interface Pending {
  index: number;
  prepared: PreparedFile;
  base: Base;
}

export async function uploadAll(ns: string, items: UploadItem[], deps: UploadFlowDeps): Promise<UploadSummary> {
  const states: ItemState[] = items.map((it) => ({ path: it.path, status: "waiting", doneBytes: 0, totalBytes: it.blob.size }));
  const set = (i: number, patch: Partial<ItemState>) => {
    states[i] = { ...states[i]!, ...patch };
    deps.onItem(i, states[i]!);
  };

  const caseInsensitive = await caseInsensitiveOf(ns);
  const ready: Pending[] = [];
  const sending = new Map<string, Promise<unknown>>();
  const send = async (i: number) => {
    const it = items[i]!;
    const problem = uploadProblem(it.path, it.blob.size, caseInsensitive);
    if (problem) return set(i, { status: "failed", detail: problem, never: true });
    try {
      const prepared = await prepareFile(it.blob, it.path, {
        signal: deps.signal,
        missingQueryMax: deps.missingQueryMax,
        sending,
        onProgress: (p) => set(i, { status: p.phase === "hashing" ? "hashing" : "uploading", doneBytes: p.doneBytes, totalBytes: p.totalBytes }),
      });
      ready.push({ index: i, prepared, base: it.base ?? { absent: true } });
    } catch (e) {
      if ((e as { name?: string }).name === "AbortError") throw e;
      set(i, e instanceof TooLargeError ? { status: "failed", detail: TOO_LARGE, never: true } : { status: "failed", detail: describeError(e) });
    }
  };
  // Files of one chunk go side by side, as many as the chunks of a large file do; the large ones follow one by one.
  const all = items.map((_, i) => i);
  const oneChunk = (i: number) => items[i]!.blob.size <= D.singleChunkMaxBytes;
  await runPool(all.filter(oneChunk), D.uploadConcurrency, send);
  for (const i of all.filter((n) => !oneChunk(n))) await send(i);
  ready.sort((a, b) => a.index - b.index);
  // Stopped while the last of them arrived: nothing is saved.
  if (deps.signal?.aborted) throw new DOMException("Aborted", "AbortError");

  let protectedOk: boolean | null = null;
  const askProtected = async (paths: string[]) => {
    if (protectedOk === null) protectedOk = await deps.allowProtected(paths);
    return protectedOk;
  };

  const isProtected = (path: string) => isProtectedIn(path, caseInsensitive);
  for (const batch of splitCommits(ready)) {
    await commitBatch(ns, batch, deps, set, askProtected, isProtected);
  }

  const summary: UploadSummary = { done: 0, copied: 0, skipped: 0, failed: 0 };
  for (const s of states) {
    if (s.status === "done") summary.done++;
    else if (s.status === "copied") summary.copied++;
    else if (s.status === "skipped") summary.skipped++;
    else if (s.status === "failed") summary.failed++;
  }
  return summary;
}

async function commitBatch(
  ns: string,
  batch: Pending[],
  deps: UploadFlowDeps,
  set: (i: number, patch: Partial<ItemState>) => void,
  askProtected: (paths: string[]) => Promise<boolean>,
  isProtected: (path: string) => boolean,
): Promise<void> {
  /** What the owner says about these files, which wait for it. */
  const asked = async <T>(files: readonly Pending[], question: () => Promise<T>): Promise<T> => {
    for (const p of files) set(p.index, { asks: true });
    try {
      return await question();
    } finally {
      for (const p of files) set(p.index, { asks: false });
    }
  };
  let pending = batch;
  const guarded = pending.filter((p) => isProtected(p.prepared.path));
  let allowProtected = false;
  if (guarded.length) {
    allowProtected = await asked(guarded, () => askProtected(guarded.map((p) => p.prepared.path)));
    if (!allowProtected) {
      for (const p of guarded) set(p.index, { status: "skipped", detail: "protected path" });
      pending = pending.filter((p) => !guarded.includes(p));
    }
  }
  const opts = { message: "web upload", autoParents: true, allowProtected };
  const run = <T>(fn: () => Promise<T>) => (allowProtected ? withStepUp(fn, { reason: "Write to a protected path" }) : fn());

  // Each round removes the conflicting changes, so a batch takes at most a few rounds.
  for (let round = 0; round < 4 && pending.length > 0; round++) {
    for (const p of pending) {
      set(p.index, { status: "committing" });
      await recheckIfStale(p.prepared, { missingQueryMax: deps.missingQueryMax });
    }
    try {
      const current = pending;
      await run(() => commit(ns, current.map((p) => putChange(p.prepared, p.base)), opts));
      for (const p of pending) set(p.index, { status: "done" });
      return;
    } catch (e) {
      const conflicts = conflictsOf(e);
      if (conflicts.length === 0) {
        for (const p of pending) set(p.index, { status: "failed", detail: describeError(e) });
        return;
      }
      const next: Pending[] = [];
      for (const p of pending) {
        const c = conflicts.find((x) => x.path === p.prepared.path);
        if (!c) {
          next.push(p);
          continue;
        }
        if (isCurrentPerConflict(putChange(p.prepared, p.base), c.current ?? null)) {
          // The router already has these bytes there (CR-39): nothing to ask.
          set(p.index, { status: "done", detail: "already up to date" });
          continue;
        }
        const big = c.data === true;
        const choice = await asked([p], () => deps.resolveConflict(p.prepared.path, c.current ?? null, big));
        if (choice === "overwrite" && !big) next.push({ ...p, base: overwriteBase(c.current ?? null) });
        else if (choice !== "keep_both") set(p.index, { status: "skipped", detail: "kept the existing file" });
        else {
          try {
            const res = await run(() => saveAsConflictCopy(ns, p.prepared, p.prepared.path, deps.deviceName, opts));
            set(p.index, { status: "copied", detail: res.path });
          } catch (err) {
            set(p.index, { status: "failed", detail: describeError(err) });
          }
        }
      }
      pending = next;
    }
  }
  for (const p of pending) set(p.index, { status: "failed", detail: "It kept changing on another machine. Try again." });
}
