import type { SessionDetail, SessionSummary } from "../contract.ts";
import { serverClock } from "../lib/clock.ts";
import type { BlockOf, ViewBlock } from "./chatView.ts";
import { movesAtTurnEnd } from "./sessions.ts";
import { runningWords, stepOf, type ToolBlock } from "./steps.ts";
import type { Working } from "./working.ts";

// What an open session says about itself, from the list, its own detail and its conversation together.

export type OpenSession = SessionSummary & Partial<Pick<SessionDetail, "agentModes">>;

/**
 * The session as the list and its own detail say. The list's word counts while it is as new: what this page has just
 * changed (a title, a move) stands there before the hub has answered, and a session that was open before has its old
 * detail until the next one comes.
 */
export function sessionNow(detail: SessionDetail | null, summary: SessionSummary | null): OpenSession | null {
  if (!detail || !summary) return detail ?? summary;
  return summary.updatedAt >= detail.updatedAt ? { ...summary, agentModes: detail.agentModes } : { ...detail, title: summary.title, archived: summary.archived };
}

/**
 * The hub calls a session that will move after its reply a move already (stream.md §7.1), while the reply goes on. For
 * the line that says what goes on, and for Stop, it runs.
 */
export function asItRuns<S extends SessionSummary>(s: S | null): S | null {
  if (!s || s.state !== "handoff" || !movesAtTurnEnd(s)) return s;
  return { ...s, state: s.pendingInputs > 0 || s.terminalAsk ? "awaiting_permission" : "running" };
}

export interface NowWords {
  /** The running step in words. */
  step: string | null;
  /** It is a command: then the machine it runs on is named too. */
  command: boolean;
  /** When what goes on now began, by this page's clock: the running step, or the turn. */
  since: number | null;
}

export function nowOf(working: Working | null, blocks: readonly ViewBlock[], detail: Pick<SessionDetail, "currentTurn"> | null): NowWords {
  const none: NowWords = { step: null, command: false, since: null };
  if (!working || working.kind === "waiting") return none;
  // The hub's times are by the hub's clock; a live piece has the time at which this page got it.
  const offset = serverClock.offset();
  if (working.kind === "tool") {
    const b = blocks.findLast((x): x is ToolBlock => x.kind === "tool");
    if (!b) return none;
    const step = stepOf(b);
    return { step: runningWords(step), command: step.group === "run", since: b.ts > 0 ? b.ts - (b.call ? offset : 0) : null };
  }
  const turn = detail?.currentTurn?.startedAt;
  return { ...none, since: typeof turn === "number" ? turn - offset : null };
}

/** How far the plan of the running turn is: "3 of 7". Null for a turn without one, and for one that is done. */
export function planOf(blocks: readonly ViewBlock[]): string | null {
  for (let i = blocks.length - 1; i >= 0; i--) {
    const b = blocks[i]!;
    if (b.kind === "user") return null;
    if (b.kind !== "plan") continue;
    const { entries } = b as BlockOf<"plan">;
    const done = entries.filter((e) => e.status === "completed").length;
    return done < entries.length ? `${done} of ${entries.length}` : null;
  }
  return null;
}
