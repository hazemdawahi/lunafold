import { Laptop } from "lucide-react";
import type { AgentKind, Device, SessionSummary } from "../../contract.ts";
import { relativeTime } from "../../lib/format.ts";
import { machineOf, waitsFor, type Machine } from "../../state/machines.ts";
import { movingTo, startingOn } from "../../state/moves.ts";
import { movesAtTurnEnd } from "../../state/sessions.ts";
import { sessionChip } from "../../state/sessionWords.ts";
import { askWords, machineChip, movingWords, plural, SESSION_CHIP, sinceWords } from "../../state/words.ts";
import { machineIcon } from "../shared/machineIcon.ts";

// What Home says about a session, a machine and a request, in a few words each. A state is said only where it is not the
// ordinary one: a machine that is there and has nothing to do says nothing.

/**
 * What to type on this computer to start an agent that is there: each agent's command is the hub's word for it, which a
 * test holds to the profiles. One that is signed in comes first. Null when the computer says that it has none, and ""
 * while it has said nothing about that.
 */
export function agentThere(d: Pick<Device, "agents">): AgentKind | null {
  if (d.agents.length === 0) return "";
  return (d.agents.find((a) => a.ok) ?? d.agents.find((a) => a.cliVersion !== null))?.agent ?? null;
}

/** "a", "a or b", "a, b or c". */
export const or = (names: readonly string[]): string => (names.length < 2 ? names.join() : `${names.slice(0, -1).join(", ")} or ${names.at(-1)}`);

const MINUTE = 60_000;
const MONTH = 30 * 24 * 60 * MINUTE;

/** "Done just now", "Done at 16:20", "Done yesterday", "Done 5 d ago", "Done Nov 3". `locale` is for the tests. */
export function doneWords(at: number, now: number, locale?: string): string {
  if (now - at < MINUTE) return "Done just now";
  const [then, today, yesterday] = [new Date(at), new Date(now), new Date(now)];
  yesterday.setDate(yesterday.getDate() - 1);
  if (then.toDateString() === today.toDateString()) return `Done at ${then.toLocaleTimeString(locale, { timeStyle: "short" })}`;
  if (then.toDateString() === yesterday.toDateString()) return "Done yesterday";
  if (now - at < MONTH) return `Done ${relativeTime(at, now)}`;
  return `Done ${then.toLocaleDateString(locale, { month: "short", day: "numeric", ...(then.getFullYear() === today.getFullYear() ? {} : { year: "numeric" }) })}`;
}

export interface NowWords {
  text: string;
  /** It waits for the owner: the words are violet. */
  needsYou: boolean;
  /** Something is being made there right now: the gold line goes along. */
  making: boolean;
}

/** Whether a session goes on: it works, waits or needs the owner. The others are done. */
export const goesOn = (s: Pick<SessionSummary, "state" | "pendingInputs">): boolean => s.state !== "idle" || s.pendingInputs > 0;

/** What a session does now, on its row. The names of machines in it are remote text. */
export function nowWords(s: SessionSummary, machines: readonly Machine[], now: number): NowWords {
  const say = (text: string, more: Partial<NowWords> = {}): NowWords => ({ text, needsYou: false, making: false, ...more });
  if (s.state === "error" || sessionChip(s) === SESSION_CHIP.needsYou) return say(SESSION_CHIP.needsYou.text, { needsYou: true });
  const inTerminal = s.where === "laptop" && s.attached !== null;
  // The hub calls it a move already while the reply still runs.
  if (movesAtTurnEnd(s)) {
    const to = movingTo(s, machines);
    return say(to ? `Moves to ${to.name} after this reply` : "Moves after this reply", { making: true });
  }
  switch (s.state) {
    case "running":
      return say(inTerminal ? "Working in a terminal" : SESSION_CHIP.working.text, { making: true });
    case "handoff":
      // Its machine starts its agent for the next prompt: nothing moves.
      if (startingOn(s, machines)) return say(SESSION_CHIP.working.text, { making: true });
      return say(movingWords(movingTo(s, machines)?.name ?? null, false), { making: true });
    case "paused": {
      if (s.pausedReason === "open_in_stale_terminal") return say("Open in a terminal");
      const machine = waitsFor(s, machines);
      if (!machine) return say(SESSION_CHIP.waiting.text);
      // The row names the machine it is on: "it" is that one.
      if (machine.id !== machineOf(s, machines)?.id) return say(`Waits for ${machine.name}`);
      return say(machine.state === "asleep" ? "Waits until it wakes" : machine.state === "online" ? SESSION_CHIP.waiting.text : "Waits until it is back");
    }
    case "idle":
      return say(inTerminal ? "Open in a terminal" : doneWords(s.lastActivityAt, now));
    default:
      return say(SESSION_CHIP.waiting.text); // a state of a newer hub
  }
}

