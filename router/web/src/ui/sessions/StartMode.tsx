import { useEffect, useState } from "react";
import { D, type AgentKind } from "../../contract.ts";
import { withOwnerYes, withStepUp } from "../../auth/stepUp.ts";
import { modeLabel, modeNeedsStepUp, startMode, startModes, yesStands, type AgentMode } from "../../state/agentMode.ts";
import { FIRST_AGENT } from "../../state/agents.ts";
import { app } from "../../state/app.ts";
import type { Machine } from "../../state/machines.ts";
import { startsFor } from "../../state/moves.ts";
import type { StartWith } from "../../state/start.ts";
import type { StartDraft } from "../../state/startDraft.ts";
import { useStore } from "../../state/store.ts";
import { BarField } from "../shared/Bar.tsx";
import { ModeRows } from "./modeLook.tsx";
import { MODE } from "./NewSessionWaiting.tsx";

// The permission mode a new session starts in: the one place New session has it. It is under the text, quieter than
// what the session runs with. Which modes there are, where the first one comes from and what a mode asks of the owner
// before it starts are all in this file, and New session knows nothing of them.

/** What New session holds of the modes: `mode` is null for an agent that has none. */
export interface StartModeState {
  mode: string | null;
  modes: readonly AgentMode[];
  /** The one a new session of this agent has by itself. */
  startsIn: string | null;
  pick: (mode: string) => void;
  /** For the draft. */
  kept: Pick<StartDraft, "mode" | "otherModes">;
}

/**
 * The mode of a form: `was` is the one it had before, when it comes back, else the owner's default, the same in every
 * browser (D-377). The default is read once, as soon as the hub has said it: an open form does not change under him, and
 * what he picks here is for this one session. Another agent has modes of its own, and a pick for each agent.
 */
export function useStartMode({ agent, machine }: Pick<StartWith, "agent" | "machine">, was: StartDraft | null): StartModeState {
  // The page's copy of last time has no default in it (state/remember.ts).
  const settings = useStore(app, (s) => (s.stale ? undefined : s.status?.settings));
  const [chosen, setChosen] = useState<string | null>(() => was?.mode ?? (settings ? startMode(settings) : null));
  const [others, setOthers] = useState<Readonly<Record<AgentKind, string>>>(was?.otherModes ?? {});
  useEffect(() => {
    if (chosen === null && settings) setChosen(startMode(settings));
  }, [chosen, settings]);
  const first = chosen ?? startMode(null);
  const kept = { mode: first, otherModes: others };
  const modes = startModes(agent, machine);
  if (agent === FIRST_AGENT) return { mode: first, modes, startsIn: startMode(settings), pick: setChosen, kept };
  const has = (id: string | undefined) => modes.find((m) => m.id === id)?.id;
  const startsIn = has(settings?.newSessionModes?.[agent]) ?? modes[0]?.id ?? null;
  return { mode: has(others[agent]) ?? startsIn, modes, startsIn, pick: (id) => setOthers((o) => ({ ...o, [agent]: id })), kept };
}

/**
 * Goes around the start of a session in a mode: what that needs of the owner first. Auto mode and Bypass permissions need
 * his yes, once and for all (auth.md §4.5). Without that yes, a mode that approves by itself needs his unlock where a
 * computer runs the session (files-api.md §10.3, D-378), and so does a prompt that changes plugins or Claude's settings
 * on any machine (§10.6): the hub asks for that one, and for what a mode of another agent needs. A server that is off
 * starts first, which needs a fresh unlock: `confirm` is that, right after the tap.
 */
export function startIn<T>(agent: AgentKind, mode: string | null, on: Machine | null, confirm: () => Promise<void>, start: () => Promise<T>): Promise<T> {
  const off = on !== null && startsFor(on);
  const first = agent === FIRST_AGENT && mode !== null;
  const send = () =>
    withStepUp(start, {
      reason: "Start this session",
      ...(off ? { confirm } : { maxAgeMs: D.stepUpApproveMaxAgeMs }),
      precheck: off || (first && modeNeedsStepUp(mode, { where: on?.kind === "computer" ? "laptop" : "cloud" }, yesStands(app.get().status))),
    });
  return first ? withOwnerYes(mode, send) : send();
}

/** Nothing for an agent without modes. */
export function StartMode({ of: { mode, modes, startsIn, pick } }: { of: StartModeState }) {
  if (mode === null) return null;
  return (
    <BarField label="Permissions" title="Permission mode" value={modeLabel(mode, modes)} slot="start-mode" className={MODE}>
      {modes.length > 1 ? <ModeRows modes={modes} current={mode} startsIn={startsIn ?? undefined} onPick={pick} /> : null}
    </BarField>
  );
}
