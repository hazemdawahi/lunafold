import { useEffect, useMemo, useState } from "react";
import { describeError, isApiError } from "../../api/errors.ts";
import { createSignIn, fetchMe, PasskeyCancelled } from "../../auth/passkeys.ts";
import { signedIn } from "../../state/app.ts";

/** The sign-in with a passkey, for the button of the sign-in screen and of a setup link: `run` belongs to a tap. */
export function useSignIn(ready: boolean) {
  const signIn = useMemo(() => createSignIn(false), []);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);

  useEffect(() => {
    if (ready) signIn.warm();
  }, [signIn, ready]);

  const run = async () => {
    setBusy(true);
    setMessage(null);
    let passed = false;
    try {
      await signIn.run();
      passed = true;
      signedIn(await fetchMe());
    } catch (e) {
      if (e instanceof PasskeyCancelled) setMessage("Sign-in was cancelled.");
      else if (isApiError(e, "rate_limited")) setMessage("Too many failed attempts. Wait a few minutes and try again.");
      else if (!passed && isApiError(e, "unauthorized")) setMessage("This passkey does not work here any more. Make a new one.");
      else setMessage(describeError(e));
      signIn.warm();
    } finally {
      setBusy(false);
    }
  };
  return { busy, message, run };
}
