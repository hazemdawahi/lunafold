import type { AgentAuthStatus, AgentKind, DeploymentStatus, Device, SessionSummary } from "../contract.ts";
import type { Machine } from "./machines.ts";

// The coding agents by the names people know them by, and which of them work here.

/**
 * Names that are more than the hub's word with a capital letter. A test holds them to `pickerName` of the profiles and of
 * the list of agents, which would be 29 KB and 60 KB more to load.
 */
const NAMES: ReadonlyMap<string, string> = new Map(
  "opencode=OpenCode,gemini=Gemini,autohand=Autohand Code,cortexcode=Cortex Code,corust=Corust Agent,dimcode=DimAgent,copilot=GitHub Copilot,gitlabduo=GitLab Duo,glm=GLM Agent,kimicode=Kimi Code,minimax=MiniMax Code,vibe=Mistral Vibe,muse=Muse Code,qwen=Qwen Code,sigit=siGit Code,vtcode=VT Code"
    .split(",")
    .map((x) => x.split("=") as [string, string]),
);
/** These stand first in every list, in this order; the others follow by name. */
const FIRST: readonly AgentKind[] = ["claude", "codex", "opencode", "antigravity"];
/** The agent of a session that says nothing else. */
export const FIRST_AGENT: AgentKind = FIRST[0]!;

/** The agent that a session has next: the one that it changes to (handoff.md §13), else its own. What he sends and allows now is for that one. */
export const agentNext = ({ agent, agentChange: change }: Pick<SessionSummary, "agent" | "agentChange">): AgentKind => (change && change.state !== "failed" ? change.agent : agent);

/** The list of agents, and the page of one. */
export const AGENTS_HREF = "#/settings/agents";
export const agentHref = (kind: AgentKind): string => `${AGENTS_HREF}/${encodeURIComponent(kind)}`;

/** The kinds of agents that a person added with a file of his own start with this (agent-profiles.md §8). */
export const isOwnAgent = (kind: AgentKind): boolean => kind.startsWith("my");

/** The names of those agents, as his computers say them (agents.md §3.12). */
let own: ReadonlyMap<AgentKind, string> = new Map();
/** The other agents that he has; none for a hub that knows no others. */
let added: readonly AgentKind[] | undefined;

export function noteOwnAgents(devices: readonly Pick<Device, "agents">[], agents?: readonly AgentKind[]): void {
  added = agents;
  own = new Map(devices.flatMap((d) => d.agents.flatMap((a): Array<[string, string]> => (isOwnAgent(a.agent) && a.name ? [[a.agent, ownName(a.name)]] : []))));
}

/** He removed it: what waits for it goes on once he has added it again, or with another agent. */
export const isRemoved = (kind: AgentKind): boolean => added !== undefined && kind !== FIRST_AGENT && !isOwnAgent(kind) && !added.includes(kind);
export const removedWords = (name: string): string => `${name} is not one of your agents any more. Add it again first.`;

/** Known words at the start of a name, by their letters alone. */
const KNOWN = new RegExp(`^(${[...FIRST, ...NAMES.keys(), "goose", "cline", "cursor", "github", "lunafold"].join("|")})`);

/** Without what nobody sees. One that could be taken for another agent says whose it is, wherever it stands. */
function ownName(name: string): string {
  const clean = name.replace(/\p{C}/gu, "").trim();
  const letters = clean.normalize("NFKC").toLowerCase().replace(/[^\p{L}]/gu, "");
  const mixed = /[a-z]/.test(letters) && /[^\p{Script=Latin}]/u.test(letters);
  return mixed || KNOWN.test(letters) ? `${clean} (added by you)` : clean;
}

/** Any other agent shows the hub's word for it as a name: "codex" is "Codex". Remote text. */
export function agentName(kind: AgentKind | null | undefined): string {
  if (!kind) return "The agent";
  return own.get(kind) || (NAMES.get(kind) ?? kind.charAt(0).toUpperCase() + kind.slice(1));
}

/** In the order of every list of agents. */
export function inAgentOrder(kinds: Iterable<AgentKind>): AgentKind[] {
  const place = (k: AgentKind) => (FIRST.indexOf(k) + FIRST.length + 1) % (FIRST.length + 1);
  return [...new Set(kinds)].sort((a, b) => place(a) - place(b) || agentName(a).localeCompare(agentName(b)));
}

/** A device that knows of more agents than the first says how each stands; for any other `ok` is all that is known. */
export const isReady = (a: Pick<AgentAuthStatus, "state" | "ok">): boolean => (a.state ? a.state === "ready" : a.ok);

/**
 * The agents an owner can work with now: the first one, and each other one that is ready on a machine. While this is one
 * agent, there is nothing to choose, and the agent is a label.
 */
export function agentsOf(machines: readonly Machine[]): AgentKind[] {
  const ready = machines.flatMap((m) => (m.device?.agents ?? []).filter(isReady).map((a) => a.agent));
  return inAgentOrder([FIRST_AGENT, ...ready]);
}

/** What a list of agents shows: `agents` to choose from, also those that are not ready yet, and whether one can be added. */
export function agentChoice(status: DeploymentStatus | null, machines: readonly Machine[]): { agents: AgentKind[]; adds: boolean } {
  const owned = ownedAgents(status);
  return { agents: inAgentOrder([...agentsOf(machines), ...(owned ?? [])]), adds: owned !== null };
}

/**
 * The agents that the owner has: the first one, those he added, and those of his own files. Null for a hub that knows no
 * others: nothing can be added there, and the page is as it was.
 */
export function ownedAgents(status: Pick<DeploymentStatus, "settings" | "devices"> | null | undefined): AgentKind[] | null {
  const added = status?.settings?.agents;
  const said = (status?.devices ?? []).filter((d) => d.revokedAt === null).flatMap((d) => d.agents);
  if (!added && !said.some((a) => a.state)) return null;
  return inAgentOrder([FIRST_AGENT, ...(added ?? []), ...said.map((a) => a.agent).filter(isOwnAgent)]);
}
