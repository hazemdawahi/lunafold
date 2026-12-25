import type { AgentAuthStatus, AgentKind, AgentProblem, AgentSignInMethod, ChangeAgentRequest, ErrorBody, SessionSummary } from "../contract.ts";
import { isApiError, describeError } from "../api/errors.ts";
import { sessionsApi } from "../api/routes.ts";
import { withStepUp } from "../auth/stepUp.ts";
import { escapeRemote } from "../render/remoteText.tsx";
import { agentName, FIRST_AGENT, isOwnAgent, removedWords } from "./agents.ts";
import { app } from "./app.ts";
import type { Machine } from "./machines.ts";
import { canTake, holderOf, startsFor } from "./moves.ts";
import { startHelp } from "./powerState.ts";
import { isTurnRunning } from "./sessionActions.ts";
import { applySessionsChanged } from "./sessions.ts";
import { installsFirst, standingOf, standingWords, startsFirst, waitsFor, type Standing } from "./start.ts";
import { awayWords, pausedWords } from "./words.ts";

// How an agent stands on each machine, in the words of its page and of the list: the step it is at, why it does not go
// on, and how somebody signs in there (contracts/agents.md §3.12). They load with those screens.

/** One sentence for each. An agent's own words never get here: they could hold a key. */
const PROBLEMS: Record<AgentProblem, (name: string, m: string) => string> = {
  no_build: (name, m) => `${name} does not run on ${m}.`,
  outdated: (_, m) => `Update Lunafold on ${m} first.`,
  node_missing: (name, m) => `${name} needs a newer Node.js on ${m}.`,
  disk_full: (_, m) => `The disk of ${m} is full. Make room there, and it goes on.`,
  download_failed: (name, m) => `${m} could not download ${name}. It tries again by itself.`,
  no_answer: (name, m) => `${name} did not answer on ${m}. Lunafold tries again by itself.`,
  wrong_version: (name, m) => `${m} got another version of ${name} than the one that was checked.`,
  program_too_old: (name, m) => `The ${name} on ${m} is too old. Update it there.`,
  program_too_new: (name, m) => `The ${name} on ${m} is newer than Lunafold knows. Update Lunafold there.`,
  no_mode: (name) => `${name} has no mode in which it asks you first, so it cannot start from here.`,
  own_file_wrong: (name, m) => `The file of ${name} on ${m} has a mistake in it.`,
  sign_in_failed: () => "The sign-in did not work. Try it again.",
  other: (name, m) => `${name} did not start on ${m}.`,
};

/** Why it does not go on there. A word that a newer machine has for it is said as "did not start". Remote text. */
export const problemWords = (problem: AgentProblem, kind: AgentKind, m: Pick<Machine, "name">): string => (PROBLEMS[problem] ?? PROBLEMS.other)(agentName(kind), m.name);

export const statusOn = (kind: AgentKind, m: Pick<Machine, "device">): AgentAuthStatus | undefined => m.device?.agents.find((a) => a.agent === kind);

/** The step in a word or two, beside a machine's name. */
export const STEPS: Record<Standing, string> = { installing: "Installing", sign_in: "Sign in", ready: "Ready", failed: "Did not start", unsupported: "Does not run here", update: "Update Lunafold there" };

/** For the row of an agent in a list, the one thing to do; null where it is ready. */
export function standingNote(agent: AgentKind, m: Machine): string | null {
  switch (standingOf(agent, m)) {
    case "ready":
      return null;
    case "update":
      return `Update ${m.name} first`;
    case "installing":
      return waitsFor(m) ? `Waits for ${m.name}` : `Being installed on ${m.name}`;
    case "sign_in":
      return `Sign in on ${m.name} first`;
    case "unsupported":
      return `Does not run on ${m.name}`;
    default:
      return `Did not start on ${m.name}`;
  }
}

/** Names in a sentence: "MacBook, gpu-box and My PC". */
export const listed = (names: readonly string[]): string => (names.length < 2 ? (names[0] ?? "") : `${names.slice(0, -1).join(", ")} and ${names.at(-1)!}`);

/** The machines that count for an agent: an own one is on its own computer alone, and of one that has said nothing yet nobody knows it. */
export const machinesFor = (kind: AgentKind, machines: readonly Machine[]): Machine[] =>
  machines.filter((m) => m.device !== null && (kind === FIRST_AGENT || m.device.agents.length > 0) && (!isOwnAgent(kind) || statusOn(kind, m) !== undefined));

