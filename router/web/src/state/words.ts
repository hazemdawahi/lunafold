import type { AgentKind, ErrorReason, PausedReason } from "../contract.ts";
import { relativeTime } from "../lib/format.ts";
import { agentName, FIRST_AGENT, isRemoved, removedWords } from "./agents.ts";
import type { Machine } from "./machines.ts";

// The words of the app, in one place: no screen writes its own sentence about a session, a machine, a wait, an empty
// list or a failure. One thing has one name everywhere: a session, a computer, a server, your hub, a project, and a
// machine by its own name. A code of a newer hub gets a plain sentence and is never shown.
//
// A sentence that holds the name of a machine or of a file is remote text in part: draw it with Sentence
// (ui/shared/Lines.tsx), which also sets a command between backticks as code.

/** Gold: it needs you. Violet: it works. Red: it failed. Green: it is there. Muted: nothing to do. ui/shared/Chip.tsx has their colours. */
export type Tone = "gold" | "violet" | "red" | "green" | "muted";

export interface ChipWords {
  text: string;
  tone: Tone;
}

/** What happened, and what the owner can do about it where no button does it. */
export interface Words {
  line: string;
  help?: string;
}

export const plural = (n: number, one: string, many = `${one}s`): string => `${n} ${n === 1 ? one : many}`;

/** The linked folder with its projects: the head of the sidebar's tree, of Home and of Projects. */
export const WORKSPACE = "My workspace";
/** Beside the projects of the first screen: Lunafold keeps files level, and any tool works on them. */
export const OPEN_WITH = "Open with any tool";
/** A linked folder without a project. */
export const putWords = (folder: string | null): string => `What you put into ${folder ?? "your folder"} syncs by itself. A git repository in it shows here as a project.`;
/** Before the first word of the computer that was just set up; `late` once it should have come. */
export const helloWords = (name: string, late: boolean): string => `${name} ${late ? "has not connected yet. The terminal there says what to do." : "is connecting. That takes a few seconds."}`;
/** Under a project that one computer keeps for itself, while the hub has something of it from before. */
export const OLD_COPY = "Your hub still has the old copy.";
/** A server that no project has. */
export const NO_PROJECT_ON = "No projects yet.";

/** Over the text of a new session. */
export const ASK_TO_BUILD = "What would you like to build?";

/** The unlock is the hub's to check. */
export const NO_HUB = "No connection. Unlocking needs your hub.";

// Sessions

export const SESSION_CHIP = {
  idle: { text: "Done", tone: "muted" },
  working: { text: "Working", tone: "violet" },
  needsYou: { text: "Needs you", tone: "gold" },
  moving: { text: "Moving", tone: "violet" },
  changingMode: { text: "Changing mode", tone: "violet" },
  waiting: { text: "Waiting", tone: "muted" },
  error: { text: "Error", tone: "red" },
} satisfies Record<string, ChipWords>;

/** Names for the start and for the middle of a sentence; without a name, what the machine is. */
interface Named {
  machine: string;
  Computer: string;
  computer: string;
  Server: string;
  server: string;
  away: "asleep" | "offline";
  /** "is off", "is starting": of the server. */
  isAway: string;
  signIn: string;
  /** What was refused, for the start of a sentence: a sign-in, or an API key. */
  Refused: string;
  /** The session's agent. Remote text. */
  agent: string;
  /** Whether that is one that he removed. */
  removed: boolean;
}

/** A machine as its words need it: how its agents sign in, where the hub has said so. */
export type At = Pick<Machine, "name" | "kind" | "state"> & Partial<Pick<Machine, "device" | "server">>;

/** The command that gives a server a new API key (machine.md §3.1); null for a machine whose Claude uses none. */
function newKeyCommand(at: At | null, agent: AgentKind): string | null {
  if (agent !== FIRST_AGENT || at?.kind !== "server" || at.device?.agents.find((a) => a.agent === agent)?.kind !== "api_key") return null;
  return at.server && at.server.provider !== "own" ? "lunafold agent auth set" : "lunafold agent auth set --ssh user@server --now";
}

