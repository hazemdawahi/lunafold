import { useEffect, useMemo, useState } from "react";
import { Fingerprint, ScanFace } from "lucide-react";
import { authApi } from "../../api/routes.ts";
import { createOwnerYes, unlockName } from "../../auth/passkeys.ts";
import { completeStepUp, type OwnerYesAsk } from "../../auth/stepUp.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { BYPASS, modeLabel } from "../../state/agentMode.ts";
import { app, noteOwnerYes, noteStepUp, saveStartMode } from "../../state/app.ts";
import { ActionButton, Button, Modal, ModalActions, reportError } from "../kit.tsx";
import { ModeTile } from "./modeLook.tsx";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";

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
  const unlock = unlockName();
  const UnlockMark = unlock.startsWith("Face ID") ? ScanFace : Fingerprint;
  return (
    <Modal
      label={`Use ${name}?`}
      title={
        <>
          <ModeTile mode={mode} className="mx-auto mt-2 mb-4 size-14 rounded-2xl [&>svg]:size-6" />
          Use {name}?
        </>
      }
      description={
        <span className="text-[15px] leading-6 text-foreground">
          {bypass ? "Claude can run any command your account can run, without asking you, on every machine you use." : "A second model checks each action before it runs, and Claude can still ask you."}
        </span>
      }
      onClose={() => completeStepUp(false)}
      className="md:max-w-md [&>[data-slot=modal-header]]:px-10 [&>[data-slot=modal-header]]:text-center [&>[data-slot=modal-header]]:text-balance"
    >
      <div
        data-slot="owner-yes-note"
        className={cn(
          "flex items-start gap-3 rounded-2xl border px-3.5 py-3 text-sm leading-relaxed",
          bypass ? "border-amber-600/30 bg-amber-500/10 dark:border-brand-gold/30 dark:bg-brand-gold/10" : "border-brand-violet/30 bg-brand-violet/[0.07] dark:border-brand-lilac/30 dark:bg-brand-violet/[0.14]",
        )}
      >
        <UnlockMark aria-hidden="true" className={cn("mt-0.5 size-[18px] shrink-0", bypass ? "text-amber-700 dark:text-brand-gold" : "text-brand-violet-deep dark:text-brand-lilac")} />
        <p>
          {other === null ? (
            `Confirm once with ${unlock}.`
          ) : (
            <>
              Confirm once with “<RemoteText text={other} />”, which you signed in with first. Do it there, or scan the code that shows here.
            </>
          )}{" "}
          After that, Auto mode and Bypass permissions are one tap on every machine.
          {other === null ? null : (
            <span className="mt-2 block text-[13px] leading-5 text-muted-foreground">
              No longer have it? Run <code>npx lunafold init --recover</code> on your computer. It signs out every machine and browser.
            </span>
          )}
        </p>
      </div>
      {newSessions ? (
        <label className="mt-4 flex cursor-pointer items-center gap-4 px-0.5">
          <span className="min-w-0 flex-1">
            <span className="block leading-5 font-medium">Also for new sessions</span>
            <span className="mt-0.5 block text-[13px] leading-5 text-pretty text-muted-foreground">New sessions start in {name}, on every machine.</span>
          </span>
          <Switch checked={also} onCheckedChange={setAlso} aria-label="Also for new sessions" />
        </label>
      ) : null}
      <ModalActions className="mt-5 md:flex-col md:*:flex-none">
        <ActionButton variant="default" onClick={giveYes}>
          Use {name}
        </ActionButton>
        <Button variant="ghost" onClick={() => completeStepUp(false)}>
          Not now
        </Button>
      </ModalActions>
    </Modal>
  );
}
