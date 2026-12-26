// The owner's key as a page handles it (contracts/values.md §11), for the harness's phone: made at a Face ID, opened with
// one, and with it the owner's copies for a computer. It is written from the contract and not from the page's code, so what
// it opens is what the contract says; only the seal itself is the page's (router/web/src/lib/seal.ts).
import { createHash } from "node:crypto";
import { ownerKeyText, type OpenedCopy, type OwnerCopiesResponse, type OwnerKeyAsk, type PutValuesFileResponse, type SealKey } from "../../contracts/ts/src/values.ts";
import { open, seal, type SealKeyPair } from "../../router/web/src/lib/seal.ts";
import type { Phone } from "./phone.ts";
import { waitFor } from "./wait.ts";
import type { AuthenticationResponseJSON, RequestOptionsJSON } from "./webauthn.ts";

const EC = { name: "ECDH", namedCurve: "P-256" };
const IV_BYTES = 12;
const b64u = (b: ArrayBuffer | Uint8Array): string => Buffer.from(b as Uint8Array).toString("base64url");
const sha256 = (text: string): string => createHash("sha256").update(text).digest("base64url");

export interface FaceIdOptions {
  ceremonyId: string;
  optionsJSON: RequestOptionsJSON;
  statement?: string;
  ownerKey?: OwnerKeyAsk;
}
/** An owner's key that is open: only in memory, as on the page. */
export interface OpenKey {
  keys: SealKeyPair;
  sealKey: SealKey;
}
/** What goes to the hub after a Face ID, and the key that it opened. */
export interface FaceId {
  verify: { ceremonyId: string; response: AuthenticationResponseJSON; ownerKey?: { wrapped: string } };
  opened: OpenKey | null;
  made: SealKey | null;
}

/** AES-256-GCM with what the passkey's `prf` gave for `mix` (§11.2). */
async function wrapper(phone: Phone, passkey: string, mix: string): Promise<CryptoKey> {
  const output = phone.authenticator.prf(passkey, Buffer.from(mix, "base64url"));
  const from = await crypto.subtle.importKey("raw", new Uint8Array(output), "HKDF", false, ["deriveKey"]);
  const info = new TextEncoder().encode("lunafold/owner-key/v1");
  return crypto.subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(), info }, from, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
}

/**
 * One Face ID, where the hub may offer a key for the asked passkey or give the one that is there. `ask` gets the options,
 * with the public half of a new key at its second call.
 */
export async function faceId(phone: Phone, ask: (ownerKey?: SealKey) => Promise<FaceIdOptions>): Promise<FaceId> {
  let options = await ask();
  if (options.ownerKey?.do !== "offer") {
    const response = phone.authenticator.get(options.optionsJSON, phone.origin);
    const opened = options.ownerKey?.do === "open" ? await unwrap(phone, response.id, options.ownerKey) : null;
    return { verify: { ceremonyId: options.ceremonyId, response }, opened, made: null };
  }
  const pair = await crypto.subtle.generateKey(EC, true, ["deriveBits"]);
  const sealKey = b64u(await crypto.subtle.exportKey("raw", pair.publicKey));
  options = await ask(sealKey);
  const keep = options.ownerKey;
  if (keep?.do !== "keep" || options.statement === undefined) throw new Error(`the hub offered a key and did not take one: ${JSON.stringify(options)}`);
  if (sha256(options.statement) !== options.optionsJSON.challenge) throw new Error("the challenge is not the hash of the statement");
  if ((JSON.parse(options.statement) as { nonce: string }).nonce !== sha256(ownerKeyText(sealKey, keep.mix))) throw new Error("the statement does not name the key");
  const response = phone.authenticator.get(options.optionsJSON, phone.origin);
  const iv = crypto.getRandomValues(new Uint8Array(IV_BYTES));
  const sealed = await crypto.subtle.encrypt({ name: "AES-GCM", iv }, await wrapper(phone, response.id, keep.mix), await crypto.subtle.exportKey("pkcs8", pair.privateKey));
  return { verify: { ceremonyId: options.ceremonyId, response, ownerKey: { wrapped: b64u(Buffer.concat([iv, new Uint8Array(sealed)])) } }, opened: null, made: sealKey };
}

