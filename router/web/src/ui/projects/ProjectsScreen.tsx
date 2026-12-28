import { useMemo, useState } from "react";
import { D, type SessionSummary, type Space } from "../../contract.ts";
import { DOT, formatBytes, oneLine } from "../../lib/format.ts";
import { app, openNewSession } from "../../state/app.ts";
import { useMachines } from "../../state/machines.ts";
import { projectAt, projectOf, useProjects, type ProjectView } from "../../state/projects.ts";
import { sortedSessions } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { usePlacedWarnings } from "../../state/warnings.ts";
import { EMPTY } from "../../state/words.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useNow, useSpaces } from "../hooks.ts";
import { Button } from "../kit.tsx";
import { href } from "../router.ts";
import { moveWithArrows } from "../shared/arrows.ts";
import { answerLook } from "../shared/Ask.tsx";
import { EmptyState } from "../shared/EmptyState.tsx";
import { PANEL } from "../shared/Ground.tsx";
import { Notices } from "../shared/Notices.tsx";
import { Page } from "../shared/Page.tsx";
import { SearchField } from "../shared/SearchField.tsx";
import { ArchivedSessions } from "./ArchivedSessions.tsx";
import { find } from "./find.ts";
import { Fold } from "./Fold.tsx";
import { useProjectsLoaded } from "./known.ts";
import { LABEL, QUIET, ROW_SIDES, ROWS } from "./look.ts";
import { inOrder, shortList } from "./nowWords.ts";
import { SkeletonTree } from "./sessionSkeletons.tsx";
import { Arriving, useSeen } from "./skeletons.tsx";
import { useSteady } from "./steady.ts";
import { LinkedFolder, ProjectBranch, ProjectName } from "./Tree.tsx";
import { cn } from "@/lib/utils";

const DAY = 86_400_000;
/** Projects used this recently show at once, the others behind a row that counts them; the hub's projects bring the name. */
const ACTIVE_DAYS = (D as { projectActiveDays?: number }).projectActiveDays ?? 30;

const count = (n: number) => n.toLocaleString(undefined, { maximumFractionDigits: 0 });

/**
 * Projects: the workspace as a tree, each project with what goes on in it, under a field that finds one by its name. The
 * ones used last come first, and the linked folder itself is the last row: what is in no project is there.
 */
