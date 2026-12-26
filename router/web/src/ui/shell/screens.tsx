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
import { cn } from "@/lib/utils";

// The screens of the signed-in app: which one a route shows, the place it belongs to, and how its code is loaded.
//
// To add or change a screen:
// 1. Export it from the file of its part under parts/ (parts/projects.ts, parts/machines.ts, ...). A part is one
//    download; only Home and Needs you are in the start-up bundle.
// 2. Name it below with part() and the skeleton it waits with (shared/Waiting.tsx, parts/waiting.ts), and give it its
//    route in screenFor().
// 3. A screen is `{ tab, node }`: it fills the room the shell gives it (start from Page in shared/Page.tsx) and is its
//    own judge of how wide its content gets.

const chat = () => import("./parts/chat.ts");
const files = () => import("./parts/files.ts");
const projects = () => import("./parts/projects.ts");
const machines = () => import("./parts/machines.ts");
const more = () => import("./parts/more.ts");
const agents = () => import("./parts/agents.ts");

type StandIns = typeof import("./parts/waiting.ts");
type PropsOf<K extends keyof StandIns> = ComponentProps<StandIns[K]> & object;
/** A screen comes without its stand-in too: a download of these that failed is no failure of the page. */
const standIns = (): Promise<StandIns | null> => import("./parts/waiting.ts").catch(() => null);
const Nothing = () => null;
/**
 * What stands in for a screen is a small download of its own, which starts right behind the first picture (preloadFor):
 * no first screen needs it. A screen that is opened before it is there has an empty room for that moment.
 */
const standIn = <K extends keyof StandIns>(name: K) =>
  part<StandIns | null, PropsOf<K>>(standIns, (m) => (m ? (m[name] as ComponentType<PropsOf<K>>) : Nothing), Nothing);
const FolderWaiting = standIn("FolderWaiting");
const FileWaiting = standIn("FileWaiting");
const SettingsListWaiting = standIn("SettingsListWaiting");

/** Keeps the sidebar's place in the row until its code is there, so the screen does not jump when it comes. */
function SidebarWaiting({ collapsed }: { collapsed: boolean }) {
  return <div data-slot="sidebar-loading" aria-hidden="true" className={cn("relative h-dvh shrink-0 border-r", collapsed ? "w-[calc(4rem+env(safe-area-inset-left,0px))]" : "w-[calc(18rem+env(safe-area-inset-left,0px))]")} />;
}

/** The sidebar (from 768 px), an open document and the sheets: parts of the shell itself that a first screen may not need. */
export const AppSidebar = part(() => import("./parts/sidebar.ts"), (m) => m.AppSidebar, SidebarWaiting);
export const DocView = part(() => import("./parts/doc.ts"), (m) => m.DocView, standIn("DocWaiting"));
export const SearchDialog = part(() => import("./parts/search.ts"), (m) => m.SearchDialog, () => null);
/** A tap on New session is answered at once: its room stands there in its shape while its code comes. */
export const NewSessionSheet = part(() => import("./parts/newSession.ts"), (m) => m.NewSessionSheet, standIn("NewSessionWaiting"));

const SessionScreen = part(chat, (m) => m.SessionScreen, SessionWaiting);
const EditorScreen = part(() => import("./parts/editor.ts"), (m) => m.EditorScreen, standIn("EditorWaiting"));
const FilesScreen = part(files, (m) => m.FilesScreen, FolderWaiting);
const FileViewer = part(files, (m) => m.FileViewer, FileWaiting);
/** The versions, the deleted files and the locks are a sheet or a list on the file's and the folder's own page. */
const HistoryScreen = part(files, (m) => m.HistoryScreen, FileWaiting);
const DeletedScreen = part(files, (m) => m.DeletedScreen, ({ ns, prefix }) => <FolderWaiting ns={ns} dir={prefix} />);
const LocksScreen = part(files, (m) => m.LocksScreen, ({ ns, prefix }) => <FolderWaiting ns={ns} dir={prefix} />);
const ShareScreen = part(files, (m) => m.ShareScreen, standIn("ShareWaiting"));
const ProjectsScreen = part(projects, (m) => m.ProjectsScreen, standIn("ProjectsWaiting"));
const ProjectScreen = part(projects, (m) => m.ProjectScreen, standIn("ProjectWaiting"));
const MachinesScreen = part(machines, (m) => m.MachinesScreen, standIn("MachinesWaiting"));
const MachinePage = part(machines, (m) => m.MachinePage, standIn("MachineWaiting"));
const HubPage = part(machines, (m) => m.HubPage, standIn("HubWaiting"));
const SettingsScreen = part(more, (m) => m.SettingsScreen, standIn("SettingsWaiting"));
const AppPasswordsScreen = part(more, (m) => m.AppPasswordsScreen, () => <SettingsListWaiting title="File apps" />);
const PasskeysScreen = part(more, (m) => m.PasskeysScreen, () => <SettingsListWaiting title="Passkeys" />);
const WebSessionsScreen = part(more, (m) => m.WebSessionsScreen, () => <SettingsListWaiting title="Signed-in browsers" />);
const AgentsScreen = part(agents, (m) => m.AgentsScreen, () => <SettingsListWaiting title="Agents" />);
const PasskeyCheck = part(() => import("./parts/passkeyCheck.ts"), (m) => m.PasskeyCheck, Nothing);
const AgentPage = part(agents, (m) => m.AgentPage, ({ kind }) => <SettingsListWaiting title={agentName(kind)} back={AGENTS_HREF} />);

