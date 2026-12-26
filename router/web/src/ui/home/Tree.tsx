import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ChevronRight, Folder } from "lucide-react";
import type { SessionSummary } from "../../contract.ts";
import { DOT } from "../../lib/format.ts";
import { app } from "../../state/app.ts";
import { machineOf, type Machine } from "../../state/machines.ts";
import { offersFor } from "../../state/moves.ts";
import { useAnswerSending } from "../../state/onWay.ts";
import { projectName, useProjects, type ProjectView } from "../../state/projects.ts";
import { sessionTitle } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { syncAlert } from "../../state/syncAlert.ts";
import { plural } from "../../state/words.ts";
import { escapeRemote, RemoteSentence, RemoteText } from "../../render/remoteText.tsx";
import { useNow } from "../hooks.ts";
import { href } from "../router.ts";
import { PANEL } from "../shared/Ground.tsx";
import { Sentence } from "../shared/Lines.tsx";
import { machineIcon } from "../shared/machineIcon.ts";
import { Making } from "../shared/Making.tsx";
import { MachineList, Pick } from "../shared/Pick.tsx";
import { Waiting } from "../shared/Skeletons.tsx";
import { Late, SOON, useGlide, useJoined } from "./motion.tsx";
import { treeOf, type Branch, type Tree } from "./tree.ts";
import { goesOn, machineNow, nowWords } from "./words.ts";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// The workspace as a tree: its projects, under each what goes on there and what was done last. Rows without lines and
// without icons of their own: space keeps them apart, and gold is only where something is being made right now. Home has
// it on a panel, with the machines under it; the pages of the projects draw their sessions with the same row.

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

// On a phone what a session does keeps its words, and the machine's name gives way first: it is the name that ends in "…".
const COLUMNS = "grid-cols-[auto_minmax(3.5em,1fr)] @2xl/page:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)_minmax(0,9.5em)]";

/** Where a session runs, or ran. One that can move opens the machines with its name: a second tap, and it goes there. */
function Where({ s, machines, className }: { s: SessionSummary; machines: readonly Machine[]; className?: string }) {
  const stale = useStore(app, (x) => x.stale);
  const on = machineOf(s, machines);
  if (!on) return null;
  if (stale || !offersFor(s, machines).some((o) => o.when.length > 0)) {
    return (
      <span data-slot="row-where" className={cn(QUIET, "max-w-[min(9.5em,100%)] justify-self-end truncate @2xl/page:max-w-full", className)}>
        <RemoteText text={on.name} />
      </span>
    );
  }
  return (
    <Pick
      slot="machine-pick"
      align="end"
      name={`Machine: ${escapeRemote(on.name)}`}
      title="Where this session runs"
      chip={<RemoteText className="truncate" text={on.name} />}
      // Its arrow hangs in the row's margin, so that the names of all machines end at one line.
      className={cn(
        "z-[1] -mr-4 h-auto max-w-[calc(min(9.5em,100%)+1rem)] justify-self-end gap-0.5 rounded-lg px-0 type-quiet! font-normal after:-inset-x-2 after:-inset-y-3 hover:bg-transparent max-md:h-auto @2xl/page:max-w-[calc(100%+1rem)] [&>svg]:size-3.5!",
        className,
      )}
    >
      <MachineList s={s} machines={machines} />
    </Pick>
  );
}

/**
 * One session: its title, whole, what it does now and where; the row opens it. A phone has the second and the third
 * under the title, and where the two are too long for one line the machine's name is cut; a list with 672 px of room has
 * all three in columns. `under` a project it starts where the project's name does.
 */
