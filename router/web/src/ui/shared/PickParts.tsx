import { useId, type ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import { PICK_BUTTON, PICK_ROW } from "./Pick.tsx";
import { cn } from "@/lib/utils";

// What only the longer lists have beside their choices (Pick.tsx).

/** The name of a group of choices in a Pick: an agent over its models. */
export function PickGroup({ icon: Icon, title, note, children }: { icon?: LucideIcon; title: ReactNode; note?: ReactNode; children: ReactNode }) {
  const id = useId();
  return (
    <div role="group" aria-labelledby={id} className="flex min-w-0 flex-col not-first:mt-1.5">
      <p id={id} className="flex min-w-0 items-center gap-2 px-3 pt-1.5 pb-0.5 text-[13px] leading-5 font-semibold text-muted-foreground">
        {Icon ? <Icon aria-hidden="true" className="size-4 shrink-0" /> : null}
        <span className="min-w-0 truncate">{title}</span>
        {note ? <span className="shrink-0 font-normal">{note}</span> : null}
      </p>
      {children}
    </div>
  );
}

/** A row that leads on instead of choosing, quieter than the others: "Another folder", "Connect a machine". */
export function PickMore({ icon: Icon, after: After, href, onClick, slot, children }: { icon: LucideIcon; /** At the right: where it leads. */ after?: LucideIcon; href?: string; onClick?: () => void; slot?: string; children: ReactNode }) {
  const look = cn(PICK_ROW, PICK_BUTTON, "type-row font-medium text-muted-foreground");
  const inside = (
    <>
      <Icon aria-hidden="true" strokeWidth={1.8} className="size-[22px] shrink-0" />
      <span className="min-w-0 flex-1 truncate">{children}</span>
      {After ? <After aria-hidden="true" className="size-4 shrink-0" /> : null}
    </>
  );
  return href ? (
    <a href={href} data-slot={slot} data-pick-row className={look}>
      {inside}
    </a>
  ) : (
    <button type="button" data-slot={slot} data-pick-row onClick={onClick} className={look}>
      {inside}
    </button>
  );
}
