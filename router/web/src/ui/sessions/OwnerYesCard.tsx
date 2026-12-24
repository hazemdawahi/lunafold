import { useEffect, useMemo, useState } from "react";
import { authApi } from "../../api/routes.ts";
import { createOwnerYes } from "../../auth/passkeys.ts";
import { completeStepUp, type OwnerYesAsk } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { BYPASS, modeLabel } from "../../state/agentMode.ts";
import { app, noteOwnerYes, noteStepUp, saveStartMode } from "../../state/app.ts";
import { ActionButton, Button, Checkbox, Modal, ModalActions, reportError } from "../kit.tsx";
import { QUIET_TEXT } from "../shared/Rack.tsx";
import { ModeMark } from "./modeLook.tsx";

/**
 * The one card before Auto mode and Bypass permissions (auth.md §4.5, D-370): what the mode does, and the owner's yes to
 * both on every machine, which he gives once. The button opens his device's unlock itself, with no sheet between.
 */
export function OwnerYesCard({ mode, newSessions }: OwnerYesAsk) {
  const passkey = useMemo(() => createOwnerYes(), []);
  // The router asks the oldest passkey, which the most machines know. When this browser signed in with another one, the
  // card says which phone or computer it needs.
  const [other, setOther] = useState<string | null>(null);
  const [also, setAlso] = useState(false);

  useEffect(() => {
    // Safari runs a passkey only close to the tap, so what it signs is there before it.
    const look = async () => {
      const asked = (await passkey.warm())?.statement.passkeyId;
      if (!asked || asked === app.get().me?.passkeyId) return;
      setOther((await authApi.passkeys()).passkeys.find((p) => p.passkeyId === asked)?.name ?? null);
    };
    look().catch(() => undefined);
  }, [passkey]);

  const giveYes = async () => {
    try {
      const { stepUpAt, statement } = await passkey.run();
      noteStepUp(stepUpAt);
      noteOwnerYes(statement);
    } catch (e) {
      void passkey.warm();
      throw e;
    }
    if (also) saveStartMode(mode).catch(reportError);
    completeStepUp(true);
  };

  const name = modeLabel(mode);
  const bypass = mode === BYPASS;
  return (
    <Modal
      label={`Use ${name}?`}
      title={
        <span className="flex items-center gap-2.5">
          <ModeMark mode={mode} className={bypass ? "size-6 shrink-0 text-(--gold-line)" : "size-6 shrink-0 text-brand-text"} />
          Use {name}?
        </span>
      }
      description={
        <span className="block pt-1 type-read text-pretty text-foreground">
          {bypass ? "Claude can run any command your account can run, without asking you, on every machine you use." : "A second model checks each action before it runs, and Claude can still ask you."}
        </span>
      }
      onClose={() => completeStepUp(false)}
      className="md:max-w-[448px]"
    >
      <div data-slot="owner-yes-note" className="type-read text-pretty">
        <p>
          {other === null ? (
            `Confirm once with ${unlockName()}.`
          ) : (
            <>
              Confirm once with “<RemoteText text={other} />”, which you signed in with first. Do it there, or scan the code that shows here.
            </>
          )}{" "}
          After that, Auto mode and Bypass permissions are one tap on every machine.
        </p>
        {other === null ? null : (
          <p className={`mt-2 ${QUIET_TEXT}`}>
            No longer have it? Run <code>npx lunafold init --recover</code> on your computer. It signs out every machine and browser.
          </p>
        )}
      </div>
      {newSessions ? (
        <Checkbox className="mt-4" checked={also} onChange={(e) => setAlso(e.currentTarget.checked)}>
          <span className="block font-medium">Also for new sessions</span>
          <span className={QUIET_TEXT}>New sessions start in {name}, on every machine.</span>
        </Checkbox>
      ) : null}
      <ModalActions>
        <ActionButton variant="default" onClick={giveYes}>
          Use {name}
        </ActionButton>
        <Button variant="ghost" className="text-muted-foreground" onClick={() => completeStepUp(false)}>
          Not now
        </Button>
      </ModalActions>
    </Modal>
  );
}
