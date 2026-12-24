import { useState, type ReactNode } from "react";
import { KeyRound } from "lucide-react";
import { withStepUp } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { WAIT } from "../../state/words.ts";
import { useSlow } from "../hooks.ts";
import { Button, reportError, type ButtonLook } from "../kit.tsx";
import { useUnlock } from "./useUnlock.ts";

/**
 * A button that asks for the device's own unlock and then does `run`: one tap and the owner's face, with no sheet
 * between (useUnlock.ts).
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
  const { confirm, warm } = useUnlock(reason, true, maxAgeMs);
  const press = async () => {
    setBusy(true);
    try {
      await withStepUp(run, { reason, confirm, maxAgeMs });
    } catch (e) {
      warm();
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
