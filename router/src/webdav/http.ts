// Response helpers for `/dav` (webdav.md §3, auth.md §9). Every response carries the security headers; `/dav` uses the
// strictest CSP (`sandbox`) on all of them, since file names and dead properties are user content.

const SECURITY_HEADERS: readonly (readonly [string, string])[] = [
  ["X-Content-Type-Options", "nosniff"],
  ["Content-Security-Policy", "sandbox"],
  ["Strict-Transport-Security", "max-age=31536000"],
  ["Referrer-Policy", "no-referrer"],
  ["X-Frame-Options", "DENY"],
  ["Cross-Origin-Opener-Policy", "same-origin"],
  ["Cross-Origin-Resource-Policy", "same-origin"],
  ["Permissions-Policy", "camera=(), microphone=(), geolocation=()"],
];

export const ALLOW = "OPTIONS, GET, HEAD, PUT, DELETE, MKCOL, COPY, MOVE, PROPFIND, PROPPATCH, LOCK, UNLOCK";
export const XML_CONTENT_TYPE = "application/xml; charset=utf-8";
export const TEXT_CONTENT_TYPE = "text/plain; charset=utf-8";
export const XML_DECL = '<?xml version="1.0" encoding="utf-8"?>\n';

export function davHeaders(extra?: HeadersInit): Headers {
  const headers = new Headers(extra);
  for (const [name, value] of SECURITY_HEADERS) if (!headers.has(name)) headers.set(name, value);
  if (!headers.has("Cache-Control")) headers.set("Cache-Control", "no-store");
  return headers;
}

const NULL_BODY_STATUSES = new Set([101, 204, 205, 304]);

/** A response without content (an empty byte body, so the runtime sends `Content-Length: 0` and no Content-Type). */
export function emptyResponse(status: number, headers?: HeadersInit): Response {
  return new Response(NULL_BODY_STATUSES.has(status) ? null : new Uint8Array(0), { status, headers: davHeaders(headers) });
}

export function textResponse(status: number, body: string, headers?: HeadersInit): Response {
  const h = davHeaders(headers);
  h.set("Content-Type", TEXT_CONTENT_TYPE);
  return new Response(body.endsWith("\n") ? body : body + "\n", { status, headers: h });
}

/** `body` is an XML document without the declaration. */
export function xmlResponse(status: number, body: string, headers?: HeadersInit): Response {
  const h = davHeaders(headers);
  h.set("Content-Type", XML_CONTENT_TYPE);
  return new Response(XML_DECL + body, { status, headers: h });
}

/** `Retry-After` in whole seconds (at least 1). */
export function retryAfterSeconds(ms: number): string {
  return String(Math.max(1, Math.ceil(ms / 1000)));
}
