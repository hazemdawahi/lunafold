// HTTP helpers shared by the Worker: security headers (auth.md §9), error bodies (files-api.md §3), cookies (auth.md §5).
import type { ErrorBody, ErrorResponse } from "../../../contracts/ts/src/index.ts";
import { SESSION_COOKIE } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";

export const APP_CSP =
  "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; media-src 'self' blob:; " +
  "connect-src 'self'; frame-src 'self'; worker-src 'self'; manifest-src 'self'; object-src 'none'; base-uri 'none'; " +
  "form-action 'self'; frame-ancestors 'none'";

const BASE_SECURITY_HEADERS: Record<string, string> = {
  "Strict-Transport-Security": "max-age=31536000",
  "X-Content-Type-Options": "nosniff",
  "Referrer-Policy": "no-referrer",
  "Cross-Origin-Opener-Policy": "same-origin",
  "Cross-Origin-Resource-Policy": "same-origin",
  "Permissions-Policy": "camera=(), microphone=(), geolocation=()",
};

export interface SecurityOptions {
  /** User content (files, blobs, zips): `Content-Security-Policy: sandbox` instead of the app CSP. */
  userContent?: boolean;
  /** Inline PDF preview: `frame-ancestors 'self'` inside the sandbox CSP and no X-Frame-Options (IM-26). */
  framablePdf?: boolean;
}

/** Adds the auth.md §9 headers (keeps headers the handler already set, e.g. Cache-Control). */
export function applySecurityHeaders(headers: Headers, opts: SecurityOptions = {}): void {
  for (const [k, v] of Object.entries(BASE_SECURITY_HEADERS)) headers.set(k, v);
  if (opts.framablePdf) {
    headers.set("Content-Security-Policy", "sandbox; frame-ancestors 'self'");
    headers.delete("X-Frame-Options");
  } else {
    headers.set("Content-Security-Policy", opts.userContent ? "sandbox" : APP_CSP);
    headers.set("X-Frame-Options", "DENY");
  }
  if (!headers.has("Cache-Control")) headers.set("Cache-Control", "no-store");
}

export function jsonResponse(body: unknown, status = 200, extra?: HeadersInit): Response {
  const headers = new Headers(extra);
  headers.set("Content-Type", "application/json");
  applySecurityHeaders(headers);
  return new Response(body === undefined ? null : JSON.stringify(body), { status, headers });
}

export function emptyResponse(status: number, extra?: HeadersInit): Response {
  const headers = new Headers(extra);
  applySecurityHeaders(headers);
  return new Response(null, { status, headers });
}

export function errorBodyOf(err: unknown): ErrorBody {
  return toFilesError(err).toBody();
}

/** Any thrown value as a FilesError; unknown errors become `internal` with a log reference. */
export function toFilesError(err: unknown): FilesError {
  if (err instanceof FilesError) return err;
  if (isErrorBodyLike(err)) return fromErrorBody(err);
  const ref = crypto.randomUUID();
  console.error(JSON.stringify({ level: "error", msg: "internal error", ref, error: String((err as Error)?.stack ?? err) }));
  return new FilesError("internal", "unexpected router error", { ref });
}

function isErrorBodyLike(v: unknown): v is ErrorBody {
  return typeof v === "object" && v !== null && typeof (v as ErrorBody).code === "string" && typeof (v as ErrorBody).message === "string";
}

export function fromErrorBody(body: ErrorBody): FilesError {
  const details = { ...(body.details ?? {}) };
  if (body.retryAfterMs !== undefined && details["retryAfterMs"] === undefined) details["retryAfterMs"] = body.retryAfterMs;
  const err = new FilesError(body.code, body.message, Object.keys(details).length > 0 ? details : undefined);
  return err;
}

export function errorResponse(err: unknown): Response {
  const e = toFilesError(err);
  const body: ErrorResponse = { error: e.toBody() };
  const retryAfterMs = retryAfterOf(e);
  if (retryAfterMs !== undefined) body.error.retryAfterMs = retryAfterMs;
  const headers = new Headers({ "Content-Type": "application/json" });
  if (retryAfterMs !== undefined && (e.status === 429 || e.status === 503)) {
    headers.set("Retry-After", String(Math.max(1, Math.ceil(retryAfterMs / 1000))));
  }
  applySecurityHeaders(headers);
  return new Response(JSON.stringify(body), { status: e.status, headers });
}

