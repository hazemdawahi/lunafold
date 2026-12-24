import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { KeyRound } from "lucide-react";
import { requestStepUp, stepUpFresh, withStepUp } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { noteStepUp } from "../../state/app.ts";
import { WAIT } from "../../state/words.ts";
import { useSlow } from "../hooks.ts";
import { Button, reportError, type ButtonLook } from "../kit.tsx";

type SignIn = ReturnType<(typeof import("../../auth/passkeys.ts"))["createSignIn"]>;

/**
 * A button that asks for the device's own unlock and then does `run`: one tap and the owner's face, with no sheet
 * between. A browser runs a passkey only close to a tap, so the code and the options of the prompt are fetched while
 * the button shows. If the browser refuses the prompt all the same, the sheet with its own button is the way back.
 *
 * With no `children` it says so itself: "Confirm with Face ID". A button with words of its own ("Trust") gets a line
 * beside it from the screen: "Asks for Face ID."
 */
export function UnlockButton({
  reason,
  run,
  verb = "Confirm",
  maxAgeMs,
  onError = reportError,
  children,
  disabled,
  ...look
}: ButtonLook & {
  /** What it is for, in the sheet: "Trust a folder's commands". */
  reason: string;
  run: () => Promise<unknown>;
  /** "Trust" gives "Trust with Face ID". */
  verb?: string;
  /** How old the last unlock may be; the contract's `stepUpMaxAgeMs` when it is not given. */
  maxAgeMs?: number;
  onError?: (e: unknown) => void;
  children?: ReactNode;
  disabled?: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const slow = useSlow(busy);
  const signIn = useRef<SignIn | null>(null);
  const warm = useCallback(async () => {
    signIn.current ??= (await import("../../auth/passkeys.ts")).createSignIn(true);
    signIn.current.warm();
  }, []);
  useEffect(() => {
    if (!stepUpFresh(maxAgeMs)) void warm().catch(() => undefined);
  }, [warm, maxAgeMs]);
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
  const press = async () => {
    setBusy(true);
    try {
      await withStepUp(run, { reason, confirm, maxAgeMs });
    } catch (e) {
      void warm().catch(() => undefined);
      onError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Button {...look} busy={busy} disabled={disabled} onClick={() => void press()} data-slot="unlock-button">
      <KeyRound aria-hidden="true" className="size-[18px]" />
      {busy && slow ? WAIT.unlock(unlockName()) : (children ?? `${verb} with ${unlockName()}`)}
    </Button>
  );
}
