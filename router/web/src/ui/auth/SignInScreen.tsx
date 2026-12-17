import { useEffect, useMemo, useState } from "preact/hooks";
import { describeError, isApiError } from "../../api/errors.ts";
import { createSignIn, fetchMe, PasskeyCancelled, webAuthnAvailable } from "../../auth/passkeys.ts";
import { bootAuth, signedIn } from "../../state/app.ts";
import { Logo, Spinner } from "../kit.tsx";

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
    <main class="screen">
      <div class="content">
        <div class="center-col">
          <div class="brand">
            <Logo size={84} />
            <h1>Lunafold</h1>
            <p class="muted">Your sessions and files, from your laptop and the cloud.</p>
          </div>
          {offline ? (
            <div class="banner error" role="alert">
              The router could not be reached.
              <div class="actions">
                <button class="btn small" onClick={() => void bootAuth()}>
                  Try again
                </button>
              </div>
            </div>
          ) : null}
          {!supported ? (
            <div class="banner error" role="alert">
              This browser does not support passkeys. Use Safari on iPhone, or a current Chrome, Edge or Firefox.
            </div>
          ) : (
            <button class="btn primary block" onClick={() => void run()} disabled={busy}>
              {busy ? <Spinner label="Signing in" /> : null}
              Sign in with passkey
            </button>
          )}
          {message ? (
            <p class="muted" role="status" style={{ textAlign: "center" }}>
              {message}
            </p>
          ) : null}
          <p class="muted small-text" style={{ textAlign: "center", marginTop: "28px" }}>
            First time here? Open the setup link that <code>npx lunafold init</code> printed on your laptop.
          </p>
        </div>
      </div>
    </main>
  );
}
