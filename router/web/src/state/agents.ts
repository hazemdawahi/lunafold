import type { AgentKind } from "../contract.ts";
import type { Machine } from "./machines.ts";

// The coding agents by the names people know them by, and which of them work here.

/**
 * Names that are more than the hub's word with a capital letter. A test holds them to `pickerName` of the profiles, which
 * would be 29 KB more to load.
 */
const NAMES: ReadonlyMap<string, string> = new Map([["opencode", "OpenCode"]]);
/** The agent of a session that says nothing else. */
export const FIRST_AGENT: AgentKind = "claude";

/** Any other agent shows the hub's word for it as a name: "codex" is "Codex". Remote text. */
export function agentName(kind: AgentKind | null | undefined): string {
  if (!kind) return "The agent";
  return NAMES.get(kind) ?? kind.charAt(0).toUpperCase() + kind.slice(1);
}

/**
 * The agents an owner can work with now: the first one, and each other one that is signed in on a machine. While this
 * is one agent, there is nothing to choose, and the agent is a label.
 */
export function agentsOf(machines: readonly Machine[]): AgentKind[] {
  const all = new Set<AgentKind>([FIRST_AGENT]);
  for (const m of machines) for (const a of m.device?.agents ?? []) if (a.ok) all.add(a.agent);
  return [...all];
}