async function unwrap(phone: Phone, passkey: string, k: Extract<OwnerKeyAsk, { do: "open" }>): Promise<OpenKey> {
  const wrapped = Buffer.from(k.wrapped, "base64url");
  const iv = new Uint8Array(wrapped.subarray(0, IV_BYTES));
  const pkcs8 = await crypto.subtle.decrypt({ name: "AES-GCM", iv }, await wrapper(phone, passkey, k.mix), new Uint8Array(wrapped.subarray(IV_BYTES)));
  const [privateKey, publicKey] = await Promise.all([
    crypto.subtle.importKey("pkcs8", pkcs8, EC, false, ["deriveBits"]),
    crypto.subtle.importKey("raw", new Uint8Array(Buffer.from(k.sealKey, "base64url")), EC, true, []),
  ]);
  return { keys: { privateKey, publicKey }, sealKey: k.sealKey };
}

/**
 * The owner's copies of the files that a computer lacks, opened and sealed for it, until none is left (§11.4). The hub lists
 * a computer that joins from its first hello on, and with its yes: the page waits for that too.
 */
export async function bringTo(phone: Phone, deploymentId: string, passkeyId: string, deviceId: string, key: OpenKey): Promise<number> {
  const statement = await waitFor("the hub lists the computer with its yes", async () => (await phone.values()).computers?.find((c) => c.deviceId === deviceId)?.yes?.statement, { timeoutMs: 60_000, intervalMs: 500 });
  const named = JSON.parse(statement) as { sealKey?: SealKey; keys?: { sealKey: SealKey }[] };
  let brought = 0;
  for (;;) {
    const { sealKey, files } = (await phone.web<OwnerCopiesResponse>("GET", `/v1/values/owner/copies?deviceId=${deviceId}&passkeyId=${passkeyId}`)).body;
    if (sealKey !== (named.sealKey ?? named.keys?.[0]?.sealKey)) throw new Error("the computer's yes names another key than the hub");
    if (files.length === 0) return brought;
    const copies: OpenedCopy[] = [];
    for (const { spaceId, root, name, version, sealed, next, replaces } of files) {
      const context = { kind: "env" as const, deploymentId, spaceId, root, name };
      const text = await open(key.keys, { ...context, to: passkeyId, version }, sealed);
      copies.push({ spaceId, root, name, from: version, version: next, replaces, sealed: await seal(sealKey, { ...context, to: deviceId, version: next }, text) });
    }
    const { copies: results } = (await phone.web<PutValuesFileResponse>("POST", "/v1/values/owner/copies", { deviceId, passkeyId, sealKey, copies })).body;
    const refused = results.filter((r) => r.status === "no_key");
    if (refused.length > 0) throw new Error(`the hub knows no key: ${JSON.stringify(refused)}`);
    brought += results.filter((r) => r.status === "stored").length;
  }
}

const loginOptions = (phone: Phone, body: object) => async (ownerKey?: SealKey): Promise<FaceIdOptions> =>
  (await phone.web<FaceIdOptions>("POST", "/v1/auth/login/options", { stepUp: true, ownerKey, ...body })).body;

/** A step-up at which the page also makes the owner's key when the hub offers one (§11.2): its public half, or null. */
export async function stepUpWithKey(phone: Phone): Promise<SealKey | null> {
  const { verify, made } = await faceId(phone, loginOptions(phone, {}));
  await phone.web("POST", "/v1/auth/login/verify", verify);
  return made;
}

/** "Bring them" with every other computer off (§11.4): one Face ID, and how many files it brought. */
export async function bringValues(phone: Phone, deploymentId: string, deviceId: string): Promise<number> {
  const { verify, opened } = await faceId(phone, loginOptions(phone, { openOwnerKey: true }));
  await phone.web("POST", "/v1/auth/login/verify", verify);
  return bringWith(phone, deploymentId, deviceId, opened);
}

/** The same with a key that a join's Face ID opened. */
export async function bringWith(phone: Phone, deploymentId: string, deviceId: string, opened: OpenKey | null): Promise<number> {
  if (opened === null) throw new Error("no owner's key was opened");
  return bringTo(phone, deploymentId, (await phone.me()).passkeyId, deviceId, opened);
}

/** `Phone.letIn` as the page does it with owner's keys: that one Face ID opens the key of its passkey too, when it has one. */
export async function letInWithKey(phone: Phone, requestId: string, number: string): Promise<OpenKey | null> {
  const path = `/v1/join-requests/${requestId}/yes`;
  const { verify, opened } = await faceId(phone, async (ownerKey) => (await phone.web<FaceIdOptions>("POST", `${path}/options`, { number, ownerKey })).body);
  await phone.web("POST", path, verify);
  return opened;
}
