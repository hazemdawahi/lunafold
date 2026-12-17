// PUT (webdav.md §6): checks before the body is read, Worker-side ingest through FilesService, one `put` commit whose
// base is the first that applies of If-Match, If-None-Match, own lock, own tombstone, `seen`, and the writer rule.
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import type { Base, Entry, OnConflict } from "../../../contracts/ts/src/index.ts";
import { DavError, badRequest, methodNotAllowed } from "./errors.ts";
import { recordSeen } from "./get.ts";
import { refuseNeverSynced, refuseProtected } from "./guards.ts";
import { emptyResponse } from "./http.ts";
import { parentOf } from "./paths.ts";
import type { DavRequest } from "./resource.ts";

/** `Content-Length`, else Finder's `X-Expected-Entity-Length`, else unknown (chunked). */
function declaredLength(r: DavRequest): number | null {
  for (const name of ["Content-Length", "X-Expected-Entity-Length"]) {
    const value = r.header(name)?.trim();
    if (value !== undefined && /^\d{1,15}$/.test(value)) return Number(value);
  }
  return null;
}

/** `X-OC-Mtime` (ownCloud, rclone): Unix seconds, optionally fractional. */
export function ocMtime(value: string | null): number | null {
  if (value === null || !/^\s*\d{1,12}(\.\d{1,9})?\s*$/.test(value)) return null;
  return Math.round(Number(value) * 1000);
}

/** `409` when the parent collection is missing or not a collection (RFC 4918 §9.7.1). */
export async function requireParent(r: DavRequest, path: string): Promise<void> {
  const parent = parentOf(path);
  if (parent === "") return;
  const entry = await r.stat(parent);
  if (entry === null) throw new DavError(409, "The parent collection does not exist.");
  if (entry.kind !== "dir") throw new DavError(409, "The parent is not a collection.");
}

const emptyBody = () => new ReadableStream<Uint8Array>({ start: (c) => c.close() });

/** Bases 3–6 of webdav.md §6: they never overwrite another writer's version silently (CR-16). */
async function impliedBase(r: DavRequest, entry: Entry | null): Promise<Base> {
  const submitted = r.tokens();
  const own = (await r.coveringLocks(r.path)).find((l) => l.path === r.path && l.token !== null && submitted.includes(l.token));
  if (own) return own.lockNull || own.baseEtag === null ? { absent: true } : { etag: own.baseEtag };
  for (const token of submitted) {
    const tomb = await r.tombstone(r.path, token);
    if (tomb !== null) return tomb.baseEtag === null ? { absent: true } : { etag: tomb.baseEtag };
  }
  // Bases 5 and 6 pin the state they were decided on instead of `{any: true}`: a version another writer commits while
  // the body is still being ingested becomes a conflict copy, not a silent overwrite (CR-16). Base 5 applies only while
  // the path exists (a client that deleted or moved its own file away writes it again without a conflict copy: litmus
  // props, propinit after propmove), and not when the current version is this principal's own (its seen record is then
  // older: a failed best-effort seen.record, or its own MOVE/COPY onto the path). Contract issues in docs/build/B3.md.
  if (entry === null) return { absent: true };
  if (entry.deviceId === r.principal.id && entry.etag !== null) return { etag: entry.etag };
  const seen = await r.files.seen.get(r.principal, r.ns, r.path);
  return seen !== null ? { etag: seen } : { absent: true };
}

export async function put(r: DavRequest): Promise<Response> {
  if (r.header("Content-Range") !== null) throw badRequest("Partial PUT (Content-Range) is not supported.");
  if (r.path === "") throw methodNotAllowed("A space root is a collection.");
  refuseProtected(r.space, r.path);
  refuseNeverSynced(r.space, r.path);
  const entry = await r.stat(r.path);
  if (entry?.kind === "dir") throw methodNotAllowed("A collection cannot be replaced by a file.");
  if (entry?.kind === "symlink") throw new DavError(409, "A symlink is at this path; change it from a laptop.");
  if (entry === null) await requireParent(r, r.path);
  const caps = await r.files.caps();
  const declared = declaredLength(r);
  if (declared !== null && declared > caps.webdavPutMaxBytes) {
    throw new FilesError("too_large", "the body is larger than the cap", { limitName: "webdavPutMaxBytes", limit: caps.webdavPutMaxBytes, actual: declared });
  }
  const ifHit = await r.checkIf();
  r.checkIfNoneMatch(entry);
  let base = r.explicitBase(entry, ifHit);
  if (base === null && r.header("If-None-Match")?.trim() === "*") {
    base = { absent: true };
    r.explicit = true;
  }
  await r.requireLockTokens(r.path);
  const onConflict: OnConflict = base === null ? "conflict_copy" : "fail";
  base ??= await impliedBase(r, entry);

  const blob = await r.files.ingest(r.principal, r.request.body ?? emptyBody(), { declaredLength: declared, maxBytes: caps.webdavPutMaxBytes });
  const mtime = ocMtime(r.header("X-OC-Mtime"));
  const result = await r.commit(
    [
      {
        op: "put",
        path: r.path,
        base,
        kind: "file",
        size: blob.size,
        chunks: blob.chunks,
        crc32: blob.crc32,
        contentId: blob.contentId,
        exec: entry?.kind === "file" ? entry.exec : false,
        mtimeMs: mtime ?? r.ctx.now(),
      },
    ],
    { lockTokens: r.tokens(), onConflict },
    "WebDAV PUT",
  );
  const item = result.results[0];
  const headers: Record<string, string> = {};
  if (mtime !== null) headers["X-OC-Mtime"] = "accepted";
  if (result.conflictCopy !== null) {
    await recordSeen(r, result.conflictCopy.path, item?.entry?.etag ?? null);
    headers.Location = r.href(result.conflictCopy.path, false);
    return emptyResponse(201, headers);
  }
  const etag = item?.entry?.etag ?? null;
  if (etag !== null) headers.ETag = etag;
  await recordSeen(r, r.path, etag);
  return emptyResponse(item?.previous ? 204 : 201, headers);
}
