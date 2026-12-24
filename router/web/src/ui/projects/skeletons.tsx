import { createContext, useContext, useEffect, useRef, type ReactNode } from "react";
import { Folder, History } from "lucide-react";
import { contentKind, type ContentKind } from "../../files/fileTypes.ts";
import { UNDER } from "../home/Tree.tsx";
import { SlowLine } from "../shared/Lines.tsx";
import { Shape, Waiting } from "../shared/Skeletons.tsx";
import { BY, CHANGED, ColumnNames, ICON, SIZE } from "./columns.tsx";
import { ARROW_ROOM, ROW_SIDES, ROWS } from "./look.ts";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// What stands where the projects, a project's sessions, a folder or a file are still on their way: the same rows at the
// same places and of the same height, with bars instead of words. Nothing jumps when the words come.

/** A shape shows itself so long after it took its room (index.css `appear-late`): before that nobody has seen one. */
const SEEN_AFTER_MS = 120;

/** Whether a shape was in view while something was `waiting`: then what takes its place fades in. Each wait is one anew. */
export function useSeen(waiting: boolean): boolean {
  const seen = useRef(false);
  useEffect(() => {
    if (!waiting) return;
    seen.current = false;
    const t = window.setTimeout(() => void (seen.current = true), SEEN_AFTER_MS);
    return () => window.clearTimeout(t);
  }, [waiting]);
  return seen.current;
}

/** A shape was in view at this place until now: what comes in its place fades in. */
export const StoodHere = createContext(false);

/** A wait: the shape of what comes, and under it, after 2 seconds, the line that says so. Over it, it would push it down. */
export function Coming({ onAgain, children }: { onAgain?: () => void; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-5">
      <div className="min-w-0">{children}</div>
      <SlowLine active onAgain={onAgain} />
    </div>
  );
}

/**
 * Something that is on its way: its shape, then itself. What takes the place of a shape that was seen fades in; what was
 * there from the start, or came at once, just stands there.
 */
export function Arriving({ waiting, shape, onAgain, className, children }: { waiting: boolean; shape: ReactNode; onAgain?: () => void; className?: string; children: ReactNode }) {
  const here = useContext(StoodHere);
  const seen = useSeen(waiting) || here;
  if (waiting) return <Coming onAgain={onAgain}>{shape}</Coming>;
  return (
    <div data-slot="loaded" className={cn("flex min-w-0 flex-col", seen && "appear", className)}>
      {children}
    </div>
  );
}

const TITLES = ["w-[46%]", "w-[34%]", "w-[52%]", "w-[28%]", "w-[41%]"];
const at = (i: number) => TITLES[i % TITLES.length]!;

function Bar({ className }: { className?: string }) {
  return <Skeleton className={cn("h-3 rounded-full", className)} />;
}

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

/**
 * The files of a folder (files/FolderRows.tsx): an icon, a name and its line, which has columns where there is room.
 * `inList` is for a list without columns inside another one: versions, deleted files.
 */
export function SkeletonFiles({ rows = 8, inList = false }: { rows?: number; inList?: boolean }) {
  return (
    <Waiting className={inList ? "flex flex-col" : ROWS}>
      {inList ? null : <ColumnNames />}
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className={cn("flex h-[58px] items-center gap-3 @2xl/page:h-11", ROW_SIDES)}>
          <Skeleton className={cn(ICON, "h-5 rounded-md opacity-70")} />
          <div className="flex min-w-0 flex-1 flex-col gap-2.5">
            <Bar className={cn("h-3.5", at(i))} />
            <Bar className="h-2.5 w-40 opacity-70 @2xl/page:hidden" />
          </div>
          <span className={SIZE}>
            <Bar className="ml-auto h-2.5 w-10 opacity-70" />
          </span>
          <span className={CHANGED}>
            <Bar className="h-2.5 w-16 opacity-70" />
          </span>
          {inList ? null : (
            <span className={BY}>
              <Bar className="h-2.5 w-24 opacity-70" />
            </span>
          )}
        </div>
      ))}
    </Waiting>
  );
}

const TEXT = ["w-[72%]", "w-[58%]", "w-[86%]", "w-[49%]", "w-1/3"];

/** An open file (files/FileBody.tsx): the line that says who changed it last, then the shape of its contents. */
export function SkeletonFile({ path }: { path: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-4">
      <Shape className="flex h-11 items-center gap-2.5 md:h-9">
        <History strokeWidth={1.8} className="size-[18px] shrink-0 text-muted-foreground opacity-50" />
        <Bar className="w-52" />
      </Shape>
      <SkeletonContent kind={contentKind(path)} />
    </div>
  );
}

/** What a file holds, by its kind: code with its numbers, a text, a document, a picture's frame, a sheet, the editor. */
export function SkeletonContent({ kind }: { kind: ContentKind | "editor" }) {
  switch (kind) {
    case "editor":
      return (
        // The numbers begin at the edge of the column, the text after them (editor/codemirror.ts).
        <Waiting>
          {Array.from({ length: 14 }, (_, i) => (
            <div key={i} className="flex h-6 items-center gap-[18px] md:h-[22px]">
              <Bar className="h-2 w-5 shrink-0 opacity-50 md:w-4" />
              <Bar className={cn("h-2.5", TEXT[i % TEXT.length])} />
            </div>
          ))}
        </Waiting>
      );
    case "picture":
      return (
        <Waiting>
          <Skeleton className="h-[min(52dvh,420px)] w-full rounded-2xl opacity-70" />
        </Waiting>
      );
    case "sheet":
      return (
        <Waiting className="w-fit max-w-full overflow-hidden rounded-2xl border">
          {Array.from({ length: 9 }, (_, r) => (
            <div key={r} className="flex h-[29px] items-center gap-6 border-b px-3 last:border-b-0">
              {["w-4", "w-28", "w-14", "w-14", "w-16"].map((w, c) => (
                <Bar key={c} className={cn("h-2.5 shrink-0", w, c > 0 && r === 0 ? "opacity-40" : "opacity-70")} />
              ))}
            </div>
          ))}
        </Waiting>
      );
    case "code":
    case "text":
      return (
        <Waiting className="rounded-2xl bg-(--code-bg) px-4 py-3.5">
          {Array.from({ length: 12 }, (_, i) => (
            <div key={i} className="flex h-[22px] items-center gap-4">
              {/* Of two digits, as the numbers of most files are. */}
              {kind === "code" ? <Bar className="h-2 w-4 shrink-0 opacity-50" /> : null}
              <Bar className={cn("h-2.5", TEXT[i % TEXT.length])} />
            </div>
          ))}
        </Waiting>
      );
    case "document":
      return (
        // A first heading and its text (index.css .lf-doc).
        <Waiting>
          <div className="mb-3.5 flex h-[35px] items-center">
            <Bar className="h-6 w-2/5" />
          </div>
          {Array.from({ length: 10 }, (_, i) => (
            <div key={i} className="flex h-[27.2px] items-center">
              <Bar className={TEXT[i % TEXT.length]} />
            </div>
          ))}
        </Waiting>
      );
  }
}
