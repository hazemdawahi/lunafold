import { useEffect, useMemo, useState } from "react";
import { KeyRound } from "lucide-react";
import { describeError, isApiError } from "../../api/errors.ts";
import { createSignIn, fetchMe, PasskeyCancelled, webAuthnAvailable } from "../../auth/passkeys.ts";
import { bootAuth, signedIn } from "../../state/app.ts";
import { Button, Notice, Spinner } from "../kit.tsx";
import { AuthHeader, AuthLayout, AuthMessage, AuthNote, Wordmark } from "./AuthLayout.tsx";

export function SignInScreen({ offline }: { offline: boolean }) {
  const signIn = useMemo(() => createSignIn(false), []);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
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
      <AuthHeader title={<Wordmark />}>Your sessions and files, from your laptop and the cloud.</AuthHeader>
      {offline ? (
        <Notice tone="error" role="alert">
          The router could not be reached.
          <div className="mt-2.5">
            <Button variant="outline" size="sm" onClick={() => void bootAuth()}>
              Try again
            </Button>
          </div>
        </Notice>
      ) : null}
      {!supported ? (
        <Notice tone="error" role="alert">
          This browser does not support passkeys. Use Safari on iPhone, or a current Chrome, Edge or Firefox.
        </Notice>
      ) : (
        <Button block className="min-h-12 text-base shadow-[0_10px_28px_-12px_rgb(107_75_216/0.75)] sm:min-h-11 sm:text-[15px]" onClick={() => void run()} busy={busy}>
          {busy ? <Spinner label="Signing in" /> : <KeyRound aria-hidden="true" className="size-[18px]" />}
          Sign in with passkey
        </Button>
      )}
      {message ? <AuthMessage>{message}</AuthMessage> : null}
      <AuthNote>
        First time here? Open the setup link that <code>npx lunafold init</code> printed on your laptop.
      </AuthNote>
    </AuthLayout>
  );
}
