import type { LucideIcon } from "lucide-react";
import { FOCUS } from "./Page.tsx";
import { cn } from "@/lib/utils";

/** A choice between a few values that are all in view: one of the buttons is pressed. */
export function Segmented<T extends string>({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: T;
  options: ReadonlyArray<{ id: T; label: string; icon?: LucideIcon }>;
  onChange: (id: T) => void;
}) {
  return (
    <div role="group" aria-label={label} data-slot="segmented" className="grid auto-cols-fr grid-flow-col rounded-full bg-(--bar) p-1 shadow-[inset_0_0_0_1px_var(--border)]">
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          aria-pressed={value === o.id}
          onClick={() => onChange(o.id)}
          className={cn(
            "flex min-h-11 min-w-0 items-center justify-center gap-2 rounded-full px-2 type-row font-medium text-muted-foreground press hover:text-foreground aria-pressed:bg-accent aria-pressed:text-foreground md:min-h-9",
            FOCUS,
          )}
        >
          {o.icon ? <o.icon aria-hidden="true" className="size-[18px] shrink-0" strokeWidth={1.8} /> : null}
          <span className="truncate">{o.label}</span>
        </button>
      ))}
    </div>
  );
}
