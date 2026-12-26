import { D, type AuthenticationResponseJSON, type PublicKeyCredentialRequestOptionsJSON } from "../contract.ts";
import type { OwnerKeyAsk, SealKey, WrappedKey } from "../../../../contracts/ts/src/values.ts";
import { hashOf, newOwnerKey, nonceOf, prfFor, prfOf, unwrapKey, wipe, wrapKey } from "../lib/ownerkey.ts";
import type { SealKeyPair } from "../lib/seal.ts";

// What a prompt of the passkey does about the owner's key (contracts/values.md §11.2, §11.4): it makes one, or opens the one
// that is there, in the same touch. This is downloaded when the hub's answer says so, and never while the hub has owner's
// keys switched off. A passkey without `prf` changes nothing: the yes counts, and the page says nothing.

/** The options of any prompt that can have a part about a key. */
export interface Asks {
  optionsJSON: PublicKeyCredentialRequestOptionsJSON;
  statement?: string;
  ownerKey?: OwnerKeyAsk;
}
/** An owner's key that the passkey has just opened. */
export interface OpenedKey {
  sealKey: SealKey;
  keys: SealKeyPair;
}
export interface KeyPart {
  /** What the prompt asks for besides the signature. */
  extensions: object;
  /** After the prompt, with what its extensions gave. A key that did not open is `opened: null`. */
  done(results: unknown): Promise<{ ownerKey?: { wrapped: WrappedKey }; opened?: OpenedKey | null }>;
}
/** `key` is null when the prompt is one as ever. */
export interface Ready<T> {
  opts: T;
  key: KeyPart | null;
}

/** This passkey gave no `prf`: the page makes no key again until it is loaded anew. */
let noPrf = false;

function opens({ mix, sealKey, wrapped }: Extract<OwnerKeyAsk, { do: "open" }>): KeyPart {
  return {
    extensions: prfFor(mix),
    async done(results) {
      const prf = prfOf(results);
      const keys = prf && (await unwrapKey(sealKey, wrapped, prf));
      return { opened: keys && { sealKey, keys } };
    },
  };
}

/** `first` is the hub's answer, with a part about a key; `ask` asks once more, with the key that this page has made. */
export async function withKey<T extends Asks>(first: T, ask: (sealKey: SealKey) => Promise<T>): Promise<Ready<T>> {
  if (first.ownerKey?.do === "open") return { opts: first, key: opens(first.ownerKey) };
  if (first.ownerKey?.do !== "offer" || noPrf) return { opts: first, key: null };
  const { sealKey, secret } = await newOwnerKey();
  // A yes never fails for its key: without an answer to the second question the first one is still good.
  const opts = await ask(sealKey).catch(() => null);
  const keep = opts?.ownerKey;
  if (!opts || keep?.do !== "keep") {
    wipe(secret);
    return keep?.do === "open" ? { opts: opts!, key: opens(keep) } : { opts: opts ?? first, key: null };
  }
  const nonce = (JSON.parse(opts.statement ?? "{}") as { nonce?: string }).nonce;
  if (nonce !== (await nonceOf(sealKey, keep.mix)) || opts.optionsJSON.challenge !== (await hashOf(opts.statement!))) {
    wipe(secret);
    throw new Error("Your hub asked for something else. Update Lunafold, then try again.");
  }
  // A prompt that never came leaves nothing behind: what it was for is over by then.
  let over = false;
  const end = setTimeout(() => {
    over = true;
    wipe(secret);
  }, D.webauthnChallengeTtlMs);
  return {
    opts,
    key: {
      extensions: prfFor(keep.mix),
      async done(results) {
        clearTimeout(end);
        const prf = prfOf(results);
        if (!prf) noPrf = true;
        if (!prf || over) {
          wipe(secret, prf ?? undefined);
          return {};
        }
        return wrapKey(secret, prf).then((wrapped) => ({ ownerKey: { wrapped } }), () => ({}));
      },
    },
  };
}
