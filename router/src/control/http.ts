// Route table, principal checks and body validation for the DO's JSON API (files-api.md §1–§3, auth.md §12).
import { DEFAULTS, type JsonObject } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { isRecord } from "../lib/json.ts";
import type { App } from "./app.ts";
import type { ApiCall, ApiReply, Principal } from "./types.ts";

export type Allow = "laptop" | "machine" | "web" | "admin" | "none" | "bootstrap";

export interface Req {
  app: App;
  call: ApiCall;
  at: number;
  principal: Principal | null;
  params: Record<string, string>;
  query: Record<string, string>;
  bootstrapToken?: string;
  /** Set-Cookie headers to send with the reply. */
  cookies: string[];
}

export type Handler = (req: Req) => Promise<ApiReply> | ApiReply;

export interface Route {
  method: string;
  pattern: string[];
  allow: Allow[];
  handler: Handler;
  /** The handler itself refuses on a day whose rows are used up (`RowQuota.check`). */
  ownDay?: true;
}

export function route(method: string, pattern: string, allow: Allow[], handler: Handler): Route {
  return { method, pattern: pattern.split("/").filter((s) => s !== ""), allow, handler };
}

export function matchRoute(routes: Route[], method: string, path: string): { route: Route; params: Record<string, string> } | { allow: string[] } | null {
  const parts = path.split("/").filter((s) => s !== "");
  const allowed: string[] = [];
  for (const r of routes) {
    if (r.pattern.length !== parts.length) continue;
    const params: Record<string, string> = {};
    let ok = true;
    for (let i = 0; i < parts.length && ok; i++) {
      const pat = r.pattern[i]!;
      let seg: string;
      try {
        seg = decodeURIComponent(parts[i]!);
      } catch {
        ok = false;
        break;
      }
      if (pat.startsWith("{")) params[pat.slice(1, -1)] = seg;
      else ok = pat === seg;
    }
    if (!ok) continue;
    if (r.method === method || (method === "HEAD" && r.method === "GET")) return { route: r, params };
    allowed.push(r.method);
  }
  return allowed.length > 0 ? { allow: allowed } : null;
}

/** Principal kind check (auth.md §12). */
export function checkAllowed(allow: Allow[], p: Principal | null): void {
  if (p === null) {
    if (allow.includes("none") || allow.includes("bootstrap")) return;
    throw new FilesError("unauthorized", "a credential is required", { reason: "missing" });
  }
  const kind: Allow = p.kind === "device" ? p.deviceKind : p.kind === "web_session" ? "web" : p.kind === "admin" ? "admin" : "none";
  if (allow.includes(kind) || allow.includes("none")) return;
  throw new FilesError("forbidden", "this credential may not use this route", { required: allow });
}

/**
 * What goes on when the hub's own day is over, though it writes (files-api.md §3.3, D-1129): it takes access away or stops
 * something, or it is the way there, an unlock or a recovery. Reading goes on then, for a stolen computer too.
 */
export const LATE: ReadonlySet<string> = new Set([
  "DELETE /v1/devices/{id}",
  "DELETE /v1/web-sessions/{id}",
  "DELETE /v1/passkeys/{id}",
  "DELETE /v1/app-passwords/{id}",
  "DELETE /v1/owner-yes",
  "DELETE /v1/values/yes/{id}",
  "POST /v1/auth/logout",
  "POST /v1/auth/login/options",
  "POST /v1/auth/login/verify",
  "POST /v1/bootstrap",
  "POST /v1/machine/stop",
  "POST /v1/machines/{id}/stop",
  "POST /v1/sessions/{id}/cancel",
  "POST /v1/devices/{deviceId}/jobs/{jobId}/stop",
  "POST /v1/trust/new",
  "PUT /v1/ns/{ns}/keep/{id}",
  "PUT /v1/trust/{n}",
  "POST /v1/projects/{projectId}/keep",
]);

/**
 * Whether this request is of that list. A route that anybody may call goes on only for a page that is signed in: a stranger
 * would write rows with every call. Never ask for `bootstrapToken` here: nobody has checked it (auth.ts).
 */
export function goesOnLate(r: Route, p: Principal | null): boolean {
  return LATE.has(`${r.method} /${r.pattern.join("/")}`) && (!r.allow.includes("none") || isWeb(p));
}

export const reply = (status: number, body?: unknown, extra: Partial<ApiReply> = {}): ApiReply =>
  body === undefined ? { status, ...extra } : { status, body, ...extra };

// -- principal helpers ----------------------------------------------------------------------

