import { useEffect, useMemo, useState } from "react";
import { describeError, isApiError } from "../../api/errors.ts";
import { createSignIn, fetchMe, PasskeyCancelled, webAuthnAvailable } from "../../auth/passkeys.ts";
import { unlockName } from "../../auth/unlock.ts";
import { app, bootAuth, signedIn } from "../../state/app.ts";
import { withSessions } from "../../state/side.ts";
import { useStore } from "../../state/store.ts";
import { Button, Notice, Spinner } from "../kit.tsx";
import { AuthHeader, AuthLayout, AuthMessage, AuthNote } from "./AuthLayout.tsx";

export function SignInScreen({ offline }: { offline: boolean }) {
  const signIn = useMemo(() => createSignIn(false), []);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const rests = useStore(app, (s) => s.rests);
  const supported = webAuthnAvailable();

  useEffect(() => {
    if (supported && !offline) signIn.warm();
  }, [signIn, supported, offline]);

  const run = async () => {
    setBusy(true);
    setMessage(null);
    try {
      await signIn.run();
      signedIn(await fetchMe());
    } catch (e) {
      if (e instanceof PasskeyCancelled) setMessage("Sign-in was cancelled.");
      else if (isApiError(e, "rate_limited")) setMessage("Too many failed attempts. Wait a few minutes and try again.");
      else setMessage(describeError(e));
      signIn.warm();
    } finally {
      setBusy(false);
    }
  };

  return (
    <AuthLayout>
      <AuthHeader title="Lunafold" page="Sign in">{withSessions() ? "Your sessions and files, on every machine you use." : "Your projects, on every computer and server you use."}</AuthHeader>
      {offline ? (
        <Notice role="alert" className="relative z-[1] flex w-full items-center justify-between gap-4 bg-(--panel) py-2.5">
          {rests ?? "Your hub could not be reached."}
          <Button variant="outline" size="sm" className="min-h-9 shrink-0" onClick={() => void bootAuth()}>
            Try again
          </Button>
        </Notice>
      ) : null}
      {!supported ? (
        <Notice role="alert" className="relative z-[1] bg-(--panel)">
          This browser does not support passkeys. Use Safari on iPhone, or a current Chrome, Edge or Firefox.
        </Notice>
      ) : (
        <Button className="relative z-[1] w-full max-w-[20rem]" onClick={() => void run()} busy={busy}>
          {busy ? <Spinner label="Signing in" /> : null}
          Sign in with {unlockName()}
        </Button>
      )}
      {message ? <AuthMessage>{message}</AuthMessage> : null}
      <AuthNote>
        First time here? Run <code>npx lunafold init</code> on your computer and {withSessions() ? "scan the code it shows" : "follow what it says"}.
      </AuthNote>
      <AuthNote>Signed in on another device? Open Settings, Passkeys there, and choose Get a setup link.</AuthNote>
    </AuthLayout>
  );
}
