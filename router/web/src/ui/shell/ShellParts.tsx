import { useCallback, useEffect, useRef } from "react";
import { parentOf } from "../../files/paths.ts";
import { app } from "../../state/app.ts";
import { docParam, parseDocParam, type DocRef } from "../../state/docLinks.ts";
import { watchTwoVersions } from "../../state/needs.ts";
import { useStore } from "../../state/store.ts";
import { focusIsLost } from "../focus.ts";
import { href, hrefWith, screenKey, type Route } from "../router.ts";
import type { OpenDoc } from "./DocLayer.tsx";
import { Button } from "@/components/ui/button";

// What both shells are made of: the page with sessions of our own (AppShell.tsx) and the one without (WorkspaceShell.tsx).

/**
 * What stops live updates for good, until the owner does something. A connection that is only gone for now is the quiet
 * line under the screen's top bar (shared/Lines.tsx OfflineLine).
 */
export function ConnBanner() {
  const conn = useStore(app, (s) => s.conn);
  let text: string;
  let reload = true;
  if (conn.kind === "upgrade_required") text = "A newer version is available.";
  else if (conn.kind === "replaced") text = "Live updates stopped (this page connected too often).";
  else if (conn.kind === "forbidden") {
    text = "Live updates were refused. Reload the page.";
    reload = false;
  } else return null;
  return (
    <div data-slot="conn-banner" role="alert" className="relative z-20 flex shrink-0 items-center justify-center gap-3 bg-(--ask) px-4 pt-[calc(env(safe-area-inset-top)+0.375rem)] pb-1.5 text-center type-quiet">
      {text}
      {reload ? (
        <Button variant="outline" size="sm" className="border-(--ask-line) bg-transparent" onClick={() => location.reload()}>
          Reload
        </Button>
      ) : null}
    </div>
  );
}

/**
 * When a screen goes and takes the focus with it (a row that was opened, a button in its top bar), the title of the new
 * screen gets the focus: the keyboard and a screen reader go on there and not at the top of the page. A focus that is
 * somewhere of its own stays there (a link of the sidebar), and so does the page's first screen.
 */
export function useTitleFocus(room: string): void {
  const first = useRef(true);
  useEffect(() => {
    if (first.current) return void (first.current = false);
    if (!focusIsLost()) return;
    document.querySelector<HTMLElement>('[data-slot="app-main"] h1[tabindex="-1"]')?.focus({ preventScroll: true });
  }, [room]);
}

/** Runs once the browser has nothing to do, or soon after where it cannot say (Safari). */
export function whenIdle(run: () => void): () => void {
  if (typeof window.requestIdleCallback === "function") {
    const id = window.requestIdleCallback(run, { timeout: 4000 });
    return () => window.cancelIdleCallback(id);
  }
  const t = window.setTimeout(run, 1500);
  return () => window.clearTimeout(t);
}

/**
 * Files that two machines changed need the owner: asked for once the first screen shows (state/needs.ts), or `atOnce` where
 * that screen waits for the answer (dashboard/Dashboard.tsx).
 */
export function useTwoVersions(atOnce = false): void {
  useEffect(() => {
    if (atOnce) return watchTwoVersions();
    let stop: (() => void) | null = null;
    const cancel = whenIdle(() => (stop = watchTwoVersions()));
    return () => {
      cancel();
      stop?.();
    };
  }, [atOnce]);
}

/**
 * Which screen a route shows, and the file that is open with it. `wide`: there is room for a file beside its folder or over
 * it, from 768 px.
 */
export function useOpenFile(route: Route, wide: boolean): { shown: Route; open: OpenDoc | null } {
  const routeKey = hrefWith(route, {});

  // A file opened beside a screen is part of the route: `?doc=<space>:<path>` (state/docLinks.ts).
  const linkTo = useCallback((ref: DocRef) => hrefWith(route, { doc: docParam(ref) }), [route]);
  const doc = parseDocParam(route.query.get("doc"));
  let open: OpenDoc | null = doc ? { doc, closeHref: hrefWith(route, { doc: null }), linkTo } : null;

  // A file's own route (`#/file/<space>?path=`) shows in one of two ways. Where there is a sidebar the file opens as
  // a document with its folder as the screen; on a phone it is the whole file screen, which `full=1` asks for at any
  // width (history, rename, delete). Which of the two is settled when the route is entered, not again when the width
  // changes: a file screen in use must not turn into a folder because the phone was turned.
  let shown = route;
  const [kind, id] = route.parts;
  const path = route.query.get("path") ?? "";
  const fileRoute = !open && kind === "file" && !!id && !!path && route.query.get("full") !== "1";
  const settled = useRef<{ key: string; asDocument: boolean } | null>(null);
  if (!fileRoute) settled.current = null;
  else if (settled.current?.key !== routeKey) settled.current = { key: routeKey, asDocument: wide };
  if (fileRoute && id && settled.current?.asDocument) {
    const dir = parentOf(path);
    shown = { parts: ["files", id], query: new URLSearchParams(dir ? { path: dir } : {}) };
    open = { doc: { ns: id, path }, closeHref: href(["files", id], { path: dir || undefined }), linkTo: (ref) => href(["file", ref.ns], { path: ref.path }) };
  }
  return { shown, open };
}

/**
 * The room of a screen: another screen is another room, which fades in with a mouse (index.css). `kin`: from one session to
 * another, where only the words fade in.
 */
export function useRoom(shown: Route): { shownKey: string; roomKey: string; kin: boolean } {
  const shownKey = hrefWith(shown, { doc: null });
  const roomKey = screenKey(shown);
  const room = useRef({ key: roomKey, kind: shown.parts[0], kin: false });
  if (room.current.key !== roomKey) room.current = { key: roomKey, kind: shown.parts[0], kin: shown.parts[0] === "s" && room.current.kind === "s" };
  return { shownKey, roomKey, kin: room.current.kin };
}
