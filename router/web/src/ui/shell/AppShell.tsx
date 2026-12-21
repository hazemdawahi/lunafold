import { useCallback, useEffect, useRef, useState } from "react";
import { parentOf } from "../../files/paths.ts";
import { app, getViewer } from "../../state/app.ts";
import { docParam, parseDocParam, type DocRef } from "../../state/docLinks.ts";
import { useStore } from "../../state/store.ts";
import { href, hrefWith, useRoute } from "../router.ts";
import { NewSessionSheet } from "../sessions/NewSessionSheet.tsx";
import { BottomTabs } from "./BottomTabs.tsx";
import { DocLayer, type OpenDoc } from "./DocLayer.tsx";
import { useDocMode, useLayout, type Layout } from "./layout.ts";
import { TABS } from "./nav.ts";
import { ScreenBoundary } from "./ScreenBoundary.tsx";
import { AppSidebar, appScreens, placeOf, type Screens } from "./screens.tsx";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// The app shell (docs/LAUNCH.md item 14): one layout for every width.
//
//   <div app-shell>
//     sidebar      from 768 px (collapsed to icons under 1024 px); its code is downloaded when it first shows
//     <div column>
//       <main>     always, and always here: the screen for the route
//       tabs       under 768 px, under a screen that belongs to a place
//     </div>
//     document     while a file is open (DocLayer.tsx): beside the screen, over it, or as the whole page
//   </div>
//
// The screen is the same element at the same place whatever the width and whether or not a file is open. The sidebar,
// the tabs and the document are its siblings and come and go around it, so a window that is resized, a phone that is
// turned (844 px wide on its side) and a file that opens over the chat all leave the screen as it was: what is typed,
// an open sheet, the place in a list, and nothing is fetched again.

function ConnBanner() {
  const conn = useStore(app, (s) => s.conn);
  let text: string;
  let action: { label: string; run: () => void } | null = null;
  let alert = true;
  if (conn.kind === "waiting" && conn.attempt >= 1) {
    text = "Reconnecting…";
    action = { label: "Retry now", run: () => getViewer()?.checkHealth() };
    alert = false;
  } else if (conn.kind === "upgrade_required") {
    text = "A newer version is available.";
    action = { label: "Reload", run: () => location.reload() };
  } else if (conn.kind === "replaced") {
    text = "Live updates stopped (this page connected too often).";
    action = { label: "Reload", run: () => location.reload() };
  } else if (conn.kind === "forbidden") {
    text = "Live updates were refused. Reload the page.";
  } else return null;
  return (
    <div data-slot="conn-banner" role={alert ? "alert" : "status"} className="flex shrink-0 items-center justify-center gap-3 border-b border-amber-600/30 bg-amber-500/15 px-3 py-1.5 text-center text-[13px] dark:border-brand-gold/30 dark:bg-brand-gold/10">
      {text}
      {action ? (
        <Button variant="outline" size="xs" className="rounded-full bg-background/60" onClick={action.run}>
          {action.label}
        </Button>
      ) : null}
    </div>
  );
}

/** The four places as plain links: what stands in for the sidebar or the tabs if they fail, so the app can be left. */
function PlainNav({ layout, active }: { layout: Layout; active: string | null }) {
  const wide = layout !== "phone";
  return (
    <nav aria-label="Main" data-slot="plain-nav" className={cn("flex shrink-0 bg-sidebar", wide ? "h-dvh w-12 flex-col items-center gap-1 border-r border-sidebar-border py-3" : "border-t pb-[env(safe-area-inset-bottom)]")}>
      {TABS.map((t) => (
        <a
          key={t.id}
          href={t.href}
          aria-label={t.label}
          title={t.label}
          aria-current={active === t.id ? "page" : undefined}
          className={cn(
            "grid place-items-center rounded-lg text-muted-foreground outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 aria-[current=page]:text-brand-violet-deep dark:aria-[current=page]:text-brand-lilac",
            wide ? "size-9" : "min-h-[58px] flex-1",
          )}
        >
          <t.icon aria-hidden="true" className="size-5" />
        </a>
      ))}
    </nav>
  );
}

const closeAsked = () => app.set({ openRequest: null });

/** Runs once the browser has nothing to do, or soon after where it cannot say (Safari). */
function whenIdle(run: () => void): () => void {
  if (typeof window.requestIdleCallback === "function") {
    const id = window.requestIdleCallback(run, { timeout: 4000 });
    return () => window.cancelIdleCallback(id);
  }
  const t = window.setTimeout(run, 1500);
  return () => window.clearTimeout(t);
}

export function AppShell({ screens = appScreens }: { screens?: Screens }) {
  const route = useRoute();
  const layout = useLayout();
  const docMode = useDocMode();
  const wide = layout !== "phone";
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

  const screen = screens.screenFor(shown);
  const screenKey = hrefWith(shown, { doc: null });
  const place = placeOf(route, screen);
  // A document over the page: nothing behind it can be used. As the whole page (a phone) it hides the screen too.
  const modal = !!open && docMode !== "beside";
  const covered = !!open && docMode === "cover";

  // The sidebar's New session sheet belongs to no screen and not to the sidebar either: it stays open, with what is
  // typed in it, when the sidebar goes because the window got narrow. It closes when the page goes elsewhere (Back).
  const [creating, setCreating] = useState(false);
  const newSession = useCallback(() => setCreating(true), []);
  const closeNewSession = useCallback(() => setCreating(false), []);
  // The question of a request that waits for its folder's trust (state/app.ts), from the list or by itself, does too.
  const asked = useStore(app, (s) => s.openRequest);
  useEffect(() => {
    const close = () => {
      closeNewSession();
      closeAsked();
    };
    window.addEventListener("hashchange", close);
    return () => window.removeEventListener("hashchange", close);
  }, [closeNewSession]);

  const { warm } = screens;
  useEffect(() => whenIdle(warm), [warm]);

  return (
    <div data-slot="app-shell" data-layout={layout} className="flex h-dvh w-full overflow-hidden bg-background text-foreground">
      {wide ? (
        <ScreenBoundary key="sidebar" resetKey={layout} fallback={<PlainNav layout={layout} active={place} />}>
          <AppSidebar tab={place} sessionId={kind === "s" ? (id ?? null) : null} collapsed={layout === "tablet"} inert={modal} onNewSession={newSession} />
        </ScreenBoundary>
      ) : null}
      <div key="column" data-slot="app-column" className="flex h-dvh min-w-0 flex-1 flex-col">
        <main key="main" data-slot="app-main" inert={modal} className={cn("relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background", covered && "invisible")}>
          <ConnBanner />
          <ScreenBoundary resetKey={screenKey} homeHref={wide || screen.tab ? undefined : "#/"}>
            {screen.node}
          </ScreenBoundary>
        </main>
        {!wide && screen.tab && !open ? (
          <ScreenBoundary key="tabs" resetKey={screen.tab} fallback={<PlainNav layout={layout} active={screen.tab} />}>
            <BottomTabs active={screen.tab} />
          </ScreenBoundary>
        ) : null}
      </div>
      {open ? <DocLayer key="doc" open={open} mode={docMode} banner={<ConnBanner />} /> : null}
      {creating ? <NewSessionSheet key="new-session" onClose={closeNewSession} /> : null}
      {asked ? <NewSessionSheet key={asked.requestId} asked={asked} onClose={closeAsked} /> : null}
    </div>
  );
}
