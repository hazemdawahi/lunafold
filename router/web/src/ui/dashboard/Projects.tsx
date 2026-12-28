import type { ReactNode } from "react";
import { Folder } from "lucide-react";
import { D } from "../../contract.ts";
import { RemoteSentence, RemoteText } from "../../render/remoteText.tsx";
import { homeOf, type Machine } from "../../state/machines.ts";
import { placeOf } from "../../state/places.ts";
import { projectName, type ProjectView } from "../../state/projects.ts";
import { helloWords, OPEN_WITH, plural, putWords } from "../../state/words.ts";
import { useSlow, useSpaces } from "../hooks.ts";
import { COVER, HEAD, LIST, More, NAME, QUIET } from "../shared/rows.tsx";
import { Waiting } from "../shared/Skeletons.tsx";
import { useLayout } from "../shell/layout.ts";
import { Head } from "./Head.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

/** So many rows, then the way to all of them. */
const SHOWN = { phone: 8, wide: 10 };

const ROW = cn(HEAD, "min-h-14 @2xl/page:min-h-[54px]");
const MARK = "size-5 shrink-0 text-muted-foreground";

/** The projects of all linked folders, the one used last first. The linked folder itself is none, and one that is gone has no row. */
export function projectRows(projects: readonly ProjectView[]): ProjectView[] {
  return projects
    .filter((p) => !p.missing && (p.root !== "" || p.kind !== "workspace"))
    .sort((a, b) => (b.lastActivityAt ?? 0) - (a.lastActivityAt ?? 0) || a.name.localeCompare(b.name) || a.root.localeCompare(b.root));
}

/** A project: its name, and where its files are. `end` is what stands at its right end, over the link of the row. */
export function ProjectRow({ project, place, end }: { project: ProjectView; place: string; end?: ReactNode }) {
  return (
    <li data-slot="project-row" className={ROW}>
      <Folder aria-hidden="true" strokeWidth={1.8} className={MARK} />
      {/* A long name is cut, and never the place. */}
      <span className="min-w-0 flex-1 py-1.5 md:flex md:items-baseline md:justify-between md:gap-4">
        <a href={project.href} data-row-link className={cn(COVER, NAME, "block")}>
          <RemoteText text={projectName(project)} />
        </a>
        <span data-slot="project-place" className={cn(QUIET, "block [overflow-wrap:anywhere] md:max-w-[65%] md:shrink-0 md:text-right")}>
          <RemoteText text={place} />
        </span>
      </span>
      {end ? <span className="relative z-[1] shrink-0">{end}</span> : null}
    </li>
  );
}

/** Before the first project: what to do, or that the computer is still on its way. */
function NoProject({ machines }: { machines: readonly Machine[] }) {
  const folder = useSpaces()[0]?.name ?? null;
  const computer = homeOf(machines);
  // The hub waits as long for its first word before setup's last line says that it did not come.
  const waits = computer !== null && !machines.some((m) => m.device !== null && m.device.lastSeenAt !== null);
  const late = useSlow(waits, D.setupHelloWaitMs);
  return (
    <li data-slot="no-project" className="flex min-h-14 flex-col justify-center gap-0.5 px-3 py-2.5 @2xl/page:px-[18px]">
      <p className="type-row font-medium [overflow-wrap:anywhere]">
        <RemoteSentence text={waits ? helloWords(computer.name, late) : putWords(folder)} />
      </p>
      {waits ? null : <p className={QUIET}>{OPEN_WITH}.</p>}
    </li>
  );
}

function SkeletonRows() {
  return (
    <Waiting>
      {["w-24", "w-32", "w-20"].map((w) => (
        <div key={w} className="flex h-14 items-center gap-3 px-3 @2xl/page:h-[54px] @2xl/page:px-[18px]">
          <Folder strokeWidth={1.8} className={cn(MARK, "opacity-50")} />
          <span className="flex flex-1 flex-col gap-2.5 md:flex-row md:items-center md:justify-between">
            <Skeleton className={cn("h-3.5", w)} />
            <Skeleton className="h-2.5 w-28" />
          </span>
        </div>
      ))}
    </Waiting>
  );
}

/** `last`: rows of its own at the end of the list, after the projects. */
export function Projects({ projects, machines, loading, last }: { projects: readonly ProjectView[]; machines: readonly Machine[]; loading: boolean; last?: ReactNode }) {
  const max = useLayout() === "phone" ? SHOWN.phone : SHOWN.wide;
  const all = projectRows(projects);
  const rest = all.length - max;
  const none = !loading && all.length === 0;
  return (
    <section data-slot="workspace-projects" aria-labelledby="workspace-projects" className="min-w-0">
      <Head id="workspace-projects" to="#/projects" aside={none ? null : <span>{OPEN_WITH}</span>}>
        Projects
      </Head>
      {loading ? (
        <div className={LIST}>
          <SkeletonRows />
        </div>
      ) : (
        <ul role="list" className={LIST}>
          {none ? <NoProject machines={machines} /> : null}
          {all.slice(0, max).map((p) => (
            <ProjectRow key={p.id} project={p} place={placeOf(p, machines)} />
          ))}
          {rest > 0 ? (
            <li>
              <More to="#/projects">{plural(rest, "more project")}</More>
            </li>
          ) : null}
          {last}
        </ul>
      )}
    </section>
  );
}