/** What the list says of an agent that the owner has: the step that is next, wherever it is, else where it is ready. Remote text. */
export function stepLine(kind: AgentKind, machines: readonly Machine[]): string {
  const on = (standing: Standing) => machinesFor(kind, machines).filter((m) => standingOf(kind, m) === standing);
  const [comes, signIn, failed, ready] = [on("installing"), on("sign_in"), on("failed"), on("ready")];
  const [installing, waits] = [comes.filter((m) => !waitsFor(m)), comes.filter(waitsFor)];
  const names = (list: readonly Machine[]) => listed(list.map((m) => m.name));
  const and = (line: string) => (ready.length > 0 ? `Ready on ${names(ready)}. ${line}` : line);
  if (installing.length > 0) return `Installing on ${names(installing)}`;
  if (signIn.length > 0) return and(`Sign in on ${names(signIn)}`);
  if (failed.length > 0) return and(`Did not start on ${names(failed)}`);
  if (waits.length > 0) return and(`Waits for ${names(waits)}`);
  return ready.length > 0 ? (ready.length === machinesFor(kind, machines).length ? "Ready" : `Ready on ${names(ready)}`) : "Waits for a machine";
}

/**
 * How the owner signs in on a machine: `way` opens it with a tap there, or for a server on the computer that added it, which
 * is the main one where the hub was made with that server. With nothing to open (`opensOn` is null) `command` does the same by
 * hand. A server that a line brought in has no address that a computer knows, so there it is for the server's own console.
 */
export function signInOn(kind: AgentKind, m: Machine, machines: readonly Machine[]): { way: AgentSignInMethod | null; opensOn: Machine | null; command: string } {
  const ways = statusOn(kind, m)?.signIn ?? [];
  const way = ways.find((w) => w.where === "here") ?? ways[0] ?? null;
  const command = `lunafold agent login ${kind}`;
  if (m.kind === "computer") return { way, opensOn: way && canTake(m) ? m : null, command };
  if (byLine(m)) return { way, opensOn: null, command: `docker exec -it lunafold-machine ${command}` };
  const adder = m.device?.addedBy;
  const opensOn = machines.find((x) => x.kind === "computer" && canTake(x) && (adder === undefined ? x.device?.primary === true : x.id === adder)) ?? null;
  return { way, opensOn: way && m.state === "online" ? opensOn : null, command: `${command} --on user@server` };
}

/** The owner pasted a line on its console, so nobody knows an SSH address of it. */
export const byLine = (m: Pick<Machine, "device">): boolean => m.device?.addedVia === "line";

/** Why the hub did not do something for an agent, in one sentence. */
export function agentProblem(e: unknown, kind: AgentKind, m: Pick<Machine, "name"> | null): string {
  const name = agentName(kind);
  const there = m ? `on ${m.name}` : "there";
  if (isApiError(e, "agent_not_signed_in")) return `${name} is not signed in ${there}.`;
  if (isApiError(e, "agent_not_available")) return lackWords(name, there, e.details.reason) ?? `${name} did not start ${there}.`;
  // The new agent reads the conversation in the hub, so its end has to go up first.
  if (isApiError(e, "insufficient_storage")) return `Your hub is full, and ${name} reads the conversation there. Your hub's page under Machines shows what helps.`;
  if (isApiError(e, "open_in_terminal")) return "This session is open in a terminal. Close it there first.";
  if (isApiError(e, "state_unavailable")) return `The newest part of this session is still on ${holderOf(e.details)}.`;
  if (isApiError(e, "laptop_not_present", "machine_unavailable")) return serverLimit(e.details) ?? (m ? `${m.name} is not on now.` : "This machine is not on now.");
  if (isApiError(e, "too_large") && e.details.limitName === "addedAgentsMax") return `You have ${String(e.details.limit)} agents. Remove one first.`;
  if (isApiError(e, "invalid_state")) {
    switch (e.details.state) {
      case "agent_change":
        return "Another agent is going on already. Cancel that first.";
      case "in_use":
        return `A session of ${name} is still running. Stop it first.`;
    }
  }
  return describeError(e);
}

/** The `details.reason` of `agent_not_available`; null for one that says nothing. */
function lackWords(name: string, there: string, reason: unknown): string | null {
  switch (reason) {
    case "not_added":
      return removedWords(name);
    case "device_outdated":
      return `Update Lunafold ${there} first.`;
    case "installing":
      return `${name} is still being installed ${there}.`;
    case "unsupported":
      return `${name} does not run ${there}.`;
    default:
      return null;
  }
}

/** Today's limit on servers is his own, and no server that went away. */
const serverLimit = (details: ErrorBody["details"]): string | null => (details?.reason === "budget_exceeded" ? pausedWords("budget_exceeded").line : null);

// -- another agent goes on (handoff.md §13) ----------------------------------------------------------------

/**
 * Whether an agent can go on with a session on its machine now, and what happens there first or is in the way. `lacks`: how
 * the agent stands there, where that is in the way. Remote text.
 */
