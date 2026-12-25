// One row of a list of choices (Pick.tsx). The lists are a download of their own, which comes when the first one opens
// (PickLists.tsx, StartLists.tsx), and so are their rows.

import { useEffect, useRef, useState, type ReactNode } from "react";
import { Check, type LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";
import { PICK_BUTTON, PICK_ROW, usePickClose } from "./Pick.tsx";

/** The row that was pressed shows it for a moment, then the list goes. What was chosen counts from the press on. */
const PRESSED_MS = 140;

/** The gold disc of the one in use. On the narrowest phone it stands closer, so that a model's name keeps its one line. */
function Chosen() {
  return (
    <span aria-hidden="true" data-slot="chosen" className="grid size-[22px] shrink-0 place-items-center rounded-full bg-(--gold) text-(--gold-ink) max-[340px]:-ml-1.5">
      <Check className="size-3.5" strokeWidth={3} />
    </span>
  );
}

/**
 * One line of a Pick: an icon, a name with one short `note` beside it, and at the right a state where it is not the
 * normal one (`aside`) and the gold check of the one in use. With `onPick` the whole line is the button that chooses it
 * and closes the list; without it the line only says something, in a quieter colour.
 */
export function PickRow({
  icon: Icon,
  mark,
  title,
  note,
  line,
  aside,
  current = false,
  disabled = false,
  onPick,
  children,
  slot = "pick-row",
}: {
  icon?: LucideIcon;
  /** Something else in the icon's place. */
  mark?: ReactNode;
  title: ReactNode;
  note?: ReactNode;
  /** A second line, where the name and the note do not say enough. */
  line?: ReactNode;
  aside?: ReactNode;
  current?: boolean;
  disabled?: boolean;
  onPick?: () => void;
  children?: ReactNode;
  slot?: string;
}) {
  const close = usePickClose();
  const [pressed, setPressed] = useState(false);
  const leaving = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(leaving.current), []);
  // Quieter than the name in whatever colour the row has: its own, the muted one, or white while it is pressed.
  const quiet = onPick || current ? "opacity-75" : "";
  const inside = (
    <>
      {Icon ? <Icon aria-hidden="true" strokeWidth={1.8} className="size-[22px] shrink-0 opacity-75" /> : mark}
      <span className="min-w-0 flex-1">
        <span className="flex min-w-0 items-baseline gap-2.5 max-[340px]:gap-2">
          {/* A long name takes a second line: it stands whole here, whatever a place with less room does. */}
          <span className="line-clamp-2 min-w-0 type-row font-semibold [overflow-wrap:anywhere]">{title}</span>
          {note ? <span className={cn("shrink-0 type-quiet", quiet)}>{note}</span> : null}
        </span>
        {line ? <span className={cn("mt-0.5 block type-label leading-[18px] text-pretty", quiet)}>{line}</span> : null}
      </span>
      {aside ? <span className="flex shrink-0 items-center gap-1.5 type-quiet text-muted-foreground [&>svg]:size-[15px]">{aside}</span> : null}
      {current ? <Chosen /> : null}
      {children ? <span className="shrink-0">{children}</span> : null}
    </>
  );
  if (!onPick) {
    return (
      <div data-slot={slot} aria-current={current || undefined} className={cn(PICK_ROW, !current && "text-muted-foreground")}>
        {inside}
      </div>
    );
  }
  const pick = () => {
    if (leaving.current !== undefined) return;
    // The one in use already has nothing to show: the list just goes. Any other is the one in use from here on.
    setPressed(!current);
    leaving.current = setTimeout(close, current ? 0 : PRESSED_MS);
    onPick();
  };
  return (
    <button
      type="button"
      data-slot={slot}
      data-pick-row
      data-pressed={pressed || undefined}
      aria-pressed={current}
      disabled={disabled}
      onClick={pick}
      className={cn(PICK_ROW, PICK_BUTTON, "data-pressed:bg-primary data-pressed:text-primary-foreground data-pressed:ring-[2.5px] data-pressed:ring-(--gold)")}
    >
      {inside}
    </button>
  );
}