/** What is to say about a machine beside its name: "3 sessions", "Asleep since 18:20"; null for one that is simply there. */
export function machineNow(m: Machine, now: number, locale?: string): string | null {
  const { text } = machineChip(m);
  if (m.state === "online") return m.sessions > 0 ? plural(m.sessions, "session") : null;
  if ((m.state === "asleep" || m.state === "offline") && m.since !== null) return `${text} ${sinceWords(m.since, now, locale)}`;
  return text;
}

const MAY: Record<string, string> = {
  execute: "run this command",
  edit: "change this file",
  write: "write this file",
  delete: "delete this file",
  move: "move this file",
  read: "read this file",
  search: "search your files",
  fetch: "open this web page",
  plan: "start with this plan",
  enter_plan: "make a plan first",
};

/** "May I run this command on build-box?": what a request asks, by its kind (ACP `kind`, or a closer one of state/asked.ts), and where. */
export function mayWords(kind: string | null | undefined, on: string | null): string {
  return `May I ${MAY[kind ?? ""] ?? "use this tool"}${on ? ` on ${on}` : ""}?`;
}

const ASKS: Record<string, string> = {
  write: "to write a file",
  plan: "to start with its plan",
  enter_plan: "to make a plan first",
};

/** "Claude asks to run a command": the line of a card that is closed. */
export function asksWords(agent: string, kind: string | null): string {
  return kind !== null && ASKS[kind] ? `${agent} asks ${ASKS[kind]}` : askWords(agent, kind);
}

/** What the owner calls the computer that is away: "Your laptop", or its name where there is another one, or where it is none. */
function called(m: Machine | null, machines: readonly Machine[]): { name: string; laptop: boolean } {
  if (!m) return { name: "Your computer", laptop: false };
  const laptop = m.kind === "computer" && machineIcon(m) === Laptop;
  return { name: laptop && machines.filter((x) => x.kind === "computer").length < 2 ? "Your laptop" : m.name, laptop };
}

/** "Your laptop is asleep". */
export function awayWords(m: Machine | null, machines: readonly Machine[]): string {
  return `${called(m, machines).name} is ${m && m.state !== "asleep" ? "offline" : "asleep"}`;
}

/** "This session waits.": for one or more that wait for the same computer. */
export const waitingWords = (sessions: number): string => (sessions === 1 ? "This session waits." : `${sessions} sessions wait.`);

/** What the owner can do when no other machine can go on with it: "Open your laptop, and it goes on." */
export function wakeWords(m: Machine | null, machines: readonly Machine[], sessions: number): string {
  const { name, laptop } = called(m, machines);
  const [it, they] = [name.replace(/^Your /, "your "), sessions === 1 ? "it goes on" : "they go on"];
  if (m && m.state !== "asleep") return `${sessions === 1 ? "It goes on" : "They go on"} once ${it} is back.`;
  return `${laptop ? "Open" : "Wake"} ${it}, and ${they}.`;
}
