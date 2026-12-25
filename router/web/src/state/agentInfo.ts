import type { AgentKind } from "../contract.ts";
import { AGENT_LIST, listedAgent } from "../../../../contracts/ts/src/agent-list.ts";
import { AGENT_PROFILES, agentProfile } from "../../../../contracts/ts/src/agent-profiles.ts";
import { agentName, FIRST_AGENT, isOwnAgent } from "./agents.ts";
import type { Machine } from "./machines.ts";

// What the page says of an agent: what it is, who makes it and where it works. It comes from the list of agents and the
// profiles, which load with the screens that show them (shell/parts/agents.ts).

export interface AgentInfo {
  kind: AgentKind;
  name: string;
  /** Null for an agent of the owner's own file. */
  maker: string | null;
  about: string;
  /** The maker's page. */
  page: string | null;
  /** The systems it runs on ("darwin-arm64"); null where the machines alone can say. */
  systems: readonly string[] | null;
  /** One more line, where a reader has to know it before he adds it. */
  note?: string;
}

/** Of any agent, also one that is not offered any more: its sessions stay. */
export function agentInfo(kind: AgentKind): AgentInfo {
  const name = agentName(kind);
  if (isOwnAgent(kind)) return { kind, name, maker: null, about: "An agent that you added with a file of your own", page: null, systems: null };
  const known = agentProfile(kind) ?? listedAgent(kind);
  if (!known) return { kind, name, maker: null, about: "A coding agent", page: null, systems: null };
  const { maker, about, page, systems = null } = known;
  return { kind, name, maker, about, page, systems, ...("note" in known ? { note: known.note } : {}) };
}

/** Of the list these work with their maker's own service, as its profile says of another. Most work with many models. */
const WITH_ITS_MAKER: readonly AgentKind[] = ["antigravity", "cursor", "copilot"];

/** Who gets the words of a conversation with an agent: a maker gets nothing where the owner chose the model. Remote text. */
export function goesTo(kind: AgentKind): string {
  const { name, maker } = agentInfo(kind);
  const its = agentProfile(kind)?.models === "maker" || WITH_ITS_MAKER.includes(kind);
  return its && maker ? maker : `the model that you chose in ${name}`;
}

/** Every agent that can be added, by name. */
export const everyAgent = (): AgentInfo[] =>
  [...AGENT_PROFILES.filter((p) => p.shown && p.kind !== FIRST_AGENT), ...AGENT_LIST].map((a) => agentInfo(a.kind)).sort((a, b) => a.name.localeCompare(b.name));

/**
 * Whether an agent can run on a machine by its system. One that has not said which it has is taken at its best. On Windows
 * Lunafold starts only the first agent (contracts/DECISIONS.md D-434).
 */
export function fits(a: Pick<AgentInfo, "kind" | "systems">, m: Pick<Machine, "device">): boolean {
  const { os, arch } = m.device ?? {};
  if (os === "windows") return a.kind === FIRST_AGENT;
  return !os || !arch || a.systems === null || a.systems.includes(`${os}-${arch === "amd64" ? "x64" : arch}`);
}

/** Those that have every word of the search somewhere in their name, their maker or what they are. */
export function searchAgents(all: readonly AgentInfo[], text: string): AgentInfo[] {
  const words = text.toLowerCase().split(/\s+/).filter(Boolean);
  return all.filter((a) => {
    const whole = `${a.name} ${a.maker ?? ""} ${a.about}`.toLowerCase();
    return words.every((w) => whole.includes(w));
  });
}
