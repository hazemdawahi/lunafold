import type { ReactNode } from "react";
import type { DiffRow } from "../../state/diff.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { cn } from "@/lib/utils";

// A line of a change says without its colour what became of it, on Home (RequestWords.tsx), in a session
// (sessions/Diff.tsx) and between two versions of a file (files/Compare.tsx): a sign for the eye, and the element for a
// screen reader.

/** What stands before a line; a line that stays has nothing. */
export const SIGN: Partial<Record<DiffRow["kind"], string>> = { added: "+", removed: "−" };

/** The words of a line that went, came or stayed. */
export function Changed({ kind, className, children }: { kind: DiffRow["kind"]; className?: string; children: ReactNode }) {
  const As = kind === "removed" ? "del" : kind === "added" ? "ins" : "span";
  return <As className={className}>{children}</As>;
}

/** The ground of a box with lines of text in it, and how its words break: none is cut. */
export const BOX_GROUND = "rounded-xl border bg-muted";
export const BOX_WORDS = "whitespace-pre-wrap [overflow-wrap:anywhere]";

const LOOK: Partial<Record<DiffRow["kind"], string>> = {
  added: "bg-(--added-bg) [--mark:color-mix(in_srgb,var(--added)_30%,transparent)]",
  removed: "bg-(--removed-bg) [--mark:var(--removed-mark)]",
};

/** A line with the words marked that its other version has not. */
function Marked({ text, marks }: Pick<DiffRow, "text" | "marks">) {
  if (!marks) return <RemoteText text={text} />;
  const ends = [0, ...marks.flat(), text.length];
  return ends.slice(1).map((to, i) => {
    const part = <RemoteText key={i} text={text.slice(ends[i], to)} />;
    return i % 2 === 0 ? part : <mark key={i} className="rounded-[3px] bg-(--mark) text-inherit">{part}</mark>;
  });
}

/** The sign of a line, in its colour. */
export function Sign({ kind }: { kind: DiffRow["kind"] }) {
  return (
    <span aria-hidden="true" className={cn("w-2 shrink-0 select-none", kind === "added" ? "text-(--added)" : "text-(--removed)")}>
      {SIGN[kind]}
    </span>
  );
}

/** One line in such a box, as wide as it. */
export function ChangedLine({ row }: { row: DiffRow }) {
  return (
    <div data-kind={row.kind} className={cn("flex min-h-[22px] gap-2 px-3.5", LOOK[row.kind])}>
      <Sign kind={row.kind} />
      <Changed kind={row.kind} className={cn(BOX_WORDS, "min-w-0 flex-1 no-underline")}>
        <Marked text={row.text} marks={row.marks} />
      </Changed>
    </div>
  );
}
