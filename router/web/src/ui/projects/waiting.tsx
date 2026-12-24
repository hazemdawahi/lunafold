import { baseName, parentOf } from "../../files/paths.ts";
import type { DocRef } from "../../state/docLinks.ts";
import { projectAt, projectByAddress, projectName, useProjects } from "../../state/projects.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useSpaces } from "../hooks.ts";
import { href } from "../router.ts";
import { Light } from "../shared/Ground.tsx";
import { COLUMN, Page, SCREEN } from "../shared/Page.tsx";
import { SkeletonSub, SkeletonValue } from "../shared/Skeletons.tsx";
import { useLayout } from "../shell/layout.ts";
import { COLUMN_WIDTH, ScreenHeader } from "../shell/ScreenHeader.tsx";
import { ROWS, TAB, TABS } from "./look.ts";
import { SkeletonContent, SkeletonFile, SkeletonFiles, SkeletonSessions, SkeletonTree } from "./skeletons.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

// What stands where the screens of Projects and Files will be while their code is on its way (shell/part.tsx): the top
// bar with what the page knows already, and under it the shapes these screens wait for the hub with, at the same places.
// Each takes what its screen takes. All of it is in the first download, so nothing of a screen may be imported here.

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

/** A folder: the tabs at the top of a project, its path below that, and its rows (files/FilesScreen.tsx). */
export function FolderWaiting({ ns, dir }: { ns: string; dir: string }) {
  const space = useSpaces().find((s) => s.spaceId === ns);
  const p = projectAt(ns, dir, useProjects());
  const phone = useLayout() === "phone";
  const atTop = p ? p.root === dir : !dir.includes("/");
  return (
    <Page
      slot="screen-waiting"
      title={atTop && p ? <RemoteText text={projectName(p)} /> : dir ? <RemoteText text={baseName(dir)} /> : space ? <RemoteText text={space.name} /> : <SkeletonValue className="w-10" />}
      sub={<SkeletonSub />}
      backHref={dir === "" || atTop ? "#/projects" : href(["files", ns], { path: parentOf(dir) || undefined })}
    >
      <div className="flex min-w-0 items-center gap-4">
        {phone && !atTop ? null : <Tabs active="Files" className="max-md:flex-1" />}
        {atTop ? null : (
          <div aria-hidden="true" className="flex h-13 items-center md:h-10">
            <Skeleton className="h-3 w-32 rounded-full" />
          </div>
        )}
      </div>
      <SkeletonFiles />
    </Page>
  );
}

/** A file's page (files/FileViewer.tsx). */
export function FileWaiting({ ns, path }: { ns: string; path: string }) {
  return (
    <Page slot="screen-waiting" title={<RemoteText text={baseName(path)} />} sub={<SkeletonSub />} backHref={href(["files", ns], { path: parentOf(path) || undefined })}>
      <SkeletonFile path={path} />
    </Page>
  );
}

/** The editor (editor/EditorScreen.tsx): its lines, with their numbers at the left. */
export function EditorWaiting({ ns, path }: { ns: string; path: string }) {
  return (
    <div data-slot="screen-waiting" className={SCREEN}>
      <ScreenHeader title={<RemoteText text={baseName(path)} />} backHref={href(["file", ns], { path })} up sub={<SkeletonSub />} />
      <div className={COLUMN}>
        <SkeletonContent kind="editor" />
      </div>
    </div>
  );
}

/** Save shared files (files/ShareScreen.tsx). */
export function ShareWaiting() {
  return (
    <Page slot="screen-waiting" title="Save shared files" backHref="#/projects">
      <div className={ROWS}>
        <SkeletonFiles rows={2} inList />
      </div>
    </Page>
  );
}

/** An open document beside a screen, over it, or as a phone's whole page (shell/DocView.tsx). */
export function DocWaiting({ doc, variant }: { doc: DocRef; variant: "panel" | "screen" }) {
  const screen = variant === "screen";
  return (
    <div data-slot="screen-waiting" className="@container/page relative flex min-h-0 min-w-0 flex-1 flex-col text-foreground">
      {screen ? <Light /> : null}
      <div className="relative shrink-0 pt-[env(safe-area-inset-top)]">
        <div className={cn(COLUMN_WIDTH, "flex flex-col pt-2 pb-1.5", screen ? "min-h-[58px] items-center justify-center text-center" : "min-h-[69px] pt-[19px]")}>
          <p className={cn("max-w-full truncate tracking-[-0.008em]", screen ? "px-12 type-title" : "type-big font-semibold")}>
            <RemoteText text={baseName(doc.path)} />
          </p>
          <div className={cn("flex items-center", screen ? "min-h-4" : "min-h-5")}>
            <SkeletonSub />
          </div>
        </div>
      </div>
      <div className="relative min-h-0 flex-1 overflow-hidden">
        <div className={COLUMN}>
          <SkeletonFile path={doc.path} />
        </div>
      </div>
    </div>
  );
}
