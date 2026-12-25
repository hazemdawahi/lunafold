import { List, Pencil, Shield, ShieldCheck, Zap, type LucideIcon } from "lucide-react";
import { AGENT_MODES, BYPASS, modeLabel, type AgentMode } from "../../state/agentMode.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { PickRow } from "../shared/PickRow.tsx";

// How the permission modes look, wherever one is shown or picked: a mark for each, and gold for Bypass permissions, in
// which nothing asks. The prompt box, New session and Settings have them from here.

const MARKS = new Map<string | null, LucideIcon>([
  ["acceptEdits", Pencil],
  ["plan", List],
  ["auto", ShieldCheck],
  [BYPASS, Zap],
]);

/** The mode's mark; a mode this page does not know has the shield of the mode that asks. */
export function ModeMark({ mode, className }: { mode: string | null; className?: string }) {
  const Mark = MARKS.get(mode) ?? Shield;
  return <Mark aria-hidden="true" strokeWidth={1.8} className={className} />;
}

/** The mark and the name in the prompt box. `said` is for a screen reader, where the place does not say it. */
export function ModeWords({ mode, said, children = modeLabel(mode) }: { mode: string | null; said?: string; children?: string | null }) {
  return (
    <span className="mode-words">
      <ModeMark mode={mode} />
      {said ? <span className="sr-only">{said}</span> : null}
      <span>{children ? <RemoteText text={children} /> : null}</span>
    </span>
  );
}

/** The rows of a list of modes: what each one does, and the one that new sessions start in. */
export function ModeRows({ modes = AGENT_MODES, current, startsIn, onPick }: { modes?: readonly AgentMode[]; current: string | null; startsIn?: string; onPick: (mode: string) => void }) {
  return modes.map((m) => (
    <PickRow
      key={m.id}
      slot="mode-option"
      mark={<ModeMark mode={m.id} className={m.id === BYPASS ? "size-[22px] shrink-0 text-(--gold-line)" : "size-[22px] shrink-0 opacity-75"} />}
      title={<RemoteText text={m.label} />}
      note={m.id === startsIn ? "Default" : undefined}
      line={m.hint ? <RemoteText text={m.hint} /> : null}
      current={m.id === current}
      onPick={() => onPick(m.id)}
    />
  ));
}
