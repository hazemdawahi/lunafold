import { cn } from "@/lib/utils";

// How the lists of Projects and of a project's files are drawn: a name, a quiet second line, and nothing else. No tile,
// no line between rows and no chip: space keeps them apart, and a state is a word, said only when it is not the normal
// one. The projects and their sessions are Home's rows (ui/home/Tree.tsx); the rows of files stand on the same lines.

/** A row's name, a button, a value. */
export const ROW_TEXT = "type-row";
/** The second line of a row. */
export const QUIET = "type-quiet text-muted-foreground";
/** The small word over a value or over a column. */
export const LABEL = "type-label text-muted-foreground";

/** The two sides of a project, in the look of the app's tabs (components/ui/tabs.tsx), and one of them. */
export const TABS = "grid shrink-0 auto-cols-fr grid-flow-col rounded-full bg-(--bar) p-1 shadow-[inset_0_0_0_1px_var(--border)] md:w-64 md:@max-xl/page:w-46";
export const TAB = cn(ROW_TEXT, "flex min-h-11 items-center justify-center rounded-full px-3 font-medium text-muted-foreground aria-[current=page]:bg-accent aria-[current=page]:text-foreground md:min-h-9");

/** A row that is one link or one button: it lights up under the pointer and shows its ring inside. */
export const PRESS_ROW =
  "rounded-2xl outline-none transition-colors duration-(--motion-fast) hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset active:bg-accent";

/** A list whose rows' names start at the edge of the column, while what lights up reaches a little out of it. */
export const ROWS = "-mx-3 flex flex-col @2xl/page:-mx-[18px]";
/** The room at the sides of such a row. */
export const ROW_SIDES = "px-3 @2xl/page:px-[18px]";
/** The machine's name ends a little before the column does: the arrow of one that can be changed hangs in that room. */
export const ARROW_ROOM = "pr-7 @2xl/page:pr-[34px]";

/** A quiet button in a row, or under one: words, with 44 px to a finger. */
export const PLAIN_BUTTON = cn(
  "relative shrink-0 rounded-full px-3 py-1.5 type-quiet font-semibold text-brand-text outline-none press after:absolute after:-inset-x-1 after:-inset-y-1.5 hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/50 aria-disabled:opacity-60",
);
