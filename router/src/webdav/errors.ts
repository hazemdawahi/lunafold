// WebDAV error responses and the FilesError code → status mapping (webdav.md §10).
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS, type JsonObject } from "../../../contracts/ts/src/index.ts";
import { escapeText } from "./escape.ts";
import { ALLOW, emptyResponse, retryAfterSeconds, textResponse, xmlResponse } from "./http.ts";

export const CHALLENGE = 'Basic realm="Lunafold", charset="UTF-8"';

/** An HTTP answer that ends request handling. */
export class DavError extends Error {
  constructor(
    readonly status: number,
    /** Plain text body, or an XML `<D:error>` precondition element when `condition` is set. */
    readonly text: string,
    readonly options: { condition?: string; headers?: Record<string, string> } = {},
  ) {
    super(text);
    this.name = "DavError";
  }

  toResponse(): Response {
    if (this.options.condition !== undefined) {
      return xmlResponse(this.status, `<D:error xmlns:D="DAV:">${this.options.condition}</D:error>`, this.options.headers);
    }
    if (this.text === "") return emptyResponse(this.status, this.options.headers);
    return textResponse(this.status, this.text, this.options.headers);
  }
}

export const badRequest = (text: string) => new DavError(400, text);
export const forbidden = (text: string) => new DavError(403, text);
export const notFound = () => new DavError(404, "Not found.");
export const preconditionFailed = (text = "A precondition header is false.") => new DavError(412, text);
/** `405` carries `Allow` (RFC 9110 §15.5.6). */
export const methodNotAllowed = (text: string) => new DavError(405, text, { headers: { Allow: ALLOW } });

export const unauthorized = () => new DavError(401, "Sign in with your Lunafold app password.", { headers: { "WWW-Authenticate": CHALLENGE } });

/** `<D:lock-token-submitted>` with the hrefs of the locked resources (RFC 4918 §16). */
export function lockedError(hrefs: string[]): DavError {
  const inner = hrefs.map((h) => `<D:href>${escapeText(h)}</D:href>`).join("");
  return new DavError(423, "The resource is locked.", { condition: `<D:lock-token-submitted>${inner}</D:lock-token-submitted>` });
}

export interface MapContext {
  method: string;
  /** The request gave its own precondition (If-Match, If, Overwrite: F): `conflict` → 412 instead of 409. */
  explicitBase?: boolean;
  /** Href of a namespace path (for `locked` details). */
  href?: (path: string) => string;
  now: () => number;
}

const PROTECTED_TEXT =
  "Lunafold does not let app passwords change protected paths (for example .claude/, .git/config, .mcp.json, " +
  ".vscode/): they can make tools run code. Change it from a laptop.";
const NEVER_SYNCED_TEXT = "Lunafold never syncs this kind of file (secrets such as .env or private keys), so it cannot be stored here.";

function detail(err: FilesError, key: string): unknown {
  return (err.details as JsonObject | undefined)?.[key];
}

function retryAfter(err: FilesError, now: () => number): Record<string, string> {
  const ms = detail(err, "retryAfterMs");
  if (typeof ms === "number") return { "Retry-After": retryAfterSeconds(ms) };
  const resetAt = detail(err, "resetAt");
  if (typeof resetAt === "number") return { "Retry-After": retryAfterSeconds(resetAt - now()) };
  return { "Retry-After": "1" };
}

function lockedHrefs(err: FilesError, m: MapContext): string[] {
  const lock = detail(err, "lock") as { path?: unknown } | undefined;
  const path = typeof lock?.path === "string" ? lock.path : detail(err, "path");
  return typeof path === "string" && m.href ? [m.href(path)] : [];
}

/** state.md §9: the held commit waits as a GuardConfirmation; the text says why and where to confirm it. */
function guardText(err: FilesError): string {
  const reason = detail(err, "reason");
  const count = detail(err, "deleteCount");
  const changes = detail(err, "changeCount");
  if (reason === "recent_other_writer") {
    return "Lunafold held this change for confirmation in the web page: someone else changed files here after you last" +
      " looked. Nothing was changed; confirm it there.";
  }
  if (reason === "mass_change") {
    return `Lunafold held this overwrite of ${typeof changes === "number" ? changes : "many"} files for confirmation in the` +
      " web page. Nothing was changed; confirm it there.";
  }
  return `Lunafold held this delete of ${typeof count === "number" ? count : "many"} files for confirmation in the web page.` +
    " Nothing was deleted; confirm it there.";
}