export interface Screen {
  /** The place whose tab bar stands under the screen on a phone; null is a full screen with a back arrow. */
  tab: NavTab["id"] | null;
  node: ReactNode;
}

/** Screen for a route, and the place it belongs to. Old addresses never get here (ui/addresses.ts). */
export function screenFor(r: Route): Screen {
  const [a, b] = r.parts;
  const q = (k: string) => r.query.get(k) ?? "";
  switch (a) {
    case "needs":
      return { tab: null, node: <NeedsScreen filesOnly={q("show") === "files"} /> };
    case "s":
      if (b) return { tab: null, node: <SessionScreen key={b} sessionId={b} /> };
      break;
    case "projects":
      return { tab: "projects", node: <ProjectsScreen /> };
    case "p":
      return { tab: "projects", node: b ? <ProjectScreen key={`${b}:${q("root")}`} id={b} root={q("root")} /> : <ProjectsScreen /> };
    case "files":
      if (!b) return { tab: "projects", node: <ProjectsScreen /> };
      if (q("show") === "locks") return { tab: "projects", node: <LocksScreen ns={b} prefix={q("path")} /> };
      return { tab: "projects", node: <FilesScreen key={`${b}:${q("path")}`} ns={b} dir={q("path")} /> };
    case "file":
      if (q("show") === "versions") return { tab: null, node: <HistoryScreen key={`${b}:${q("path")}`} ns={b ?? ""} path={q("path")} /> };
      return { tab: null, node: <FileViewer key={`${b}:${q("path")}`} ns={b ?? ""} path={q("path")} /> };
    case "edit":
      return { tab: null, node: <EditorScreen key={`${b}:${q("path")}`} ns={b ?? ""} path={q("path")} /> };
    case "deleted":
      return { tab: "projects", node: <DeletedScreen ns={b ?? ""} prefix={q("prefix")} /> };
    case "share":
      return { tab: null, node: <ShareScreen id={r.query.get("id")} error={r.query.get("error")} /> };
    case "machines":
      if (!b) return { tab: "machines", node: <MachinesScreen /> };
      return { tab: null, node: b === "hub" ? <HubPage /> : <MachinePage key={b} id={b} /> };
    case "passkey-check":
      return { tab: null, node: <PasskeyCheck /> };
    case "settings":
      switch (b) {
        case "passkeys":
          return { tab: null, node: <PasskeysScreen /> };
        case "browsers":
          return { tab: null, node: <WebSessionsScreen /> };
        case "file-apps":
          return { tab: null, node: <AppPasswordsScreen /> };
        case "agents":
          return { tab: null, node: r.parts[2] ? <AgentPage key={r.parts[2]} kind={r.parts[2]} /> : <AgentsScreen /> };
        default:
          return { tab: null, node: <SettingsScreen /> };
      }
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
  void FolderWaiting.preload();
  if (wide) void AppSidebar.preload();
  if (r.query.has("doc") || (wide && r.parts[0] === "file")) void DocView.preload();
  void screenOf(r)?.preload();
}

function screenOf(r: Route): { preload(): Promise<void> } | null {
  switch (r.parts[0]) {
    case "s":
      return r.parts[1] ? SessionScreen : null;
    case "projects":
    case "p":
      return ProjectsScreen;
    case "machines":
      return MachinesScreen;
    case "settings":
      return SettingsScreen;
    case "edit":
      return EditorScreen;
    case "needs":
    case undefined:
      return NeedItem;
    case "file":
    case "files":
    case "deleted":
    case "share":
      return FilesScreen;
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
    const parts = [Modal, NewSessionSheet, SessionScreen, ProjectsScreen, MachinesScreen, FilesScreen, SettingsScreen].map((p) => p.preload());
    // What asks in a session is a download of its own, which only the chat knows.
    const cards = chat().then((m) => m.preloadCards());
    preloadPicks();
    // The font of code is no part of a first picture. It comes last, and is there before the first block of code shows.
    void Promise.allSettled([...parts, cards]).then(() => document.fonts?.load('13px "JetBrains Mono"').catch(() => undefined));
  },
};
