import { useRef } from "react";
import { isApiError } from "../../api/errors.ts";
import { Button } from "../kit.tsx";
import { Question } from "./questions.ts";

// A lower "Keep file history" deletes the older history for good at the router's next hourly prune (config.md §6,
// D-334). The router refuses such a change with what would go, until the same request repeats the new value in
// `confirmHistoryRetentionDays`. The hub's page asks the owner with this dialog and sends that confirmation only when
// the owner chose to delete.

/** What a lower `historyRetentionDays` deletes, as the router's refusal says it. */
export interface HistoryLoss {
  /** The stored and the asked value, in days. */
  from: number;
  to: number;
  /** Records committed before this time go. */
  cutoffAt: number;
  /** Earlier versions, and files and folders that were deleted, older than `cutoffAt`. */
  versions: number;
  deletedPaths: number;
}

export type HistoryAnswer = "delete" | "keep";

/** The refusal `422 invalid_request` with `reason: "confirmation_required"`; null for any other failure. */
export function historyLossOf(e: unknown): HistoryLoss | null {
  if (!isApiError(e, "invalid_request")) return null;
  const d = e.details;
  if (d.field !== "historyRetentionDays" || d.reason !== "confirmation_required") return null;
  const n = (v: unknown) => (typeof v === "number" && Number.isFinite(v) ? v : null);
  const [from, to, cutoffAt, versions] = [n(d.from), n(d.to), n(d.cutoffAt), n(d.versions)];
  if (from === null || to === null || cutoffAt === null || versions === null) return null;
  return { from, to, cutoffAt, versions, deletedPaths: n(d.deletedPaths) ?? 0 };
}

const days = (n: number) => (n === 1 ? "1 day" : `${n} days`);
/** "1,234 earlier versions", the number and its noun on one line: a no-break space between them. */
const count = (n: number, one: string, many: string) => `${n.toLocaleString()}${String.fromCharCode(160)}${n === 1 ? one : many}`;

/** The day the deleted history ends, written out in the browser's language: "December 13, 2026". */
export function cutoffDate(at: number): string {
  return new Date(at).toLocaleDateString(undefined, { year: "numeric", month: "long", day: "numeric" });
}

/**
 * The question before older history is deleted: an alert dialog that names the two values, what goes and from which
 * day, and that it cannot be undone. It opens on the answer that keeps the stored value; that answer, Escape and
 * nothing else close it without deleting. The focus goes back to what opened it, or after "keep" to `keepFocus()`,
 * the field whose change was undone.
 */
export function HistoryLossDialog({ loss, onAnswer, keepFocus }: { loss: HistoryLoss; onAnswer(answer: HistoryAnswer): void; keepFocus?: () => HTMLElement | null }) {
  const kept = useRef(true);
  return (
    <Question
      title={`Keep file history for ${days(loss.to)} instead of ${loss.from}?`}
      keep={`Keep ${days(loss.from)}`}
      keepFocus={() => (kept.current ? (keepFocus?.() ?? null) : null)}
      onClose={() => onAnswer("keep")}
      action={
        <Button
          variant="danger"
          onClick={() => {
            kept.current = false;
            onAnswer("delete");
          }}
        >
          Delete older history
        </Button>
      }
    >
      <p>
        History from before <strong className="whitespace-nowrap">{cutoffDate(loss.cutoffAt)}</strong> is deleted for good within the hour:{" "}
        <strong>{count(loss.versions, "earlier version", "earlier versions")}</strong>
        {loss.deletedPaths > 0 ? (
          <>
            {" "}
            and <strong>{count(loss.deletedPaths, "deleted file", "deleted files")}</strong>
          </>
        ) : null}
        .
      </p>
      <p>This cannot be undone: raising the value later brings nothing back.</p>
    </Question>
  );
}
