import { D, type Base, type Change, type CommitRequest, type CommitResult, type ConflictOf, type Entry, type PutChange } from "../contract.ts";
import { ApiError, isApiError } from "../api/errors.ts";
import { filesApi } from "../api/routes.ts";
import { idempotencyKey } from "../lib/ulid.ts";
import { chunkRanges, hashBlob, type HashedFile } from "./chunker.ts";
import { conflictCopyPath } from "./conflictName.ts";

// Web uploads (files-api.md §11.1): hash in the page, `blobs/missing`, PUT the missing chunks
// (`uploadConcurrency` in parallel), then one commit per ≤ commitMaxChanges files.

export interface PreparedFile {
  blob: Blob;
  path: string;
  hashed: HashedFile;
  mtimeMs: number;
  /** When the chunks were last confirmed stored (blobRecheckAfterMs). */
  uploadedAt: number;
}

export interface Progress {
  phase: "hashing" | "uploading" | "committing";
  doneBytes: number;
  totalBytes: number;
}

export interface UploadOptions {
  onProgress?: (p: Progress) => void;
  signal?: AbortSignal;
  /** `caps.blobMissingQueryMax` from status (config.md §8). */
  missingQueryMax?: number;
  /** The chunks on their way in one upload of several files, by hash: files with the same contents send them once. */
  sending?: Map<string, Promise<unknown>>;
}

export class TooLargeError extends Error {
  constructor(readonly size: number) {
    super(`Files above ${D.maxFileBytes} bytes cannot be uploaded from the web page`);
    this.name = "TooLargeError";
  }
}

export async function runPool<T>(items: T[], concurrency: number, fn: (item: T, index: number) => Promise<void>): Promise<void> {
  let next = 0;
  const workers = Array.from({ length: Math.max(1, Math.min(concurrency, items.length)) }, async () => {
    while (next < items.length) {
      const i = next++;
      await fn(items[i]!, i);
    }
  });
  await Promise.all(workers);
}

/** Missing check then PUT of the missing chunks; returns once every chunk is stored. */
export async function uploadChunks(blob: Blob, hashed: HashedFile, opts: UploadOptions = {}): Promise<void> {
  const ranges = chunkRanges(blob.size);
  const unique = [...new Set(hashed.chunks.map((c) => c.sha256))];
  const batch = Math.max(1, opts.missingQueryMax ?? D.blobMissingQueryMax);
  const missing = new Set<string>();
  for (let i = 0; i < unique.length; i += batch) {
    const res = await filesApi.blobsMissing(unique.slice(i, i + batch));
    for (const h of res.missing) missing.add(h);
  }
  const todo = hashed.chunks.map((c, i) => ({ c, range: ranges[i]! })).filter(({ c }) => missing.delete(c.sha256));
  let done = 0;
  const total = todo.reduce((n, t) => n + t.c.size, 0);
  opts.onProgress?.({ phase: "uploading", doneBytes: 0, totalBytes: total });
  await runPool(todo, D.uploadConcurrency, async ({ c, range }) => {
    if (opts.signal?.aborted) throw new DOMException("Aborted", "AbortError");
    const put = opts.sending?.get(c.sha256) ?? filesApi.putBlob(c.sha256, blob.slice(range[0], range[1]), opts.signal);
    opts.sending?.set(c.sha256, put);
    await put;
    done += c.size;
    opts.onProgress?.({ phase: "uploading", doneBytes: done, totalBytes: total });
  });
}

/** Hashes and uploads one file's bytes (no commit). */
export async function prepareFile(blob: Blob, path: string, opts: UploadOptions = {}): Promise<PreparedFile> {
  if (blob.size > D.maxFileBytes) throw new TooLargeError(blob.size);
  const hashed = await hashBlob(blob, {
    signal: opts.signal,
    onProgress: (doneBytes, totalBytes) => opts.onProgress?.({ phase: "hashing", doneBytes, totalBytes }),
  });
  await uploadChunks(blob, hashed, opts);
  const mtime = (blob as File).lastModified;
  return { blob, path, hashed, mtimeMs: typeof mtime === "number" && mtime > 0 ? mtime : Date.now(), uploadedAt: Date.now() };
}

/** Re-runs the missing check when the upload is older than blobRecheckAfterMs (state.md §2.2). */
export async function recheckIfStale(p: PreparedFile, opts: UploadOptions = {}): Promise<void> {
  if (Date.now() - p.uploadedAt <= D.blobRecheckAfterMs) return;
  await uploadChunks(p.blob, p.hashed, opts);
  p.uploadedAt = Date.now();
}

export function putChange(p: PreparedFile, base: Base, extra: { path?: string; exec?: boolean; conflictOf?: ConflictOf; mtimeMs?: number } = {}): PutChange {
  const change: PutChange = {
    op: "put",
    path: extra.path ?? p.path,
    base,
    kind: "file",
    size: p.hashed.size,
    chunks: p.hashed.chunks,
    crc32: p.hashed.crc32,
    contentId: p.hashed.contentId,
    exec: extra.exec ?? false,
    mtimeMs: extra.mtimeMs ?? p.mtimeMs,
  };
  if (extra.conflictOf) change.conflictOf = extra.conflictOf;
  return change;
}

