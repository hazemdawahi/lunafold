import type { ReactNode } from "react";
import type { Route } from "../router.ts";
import { SessionsScreen } from "../sessions/SessionsScreen.tsx";
import type { NavTab } from "./nav.ts";
import { part } from "./part.tsx";
import { cn } from "@/lib/utils";

// The screens of the signed-in app: which one a route shows, the place it belongs to, and how its code is loaded.
//
// To add or change a screen:
// 1. Export it from the file of its place under parts/ (parts/files.ts, parts/more.ts, ...). A place is one download;
//    only the list of sessions is part of the start-up bundle.
// 2. Name it below with part(), and give it its route in screenFor().
// 3. A screen is `{ tab, node }`: it fills the room the shell gives it (start from a `flex min-h-0 min-w-0 flex-1
//    flex-col` root with ScreenHeader on top) and is its own judge of how wide its content gets.

const chat = () => import("./parts/chat.ts");
const files = () => import("./parts/files.ts");
const more = () => import("./parts/more.ts");

/** Keeps the sidebar's place in the row until its code is there, so the screen does not jump when it comes. */
function SidebarWaiting({ collapsed }: { collapsed: boolean }) {
  return <div data-slot="sidebar-loading" aria-hidden="true" className={cn("h-dvh shrink-0 border-r border-sidebar-border bg-sidebar", collapsed ? "w-12" : "w-[18.5rem]")} />;
}

/** The sidebar (from 768 px) and an open document: parts of the shell itself that a first screen may not need. */
export const AppSidebar = part(() => import("./parts/sidebar.ts"), (m) => m.AppSidebar, SidebarWaiting);
export const DocView = part(() => import("./parts/doc.ts"), (m) => m.DocView);

const SessionScreen = part(chat, (m) => m.SessionScreen);
const StatusScreen = part(() => import("./parts/status.ts"), (m) => m.StatusScreen);
const EditorScreen = part(() => import("./parts/editor.ts"), (m) => m.EditorScreen);
const FilesScreen = part(files, (m) => m.FilesScreen);
const SpacePicker = part(files, (m) => m.SpacePicker);
const FileViewer = part(files, (m) => m.FileViewer);
const HistoryScreen = part(files, (m) => m.HistoryScreen);
const DeletedScreen = part(files, (m) => m.DeletedScreen);
const ConflictsScreen = part(files, (m) => m.ConflictsScreen);
const LocksScreen = part(files, (m) => m.LocksScreen);
const ShareScreen = part(files, (m) => m.ShareScreen);
const MoreScreen = part(more, (m) => m.MoreScreen);
const OpenedInAppScreen = part(more, (m) => m.OpenedInAppScreen);
const SettingsScreen = part(more, (m) => m.SettingsScreen);
const AppPasswordsScreen = part(more, (m) => m.AppPasswordsScreen);
const DevicesScreen = part(more, (m) => m.DevicesScreen);
const PasskeysScreen = part(more, (m) => m.PasskeysScreen);
const WebSessionsScreen = part(more, (m) => m.WebSessionsScreen);

export interface Screen {
  /** The place the screen belongs to; null is a full screen: no tab bar under it on a phone. */
  tab: NavTab["id"] | null;
  node: ReactNode;
}

/** Screen for a route, and the place it belongs to. */
export function screenFor(r: Route): Screen {
  const [a, b] = r.parts;
  const q = (k: string) => r.query.get(k) ?? "";
  const sessions: Screen = { tab: "sessions", node: <SessionsScreen /> };
  switch (a) {
    case undefined:
    case "sessions":
      return sessions;
    case "s":
      return b ? { tab: null, node: <SessionScreen key={b} sessionId={b} /> } : sessions;
    case "status":
      return { tab: "status", node: <StatusScreen /> };
    case "files":
      return { tab: "files", node: b ? <FilesScreen key={`${b}:${q("path")}`} ns={b} dir={q("path")} /> : <SpacePicker /> };
    case "file":
      return { tab: null, node: <FileViewer key={`${b}:${q("path")}`} ns={b ?? ""} path={q("path")} /> };
    case "edit":
      return { tab: null, node: <EditorScreen key={`${b}:${q("path")}`} ns={b ?? ""} path={q("path")} /> };
    case "history":
      return { tab: null, node: <HistoryScreen ns={b ?? ""} path={q("path")} /> };
    case "deleted":
      return { tab: null, node: <DeletedScreen ns={b ?? ""} prefix={q("prefix")} /> };
    case "conflicts":
      return { tab: null, node: <ConflictsScreen ns={b ?? ""} /> };
    case "locks":
      return { tab: null, node: <LocksScreen ns={b ?? ""} prefix={q("prefix")} /> };
    case "share":
      return { tab: null, node: <ShareScreen id={r.query.get("id")} error={r.query.get("error")} /> };
    case "more":
      switch (b) {
        case "app-passwords":
          return { tab: "more", node: <AppPasswordsScreen /> };
        case "passkeys":
          return { tab: "more", node: <PasskeysScreen /> };
        case "web-sessions":
          return { tab: "more", node: <WebSessionsScreen /> };
        case "devices":
          return { tab: "more", node: <DevicesScreen /> };
        case "opened":
          return { tab: "more", node: <OpenedInAppScreen /> };
        case "settings":
          return { tab: "more", node: <SettingsScreen /> };
        default:
          return { tab: "more", node: <MoreScreen /> };
      }
    default:
      return sessions;
  }
}

/** The place a route belongs to where the places always show (the sidebar): a full screen has one too. */
export function placeOf(r: Route, screen: Screen): NavTab["id"] | null {
  if (screen.tab) return screen.tab;
  const a = r.parts[0];
  return a === "s" ? "sessions" : a === "share" ? null : "files";
}

/** Starts the download of what a route shows, before anything renders: beside the sign-in check, not after it. */
export function preloadFor(r: Route, wide: boolean): void {
  if (wide) AppSidebar.preload();
  if (r.query.has("doc")) DocView.preload();
  switch (r.parts[0]) {
    case "s":
      if (r.parts[1]) SessionScreen.preload();
      return;
    case "status":
      return StatusScreen.preload();
    case "edit":
      return EditorScreen.preload();
    case "more":
      return MoreScreen.preload();
    case "file":
      if (wide) DocView.preload();
      return FilesScreen.preload();
    case "files":
    case "history":
    case "deleted":
    case "conflicts":
    case "locks":
    case "share":
      return FilesScreen.preload();
    default:
      return;
  }
}

/** What the shell asks of its screens; a test gives it its own. */
export interface Screens {
  screenFor(r: Route): Screen;
  /** Called once the first screen shows and the page is idle: the download the next tap most likely needs. */
  warm(): void;
}

export const appScreens: Screens = { screenFor, warm: () => SessionScreen.preload() };
