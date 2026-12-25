import type { PausedReason, SessionRequest, SessionSummary } from "../contract.ts";
import { firstWordsOf } from "./firstWords.ts";

// The sessions the page holds. Their words are in words.ts, and what a row or a header says about one session, with the
// names of its machines, is in sessionWords.ts.

export type SessionMap = Readonly<Record<string, SessionSummary>>;

/** Applies a `sessions.changed` message (stream.md §6): live updates always win. */
export function applySessionsChanged(map: SessionMap, sessions: SessionSummary[], removed: string[]): SessionMap {
  const next: Record<string, SessionSummary> = { ...map };
  for (const s of sessions) if (s && typeof s.sessionId === "string") put(next, s);
  for (const id of removed) delete next[id];
  return next;
}

/** A session that another agent goes on with is an earlier part of that one: it stands in no list (handoff.md §13). */
function put(map: Record<string, SessionSummary>, s: SessionSummary): void {
  if (s.continuedBy) delete map[s.sessionId];
  else map[s.sessionId] = s;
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
    if (!cur || cur.updatedAt <= s.updatedAt) put(next, s);
  }
  return next;
}

export function sortedSessions(map: SessionMap, opts: { archived?: boolean; spaceId?: string | null } = {}): SessionSummary[] {
  return Object.values(map)
    .filter((s) => (opts.archived ? s.archived : !s.archived) && (!opts.spaceId || s.spaceId === opts.spaceId))
    .sort((a, b) => b.lastActivityAt - a.lastActivityAt || a.sessionId.localeCompare(b.sessionId));
}

/** The title its agent gave a session; until then the first words of the message this page has started it with. */
export function sessionTitle(s: Pick<SessionSummary, "title" | "cwd" | "sessionId">): string {
  if (s.title && s.title.trim()) return s.title;
  return firstWordsOf(s.sessionId) ?? (s.cwd ? `Session in ${s.cwd}` : `Session ${s.sessionId.slice(0, 8)}`);
}

/** A session that waits for the owner: a question of its agent, here or in its terminal, or its folder's trust (D-348). The one rule for it. */
export function needsOwner(s: Pick<SessionSummary, "pendingInputs" | "pausedReason" | "terminalAsk">): boolean {
  return s.pendingInputs > 0 || s.terminalAsk !== undefined || s.pausedReason === "trust_needed";
}

/** A move waits for the running reply to end (modes.md §4.1): until then the reply goes on where it is. */
export function movesAtTurnEnd(s: Partial<Pick<SessionSummary, "moveAtTurnEnd" | "switchAtTurnEnd">>): boolean {
  return s.moveAtTurnEnd !== undefined || s.switchAtTurnEnd === true;
}

/** Who can end a pause: a machine that comes back, or the owner. A reason the contract gets is one of the two here. */
const ENDS_PAUSE: Record<PausedReason, "machine" | "owner"> = {
  laptop_away: "machine",
  machine_offline: "machine",
  open_in_stale_terminal: "machine",
  agent_not_available: "machine",
  trust_needed: "owner",
  machine_not_configured: "owner",
  machine_start_failed: "owner",
  agent_auth_missing: "owner",
  agent_auth_failed: "owner",
  state_unavailable: "owner",
  space_too_large: "owner",
  input_timeout: "owner",
  budget_exceeded: "owner",
};

/** Whether a paused session calls for the owner. One with a reason this page does not know (a newer hub) only waits. */
export function pauseNeedsOwner(reason: string | null): boolean {
  return (ENDS_PAUSE as Record<string, string | undefined>)[reason ?? ""] === "owner";
}

/** A new session that only the owner can help on, or that failed and that he has not closed yet; any other waits for its machine. */
export function requestNeedsOwner(r: Pick<SessionRequest, "state" | "pausedReason">): boolean {
  return r.state === "failed" || pauseNeedsOwner(r.pausedReason);
}

/** The paused reasons an owner retry clears (modes.md §3.3); the router answers any other `409 invalid_state`. */
export const RETRY_PAUSED_REASONS: readonly PausedReason[] = ["machine_start_failed", "input_timeout", "agent_auth_failed", "space_too_large", "state_unavailable"];

/** Retry applies to `error` and to `paused` with one of RETRY_PAUSED_REASONS. */
export function canRetry(s: Pick<SessionSummary, "state" | "pausedReason">): boolean {
  if (s.state === "error") return true;
  return s.state === "paused" && (RETRY_PAUSED_REASONS as readonly (string | null)[]).includes(s.pausedReason);
}
