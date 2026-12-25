import type { SessionSummary } from "../contract.ts";
import { agentNext } from "./agents.ts";
import { machineOf, waitsFor, type Machine } from "./machines.ts";
import { continueOn, movingTo, startingOn, startsFor } from "./moves.ts";
import { startHelp } from "./powerState.ts";
import { canRetry, movesAtTurnEnd, needsOwner, pauseNeedsOwner } from "./sessions.ts";
import { activeWords, beginWords, errorWords, movingWords, pausedWords, SESSION_CHIP, WAIT, type ChipWords } from "./words.ts";

// What a row, a card or a header says about one session: its chip, one line with the machine's own name, and the one
// button that helps. The words are in words.ts.

type Stateful = Pick<SessionSummary, "state" | "pendingInputs"> & Partial<Pick<SessionSummary, "pausedReason" | "terminalAsk" | "moveAtTurnEnd" | "switchAtTurnEnd" | "wantedAgentModeId">>;

/** The chip of a session; null for one that is done, unless `idle` asks for the word (a header does, a list does not). */
export function sessionChip(s: Stateful, { idle = false }: { idle?: boolean } = {}): ChipWords | null {
  const pausedReason = s.pausedReason ?? null;
  if (needsOwner({ pendingInputs: s.pendingInputs, pausedReason, terminalAsk: s.terminalAsk })) return SESSION_CHIP.needsYou;
  switch (s.state) {
    case "idle":
      return idle ? SESSION_CHIP.idle : null;
    case "running":
      return movesAtTurnEnd(s) ? SESSION_CHIP.moving : SESSION_CHIP.working;
    case "awaiting_permission":
      return SESSION_CHIP.needsYou;
    case "handoff":
      // One that gets an agent for the mode the owner picked goes nowhere else (modes.md §6.1).
      return s.wantedAgentModeId ? SESSION_CHIP.changingMode : SESSION_CHIP.moving;
    case "paused":
      return pauseNeedsOwner(pausedReason) ? SESSION_CHIP.needsYou : SESSION_CHIP.waiting;
    case "error":
      return SESSION_CHIP.error;
    default:
      return SESSION_CHIP.waiting; // a state of a newer hub
  }
}

export interface SessionButton {
  does: "move_now" | "continue_on" | "change_limit" | "retry";
  label: string;
  /** Where `continue_on` goes. */
  to?: Machine;
}

export interface SessionWords {
  chip: ChipWords | null;
  /** The machine the session is on, or was on last. */
  on: Machine | null;
  /** What goes on, in one sentence; it holds the machine's name (draw it with Sentence). */
  line: string;
  /** What the owner can do where no button does it. */
  help: string | null;
  /** The error's own message, from the agent or the hub: remote text. */
  detail: string | null;
  button: SessionButton | null;
}

export function sessionWords(s: SessionSummary, machines: readonly Machine[], now: number = Date.now()): SessionWords {
  const on = machineOf(s, machines);
  const words: SessionWords = { chip: sessionChip(s, { idle: true }), on, line: activeWords(s.lastActivityAt, now), help: null, detail: null, button: null };
  // While its reply still runs the hub calls the session's state a move already (stream.md §7.1): it moves once that has ended.
  const waiting = movesAtTurnEnd(s);
  const starts = startingOn(s, machines);
  if (starts && s.wantedAgentModeId) return { ...words, line: WAIT.mode };
  if (starts) return { ...words, chip: SESSION_CHIP.working, line: beginWords(starts) };
  if (waiting || s.state === "handoff") {
    return { ...words, line: movingWords(movingTo(s, machines)?.name ?? null, waiting), button: waiting ? { does: "move_now", label: "Move now" } : null };
  }
  if (s.state === "paused") {
    const at = waitsFor(s, machines);
    const { line, help } = pausedWords(s.pausedReason, at, agentNext(s));
    const next = continueOn(s, machines);
    const power = next && startsFor(next) ? `${next.name} is off and starts first.` : s.pausedReason === "machine_offline" && at?.power ? startHelp(at.power) : null;
    const button: SessionButton | null = next
      ? { does: "continue_on", label: `Continue on ${next.name}`, to: next }
      : canRetry(s)
        ? { does: "retry", label: "Retry" }
        : s.pausedReason === "budget_exceeded"
          ? { does: "change_limit", label: "Change the limit" }
          : null;
    // Its button goes where the rest is: then there is nothing to retry.
    return { ...words, line, help: (next && s.pausedReason === "state_unavailable" ? null : help) ?? power, button };
  }
  if (s.state === "error") return { ...words, line: errorWords(s.errorReason, on?.name ?? null, s.agent), detail: s.errorMessage ?? null, button: { does: "retry", label: "Retry" } };
  return words;
}
