import type { CSSProperties } from "react";
import { cn } from "@/lib/utils";
import "./making.css";

/**
 * The gold line: something is being made here right now. With `done`, from 0 to 1, it goes as far as the work has come
 * and moves when that changes. Without it a short piece goes along; with less motion the whole line stands in half
 * gold. The words beside it say what goes on, so a screen reader hears nothing of the line itself; give it a `label`
 * ("Tests done") where it says more than they do.
 */
export function Making({ done, label, className }: { done?: number; label?: string; className?: string }) {
  const share = done === undefined ? null : Math.min(1, Math.max(0, done));
  const said = label === undefined ? { "aria-hidden": true } : { role: "progressbar", "aria-label": label, "aria-valuemin": 0, "aria-valuemax": 100, "aria-valuenow": share === null ? undefined : Math.round(share * 100) };
  return (
    <span data-slot="making" data-open={share === null || undefined} {...said} style={share === null ? undefined : ({ "--done": share } as CSSProperties)} className={cn("making", className)}>
      <i />
      {share === null ? null : <u />}
    </span>
  );
}
