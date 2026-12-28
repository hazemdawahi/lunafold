import type { ComponentProps, ComponentType, ReactNode } from "react";
import { agentName, AGENTS_HREF } from "../../state/agents.ts";
import { HomeScreen } from "../home/HomeScreen.tsx";
import { Modal } from "../kit.tsx";
import { NeedItem } from "../home/needs.tsx";
import { NeedsScreen } from "../home/NeedsScreen.tsx";
import type { Route } from "../router.ts";
import { SessionWaiting } from "../sessions/waiting.tsx";
import { preloadPicks } from "../shared/Pick.tsx";
import type { NavTab } from "./nav.ts";
import { part } from "./part.tsx";
import { Nothing, preloadShared, SettingsListWaiting, sharedScreen, standIn, type SideScreens } from "./screenParts.tsx";
import { cn } from "@/lib/utils";

// The screens of the page with sessions of our own (`app.ourSessions`): which one a route shows, the place it belongs to, and
// how its code is loaded. The page without them has workspaceScreens.tsx.
//
// To add or change a screen:
// 1. Export it from the file of its part under parts/ (parts/ours/projects.ts, parts/machines.ts, ...). A part is one
//    download; only Home and Needs you come with the shell.
// 2. Name it below with part() and the skeleton it waits with (shared/Waiting.tsx, parts/waiting.ts), and give it its
//    route in screenFor(). One that both sides have stands in screenParts.tsx.
// 3. A screen is `{ tab, node }`: it fills the room the shell gives it (start from Page in shared/Page.tsx) and is its
//    own judge of how wide its content gets.

const chat = () => import("./parts/chat.ts");
const projects = () => import("./parts/ours/projects.ts");
const agents = () => import("./parts/agents.ts");
const files = () => import("./parts/ours/files.ts");
const machines = () => import("./parts/ours/machines.ts");

type StandIns = typeof import("./parts/ours/waiting.ts");
type PropsOf<K extends keyof StandIns> = ComponentProps<StandIns[K]> & object;
/** What stands in for the screens that only this side has: as in screenParts.tsx, a download that failed is no failure. */
const standIns = (): Promise<StandIns | null> => import("./parts/ours/waiting.ts").catch(() => null);
const ourStandIn = <K extends keyof StandIns>(name: K) => part<StandIns | null, PropsOf<K>>(standIns, (m) => (m ? (m[name] as ComponentType<PropsOf<K>>) : Nothing), Nothing);
const FolderWaiting = ourStandIn("OurFolderWaiting");
const MachinesWaiting = ourStandIn("MachinesWaiting");

/** Keeps the sidebar's place in the row until its code is there, so the screen does not jump when it comes. */
function SidebarWaiting({ collapsed }: { collapsed: boolean }) {
  return <div data-slot="sidebar-loading" aria-hidden="true" className={cn("relative h-dvh shrink-0 border-r", collapsed ? "w-[calc(4rem+env(safe-area-inset-left,0px))]" : "w-[calc(18rem+env(safe-area-inset-left,0px))]")} />;
}

/** The sidebar (from 768 px) and the sheets: parts of the shell itself that a first screen may not need. */
export const AppSidebar = part(() => import("./parts/sidebar.ts"), (m) => m.AppSidebar, SidebarWaiting);
export const SearchDialog = part(() => import("./parts/search.ts"), (m) => m.SearchDialog, () => null);
/** A tap on New session is answered at once: its room stands there in its shape while its code comes. */
export const NewSessionSheet = part(() => import("./parts/newSession.ts"), (m) => m.NewSessionSheet, ourStandIn("NewSessionWaiting"));

const SessionScreen = part(chat, (m) => m.SessionScreen, SessionWaiting);
const ProjectsScreen = part(projects, (m) => m.ProjectsScreen, ourStandIn("ProjectsWaiting"));
const ProjectScreen = part(projects, (m) => m.ProjectScreen, ourStandIn("ProjectWaiting"));
const SettingsScreen = part(() => import("./parts/ours/more.ts"), (m) => m.OurSettingsScreen, ourStandIn("OurSettingsWaiting"));
/** The screens of both sides, with what sessions add to them: a project's tabs, and the sessions and agents of a machine. */
const side: SideScreens = {
  FilesScreen: part(files, (m) => m.OurFilesScreen, FolderWaiting),
  LocksScreen: part(files, (m) => m.OurLocksScreen, ({ ns, prefix }) => <FolderWaiting ns={ns} dir={prefix} />),
  DeletedScreen: part(files, (m) => m.OurDeletedScreen, ({ ns, prefix }) => <FolderWaiting ns={ns} dir={prefix} />),
  MachinesScreen: part(machines, (m) => m.OurMachinesScreen, () => <MachinesWaiting place />),
  MachinePage: part(machines, (m) => m.OurMachinePage, standIn("MachineWaiting")),
};
const AgentsScreen = part(agents, (m) => m.AgentsScreen, () => <SettingsListWaiting title="Agents" />);
const AgentPage = part(agents, (m) => m.AgentPage, ({ kind }) => <SettingsListWaiting title={agentName(kind)} back={AGENTS_HREF} />);

