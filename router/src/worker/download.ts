// GET /v1/ns/{ns}/file (files-api.md §9.1): content types, the inline rules (auth.md §9, SEC-18), conditional requests
// and one Range.
import { DEFAULTS, type Entry } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { nameOf } from "../control/files/tree.ts";
import { applySecurityHeaders, contentDisposition, errorResponse } from "../lib/http.ts";
import { blobKey, type BlobStore } from "../lib/store.ts";
import { chunkParts, matchFails, noneMatch, parseRange, rangeStillValid, streamParts } from "./bytes.ts";

/** files-api.md §9.1 extensions of text types; all are served as `text/plain; charset=utf-8`. */
const TEXT = new Set([
  "txt", "md", "csv", "tsv", "log", "json", "yaml", "yml", "toml", "ini", "xml", "html", "htm", "css", "js", "mjs", "ts",
  "tsx", "jsx", "py", "go", "rs", "java", "c", "h", "cpp", "sh", "rb", "php", "sql", "svg",
]);

const OTHER: Record<string, string> = {
  png: "image/png",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  gif: "image/gif",
  webp: "image/webp",
  avif: "image/avif",
  heic: "image/heic",
  pdf: "application/pdf",
  xlsx: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
  docx: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
  pptx: "application/vnd.openxmlformats-officedocument.presentationml.presentation",
  zip: "application/zip",
  mp3: "audio/mpeg",
  m4a: "audio/mp4",
  wav: "audio/wav",
  mp4: "video/mp4",
  mov: "video/quicktime",
  webm: "video/webm",
};

/** Text types that may still never be inline (files-api.md §9.1: HTML, SVG, XML, JS). */
const NEVER_INLINE = new Set(["html", "htm", "svg", "xml", "js", "mjs"]);
const INLINE_MEDIA = new Set(["image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "application/pdf"]);

const extOf = (name: string): string => {
  const dot = name.lastIndexOf(".");
  return dot > 0 ? name.slice(dot + 1).toLowerCase() : "";
};

export interface ServedType {
  contentType: string;
  inline: boolean;
  pdf: boolean;
}

/**
 * Content type and disposition of a file name for the requested disposition. Text types always go out as
 * `text/plain; charset=utf-8`, attachments included (auth.md §9, SEC-18): a same-origin response typed as script or
 * markup would let a user file run in the app's origin.
 */
export function servedType(name: string, disposition: "attachment" | "inline"): ServedType {
  const ext = extOf(name);
  if (TEXT.has(ext)) {
    return { contentType: "text/plain; charset=utf-8", inline: disposition === "inline" && !NEVER_INLINE.has(ext), pdf: false };
  }
  const type = OTHER[ext] ?? "application/octet-stream";
  const inline = disposition === "inline" && (INLINE_MEDIA.has(type) || type.startsWith("audio/") || type.startsWith("video/"));
  return { contentType: type, inline, pdf: inline && type === "application/pdf" };
}

export function fileResponse(
  request: Request,
  plan: { entry: Entry; disposition: "attachment" | "inline" },
  store: BlobStore,
  waitUntil: (p: Promise<unknown>) => void,
): Response {
  const e = plan.entry;
  const etag = e.etag ?? "";
  const lastModified = new Date(e.mtimeMs).toUTCString();
  const name = nameOf(e.path);
  const t = servedType(name, plan.disposition);
  const headers = new Headers({
    "Content-Type": t.contentType,
    ETag: etag,
    "Last-Modified": lastModified,
    "Accept-Ranges": "bytes",
    "Cache-Control": "private, no-cache",
    "Content-Disposition": contentDisposition(t.inline ? "inline" : "attachment", name),
  });
  applySecurityHeaders(headers, { userContent: true, framablePdf: t.pdf });
  const h = request.headers;
  if (matchFails(h.get("If-Match"), etag)) return errorResponse(new FilesError("precondition_failed", "the file changed"));
  if (noneMatch(h.get("If-None-Match"), etag)) return new Response(null, { status: 304, headers });
  let range = rangeStillValid(h.get("If-Range"), etag, lastModified) ? parseRange(h.get("Range"), e.size) : null;
  if (range === "unsatisfiable") {
    const res = errorResponse(new FilesError("range_not_satisfiable", "the range is outside the file", { size: e.size }));
    res.headers.set("Content-Range", `bytes */${e.size}`);
    return res;
  }
  const status = range === null ? 200 : 206;
  range ??= { offset: 0, length: e.size };
  if (status === 206) headers.set("Content-Range", `bytes ${range.offset}-${range.offset + range.length - 1}/${e.size}`);
  if (request.method === "HEAD") {
    headers.set("Content-Length", String(range.length));
    return new Response(null, { status, headers });
  }
  const body = streamParts(chunkParts(e.chunks ?? [], range.offset, range.length), store, DEFAULTS.downloadPrefetchChunks, waitUntil);
  return new Response(body, { status, headers });
}

/** GET /v1/blobs/{sha256} (files-api.md §5): immutable bytes under the sandbox CSP. */
export async function blobResponse(request: Request, sha256: string, store: BlobStore): Promise<Response> {
  const etag = `"${sha256}"`;
  const headers = new Headers({
    "Content-Type": "application/octet-stream",
    ETag: etag,
    "Cache-Control": "private, max-age=31536000, immutable",
    "Accept-Ranges": "bytes",
  });
  applySecurityHeaders(headers, { userContent: true });
  const asked = request.headers;
  if (request.method === "GET" && !asked.has("Range") && !asked.has("If-None-Match")) {
    // What devices send: the answer to the read has the size, and a look before it would be one request more.
    const got = await store.get(blobKey(sha256));
    if (got === null) return errorResponse(new FilesError("not_found", "no such blob"));
    if (got.size > 0) headers.set("Content-Length", String(got.size)); // an S3 API may leave it out
    return new Response(got.body, { headers });
  }
  const head = await store.head(blobKey(sha256));
  if (head === null) return errorResponse(new FilesError("not_found", "no such blob"));
  if (noneMatch(asked.get("If-None-Match"), etag)) return new Response(null, { status: 304, headers });
  const range = parseRange(asked.get("Range"), head.size);
  if (range === "unsatisfiable") {
    const res = errorResponse(new FilesError("range_not_satisfiable", "the range is outside the blob", { size: head.size }));
    res.headers.set("Content-Range", `bytes */${head.size}`);
    return res;
  }
  const r = range ?? { offset: 0, length: head.size };
  if (range !== null) headers.set("Content-Range", `bytes ${r.offset}-${r.offset + r.length - 1}/${head.size}`);
  headers.set("Content-Length", String(r.length));
  const status = range === null ? 200 : 206;
  if (request.method === "HEAD" || r.length === 0) return new Response(null, { status, headers });
  const got = await store.get(blobKey(sha256), range === null ? undefined : r);
  if (got === null) return errorResponse(new FilesError("not_found", "no such blob"));
  return new Response(got.body, { status, headers });
}
