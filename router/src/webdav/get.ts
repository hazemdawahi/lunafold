// GET and HEAD (webdav.md §5, files-api.md §9.1): files with ranges and conditional headers, collections as a plain
// text list of member names, lock-null resources as empty files. Only GET records the implied base (`seen`, IM-24).
import { FilesError, type ReadRange, type ReadResult } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS, type Entry, type Lock } from "../../../contracts/ts/src/index.ts";
import { parseEtagList, parseRange, strongMatch, weakMatch } from "./conditions.ts";
import { httpDate, parseHttpDate } from "./dates.ts";
import { DavError, notFound, preconditionFailed } from "./errors.ts";
import { davHeaders, emptyResponse, TEXT_CONTENT_TYPE } from "./http.ts";
import { attachmentDisposition, contentTypeFor } from "./mime.ts";
import { baseName } from "./paths.ts";
import type { DavRequest } from "./resource.ts";
import { visibleTarget } from "./resources.ts";

const seconds = (ms: number) => Math.floor(ms / 1000);
const CACHE = "private, no-cache";

/** RFC 9110 §13.2.2 for GET/HEAD: `412`, `304`, or null to serve the file. */
function preconditions(r: DavRequest, entry: Entry): 412 | 304 | null {
  const ifMatch = r.header("If-Match");
  if (ifMatch !== null) {
    const list = parseEtagList(ifMatch);
    if (list !== "*" && !strongMatch(list, entry.etag)) return 412;
  } else {
    const since = parseHttpDate(r.header("If-Unmodified-Since") ?? "");
    if (since !== null && seconds(entry.mtimeMs) > seconds(since)) return 412;
  }
  const ifNoneMatch = r.header("If-None-Match");
  if (ifNoneMatch !== null) {
    const list = parseEtagList(ifNoneMatch);
    if (list === "*" || weakMatch(list, entry.etag)) return 304;
  } else {
    const since = parseHttpDate(r.header("If-Modified-Since") ?? "");
    if (since !== null && seconds(entry.mtimeMs) <= seconds(since)) return 304;
  }
  return null;
}

/** The `Range` to honour: none when absent, malformed, multi-range, or `If-Range` names another version. */
function rangeFor(r: DavRequest, entry: Entry): ReadRange | null {
  const range = parseRange(r.header("Range"));
  const ifRange = r.header("If-Range")?.trim();
  if (range === null || ifRange === undefined) return range;
  if (ifRange.startsWith('"') || ifRange.startsWith("W/")) return strongMatch([ifRange], entry.etag) ? range : null;
  const date = parseHttpDate(ifRange);
  return date !== null && seconds(date) === seconds(entry.mtimeMs) ? range : null;
}

function fileHeaders(entry: Entry): Headers {
  const name = baseName(entry.path);
  return davHeaders({
    "Content-Type": contentTypeFor(name),
    ETag: entry.etag ?? "",
    "Last-Modified": httpDate(entry.mtimeMs),
    "Accept-Ranges": "bytes",
    "Cache-Control": CACHE,
    "Content-Disposition": attachmentDisposition(name),
  });
}

/** Best effort: without a record the next PUT falls back to a safer base (webdav.md §6 base 6). */
export async function recordSeen(r: DavRequest, path: string, etag: string | null): Promise<void> {
  if (etag === null) return;
  try {
    await r.files.seen.record(r.principal, r.ns, path, etag);
  } catch (err) {
    console.error("webdav: seen.record failed:", err instanceof Error ? err.message : typeof err);
  }
}

async function serveFile(r: DavRequest, entry: Entry, head: boolean): Promise<Response> {
  const pre = preconditions(r, entry);
  if (pre === 412) throw preconditionFailed();
  if (pre === 304) {
    if (!head) await recordSeen(r, entry.path, entry.etag);
    return emptyResponse(304, { ETag: entry.etag ?? "", "Last-Modified": httpDate(entry.mtimeMs), "Cache-Control": CACHE });
  }
  if (head) {
    const caps = await r.files.caps();
    const chunks = entry.chunks?.length ?? 0;
    if (chunks > caps.downloadMaxChunkReads) {
      throw new FilesError("too_large", "too many chunks", { limitName: "downloadMaxChunkReads", limit: caps.downloadMaxChunkReads, actual: chunks });
    }
    const headers = fileHeaders(entry);
    headers.set("Content-Length", String(entry.size));
    return new Response(null, { status: 200, headers });
  }
  const range = rangeFor(r, entry);
  let result: ReadResult;
  try {
    // Pinned to the version the preconditions saw; a change in between fails and is retried by the caller.
    result = await r.files.openRead(r.principal, r.ns, entry.path, range ? { range, ifMatch: entry.etag ?? "" } : { ifMatch: entry.etag ?? "" });
  } catch (err) {
    if (err instanceof FilesError && err.code === "range_not_satisfiable") {
      throw new DavError(416, "", { headers: { "Content-Range": `bytes */${entry.size}` } });
    }
    throw err;
  }
  await recordSeen(r, entry.path, result.entry.etag);
  const headers = fileHeaders(result.entry);
  const length = result.range ? result.range.length : result.size;
  headers.set("Content-Length", String(length));
  if (result.range) headers.set("Content-Range", `bytes ${result.range.offset}-${result.range.offset + result.range.length - 1}/${result.size}`);
  if (length === 0) {
    await result.body.cancel().catch(() => undefined);
    return new Response("", { status: result.status, headers });
  }
  // openRead's body has exactly `length` bytes (FilesService contract; the router's is a FixedLengthStream fed in
  // waitUntil). Piping it into a second FixedLengthStream without holding the pipe hung workerd (harness need R2).
  return new Response(result.body, { status: result.status, headers });
}

async function serveCollection(r: DavRequest, entry: Entry, head: boolean): Promise<Response> {
  const ifMatch = r.header("If-Match");
  if (ifMatch !== null && ifMatch.trim() !== "*") throw preconditionFailed("Collections have no ETag.");
  const members = await r.members(r.path, DEFAULTS.webdavPropfindMaxEntries);
  const body = new TextEncoder().encode(members.map((e) => `${baseName(e.path)}\n`).join(""));
  const headers = davHeaders({
    "Content-Type": TEXT_CONTENT_TYPE,
    "Content-Length": String(body.byteLength),
    "Last-Modified": httpDate(entry.mtimeMs),
    "Cache-Control": CACHE,
    "Content-Disposition": "attachment",
  });
  return new Response(head ? null : body, { status: 200, headers });
}

function serveLockNull(lock: Lock, head: boolean): Response {
  const name = baseName(lock.path);
  const headers = davHeaders({
    "Content-Type": contentTypeFor(name),
    "Content-Length": "0",
    "Last-Modified": httpDate(lock.createdAt),
    "Cache-Control": CACHE,
    "Content-Disposition": attachmentDisposition(name),
  });
  return new Response(head ? null : "", { status: 200, headers });
}

export async function getOrHead(r: DavRequest): Promise<Response> {
  const head = r.method === "HEAD";
  for (let attempt = 0; ; attempt++) {
    const target = await visibleTarget(r);
    if (target === null) throw notFound();
    await r.checkIf();
    if (target.lockNull) return serveLockNull(target.lockNull, head);
    if (target.entry.kind === "dir") return serveCollection(r, target.entry, head);
    try {
      return await serveFile(r, target.entry, head);
    } catch (err) {
      if (attempt > 0 || !(err instanceof FilesError) || err.code !== "precondition_failed") throw err;
      r.invalidate();
    }
  }
}
