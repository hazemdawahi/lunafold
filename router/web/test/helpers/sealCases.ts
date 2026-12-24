// What the browser's seal promises (contracts/values.md §2), as cases that run in Node (test/seal.test.ts) and, bundled, in
// the page of each browser (e2e/seal.spec.ts). app/internal/contract/values_test.go checks the same of Go's half.
import { base64URLStringToBuffer, bufferToBase64URLString } from "@simplewebauthn/browser";
import { AEAD_AES_256_GCM, CipherSuite, KDF_HKDF_SHA256, KEM_DHKEM_P256_HKDF_SHA256 } from "hpke";
import examples from "../../../../contracts/examples/values/SealVectors.json";
import { SEAL_KEY, sealInfo, type SealContext } from "../../../../contracts/ts/src/values.ts";
import { newSealKey, open, seal, type SealKeyPair } from "../../src/lib/seal.ts";

const vectors = examples.vectors.map((v) => ({ ...v, context: v.context as SealContext }));
const ENC = 65;
const TAG = 16;
const EC = { name: "ECDH", namedCurve: "P-256" };

const unb64 = (s: string) => new Uint8Array(base64URLStringToBuffer(s));
const b64 = (b: Uint8Array) => bufferToBase64URLString(b.slice().buffer);

/** A vector's keys as a page holds them: its private half can be used, not read. */
async function keysOf(v: { privateKey: string; publicKey: string }): Promise<SealKeyPair> {
  const point = unb64(v.publicKey);
  const jwk = { kty: "EC", crv: "P-256", d: v.privateKey, x: b64(point.subarray(1, 33)), y: b64(point.subarray(33)) };
  return {
    privateKey: await crypto.subtle.importKey("jwk", jwk, EC, false, ["deriveBits"]),
    publicKey: await crypto.subtle.importKey("raw", point, EC, true, []),
  };
}

function check(ok: boolean, what: string): void {
  if (!ok) throw new Error(what);
}

async function refuses(what: string, run: () => Promise<unknown>): Promise<void> {
  let took = true;
  try {
    await run();
  } catch {
    took = false;
  }
  check(!took, `took ${what}`);
}

export const sealCases: Record<string, () => Promise<void>> = {
  "opens what Go sealed and what a browser sealed": async () => {
    check(["go", "browser"].every((by) => vectors.some((v) => v.sealedBy === by)), "a vector of each side is missing");
    for (const v of vectors) check(new TextDecoder().decode(await open(await keysOf(v), v.context, v.sealed)) === v.value, v.name);
  },

  "opens its own values again, and shows their length in steps only": async () => {
    const { keys, sealKey } = await newSealKey();
    check(SEAL_KEY.test(sealKey), `the public key is ${sealKey}`);
    const context = vectors[0]!.context;
    for (const [size, padded] of [[0, 256], [1, 256], [255, 256], [256, 512], [65_536, 65_792]] as const) {
      const value = Uint8Array.from({ length: size }, (_, i) => (i % 2 ? 0 : 0x80)); // bytes that look like padding
      const sealed = await seal(sealKey, context, value);
      check(unb64(sealed).length === ENC + padded + TAG, `${size} bytes sealed as ${unb64(sealed).length}`);
      const opened = await open(keys, context, sealed);
      check(opened.length === size && opened.every((b, i) => b === value[i]), `${size} bytes came back as ${opened.length} others`);
    }
    check((await seal(sealKey, context, new Uint8Array())) !== (await seal(sealKey, context, new Uint8Array())), "two seals of one value are alike");
  },

  "opens nothing under another context, for another key, or after a change": async () => {
    const v = vectors[0]!;
    const keys = await keysOf(v);
    const c = v.context;
    const contexts: Record<string, object> = {
      kind: { kind: "agent" },
      deploymentId: { deploymentId: `${c.deploymentId}x` },
      to: { to: `${c.to}x` },
      spaceId: { spaceId: `${c.spaceId}x` },
      root: { root: "other" },
      name: { name: ".env.local" },
      version: { version: c.version + 1 },
      "border of two parts": { root: "", name: `${c.root}/${c.name}` },
    };
    for (const part of Object.keys(c)) check(part in contexts, `no case for ${part}`);
    for (const [part, other] of Object.entries(contexts)) await refuses(`another ${part}`, () => open(keys, { ...c, ...other }, v.sealed));
    const stranger = (await newSealKey()).keys;
    await refuses("another key", () => open(stranger, c, v.sealed));
    await refuses("the wrong public half", () => open({ ...keys, publicKey: stranger.publicKey }, c, v.sealed));

    const raw = unb64(v.sealed);
    for (const i of [0, 1, ENC - 1, ENC, raw.length - TAG - 1, raw.length - 1]) {
      const changed = raw.slice();
      changed[i]! ^= 1;
      await refuses(`a changed byte ${i}`, () => open(keys, c, b64(changed)));
    }
    for (const n of [0, ENC - 1, ENC, raw.length - 1]) await refuses(`the first ${n} bytes`, () => open(keys, c, b64(raw.subarray(0, n))));
  },

  "takes one spelling of base64url, and only a point of the curve as a key": async () => {
    const v = vectors[0]!;
    const keys = await keysOf(v);
    const last = v.sealed.at(-1)!;
    const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
    const spellings = {
      padding: `${v.sealed}=`,
      "a line break": `${v.sealed.slice(0, 40)}\n${v.sealed.slice(40)}`,
      "a space after": `${v.sealed} `,
      "the other alphabet": v.sealed.replaceAll("-", "+").replaceAll("_", "/"),
      "loose last bits": v.sealed.slice(0, -1) + alphabet[alphabet.indexOf(last) + 1],
    };
    check(unb64(v.sealed).length % 3 !== 0, "the last letter of this vector has no loose bits");
    for (const [what, text] of Object.entries(spellings)) {
      check(text !== v.sealed, `${what} changes nothing`);
      await refuses(what, () => open(keys, v.context, text));
    }
    const point = unb64(v.publicKey);
    point[64]! ^= 1;
    for (const to of ["", "AAAA", b64(point), b64(unb64(v.publicKey).subarray(0, 33)), `${v.publicKey}=`]) {
      await refuses(`the key ${JSON.stringify(to)}`, () => seal(to, v.context, new Uint8Array()));
    }
    await refuses("a NUL in the context", () => seal(v.publicKey, { ...v.context, root: "a\0b" }, new Uint8Array()));
  },

  "refuses bytes that were sealed without the padding": async () => {
    const { keys } = await newSealKey();
    const context = vectors[0]!.context;
    const suite = new CipherSuite(KEM_DHKEM_P256_HKDF_SHA256, KDF_HKDF_SHA256, AEAD_AES_256_GCM);
    const asIs = async (...held: number[]) => {
      const { encapsulatedSecret, ciphertext } = await suite.Seal(keys.publicKey, Uint8Array.from(held), { info: sealInfo(context) });
      return open(keys, context, b64(Uint8Array.from([...encapsulatedSecret, ...ciphertext])));
    };
    check(String(await asIs(7, 0x80, 0)) === "7", "the same bytes with a padding do not open");
    for (const held of [[], [0, 0], [7], [7, 0], [0x80, 7]]) await refuses(`[${held}]`, () => asIs(...held));
  },

  "keeps its private key where nobody can read it": async () => {
    const { keys } = await newSealKey();
    check(!keys.privateKey.extractable, "the private key can be exported");
    for (const format of ["jwk", "pkcs8"] as const) await refuses(`an export as ${format}`, () => crypto.subtle.exportKey(format as "pkcs8", keys.privateKey));
  },
};
