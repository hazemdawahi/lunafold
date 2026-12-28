import { Folder } from "lucide-react";
import { UNDER } from "../shared/rows.tsx";
import { Waiting } from "../shared/Skeletons.tsx";
import { ARROW_ROOM, ROW_SIDES, ROWS } from "./look.ts";
import { at, Bar } from "./skeletons.tsx";
import { cn } from "@/lib/utils";

// What stands where sessions of our own are on their way: in the tree of the projects, and on a project's page.

/** A session's row: two lines on a phone, one with columns where there is room (ui/home/Tree.tsx SessionLine). */
function Line({ i, under }: { i: number; under: boolean }) {
  return (
    <div
      className={cn(
        "grid h-[61px] grid-cols-[minmax(0,1fr)_auto] content-center items-center gap-x-3.5 gap-y-2.5 @2xl/page:h-11 @2xl/page:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)_minmax(0,9.5em)]",
        under ? UNDER : ROW_SIDES,
        ARROW_ROOM,
      )}
    >
      <Bar className={cn("col-span-full h-3.5 @2xl/page:col-span-1", at(i))} />
      <Bar className="h-2.5 w-24 opacity-70" />
      <Bar className="h-2.5 w-16 justify-self-end opacity-70" />
    </div>
  );
}

/** The workspace: projects with their sessions. */
export function SkeletonTree({ projects = [2, 1, 2] }: { projects?: readonly number[] }) {
  return (
    <Waiting className={cn(ROWS, "gap-2.5")}>
      {projects.map((rows, p) => (
        <div key={p} className="flex flex-col">
          <div className={cn("flex h-[46px] items-center gap-3 @2xl/page:h-11", ROW_SIDES)}>
            <Folder strokeWidth={1.8} className="size-5 shrink-0 text-muted-foreground opacity-50" />
            <Bar className="h-4 w-24" />
          </div>
          {Array.from({ length: rows }, (_, i) => (
            <Line key={i} i={p + i} under />
          ))}
        </div>
      ))}
    </Waiting>
  );
}

/** The sessions of one project; `inList` for a place inside a list of rows, whose sides it shares. */
export function SkeletonSessions({ rows = 4, inList = false }: { rows?: number; inList?: boolean }) {
  return (
    <Waiting className={inList ? "flex flex-col" : ROWS}>
      {Array.from({ length: rows }, (_, i) => (
        <Line key={i} i={i} under={false} />
      ))}
    </Waiting>
  );
}
