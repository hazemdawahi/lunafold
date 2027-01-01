import { useState } from "react";
import { Folder } from "lucide-react";
import { DOT, formatBytes, oneLine } from "../../lib/format.ts";
import { app } from "../../state/app.ts";
import { useMachines } from "../../state/machines.ts";
import { placeOf } from "../../state/places.ts";
import { projectAt, projectName, useListed, type ProjectView } from "../../state/projects.ts";
import { useStore } from "../../state/store.ts";
import { files } from "../../state/syncWords.ts";
import { usePlacedWarnings } from "../../state/warnings.ts";
import { EMPTY, OPEN_WITH, putWords } from "../../state/words.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { END, PrivateRows, ProjectEnd, ProjectRow, projectRows } from "../dashboard/Projects.tsx";
import { useNow, useSpaces } from "../hooks.ts";
import { buttonClass } from "../kit.tsx";
import { href } from "../router.ts";
import { moveWithArrows } from "../shared/arrows.ts";
import { EmptyState } from "../shared/EmptyState.tsx";
import { PANEL } from "../shared/Ground.tsx";
import { Notices } from "../shared/Notices.tsx";
import { Page } from "../shared/Page.tsx";
import { COVER, HEAD, NAME, QUIET } from "../shared/rows.tsx";
import { SearchField } from "../shared/SearchField.tsx";
import { fits } from "./fits.ts";
import { useProjectsLoaded } from "./known.ts";
import { LABEL, ROWS } from "./look.ts";
import { Arriving, SkeletonProjects } from "./skeletons.tsx";
import { FolderWaiting } from "./waiting.tsx";
import { cn } from "@/lib/utils";

// Projects on the page without sessions of our own (ProjectsScreen.tsx has them with their sessions): every project by its
// name with where it is, as on the first screen, under a field that finds one. The ones used last come first, and the linked folder itself is the
// last row: what is in no project is there.

export function AllProjects() {
  const spaces = useSpaces();
  // With the hub's own list: the rows are drawn once, and "No projects yet" is said only when that is so.
  const loaded = useProjectsLoaded();
  const projects = useListed();
  const machines = useMachines();
  // A folder where an agent ran is known by its conversations (contracts/launch.md).
  const conversations = useStore(app, (s) => s.status?.awake?.includes("agent_state") === true);
  // What the hub says of a folder that is no project here: no page of its own would show it.
  const placed = usePlacedWarnings(useNow());
  const warnings = loaded ? placed.filter(({ place: at }) => at.at === "project" && !projectAt(at.ns, at.path, projects)?.root) : [];
  const [typed, setTyped] = useState("");

  const own = projectRows(projects);
  const row = (p: ProjectView) => <ProjectRow key={p.id} project={p} place={placeOf(p, machines)} end={<ProjectEnd project={p} machines={machines} />} />;
  /** The linked folder itself, after its projects: it is no project of its own. */
  const allOf = (space: (typeof spaces)[number]) => (
    <li key={space.spaceId} data-slot="space-row" className={cn(HEAD, "min-h-14 @2xl/page:min-h-[54px]")}>
      <Folder aria-hidden="true" className="size-5 shrink-0 text-muted-foreground" strokeWidth={1.8} />
      <span className="min-w-0 flex-1 py-1.5 md:flex md:items-baseline md:justify-between md:gap-4">
        <a href={href(["files", space.spaceId])} data-row-link className={cn(COVER, NAME, "block font-medium text-muted-foreground")}>
          All of <RemoteText text={space.name} />
        </a>
        <span data-slot="project-place" className={cn(QUIET, "block md:shrink-0")}>
          {oneLine(files(space.trackedFiles))}
          {DOT}
          {oneLine(formatBytes(space.totalBytes))}
        </span>
      </span>
      <span className={cn(END, "max-md:hidden")} />
    </li>
  );

  const privates = <PrivateRows machines={machines} />;
  if (loaded && own.length === 0 && !machines.some((m) => m.device?.keptHere)) {
    return (
      <Page slot="projects-screen" title="Projects" backHref="#/">
        <EmptyState whole title="No projects yet." hint={`${putWords(spaces[0] ? escapeRemote(spaces[0].name) : null)} ${OPEN_WITH}.`} />
        <div className="mt-6 flex min-w-0 flex-col gap-4 md:mt-5">
          <Notices warnings={warnings} />
          <ul role="list" aria-label="Your folders" className={cn(PANEL, "flex min-w-0 flex-col p-2 @2xl/page:p-2.5")}>
            {spaces.map(allOf)}
          </ul>
        </div>
      </Page>
    );
  }
  const text = typed.trim();
  const found = text
    ? own
        .map((p) => ({ p, score: fits(` ${escapeRemote(projectName(p))}`, text) }))
        .filter((f) => f.score > 0)
        .sort((a, b) => b.score - a.score)
    : null;
  return (
    <Page slot="projects-screen" title="Projects" backHref="#/">
      {/* The field is there from the first moment, and keeps what is typed in it when the projects come. */}
      <div onKeyDown={moveWithArrows} className="flex min-w-0 flex-col gap-4 md:gap-5">
        <SearchField label="Search projects" value={typed} onChange={setTyped} />
        <Notices warnings={warnings} />
        <div data-rows className="min-w-0">
          <Arriving waiting={!loaded} shape={<SkeletonProjects />} className="gap-6">
            {!loaded ? null : found ? (
              <div data-slot="search-results">
                <p role="status" className={found.length > 0 ? "sr-only" : cn(QUIET, "py-3")}>
                  {found.length > 0 ? `${found.length} ${found.length === 1 ? "project" : "projects"} found` : EMPTY.search}
                </p>
                <ul role="list" aria-label="Projects" className={ROWS}>
                  {found.map(({ p }) => row(p))}
                </ul>
              </div>
            ) : (
              spaces.map((space) => (
                <div key={space.spaceId} data-slot="project-folder" className="min-w-0">
                  {/* One linked folder is the workspace; its name is for an owner who has more of them. */}
                  {spaces.length > 1 ? (
                    <h2 data-slot="project-folder-name" className={cn(LABEL, "pb-1")}>
                      <RemoteText text={space.name} />
                    </h2>
                  ) : null}
                  <ul role="list" aria-label={escapeRemote(space.name)} className={ROWS}>
                    {own.filter((p) => p.spaceId === space.spaceId).map(row)}
                    {/* The hub does not say in which folder they are. */}
                    {space === spaces.at(-1) ? privates : null}
                    {allOf(space)}
                  </ul>
                </div>
              ))
            )}
          </Arriving>
        </div>
      </div>
      {found || !loaded ? null : (
        <p data-slot="what-is-a-project" className={cn(QUIET, "text-pretty")}>
          Each git repository in your folder is a project{conversations ? ", and so is each folder where your agent ran" : ""}.
        </p>
      )}
    </Page>
  );
}

/** The address of a project that the page does not know: its folder's shape while the hub's list comes, and then that it is gone. */
export function NoProject({ id, root }: { id: string; root: string }) {
  if (!useProjectsLoaded()) return <FolderWaiting ns={id} dir={root} />;
  return (
    <Page slot="project-screen" title="Project" backHref="#/projects">
      <EmptyState
        whole
        title="This project is gone."
        action={
          <a href="#/projects" className={buttonClass({ variant: "outline" })}>
            All projects
          </a>
        }
      />
    </Page>
  );
}
