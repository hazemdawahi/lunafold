// The browser's half of the seal (contracts/values.md §2): HPKE base mode on WebCrypto, one suite. Go's half is
// app/internal/contract/seal.go, and each opens what the other sealed (contracts/examples/values/SealVectors.json).
import { base64URLStringToBuffer, bufferToBase64URLString } from "@simplewebauthn/browser";
import { AEAD_AES_256_GCM, CipherSuite, KDF_HKDF_SHA256, KEM_DHKEM_P256_HKDF_SHA256 } from "hpke";
import { sealInfo, type SealContext, type Sealed, type SealKey } from "../../../../contracts/ts/src/values.ts";
import { D } from "../contract.ts";

const suite = new CipherSuite(KEM_DHKEM_P256_HKDF_SHA256, KDF_HKDF_SHA256, AEAD_AES_256_GCM);
/** The encapsulated key in front of the ciphertext: an uncompressed P-256 point. */
const ENC_BYTES = 65;

export interface SealKeyPair {
  privateKey: CryptoKey;
  publicKey: CryptoKey;
}

/** A new key pair. The private half can be used and kept in IndexedDB, but never read. */
export async function newSealKey(): Promise<{ keys: SealKeyPair; sealKey: SealKey }> {
  const keys = await suite.GenerateKeyPair(false);
  return { keys, sealKey: text(await suite.SerializePublicKey(keys.publicKey)) };
}

/** Seals a value for whoever holds the private half of `to`; it opens only with this context (`sealInfo`). */
export async function seal(to: SealKey, context: SealContext, value: Uint8Array): Promise<Sealed> {
  const key = await suite.DeserializePublicKey(bytes(to));
  const padded = pad(value);
  const { encapsulatedSecret, ciphertext } = await suite.Seal(key, padded, { info: sealInfo(context) });
  padded.fill(0);
  const sealed = new Uint8Array(ENC_BYTES + ciphertext.length);
  sealed.set(encapsulatedSecret);
  sealed.set(ciphertext, ENC_BYTES);
  return text(sealed);
}

/**
 * Opens what `seal` or Go sealed for these keys, with exactly the context it was sealed with; throws for anything else.
 * It takes the pair: HPKE needs the public half, and WebKit cannot compute it from a private key that nobody can read.
 */
export async function open(keys: SealKeyPair, context: SealContext, sealed: Sealed): Promise<Uint8Array> {
  const b = bytes(sealed);
  const padded = await suite.Open(keys, b.subarray(0, ENC_BYTES), b.subarray(ENC_BYTES), { info: sealInfo(context) });
  const value = unpad(padded);
  padded.fill(0);
  return value;
}

/** One byte 0x80, then zero bytes up to a multiple of `sealPadBytes`: a ciphertext is as long as what it holds. */
function pad(value: Uint8Array): Uint8Array {
  const out = new Uint8Array((Math.floor(value.length / D.sealPadBytes) + 1) * D.sealPadBytes);
  out.set(value);
  out[value.length] = 0x80;
  return out;
}

function unpad(padded: Uint8Array): Uint8Array {
  const end = padded.findLastIndex((b) => b !== 0);
  if (padded[end] !== 0x80) throw new Error("seal: the padding is missing");
  return padded.slice(0, end);
}

const text = (b: Uint8Array): string => bufferToBase64URLString(b.slice().buffer);

/** base64url without padding, in its one spelling: `atob` also takes spaces, padding and loose last bits. */
function bytes(s: string): Uint8Array {
  const b = new Uint8Array(base64URLStringToBuffer(s));
  if (text(b) !== s) throw new Error("seal: not base64url in its one form");
  return b;
}
