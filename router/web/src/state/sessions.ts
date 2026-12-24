import type { DeploymentStatus, PausedReason, ErrorReason, SessionRequest, SessionState, SessionSummary } from "../contract.ts";

export type SessionMap = Readonly<Record<string, SessionSummary>>;

/** Applies a `sessions.changed` message (stream.md §6): live updates always win. */
export function applySessionsChanged(map: SessionMap, sessions: SessionSummary[], removed: string[]): SessionMap {
  const next: Record<string, SessionSummary> = { ...map };
  for (const s of sessions) if (s && typeof s.sessionId === "string") next[s.sessionId] = s;
  for (const id of removed) delete next[id];
  return next;
}

/**
 * The `sessions` snapshot after each subscribe (stream.md §6): its pages carry `snapshot: {done}`. Once the last page
 * arrived, held sessions that no page listed (archived or purged elsewhere while offline) are dropped. A live change
 * that arrives while a snapshot is open counts as listed.
 */
export class SessionsSnapshot {
  private listed: Set<string> | null = null;

  /** A new connection: a snapshot left half-received is void. */
  reset(): void {
    this.listed = null;
  }

  apply(map: SessionMap, sessions: SessionSummary[], removed: string[], snapshot: { done?: unknown } | null | undefined): SessionMap {
    const next = applySessionsChanged(map, sessions, removed);
    if (snapshot && typeof snapshot === "object") this.listed ??= new Set();
    const listed = this.listed;
    if (!listed) return next;
    for (const s of sessions) if (s && typeof s.sessionId === "string") listed.add(s.sessionId);
    if (snapshot?.done !== true) return next;
    this.listed = null;
    return Object.fromEntries(Object.entries(next).filter(([id]) => listed.has(id)));
  }
}

/** Merges an HTTP page without overwriting newer live data. */
export function mergeSessionsPage(map: SessionMap, sessions: SessionSummary[]): SessionMap {
  const next: Record<string, SessionSummary> = { ...map };
  for (const s of sessions) {
    const cur = next[s.sessionId];
    if (!cur || cur.updatedAt <= s.updatedAt) next[s.sessionId] = s;
  }
  return next;
}

export function sortedSessions(map: SessionMap, opts: { archived?: boolean; spaceId?: string | null } = {}): SessionSummary[] {
  return Object.values(map)
    .filter((s) => (opts.archived ? s.archived : !s.archived) && (!opts.spaceId || s.spaceId === opts.spaceId))
    .sort((a, b) => b.lastActivityAt - a.lastActivityAt || a.sessionId.localeCompare(b.sessionId));
}

export const STATE_LABEL: Record<SessionState, string> = {
  idle: "Idle",
  running: "Running",
  awaiting_permission: "Needs you",
  handoff: "Moving",
  paused: "Paused",
  error: "Error",
};

/** How Claude signs in on the machine that runs a session (agents.md §3.10). */
const SIGN_IN = "For a server, run `lunafold agent login claude --on user@server` on your computer. On a computer, run `claude` there.";

/**
 * `handoff` is a move only while the old holder still has the session; else it starts where it is (modes.md §3.1), also
 * when it gets an agent for the mode the owner picked (§6.1).
 */
export function stateLabel(s: Pick<SessionSummary, "state"> & Partial<Pick<SessionSummary, "lease" | "wantedAgentModeId">>): string {
  if (s.state !== "handoff" || s.lease?.status === "revoking") return STATE_LABEL[s.state] ?? s.state;
  return s.wantedAgentModeId ? "Changing mode" : "Starting";
}

/** A move waits for the running reply to end (stream.md §7.1): the session reads `handoff`, and the reply goes on. */
export function movesAtTurnEnd(s: Partial<Pick<SessionSummary, "moveAtTurnEnd" | "switchAtTurnEnd">>): boolean {
  return s.switchAtTurnEnd === true || s.moveAtTurnEnd !== undefined;
}

