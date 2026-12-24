import { useEffect, useState } from "react";
import { D } from "../../contract.ts";
import { withOwnerYes, withStepUp } from "../../auth/stepUp.ts";
import { modeLabel, modeNeedsStepUp, startMode, yesStands } from "../../state/agentMode.ts";
import { app } from "../../state/app.ts";
import type { Machine } from "../../state/machines.ts";
import { startsFor } from "../../state/moves.ts";
import { useStore } from "../../state/store.ts";
import { BarField } from "../shared/Bar.tsx";
import { ModeRows } from "./modeLook.tsx";
import { MODE } from "./NewSessionWaiting.tsx";

// The permission mode a new session starts in: the one place New session has it. It is under the text, quieter than
// what the session runs with. Which modes there are, where the first one comes from and what a mode asks of the owner
// before it starts are all in this file, and New session knows nothing of them.

/**
 * The mode of a form: `was` is the one it had before, when it comes back, else the owner's default, the same in every
 * browser (D-377). The default is read once, as soon as the hub has said it: an open form does not change under him, and
 * what he picks here is for this one session.
 */
export function useStartMode(was?: string): [mode: string, pick: (mode: string) => void] {
  // The page's copy of last time has no default in it (state/remember.ts).
  const settings = useStore(app, (s) => (s.stale ? undefined : s.status?.settings));
  const [chosen, setChosen] = useState<string | null>(() => was ?? (settings ? startMode(settings) : null));
  useEffect(() => {
    if (chosen === null && settings) setChosen(startMode(settings));
  }, [chosen, settings]);
  return [chosen ?? startMode(null), setChosen];
}

/**
 * Goes around the start of a session in a mode: what that needs of the owner first. Auto mode and Bypass permissions need
 * his yes, once and for all (auth.md §4.5). Without that yes, a mode that approves by itself needs his unlock where a
 * computer runs the session (files-api.md §10.3, D-378), and so does a prompt that changes plugins or Claude's settings
 * on any machine (§10.6): the hub asks for that one. A server that is off starts first, which needs a fresh unlock:
 * `confirm` is that, right after the tap.
 */
export function startIn<T>(mode: string, on: Machine | null, confirm: () => Promise<void>, start: () => Promise<T>): Promise<T> {
  const off = on !== null && startsFor(on);
  return withOwnerYes(mode, () =>
    withStepUp(start, {
      reason: "Start this session",
      ...(off ? { confirm } : { maxAgeMs: D.stepUpApproveMaxAgeMs }),
      precheck: off || modeNeedsStepUp(mode, { where: on?.kind === "computer" ? "laptop" : "cloud" }, yesStands(app.get().status)),
    }),
  );
}

export function StartMode({ mode, onPick }: { mode: string; onPick: (mode: string) => void }) {
  const startsIn = useStore(app, (s) => startMode(s.status?.settings));
  return (
    <BarField label="Permissions" title="Permission mode" value={modeLabel(mode)} slot="start-mode" className={MODE}>
      <ModeRows current={mode} startsIn={startsIn} onPick={onPick} />
    </BarField>
  );
}
