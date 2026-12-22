// One push to one browser (push.md §6), with WebCrypto alone: which addresses count, the text encrypted for the
// browser (RFC 8291), the signed token (RFC 8292), the request (RFC 8030) and what its answer means.
import { DEFAULTS, PUSH_HOSTS, type PushKeys, type PushTestResponse } from "../../../../contracts/ts/src/index.ts";
import { base64url, fromBase64url, randomBytes } from "../../lib/crypto.ts";

const enc = new TextEncoder();
const ECDH = { name: "ECDH", namedCurve: "P-256" };
const ECDSA = { name: "ECDSA", namedCurve: "P-256" };
/** The token's `sub`: where a push service can write about this sender. The project, never the deployment. */
const CONTACT = "https://github.com/hazemdawahi/lunafold";

/** How a push service answered, and how long it asks to be left alone. */
export interface Answer extends PushTestResponse {
  retryAfterMs: number;
}

/** The address when a push may go there: `https`, the default port, no credentials, a host of PUSH_HOSTS; else null. */
export function pushUrl(endpoint: string): URL | null {
  const u = endpoint.length <= DEFAULTS.pushEndpointMaxChars ? URL.parse(endpoint) : null;
  if (u === null || u.protocol !== "https:" || u.port !== "" || u.username !== "" || u.password !== "") return null;
  const known = PUSH_HOSTS.exact.some((h) => h === u.hostname) || PUSH_HOSTS.under.some((h) => u.hostname.endsWith(`.${h}`));
  return known ? u : null;
}

function concat(...parts: Uint8Array[]): Uint8Array<ArrayBuffer> {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.byteLength, 0));
  let at = 0;
  for (const p of parts) {
    out.set(p, at);
    at += p.byteLength;
  }
  return out;
}

/** The browser's public key; throws unless it is a point on P-256. */
export function browserKey(p256dh: string): Promise<CryptoKey> {
  return crypto.subtle.importKey("raw", fromBase64url(p256dh) as Uint8Array<ArrayBuffer>, ECDH, false, []);
}

async function hkdf(salt: Uint8Array, ikm: Uint8Array, info: Uint8Array, length: number): Promise<Uint8Array<ArrayBuffer>> {
  const key = await crypto.subtle.importKey("raw", ikm as Uint8Array<ArrayBuffer>, "HKDF", false, ["deriveBits"]);
  const bits = await crypto.subtle.deriveBits({ name: "HKDF", hash: "SHA-256", salt: salt as Uint8Array<ArrayBuffer>, info: info as Uint8Array<ArrayBuffer> }, key, length * 8);
  return new Uint8Array(bits);
}

/**
 * The body for one browser: a new key pair and salt each time, one record, zeros up to `pushPadBytes` so that its
 * length tells nothing. `fixed` is for the worked example of RFC 8291 §5.
 */
export async function encrypt(to: PushKeys, text: string, fixed?: { pair: CryptoKeyPair; salt: Uint8Array; pad: number }): Promise<Uint8Array<ArrayBuffer>> {
  const pair = fixed?.pair ?? ((await crypto.subtle.generateKey(ECDH, true, ["deriveBits"])) as CryptoKeyPair);
  const salt = fixed?.salt ?? randomBytes(16);
  const own = new Uint8Array((await crypto.subtle.exportKey("raw", pair.publicKey)) as ArrayBuffer);
  // The runtime takes the standard's `public`; its types name it `$public`.
  const agreed = { name: "ECDH", public: await browserKey(to.p256dh) } as unknown as SubtleCryptoDeriveKeyAlgorithm;
  const shared = new Uint8Array(await crypto.subtle.deriveBits(agreed, pair.privateKey, 256));
  const ikm = await hkdf(fromBase64url(to.auth), shared, concat(enc.encode("WebPush: info\0"), fromBase64url(to.p256dh), own), 32);
  const cek = await hkdf(salt, ikm, enc.encode("Content-Encoding: aes128gcm\0"), 16);
  const nonce = await hkdf(salt, ikm, enc.encode("Content-Encoding: nonce\0"), 12);
  const plain = enc.encode(text);
  // RFC 8188 §2: the text, the delimiter 2 of the last record, then the padding.
  const record = new Uint8Array(Math.max(plain.byteLength, fixed?.pad ?? DEFAULTS.pushPadBytes) + 1);
  record.set(plain);
  record[plain.byteLength] = 2;
  const key = await crypto.subtle.importKey("raw", cek, "AES-GCM", false, ["encrypt"]);
  const sealed = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce }, key, record));
  // The header: salt, record size 4096, key id length, key id (this sender's public key).
  return concat(salt, new Uint8Array([0, 0, 16, 0, own.byteLength]), own, sealed);
}

