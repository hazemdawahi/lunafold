import { ASK_FIRST_AGENT_MODES, DEFAULT_SESSION_MODE, OWNER_YES_MODES, SESSION_MODE_NAMES, type AgentKind, type DeploymentStatus, type SessionDetail, type SessionSummary, type Settings } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { FIRST_AGENT } from "./agents.ts";

// The agent's permission mode of an open session (files-api.md §10.9, D-143). The mode is the agent's (ACP
// `currentModeId`, stream.md §7.1), not the deployment mode. The page offers the five of modes.md §6.1 (D-370). Two of
// them, Auto mode and Bypass permissions, need the owner's yes, given once for every device (auth.md §4.5). A laptop with
// a `remoteSessionModes` of its own may still refuse one.

export interface AgentMode {
  id: string;
  label: string;
  /** What the mode does. It never says the agent will not stop to ask: in every mode Claude Code asks about some actions. */
  hint: string;
}

const named = (id: string, hint: string): AgentMode => ({ id, label: SESSION_MODE_NAMES[id]!, hint });

/** Bypass permissions, in which nothing asks: the one mode the page shows in gold. */
export const BYPASS = "bypassPermissions";

export const AGENT_MODES: AgentMode[] = [
  named("default", "Claude asks before it edits a file or runs a command."),
  named("acceptEdits", "Approves edits and simple file commands. Other commands still ask you."),
  named("plan", "Claude reads and plans. It asks before it changes anything."),
  named("auto", "A second model checks each action before it runs."),
  named(BYPASS, "No permission questions: Claude edits files and runs commands by itself."),
];

type WithModes = SessionSummary & Partial<Pick<SessionDetail, "agentModes">>;

/** Auto mode and Bypass permissions: the router takes a pick of one only while the owner's yes stands. */
export function needsYes(modeId: string): boolean {
  return (OWNER_YES_MODES as readonly string[]).includes(modeId);
}

/** True while the owner's yes covers both of these modes for the agent; every device checks it itself (auth.md §4.5). */
export function yesStands(status: Pick<DeploymentStatus, "ownerYes"> | null, agent: AgentKind = FIRST_AGENT): boolean {
  const modes = status?.ownerYes?.modes[agent] ?? [];
  return OWNER_YES_MODES.every((m) => modes.includes(m));
}

/** The mode the New session form starts on: the owner's default, the same in every browser, else the one that asks (D-377). */
export function startMode(settings: Pick<Settings, "newSessionModes"> | null | undefined): string {
  const id = settings?.newSessionModes?.claude;
  return AGENT_MODES.find((m) => m.id === id)?.id ?? DEFAULT_SESSION_MODE;
}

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

/**
 * The modes to offer: all but those the runner says the agent does not have. The two that need the owner's yes always
 * are: an agent that was not opened for one does not list it (modes.md §6.1).
 */
export function offeredModes(s: Partial<Pick<SessionDetail, "agentModes">> | null): AgentMode[] {
  const available = s?.agentModes?.availableModes?.map((m) => m.id) ?? [];
  return AGENT_MODES.filter((m) => available.length === 0 || available.includes(m.id) || needsYes(m.id));
}

/**
 * A mode in which the agent does not ask before every change approves by itself. On the laptop that is a standing
 * allow, so the page asks for the passkey first, as for an allow answer there (auth.md §4.4), unless the owner's yes
 * stands (`yes`, D-378). `where` is the place of the session when nothing holds it (stream.md §7.1); one that never ran under
 * Lunafold says "none", and there the router's `403 step_up_required` asks.
 */
export function modeNeedsStepUp(modeId: string, s: Pick<SessionSummary, "where"> | null, yes = false): boolean {
  return !yes && !(ASK_FIRST_AGENT_MODES as readonly string[]).includes(modeId) && s?.where === "laptop";
}

/** What a refused change means for the person; null for any other failure. */
export function modeChangeProblem(e: unknown): string | null {
  if (isApiError(e, "invalid_request") && e.details.field === "agentModeId") {
    switch (e.details.reason) {
      case "not_offered":
        return "This session does not have this mode.";
      case "device_outdated":
        return "The machine that would run this session is too old for this mode. Update Lunafold there, then try again.";
      default:
        return "This mode cannot be picked.";
    }
  }
  if (isApiError(e, "invalid_state")) {
    switch (e.details.state) {
      case "handoff":
        return "The session is starting or moving. Pick the mode again in a moment.";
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
