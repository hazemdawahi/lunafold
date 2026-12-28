import { useEffect, useMemo } from "react";
import { app } from "../../state/app.ts";
import { useProjects } from "../../state/projects.ts";
import { useStore } from "../../state/store.ts";
import { wasWhole } from "../dashboard/Dashboard.tsx";
import { useOffline, useSlow } from "../hooks.ts";
import { useRoute } from "../router.ts";
import { Light } from "../shared/Ground.tsx";
import { DocLayer } from "./DocLayer.tsx";
import { folderRoute } from "./folders.ts";
import { useDocMode, useLayout } from "./layout.ts";
import { ScreenBoundary } from "./ScreenBoundary.tsx";
import { ConnBanner, useOpenFile, useRoom, useTitleFocus, useTwoVersions, whenIdle } from "./ShellParts.tsx";
import { workspaceScreens, type WorkspaceScreens } from "./workspaceScreens.tsx";
import { cn } from "@/lib/utils";

// The shell of the page without sessions of our own (`app.ourSessions` is false): one screen at a time, and the file that is
// open over or beside it. No tabs, no side list, no New session and no search: the first screen is the one root
// (workspaceScreens.tsx), and every other screen has its way back. The page with sessions has AppShell.tsx, whose notes on
// how a screen stays as it is when a window changes hold here too.

export function WorkspaceShell({ screens = workspaceScreens }: { screens?: WorkspaceScreens }) {
  const route = useRoute();
  const layout = useLayout();
  const docMode = useDocMode();
  const { shown: asked, open } = useOpenFile(route, layout !== "phone");
  // A project's page is its folder: a file that is opened there opens beside it, not beside a new screen.
  const projects = useProjects();
  const shown = useMemo(() => folderRoute(asked, projects), [asked, projects]);
  const { shownKey, roomKey } = useRoom(shown);
  // A document over the page: nothing behind it can be used. As the whole page (a phone) it hides the screen too.
  const modal = !!open && docMode !== "beside";
  const covered = !!open && docMode === "cover";
  // The page only shows how it was: a line that says that something goes on stands still (shared/making.css).
  const still = useStore(app, (s) => s.stale);
  const away = useOffline();

  // The page's own downloads for later wait until the first screen stands, and on another one for the hub's answer, but not
  // for a slow hub.
  const { warm } = screens;
  const answered = useStore(app, (s) => s.status !== null && s.projectsCame && !s.stale);
  const stands = useStore(wasWhole, (s) => s.yes) || shown.parts.length > 0;
  const late = useSlow(true);
  const later = late || (answered && stands);
  useEffect(() => (later ? whenIdle(warm) : undefined), [later, warm]);
  useTwoVersions(true);
  useTitleFocus(roomKey);

  return (
    <div data-slot="app-shell" data-side="workspace" data-layout={layout} data-still={still || away || undefined} className="fixed inset-x-0 top-(--app-top,0px) flex h-(--app-height,100dvh) overflow-hidden bg-background text-foreground">
      <Light key="light" />
      <div key="column" data-slot="app-column" className="relative flex h-full min-w-0 flex-1 flex-col">
        <main key="main" data-slot="app-main" inert={modal} className={cn("relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden", covered && "invisible")}>
          <ConnBanner />
          <div key={roomKey} data-slot="screen" className="flex min-h-0 min-w-0 flex-1 flex-col">
            <ScreenBoundary resetKey={shownKey} homeHref="#/">
              {screens.screenFor(shown)}
            </ScreenBoundary>
          </div>
        </main>
      </div>
      {open ? <DocLayer key="doc" open={open} mode={docMode} banner={<ConnBanner />} /> : null}
    </div>
  );
}
