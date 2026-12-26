import { useState, type ReactNode } from "react";
import { KeyRound } from "lucide-react";
import { isApiError } from "../../api/errors.ts";
import { stepUpFresh, withStepUp } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { hubAway } from "../../state/app.ts";
import { NO_HUB, WAIT } from "../../state/words.ts";
import { useSlow } from "../hooks.ts";
import { Button, reportError, type ButtonLook } from "../kit.tsx";
import { cn } from "@/lib/utils";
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
  onAway = () => onError(new Error(NO_HUB)),
  away = false,
  sending,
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
  /** It was pressed while the hub, which checks the unlock, cannot be reached. */
  onAway?: () => void;
  /** The hub cannot be reached, and a line of the screen's own says so. */
  away?: boolean;
  /** Its answer is on its way: true once that takes long, and then its words say so. */
  sending?: boolean;
  children?: ReactNode;
  disabled?: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const slow = useSlow(busy);
  const { confirm, warm } = useUnlock(reason, true, maxAgeMs);
  const press = async () => {
    const fresh = stepUpFresh(maxAgeMs);
    if (!fresh && hubAway()) return onAway();
    setBusy(true);
    let unlocked = fresh;
    try {
      await withStepUp(run, { reason, confirm: () => confirm().then(() => void (unlocked = true)), maxAgeMs });
    } catch (e) {
      warm();
      if (!unlocked && isApiError(e, "unavailable") && e.status === 0) onAway();
      else onError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    // Words that say how far it is are read: they are not dimmed.
    <Button {...look} className={cn(look.className, sending && "aria-disabled:opacity-100")} busy={busy || sending === true} disabled={disabled} onClick={() => void press()} data-slot="unlock-button" {...(away && { "aria-disabled": true })}>
      <KeyRound aria-hidden="true" className="size-[18px]" />
      {busy && slow && sending === undefined ? WAIT.unlock(unlockName()) : (children ?? `${verb} with ${unlockName()}`)}
    </Button>
  );
}
