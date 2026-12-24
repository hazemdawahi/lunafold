import type { ReactNode } from "react";
import "../../look.css";
import { cn } from "@/lib/utils";

// What a screen stands on: one calm ground everywhere with a thin light at its top edge, which the shell draws for the
// whole window (shell/AppShell.tsx). What belongs together stands on a panel over it (PANEL). Home and a screen that has
// no list yet begin with one big line and the moon at its end, the app's one ornament (MoonLine).

/**
 * A panel: a dense fill, an edge that catches the light above, a soft shadow. The word before the shadow is for cn():
 * without it the variables pass for a colour, and the shadow of a shadcn part stays beside them.
 */
export const PANEL = "relative z-[1] rounded-(--radius-panel) bg-(--panel) text-foreground shadow-[shadow:var(--edge),var(--lift)]";

/** The thin light at the top edge of the ground, behind everything else in a positioned parent. */
export function Light() {
  return <div aria-hidden="true" data-slot="light" className="lf-light" />;
}

/** The one big line of a screen, its heading, with the moon at its end. */
export function MoonLine({ id, className, children }: { id?: string; className?: string; children: ReactNode }) {
  return (
    <div data-slot="moon-line" className={cn("relative", className)}>
      <h1 id={id} tabIndex={-1} className="lf-line outline-none">
        {children}
      </h1>
      <div aria-hidden="true" data-slot="moon" className="lf-moon" />
    </div>
  );
}
