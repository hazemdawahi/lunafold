import { baseName } from "../../files/paths.ts";
import { projectByAddress, projectName, useProjects } from "../../state/projects.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { Page } from "../shared/Page.tsx";
import { SkeletonSub } from "../shared/Skeletons.tsx";
import { TAB, TABS } from "./look.ts";
import { SkeletonSessions, SkeletonTree } from "./sessionSkeletons.tsx";
import { FolderWaiting } from "./waiting.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// What stands where the projects with sessions of our own will be while their code is on its way; the rest of the projects'
// and the files' screens is in waiting.tsx.

/** The two tabs of a project as they will stand (ProjectTabs.tsx), with their words: on the way from one to the other both stay. */
const Tabs = ({ active, className }: { active: "Sessions" | "Files"; className?: string }) => (
  <div aria-hidden="true" data-slot="project-tabs" className={cn(TABS, className)}>
    {["Sessions", "Files"].map((label) => (
      <span key={label} aria-current={label === active ? "page" : undefined} className={TAB}>
        {label}
      </span>
    ))}
  </div>
);

export function ProjectsWaiting() {
  return (
    <Page slot="screen-waiting" title="Projects" place>
      {/* The search field. */}
      <Skeleton aria-hidden="true" className="h-12 rounded-full md:h-11" />
      <SkeletonTree />
    </Page>
  );
}

/** A project's page: its tabs, what the next session there starts with (not on a phone), its sessions. */
export function ProjectWaiting({ id, root }: { id: string; root: string }) {
  const p = projectByAddress(id, root, useProjects());
  return (
    <Page slot="screen-waiting" title={p ? <RemoteText text={projectName(p)} /> : root ? <RemoteText text={baseName(root)} /> : "Project"} sub={<SkeletonSub />} backHref="#/projects">
      <Tabs active="Sessions" />
      <div aria-hidden="true" className="flex items-center gap-3 max-md:hidden">
        <Skeleton className="h-14 min-w-0 flex-1 rounded-2xl" />
        <Skeleton className="h-11 w-47 shrink-0 rounded-full" />
      </div>
      <SkeletonSessions />
    </Page>
  );
}

/** A folder with its project's two tabs. */
export const OurFolderWaiting = (props: { ns: string; dir: string }) => <FolderWaiting {...props} tabs={<Tabs active="Files" className="max-md:flex-1" />} />;
