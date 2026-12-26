import { useEffect, useState } from "react";
import { unlockName } from "../../auth/unlock.ts";
import { app, connectionCut } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { NO_HUB } from "../../state/words.ts";
import { useOffline } from "../hooks.ts";

/**
 * The line over answers that ask for the owner's unlock: which one, or that it cannot work now. `unlock` is for their
 * buttons (UnlockButton.tsx): one may be pressed before the page knows that it has no connection.
 */
export function useUnlockLine(asks: boolean): { line: string | null; unlock: { away: boolean; onAway: () => void } } {
  const offline = useOffline();
  const cut = useStore(app, connectionCut);
  const [pressed, setPressed] = useState(false);
  useEffect(() => {
    if (!cut) setPressed(false);
  }, [cut]);
  const away = asks && (offline || pressed);
  return { line: !asks ? null : away ? NO_HUB : `Allowing asks for ${unlockName()}.`, unlock: { away, onAway: () => setPressed(true) } };
}