export interface CommitOptions {
  message: string;
  allowProtected?: boolean;
  autoParents?: boolean;
}

/** `409 conflict` details: every failing change (state.md §4.2 step 6). */
export interface ConflictInfo {
  path: string;
  expected: Base;
  current: Entry | null;
  /** A big file is there (data-moves.md §4.5). */
  data?: true;
}

export function conflictsOf(e: unknown): ConflictInfo[] {
  if (!isApiError(e, "conflict")) return [];
  const list = (e as ApiError).details.conflicts;
  return Array.isArray(list) ? (list as ConflictInfo[]) : [];
}

/** True when a change's intended result is already current (state.md §4.2 step 3, CR-39). */
async function alreadyCurrent(ns: string, change: Change): Promise<boolean> {
  try {
    if (change.op === "put") {
      const cur = await filesApi.entry(ns, change.path);
      return cur.contentId === change.contentId;
    }
    if (change.op === "delete") {
      await filesApi.entry(ns, change.path);
      return false;
    }
  } catch (e) {
    if (isApiError(e, "not_found")) return change.op === "delete";
    throw e;
  }
  return false;
}

function changePath(change: Change): string {
  return change.op === "move" || change.op === "copy" ? change.to : change.path;
}

/** A change a `409 conflict` reports, whose intended result is what the router already has (CR-39). */
export function isCurrentPerConflict(change: Change, current: Entry | null): boolean {
  // The hub's entry of a big file is what the file was before: it says nothing about what is there.
  if (current?.data) return false;
  if (change.op === "put") return !!current && current.kind === change.kind && current.contentId === change.contentId;
  if (change.op === "delete") return current === null;
  return false;
}

/**
 * Commits `changes` under one idempotency key (reused by the HTTP retries). On `idempotency_expired` the request
 * is rebuilt from current state: changes already current are dropped, the rest go out under a new key. A `409
 * conflict` whose every conflicting change is already current (a retry that raced its own first attempt, or the same
 * bytes saved twice) counts those as done the same way (state.md §4.2 step 3).
 */
export async function commit(ns: string, changes: Change[], opts: CommitOptions): Promise<CommitResult | null> {
  const build = (list: Change[]): CommitRequest => ({
    idempotencyKey: idempotencyKey(),
    changes: list,
    options: { autoParents: opts.autoParents ?? true, ...(opts.allowProtected ? { allowProtected: true as const } : {}) },
    message: opts.message,
  });
  try {
    return await filesApi.commit(ns, build(changes));
  } catch (e) {
    const conflicts = conflictsOf(e);
    if (conflicts.length > 0) {
      const done = new Set<string>();
      for (const c of conflicts) {
        const change = changes.find((x) => changePath(x) === c.path);
        if (!change || !isCurrentPerConflict(change, c.current ?? null)) throw e;
        done.add(c.path);
      }
      const rest = changes.filter((x) => !done.has(changePath(x)));
      return rest.length === 0 ? null : filesApi.commit(ns, build(rest));
    }
    if (!isApiError(e, "idempotency_expired")) throw e;
    const remaining: Change[] = [];
    for (const c of changes) if (!(await alreadyCurrent(ns, c))) remaining.push(c);
    if (remaining.length === 0) return null;
    return filesApi.commit(ns, build(remaining));
  }
}

/** Splits puts into commits of at most commitMaxChanges (folder uploads). */
export function splitCommits<T>(items: T[], max: number = D.commitMaxChanges): T[][] {
  const out: T[][] = [];
  for (let i = 0; i < items.length; i += max) out.push(items.slice(i, i + max));
  return out;
}

/**
 * "Keep both": commits our content to the conflict-copy name with `base {absent}` and `conflictOf`
 * (state.md §8; the web page makes copies only on the owner's choice). Tries ` 2`, ` 3`, … when a name is taken.
 */
export async function saveAsConflictCopy(
  ns: string,
  p: PreparedFile,
  originalPath: string,
  deviceName: string,
  opts: CommitOptions,
  at: number = Date.now(),
): Promise<{ result: CommitResult | null; path: string }> {
  for (let n = 1; n <= 20; n++) {
    const path = conflictCopyPath(originalPath, deviceName, at, n);
    try {
      const result = await commit(ns, [putChange(p, { absent: true }, { path, conflictOf: { path: originalPath, deviceName, at } })], opts);
      return { result, path };
    } catch (e) {
      if (isApiError(e, "conflict", "case_conflict")) continue;
      throw e;
    }
  }
  throw new Error("No free conflict-copy name");
}

/** Base for "overwrite" after a 409: the current version, or absent when the file is gone. */
export function overwriteBase(current: Entry | null): Base {
  return current ? { version: current.version } : { absent: true };
}
