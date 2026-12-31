import { webAuthnAvailable } from "../../auth/passkeys.ts";
import { unlockName } from "../../auth/unlock.ts";
import { app, bootAuth } from "../../state/app.ts";
import { withSessions } from "../../state/side.ts";
import { useStore } from "../../state/store.ts";
import { Button, Notice, Spinner } from "../kit.tsx";
import { AuthHeader, AuthLayout, AuthMessage, AuthNote } from "./AuthLayout.tsx";
import { HowIn } from "./HowIn.tsx";
import { useSignIn } from "./signIn.ts";

export function SignInScreen({ offline }: { offline: boolean }) {
  const rests = useStore(app, (s) => s.rests);
  const supported = webAuthnAvailable();
  const { busy, message, run } = useSignIn(supported && !offline);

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
        No passkey in this browser? <HowIn />
      </AuthNote>
      <AuthNote>Signed in on another device? Open Settings, Passkeys there, and choose Get a setup link.</AuthNote>
    </AuthLayout>
  );
}
