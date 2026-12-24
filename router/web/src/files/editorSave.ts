import { D, type Base, type Entry, type Lock } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { filesApi } from "../api/routes.ts";
import { etagOf } from "./chunker.ts";
import { encodeText, type TextMeta } from "./editorDoc.ts";
import { isProtectedPath } from "./pathRules.ts";
import { commit, conflictsOf, prepareFile, putChange, saveAsConflictCopy, type CommitOptions } from "./upload.ts";

// Editor saves (files-api.md §11.2): base = the ETag of the loaded content; 409 → merge, overwrite, conflict copy
// or, when the file is gone (`current: null`), save as a new file.

export interface OpenDoc {
  ns: string;
  path: string;
  /** ETag of the content the editor was loaded from (or last saved). */
  etag: string;
  exec: boolean;
  meta: TextMeta;
}

export type SaveResult =
  | { kind: "saved"; etag: string; version: number | null }
  | { kind: "conflict"; current: Entry | null }
  | { kind: "copy"; path: string };

async function commitOpts(doc: OpenDoc): Promise<CommitOptions> {
  return { message: "web edit", autoParents: true, allowProtected: (await isProtectedPath(doc.ns, doc.path)) || undefined };
}

/** One save attempt against `base` (default: the opened ETag). */
export async function saveDoc(doc: OpenDoc, text: string, base?: Base): Promise<SaveResult> {
  const bytes = encodeText(text, doc.meta);
  const prepared = await prepareFile(new Blob([bytes as BlobPart]), doc.path);
  try {
    const result = await commit(doc.ns, [putChange(prepared, base ?? { etag: doc.etag }, { exec: doc.exec, mtimeMs: Date.now() })], await commitOpts(doc));
    const entry = result?.results[0]?.entry ?? null;
    return { kind: "saved", etag: entry?.etag ?? etagOf(prepared.hashed.contentId), version: entry?.version ?? null };
  } catch (e) {
    const conflicts = conflictsOf(e);
    if (conflicts.length > 0) return { kind: "conflict", current: conflicts[0]!.current };
    throw e;
  }
}

/** "Save as conflict copy" from the conflict dialog. */
export async function saveDocAsCopy(doc: OpenDoc, text: string, deviceName: string): Promise<SaveResult> {
  const bytes = encodeText(text, doc.meta);
  const prepared = await prepareFile(new Blob([bytes as BlobPart]), doc.path);
  const { path } = await saveAsConflictCopy(doc.ns, prepared, doc.path, deviceName, await commitOpts(doc));
  return { kind: "copy", path };
}

/** Informational editing lock (files-api.md §11.2 step 2), refreshed every editingLockRefreshS. */
export class EditingLock {
  private lock: Lock | null = null;
  private timer: ReturnType<typeof setInterval> | null = null;
  /** The editor closed, perhaps before the hub had answered. */
  private over = false;

  constructor(
    private readonly ns: string,
    private readonly path: string,
  ) {}

  async acquire(): Promise<void> {
    try {
      this.lock = await filesApi.createLock(this.ns, { path: this.path, reason: "editing", informational: true, timeoutS: D.editingLockTtlS });
    } catch (e) {
      // Informational only: it never blocks editing (DESIGN §16.5).
      if (!isApiError(e)) throw e;
      return;
    }
    if (this.over) return this.release();
    this.timer = setInterval(() => void this.refresh(), D.editingLockRefreshS * 1000);
  }

  private async refresh(): Promise<void> {
    if (!this.lock) return;
    try {
      this.lock = await filesApi.refreshLock(this.ns, this.lock.lockId, D.editingLockTtlS);
    } catch (e) {
      if (isApiError(e, "not_found")) await this.acquireAgain();
    }
  }

  private async acquireAgain(): Promise<void> {
    if (this.timer) clearInterval(this.timer);
    this.timer = null;
    this.lock = null;
    await this.acquire();
  }

  /** Deletes the lock; `keepalive` lets it finish while the page unloads. */
  release(keepalive = false): void {
    this.over = true;
    if (this.timer) clearInterval(this.timer);
    this.timer = null;
    const l = this.lock;
    this.lock = null;
    if (l) void filesApi.releaseLock(this.ns, l.lockId, false, keepalive).catch(() => undefined);
  }

  get current(): Lock | null {
    return this.lock;
  }
}
