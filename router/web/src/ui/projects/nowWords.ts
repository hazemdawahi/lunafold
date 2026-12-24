import type { SessionSummary } from "../../contract.ts";
import { sessionChip } from "../../state/sessionWords.ts";
import { SESSION_CHIP } from "../../state/words.ts";
import { goesOn } from "../home/words.ts";
import type { Keep } from "./steady.ts";

// The order of a project's sessions. What a row says about one is Home's (ui/home/words.ts): the same words everywhere.

const newestFirst: Keep = (list) => [...list];

/**
 * Sessions in the order one looks for them: what needs the owner, what works or waits, what was done last. Inside each of
 * the three the newest comes first, or, with `keep`, each row stays where it was seen (steady.ts).
 */
export function inOrder(sessions: readonly SessionSummary[], keep: Keep = newestFirst): SessionSummary[] {
  const rank = (s: SessionSummary) => (sessionChip(s) === SESSION_CHIP.needsYou || s.state === "error" ? 0 : goesOn(s) ? 1 : 2);
  const newest = [...sessions].sort((a, b) => b.lastActivityAt - a.lastActivityAt || a.sessionId.localeCompare(b.sessionId));
  return [0, 1, 2].flatMap((r) =>
    keep(
      newest.filter((s) => rank(s) === r),
      (s) => `${r}:${s.sessionId}`,
    ),
  );
}

/** Of a project's sessions, in their order, what the workspace shows: all that goes on, up to `max`, and up to three rows what was done last. */
export function shortList(inTheirOrder: readonly SessionSummary[], max = 5): SessionSummary[] {
  const going = inTheirOrder.filter(goesOn).length;
  return inTheirOrder.slice(0, Math.min(max, Math.max(going, 3)));
}
