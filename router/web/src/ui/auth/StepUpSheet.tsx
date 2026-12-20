import { useEffect, useMemo, useState } from "react";
import { KeyRound } from "lucide-react";
import { describeError } from "../../api/errors.ts";
import { createSignIn, PasskeyCancelled } from "../../auth/passkeys.ts";
import { completeStepUp, stepUpState } from "../../auth/stepUp.ts";
import { noteStepUp } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { Button, Modal, ModalActions, Spinner } from "../kit.tsx";

// The passkey confirmation sheet for step-up actions (auth.md §4.4).

export function StepUpSheet() {
  const request = useStore(stepUpState, (s) => s.request);
  if (!request) return null;
  return <StepUpBody reason={request.reason} key={request.reason} />;
}

function StepUpBody({ reason }: { reason: string }) {
  const signIn = useMemo(() => createSignIn(true), []);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);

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
    <Modal title="Confirm it is you" description={`${reason}. This needs your passkey.`} onClose={() => completeStepUp(false)} className="md:max-w-md">
      {message ? (
        <p role="status" className="mb-3 text-sm leading-5">
          {message}
        </p>
      ) : null}
      <ModalActions className="mt-1">
        <Button onClick={() => void run()} busy={busy}>
          {busy ? <Spinner label="Waiting for passkey" /> : <KeyRound aria-hidden="true" className="size-[18px]" />}
          Confirm with passkey
        </Button>
        <Button variant="outline" onClick={() => completeStepUp(false)}>
          Cancel
        </Button>
      </ModalActions>
    </Modal>
  );
}
