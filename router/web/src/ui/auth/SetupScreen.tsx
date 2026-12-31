import { useEffect, useMemo, useState } from "react";
import { describeError, isApiError } from "../../api/errors.ts";
import type { SetupLink } from "../../auth/links.ts";
import { createRegistration, fetchMe, guessPasskeyName, PasskeyCancelled, webAuthnAvailable } from "../../auth/passkeys.ts";
import { unlockName } from "../../auth/unlock.ts";
import { signedIn } from "../../state/app.ts";
import { withSessions } from "../../state/side.ts";
import { noteFirstPasskey } from "../../state/firstSession.ts";
import { Button, Notice, Spinner } from "../kit.tsx";
import { AuthHeader, AuthLayout, AuthMessage, AuthNote } from "./AuthLayout.tsx";
import { HowIn } from "./HowIn.tsx";
import { useSignIn } from "./signIn.ts";

// Passkey registration from the setup link (auth.md §2, §3): one button, and then the first screen. The passkey gets the
// device's name; Passkeys renames it. A computer with Lunafold opens this page in its browser, so the words are about that
// computer first; a phone can open the link of Passkeys. A hub that has a passkey already may only need the sign-in with it.

const onPhone = () => /iPhone|iPad|Android/.test(navigator.userAgent) || (/Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1);

/** With sessions of our own the first day waits for the first of them (home/HomeScreen.tsx), which opens by itself. */
const waitForFirstSession = () => Promise.all([noteFirstPasskey(), import("../shell/parts/ours.ts").then((m) => m.FirstDay.preload())]);

/** The hub does not say whether a code ran out or was used, by the owner or by somebody who was faster (auth.md §3). */
function CodeGone() {
  return (
    <Notice role="alert" className={NOTICE}>
      <p className="font-semibold">This code was used already, or it ran out.</p>
      <p className="mt-1.5">
        <HowIn />
      </p>
      <p className="mt-1.5">Was that not you? Sign in, open Settings, Passkeys, and delete the one that you do not know.</p>
    </Notice>
  );
}

const NOTICE = "relative z-[1] bg-(--panel) [&_code]:font-mono [&_code]:text-[0.92em] [&_code]:whitespace-nowrap";

export function SetupScreen({ link }: { link: SetupLink }) {
  const registration = useMemo(() => (link.code ? createRegistration(link.code) : null), [link.code]);
  const [step, setStep] = useState<"ready" | "busy" | "made" | "gone">("ready");
  const [message, setMessage] = useState<string | null>(null);
  const supported = webAuthnAvailable();
  const works = link.code !== null && supported && step !== "gone";
  const mayHaveOne = works && link.hasPasskey === true;
  const signIn = useSignIn(mayHaveOne);

  useEffect(() => {
    if (supported) registration?.warm();
  }, [registration, supported]);

  const run = async () => {
    // The button is not disabled while it is busy (it keeps the focus), so a second tap must not start twice.
    if (!registration || step !== "ready") return;
    setStep("busy");
    setMessage(null);
    try {
      await registration.run(guessPasskeyName());
    } catch (e) {
      if (isApiError(e, "code_invalid")) return setStep("gone");
      setStep("ready");
      if (e instanceof PasskeyCancelled) setMessage("Cancelled. Tap the button to try again.");
      else if (isApiError(e, "rate_limited")) setMessage("Too many failed attempts. Wait a few minutes and try again.");
      else setMessage(describeError(e));
      // Each try with a used code counts at the hub (auth.md §3): the page makes none by itself once the code may be used.
      if (!registration.unheard) registration.warm();
      return;
    }
    setStep("made");
    try {
      const [me] = await Promise.all([fetchMe(), withSessions() ? waitForFirstSession() : null]);
      signedIn(me);
    } catch {
      // The passkey is there and the code is used: the first screen asks the hub again.
    }
    location.replace("/#/");
  };

  const here = withSessions() || onPhone() ? "device" : "computer";
  return (
    <AuthLayout>
      {link.hasPasskey ? (
        <AuthHeader title="Lunafold" page="Sign in">
          {works ? "Sign in with your passkey, or make one for this browser." : null}
        </AuthHeader>
      ) : (
        <AuthHeader title="Set up Lunafold">{works ? `Create a passkey on this ${here}. You sign in with it: there is no password.` : null}</AuthHeader>
      )}
      {mayHaveOne ? (
        <Button
          className="relative z-[1] w-full max-w-[20rem]"
          onClick={() => {
            setMessage(null);
            void signIn.run();
          }}
          busy={signIn.busy}
        >
          {signIn.busy ? <Spinner label="Signing in" /> : null}
          Sign in with {unlockName()}
        </Button>
      ) : null}
      {!link.code ? (
        <Notice role="alert" className={NOTICE}>
          {link.malformed ? "This setup link is damaged." : "This setup link has no code."} Scan the code again, or open the whole link. No code any more? <HowIn />
        </Notice>
      ) : !supported ? (
        <Notice role="alert" className={NOTICE}>
          This browser does not support passkeys. {here === "computer" ? "Use a current Chrome, Edge, Firefox or Safari." : "Use Safari on iPhone, or a current Chrome, Edge or Firefox."}
        </Notice>
      ) : step === "gone" ? (
        registration?.unheard ? (
          <Notice role="alert" className={NOTICE}>
            <p>Your passkey may be there already. Sign in with it.</p>
            <p className="mt-1.5">
              Does that not work? Somebody else may have used the code. <HowIn />
            </p>
          </Notice>
        ) : (
          <CodeGone />
        )
      ) : (
        <Button variant={mayHaveOne ? "outline" : "default"} className="relative z-[1] w-full max-w-[20rem]" onClick={() => void run()} busy={step !== "ready"}>
          {step === "ready" ? null : <Spinner label="Creating your passkey" />}
          {mayHaveOne ? "Make a passkey for this browser" : `Use ${unlockName()}`}
        </Button>
      )}
      {/* The passkey can be on this device: only the hub's answer got lost, or the page was loaded again after it. */}
      {supported && (!link.code || step === "gone") ? (
        <Button variant="outline" className="relative z-[1] w-full max-w-[20rem]" onClick={() => location.replace("/#/")}>
          Sign in on this device
        </Button>
      ) : null}
      {(message ?? signIn.message) ? <AuthMessage>{message ?? signIn.message}</AuthMessage> : null}
      {works && here === "computer" ? <AuthNote>A security key or your phone works too: your browser asks which.</AuthNote> : null}
    </AuthLayout>
  );
}
