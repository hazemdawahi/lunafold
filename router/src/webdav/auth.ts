// Authentication for `/dav` (webdav.md §1, auth.md §1, §7, §10): HTTP Basic with an app password, normalized and
// hashed here, looked up by B1 (`AppPasswordAuth.verify`, which also counts failures and rate-limits per IP).
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DavError, mapFilesError, unauthorized } from "./errors.ts";
import { textResponse } from "./http.ts";
import type { AppPasswordPrincipal, WebDavContext } from "./index.ts";

const ALPHABET = /^[0-9abcdefghjkmnpqrstvwxyz]{28}$/;

/** auth.md §1: drop a leading `lfp-`, lowercase, keep `[a-z0-9]`, map i/l → 1 and o → 0; 28 alphabet characters or null. */
export function normalizeAppPassword(password: string): string | null {
  let s = password.trim();
  if (s.slice(0, 4).toLowerCase() === "lfp-") s = s.slice(4);
  s = s.toLowerCase().replace(/[^a-z0-9]/g, "").replace(/[il]/g, "1").replace(/o/g, "0");
  return ALPHABET.test(s) ? s : null;
}

export async function sha256Hex(text: string): Promise<string> {
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text)));
  let hex = "";
  for (const b of digest) hex += b.toString(16).padStart(2, "0");
  return hex;
}

export interface BasicCredentials {
  user: string;
  password: string;
}

/** `Authorization: Basic <base64(user:password)>` (RFC 7617, UTF-8); null when absent or not Basic. */
export function parseBasic(header: string | null): BasicCredentials | null {
  if (header === null) return null;
  const m = /^\s*basic\s+([A-Za-z0-9+/=_-]+)\s*$/i.exec(header);
  if (!m) return null;
  let binary: string;
  try {
    binary = atob(m[1]!.replace(/-/g, "+").replace(/_/g, "/"));
  } catch {
    return null;
  }
  const bytes = Uint8Array.from(binary, (c) => c.charCodeAt(0));
  const decoded = new TextDecoder().decode(bytes);
  const colon = decoded.indexOf(":");
  if (colon < 0) return null;
  return { user: decoded.slice(0, colon), password: decoded.slice(colon + 1) };
}

/** The hash `verify` gets: null for an attempt that cannot be valid (empty user name, unnormalizable password). */
async function attemptHash(creds: BasicCredentials): Promise<string | null> {
  const normalized = creds.user === "" ? null : normalizeAppPassword(creds.password);
  return normalized === null ? null : sha256Hex(normalized);
}

const clientIp = (request: Request) => request.headers.get("CF-Connecting-IP");

export type AuthResult = { principal: AppPasswordPrincipal } | { response: Response };

/** Basic auth over HTTPS. Missing or wrong credentials → `401` with the challenge; over the limit → `429`. */
export async function authenticate(request: Request, ctx: WebDavContext): Promise<AuthResult> {
  const creds = parseBasic(request.headers.get("Authorization"));
  if (creds === null) return { response: unauthorized().toResponse() };
  try {
    const principal = await ctx.appPasswords.verify(await attemptHash(creds), clientIp(request));
    if (principal === null || principal.kind !== "app_password") return { response: unauthorized().toResponse() };
    return { principal };
  } catch (err) {
    if (err instanceof FilesError) return { response: mapFilesError(err, { method: request.method, now: ctx.now }).toResponse() };
    throw err;
  }
}

/**
 * SEC-23: every plain-`http:` request gets `403` (never a challenge). A valid app password sent this way is revoked at
 * once and the router raises `app_password_exposed` (B1's `revokeExposed`).
 */
export async function refuseHttp(request: Request, ctx: WebDavContext): Promise<Response> {
  let revoked = false;
  const creds = parseBasic(request.headers.get("Authorization"));
  if (creds !== null) {
    try {
      const hash = await attemptHash(creds);
      const principal = hash === null ? null : await ctx.appPasswords.verify(hash, clientIp(request));
      if (principal !== null) {
        await ctx.appPasswords.revokeExposed(principal.id);
        revoked = true;
      }
    } catch (err) {
      if (!(err instanceof FilesError) && !(err instanceof DavError)) console.error("webdav: revoking an exposed app password failed");
    }
  }
  const text = revoked
    ? "Lunafold WebDAV only works over https://. This app password was sent over plain http:// and has been revoked; create a new one in the web page and connect with https://."
    : "Lunafold WebDAV only works over https://. Connect with an https:// URL.";
  return textResponse(403, text);
}
