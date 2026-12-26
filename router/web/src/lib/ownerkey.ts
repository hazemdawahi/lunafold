// The owner's key (contracts/values.md §11): a key pair whose private half only his passkey opens, with what WebAuthn's
// `prf` gives for it. The computers seal copies of the environment files for its public half (lib/seal.ts). Everything here
// works on bytes in the page's memory, and overwrites them after their one use: nothing goes into a storage or an error.
import { base64URLStringToBuffer, bufferToBase64URLString } from "@simplewebauthn/browser";
import { ownerKeyText, type OwnerKeyMix, type SealKey, type WrappedKey } from "../../../../contracts/ts/src/values.ts";
import type { SealKeyPair } from "./seal.ts";

const EC = { name: "ECDH", namedCurve: "P-256" } as const;
const INFO = new TextEncoder().encode("lunafold/owner-key/v1");
const IV_BYTES = 12;

const text = (b: Uint8Array): string => bufferToBase64URLString(b.slice().buffer);
const bytes = (s: string): Uint8Array<ArrayBuffer> => new Uint8Array(base64URLStringToBuffer(s));

/** Overwrites what is not needed any more. */
export const wipe = (...of: Array<Uint8Array | undefined>): void => of.forEach((b) => b?.fill(0));

/** The SHA-256 of a text, base64url: a statement's challenge, and the nonce that names a key. */
export const hashOf = async (s: string): Promise<string> => text(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s))));
/** The nonce of a statement that names this key. */
export const nonceOf = (sealKey: SealKey, mix: OwnerKeyMix): Promise<string> => hashOf(ownerKeyText(sealKey, mix));

/** The AES key that wraps the private half, from what `prf` gave. */
async function wrapping(prf: Uint8Array<ArrayBuffer>): Promise<CryptoKey> {
  const from = await crypto.subtle.importKey("raw", prf, "HKDF", false, ["deriveKey"]);
  return crypto.subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(), info: INFO }, from, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
}

const unlock = async (key: CryptoKey, wrapped: Uint8Array<ArrayBuffer>) =>
  new Uint8Array(await crypto.subtle.decrypt({ name: "AES-GCM", iv: wrapped.subarray(0, IV_BYTES) }, key, wrapped.subarray(IV_BYTES)));

/** A new pair: its public half, and the private one (PKCS #8) until it is wrapped. */
export async function newOwnerKey(): Promise<{ sealKey: SealKey; secret: Uint8Array<ArrayBuffer> }> {
  const pair = await crypto.subtle.generateKey(EC, true, ["deriveBits"]);
  const [point, secret] = await Promise.all([crypto.subtle.exportKey("raw", pair.publicKey), crypto.subtle.exportKey("pkcs8", pair.privateKey)]);
  return { sealKey: text(new Uint8Array(point)), secret: new Uint8Array(secret) };
}

/** Wraps the private half, and opens it once to see that it comes back. Both of what it takes are overwritten. */
export async function wrapKey(secret: Uint8Array<ArrayBuffer>, prf: Uint8Array<ArrayBuffer>): Promise<WrappedKey> {
  let again: Uint8Array | undefined;
  try {
    const key = await wrapping(prf);
    const iv = crypto.getRandomValues(new Uint8Array(IV_BYTES));
    const sealed = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv }, key, secret));
    const wrapped = new Uint8Array(IV_BYTES + sealed.length);
    wrapped.set(iv);
    wrapped.set(sealed, IV_BYTES);
    again = await unlock(key, wrapped);
    if (again.length !== secret.length || again.some((b, i) => b !== secret[i])) throw new Error("owner's key: it did not come back");
    return text(wrapped);
  } finally {
    wipe(secret, prf, again);
  }
}

/** The pair, which can be used and not read; null when this passkey gives something else here. `prf` is overwritten. */
export async function unwrapKey(sealKey: SealKey, wrapped: WrappedKey, prf: Uint8Array<ArrayBuffer>): Promise<SealKeyPair | null> {
  let secret: Uint8Array<ArrayBuffer> | undefined;
  try {
    secret = await unlock(await wrapping(prf), bytes(wrapped));
    return {
      privateKey: await crypto.subtle.importKey("pkcs8", secret, EC, false, ["deriveBits"]),
      publicKey: await crypto.subtle.importKey("raw", bytes(sealKey), EC, true, []),
    };
  } catch {
    return null;
  } finally {
    wipe(prf, secret);
  }
}

/** The part of a prompt's options that asks for `prf` with these 32 bytes. */
export const prfFor = (mix: OwnerKeyMix) => ({ prf: { eval: { first: bytes(mix) } } });

/** What `prf` gave, as the bytes themselves, so that they can be overwritten; null from a passkey without it. */
export function prfOf(results: unknown): Uint8Array<ArrayBuffer> | null {
  const first = (results as { prf?: { results?: { first?: ArrayBuffer | Uint8Array<ArrayBuffer> } } } | null)?.prf?.results?.first;
  if (!first) return null;
  return ArrayBuffer.isView(first) ? new Uint8Array(first.buffer, first.byteOffset, first.byteLength) : new Uint8Array(first);
}
