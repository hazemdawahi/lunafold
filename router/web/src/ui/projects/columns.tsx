import { LABEL, ROW_SIDES } from "./look.ts";
import { cn } from "@/lib/utils";

// The columns of a folder's list, for its rows (ui/files/FolderRows.tsx) and for what stands in their place while they
// are on their way (skeletons.tsx). They show where the list has 672 px, the last one from 700.

/** Room for the icon before a name. */
export const ICON = "w-5 shrink-0";
export const SIZE = "hidden w-[4.5rem] shrink-0 text-right tabular-nums @2xl/page:block";
/** A size ends where the next column would begin: more room between the two. */
export const CHANGED = "ml-4 hidden w-[6.5rem] shrink-0 @2xl/page:block";
export const BY = "hidden w-36 shrink-0 @min-[700px]/page:block";

/** Their names. For the eye only: each row reads well without them. */
export function ColumnNames() {
  return (
    <div aria-hidden="true" data-slot="list-head" className={cn(LABEL, ROW_SIDES, "hidden items-center gap-3 pb-1.5 @2xl/page:flex")}>
      <span className={ICON} />
      <span className="min-w-0 flex-1">Name</span>
      <span className={SIZE}>Size</span>
      <span className={CHANGED}>Changed</span>
      <span className={BY}>Changed by</span>
    </div>
  );
}
