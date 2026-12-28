import type { ReactNode } from "react";
import { ChevronRight } from "lucide-react";
import { PANEL } from "./Ground.tsx";
import { cn } from "@/lib/utils";

// The rows of a list on a panel, without lines between them: a project, a machine, a session. The first screen of both
// sides of the page draws with them, and so do the lists of projects, machines and files.

/** The panel of such a list. */
export const LIST = cn(PANEL, "min-w-0 p-2 @2xl/page:p-2.5");
/** A row: it lights up under a pointer and gives way under a finger, but not when something in it is pressed. */
export const ROW = "relative rounded-2xl press-row hover:bg-accent";
/** The link of a row's name covers the whole row; its ring is drawn inside. */
export const COVER = "outline-none after:absolute after:inset-0 after:rounded-2xl focus-visible:after:ring-[3px] focus-visible:after:ring-ring/60 focus-visible:after:ring-inset";
/** The row of a project or a machine: a mark and a name in one line, and nothing else to press. */
export const HEAD = "relative flex min-h-[46px] items-center gap-3 rounded-2xl px-3 press hover:bg-accent active:bg-accent @2xl/page:min-h-11 @2xl/page:px-[18px]";
/** What stands under a project's name starts where the name does. */
export const UNDER = "pr-3 pl-11 @2xl/page:pr-[18px] @2xl/page:pl-[50px]";
/** The name of a project, a machine. */
export const NAME = "min-w-0 truncate type-title";
/** A second line, a word at the right. */
export const QUIET = "type-quiet text-muted-foreground";

/** The last row of a list: the way to what it does not show. */
export function More({ to, children }: { to: string; children: ReactNode }) {
  return (
    <a href={to} className={cn(UNDER, QUIET, "flex min-h-11 items-center justify-between gap-3 rounded-2xl font-medium outline-none press hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset active:bg-accent")}>
      {children}
      <ChevronRight aria-hidden="true" className="size-4 shrink-0" />
    </a>
  );
}
