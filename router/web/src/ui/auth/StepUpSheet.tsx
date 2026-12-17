import { useEffect, useMemo, useState } from "preact/hooks";
import { describeError } from "../../api/errors.ts";
import { createSignIn, PasskeyCancelled } from "../../auth/passkeys.ts";
import { completeStepUp, stepUpState } from "../../auth/stepUp.ts";
import { noteStepUp } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { Sheet, Spinner } from "../kit.tsx";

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
    <Sheet title="Confirm it is you" onClose={() => completeStepUp(false)}>
      <p class="muted" style={{ marginTop: 0 }}>
        {reason}. This needs your passkey.
      </p>
      {message ? (
        <p role="status" class="small-text">
          {message}
        </p>
      ) : null}
      <div class="actions">
        <button class="btn primary block" onClick={() => void run()} disabled={busy}>
          {busy ? <Spinner label="Waiting for passkey" /> : null}
          Confirm with passkey
        </button>
        <button class="btn block" onClick={() => completeStepUp(false)}>
          Cancel
        </button>
      </div>
    </Sheet>
  );
}