export async function newKeyPair(): Promise<JsonWebKey> {
  const pair = (await crypto.subtle.generateKey(ECDSA, true, ["sign", "verify"])) as CryptoKeyPair;
  return (await crypto.subtle.exportKey("jwk", pair.privateKey)) as JsonWebKey;
}

/** The browser's `applicationServerKey` and the token's `k`: the uncompressed point. */
export function publicKeyOf(key: JsonWebKey): string {
  return base64url(concat(new Uint8Array([4]), fromBase64url(key.x!), fromBase64url(key.y!)));
}

/** The token of RFC 8292 for the push service `aud`, until `exp` (seconds). */
export async function signToken(key: JsonWebKey, aud: string, exp: number): Promise<string> {
  const part = (v: unknown) => base64url(enc.encode(JSON.stringify(v)));
  const head = `${part({ typ: "JWT", alg: "ES256" })}.${part({ aud, exp, sub: CONTACT })}`;
  const own = await crypto.subtle.importKey("jwk", key, ECDSA, false, ["sign"]);
  return `${head}.${base64url(new Uint8Array(await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-256" }, own, enc.encode(head))))}`;
}

/** `Retry-After` is seconds or a date (RFC 9110 §10.2.3); 0 when it is missing or unreadable. */
function retryAfterMs(value: string | null, at: number): number {
  if (value === null) return 0;
  const ms = /^\d{1,9}$/.test(value.trim()) ? Number(value) * 1000 : Date.parse(value) - at;
  return Number.isFinite(ms) ? Math.max(0, ms) : 0;
}

/** Tests only (config.md §4): the fake push service every push goes to, or null. */
export function localPushUrl(value: string | undefined): string | null {
  if (value === undefined || value === "") return null;
  if (/^http:\/\/127\.0\.0\.1:\d{1,5}\/?$/.test(value)) return value;
  console.warn("LOCAL_PUSH_URL is not http://127.0.0.1:<port>: ignored");
  return null;
}

/** Sends one request and reads no more of the answer than its status and `Retry-After`. No redirect is followed. */
export async function post(url: URL, headers: Record<string, string>, body: Uint8Array<ArrayBuffer>, local: string | null, at: number): Promise<Answer> {
  const limit = new AbortController();
  const timer = setTimeout(() => limit.abort(), DEFAULTS.pushTimeoutMs);
  try {
    const res = await fetch(local ?? url.href, {
      method: "POST",
      headers: local === null ? headers : { ...headers, "Lunafold-Push-To": url.href },
      body,
      redirect: "manual",
      signal: limit.signal,
    });
    await res.body?.cancel();
    const { status } = res;
    // Microsoft answers a sender that is over its limit with 406, everybody else with 429.
    const later = status === 429 || status === 406 || status >= 500;
    const result = status >= 200 && status < 300 ? "sent" : status === 404 || status === 410 ? "gone" : later ? "unreachable" : "refused";
    return { result, retryAfterMs: retryAfterMs(res.headers.get("Retry-After"), at) };
  } finally {
    clearTimeout(timer); // one that is left keeps the object in memory for the rest of its time
  }
}
