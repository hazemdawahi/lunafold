import { ASK } from "../shared/Ask.tsx";
import { PANEL } from "../shared/Ground.tsx";
import { BONE } from "../shared/RackWaiting.tsx";
import { Shape, Waiting } from "../shared/Skeletons.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// What asks the owner while its words are on their way: the same panel with bars, as high as what most often comes, a
// command with its answers. What is known already, a session's title, stands there as it is.

/** The panel that asks, on Home and on the page of all that needs the owner. */
export const ASK_PANEL = cn(PANEL, ASK, "min-w-0");

const BAR = "bg-(--ask-line)";

/** The words and the answers of the open card: under each other on a phone, the answers in one row where there is room. */
function Bars() {
  return (
    <Waiting className="flex flex-col gap-4 px-5 pt-[18px] pb-5 @2xl/page:px-7 @2xl/page:py-5">
      <div className="flex flex-col">
        <div className="flex h-[1lh] items-center type-quiet">
          <Skeleton className={cn(BAR, "h-2.5 w-3/5 @2xl/page:w-64")} />
        </div>
        {/* "May I run this command on build-box?" takes two lines of a phone. */}
        <div className="mt-[3px] flex h-[2lh] flex-col justify-around type-big @2xl/page:h-[1lh]">
          <Skeleton className={cn(BAR, "h-3.5 w-3/4 @2xl/page:w-80")} />
          <Skeleton className={cn(BAR, "h-3.5 w-2/5 @2xl/page:hidden")} />
        </div>
        <Skeleton className="mt-2.5 h-11 w-full rounded-xl bg-(--ask-deep)" />
        <div className="mt-2 flex h-[1lh] items-center type-quiet">
          <Skeleton className={cn(BAR, "h-2.5 w-1/2 @2xl/page:w-52")} />
        </div>
      </div>
      {/* "Yes", "No", "Yes, and don't ask again for npm test commands". */}
      <div className="flex flex-wrap gap-2.5 @2xl/page:gap-2">
        <Skeleton className={cn(BAR, "h-12 flex-1 md:h-11 @2xl/page:w-23 @2xl/page:flex-none")} />
        <Skeleton className={cn(BAR, "h-12 flex-1 md:h-11 @2xl/page:w-23 @2xl/page:flex-none")} />
        <Skeleton className={cn(BAR, "h-15 basis-full @2xl/page:h-11 @2xl/page:basis-96")} />
      </div>
    </Waiting>
  );
}

/** The open card of a session whose request is on its way. */
export function AskComing({ id, title }: { id: string; title: string }) {
  return (
    <div data-slot="need-open">
      <h3 id={id} tabIndex={-1} className="sr-only">
        {title}
      </h3>
      <Bars />
    </div>
  );
}

/** The room that all the cards of the first screen had last time, as one quiet panel: how many there are now nobody knows yet. */
export function AsksRoom({ height }: { height: number }) {
  return (
    <div data-slot="asks-room" className={cn(ASK_PANEL, "overflow-hidden")} style={{ height }}>
      <Bars />
    </div>
  );
}

/** The whole panel, for as many as needed the owner last time: the first is open, the others are a line each. */
export function SkeletonAsk({ count, max = Infinity }: { count: number; max?: number }) {
  const lines = Math.min(8, max, count) - 1;
  return (
    <div className={ASK_PANEL}>
      <Bars />
      {Array.from({ length: Math.max(0, lines) }, (_, i) => (
        <Shape key={i} className="mx-5 flex h-[60px] flex-col justify-center gap-2.5 border-t border-(--ask-line) last:h-16 last:pb-1 @2xl/page:last:h-[52px] @2xl/page:last:pb-0 @2xl/page:mx-7 @2xl/page:h-[52px] @2xl/page:flex-row @2xl/page:items-center @2xl/page:justify-start @2xl/page:gap-3">
          <Skeleton className={cn(BAR, "h-3 w-1/2 @2xl/page:w-52")} />
          <Skeleton className={cn(BAR, "h-2.5 w-2/5 @2xl/page:w-36")} />
        </Shape>
      ))}
      {count > max ? (
        <Shape className="mx-5 flex h-[52px] items-center border-t border-(--ask-line) @2xl/page:mx-7">
          <Skeleton className={cn(BAR, "h-3 w-16")} />
        </Shape>
      ) : null}
    </div>
  );
}

/** The panel of the jobs (ui/jobs/JobList.tsx). */
export const JOBS_PANEL = cn(PANEL, "min-w-0 p-2 @2xl/page:p-2.5");

/** The jobs while their list is on its way, with the room for as many as there were last time: three lines, and one for the rest. */
export function SkeletonJobs({ count }: { count: number }) {
  return (
    <div data-slot="home-jobs-coming" data-part="jobs" className={JOBS_PANEL}>
      <Waiting>
        {Array.from({ length: Math.min(3, count) }, (_, i) => (
          <div key={i} className="flex h-18 items-center gap-4 px-2">
            <Skeleton className="size-11 shrink-0 rounded-full bg-(--bone)" />
            <div className="flex min-w-0 flex-1 flex-col gap-2.5">
              <Skeleton className={cn(BONE, "h-3.5 w-36")} />
              <Skeleton className={cn(BONE, "h-3 w-44")} />
            </div>
          </div>
        ))}
        {count > 3 ? <div className="h-11" /> : null}
      </Waiting>
    </div>
  );
}
