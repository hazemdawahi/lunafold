import { useState } from "react";
import type { AgentKind, SessionSummary } from "../../contract.ts";
import { idempotencyKey } from "../../lib/ulid.ts";
import { goesTo } from "../../state/agentInfo.ts";
import { agentHref, agentName, FIRST_AGENT } from "../../state/agents.ts";
import { agentProblem, goesOnAt, setAgent } from "../../state/agentStates.ts";
import type { Machine } from "../../state/machines.ts";
import { chosenMachine, startsFor } from "../../state/moves.ts";
import { isTurnRunning } from "../../state/sessionActions.ts";
import { isCancelled } from "../../auth/stepUp.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { ActionButton, Modal, ModalActions } from "../kit.tsx";
import { Sentence } from "../shared/Lines.tsx";
import { LINK } from "../shared/Page.tsx";
import { useUnlock } from "../shared/useUnlock.ts";
import { SignIn } from "./SignIn.tsx";

/** Those that the owner knows a conversation has gone to: he reads it once for each, in this browser. */
const TOLD_KEY = "lunafold.toldMakers";

function told(): string[] {
  try {
    const kept: unknown = JSON.parse(localStorage.getItem(TOLD_KEY) ?? "[]");
    return Array.isArray(kept) ? kept.filter((x): x is string => typeof x === "string") : [];
  } catch {
    return [];
  }
}

function noteTold(receiver: string): void {
  try {
    localStorage.setItem(TOLD_KEY, JSON.stringify([...new Set([...told(), receiver])]));
  } catch {
    // private mode
  }
}

/**
 * Another agent goes on with this conversation: what it gets, whose it is, and when. What it lacks on the session's machine
 * stands here too, and once that is there the buttons are. A server that is off starts for it, with the owner's unlock.
 */
export function ChangeAgentSheet({ s, agent, machines, onClose }: { s: SessionSummary; agent: AgentKind; machines: readonly Machine[]; onClose: () => void }) {
  // One choice has one key, so a tap that is sent again changes the agent once.
  const [key] = useState(idempotencyKey);
  const [problem, setProblem] = useState<string | null>(null);
  const name = agentName(agent);
  const receiver = goesTo(agent);
  const [news] = useState(() => !told().includes(receiver));
  const m = chosenMachine(s, machines);
  const { can, line, lacks } = goesOnAt(agent, m);
  const starts = m !== null && startsFor(m);
  const { confirm } = useUnlock(`Start ${escapeRemote(m?.name ?? "")}`, can && starts);
  const running = isTurnRunning(s);
  const go = (when: "turn_end" | "now") => async () => {
    setProblem(null);
    try {
      await setAgent(s, agent, when, key, m, confirm);
    } catch (e) {
      return setProblem(isCancelled(e) ? null : agentProblem(e, agent, m));
    }
    noteTold(receiver);
    onClose();
  };
  return (
    <Modal title={`Go on with ${escapeRemote(name)}`} description="It gets this conversation as text, and your files are the same." slot="change-agent" onClose={onClose}>
      {news ? (
        <p data-slot="goes-to" className="type-read text-pretty">
          The conversation goes to{" "}
          <b className="font-semibold">
            <RemoteText text={receiver} />
          </b>
          .
        </p>
      ) : null}
      {m && line ? (
        <div data-slot={can ? "agent-first" : "agent-lacks"} className="mt-3 flex flex-col gap-3">
          <p role="status" className="type-read">
            <Sentence text={line} />{" "}
            {lacks !== null && lacks !== "sign_in" && agent !== FIRST_AGENT ? (
              <a href={agentHref(agent)} className={LINK}>
                See more
              </a>
            ) : null}
          </p>
          {lacks === "sign_in" ? <SignIn kind={agent} m={m} machines={machines} /> : null}
        </div>
      ) : null}
      {problem ? (
        <p role="alert" className="mt-3 type-quiet text-pretty text-destructive">
          <Sentence text={problem} />
        </p>
      ) : null}
      {can ? (
        <ModalActions>
          {running ? (
            <>
              <ActionButton variant="default" onClick={go("turn_end")}>
                When this reply ends
              </ActionButton>
              <ActionButton variant="secondary" onClick={go("now")}>
                Now
              </ActionButton>
            </>
          ) : (
            <ActionButton variant="default" onClick={go("now")}>
              {starts ? "Start and go on" : "Go on"}
            </ActionButton>
          )}
        </ModalActions>
      ) : null}
    </Modal>
  );
}
