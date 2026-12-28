// The DO side of FilesService (webdav.md §12) for the WebDAV handler: the Worker's RouterFilesService forwards each
// call here; bytes never cross (openRead returns the entry, ingest returns the budget decision).
import { DEFAULTS, type AppPassword, type CommitRequest, type Entry, type Lock } from "../../../contracts/ts/src/index.ts";
import {
  FilesError,
  validatePath,
  type DeadProp,
  type FilesPrincipal,
  type LockListOptions,
  type LockRequest,
  type PropPatchOp,
  type PropPatchResult,
} from "../../../contracts/ts/src/files-service.ts";
import type { App } from "./app.ts";
import { parseCommitRequest } from "./files/commit-validate.ts";
import { COMMIT_ROUTE } from "./files/commit.ts";
import { isAncestor, parentOf } from "./files/tree.ts";
import type { Uploader } from "./types.ts";

type AppPasswordPrincipal = Extract<FilesPrincipal, { kind: "app_password" }>;

export type FilesCall =
  | { op: "listSpaces"; p: FilesPrincipal }
  | { op: "resolveSpace"; p: FilesPrincipal; davName: string }
  | { op: "stat"; p: FilesPrincipal; ns: string; path: string; atSeq?: number }
  | { op: "list"; p: FilesPrincipal; ns: string; dir: string; cursor: string | null; limit: number | null }
  | { op: "openRead"; p: FilesPrincipal; ns: string; path: string; ifMatch?: string; atSeq?: number }
  | { op: "ingest"; p: FilesPrincipal; declaredLength: number | null }
  | { op: "commit"; p: FilesPrincipal; ns: string; req: CommitRequest }
  | { op: "locks.list"; p: FilesPrincipal; ns: string; opts: LockListOptions }
  | { op: "locks.acquire"; p: FilesPrincipal; ns: string; req: LockRequest }
  | { op: "locks.refresh"; p: FilesPrincipal; ns: string; token: string; timeoutS: number }
  | { op: "locks.release"; p: FilesPrincipal; ns: string; token: string; force: boolean }
  | { op: "locks.tombstone"; p: FilesPrincipal; ns: string; path: string; token: string }
  | { op: "props.get"; p: FilesPrincipal; ns: string; paths: string[] }
  | { op: "props.patch"; p: FilesPrincipal; ns: string; path: string; ops: PropPatchOp[]; lockTokens: string[] }
  | { op: "seen.record"; p: FilesPrincipal; ns: string; path: string; etag: string }
  | { op: "seen.get"; p: FilesPrincipal; ns: string; path: string };

/**
 * WebDAV authenticates app passwords only (webdav.md §1): the principal is re-read from storage on every call so a
 * revoked password or a changed scope takes effect mid-session.
 */
function principalOf(app: App, claimed: FilesPrincipal): AppPasswordPrincipal {
  if (claimed.kind !== "app_password") throw new FilesError("unauthorized", "WebDAV accepts app passwords only");
  const row = app.db.one<{ data: string }>("SELECT data FROM apppw WHERE id = ?", claimed.id);
  if (row === null) throw new FilesError("unauthorized", "the app password was revoked");
  const ap = JSON.parse(row.data) as AppPassword;
  return { kind: "app_password", id: ap.appPasswordId, name: ap.name, spaces: ap.spaces, readOnly: ap.readOnly };
}

const pageLimit = (limit: number | null): number => Math.max(1, Math.min(Math.floor(limit ?? DEFAULTS.pageMax), DEFAULTS.pageMax));

export async function filesCall(app: App, call: FilesCall, at: number): Promise<unknown> {
  if (call.op === "commit") {
    const p = principalOf(app, call.p);
    app.files.access(p, call.ns, true);
    const req = await parseCommitRequest(call.req);
    // App passwords never force past locks (webdav.md §12).
    return app.commit(p, call.ns, { ...req, options: { ...req.options, force: false } }, COMMIT_ROUTE(call.ns));
  }
  return app.run(() => filesCallSync(app, call, at));
}