export function SessionLine({
  s,
  machines,
  now,
  under = true,
  project,
  slot = "session-row",
  className,
}: {
  s: SessionSummary;
  machines: readonly Machine[];
  now: number;
  under?: boolean;
  /** Where the list has sessions of several projects, the one it belongs to. */
  project?: ProjectView | null;
  slot?: string;
  className?: string;
}) {
  const sending = useAnswerSending(s.sessionId, s.pendingInputs);
  const words = { ...nowWords(s, machines, now), ...(sending && { text: sending, needsYou: false }) };
  const joined = useJoined();
  return (
    <li
      data-slot={slot}
      data-session={s.sessionId}
      data-part={s.sessionId}
      className={cn(ROW, joined && SOON, "grid items-center gap-x-3.5 pt-[9px] pb-2.5 @2xl/page:min-h-11 @2xl/page:content-center @2xl/page:items-baseline @2xl/page:py-1.5", COLUMNS, words.making && "@2xl/page:min-h-[58px]", under ? UNDER : "px-3 @2xl/page:px-[18px]", className)}
    >
      <a href={href(["s", s.sessionId])} data-row-link className={cn(COVER, "col-span-full line-clamp-2 type-row font-medium [overflow-wrap:anywhere] @2xl/page:col-span-1 @2xl/page:row-start-1")}>
        <RemoteText text={sessionTitle(s)} />
      </a>
      <span data-slot="row-now" className={cn(QUIET, "min-w-0 truncate tabular-nums @2xl/page:col-start-2 @2xl/page:row-start-1", words.needsYou && "text-brand-text")}>
        {project ? (
          <>
            <RemoteText text={projectName(project)} />
            {DOT}
          </>
        ) : null}
        <Sentence text={words.text} />
      </span>
      <Where s={s} machines={machines} className="@2xl/page:col-start-3 @2xl/page:row-start-1" />
      {/* Beside each other the three stand on one line, and the gold one under the words, at the foot of the row. */}
      {words.making ? <Making className="col-span-full mt-2 @2xl/page:absolute @2xl/page:inset-x-0 @2xl/page:bottom-[9px] @2xl/page:col-span-1 @2xl/page:col-start-2 @2xl/page:mt-0 @2xl/page:max-w-[200px]" /> : null}
    </li>
  );
}

/** The last row of a list: the way to what it does not show. */
function More({ to, children }: { to: string; children: ReactNode }) {
  return (
    <a href={to} className={cn(UNDER, QUIET, "flex min-h-11 items-center justify-between gap-3 rounded-2xl font-medium outline-none press hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset active:bg-accent")}>
      {children}
      <ChevronRight aria-hidden="true" className="size-4 shrink-0" />
    </a>
  );
}

const LIST = cn(PANEL, "min-w-0 p-2 @2xl/page:p-2.5");

/** The tree, with each project and each row in its place for as long as the page is looked at. */
function useTree(): Tree {
  const sessions = useStore(app, (s) => s.sessions);
  const stale = useStore(app, (s) => s.stale);
  const projects = useProjects();
  const order = useRef<readonly string[]>([]);
  const [looks, setLooks] = useState(0);
  useEffect(() => {
    // Nobody looks: the next look finds what was used last on top again.
    const turn = () => {
      if (!document.hidden) return;
      order.current = [];
      setLooks((n) => n + 1);
    };
    document.addEventListener("visibilitychange", turn);
    return () => document.removeEventListener("visibilitychange", turn);
  }, []);
  // eslint-disable-next-line react-hooks/exhaustive-deps -- `looks` stands for the order that a new look forgets
  const tree = useMemo(() => treeOf(sessions, projects, order.current), [sessions, projects, looks]);
  useEffect(() => {
    // How it was last time is no order to keep: the hub's answer has its own.
    if (!stale) order.current = tree.order;
  }, [tree, stale]);
  return tree;
}

/** One project: its name, what goes on there and what was done last. */
function ProjectBranch({ branch: { project, sessions, more }, machines, now }: { branch: Branch; machines: readonly Machine[]; now: number }) {
  const { list } = useGlide<HTMLUListElement>();
  const joined = useJoined();
  return (
    <li data-slot="home-project" data-part={project.id} className={cn("relative", joined && SOON)}>
      <div className={HEAD}>
        <Folder aria-hidden="true" strokeWidth={1.8} className="size-5 shrink-0 text-muted-foreground" />
        <a href={project.href} data-project-link className={cn(COVER, NAME)}>
          <RemoteText text={projectName(project)} />
        </a>
      </div>
      {sessions.length > 0 ? (
        <ul ref={list} role="list" aria-label={`Sessions in ${escapeRemote(projectName(project))}`} className="relative">
          {sessions.map((s) => (
            // They look alike; the tests tell what goes on from what is done.
            <SessionLine key={s.sessionId} s={s} machines={machines} now={now} slot={goesOn(s) ? "going-row" : "session-row"} />
          ))}
        </ul>
      ) : null}
      {more > 0 ? <More to={project.href}>{more} more in progress</More> : null}
    </li>
  );
}

