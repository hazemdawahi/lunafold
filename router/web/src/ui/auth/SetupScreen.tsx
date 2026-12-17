import { useEffect, useMemo, useState } from "preact/hooks";
import { describeError, isApiError } from "../../api/errors.ts";
import type { SetupLink } from "../../auth/links.ts";
import { createRegistration, fetchMe, guessPasskeyName, PasskeyCancelled, webAuthnAvailable } from "../../auth/passkeys.ts";
import { signedIn } from "../../state/app.ts";
import { Logo, Spinner } from "../kit.tsx";

// Passkey registration from the setup link (auth.md §2, §3).

export function SetupScreen({ link }: { link: SetupLink }) {
  const registration = useMemo(() => (link.code ? createRegistration(link.code) : null), [link.code]);
  const [name, setName] = useState(() => guessPasskeyName());
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const [done, setDone] = useState(false);
  const supported = webAuthnAvailable();

  useEffect(() => {
    if (supported) registration?.warm();
  }, [registration, supported]);

  const run = async () => {
    if (!registration) return;
    setBusy(true);
    setMessage(null);
    try {
      await registration.run(name.trim());
      setDone(true);
      signedIn(await fetchMe());
      location.replace("/#/");
    } catch (e) {
      if (e instanceof PasskeyCancelled) setMessage("Passkey creation was cancelled. Tap the button to try again.");
      else if (isApiError(e, "code_invalid"))
        setMessage("This setup link has expired or was already used. For a new one, run `npx lunafold init` on your laptop, or use Get a setup link under Passkeys on a signed-in device.");
      else if (isApiError(e, "rate_limited")) setMessage("Too many failed attempts. Wait a few minutes and try again.");
      else setMessage(describeError(e));
      registration.warm();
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
            <h1>Set up Lunafold</h1>
            <p class="muted">Create a passkey on this device. You will use it to sign in; no password is involved.</p>
          </div>
          {!link.code ? (
            <div class="banner error" role="alert">
              {link.malformed ? "This setup link is damaged." : "This setup link has no code."} Run <code>npx lunafold init</code> on your laptop, or
              use Get a setup link under Passkeys on a signed-in device, and open the new link.
            </div>
          ) : !supported ? (
            <div class="banner error" role="alert">
              This browser does not support passkeys.
            </div>
          ) : (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void run();
              }}
            >
              <label class="field">
                <span>Passkey name</span>
                <input value={name} maxLength={64} required onInput={(e) => setName(e.currentTarget.value)} autoComplete="off" />
                <div class="hint">Shown in your passkey list, for example “iPhone”.</div>
              </label>
              <button class="btn primary block" type="submit" disabled={busy || done || !name.trim()}>
                {busy ? <Spinner label="Creating passkey" /> : null}
                Create passkey
              </button>
            </form>
          )}
          {message ? (
            <p class="muted" role="status" style={{ textAlign: "center" }}>
              {message}
            </p>
          ) : null}
          <p class="muted small-text" style={{ textAlign: "center", marginTop: "24px" }}>
            After this, your laptop asks whether the new passkey is yours. Add the page to your Home Screen from the Share menu to install it.
          </p>
        </div>
      </div>
    </main>
  );
}