export function ProjectsScreen() {
  const spaces = useSpaces();
  // With the hub's own list of projects: the tree is drawn once, and "No projects yet" is said only when that is so.
  const loaded = useProjectsLoaded();
  const waited = useSeen(!loaded);
  const sessions = useStore(app, (s) => s.sessions);
  const fromHub = useStore(app, (s) => Object.keys(s.projects).length > 0);
  const projects = useProjects();
  const machines = useMachines();
  const now = useNow();
  // What the hub says of a folder that is no project here: no page of its own would show it.
  const placed = usePlacedWarnings(now);
  const warnings = loaded ? placed.filter(({ place: at }) => at.at === "project" && !projectAt(at.ns, at.path, projects)?.root) : [];
  const [typed, setTyped] = useState("");
  const [older, setOlder] = useState<Readonly<Record<string, boolean>>>({});

  const byProject = useMemo(() => {
    const map = new Map<string, SessionSummary[]>();
    for (const s of sortedSessions(sessions)) {
      const id = projectOf(s, projects)?.id;
      if (id) map.set(id, [...(map.get(id) ?? []), s]);
    }
    return map;
  }, [sessions, projects]);
  // Each row keeps its place while the page is looked at, whatever is typed in the field meanwhile.
  const keep = useSteady();
  const inTheirOrder = new Map([...byProject].map(([id, list]) => [id, inOrder(list, keep)]));
  const sessionsOf = (p: ProjectView) => inTheirOrder.get(p.id) ?? [];
  const folders = spaces.map((space) => ({
    space,
    own: keep(
      projects.filter((p) => p.spaceId === space.spaceId && p.root !== ""),
      (p) => p.id,
    ),
  }));

  const active = (p: ProjectView) => (p.lastActivityAt !== null && now - p.lastActivityAt < ACTIVE_DAYS * DAY) || sessionsOf(p).some((s) => s.state !== "idle");
  const branch = (p: ProjectView, list: readonly SessionSummary[], short = false) => (
    <ProjectBranch key={p.id} part={p.id} name={<ProjectName p={p} />} to={p.href} quiet={p.missing} aside={p.missing ? "Its folder is gone" : null} sessions={short ? [] : list} machines={machines} now={now} />
  );
  /** The linked folder itself, after its projects. */
  const allOf = (space: Space) => {
    const top = projects.find((p) => p.spaceId === space.spaceId && p.root === "");
    return (
      <ProjectBranch
        key={space.spaceId}
        slot="space-row"
        quiet
        name={
          <>
            All of <RemoteText text={space.name} />
          </>
        }
        to={href(["files", space.spaceId])}
        aside={
          <>
            {oneLine(`${count(space.trackedFiles)} ${space.trackedFiles === 1 ? "file" : "files"}`)}
            <span className="max-md:hidden">
              {DOT}
              {oneLine(formatBytes(space.totalBytes))}
            </span>
          </>
        }
        sessions={top ? shortList(sessionsOf(top)) : []}
        machines={machines}
        now={now}
      />
    );
  };

  // Before the first session: the big line with its moon and the one next step, and on a panel what is there already, the
  // files of the linked folder.
  if (loaded && byProject.size === 0 && projects.every((p) => p.root === "")) {
    const cut = EMPTY.projects.indexOf(". ") + 1;
    return (
      <Page slot="projects-screen" title="Projects" place plus={false}>
        <EmptyState
          whole
          title={EMPTY.projects.slice(0, cut)}
          hint={EMPTY.projects.slice(cut).trim()}
          action={
            <Button {...answerLook("main")} onClick={() => openNewSession()}>
              New session
            </Button>
          }
        />
        {/* As far under the button as on Home's first day: with the page's own gap that is 40 px. */}
        <div className="mt-6 flex min-w-0 flex-col gap-4 md:mt-5">
          <Notices warnings={warnings} />
          <div className={cn(PANEL, "flex min-w-0 flex-col p-2 @2xl/page:p-2.5")}>
            {spaces.map(allOf)}
            <ArchivedSessions />
          </div>
        </div>
      </Page>
    );
  }
  const text = typed.trim();
  const found = text ? find(text, projects, sessionsOf) : null;
  return (
    <Page slot="projects-screen" title="Projects" place>
      {/* The field is there from the first moment, and keeps what is typed in it when the projects come. */}
      <div onKeyDown={moveWithArrows} className="flex min-w-0 flex-col gap-4 md:gap-5">
        <SearchField label="Search projects and sessions" value={typed}onChange={setTyped} />
        <Notices warnings={warnings} />
        <div data-rows className="min-w-0">
          <Arriving waiting={!loaded} shape={<SkeletonTree />} className="gap-6">
            {!loaded ? null : found ? (
              <div data-slot="search-results" className={cn(ROWS, "gap-2.5")}>
                <p role="status" className={found.length > 0 ? "sr-only" : cn(QUIET, ROW_SIDES, "py-3")}>
                  {found.length > 0 ? `${found.length} ${found.length === 1 ? "project" : "projects"} found` : EMPTY.search}
                </p>
                {found.map(({ project, sessions: list }) => branch(project, list))}
              </div>
            ) : (
              folders.map(({ space, own }) => {
                const recent = own.filter(active);
                const shown = recent.length > 0 ? recent : own;
                const rest = own.filter((p) => !shown.includes(p));
                return (
                  <LinkedFolder key={space.spaceId} name={space.name}>
                    {/* One linked folder is the workspace; its name is for an owner who has more of them. */}
                    {spaces.length > 1 ? (
                      <p data-slot="project-folder-name" className={cn(LABEL, ROW_SIDES)}>
                        <RemoteText text={space.name} />
                      </p>
                    ) : null}
                    {shown.map((p) => branch(p, shortList(sessionsOf(p))))}
                    {rest.length > 0 ? (
                      <Fold slot="older-projects" indent title={`${rest.length} more ${rest.length === 1 ? "project" : "projects"}`} open={older[space.spaceId] === true} onOpen={(open) => setOlder((o) => ({ ...o, [space.spaceId]: open }))}>
                        {rest.map((p) => branch(p, [], true))}
                      </Fold>
                    ) : null}
                    {allOf(space)}
                  </LinkedFolder>
                );
              })
            )}
          </Arriving>
        </div>
      </div>
      {found || !loaded ? null : (
        <div className={cn("flex min-w-0 flex-col gap-4 md:gap-5", waited && "appear")}>
          <div className={ROWS}>
            <ArchivedSessions />
          </div>
          <p data-slot="what-is-a-project" className={cn(QUIET, "text-pretty")}>
            {fromHub ? "Each git repository in your folder is a project, and so is each folder where a session ran." : "Each folder where a session ran is a project."}
          </p>
        </div>
      )}
    </Page>
  );
}