export function retryAfterOf(e: FilesError): number | undefined {
  const v = e.details?.["retryAfterMs"];
  return typeof v === "number" ? v : undefined;
}

export function parseCookies(header: string | null): Map<string, string> {
  const out = new Map<string, string>();
  if (!header) return out;
  for (const part of header.split(";")) {
    const i = part.indexOf("=");
    if (i < 0) continue;
    const name = part.slice(0, i).trim();
    const value = part.slice(i + 1).trim();
    if (name && !out.has(name)) out.set(name, value);
  }
  return out;
}

export function sessionCookieHeader(secret: string, maxAgeS: number): string {
  return `${SESSION_COOKIE}=${secret}; Path=/; Secure; HttpOnly; SameSite=Strict; Max-Age=${Math.max(0, Math.floor(maxAgeS))}`;
}

export function clearSessionCookieHeader(): string {
  return `${SESSION_COOKIE}=; Path=/; Secure; HttpOnly; SameSite=Strict; Max-Age=0`;
}

/** Rate-limit key of a client address (auth.md §10): IPv4 as is, IPv6 by its /64. */
export function clientIpKey(ip: string | null): string {
  if (!ip) return "unknown";
  if (!ip.includes(":")) return ip;
  const [head] = ip.split("%");
  const parts = expandIpv6(head ?? ip);
  if (parts === null) return ip.toLowerCase();
  return parts.slice(0, 4).join(":") + "::/64";
}

function expandIpv6(ip: string): string[] | null {
  const halves = ip.toLowerCase().split("::");
  if (halves.length > 2) return null;
  const left = halves[0] ? halves[0].split(":") : [];
  const right = halves.length === 2 && halves[1] ? halves[1].split(":") : [];
  // An embedded IPv4 tail counts as two groups.
  const fix = (groups: string[]) =>
    groups.flatMap((g) => {
      if (!g.includes(".")) return [g];
      const o = g.split(".").map(Number);
      if (o.length !== 4 || o.some((n) => !(n >= 0 && n <= 255))) return [g];
      return [((o[0]! << 8) | o[1]!).toString(16), ((o[2]! << 8) | o[3]!).toString(16)];
    });
  const l = fix(left);
  const r = fix(right);
  const missing = 8 - l.length - r.length;
  if (missing < 0 || (halves.length === 1 && missing !== 0)) return null;
  const groups = [...l, ...Array<string>(missing).fill("0"), ...r];
  if (groups.some((g) => !/^[0-9a-f]{1,4}$/.test(g))) return null;
  return groups.map((g) => g.replace(/^0+(?=.)/, ""));
}

/** Content-Disposition with an ASCII fallback (auth.md §9) and the RFC 5987 UTF-8 name. */
export function contentDisposition(kind: "attachment" | "inline", name: string): string {
  const fallback = Array.from(name, (ch) => {
    const c = ch.codePointAt(0)!;
    return c < 0x20 || c > 0x7e || ch === '"' || ch === "\\" || ch === ";" || ch === "%" ? "_" : ch;
  }).join("");
  return `${kind}; filename="${fallback}"; filename*=UTF-8''${encodeRfc5987(name)}`;
}

export function encodeRfc5987(name: string): string {
  return encodeURIComponent(name).replace(/['()*]/g, (c) => "%" + c.charCodeAt(0).toString(16).toUpperCase());
}

/**
 * The operator and the country of the network that a request comes from, as Cloudflare names them (values.md §10.3).
 * `request.cf` is the platform's own: no client can set it, and one that it does not know in full is a place too. A hub on
 * the owner's own machine has none.
 */
export function networkOf(request: Request): { network?: string } {
  if (request.cf === undefined) return {};
  const { asn, country } = request.cf as { asn?: unknown; country?: unknown };
  return { network: `${typeof asn === "number" ? asn : ""} ${typeof country === "string" ? country : ""}` };
}
