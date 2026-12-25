// The list of agents and their profiles (contracts/agent-list.json, contracts/agent-profiles/) say how each agent is
// installed, started and checked. The page shows what one is and where it works, so its build leaves out the rest.
import type { Plugin } from "vite";

const SHOWN = new Set(["kind", "name", "pickerName", "maker", "about", "page", "systems", "note", "models", "order", "level", "shown"]);

const words = (agent: object) => Object.fromEntries(Object.entries(agent).filter(([k]) => SHOWN.has(k)));

/** One of those files as text, with only what the page shows. */
export function agentWords(json: string): string {
  const file = JSON.parse(json) as { agents?: object[] };
  return JSON.stringify(file.agents ? { agents: file.agents.map(words) } : words(file));
}

export const onlyAgentWords: Plugin = {
  name: "only-agent-words",
  apply: "build",
  enforce: "pre",
  transform: (code, id) => (/\/contracts\/(agent-list|agent-profiles\/\w+)\.json$/.test(id) ? { code: agentWords(code), map: null } : null),
};