/** Home's projects: the ones used last, each with what goes on there and what was done last. */
export function ProjectTree({ machines }: { machines: readonly Machine[] }) {
  const { branches, rest } = useTree();
  const now = useNow();
  const { list } = useGlide<HTMLUListElement>();
  const there = useRef(false);
  useEffect(() => void (there.current = branches.length > 0));
  if (branches.length === 0) return null;
  return (
    <section data-slot="home-recent" data-part="projects" aria-label="Projects" className={LIST}>
      <ul ref={list} role="list" className="relative flex flex-col gap-2.5">
        <Late value={there.current}>
          {branches.map((b) => (
            <ProjectBranch key={b.project.id} branch={b} machines={machines} now={now} />
          ))}
        </Late>
        {rest > 0 ? (
          <li data-part="rest">
            <More to="#/projects">{plural(rest, "more project")}</More>
          </li>
        ) : null}
      </ul>
    </section>
  );
}

/** So many machines, then the way to all of them. */
const MACHINES_SHOWN = 5;

/**
 * The machines, a line each: the name, and at the right what is to say about it now. A name is never cut for it: where
 * the two are too long for one line, what is to say goes under the name.
 */
export function MachineLines({ machines }: { machines: readonly Machine[] }) {
  const now = useNow();
  if (machines.length === 0) return null;
  const rest = machines.length - MACHINES_SHOWN;
  return (
    <section data-slot="home-machines" data-part="machines" aria-label="Your machines" className={LIST}>
      <ul role="list">
        {machines.slice(0, MACHINES_SHOWN).map((m) => {
          const Icon = machineIcon(m);
          const says = (m.state === "online" ? syncAlert(m, now) : null) ?? machineNow(m, now);
          const there = m.state === "online" || m.state === "starting" || m.state === "stopping";
          return (
            <li key={m.id} data-slot="machine-row" data-machine={m.id} className={HEAD}>
              <Icon aria-hidden="true" strokeWidth={1.8} className="size-5 shrink-0 text-muted-foreground" />
              <span className="flex min-w-0 flex-1 flex-wrap items-baseline justify-between gap-x-5 py-1.5">
                <a href={href(["machines", m.id])} data-machine-link className={cn(COVER, NAME, "max-w-full", !there && "text-muted-foreground")}>
                  <RemoteText text={m.name} />
                </a>
                {says ? (
                  <span data-slot="machine-now" className={cn(QUIET, "max-w-full truncate tabular-nums", (m.state === "failed" || m.power?.state === "not_stopped") && "text-destructive")}>
                    <RemoteSentence text={says} />
                  </span>
                ) : null}
              </span>
            </li>
          );
        })}
        {rest > 0 ? (
          <li>
            <More to="#/machines">{plural(rest, "more machine")}</More>
          </li>
        ) : null}
      </ul>
    </section>
  );
}

const TITLES = ["w-40 max-w-[70%]", "w-52 max-w-[80%]", "w-36 max-w-[60%]"];

/** The tree while it is on its way: the same rows with bars instead of words. */
export function SkeletonTree() {
  return (
    <div className={LIST}>
      <Waiting className="flex flex-col gap-2.5">
        {[2, 1, 0].map((rows, i) => (
          <div key={rows}>
            <div className="flex h-[46px] items-center gap-3 px-3 @2xl/page:h-11 @2xl/page:px-[18px]">
              <Folder strokeWidth={1.8} className="size-5 shrink-0 text-muted-foreground opacity-50" />
              <Skeleton className={cn("h-3.5", ["w-12", "w-20", "w-14"][i])} />
            </div>
            {Array.from({ length: rows }, (_, n) => (
              <div key={n} className={cn(UNDER, COLUMNS, "grid h-[61px] content-center gap-x-3.5 gap-y-2.5 @2xl/page:h-11 @2xl/page:items-center")}>
                <Skeleton className={cn("col-span-full h-3 @2xl/page:col-span-1", TITLES[(i + n) % 3])} />
                <Skeleton className="h-2.5 w-28" />
                <Skeleton className="h-2.5 w-16 justify-self-end" />
              </div>
            ))}
          </div>
        ))}
      </Waiting>
    </div>
  );
}
