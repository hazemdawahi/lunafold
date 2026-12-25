import { D, type AgentKind, type Space, type TrustCard, type TrustCardValues, type TrustGroup } from "../contract.ts";
import { agentName, FIRST_AGENT, isOwnAgent } from "./agents.ts";

// The words of the folder trust question (files-api.md §10.3, D-344): what a folder's own files can run that nobody
// trusted yet, by group with counts and names, and only the news where the folder was trusted before. A server also asks
// for the project's values there, once (values.md §5.6). The card never holds a digest or a value.

/** The values and the packages of a project have words of their own, below. */
const WORDS: Record<Exclude<TrustGroup, "more" | "values" | "setup">, [one: string, many: string]> = {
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
  const words = group === "more" || group === "values" || group === "setup" ? undefined : WORDS[group];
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

/** The values the card asks for; null for a card without any, also from an older hub. */
export function valuesOf(card: Pick<TrustCard, "values">): TrustCardValues | null {
  return card.values && card.values.names > 0 ? card.values : null;
}

/**
 * "Trust projects/app for Claude?", or "Trust what is new in projects/app?"; a workspace's own folder has its name. With
 * values it is about the server that would get them: "First time on build-box".
 */
export function trustTitle(card: Pick<TrustCard, "cwd" | "spaceId" | "changes" | "values">, spaces: readonly Space[], agent: AgentKind = FIRST_AGENT, machines: ReadonlyArray<{ id: string; name: string }> = []): string {
  const values = valuesOf(card);
  if (values) return `First time on ${machines.find((m) => m.id === values.deviceId)?.name ?? "this server"}`;
  const place = card.cwd || (spaces.find((s) => s.spaceId === card.spaceId)?.name ?? "this workspace");
  return card.changes.length > 0 ? `Trust what is new in ${place}?` : `Trust ${place} for ${agentName(agent)}?`;
}

/** "1 value", "6 values". */
export const countOfValues = (n: number): string => `${n} ${n === 1 ? "value" : "values"}`;

/** What the owner says yes to. */
export const canRead = (names: number, machine: string): string => `Everything that runs on ${machine} can read ${names === 1 ? "it" : "them"}.`;

/**
 * "shop gets the", "6 values", "from its .env files. Everything that runs on build-box can read them.": the count stands
 * alone, since a tap on it shows the names. Then what the owner should know: that this session may start before they come,
 * and a name the agent signs in with. "May": the hub knows the computer that sent their names last, which can be removed by
 * now, and not another one that is awake and has them too.
 */
export function valuesText(values: TrustCardValues, project: string, machine: string, agent: AgentKind = FIRST_AGENT): { before: string; count: string; after: string } {
  const one = values.names === 1;
  const them = one ? "it" : "them";
  const more = [
    values.ready ? "" : `The computer that had ${them} last is asleep or away, so this session may start without ${them}. ${one ? "It comes" : "They come"} when a computer that has ${them} is back.`,
    values.signIns.length > 0 ? `${agentName(agent)} could use ${values.signIns.join(", ")} to sign in.` : "",
  ];
  const files = `from its .env file${values.files === 1 ? "" : "s"}.`;
  return { before: `${project} gets the`, count: countOfValues(values.names), after: [files, canRead(values.names, machine), ...more].filter(Boolean).join(" ") };
}

/** The script of the project's own that a server runs: the last of the names (environment.md §10.4). */
const SETUP_SCRIPT = "setup.sh";

/** "installs its packages (npm, uv) and runs its setup.sh", or one of the two. */
function setupWords(names: string): string {
  const packages = names.split(", ").filter((n) => n !== SETUP_SCRIPT).join(", ");
  return [packages && `installs its packages (${packages})`, names.endsWith(SETUP_SCRIPT) && `runs its ${SETUP_SCRIPT}`].filter(Boolean).join(" and ");
}

/**
 * Of most agents nobody knows which files of a project make them run something, so the one item is the agent itself, named
 * "Goose: goose acp" (agent-profiles.md §11.3). `runs` is what the file of the owner's own agent starts.
 */
function agentItself(groups: TrustCard["groups"], agent: AgentKind): { runs: string } | null {
  const [name = "", ...more] = groups.length === 1 && groups[0]!.group === "approvals" ? groups[0]!.names : [];
  const [called = "", ...command] = name.split(": ");
  if (agent === FIRST_AGENT || !name || more.length > 0) return null;
  if (isOwnAgent(agent)) return { runs: ` It runs ${command.join(": ")}.` };
  return called.includes(agentName(agent)) ? { runs: "" } : null;
}

/**
 * "It installs its packages (npm, uv). It can run commands: 2 hooks (PreToolUse, PostToolUse), 1 skill (deploy).", or
 * "New: 1 hook (SessionStart)." Empty when the folder's files run nothing and only its values are asked for. `folder` is its
 * name, where "It" could be another thing.
 */
export function trustText(all: Pick<TrustCard, "groups" | "changes" | "values">, agent: AgentKind = FIRST_AGENT, folder = "It"): string {
  const own = (g: { group: TrustGroup }) => g.group !== "values" && g.group !== "setup";
  const card = { groups: all.groups.filter(own), changes: all.changes.filter(own) };
  const setup = all.groups.find((g) => g.group === "setup")?.names.join(", ");
  const said = setup ? [`${folder} ${setupWords(setup)}.`] : [];
  const itself = agentItself(card.groups, agent);
  if (itself) {
    said.push(`${agentName(agent)} can read and change ${folder === "It" ? "this project" : folder}.${itself.runs}`);
  } else if (card.changes.length > 0) {
    const [added, other] = [changed(card, "added"), changed(card, "changed")];
    said.push(...[added && `New: ${added}.`, other && `Changed: ${other}.`].filter(Boolean));
  } else if (card.groups.length > 0) {
    const lead = card.groups.every((g) => APPROVES.includes(g.group)) ? `lets ${agentName(agent)} act without asking you` : "can run commands";
    said.push(`${folder} ${lead}: ${card.groups.map((g) => counted(g.group, g.count, g.names)).join(", ")}.`);
  } else if (!setup && all.groups.length + all.changes.length > 0 && !valuesOf(all)) {
    // The hub cannot say any more what the values are: the tap then sends none.
    return "The values of its environment files stay on your computer.";
  }
  return said.join(" ");
}
