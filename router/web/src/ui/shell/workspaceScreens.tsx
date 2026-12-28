import type { ReactNode } from "react";
import { Dashboard } from "../dashboard/Dashboard.tsx";
import { Modal } from "../kit.tsx";
import type { Route } from "../router.ts";
import { part } from "./part.tsx";
import { files, machines, more, preloadShared, SettingsListWaiting, sharedScreen, standIn, type SideScreens } from "./screenParts.tsx";

// The screens of the page without sessions of our own (`app.ourSessions` is false): the first screen, the projects, and what
// both sides have (screenParts.tsx). The first screen is the one root, and every other one has a way back to it. An address
// that only the other side has (a session, Needs you) shows the first screen: no error, and no new address.

const projects = () => import("./parts/projects.ts");
const FolderWaiting = standIn("FolderWaiting");
const AllProjects = part(projects, (m) => m.AllProjects, standIn("AllProjectsWaiting"));
const NoProject = part(projects, (m) => m.NoProject, ({ id, root }) => <FolderWaiting ns={id} dir={root} />);
const side: SideScreens = {
  FilesScreen: part(files, (m) => m.FilesScreen, FolderWaiting),
  LocksScreen: part(files, (m) => m.LocksScreen, ({ ns, prefix }) => <FolderWaiting ns={ns} dir={prefix} />),
  DeletedScreen: part(files, (m) => m.DeletedScreen, ({ ns, prefix }) => <FolderWaiting ns={ns} dir={prefix} />),
  MachinesScreen: part(machines, (m) => m.MachinesScreen, standIn("MachinesWaiting")),
  MachinePage: part(machines, (m) => m.MachinePage, standIn("MachineWaiting")),
};
const SettingsScreen = part(more, (m) => m.SettingsScreen, standIn("SettingsWaiting"));
const TwoVersions = part(() => import("./parts/needs.ts"), (m) => m.NeedsScreen, () => <SettingsListWaiting title="Changed on two machines" back="#/" />);

/** Screen for a route. Old addresses never get here (ui/addresses.ts). */
function workspaceScreenFor(r: Route): ReactNode {
  const shared = sharedScreen(r, side);
  if (shared) return shared;
  const [a, b] = r.parts;
  switch (a) {
    case "projects":
    case "files":
      return <AllProjects />;
    case "p":
      // The page of a project that is known is its folder (folders.ts).
      return b ? <NoProject id={b} root={r.query.get("root") ?? ""} /> : <AllProjects />;
    case "settings":
      return <SettingsScreen />;
    case "needs":
      if (r.query.get("show") === "files") return <TwoVersions filesOnly />;
      break;
  }
  return <Dashboard />;
}

/** Starts the download of what a route shows, before anything renders: beside the sign-in check, not after it. */
export function preloadWorkspace(r: Route, wide: boolean): void {
  preloadShared(r, wide, side);
  const [a] = r.parts;
  if (a === "projects" || a === "p") void AllProjects.preload();
  if (a === "p") void side.FilesScreen.preload();
  if (a === "settings") void SettingsScreen.preload();
}

/** What the shell asks of its screens; a test gives it its own. */
export interface WorkspaceScreens {
  screenFor(r: Route): ReactNode;
  /** Called once the first screen stands and the page is idle: the downloads the next taps need. */
  warm(): void;
}

export const workspaceScreens: WorkspaceScreens = {
  screenFor: workspaceScreenFor,
  warm: () => {
    const parts = [Modal, AllProjects, side.FilesScreen, side.MachinesScreen, SettingsScreen].map((p) => p.preload());
    // The font of code is no part of a first picture: it comes last.
    void Promise.allSettled(parts).then(() => document.fonts?.load('13px "JetBrains Mono"').catch(() => undefined));
  },
};