/**
 * How an agent signs in on a machine (agents.md §3.10). Claude's sign-in on a server comes from a computer, or from the
 * server's own console where a line brought it in: that one may have no SSH. On a computer Claude asks for it itself. A
 * server whose Claude uses an API key needs a new key, not a sign-in. Any other agent has its own way, where it runs.
 */
export function signInWords(at: At | null, agent: AgentKind = FIRST_AGENT): string {
  if (agent !== FIRST_AGENT) return `Sign in to ${agentName(agent)} there`;
  if (at?.kind === "computer") return "Run `claude` there and sign in";
  if (at?.device?.addedVia === "line") return `On the server, run \`docker exec -it lunafold-machine lunafold agent login ${agent}\``;
  return `On your computer, run \`${newKeyCommand(at, agent) ?? "lunafold agent login claude --on user@server"}\``;
}

/** "Claude's sign-in on build-box was refused", or its API key; without the full stop. */
export function refusedWords(at: At | null, agent: AgentKind = FIRST_AGENT, name: string = at?.name ?? "the server"): string {
  return newKeyCommand(at, agent) === null ? `${agentName(agent)}'s sign-in on ${name} was refused` : `Anthropic refused the API key on ${name}`;
}

const ANOTHER = "another machine";
const restIsOn = (name: string) => `The newest part of this session is still on ${name}`;

/** The same after a pick that the hub refused: the machine that has it (state/machines.ts `restOn`), and why it does not come. */
export const restWords = (at: At | null): string => `${restIsOn(at?.name ?? ANOTHER)}${at && at.state !== "online" ? `, which ${awayWords(at.state)}` : ""}.`;

/** Why a session waits. A reason the contract gets needs its words here before this compiles. */
const PAUSED: Record<PausedReason, (n: Named) => Words> = {
  laptop_away: (n) => ({ line: `${n.Computer} is ${n.away}. This session waits.` }),
  machine_offline: (n) => ({ line: `${n.Server} ${n.isAway}. This session waits.` }),
  open_in_stale_terminal: (n) => ({ line: `Open in a terminal on ${n.computer}. Close that terminal to go on here.` }),
  trust_needed: (n) => ({ line: `This folder needs your yes. ${n.agent} waits for it.` }),
  agent_not_available: (n) => ({ line: n.removed ? removedWords(n.agent) : `${n.agent} can't start on ${n.server} yet. This session waits.` }),
  budget_exceeded: () => ({ line: "Today's limit on servers is used up.", help: "It starts again at midnight UTC." }),
  agent_auth_missing: (n) => ({ line: `${n.agent} is not signed in on ${n.server}.`, help: `${n.signIn}.` }),
  agent_auth_failed: (n) => ({ line: `${n.Refused}.`, help: `${n.signIn}, then retry.` }),
  state_unavailable: (n) => ({ line: `${restIsOn(n.machine)}.`, help: "Retry once it is online." }),
  space_too_large: (n) => ({ line: `The folder is too big for ${n.server}'s disk.`, help: "Make room there, then retry." }),
  input_timeout: () => ({ line: "A question waited too long and was cancelled.", help: "Send a message to go on, or retry." }),
  machine_not_configured: () => ({ line: "This session needs a server, and none is set up." }),
  machine_start_failed: (n) => ({ line: `${n.Server} did not start.`, help: "Retry starts it again." }),
};

export const PAUSED_REASONS = Object.keys(PAUSED) as PausedReason[];

/** Why a session waits, with the name of the machine it waits for (state/machines.ts `waitsFor`) and of its agent. */
export function pausedWords(reason: string | null, at: At | null = null, agent: AgentKind = FIRST_AGENT): Words {
  const words = (PAUSED as Record<string, ((n: Named) => Words) | undefined>)[reason ?? ""];
  if (!words) return { line: "This session waits." };
  const name = at?.name ?? null;
  return words({
    machine: name ?? ANOTHER,
    Computer: name ?? "Your computer",
    computer: name ?? "your computer",
    Server: name ?? "The server",
    server: name ?? "the server",
    away: at?.state === "offline" ? "offline" : "asleep",
    isAway: at ? awayWords(at.state) : "is offline",
    signIn: signInWords(at, agent),
    Refused: refusedWords(at, agent),
    agent: agentName(agent),
    removed: isRemoved(agent),
  });
}

