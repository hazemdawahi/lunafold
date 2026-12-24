import { Waiting } from "./Skeletons.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// What the rows of Rack.tsx look like before they are there. The start has this much of them, and not the rows themselves:
// they come with the screens that show one.

/** What a row says beside its name, and about it. */
export const QUIET_TEXT = "type-quiet text-muted-foreground";

/** A word on its way. */
export const BONE = "max-w-full rounded-full bg-(--bone)";
const NAMES = ["w-36", "w-28", "w-24", "w-32"];
const LINES = ["w-24", "w-40", "w-20", "w-32"];

/**
 * Rows on their way: the same marks, the same height, bars instead of words. `plain` are rows that will have no button,
 * `dated` ones that say two things (more/RowWords.tsx); `className` is for the margins of the Rack that comes.
 */
export function SkeletonRack({ rows = 3, plain = false, dated = false, className }: { rows?: number; plain?: boolean; dated?: boolean; className?: string }) {
  return (
    <Waiting className={className}>
      {Array.from({ length: Math.max(1, rows) }, (_, i) => (
        <div key={i} className={cn("flex items-center gap-4", dated ? "min-h-[88px] @2xl/page:min-h-[76px]" : "min-h-[76px]")}>
          <Skeleton className="size-11 shrink-0 rounded-full bg-(--bone)" />
          <div className="flex min-w-0 flex-1 flex-col gap-2.5 @2xl/page:grid @2xl/page:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)] @2xl/page:items-center @2xl/page:gap-x-4">
            <Skeleton className={cn(BONE, "h-3.5", NAMES[i % NAMES.length])} />
            <Skeleton className={cn(BONE, "h-3", LINES[i % LINES.length])} />
            {dated ? <Skeleton className={cn(BONE, "h-3 w-28 @2xl/page:hidden")} /> : null}
          </div>
          {plain ? null : <div className="hidden w-16 shrink-0 @2xl/page:block" />}
        </div>
      ))}
    </Waiting>
  );
}
