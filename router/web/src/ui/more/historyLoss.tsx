import { useRef } from "react";
import { AlertDialog as AlertDialogPrimitive } from "radix-ui";
import { isApiError } from "../../api/errors.ts";
import { optionTabInside } from "../focus.ts";
import { Button, focusBack, useOpener } from "../kit.tsx";
import { AlertDialog, AlertDialogDescription, AlertDialogOverlay, AlertDialogPortal, AlertDialogTitle } from "@/components/ui/alert-dialog";
import { cn } from "@/lib/utils";

// A lower "Keep file history" deletes the older history for good at the router's next hourly prune (config.md §6,
// D-334). The router refuses such a change with what would go, until the same request repeats the new value in
// `confirmHistoryRetentionDays`. The settings screen asks the owner with this dialog and sends that confirmation only
// when the owner chose to delete.

/** What a lower `historyRetentionDays` deletes, as the router's refusal says it. */
export interface HistoryLoss {
  /** The stored and the asked value, in days. */
  from: number;
  to: number;
  /** Records committed before this time go. */
  cutoffAt: number;
  /** Earlier versions, and rows of Recently deleted, older than `cutoffAt`. */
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

/** The question and the answer that keeps the stored value. */
export function historyQuestion(loss: HistoryLoss): { title: string; keep: string } {
  return { title: `Keep file history for ${days(loss.to)} instead of ${loss.from}?`, keep: `Keep ${days(loss.from)}` };
}

// The frame of the app's other questions (kit.tsx ChoiceDialog): a sheet from the bottom of a phone, a dialog in the
// middle of a wider window.
const FRAME = cn(
  "fixed inset-x-0 bottom-0 z-50 flex max-h-[88dvh] flex-col rounded-t-3xl border-t bg-popover text-popover-foreground shadow-2xl outline-none",
  "data-[state=open]:animate-in data-[state=open]:duration-300 max-md:data-[state=open]:slide-in-from-bottom",
  "md:top-1/2 md:right-auto md:bottom-auto md:left-1/2 md:max-h-[min(88dvh,46rem)] md:w-[calc(100%-2rem)] md:max-w-md md:-translate-x-1/2 md:-translate-y-1/2 md:rounded-2xl md:border",
  "md:data-[state=open]:duration-200 md:data-[state=open]:fade-in-0 md:data-[state=open]:zoom-in-95",
);

/**
 * The question before older history is deleted: an alert dialog that names the two values, what goes and from which
 * day, and that it cannot be undone. It opens on the answer that keeps the stored value; that answer, Escape and
 * nothing else close it without deleting. The focus goes back to what opened it, or after "keep" to `keepFocus()`,
 * the field whose change was undone.
 */
export function HistoryLossDialog({ loss, onAnswer, keepFocus }: { loss: HistoryLoss; onAnswer(answer: HistoryAnswer): void; keepFocus?: () => HTMLElement | null }) {
  const { opener, frame } = useOpener();
  const answered = useRef<HistoryAnswer>("keep");
  const { title, keep } = historyQuestion(loss);
  return (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open) onAnswer("keep");
      }}
    >
      <AlertDialogPortal>
        <AlertDialogOverlay />
        <AlertDialogPrimitive.Content
          ref={frame}
          data-slot="alert-dialog-content"
          aria-label={title}
          className={FRAME}
          onCloseAutoFocus={(e) => {
            e.preventDefault();
            const field = answered.current === "keep" ? keepFocus?.() : null;
            if (field?.isConnected) field.focus();
            else focusBack(opener);
          }}
          onKeyDownCapture={optionTabInside}
        >
          <div aria-hidden="true" className="mx-auto mt-2.5 h-1.5 w-10 shrink-0 rounded-full bg-foreground/15 md:hidden" />
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-5 pt-4 md:px-6 md:pt-6">
            <AlertDialogTitle className="text-[17px] leading-6 font-semibold tracking-tight">{title}</AlertDialogTitle>
            <AlertDialogDescription asChild>
              <div className="mt-2 text-sm leading-relaxed text-muted-foreground [&_p+p]:mt-2 [&_strong]:font-semibold [&_strong]:text-foreground">
                <p>
                  History from before <strong className="whitespace-nowrap">{cutoffDate(loss.cutoffAt)}</strong> is deleted for good within the hour:{" "}
                  <strong>{count(loss.versions, "earlier version", "earlier versions")}</strong>
                  {loss.deletedPaths > 0 ? (
                    <>
                      {" "}
                      and <strong>{count(loss.deletedPaths, "item", "items")} in Recently deleted</strong>
                    </>
                  ) : null}
                  .
                </p>
                <p>This cannot be undone: raising the value later brings nothing back.</p>
              </div>
            </AlertDialogDescription>
          </div>
          <div data-slot="alert-dialog-footer" className="flex shrink-0 flex-col gap-2 px-5 pt-5 pb-[calc(env(safe-area-inset-bottom)+1.25rem)] md:flex-row-reverse md:px-6 md:pb-6">
            <Button
              variant="destructive"
              onClick={() => {
                answered.current = "delete";
                onAnswer("delete");
              }}
            >
              Delete older history
            </Button>
            <AlertDialogPrimitive.Cancel asChild>
              <Button variant="outline">{keep}</Button>
            </AlertDialogPrimitive.Cancel>
          </div>
        </AlertDialogPrimitive.Content>
      </AlertDialogPortal>
    </AlertDialog>
  );
}