export function goesOnAt(agent: AgentKind, m: Machine | null): { can: boolean; line: string | null; lacks: Standing | null } {
  if (!m) return { can: true, line: null, lacks: null };
  const name = agentName(agent);
  const is = `${m.name} ${awayWords(m.state)}.`;
  if (!canTake(m)) return { can: false, line: `${is} ${(m.power && startHelp(m.power)) ?? `${name} can go on there once it is back.`}`, lacks: null };
  const standing = standingOf(agent, m);
  if (standing !== "ready" && !installsFirst(agent, m)) return { can: false, line: standingWords(agent, m, `on ${m.name}`), lacks: standing };
  return { can: true, line: m.state === "online" ? null : `${is} ${startsFirst(agent, m) ?? onceOn(name, m)}`, lacks: null };
}

const COMES: Partial<Record<Machine["state"], string>> = { stopping: "on again", offline: "back" };
const onceOn = (name: string, m: Machine): string => `${name} goes on once it is ${COMES[m.state] ?? "on"}.`;

/**
 * Another agent goes on with the conversation. Until it has answered the session is this agent's, and says what goes on
 * (`agentChange`). `key` is one for one choice, however often it is sent. `confirm` is the owner's unlock right after the
 * tap, for a server that this starts.
 */
export async function setAgent({ sessionId }: Pick<SessionSummary, "sessionId">, agent: AgentKind, when: ChangeAgentRequest["when"], key: string, on: Machine | null = null, confirm?: () => Promise<void>): Promise<void> {
  const res = await withStepUp(() => sessionsApi.changeAgent(sessionId, { idempotencyKey: key, agent, when }), {
    reason: `Start ${escapeRemote(on?.name ?? "your server")}`,
    confirm,
    precheck: on !== null && startsFor(on),
  });
  if ("session" in res) app.set((s) => ({ sessions: applySessionsChanged(s.sessions, [res.session], []) }));
}

/**
 * What a change of the agent says of itself while it waits, runs or has failed (stream.md §7.1); null for nothing. `on`: the
 * machine it goes on at. The box itself has the Start of a server that is off (Composer.tsx). Remote text.
 */
export function changeWords(s: Pick<SessionSummary, "agent" | "agentChange" | "pausedReason" | "state"> & Partial<SessionSummary>, on: Machine | null = null): { line: string; failed: boolean } | null {
  const { agentChange: change } = s;
  if (!change) return null;
  const [name, stays] = [agentName(change.agent), `${agentName(s.agent)} stays until it answers.`];
  const says = (line: string) => ({ line, failed: false });
  if (change.state === "failed") return { line: `${notGoingOn(name, change.error)} ${agentName(s.agent)} is still here.`, failed: true };
  if (change.state === "waiting") {
    if (s.pausedReason === "trust_needed") return says(`${name} goes on once you trust this folder.`);
    if (isTurnRunning(s)) return says(`${name} goes on when this reply ends.`);
    if (on?.kind === "server" && on.state !== "online") {
      const help = on.power && startHelp(on.power);
      return says(`${on.name} ${awayWords(on.state)}. ${onceOn(name, on)}${help ? ` ${help}` : ""}`);
    }
    if (on && standingOf(change.agent, on) === "installing") return says(`${standingWords(change.agent, on, `on ${on.name}`)} ${stays}`);
  }
  // Its message waits for the project: what is said of that stands with it (environment.md §10.1).
  return says(change.project ? `${name} starts once the project is ready. ${stays}` : `${name} is starting. ${stays}`);
}

/** Why the change to an agent failed, in one sentence. Remote text. */
function notGoingOn(name: string, error: NonNullable<SessionSummary["agentChange"]>["error"]): string {
  const no = `${name} could not start`;
  switch (error?.code) {
    case "agent_auth_missing":
    case "agent_auth_failed":
    case "agent_not_signed_in":
      return `${name} is not signed in there.`;
    case "agent_not_available":
    case "agent_install_failed":
      return lackWords(name, "there", error.details?.reason) ?? `${no} there.`;
    case "laptop_not_present":
    case "machine_unavailable":
      return serverLimit(error.details) ?? `${no}: this session's machine went away.`;
    case "state_unavailable":
      return `${no}: the newest part of this session is still on ${holderOf(error.details)}.`;
    case "insufficient_storage":
      return `${no}: your hub is full, and it reads the conversation there.`;
    case "platform_quota_exceeded":
      return `${no}: Cloudflare's limit for today is reached, and it reads the conversation in your hub.`;
    case "sync_timeout":
      return `${no}: the newest files did not arrive there in time.`;
    default:
      return `${name} did not answer.`;
  }
}

/** Takes a change back that waits or runs: the session goes on as before. */
export async function cancelChange(sessionId: string): Promise<void> {
  const { session } = await sessionsApi.cancelAgent(sessionId);
  app.set((s) => ({ sessions: applySessionsChanged(s.sessions, [session], []) }));
}
