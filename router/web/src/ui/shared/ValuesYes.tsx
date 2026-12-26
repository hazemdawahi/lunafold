import { useCallback, useEffect, useRef, useState } from "react";
import { KeyRound } from "lucide-react";
import type { ValuesFile, ValuesProject } from "../../../../../contracts/ts/src/values.ts";
import { authApi } from "../../api/routes.ts";
import { unlockName } from "../../auth/unlock.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, noteStepUp, refreshStatus } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { Button, reportError, type ButtonLook } from "../kit.tsx";
import { QUIET_TEXT } from "./Rack.tsx";

// The owner's yes to a project's values (values.md §5.2), for the folder's card (sessions/ValuesLine.tsx) and for a
// server's page (machines/ValuesRow.tsx): one tap and one prompt of the passkey, which signs what the hub wrote down.

type Ceremony = ReturnType<(typeof import("../../auth/passkeys.ts"))["createValuesYes"]>;

const keyOf = (deviceId: string) => app.get().status?.devices.find((d) => d.deviceId === deviceId)?.sealKey ?? null;

/** The key that a yes of this page was for, by project and server: a card that comes back for another one says why. */
const signedKeys = new Map<string, string>();

export interface ValuesYes {
  /** The hub asks a passkey that this browser did not sign in with: the name of its phone or computer. */
  other: string | null;
  /** Why the same is asked once more. */
  why: string | null;
  /** The yes stands at the hub: a tap that comes after it needs no prompt. */
  given: boolean;
  /** Runs the prompt; false when it has to be asked again. */
  give(): Promise<boolean>;
}

/**
 * The yes for one server, or for `everywhere`; without a project the one for a computer of the owner's (values.md §10.2).
 * What the passkey signs is fetched before the tap, because Safari runs a passkey only close to one, and again when the
 * server has another key: a yes holds for the key it names.
 */
export function useValuesYes(project: ValuesProject | null, deviceId: string, everywhere = false): ValuesYes {
  const { spaceId, root } = project ?? {};
  const sealKey = useStore(app, (s) => s.status?.devices.find((d) => d.deviceId === deviceId)?.sealKey ?? null);
  const name = useStore(app, (s) => s.status?.devices.find((d) => d.deviceId === deviceId)?.name ?? "This server");
  const aboutKey = (key: string | null) => JSON.stringify([spaceId, root, deviceId, everywhere, key]);
  const about = aboutKey(sealKey);
  const [other, setOther] = useState<string | null>(null);
  const [why, setWhy] = useState<string | null>(null);
  const [given, setGiven] = useState<string | null>(null);
  const passkey = useRef<Ceremony | null>(null);
  const place = JSON.stringify([spaceId, root, deviceId]);
  const askedKey = useRef(signedKeys.get(place) ?? sealKey);
  const newKey = `${name} has a new key, so it asks you once more.`;

  const prepare = useCallback(async () => {
    passkey.current = null;
    const { createValuesYes } = await import("../../auth/passkeys.ts");
    const ceremony = createValuesYes(spaceId === undefined || root === undefined ? null : { spaceId, root }, everywhere ? null : deviceId);
    passkey.current = ceremony;
    return ceremony;
  }, [spaceId, root, deviceId, everywhere]);

  useEffect(() => {
    let live = true;
    const look = async () => {
      const asked = (await (await prepare()).warm())?.passkeyId;
      const mine = !asked || asked === app.get().me?.passkeyId;
      const known = mine ? null : ((await authApi.passkeys()).passkeys.find((p) => p.passkeyId === asked)?.name ?? null);
      if (live) setOther(known);
    };
    look().catch(() => undefined);
    return () => void (live = false);
  }, [prepare, about]);

  // The key came with the status, or it is another one than when the question came.
  useEffect(() => {
    if (askedKey.current !== null && sealKey !== null && sealKey !== askedKey.current) setWhy(newKey);
    if (sealKey !== null) askedKey.current = sealKey;
  }, [sealKey, newKey]);

  const give = async () => {
    setWhy(null);
    const ceremony = passkey.current ?? (await prepare());
    try {
      const says = await ceremony.run();
      noteStepUp(null);
      const signed = says.keys.find((k) => k.deviceId === deviceId)?.sealKey ?? null;
      // The hub's own word on which of the two is the newer one.
      if (keyOf(deviceId) !== signed) await refreshStatus().catch(() => undefined);
      const now = keyOf(deviceId);
      if (now !== null && now !== signed) {
        void ceremony.warm();
        setWhy(newKey);
        return false;
      }
      if (signed) signedKeys.set(place, signed);
      setGiven(aboutKey(now));
      return true;
    } catch (e) {
      void ceremony.warm();
      if (!(e as { refused?: boolean }).refused) throw e;
      setWhy("Your browser did not ask you. Tap once more.");
      return false;
    }
  };
  return { other, why, given: given === about, give };
}

/** "Start with Face ID": the yes, and then what it was for. After a yes that stands it is only the second. */
export function YesButton({ verb, yes, then, disabled, ...look }: ButtonLook & { verb: string; yes: ValuesYes; then: () => Promise<unknown>; disabled?: boolean }) {
  const [busy, setBusy] = useState(false);
  const press = async () => {
    setBusy(true);
    try {
      if (yes.given || (await yes.give())) await then();
    } catch (e) {
      reportError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Button {...look} busy={busy} disabled={disabled} onClick={() => void press()} data-slot="values-yes">
      {yes.given ? null : <KeyRound aria-hidden="true" className="size-[18px]" />}
      {/* The passkey of another phone or computer has a name of its own there. */}
      {yes.given || yes.other ? verb : `${verb} with ${unlockName()}`}
    </Button>
  );
}

/** Which phone or computer has the passkey that the hub asks: the oldest one, which the most machines know (auth.md §4.5). */
export function OtherPasskey({ name }: { name: string }) {
  return (
    <>
      Confirm once with “<RemoteText text={name} />”, which you signed in with first. Do it there, or scan the code that shows here.
    </>
  );
}

export function LostPasskey() {
  return (
    <p className={`mt-2 ${QUIET_TEXT}`}>
      No longer have it? Run <code>npx lunafold init --recover</code> on your computer. It signs out every machine and browser.
    </p>
  );
}

/** What the owner should know before he taps: why it is asked again, and which phone or computer it needs. */
export function YesNotes({ yes }: { yes: ValuesYes }) {
  if (yes.given || (!yes.why && !yes.other)) return null;
  return (
    <div data-slot="values-notes" className="mt-2 type-quiet text-pretty">
      {yes.why ? (
        <p role="alert" className="font-semibold">
          <RemoteText text={yes.why} />
        </p>
      ) : null}
      {yes.other ? (
        <>
          <p>
            <OtherPasskey name={yes.other} />
          </p>
          <LostPasskey />
        </>
      ) : null}
    </div>
  );
}

/** The names in a project's files, a line for each file. Never a value: the hub has none. */
export function ValueNames({ files }: { files: readonly ValuesFile[] }) {
  return (
    <ul data-slot="value-names" className="flex flex-col gap-1.5 type-quiet">
      {files.map((f) => (
        <li key={f.name} className="[overflow-wrap:anywhere]">
          <RemoteText className="font-semibold" text={f.name} />: <RemoteText text={f.names.join(", ")} />
        </li>
      ))}
    </ul>
  );
}
