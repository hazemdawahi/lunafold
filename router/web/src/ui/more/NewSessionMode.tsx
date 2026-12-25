import { useState } from "react";
import { D } from "../../contract.ts";
import { authApi } from "../../api/routes.ts";
import { withOwnerYes, withStepUp } from "../../auth/stepUp.ts";
import { AGENT_MODES, modeLabel, startMode } from "../../state/agentMode.ts";
import { agentName, FIRST_AGENT, ownedAgents } from "../../state/agents.ts";
import { app, refreshStatus, saveStartMode, toast } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { focusIsLost, useFocusKept } from "../focus.ts";
import { ActionButton, reportError } from "../kit.tsx";
import { ModeRows } from "../sessions/modeLook.tsx";
import { Bar, BarField } from "../shared/Bar.tsx";
import { QUIET_TEXT } from "../shared/Rack.tsx";
import { cn } from "@/lib/utils";

/**
 * The permission mode new sessions start in, saved at once and alone; one that approves by itself asks for the step-up
 * that a computer asks for it, unless the owner's yes stands (D-377). While his yes to Auto mode and Bypass permissions
 * stands, one tap takes it back on every machine (auth.md §4.5, D-373). A machine that refused it is named: there it is
 * not on.
 */
export function NewSessionMode() {
  // The page's copy of last time has no settings of the hub's in it (state/remember.ts).
  const settings = useStore(app, (s) => (s.stale ? undefined : s.status?.settings));
  const yes = useStore(app, (s) => s.status?.ownerYes);
  const devices = useStore(app, (s) => s.status?.devices);
  // Another agent has modes of its own.
  const others = useStore(app, (s) => (ownedAgents(s.status)?.length ?? 1) > 1);
  const refused = (yes?.refusedBy ?? []).flatMap((id) => devices?.find((d) => d.deviceId === id)?.name ?? []);
  const [picked, setPicked] = useState<string | null>(null);
  // "Turn off" goes with the yes: the keyboard goes on at the mode.
  const modeButton = (el: HTMLElement) => el.querySelector("button");
  const part = useFocusKept<HTMLDivElement>(modeButton);
  const mode = picked ?? startMode(settings);
  const pick = async (next: string) => {
    if (next === mode) return;
    setPicked(next);
    const save = () => withStepUp(() => saveStartMode(next), { reason: "Start new sessions in this mode", maxAgeMs: D.stepUpApproveMaxAgeMs, precheck: false });
    try {
      await withOwnerYes(next, save, false);
    } catch (e) {
      reportError(e);
    } finally {
      setPicked(null);
    }
  };
  const turnOff = async () => {
    await authApi.endOwnerYes();
    // The router's answer has the default too, which goes back to Ask me when it was one of the two.
    await refreshStatus();
    // Safari gives a pressed button no focus, so none was kept: a screen reader goes on at the mode there too.
    if (part.current && focusIsLost()) modeButton(part.current)?.focus({ preventScroll: true });
    toast("Auto mode and Bypass permissions are off. Sessions in them ask you again.", "success");
  };
  return (
    <div ref={part} role="group" aria-label="Permission mode" className="mt-2 flex flex-col gap-3">
      <Bar label="The permission mode new sessions start in" slot="new-session-mode">
        <BarField label="Permissions" title="Permission mode" value={modeLabel(mode)} waiting={!settings} slot="start-mode">
          <ModeRows current={mode} onPick={(next) => void pick(next)} />
        </BarField>
      </Bar>
      <p className={QUIET_TEXT}>{AGENT_MODES.find((m) => m.id === mode)?.hint} {others ? `New sessions with ${agentName(FIRST_AGENT)} start` : "Every new session starts"} in this mode.</p>
      {yes ? (
        <div data-slot="owner-yes" className="flex flex-wrap items-center justify-between gap-x-5 gap-y-2.5">
          <p className={cn(QUIET_TEXT, "min-w-0 flex-1 basis-56 text-pretty")}>
            Auto mode and Bypass permissions are on {refused.length === 0 ? "for all your machines " : ""}since {new Date(yes.at).toLocaleDateString(undefined, { dateStyle: "long" })}
            {refused.length === 0 ? null : (
              <>
                , but not on <RemoteText text={refused.join(", ")} />, which refused them. The session there says why
              </>
            )}
            .
          </p>
          <ActionButton variant="outline" onClick={turnOff}>
            Turn off
          </ActionButton>
        </div>
      ) : null}
    </div>
  );
}
