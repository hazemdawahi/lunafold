import { useEffect, useState, type ReactNode } from "react";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app, type AppState } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import "../../look.css";
import { Pick } from "./Pick.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// The bar: what a session runs with, a small word over each value and a thin line between them. It stands on New
// session (Project, Agent, Machine, Model), at the top of a project, and in the top bar of a session. A field with a list
// opens it; one without is a quiet label, never a button that does nothing. A value that has just changed is gold for
// some seconds, whoever changed it.

/** `square` stands two by two on a narrow page, for four fields; `fit` makes each as wide as its value. */
export function Bar({ label, square = false, fit = false, slot = "bar", className, children }: { label: string; square?: boolean; fit?: boolean; slot?: string; className?: string; children: ReactNode }) {
  return (
    <div role="group" aria-label={label} data-slot={slot} data-square={square || undefined} data-fit={fit || undefined} className={cn("lf-bar", className)}>
      {children}
    </div>
  );
}

const GONE_AFTER_MS = 240;
const NEW_FOR_MS = 7000;

/** The page shows the hub's own answer: no copy of last time (state/remember.ts), and no half of an answer. */
const heard = (s: AppState): boolean => s.status !== null && s.sessionsLoaded && !s.stale;

/** A long name takes a second line (look.css): a number stays with its word then, and what is in brackets together. */
const holds = (name: string): string => name.replace(/ (?=\d)|(?<=\([^)]*) /g, "\u00a0");

/**
 * The value of a field. Another one takes its place with a small move, and is gold until it is no news any more. Only a
 * value of the hub's own that follows another such is news: where the page first showed what it remembered, or a status
 * before its sessions, the true value just stands there, as nobody changed anything.
 */
function Value({ text }: { text: string }) {
  const live = useStore(app, heard);
  const [now, setNow] = useState<{ text: string; was: string | null; fresh: boolean; live: boolean }>({ text, was: null, fresh: false, live });
  // Set while it renders, so that no frame shows the new word in the old one's place.
  if (now.text !== text) setNow(now.live && live ? { text, was: now.text, fresh: true, live } : { text, was: null, fresh: false, live });
  else if (now.live !== live) setNow({ ...now, live });
  useEffect(() => {
    if (!now.fresh) return;
    const timers = [setTimeout(() => setNow((n) => ({ ...n, was: null })), GONE_AFTER_MS), setTimeout(() => setNow((n) => ({ ...n, fresh: false })), NEW_FOR_MS)];
    return () => timers.forEach(clearTimeout);
  }, [now.text, now.fresh]);
  return (
    <span data-slot="field-value" className="lf-value type-row font-semibold">
      {now.was !== null ? (
        <span key={`was ${now.was}`} aria-hidden="true" data-gone>
          <RemoteText text={holds(now.was)} />
        </span>
      ) : null}
      <span key={now.text} data-new={now.fresh || undefined}>
        <RemoteText text={holds(now.text)} />
      </span>
    </span>
  );
}

/** Label and value stand at one height in every field of a bar, also beside a name that takes two lines. */
const FIELD = "flex min-h-14 w-full min-w-0 flex-col rounded-2xl px-3.5 py-[7.5px] text-left md:py-2";

export function BarField({
  label,
  value,
  none = "None yet",
  waiting = false,
  slot,
  title = label,
  align,
  disabled,
  className,
  children,
}: {
  /** "Machine". */
  label: string;
  /** What it is now: remote text. Null is nothing yet: `none` says so. */
  value: string | null;
  none?: string;
  /** The hub has not said it yet. */
  waiting?: boolean;
  slot?: string;
  /** The title of its list, when that says more than the label. */
  title?: string;
  align?: "start" | "end";
  disabled?: boolean;
  className?: string;
  /** Its list (Pick.tsx). Without one the field only says what it is. */
  children?: ReactNode;
}) {
  const inside = (
    <>
      <span className="block truncate type-label text-muted-foreground">{label}</span>
      <span className="mt-px block min-w-0">
        {waiting ? (
          <span className="flex h-[22px] items-center md:h-[21px]">
            <Skeleton aria-hidden="true" className="h-3 w-20 max-w-full rounded-full bg-(--bone) appear-late" />
          </span>
        ) : value === null ? (
          <span className="block truncate type-row font-semibold text-brand-text">{none}</span>
        ) : (
          <Value text={value} />
        )}
      </span>
    </>
  );
  if (!children || waiting) {
    return (
      <div data-slot="label-chip" data-chip={slot} aria-busy={waiting || undefined} className={cn(FIELD, className)}>
        {inside}
      </div>
    );
  }
  return (
    // Its arrow has its room whatever the padding is.
    <Pick field slot={slot} align={align} disabled={disabled} className={cn(FIELD, className, "pr-8")} name={`${label}: ${value === null ? none : escapeRemote(value)}`} title={title} chip={inside}>
      {children}
    </Pick>
  );
}
