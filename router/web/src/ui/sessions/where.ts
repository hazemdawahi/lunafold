import type { SessionSummary } from "../../contract.ts";

/**
 * Where a session runs, in words: the machine that holds it now, else the one it was put on (stream.md §7.1 `where`). A
 * session that a terminal on the laptop has open says so, because prompts sent from this page may then have to wait.
 */
export function whereText(s: Pick<SessionSummary, "where" | "attached">): string {
  if (s.where === "cloud") return "Cloud machine";
  if (s.where === "laptop") return s.attached ? "Your laptop, in a terminal" : "Your laptop";
  return "Not on a machine";
}
