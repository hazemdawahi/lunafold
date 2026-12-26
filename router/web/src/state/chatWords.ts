import type { AcpPermissionOption, AgentKind, ElicitationResolvedData, HandoffData, PermissionResolvedData, ResolvedBy, TurnEndedData } from "../contract.ts";
import { describeError } from "../api/errors.ts";
import { agentName, FIRST_AGENT } from "./agents.ts";
import type { Machine } from "./machines.ts";

// The small lines between the messages of a session: how a reply ended, where the session went, what was answered.

const STOPPED: Record<string, string> = {
  end_turn: "",
  max_tokens: "The reply reached its length limit.",
  max_turn_requests: "Stopped after too many steps in one reply.",
  refusal: "The agent declined to go on.",
  cancelled: "The reply was stopped.",
  interrupted: "The reply was stopped.",
  error: "The reply was stopped by an error.",
  // A move, a sleep or a server that stops cut it (stream.md §8.5).
  handoff: "Stopped",
  lease_lost: "The machine went offline, so the reply was stopped.",
};

/**
 * How a reply of `agent` ended; null for one that simply ended. `wanted` is the mode the owner picked and no agent runs in
 * yet: until the next agent has the session the chat cannot tell a move from a reply that was cut for that pick (modes.md
 * §6.1). Remote text: an agent of the owner's own file has a name of his.
 */
export function turnEndWords(data: Pick<TurnEndedData, "stopReason" | "error">, wanted?: string | null, agent: AgentKind = FIRST_AGENT): string | null {
  // These two are what the agent said, or its service. The hub's own words for them would blame the hub.
  if (data.error?.code === "internal" || data.error?.code === "unavailable") return `${agentName(agent)} could not answer. Look at its account, or go on with another agent.`;
  if (data.error?.code === "agent_crashed") return `${agentName(agent)} crashed in the middle of its reply.`;
  const words = data.stopReason === "handoff" && wanted ? "Stopped to change the mode" : (STOPPED[data.stopReason] ?? "The reply ended.");
  const why = data.error ? describeError(data.error) : "";
  return [words, why].filter(Boolean).join(" ") || null;
}

/** "Now on build-box": the move's one line, in two parts, as the name is remote text and stands out. */
export function moveWords(data: Pick<HandoffData, "from" | "to">, machines: readonly Machine[]): { before: string; name: string } {
  const { to, from } = data;
  const name = machines.find((m) => m.id === to.deviceId)?.name ?? (to.where === "cloud" ? "the server" : "your computer");
  // Given back to the machine that had it, or its first one ever: the session did not leave.
  return { before: from && from.deviceId !== to.deviceId ? "Now on" : "Resumed on", name };
}

const BY: Record<ResolvedBy, string> = { viewer: "", terminal: " in the terminal", router: " by Lunafold", runner: "" };

/** What was chosen, in the agent's own word for it. The terminal does not tell it: every answer there comes as `cancelled` (stream.md §8.3). */
export function answerWords(resolved: PermissionResolvedData, options: readonly AcpPermissionOption[]): string {
  const by = BY[resolved.by] ?? "";
  if (resolved.by === "terminal" && resolved.outcome.outcome === "cancelled") return "Given in the terminal";
  if (resolved.outcome.outcome === "cancelled") return `Cancelled${by}`;
  const { optionId } = resolved.outcome;
  return `${options.find((o) => o.optionId === optionId)?.name ?? optionId}${by}`;
}

/** `asked`: a question of Claude's own, which need not be answered (state/questions.ts). */
export function questionWords(r: ElicitationResolvedData, asked = false): string {
  const what = r.response.action === "accept" ? "Answered" : r.response.action === "decline" ? (asked ? "Skipped" : "Declined") : "Cancelled";
  return `${what}${BY[r.by] ?? ""}`;
}
