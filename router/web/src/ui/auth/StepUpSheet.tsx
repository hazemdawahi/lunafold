import { useEffect, useMemo, useState } from "react";
import { describeError } from "../../api/errors.ts";
import { createSignIn, PasskeyCancelled } from "../../auth/passkeys.ts";
import { completeStepUp, stepUpState } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { noteStepUp } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { WAIT } from "../../state/words.ts";
import { useSlow } from "../hooks.ts";
import { Button, Modal, ModalActions, Spinner } from "../kit.tsx";
import { OwnerYesCard } from "../sessions/OwnerYesCard.tsx";

// The sheet that asks for the device's own unlock before a sensitive action (auth.md §4.4), or in its place the card of the
// owner's yes (§4.5). Its button names the unlock as the device does: Face ID, Touch ID, Windows Hello.

export function StepUpSheet() {
  const request = useStore(stepUpState, (s) => s.request);
  if (!request) return null;
  if (request.yes) return <OwnerYesCard {...request.yes} key={request.reason} />;
  return <StepUpBody reason={request.reason} key={request.reason} />;
}

function StepUpBody({ reason }: { reason: string }) {
  const signIn = useMemo(() => createSignIn(true), []);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const slow = useSlow(busy);
  const unlock = unlockName();

  useEffect(() => signIn.warm(), [signIn]);

  const run = async () => {
    setBusy(true);
    setMessage(null);
    try {
      const res = await signIn.run();
      noteStepUp(res.stepUpAt);
      completeStepUp(true);
    } catch (e) {
      setMessage(e instanceof PasskeyCancelled ? "Cancelled. Tap again to confirm." : describeError(e));
      signIn.warm();
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal title="Confirm it is you" description={`${reason}. This asks for ${unlock}.`} onClose={() => completeStepUp(false)} className="md:max-w-[448px]">
      {message || (busy && slow) ? (
        <p role="status" className="mb-3 type-quiet">
          {message ?? WAIT.unlock(unlock)}
        </p>
      ) : null}
      <ModalActions className="mt-1">
        <Button onClick={() => void run()} busy={busy}>
          {busy ? <Spinner label="Waiting" /> : null}
          Confirm with {unlock}
        </Button>
        <Button variant="ghost" className="text-muted-foreground" onClick={() => completeStepUp(false)}>
          Cancel
        </Button>
      </ModalActions>
    </Modal>
  );
}