interface Failed {
  agent: string;
  /** " on build-box", or nothing. */
  on: string;
  /** The machine, for the start of a sentence. */
  Machine: string;
  /** The agent's program, by the name it is installed under. */
  program: string;
}

const ERRORS: Record<ErrorReason, (f: Failed) => string> = {
  resume_failed: (f) => `${f.agent} could not resume the session${f.on}.`,
  session_not_found: (f) => `${f.agent} does not know this session any more.`,
  sync_timeout: () => "The files did not arrive in time for the move.",
  agent_start_failed: (f) => `${f.agent} did not start${f.on}.`,
  agent_crashed: (f) => `${f.agent} crashed${f.on} and could not restart.`,
  install_failed: (f) => `${f.Machine} could not install ${f.program} or its ACP adapter from npm. Retry in a few minutes.`,
  create_failed: () => "The new session could not be created.",
  internal: () => "Something went wrong.",
};

/** What went wrong with a session, with the name of the machine it ran on and of its agent. */
export function errorWords(reason: string | null, name: string | null = null, agent: AgentKind = FIRST_AGENT): string {
  const words = (ERRORS as Record<string, ((f: Failed) => string) | undefined>)[reason ?? ""];
  if (!words) return "This session stopped with an error.";
  return words({ agent: agentName(agent), on: name ? ` on ${name}` : "", Machine: name ?? "The server", program: agent === FIRST_AGENT ? "Claude Code" : agentName(agent) });
}

/** "Moving to Studio MacBook", or "Moves to Studio MacBook when this reply ends." */
export function movingWords(to: string | null, afterReply: boolean): string {
  const there = to ?? "another machine";
  return afterReply ? `Moves to ${there} when this reply ends.` : `Moving to ${there}`;
}

/** "active just now", "active 3 min ago": when a session last did something. */
export function activeWords(lastActivityAt: number, now: number): string {
  // The clock of a list ticks every 30 s: a session active since the last tick was active just now, not "in a moment".
  return `active ${relativeTime(lastActivityAt, Math.max(now, lastActivityAt))}`;
}

// Machines

export function machineChip(m: Pick<Machine, "state">): ChipWords {
  switch (m.state) {
    case "online":
      return { text: "Online", tone: "green" };
    case "asleep":
      return { text: "Asleep", tone: "muted" };
    case "offline":
      return { text: "Offline", tone: "muted" };
    case "starting":
      return { text: "Starting", tone: "violet" };
    case "stopping":
      return { text: "Stopping", tone: "gold" };
    case "off":
      return { text: "Off", tone: "muted" };
    case "failed":
      return { text: "Did not start", tone: "red" };
    case "not_set_up":
      return { text: "Not set up", tone: "muted" };
  }
}

/** What is said of a machine that is not there, after its name: "is asleep", "did not start". */
export function awayWords(state: Machine["state"]): string {
  switch (state) {
    case "asleep":
      return "is asleep";
    case "off":
      return "is off";
    case "starting":
      return "is starting";
    case "stopping":
      return "is stopping";
    case "failed":
      return "did not start";
    case "not_set_up":
      return "is not set up yet";
    default:
      return "is offline";
  }
}

/** "since 18:20" for today, "since Dec 16" before. `locale` is for the tests; the page uses the browser's. */
export function sinceWords(at: number, now: number, locale?: string): string {
  const [then, today] = [new Date(at), new Date(now)];
  const text = then.toDateString() === today.toDateString() ? then.toLocaleTimeString(locale, { timeStyle: "short" }) : then.toLocaleDateString(locale, { month: "short", day: "numeric" });
  return `since ${text}`;
}

export const ON = "On";

/**
 * A machine's state without sessions of our own, in the same word on the first screen, in the list and on its page
 * (D-1066). Its connection says it: a server whose power is on, and that is not there, may still run, and cost. So only
 * its power says "Off". With `now` it says since when, as the list and the page do.
 */
