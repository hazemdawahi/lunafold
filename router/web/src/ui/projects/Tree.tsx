import { useEffect, useId, useRef, type ReactNode } from "react";
import { Folder } from "lucide-react";
import type { SessionSummary } from "../../contract.ts";
import type { Machine } from "../../state/machines.ts";
import { projectName, type ProjectView } from "../../state/projects.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { Late, SOON, useGlide, useJoined } from "../home/motion.tsx";
import { COVER, HEAD, NAME, SessionLine } from "../home/Tree.tsx";
import { ARROW_ROOM, QUIET, ROWS } from "./look.ts";
import { cn } from "@/lib/utils";

// The workspace as Home's tree, on the page's own ground: a project by its name, and under it its sessions, each one
// row with what goes on there and where.

/** What comes into a list that was there before fades in among the others (home/motion.tsx). */
function Joining({ children }: { children: ReactNode }) {
  const there = useRef(false);
  useEffect(() => void (there.current = true), []);
  return <Late value={there.current}>{children}</Late>;
}

/** The sessions of a project, one row each (Home's SessionLine). One that changes its place is seen to go there. */
export function SessionLines({ label, className, children }: { label: string; className?: string; children: ReactNode }) {
  const { list } = useGlide<HTMLUListElement>();
  return (
    <ul ref={list} role="list" aria-label={label} className={cn("relative flex flex-col", className)}>
      <Joining>{children}</Joining>
    </ul>
  );
}

/** The projects of one linked folder, each a ProjectBranch with its `part`. They change places as the sessions do. */
export function LinkedFolder({ name, children }: { name: string; children: ReactNode }) {
  const { list } = useGlide<HTMLDivElement>();
  return (
    <div ref={list} data-slot="project-folder" role="group" aria-label={escapeRemote(name)} className={cn(ROWS, "relative gap-2.5")}>
      <Joining>{children}</Joining>
    </div>
  );
}

/**
 * A project: its name, which opens its page, and `sessions` under it. `aside` stands at the right of the name, for
 * something only this project has to say; `slot` names its row for the tests.
 */
export function ProjectBranch({
  part,
  name,
  to,
  quiet = false,
  aside,
  sessions,
  machines,
  now,
  slot = "project-row",
}: {
  /** Its name among the parts of the list, for one that can change its place. */
  part?: string;
  name: ReactNode;
  to: string;
  /** For what is no project of its own, or is gone. */
  quiet?: boolean;
  aside?: ReactNode;
  sessions: readonly SessionSummary[];
  machines: readonly Machine[];
  now: number;
  slot?: string;
}) {
  const id = useId();
  const joined = useJoined();
  return (
    <div data-slot="project" data-part={part} role="group" aria-labelledby={id} className={cn("flex min-w-0 flex-col", joined && SOON)}>
      {/* What is said at the right stands on the line of the name, in the middle of the row. */}
      <div data-slot={slot} className={cn(HEAD, ARROW_ROOM, "flex-wrap content-center items-baseline")}>
        <Folder aria-hidden="true" className="size-5 shrink-0 self-center text-muted-foreground" strokeWidth={1.8} />
        <h2 className="min-w-0 flex-1 truncate">
          <a id={id} href={to} data-row-link className={cn(COVER, NAME, quiet && "font-medium text-muted-foreground")}>
            {name}
          </a>
        </h2>
        {aside ? <span className={cn(QUIET, "shrink-0 pl-3")}>{aside}</span> : null}
      </div>
      {sessions.length > 0 ? (
        <SessionLines label="Sessions">
          {sessions.map((s) => (
            <SessionLine key={s.sessionId} s={s} machines={machines} now={now} className={ARROW_ROOM} />
          ))}
        </SessionLines>
      ) : null}
    </div>
  );
}

/** The name of a project as the tree says it. */
export function ProjectName({ p }: { p: ProjectView }) {
  return p.root === "" ? (
    <>
      All of <RemoteText text={p.name || "your folder"} />
    </>
  ) : (
    <RemoteText text={projectName(p)} />
  );
}
