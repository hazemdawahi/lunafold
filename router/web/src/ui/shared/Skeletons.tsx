import type { ComponentProps, ReactNode } from "react";
import { useWaited } from "../waited.ts";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// What stands where something is still on its way (shadcn/ui's Skeleton): the real part with bars instead of words, at the
// same place and as high as what comes, so that nothing jumps when it arrives. It takes its room at once and shows itself
// a moment later (index.css `appear-late`), so a fast answer never flashes one. A screen reader hears one word, "Loading".
//
// Widths are fixed by the row's place, never random: the same list looks the same each time. A place has its own shapes
// beside its screens (home/skeletons.tsx, projects/skeletons.tsx, machines/waiting.tsx); here are the common ones.

/** A shape, for the eye only: it shows itself a moment later, or goes on from the one whose place it takes (ui/waited.ts). */
export function Shape({ className, ...props }: ComponentProps<"div">) {
  return <div ref={useWaited<HTMLDivElement>()} aria-hidden="true" className={cn("appear-late", className)} {...props} />;
}

/** The region that is on its way. */
export function Waiting({ label = "Loading", className, children }: { label?: string; className?: string; children: ReactNode }) {
  return (
    <div data-slot="skeleton-region" aria-busy="true" className="min-w-0">
      <span role="status" className="sr-only">
        {label}
      </span>
      <Shape className={className}>{children}</Shape>
    </div>
  );
}

/** A line of text of the height a line has: `h` is its font's size in the row, the room around it is the line's. */
function Bar({ className }: { className?: string }) {
  return <Skeleton className={cn("h-3", className)} />;
}

/** The line under a screen's title (ScreenHeader.tsx) that comes with the screen's data. */
export function SkeletonSub({ className }: { className?: string }) {
  return <SkeletonValue className={cn("h-2.5 w-28", className)} />;
}

/** A conversation: a message of yours at the right, what the agent did, and a reply of three lines, twice. */
export function SkeletonChat({ className }: { className?: string }) {
  return (
    <Waiting className={cn("flex flex-col gap-4", className)}>
      {[0, 1].map((i) => (
        <div key={i} className="flex flex-col gap-4">
          <Skeleton className={cn("h-12 self-end rounded-[20px] rounded-br-md bg-(--bubble) opacity-60", i === 0 ? "w-3/5" : "w-2/5")} />
          <div className="flex h-11 items-center gap-2.5">
            <Skeleton className="size-[18px] rounded-md opacity-70" />
            <Bar className="w-28 opacity-70" />
          </div>
          <div className="flex flex-col">
            {["w-full", "w-[94%]", "w-2/5"].map((w) => (
              <div key={w} className="flex h-[27px] items-center md:h-[26px]">
                <Bar className={w} />
              </div>
            ))}
          </div>
        </div>
      ))}
    </Waiting>
  );
}

/** One value of a row that is there already: "2 passkeys". */
export function SkeletonValue({ className }: { className?: string }) {
  return <Skeleton aria-hidden="true" className={cn("inline-block h-3 w-16 align-middle", className)} />;
}
