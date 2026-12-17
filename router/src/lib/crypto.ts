// Secrets and hashes (auth.md §1). Tokens are stored only as SHA-256 hex.
const encoder = new TextEncoder();

export function toHex(bytes: Uint8Array): string {
  let hex = "";
  for (const b of bytes) hex += b.toString(16).padStart(2, "0");
  return hex;
}

export async function sha256Hex(data: string | Uint8Array): Promise<string> {
  const bytes = typeof data === "string" ? encoder.encode(data) : data;
  return toHex(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes as Uint8Array<ArrayBuffer>)));
}

export function base64url(bytes: Uint8Array): string {
  let bin = "";
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function fromBase64url(s: string): Uint8Array {
  const b64 = s.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((s.length + 3) % 4);
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export function randomBytes(n: number): Uint8Array {
  return crypto.getRandomValues(new Uint8Array(n));
}

/** `<prefix>` + 43 base64url characters (32 random bytes): device, admin, bootstrap tokens, codes, cookies. */
export function newSecret(prefix: string): string {
  return prefix + base64url(randomBytes(32));
}

const APP_PASSWORD_ALPHABET = "0123456789abcdefghjkmnpqrstvwxyz";

/** `lfp-` + 7 groups of 4 Crockford characters (140 bits). */
export function newAppPassword(): string {
  const bytes = randomBytes(28);
  const chars = Array.from(bytes, (b) => APP_PASSWORD_ALPHABET[b & 31]!);
  const groups: string[] = [];
  for (let i = 0; i < 28; i += 4) groups.push(chars.slice(i, i + 4).join(""));
  return "lfp-" + groups.join("-");
}

/** auth.md §1 normalization: the 28-character body, or null when it does not normalize. */
export function normalizeAppPassword(password: string): string | null {
  let s = password.trim();
  if (s.toLowerCase().startsWith("lfp-")) s = s.slice(4);
  s = s.toLowerCase().replace(/[^a-z0-9]/g, "").replace(/[il]/g, "1").replace(/o/g, "0");
  if (s.length !== 28) return null;
  for (const c of s) if (!APP_PASSWORD_ALPHABET.includes(c)) return null;
  return s;
}

/** Constant-time comparison of two equal-length strings (SEC-25); unequal lengths compare false. */
export function timingSafeEqualString(a: string, b: string): boolean {
  const x = encoder.encode(a);
  const y = encoder.encode(b);
  if (x.byteLength !== y.byteLength) return false;
  const subtle = crypto.subtle as SubtleCrypto & { timingSafeEqual?: (a: ArrayBufferView, b: ArrayBufferView) => boolean };
  if (typeof subtle.timingSafeEqual === "function") return subtle.timingSafeEqual(x, y);
  let diff = 0;
  for (let i = 0; i < x.byteLength; i++) diff |= x[i]! ^ y[i]!;
  return diff === 0;
}

/** `ABCD-EFGH` user code for admin-token requests (auth.md §4.1), from an unambiguous alphabet. */
export function newUserCode(): string {
  const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789";
  const bytes = randomBytes(8);
  const chars = Array.from(bytes, (b) => alphabet[b & 31]!);
  return chars.slice(0, 4).join("") + "-" + chars.slice(4).join("");
}