export const isWeb = (p: Principal | null): p is Extract<Principal, { kind: "web_session" }> => p?.kind === "web_session";
export const isDevice = (p: Principal | null): p is Extract<Principal, { kind: "device" }> => p?.kind === "device";
export const isAdmin = (p: Principal | null): p is Extract<Principal, { kind: "admin" }> => p?.kind === "admin";

/** auth.md §4.4: web sessions need a passkey step-up within `maxAgeMs`; other principals pass. */
export function requireStepUp(req: Req, maxAgeMs: number = DEFAULTS.stepUpMaxAgeMs): void {
  if (!steppedUp(req, maxAgeMs)) throw new FilesError("step_up_required", "this action needs a fresh passkey step-up");
}

/** Whether `requireStepUp(req, maxAgeMs)` would pass. */
export function steppedUp(req: Req, maxAgeMs: number = DEFAULTS.stepUpMaxAgeMs): boolean {
  const p = req.principal;
  return !isWeb(p) || (p.stepUpAt !== undefined && req.at - p.stepUpAt <= maxAgeMs);
}

export function forbid(message: string, details?: JsonObject): never {
  throw new FilesError("forbidden", message, details);
}

export function notFound(message = "not found", details?: JsonObject): never {
  throw new FilesError("not_found", message, details);
}

// -- body and query validation --------------------------------------------------------------

export function invalid(field: string, reason: string): FilesError {
  return new FilesError("invalid_request", `invalid ${field}: ${reason}`, { field, reason });
}

/** The JSON body as an object (`{}` when none was sent); `400 bad_request` when malformed. */
export function bodyOf(req: Req): Record<string, unknown> {
  if (req.call.bodyError !== undefined) {
    throw new FilesError(req.call.bodyError.code, req.call.bodyError.message, req.call.bodyError.details);
  }
  const b = req.call.body;
  if (b === undefined || b === null) return {};
  if (!isRecord(b)) throw new FilesError("bad_request", "the body must be a JSON object", { field: "body" });
  return b;
}

export function str(o: Record<string, unknown>, field: string, opts: { min?: number; max?: number; pattern?: RegExp } = {}): string {
  const v = o[field];
  if (typeof v !== "string") throw invalid(field, v === undefined ? "required" : "type");
  const len = Array.from(v).length;
  if (len < (opts.min ?? 1) || (opts.max !== undefined && len > opts.max)) throw invalid(field, "length");
  if (opts.pattern !== undefined && !opts.pattern.test(v)) throw invalid(field, "format");
  return v;
}

export function optStr(o: Record<string, unknown>, field: string, opts: { min?: number; max?: number; pattern?: RegExp } = {}): string | undefined {
  return o[field] === undefined ? undefined : str(o, field, opts);
}

export function int(o: Record<string, unknown>, field: string, opts: { min?: number; max?: number } = {}): number {
  const v = o[field];
  if (typeof v !== "number" || !Number.isSafeInteger(v)) throw invalid(field, v === undefined ? "required" : "integer");
  if ((opts.min !== undefined && v < opts.min) || (opts.max !== undefined && v > opts.max)) throw invalid(field, "range");
  return v;
}

export function optBool(o: Record<string, unknown>, field: string): boolean | undefined {
  const v = o[field];
  if (v === undefined) return undefined;
  if (typeof v !== "boolean") throw invalid(field, "type");
  return v;
}

/** `idempotencyKey`: 16–128 chars `[A-Za-z0-9_-]` (files-api.md §1). */
export function idemKey(o: Record<string, unknown>): string {
  return str(o, "idempotencyKey", { min: 16, max: 128, pattern: /^[A-Za-z0-9_-]+$/ });
}

export function queryInt(q: Record<string, string>, name: string, opts: { min?: number; max?: number } = {}): number | undefined {
  const v = q[name];
  if (v === undefined || v === "") return undefined;
  if (!/^-?\d+$/.test(v)) throw invalid(name, "integer");
  const n = Number(v);
  if (!Number.isSafeInteger(n) || (opts.min !== undefined && n < opts.min) || (opts.max !== undefined && n > opts.max)) throw invalid(name, "range");
  return n;
}

export function queryBool(q: Record<string, string>, name: string): boolean {
  const v = q[name];
  if (v === undefined || v === "" || v === "0") return false;
  if (v === "1") return true;
  throw invalid(name, "boolean");
}

/** `limit` query parameter: default and maximum `max`. */
export function pageLimit(q: Record<string, string>, max: number = DEFAULTS.pageMax): number {
  return Math.min(queryInt(q, "limit", { min: 1 }) ?? max, max);
}

export const DEVICE_NAME = { min: 1, max: DEFAULTS.deviceNameMaxChars };
export const DISPLAY_NAME = { min: 1, max: DEFAULTS.displayNameMaxChars };