function tooLargeText(err: FilesError): string {
  const name = detail(err, "limitName");
  const limit = detail(err, "limit");
  if (name === "webdavPutMaxBytes") {
    // On Paid the cap already is the zone body limit: only sync helps.
    const free = typeof limit === "number" && limit < DEFAULTS.webdavPutMaxBytes;
    return `This file is larger than the WebDAV upload limit of ${String(limit)} bytes. Sync it from a laptop instead` +
      (free ? `, or move the router to the Workers Paid plan for uploads up to ${DEFAULTS.webdavPutMaxBytes} bytes.` : ".");
  }
  if (name === "downloadMaxChunkReads") {
    return `This file has more chunks than one download may read (${String(limit)}). Get it through sync on a laptop.`;
  }
  if (name === "commitMaxAffectedEntries") {
    return `This changes more than ${String(limit)} entries at once. Do it in smaller parts, or from a laptop.`;
  }
  return `A size limit was exceeded${typeof name === "string" ? ` (${name})` : ""}.`;
}

/** Maps a FilesError to its WebDAV answer (webdav.md §10). */
export function mapFilesError(err: FilesError, m: MapContext): DavError {
  switch (err.code) {
    case "invalid_path":
    case "bad_request":
      return badRequest(err.message);
    case "unauthorized":
      return unauthorized();
    case "forbidden":
    case "read_only":
    case "space_not_allowed":
    case "too_many_entries":
    case "step_up_required":
      return forbidden(readable(err));
    case "not_found":
      return notFound();
    case "already_exists":
      return methodNotAllowed("The resource already exists.");
    case "method_not_allowed":
      return methodNotAllowed(readable(err));
    case "parent_missing":
    case "parent_not_dir":
    case "case_conflict":
    case "not_git_authority":
    case "dir_not_empty":
      return new DavError(409, readable(err));
    case "conflict":
      // Reading the file again would not help here (data-moves.md §4.5).
      if (JSON.stringify(err.details ?? null).includes('"data":true')) return new DavError(409, "This is a big file now. Lunafold keeps it on your machines, and it changes there.");
      return m.explicitBase ? preconditionFailed("The resource changed since the version the request names.") : new DavError(409, readable(err));
    case "precondition_failed":
      return preconditionFailed();
    case "locked":
      return lockedError(lockedHrefs(err, m));
    case "mass_delete_guard":
      return forbidden(guardText(err));
    case "never_synced_path":
      return forbidden(NEVER_SYNCED_TEXT);
    case "protected_path":
      return forbidden(PROTECTED_TEXT);
    case "invalid_request":
      return forbidden(readable(err));
    case "too_large":
      return new DavError(m.method === "PUT" ? 413 : 403, tooLargeText(err));
    case "unsupported_media_type":
      return new DavError(415, "This request does not take a body.");
    case "range_not_satisfiable": {
      const size = detail(err, "size");
      return new DavError(416, "", typeof size === "number" ? { headers: { "Content-Range": `bytes */${size}` } } : {});
    }
    case "rate_limited":
      return new DavError(429, "Too many requests; try again later.", { headers: retryAfter(err, m.now) });
    case "insufficient_storage":
      return new DavError(507, "The storage budget of this Lunafold is used up. Free some space or raise the budget in the web page.");
    case "upload_budget_exceeded":
      return new DavError(507, "This app password reached its daily upload budget. Try again tomorrow.");
    case "platform_quota_exceeded":
    case "unavailable":
      return new DavError(503, "Lunafold is busy or over a daily platform quota; try again later.", { headers: retryAfter(err, m.now) });
    default:
      return new DavError(500, "Internal error.");
  }
}

function readable(err: FilesError): string {
  const msg = err.message === err.code ? err.code.replaceAll("_", " ") : err.message;
  return msg.charAt(0).toUpperCase() + msg.slice(1) + ".";
}

/** Any thrown value → its response. */
export function errorToResponse(err: unknown, m: MapContext): Response {
  if (err instanceof DavError) return err.toResponse();
  if (err instanceof FilesError) return mapFilesError(err, m).toResponse();
  console.error("webdav: internal error:", err instanceof Error ? `${err.name}: ${err.message}` : typeof err);
  return new DavError(500, "Internal error.").toResponse();
}
