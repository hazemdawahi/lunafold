import type { AgentAuthStatus, AuthKind } from "../../contract.ts";
import { agentName } from "../../state/agents.ts";

// How an agent is signed in on a machine, as the machine reports it (contracts/agents.md §3.6).

const DAY = 86_400_000;
/** From so many days before a sign-in ends, its row says when. */
const SAY_DAYS = 30;

const HOW: Record<AuthKind, (agent: string) => string> = {
  subscription: (agent) => `Signed in with your ${agent} plan`,
  api_key: () => "Uses an API key",
  cloud_provider: () => "Uses your cloud provider's account",
  other: () => "Signed in",
  none: () => "Not signed in",
};

export interface AgentWords {
  name: string;
  /** Remote text in part: the agent's name. */
  line: string;
  /** It cannot work here before somebody signs in. */
  out: boolean;
}

/** `locale` is for the tests; the page uses the browser's. */
export function agentWords(a: AgentAuthStatus, now: number, locale?: string): AgentWords {
  const name = agentName(a.agent);
  if (!a.ok || a.kind === "none") return { name, line: a.warnings.includes("agent_auth_failed") ? "Its sign-in was refused" : "Not signed in", out: true };
  const how = (HOW[a.kind] ?? HOW.other)(name);
  const ends = a.loginExpiresAt;
  if (ends === null || ends > now + SAY_DAYS * DAY) return { name, line: how, out: false };
  return { name, line: `${how}. Sign in again before ${new Date(ends).toLocaleDateString(locale, { month: "short", day: "numeric" })}`, out: false };
}