export interface Screen {
  /** The place whose tab bar stands under the screen on a phone; null is a full screen with a back arrow. */
  tab: NavTab["id"] | null;
  node: ReactNode;
}

/** The place of a screen that both sides have. */
function tabOf({ parts: [a, b] }: Route): Screen["tab"] {
  if (a === "files" || a === "deleted") return "projects";
  return a === "machines" && !b ? "machines" : null;
}

/** Screen for a route, and the place it belongs to. Old addresses never get here (ui/addresses.ts). */
export function screenFor(r: Route): Screen {
  const shared = sharedScreen(r, side);
  if (shared) return { tab: tabOf(r), node: shared };
  const [a, b] = r.parts;
  const q = (k: string) => r.query.get(k) ?? "";
  switch (a) {
    case "needs":
      return { tab: null, node: <NeedsScreen filesOnly={q("show") === "files"} /> };
    case "s":
      if (b) return { tab: null, node: <SessionScreen key={b} sessionId={b} /> };
      break;
    case "projects":
    case "files":
      return { tab: "projects", node: <ProjectsScreen /> };
    case "p":
      return { tab: "projects", node: b ? <ProjectScreen key={`${b}:${q("root")}`} id={b} root={q("root")} /> : <ProjectsScreen /> };
    case "settings":
      if (b === "agents") return { tab: null, node: r.parts[2] ? <AgentPage key={r.parts[2]} kind={r.parts[2]} /> : <AgentsScreen /> };
      return { tab: null, node: <SettingsScreen /> };
  }
  return { tab: "home", node: <HomeScreen /> };
}

/**
 * What the sidebar marks for a route: its place, or Settings. A full screen has one too, but saving shared files and a
 * session: that one is marked itself, in the tree.
 */
export function placeOf(r: Route, screen: Screen): NavTab["id"] | "settings" | null {
  if (screen.tab) return screen.tab;
  switch (r.parts[0]) {
    case "needs":
      return "home";
    case "machines":
      return "machines";
    case "settings":
    case "passkey-check":
      return "settings";
    case "s":
    case "share":
      return null;
    default:
      return "projects";
  }
}

/** Starts the download of what a route shows, before anything renders: beside the sign-in check, not after it. */
export function preloadFor(r: Route, wide: boolean): void {
  preloadShared(r, wide, side);
  void FolderWaiting.preload();
  if (wide) void AppSidebar.preload();
  void screenOf(r)?.preload();
}

function screenOf(r: Route): { preload(): Promise<void> } | null {
  switch (r.parts[0]) {
    case "s":
      return r.parts[1] ? SessionScreen : null;
    case "projects":
    case "p":
      return ProjectsScreen;
    case "settings":
      return SettingsScreen;
    case "needs":
    case undefined:
      return NeedItem;
    default:
      return null;
  }
}

/** What the shell asks of its screens; a test gives it its own. */
export interface Screens {
  screenFor(r: Route): Screen;
  /** Called once the first screen has what it asked the hub for and the page is idle: the downloads the next taps need. */
  warm(): void;
}

export const appScreens: Screens = {
  screenFor,
  warm: () => {
    const parts = [Modal, NewSessionSheet, SessionScreen, ProjectsScreen, side.MachinesScreen, side.FilesScreen, SettingsScreen].map((p) => p.preload());
    // What asks in a session is a download of its own, which only the chat knows.
    const cards = chat().then((m) => m.preloadCards());
    preloadPicks();
    // The font of code is no part of a first picture. It comes last, and is there before the first block of code shows.
    void Promise.allSettled([...parts, cards]).then(() => document.fonts?.load('13px "JetBrains Mono"').catch(() => undefined));
  },
};