function filesCallSync(app: App, call: Exclude<FilesCall, { op: "commit" }>, at: number): unknown {
  const p = principalOf(app, call.p);
  const { files } = app;
  switch (call.op) {
    case "listSpaces":
      return files.spaces().filter((s) => p.spaces === null || p.spaces.includes(s.spaceId));
    case "resolveSpace": {
      const wanted = call.davName.toLowerCase();
      const hit = files.spaces().find((s) => s.davName.toLowerCase() === wanted) ?? null;
      if (hit !== null && p.spaces !== null && !p.spaces.includes(hit.spaceId)) {
        throw new FilesError("space_not_allowed", "this app password cannot access the space", { spaceId: hit.spaceId });
      }
      return hit;
    }
    case "stat":
      return files.stat(files.access(p, call.ns, false), call.path, call.atSeq);
    case "list": {
      const out = files.listDir(files.access(p, call.ns, false), call.dir, call.cursor, pageLimit(call.limit));
      return { entries: out.entries, nextCursor: out.nextCursor };
    }
    case "openRead":
      return openRead(app, p, call);
    case "ingest":
      return app.checkUploadBudget(p, call.declaredLength ?? 0, at) satisfies Uploader;
    case "locks.list": {
      files.access(p, call.ns, false);
      const { path, includeAncestors, includeDescendants } = call.opts;
      validatePath(path, true);
      return files.locks.list(
        call.ns,
        at,
        (l) => l.path === path || (includeAncestors && isAncestor(l.path, path) && l.depth === "infinity") || (includeDescendants && isAncestor(path, l.path)),
        p,
      ) satisfies Lock[];
    }
    case "locks.acquire": {
      const n = files.access(p, call.ns, true);
      validatePath(call.req.path, true);
      if (!Number.isFinite(call.req.timeoutS) || call.req.timeoutS < 1) throw new FilesError("invalid_request", "timeoutS must be ≥ 1", { field: "timeoutS", reason: "range" });
      const entry = files.stat(n, call.req.path);
      if (entry === null) {
        const parent = files.stat(n, parentOf(call.req.path));
        if (parent === null || parent.kind !== "dir") throw new FilesError("parent_missing", "the parent directory does not exist", { path: call.req.path });
      }
      return files.locks.view(files.locks.acquire(p, call.ns, call.req, entry, at), p);
    }
    case "locks.refresh": {
      files.access(p, call.ns, false);
      const l = files.locks.find(call.ns, call.token, at);
      if (l === null) throw new FilesError("not_found", "no such lock");
      return files.locks.view(files.locks.refresh(p, l, call.timeoutS, at), p);
    }
    case "locks.release": {
      files.access(p, call.ns, false);
      const l = files.locks.find(call.ns, call.token, at);
      if (l === null) {
        if (files.locks.tombstoned(p, call.ns, call.token)) return null;
        throw new FilesError("not_found", "no such lock");
      }
      files.locks.release(p, l, call.force);
      return null;
    }
    case "locks.tombstone":
      files.access(p, call.ns, false);
      return files.locks.tombstone(p, call.ns, call.path, call.token, at);
    case "props.get": {
      files.access(p, call.ns, false);
      return call.paths.map((path): [string, DeadProp[]] => [path, files.props.get(call.ns, path)]);
    }
    case "props.patch": {
      const n = files.access(p, call.ns, true);
      validatePath(call.path, true);
      const lockNull = files.locks.active(call.ns, at).some((l) => l.lockNull && l.path === call.path);
      if (files.stat(n, call.path) === null && !lockNull) throw new FilesError("not_found", "no such resource", { path: call.path });
      app.keep.check(call.ns, [{ path: call.path, recursive: false }], at);
      files.locks.check(p, call.ns, [{ path: call.path, recursive: false }], call.lockTokens, false, at);
      return files.props.patch(call.ns, call.path, call.ops) satisfies PropPatchResult;
    }
    case "seen.record":
      files.access(p, call.ns, false);
      files.props.recordSeen(p.id, call.ns, call.path, call.etag, at);
      return null;
    case "seen.get":
      files.access(p, call.ns, false);
      return files.props.seen(p.id, call.ns, call.path, at);
  }
}

/** Checks for `openRead`; the Worker streams the chunks (files-api.md §9 limits apply to WebDAV GET too). */
function openRead(app: App, p: AppPasswordPrincipal, call: Extract<FilesCall, { op: "openRead" }>): Entry {
  const n = app.files.access(p, call.ns, false);
  validatePath(call.path);
  const entry = app.files.stat(n, call.path, call.atSeq);
  if (entry === null) throw new FilesError("not_found", "no such file", { path: call.path });
  if (entry.kind !== "file") throw new FilesError("invalid_request", "not a file", { field: "path", reason: "not_a_file" });
  if (call.ifMatch !== undefined && call.ifMatch !== entry.etag) throw new FilesError("precondition_failed", "etag does not match");
  const reads = entry.chunks?.length ?? 0;
  const max = app.caps.downloadMaxChunkReads;
  if (reads > max) throw new FilesError("too_large", "too many chunks for one download", { limitName: "downloadMaxChunkReads", limit: max, actual: reads });
  return entry;
}
