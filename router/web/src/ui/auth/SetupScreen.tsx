import { useEffect, useMemo, useState } from "react";
import { describeError, isApiError } from "../../api/errors.ts";
import type { SetupLink } from "../../auth/links.ts";
import { createRegistration, fetchMe, guessPasskeyName, PasskeyCancelled, webAuthnAvailable } from "../../auth/passkeys.ts";
import { signedIn } from "../../state/app.ts";
import { Button, Field, Input, Notice, Spinner } from "../kit.tsx";
import { AuthHeader, AuthLayout, AuthMessage, AuthNote, Wordmark } from "./AuthLayout.tsx";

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
    // The button is not disabled while it is busy (it keeps the focus), so Enter in the field must not start twice.
    if (!registration || busy) return;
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
    <AuthLayout>
      <AuthHeader
        title={
          <>
            Set up <Wordmark />
          </>
        }
      >
        Create a passkey on this device. You will use it to sign in; no password is involved.
      </AuthHeader>
      {!link.code ? (
        <Notice tone="error" role="alert" className="[&_code]:font-mono [&_code]:text-[13px] [&_code]:whitespace-nowrap">
          {link.malformed ? "This setup link is damaged." : "This setup link has no code."} Run <code>npx lunafold init</code> on your laptop, or use Get a
          setup link under Passkeys on a signed-in device, and open the new link.
        </Notice>
      ) : !supported ? (
        <Notice tone="error" role="alert">
          This browser does not support passkeys.
        </Notice>
      ) : (
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            void run();
          }}
        >
          <Field label="Passkey name" hint="Shown in your passkey list, for example “iPhone”.">
            <Input value={name} maxLength={64} required onChange={(e) => setName(e.currentTarget.value)} autoComplete="off" />
          </Field>
          <Button type="submit" block className="min-h-12 text-base shadow-[0_10px_28px_-12px_rgb(107_75_216/0.75)] sm:min-h-11 sm:text-[15px]" busy={busy} disabled={done || !name.trim()}>
            {busy ? <Spinner label="Creating passkey" /> : null}
            Create passkey
          </Button>
        </form>
      )}
      {message ? <AuthMessage>{message}</AuthMessage> : null}
      <AuthNote>After this, your laptop asks whether the new passkey is yours. Add the page to your Home Screen from the Share menu to install it.</AuthNote>
    </AuthLayout>
  );
}
