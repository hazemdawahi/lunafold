import { D, type AgentKind, type Space, type TrustCard, type TrustGroup } from "../contract.ts";
import { agentName, FIRST_AGENT } from "./agents.ts";

// The words of the folder trust question (files-api.md §10.3, D-344): what a folder's own files can run that nobody
// trusted yet, by group with counts and names, and only the news where the folder was trusted before. The card never
// holds a digest or a value.

const WORDS: Record<Exclude<TrustGroup, "more">, [one: string, many: string]> = {
  hooks: ["hook", "hooks"],
  mcp: ["MCP server", "MCP servers"],
  helpers: ["helper command", "helper commands"],
  env: ["environment variable", "environment variables"],
  skills: ["skill", "skills"],
  agents: ["subagent", "subagents"],
  plugins: ["plugin", "plugins"],
  approvals: ["tool approval", "tool approvals"],
  instructions: ["instruction file", "instruction files"],
};

/**
 * Groups that run nothing by themselves: they let the agent use its own tools without a question. Instruction files do so
 * in Auto mode alone, whose second model reads them as the owner's word.
 */
const APPROVES: readonly TrustGroup[] = ["skills", "agents", "approvals", "instructions"];

/** A group that this page has no word for yet comes from a newer hub: it is counted, and the question is still asked. */
function counted(group: TrustGroup, count: number, names: string[]): string {
  const words = group === "more" ? undefined : WORDS[group];
  if (!words) return `${count} more`;
  const shown = names.length > D.trustNamesShown ? [...names.slice(0, D.trustNamesShown), "..."] : names;
  return `${count} ${words[count === 1 ? 0 : 1]}${shown.length > 0 ? ` (${shown.join(", ")})` : ""}`;
}

/** The changes of one kind by group, in the card's order: "1 hook (SessionStart), 2 MCP servers (github, postgres)". */
function changed(card: Pick<TrustCard, "changes">, change: "added" | "changed"): string {
  const of = card.changes.filter((c) => c.change === change);
  return [...new Set(of.map((c) => c.group))]
    .map((group) => {
      const names = of.filter((c) => c.group === group).map((c) => c.name);
      return counted(group, names.length, names);
    })
    .join(", ");
}

/** "Trust projects/app for Claude?", or "Trust what is new in projects/app?"; a workspace's own folder has its name. */
export function trustTitle(card: Pick<TrustCard, "cwd" | "spaceId" | "changes">, spaces: readonly Space[], agent: AgentKind = FIRST_AGENT): string {
  const place = card.cwd || (spaces.find((s) => s.spaceId === card.spaceId)?.name ?? "this workspace");
  return card.changes.length > 0 ? `Trust what is new in ${place}?` : `Trust ${place} for ${agentName(agent)}?`;
}

/** "It can run commands: 2 hooks (PreToolUse, PostToolUse), 1 skill (deploy).", or "New: 1 hook (SessionStart)." */
export function trustText(card: Pick<TrustCard, "groups" | "changes">, agent: AgentKind = FIRST_AGENT): string {
  if (card.changes.length > 0) {
    const [added, other] = [changed(card, "added"), changed(card, "changed")];
    return [added && `New: ${added}.`, other && `Changed: ${other}.`].filter(Boolean).join(" ");
  }
  const lead = card.groups.every((g) => APPROVES.includes(g.group)) ? `It lets ${agentName(agent)} act without asking you` : "It can run commands";
  return `${lead}: ${card.groups.map((g) => counted(g.group, g.count, g.names)).join(", ")}.`;
}
