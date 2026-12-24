import type { SessionSummary } from "../../contract.ts";
import { DOT, oneLine } from "../../lib/format.ts";
import type { ProjectView } from "../../state/projects.ts";
import { sessionChip } from "../../state/sessionWords.ts";
import { SESSION_CHIP } from "../../state/words.ts";
import { doneWords } from "../home/words.ts";

/** What goes on in a project, in one line: "2 need you · 1 working", or when a session there was last done. */
export function projectLine(p: Pick<ProjectView, "lastActivityAt">, sessions: readonly SessionSummary[], now: number, locale?: string): string {
  const waiting = sessions.filter((s) => s.state === "error" || sessionChip(s) === SESSION_CHIP.needsYou).length;
  const working = sessions.filter((s) => s.state === "running").length;
  const parts = [waiting > 0 ? oneLine(`${waiting} ${waiting === 1 ? "needs" : "need"} you`) : "", working > 0 ? oneLine(`${working} working`) : ""].filter(Boolean);
  if (parts.length > 0) return parts.join(DOT);
  if (p.lastActivityAt === null) return "No session yet";
  return doneWords(p.lastActivityAt, now, locale);
}
