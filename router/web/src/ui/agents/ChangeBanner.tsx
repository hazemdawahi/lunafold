import type { SessionSummary } from "../../contract.ts";
import { askAgent } from "../../state/sessionActions.ts";
import { cancelChange, changeWords } from "../../state/agentStates.ts";
import type { Machine } from "../../state/machines.ts";
import { chosenMachine } from "../../state/moves.ts";
import { ActionButton } from "../kit.tsx";
import { Sentence } from "../shared/Lines.tsx";

/**
 * Another agent is about to go on, or could not: said in the prompt box, as the agent of the session is still there until
 * the other one has answered (handoff.md §13).
 */
export function ChangeBanner({ s, machines, look }: { s: SessionSummary; machines: readonly Machine[]; look: string }) {
  const words = changeWords(s, chosenMachine(s, machines));
  if (!words || !s.agentChange) return null;
  const { agent } = s.agentChange;
  return (
    <div data-slot="agent-change" data-tone={words.failed ? "red" : "quiet"} role={words.failed ? "alert" : "status"} className="box-banner">
      <p className="min-w-0 flex-[1_1_14rem] [overflow-wrap:anywhere]">
        <Sentence text={words.line} className="font-semibold text-foreground" />
      </p>
      {words.failed ? (
        <ActionButton className={look} onClick={() => askAgent(s.sessionId, agent)}>
          Try again
        </ActionButton>
      ) : (
        <ActionButton className={look} onClick={() => cancelChange(s.sessionId)}>
          Cancel
        </ActionButton>
      )}
    </div>
  );
}
