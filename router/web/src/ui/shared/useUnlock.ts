import { useCallback, useEffect, useRef } from "react";
import { requestStepUp, stepUpFresh } from "../../auth/stepUp.ts";
import { noteStepUp } from "../../state/app.ts";

type SignIn = ReturnType<(typeof import("../../auth/passkeys.ts"))["createSignIn"]>;

export interface Unlock {
  /** Asks for the device's own unlock right after a tap, with no sheet between; rejects when the owner says no. */
  confirm: () => Promise<void>;
  /** Fetches what the next prompt needs. */
  warm: () => void;
}

/**
 * The device's own unlock for a button: one tap and the owner's face. A browser runs a passkey only close to a tap, so the
 * code and the options of the prompt are fetched while the button shows (`shows`). If the browser refuses the prompt all
 * the same, the sheet with its own button is the way back. `reason` is what that sheet says it is for.
 */
export function useUnlock(reason: string, shows = true, maxAgeMs?: number): Unlock {
  const signIn = useRef<SignIn | null>(null);
  const load = useCallback(async () => {
    signIn.current ??= (await import("../../auth/passkeys.ts")).createSignIn(true);
    signIn.current.warm();
  }, []);
  const warm = useCallback(() => void load().catch(() => undefined), [load]);
  useEffect(() => {
    if (!shows) return;
    const again = () => {
      if (!document.hidden && !stepUpFresh(maxAgeMs)) warm();
    };
    again();
    // What was fetched for a prompt lasts some minutes: a page that comes back later needs it anew.
    document.addEventListener("visibilitychange", again);
    return () => document.removeEventListener("visibilitychange", again);
  }, [warm, shows, maxAgeMs]);
  const confirm = async () => {
    // Not there yet (a slow start, no connection): the sheet loads it, and has a tap of its own.
    if (!signIn.current) return requestStepUp(reason);
    try {
      noteStepUp((await signIn.current.run()).stepUpAt);
    } catch (e) {
      // Cancelled by the owner is his answer. For a prompt that the browser did not show, the sheet has a button of its own.
      if (!(e as { refused?: boolean }).refused) throw e;
      await requestStepUp(reason);
    }
  };
  return { confirm, warm };
}
