// The secret of a start key at rest (power.md §8.2): AES-256-GCM under the Worker secret LUNAFOLD_START_KEY_SECRET,
// bound to the machine, the server and the key id, so sealed bytes open for nothing else.
import { base64url, fromBase64url, randomBytes } from "../../lib/crypto.ts";
import { canonicalJson } from "../../lib/json.ts";

type Bytes = Uint8Array<ArrayBuffer>;
const utf8 = (s: string) => new TextEncoder().encode(s) as Bytes;

async function sealingKey(workerSecret: string): Promise<CryptoKey> {
  const raw = await crypto.subtle.importKey("raw", fromBase64url(workerSecret) as Bytes, "HKDF", false, ["deriveKey"]);
  const hkdf = { name: "HKDF", hash: "SHA-256", salt: new Uint8Array(0), info: utf8("lunafold start key v1") };
  return crypto.subtle.deriveKey(hkdf, raw, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
}

const algorithm = (iv: Bytes, bound: object) => ({ name: "AES-GCM", iv, additionalData: utf8(canonicalJson(bound)) });

/** `v1.<nonce>.<ciphertext>`, both base64url. */
export async function seal(workerSecret: string, secret: string, bound: object): Promise<string> {
  const iv = randomBytes(12) as Bytes;
  const bytes = await crypto.subtle.encrypt(algorithm(iv, bound), await sealingKey(workerSecret), utf8(secret));
  return `v1.${base64url(iv)}.${base64url(new Uint8Array(bytes))}`;
}

/** Null when the bytes were sealed under another Worker secret or for anything but `bound`. */
export async function unseal(workerSecret: string, sealed: string, bound: object): Promise<string | null> {
  const [version, iv, bytes] = sealed.split(".");
  if (version !== "v1" || iv === undefined || bytes === undefined) return null;
  try {
    const plain = await crypto.subtle.decrypt(algorithm(fromBase64url(iv) as Bytes, bound), await sealingKey(workerSecret), fromBase64url(bytes) as Bytes);
    return new TextDecoder().decode(plain);
  } catch {
    return null;
  }
}
