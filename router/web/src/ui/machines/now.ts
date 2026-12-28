import type { ServerAdd, SessionSummary } from "../../contract.ts";
import { addWords } from "../../state/adds.ts";
import { machineOf, works, type Machine } from "../../state/machines.ts";
import { sessionTitle } from "../../state/sessions.ts";
import { sessionChip } from "../../state/sessionWords.ts";
import { withSessions } from "../../state/side.ts";
import { SESSION_CHIP, sinceWords, stateWords } from "../../state/words.ts";
import { startingWords } from "../../state/startWords.ts";
import { backWords, comesBack } from "./restore.ts";

// What a machine does now, in one line. Its state is said only when it is not the normal one: a machine that is there
// says what it works on, or that it is ready.

export interface Now {
  /** Remote text in part: a session's title, a time. */
  text: string;
  /** What of it waits for the owner, said after the text: "needs you", "2 need you". */
  needs: string | null;
  /** Something is being made there right now, or it is on its way up. */
  making: boolean;
  /** It is not there: its name steps back. */
  away: boolean;
  asleep: boolean;
  failed: boolean;
  /** Its text is never cut: where it has no room on one line, it takes two. */
  wraps?: boolean;
}

/** As a session's row says "Needs you" on Home and on the machine's page: one that asks, and one that stopped. */
export const waitsForOwner = (s: SessionSummary) => s.state === "error" || sessionChip(s) === SESSION_CHIP.needsYou;
/** What a machine's line counts: what works there, and what stopped there and waits for the owner. */
const counts = (s: SessionSummary) => !s.archived && (works(s) || waitsForOwner(s));

function byMachine(sessions: readonly SessionSummary[], machines: readonly Machine[], pick: (s: SessionSummary) => boolean): ReadonlyMap<string, SessionSummary[]> {
  const out = new Map<string, SessionSummary[]>();
  for (const s of sessions) {
    if (!pick(s)) continue;
    const on = machineOf(s, machines);
    if (on) out.set(on.id, [...(out.get(on.id) ?? []), s]);
  }
  return out;
}

/** The sessions that work on each machine right now, by the machine's id, the last active first: a stop would cut them. */
export function workByMachine(sessions: readonly SessionSummary[], machines: readonly Machine[]): ReadonlyMap<string, SessionSummary[]> {
  return byMachine(sessions, machines, works);
}

/**
 * The sessions that a machine's line counts, by the machine's id, the last active first: the ones that work there, and
 * the ones that stopped there and wait for the owner. So "2 need you" is the number of rows that say "Needs you" on the
 * machine's page.
 */
export function countedByMachine(sessions: readonly SessionSummary[], machines: readonly Machine[]): ReadonlyMap<string, SessionSummary[]> {
  return byMachine(sessions, machines, counts);
}

const QUIET: Omit<Now, "text"> = { needs: null, making: false, away: false, asleep: false, failed: false };

/** The same line for a new server that is not there yet. */
export const addNow = (a: ServerAdd): Now => ({ ...QUIET, text: addWords(a), making: a.state !== "asks" && a.state !== "stopped", away: a.state === "stopped" });

/**
 * The same for a server of the owner's own: while its power is not simply on, `line` of its card (state/serverPower.ts)
 * says more than the work there does.
 */
export function powerNow(does: Now, m: Machine, line: string | undefined): Now {
  const state = m.power?.state;
  if (line === undefined || state === undefined || state === "on") return does;
  return { ...does, text: line, needs: null, making: state === "starting", failed: state === "not_started" || state === "not_stopped" };
}

/** The same without sessions of our own, for a machine whose connection says it: there is no work to name (state/words.ts). */
function standsNow(m: Machine, now: number, locale?: string): Now {
  const on = m.device?.presence === "online";
  const back = on ? backWords(m.device) : null;
  return { ...QUIET, text: back ?? stateWords(m, now, locale), away: !on, asleep: m.state === "asleep", wraps: back !== null };
}

/** `counted` is what its line counts (countedByMachine). `locale` is for the tests; the page uses the browser's. */
export function nowOf(m: Machine, counted: readonly SessionSummary[], now: number, locale?: string): Now {
  if (!withSessions() && (m.state === "online" || m.state === "offline" || m.state === "asleep")) return standsNow(m, now, locale);
  const since = m.since === null ? "" : ` ${sinceWords(m.since, now, locale)}`;
  switch (m.state) {
    case "asleep":
      return { ...QUIET, text: `Asleep${since}`, away: true, asleep: true };
    case "offline":
      return { ...QUIET, text: m.since === null ? "Not seen yet" : `Offline${since}`, away: true };
    case "off":
      return { ...QUIET, text: "Off", away: true };
    case "not_set_up":
      return { ...QUIET, text: "Not set up", away: true };
    case "starting": {
      const failed = Boolean(m.server?.retry);
      return { ...QUIET, text: startingWords(m.server, now), making: !failed, failed };
    }
    case "stopping":
      // Within half a minute, whatever works there: a reply that is cut goes on later (contracts/modes.md §8).
      return { ...QUIET, text: "Stopping" };
    case "failed":
      return { ...QUIET, text: "Did not start", failed: true };
    case "online": {
      const back = backWords(m.device);
      if (back && (counted.length === 0 || (comesBack(m.device) && !counted.some(waitsForOwner)))) return { ...QUIET, text: back, wraps: true };
      if (counted.length === 0) return { ...QUIET, text: "Ready" };
      const waiting = counted.filter(waitsForOwner).length;
      const making = counted.some((s) => s.state === "running");
      if (counted.length === 1) return { ...QUIET, text: sessionTitle(counted[0]!), needs: waiting > 0 ? "needs you" : null, making };
      const all = `${counted.length} sessions`;
      return waiting === 0 ? { ...QUIET, text: all, making } : { ...QUIET, text: `${all},`, needs: `${waiting} ${waiting === 1 ? "needs" : "need"} you`, making };
    }
  }
}
