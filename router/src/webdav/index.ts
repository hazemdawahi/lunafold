// WebDAV endpoint (contracts/webdav.md). B3 implements it; B1's Worker calls handleWebDav for `/dav` and `/dav/*`
// before any other routing (config.md §4 `run_worker_first`, DECISIONS D-8).
import type { AppPasswordId, Settings, TimestampMs } from "../../../contracts/ts/src/index.ts";
import type { FilesPrincipal, FilesService } from "../../../contracts/ts/src/files-service.ts";
import { authenticate, refuseHttp } from "./auth.ts";
import { copyMove } from "./copymove.ts";
import { del } from "./delete.ts";
import { errorToResponse, forbidden, methodNotAllowed, notFound } from "./errors.ts";
import { getOrHead } from "./get.ts";
import { ALLOW, emptyResponse, textResponse } from "./http.ts";
import { lock, unlock } from "./lock.ts";
import { mkcol } from "./mkcol.ts";
import { normalizedOrigin, parseDavPath, rawPathOf } from "./paths.ts";
import { propfind } from "./propfind.ts";
import { proppatch } from "./proppatch.ts";
import { put } from "./put.ts";
import { DavRequest } from "./resource.ts";
import { handleRoot } from "./root.ts";

/** The only principal WebDAV accepts (webdav.md §1). */
export type AppPasswordPrincipal = Extract<FilesPrincipal, { kind: "app_password" }>;

/**
 * B1's app-password lookup (auth.md §7: "B3 computes the hash and asks B1"; rate limits auth.md §10).
 * B3 parses HTTP Basic, normalizes the password (auth.md §1) and hashes it.
 */
export interface AppPasswordAuth {
  /**
   * `hash`: SHA-256 hex of the normalized password, or null when the password did not normalize to 28 characters (a
   * failed attempt all the same). `clientIp`: `CF-Connecting-IP`, null when absent.
   * Resolves to the principal of a valid app password. Otherwise counts a failure for `clientIp` and resolves to null,
   * or rejects with `FilesError` `rate_limited` (`details.retryAfterMs`) once that IP is over `appPasswordFailuresMax`.
   */
  verify(hash: string | null, clientIp: string | null): Promise<AppPasswordPrincipal | null>;
  /** SEC-23 (webdav.md §1): revoke an app password that came over plain `http:` and raise `app_password_exposed`. */
  revokeExposed(id: AppPasswordId): Promise<void>;
}

/** Everything the handler gets from the router. Plan caps come from `files.caps()` (config.md §4). */
export interface WebDavContext {
  files: FilesService;
  appPasswords: AppPasswordAuth;
  /** Owner settings (config.md §6), e.g. `webdavLockTimeoutDefaultS`; read on demand because it costs a DO call. */
  settings(): Promise<Settings>;
  /** `LUNAFOLD_ORIGIN`: the only accepted `Origin` (auth.md §8) and the origin `Destination` URIs must name (§7.2). */
  origin: string;
  now(): TimestampMs;
}

const HANDLERS: Record<string, (r: DavRequest) => Promise<Response>> = {
  PROPFIND: propfind,
  PROPPATCH: proppatch,
  GET: getOrHead,
  HEAD: getOrHead,
  PUT: put,
  DELETE: del,
  MKCOL: mkcol,
  COPY: copyMove,
  MOVE: copyMove,
  LOCK: lock,
  UNLOCK: unlock,
};

/** Read-only app passwords get `403` for these (SEC-15). */
const WRITE_METHODS = new Set(["PUT", "DELETE", "MKCOL", "COPY", "MOVE", "PROPPATCH", "LOCK", "UNLOCK"]);

const isDavPath = (pathname: string) => pathname === "/dav" || pathname.startsWith("/dav/");

/** Answers one request under `/dav` (webdav.md §1–§10). */
export async function handleWebDav(request: Request, ctx: WebDavContext): Promise<Response> {
  const method = request.method.toUpperCase();
  try {
    return await dispatch(request, ctx, method);
  } catch (err) {
    return errorToResponse(err, { method, now: () => ctx.now() });
  }
}

async function dispatch(request: Request, ctx: WebDavContext, method: string): Promise<Response> {
  const url = new URL(request.url);
  if (!isDavPath(url.pathname)) return textResponse(404, "Not found.");
  if (url.protocol !== "https:") return refuseHttp(request, ctx);
  const ownOrigin = normalizedOrigin(ctx.origin);
  const origin = request.headers.get("Origin");
  if (origin !== null && origin !== ownOrigin) return textResponse(403, "Lunafold WebDAV does not answer cross-origin requests.");
  if (method === "OPTIONS") return emptyResponse(200, { DAV: "1, 2", "MS-Author-Via": "DAV", Allow: ALLOW });

  const auth = await authenticate(request, ctx);
  if ("response" in auth) return auth.response;
  const principal = auth.principal;
  const handler = HANDLERS[method];
  if (handler === undefined) throw methodNotAllowed(`Lunafold WebDAV does not support ${method}.`);
  if (principal.readOnly && WRITE_METHODS.has(method)) throw forbidden("This app password is read-only.");

  const target = parseDavPath(rawPathOf(request.url));
  if (target.kind === "outside") return textResponse(404, "Not found.");
  if (target.kind === "root") return handleRoot(request, ctx, principal, method);
  const space = await ctx.files.resolveSpace(principal, target.davName);
  if (space === null) {
    if (target.path === "" && WRITE_METHODS.has(method)) throw forbidden("Spaces are created in the Lunafold web page, not over WebDAV.");
    throw notFound();
  }
  const origins = [url.origin, ...(ownOrigin !== null && ownOrigin !== url.origin ? [ownOrigin] : [])];
  const r = new DavRequest(request, ctx, principal, space, target.davName, target.path, origins);
  try {
    return await handler(r);
  } catch (err) {
    return errorToResponse(err, r.mapContext());
  }
}
