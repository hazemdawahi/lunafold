import type { ComponentProps, ComponentType, ReactNode } from "react";
import type { Route } from "../router.ts";
import { part, type Part } from "./part.tsx";

// The screens that the page has with and without sessions of our own (`app.ourSessions`): files, machines, the hub and the
// pages of Settings. Each is a download of its own; both lists of screens (screens.tsx, workspaceScreens.tsx) take them from
// here, so that a part is one part whichever side shows it. Where a side has something more on one of them, its list gives
// its own (SideScreens).

export const files = () => import("./parts/files.ts");
export const machines = () => import("./parts/machines.ts");
/** Settings with its pages is one download: the screen of each side that opens it is a part of this one. */
export const more = () => import("./parts/more.ts");

type StandIns = typeof import("./parts/waiting.ts");
type PropsOf<K extends keyof StandIns> = ComponentProps<StandIns[K]> & object;
/** A screen comes without its stand-in too: a download of these that failed is no failure of the page. */
const standIns = (): Promise<StandIns | null> => import("./parts/waiting.ts").catch(() => null);
export const Nothing = () => null;
/**
 * What stands in for a screen is a small download of its own, which starts right behind the first picture (preloadShared):
 * no first screen needs it. A screen that is opened before it is there has an empty room for that moment.
 */
export const standIn = <K extends keyof StandIns>(name: K) =>
  part<StandIns | null, PropsOf<K>>(standIns, (m) => (m ? (m[name] as ComponentType<PropsOf<K>>) : Nothing), Nothing);
const FileWaiting = standIn("FileWaiting");
export const SettingsListWaiting = standIn("SettingsListWaiting");

/** An open document: a part of the shell itself. */
export const DocView = part(() => import("./parts/doc.ts"), (m) => m.DocView, standIn("DocWaiting"));

export const EditorScreen = part(() => import("./parts/editor.ts"), (m) => m.EditorScreen, standIn("EditorWaiting"));
const FileViewer = part(files, (m) => m.FileViewer, FileWaiting);
/** The versions, the deleted files and the locks are a sheet or a list on the file's and the folder's own page. */
const HistoryScreen = part(files, (m) => m.HistoryScreen, FileWaiting);
const ShareScreen = part(files, (m) => m.ShareScreen, standIn("ShareWaiting"));
const HubPage = part(machines, (m) => m.HubPage, standIn("HubWaiting"));
const AppPasswordsScreen = part(more, (m) => m.AppPasswordsScreen, () => <SettingsListWaiting title="File apps" />);
const PasskeysScreen = part(more, (m) => m.PasskeysScreen, () => <SettingsListWaiting title="Passkeys" />);
const WebSessionsScreen = part(more, (m) => m.WebSessionsScreen, () => <SettingsListWaiting title="Signed-in browsers" />);
const PasskeyCheck = part(() => import("./parts/passkeyCheck.ts"), (m) => m.PasskeyCheck, Nothing);

/** The screens that both sides have, each in its own way: a folder, the machines, one machine. */
export interface SideScreens {
  FilesScreen: Part<{ ns: string; dir: string }>;
  LocksScreen: Part<{ ns: string; prefix: string }>;
  DeletedScreen: Part<{ ns: string; prefix: string }>;
  MachinesScreen: Part<object>;
  MachinePage: Part<{ id: string }>;
}

/** The screen of an address that both sides have; null for any other. */
export function sharedScreen(r: Route, { FilesScreen, LocksScreen, DeletedScreen, MachinesScreen, MachinePage }: SideScreens): ReactNode | null {
  const [a, b] = r.parts;
  const q = (k: string) => r.query.get(k) ?? "";
  switch (a) {
    case "files":
      if (!b) return null;
      if (q("show") === "locks") return <LocksScreen ns={b} prefix={q("path")} />;
      return <FilesScreen key={`${b}:${q("path")}`} ns={b} dir={q("path")} />;
    case "file":
      if (q("show") === "versions") return <HistoryScreen key={`${b}:${q("path")}`} ns={b ?? ""} path={q("path")} />;
      return <FileViewer key={`${b}:${q("path")}`} ns={b ?? ""} path={q("path")} />;
    case "edit":
      return <EditorScreen key={`${b}:${q("path")}`} ns={b ?? ""} path={q("path")} />;
    case "deleted":
      return <DeletedScreen ns={b ?? ""} prefix={q("prefix")} />;
    case "share":
      return <ShareScreen id={r.query.get("id")} error={r.query.get("error")} />;
    case "machines":
      if (!b) return <MachinesScreen />;
      return b === "hub" ? <HubPage /> : <MachinePage key={b} id={b} />;
    case "passkey-check":
      return <PasskeyCheck />;
    case "settings":
      if (b === "passkeys") return <PasskeysScreen />;
      if (b === "browsers") return <WebSessionsScreen />;
      if (b === "file-apps") return <AppPasswordsScreen />;
      return null;
    default:
      return null;
  }
}

/** Starts the download of what a route shows, where both sides have it, and of the stand-ins. `wide`: from 768 px. */
export function preloadShared(r: Route, wide: boolean, side: SideScreens): void {
  void FileWaiting.preload();
  if (r.query.has("doc") || (wide && r.parts[0] === "file")) void DocView.preload();
  void sharedPart(r, side)?.preload();
}

function sharedPart(r: Route, { FilesScreen, MachinesScreen }: SideScreens): { preload(): Promise<void> } | null {
  switch (r.parts[0]) {
    case "machines":
      return MachinesScreen;
    case "edit":
      return EditorScreen;
    case "file":
    case "files":
    case "deleted":
    case "share":
      return FilesScreen;
    default:
      return null;
  }
}
