import { ASK_FIRST_AGENT_MODES, DEFAULT_REMOTE_SESSION_MODES, type SessionDetail, type SessionSummary } from "../contract.ts";
import { isApiError } from "../api/errors.ts";

// The agent's permission mode of an open session (files-api.md §10.9, D-143). The mode is the agent's (ACP
// `currentModeId`, stream.md §7.1), not the deployment mode. The page offers the modes every device takes from the web
// (modes.md §6, SEC-6, D-342: `DEFAULT_REMOTE_SESSION_MODES`), and a new session starts in `DEFAULT_SESSION_MODE`
// (D-341); a laptop with a shorter `remoteSessionModes` may still refuse one.

export interface AgentMode {
  id: string;
  label: string;
  /** What the mode does. It never says the agent will not stop to ask: anything new still asks. */
  hint: string;
}

export const AGENT_MODES: AgentMode[] = [
  { id: "default", label: "Ask before edits", hint: "Claude asks before it edits a file or runs a command." },
  { id: "acceptEdits", label: "Accept edits", hint: "Approves edits and simple file commands. Anything new still asks on your phone." },
  { id: "plan", label: "Plan only", hint: "Claude reads and plans. It asks before it changes anything." },
];

type WithModes = SessionSummary & Partial<Pick<SessionDetail, "agentModes">>;

/** The mode's name; a mode this page does not know shows as its id. */
export function modeLabel(id: string | null | undefined): string | null {
  if (!id) return null;
  return AGENT_MODES.find((m) => m.id === id)?.label ?? id;
}

/** The mode the agent runs in: the router's `agentModeId`, else what the runner last reported. */
export function currentModeId(s: WithModes | null): string | null {
  if (!s) return null;
  return s.agentModeId ?? s.agentModes?.currentModeId ?? null;
}

/** The mode the picker shows as chosen: the owner's pick that no agent runs in yet (`wantedAgentModeId`), else the agent's. */
export function shownModeId(s: WithModes | null): string | null {
  return s?.wantedAgentModeId ?? currentModeId(s);
}

/** True when the router takes `POST /v1/sessions/{id}/agent-mode` for this session now (stream.md §7.1). */
export function canSetAgentMode(s: SessionSummary | null): boolean {
  return s?.canSetAgentMode === true;
}

/** The modes to offer: the remote modes, less those the runner says the agent does not have. */
export function offeredModes(s: Partial<Pick<SessionDetail, "agentModes">> | null): AgentMode[] {
  const remote = DEFAULT_REMOTE_SESSION_MODES as readonly string[];
  const available = s?.agentModes?.availableModes?.map((m) => m.id) ?? [];
  return AGENT_MODES.filter((m) => remote.includes(m.id) && (available.length === 0 || available.includes(m.id)));
}

/**
 * A mode in which the agent does not ask before every change approves by itself. On the laptop that is a standing
 * allow, so the page asks for the passkey first, as for an allow answer there (auth.md §4.4). The router decides by the
 * device that would run the session, which can differ from `where`: a `403 step_up_required` is handled as well.
 */
export function modeNeedsStepUp(modeId: string, s: Pick<SessionSummary, "where"> | null): boolean {
  return !(ASK_FIRST_AGENT_MODES as readonly string[]).includes(modeId) && s?.where === "laptop";
}

/** What a refused change means for the person; null for any other failure. */
export function modeChangeProblem(e: unknown): string | null {
  if (isApiError(e, "invalid_request") && e.details.field === "agentModeId") {
    return e.details.reason === "not_offered" ? "Claude does not offer this mode in this session." : "This mode cannot be picked.";
  }
  if (isApiError(e, "invalid_state")) {
    switch (e.details.state) {
      case "handoff":
        return "The session is moving. Pick the mode again once it has arrived.";
      case "paused":
        return "The session is paused. Its mode can change once it runs again.";
      case "error":
        return "The session stopped with an error. Retry it, then pick the mode.";
      default:
        return "No machine can change this session's mode now. A session open in a terminal keeps the mode it has there.";
    }
  }
  return null;
}
