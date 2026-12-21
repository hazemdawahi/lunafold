import { useEffect, useMemo } from "react";
import { KeyRound } from "lucide-react";
import { isApiError } from "../../api/errors.ts";
import { createSignIn } from "../../auth/passkeys.ts";
import { stepUpFresh, withStepUp } from "../../auth/stepUp.ts";
import type { TrustCard } from "../../contract.ts";
import { noteStepUp } from "../../state/app.ts";
import { ActionButton, type ButtonLook } from "../kit.tsx";

/**
 * The one button of a folder's question (files-api.md §10.3, D-344). It runs the passkey itself, with no sheet between:
 * one tap and the owner's face. `trust` gets the list the card shows; `reload` runs when the router holds another one,
 * or none any more (another screen was first).
 */
export function TrustButton({ card, trust, reload, ...look }: { card: TrustCard; trust: (listedAt: number) => Promise<unknown>; reload: () => Promise<unknown> | void } & ButtonLook) {
  const signIn = useMemo(() => createSignIn(true), []);
  // Safari runs a passkey only close to the tap, so its options are there before it.
  useEffect(() => {
    if (!stepUpFresh()) signIn.warm();
  }, [signIn]);
  const run = async () => {
    try {
      await withStepUp(() => trust(card.listedAt), { reason: "Trust a folder's commands", confirm: async () => noteStepUp((await signIn.run()).stepUpAt) });
    } catch (e) {
      if (isApiError(e, "invalid_state")) return void (await reload());
      signIn.warm();
      throw e;
    }
  };
  return (
    <ActionButton {...look} onClick={run}>
      <KeyRound aria-hidden="true" className="size-[18px]" />
      Trust with passkey
    </ActionButton>
  );
}