export function stateWords(m: Machine, now?: number, locale?: string): string {
  if (m.state !== "online" && m.state !== "offline" && m.state !== "asleep") return machineChip(m).text;
  if (m.device?.presence === "online") return ON;
  if (m.since === null) return m.kind === "server" ? "Not connected" : "Not seen yet";
  const { text } = machineChip({ state: m.state === "asleep" ? "asleep" : "offline" });
  return now === undefined ? text : `${text} ${sinceWords(m.since, now, locale)}`;
}

const DAY_MS = 86_400_000;

/** Over the words of a message that never left (state/outbox.ts): "You wrote this on Monday. Send it now?" */
export function wroteWords(at: number, now: number, locale?: string): string {
  const [then, today, yesterday] = [new Date(at), new Date(now), new Date(now)];
  yesterday.setDate(yesterday.getDate() - 1);
  const when =
    then.toDateString() === today.toDateString()
      ? `at ${then.toLocaleTimeString(locale, { timeStyle: "short" })}`
      : then.toDateString() === yesterday.toDateString()
        ? "yesterday"
        : `on ${then.toLocaleDateString(locale, now - at < 6 * DAY_MS ? { weekday: "long" } : { month: "short", day: "numeric" })}`;
  return `You wrote this ${when}. Send it now?`;
}

// What an agent asks

const ASKS: Record<string, string> = {
  execute: "to run a command",
  edit: "to change a file",
  delete: "to delete a file",
  move: "to move a file",
  read: "to read a file",
  search: "to search your files",
  fetch: "to open a web page",
};

/** "Claude asks to run a command", by the kind of the tool (ACP `kind`). */
export function askWords(agent: string, kind: string | null | undefined): string {
  return `${agent} asks ${ASKS[kind ?? ""] ?? "to use a tool"}`;
}

// Waiting, offline, empty, failed

/** A wait of more than `webSlowAfterMs` says what is going on (ui/hooks.ts `useSlow`). */
export const WAIT = {
  hub: "Reaching your hub…",
  answer: "Your answer is on its way",
  slow: "Your hub is slow to answer.",
  reply: (machine: string | null) => `Waiting for ${machine ?? "a machine"}…`,
  starting: (machine: string | null) => `Starting ${machine ?? "the server"}…`,
  newSession: (machine: string | null) => (machine ? `Starting on ${machine}…` : "Starting a session…"),
  file: (name: string) => `Waiting for ${name} to reach your hub…`,
  unlock: (unlock: string) => `Waiting for ${unlock}…`,
  mode: "Changing the mode…",
};

/** While nothing has begun yet: the machine that has to take the prompt. */
export const beginWords = (on: Pick<Machine, "name" | "state"> | null): string => (on?.state === "off" || on?.state === "starting" ? WAIT.starting(on.name) : WAIT.reply(on?.name ?? null));

/** The one quiet line while the hub cannot be reached; `at` is when it last answered. */
export function offlineWords(at: number | null, now: number, locale?: string): string {
  if (at === null) return "Offline.";
  const then = new Date(at);
  const time = then.toLocaleTimeString(locale, { timeStyle: "short" });
  const day = then.toDateString() === new Date(now).toDateString() ? "" : `${then.toLocaleDateString(locale, { month: "short", day: "numeric" })}, `;
  return `Offline. This is how it was at ${day}${time}.`;
}

export const EMPTY = {
  sessions: "No sessions yet.",
  sessionsHint: "Or type `claude` in a folder on your computer.",
  needs: "Nothing needs you now.",
  projects: "No projects yet. Each folder where a session runs shows up here.",
  projectSessions: "No sessions in this project yet.",
  folder: "This folder is empty.",
  archived: "No archived sessions.",
  deleted: "No deleted files here.",
  locks: "No file here is in use.",
  computers: "No computer is connected.",
  server: "No server is set up. Sessions wait while your computer sleeps.",
  search: "Nothing here has that name.",
};
