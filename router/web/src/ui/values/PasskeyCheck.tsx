import { useEffect, useRef, useState } from "react";
import { Check, KeyRound, X } from "lucide-react";
import type { PublicKeyCredentialRequestOptionsJSON } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";
import { answerOf, PasskeyCancelled } from "../../auth/passkeys.ts";
import { unlockName } from "../../auth/unlock.ts";
import { toHex } from "../../lib/format.ts";
import { newOwnerKey, prfFor, prfOf, unwrapKey, wipe, wrapKey } from "../../lib/ownerkey.ts";
import { open, seal } from "../../lib/seal.ts";
import { Button } from "../kit.tsx";
import { Page } from "../shared/Page.tsx";
import { QUIET_TEXT } from "../shared/Rack.tsx";

// The owner's own trial of a passkey (contracts/values.md §11.1), at `#/passkey-check`, which nothing links to: whether what
// his passkey gives can open his key, and whether it is the same on another device. The page sends nothing and keeps
// nothing: what the passkey gave is overwritten, and eight characters of a hash of it stay on the screen.

/** The SHA-256 of "lunafold/passkey-check/v1": the same question on every device, and one that no owner's key asks. */
const ASKED = "YFPHFXOgK5gKEsldmT6mKVUtleceLcbE_i97H4lWERQ";
const MARK_CHARS = 8;

/** One prompt: what the passkey gave for `ASKED`, null when it gives nothing. `only` is the one that answered before. */
async function ask(only?: string): Promise<{ id: string; prf: Uint8Array<ArrayBuffer> | null }> {
  let prf: Uint8Array<ArrayBuffer> | null = null;
  const options = {
    challenge: btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(32)))).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", ""),
    rpId: location.hostname,
    allowCredentials: only ? [{ id: only, type: "public-key" }] : [],
    userVerification: "required",
  } as PublicKeyCredentialRequestOptionsJSON;
  const { response } = await answerOf(options, { extensions: prfFor(ASKED), done: async (results) => ((prf = prfOf(results)), {}) });
  return { id: response.id, prf };
}

/** Eight characters that are the same wherever the passkey gives the same. */
async function markOf(prf: Uint8Array): Promise<string> {
  const asked = new TextEncoder().encode(ASKED);
  const both = new Uint8Array(prf.length + asked.length);
  both.set(prf);
  both.set(asked, prf.length);
  const mark = toHex(await crypto.subtle.digest("SHA-256", both)).slice(0, MARK_CHARS);
  wipe(both);
  return mark;
}

/** A sample goes the way of the values: sealed for a new key, which `first` wraps and `second` opens. Both are overwritten. */
async function sampleOpens(first: Uint8Array<ArrayBuffer>, second: Uint8Array<ArrayBuffer>): Promise<boolean> {
  const context = { kind: "env", deploymentId: "sample", to: "sample", spaceId: "sample", root: "", name: ".env", version: 1 } as const;
  const sample = "SAMPLE=1\n";
  try {
    const { sealKey, secret } = await newOwnerKey();
    const sealed = await seal(sealKey, context, new TextEncoder().encode(sample));
    const keys = await unwrapKey(sealKey, await wrapKey(secret, first), second);
    return keys !== null && new TextDecoder().decode(await open(keys, context, sealed)) === sample;
  } catch {
    return false;
  } finally {
    wipe(first, second);
  }
}

interface Result {
  gives: boolean;
  same: boolean;
  opens: boolean;
  mark: string | null;
}

const NOTHING: Result = { gives: false, same: false, opens: false, mark: null };

export function PasskeyCheck() {
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const [result, setResult] = useState<Result | null>(null);
  /** What the first prompt gave, until the second one: a browser may want a tap for each. */
  const first = useRef<Awaited<ReturnType<typeof ask>> | null>(null);
  useEffect(() => () => wipe(first.current?.prf ?? undefined), []);

  const check = async () => {
    setBusy(true);
    setMessage(null);
    setResult(null);
    try {
      const one = (first.current ??= await ask());
      if (!one.prf) {
        first.current = null;
        return setResult(NOTHING);
      }
      const two = await ask(one.id);
      first.current = null;
      const same = two.prf !== null && two.prf.length === one.prf.length && two.prf.every((b, i) => b === one.prf![i]);
      const mark = await markOf(one.prf);
      const opens = two.prf !== null && (await sampleOpens(one.prf, two.prf));
      wipe(one.prf);
      setResult({ gives: true, same, opens, mark });
    } catch (e) {
      setMessage(e instanceof PasskeyCancelled ? (first.current ? "Tap once more for the second time." : "Cancelled. Tap again to check.") : describeError(e));
    } finally {
      setBusy(false);
    }
  };

  const can = result !== null && result.gives && result.same && result.opens;
  return (
    <Page slot="passkey-check" title="Passkey check" backHref="#/settings">
      <p className="type-read">Can this passkey bring your values back on a new computer? One tap, then {unlockName()} twice.</p>
      <div>
        <Button busy={busy} onClick={() => void check()}>
          <KeyRound aria-hidden="true" className="size-[18px]" />
          Check this passkey
        </Button>
      </div>
      <div role="status" className="flex flex-col gap-4">
        {message ? <p className="type-quiet">{message}</p> : null}
        {result ? (
          <>
            <p className="type-title">{can ? "This passkey can bring your values back" : "It cannot"}</p>
            <ul className="flex flex-col gap-1.5 type-read">
              <Tick is={result.gives}>It gives a key</Tick>
              <Tick is={result.same}>It gives the same key twice</Tick>
              <Tick is={result.opens}>That key opens a sample</Tick>
            </ul>
            {result.mark ? (
              <p className="type-read">
                <code data-slot="passkey-mark" className="type-code text-lg font-semibold">
                  {result.mark}
                </code>
                <span className="block">Open this page on your other device with the same passkey. It must show the same {MARK_CHARS} characters there.</span>
              </p>
            ) : null}
          </>
        ) : null}
      </div>
      <p className={QUIET_TEXT}>This page sends nothing and keeps nothing.</p>
    </Page>
  );
}

function Tick({ is, children }: { is: boolean; children: string }) {
  const Icon = is ? Check : X;
  return (
    <li className="flex items-center gap-2.5">
      <Icon aria-hidden="true" className={is ? "size-5" : "size-5 text-destructive"} />
      {children}
      <span className="sr-only">{is ? ": yes" : ": no"}</span>
    </li>
  );
}
