import type { TrustCard } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { reportError, type ButtonLook } from "../kit.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";

/**
 * The one button of a folder's question (files-api.md §10.3, D-344): "Trust with Face ID". It runs the unlock itself,
 * with no sheet between: one tap and the owner's face. `trust` gets the list the card shows; `reload` runs when the hub
 * holds another one, or none any more (another screen was first).
 */
export function TrustButton({ card, trust, reload, disabled, ...look }: { card: TrustCard; trust: (listedAt: number) => Promise<unknown>; reload: () => Promise<unknown> | void; disabled?: boolean } & ButtonLook) {
  return (
    <UnlockButton
      {...look}
      disabled={disabled}
      verb="Trust"
      reason="Trust a folder's commands"
      run={() => trust(card.listedAt)}
      onError={(e) => (isApiError(e, "invalid_state") ? void Promise.resolve(reload()).catch(reportError) : reportError(e))}
    />
  );
}