/** Owner-facing text for modes.md §3.2 reasons; unknown values fall back to the raw code. */
export const PAUSED_TEXT: Record<PausedReason, string> = {
  laptop_away: "Your laptop is asleep or offline. Open it, and this session goes on.",
  machine_not_configured: "No cloud machine is set up.",
  machine_start_failed: "The cloud machine failed to start. Retry when ready.",
  machine_offline: "The cloud machine is off or not connected. This session waits for it.",
  agent_auth_missing: `Claude is not signed in on this session's machine. ${SIGN_IN}`,
  state_unavailable: "This session's state is only on your laptop, which is offline or could not send it. Retry once it is online.",
  open_in_stale_terminal: "Open in a terminal on your laptop that Lunafold cannot drive. Close that terminal to continue.",
  space_too_large: "The folder is too large for the cloud machine's disk. Resize the machine, then retry.",
  agent_auth_failed: `Claude could not sign in on this session's machine. ${SIGN_IN} Then retry.`,
  input_timeout: "A question went unanswered for too long. Send a prompt or retry to continue.",
  budget_exceeded: "Today's cloud budget is used up (machine time or API spend).",
  trust_needed: "Waiting for you to trust this folder's commands.",
};

export const ERROR_TEXT: Record<ErrorReason, string> = {
  resume_failed: "Claude could not resume the session.",
  session_not_found: "Claude does not know this session any more.",
  sync_timeout: "The files did not arrive in time.",
  agent_start_failed: "Claude failed to start.",
  agent_crashed: "Claude crashed and could not restart.",
  install_failed: "The cloud machine could not install Claude Code or its ACP adapter from npm. Retry in a few minutes.",
  create_failed: "The new session could not be created.",
  internal: "Something went wrong.",
};

/** The command that gives the machine that ran the session a new API key (machine.md §3.1); null when it uses none. */
export function newKeyCommand(s: Pick<SessionSummary, "agent" | "lastHolderDeviceId">, status: Pick<DeploymentStatus, "devices" | "machine"> | null): string | null {
  const machine = status?.devices.find((d) => d.deviceId === s.lastHolderDeviceId && d.kind === "machine");
  if (machine?.agents.find((a) => a.agent === s.agent)?.kind !== "api_key") return null;
  return status?.machine.provider === "own" ? "lunafold agent auth set --ssh user@server --now" : "lunafold agent auth set";
}

/** `keyCommand` (newKeyCommand): with a refused API key the owner needs a new key, not the sign-in with a plan. */
export function pausedText(reason: string | null, keyCommand: string | null = null): string {
  if (reason === "agent_auth_failed" && keyCommand !== null) {
    return `Anthropic refused the API key on this session's machine. On your computer, run \`${keyCommand}\`, then retry.`;
  }
  return (reason && (PAUSED_TEXT as Record<string, string>)[reason]) || (reason ? `Paused (${reason})` : "Paused");
}

export function errorText(reason: string | null, message?: string | null): string {
  const base = (reason && (ERROR_TEXT as Record<string, string>)[reason]) || (reason ? `Error (${reason})` : "Error");
  return message ? `${base} ${message}` : base;
}

export function sessionTitle(s: Pick<SessionSummary, "title" | "cwd" | "sessionId">): string {
  if (s.title && s.title.trim()) return s.title;
  return s.cwd ? `Session in ${s.cwd}` : `Session ${s.sessionId.slice(0, 8)}`;
}

/** A session that waits for the owner: a question of its agent, here or in its terminal, or its folder's trust (D-348). */
export function needsOwner(s: Pick<SessionSummary, "pendingInputs" | "pausedReason" | "terminalAsk">): boolean {
  return s.pendingInputs > 0 || s.terminalAsk !== undefined || s.pausedReason === "trust_needed";
}

/** The pauses that only the owner ends, as they ring (push.md §1); any other ends once the session's device is there. */
const OWNER_PAUSES: readonly PausedReason[] = ["trust_needed", "agent_auth_missing", "machine_start_failed", "space_too_large", "budget_exceeded"];

/** A new session that waits for the owner, or that failed and that he has not closed yet; else it waits for its device. */
export function requestNeedsOwner(r: Pick<SessionRequest, "state" | "pausedReason">): boolean {
  return r.state === "failed" || (OWNER_PAUSES as readonly (string | null)[]).includes(r.pausedReason);
}

/** The paused reasons an owner retry clears (modes.md §3.3); the router answers any other `409 invalid_state`. */
export const RETRY_PAUSED_REASONS: readonly PausedReason[] = ["machine_start_failed", "input_timeout", "agent_auth_failed", "space_too_large", "state_unavailable"];

/** Retry applies to `error` and to `paused` with one of RETRY_PAUSED_REASONS. */
export function canRetry(s: Pick<SessionSummary, "state" | "pausedReason">): boolean {
  if (s.state === "error") return true;
  return s.state === "paused" && (RETRY_PAUSED_REASONS as readonly (string | null)[]).includes(s.pausedReason);
}
