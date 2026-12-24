import { useCallback, useEffect, useRef, useState } from "react";
import { D } from "../../contract.ts";
import { parentOf } from "../../files/paths.ts";
import { app, closeNewSession, openNewSession } from "../../state/app.ts";
import { useWordsComing } from "../../state/details.ts";
import { docParam, parseDocParam, type DocRef } from "../../state/docLinks.ts";
import { watchTwoVersions } from "../../state/needs.ts";
import { useStore } from "../../state/store.ts";
import { focusIsLost } from "../focus.ts";
import { useOffline } from "../hooks.ts";
import { href, hrefWith, screenKey, useRoute } from "../router.ts";
import { Light } from "../shared/Ground.tsx";
import { BottomTabs } from "./BottomTabs.tsx";
import { DocLayer, type OpenDoc } from "./DocLayer.tsx";
import { useDocMode, useLayout, type Layout } from "./layout.ts";
import { TABS } from "./nav.ts";
import { ScreenBoundary } from "./ScreenBoundary.tsx";
import { AppSidebar, appScreens, NewSessionSheet, placeOf, SearchDialog, type Screens } from "./screens.tsx";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// The app shell: one layout for every width.
//
//   <div app-shell>
//     light        at the top edge of the ground, behind everything (index.css "The ground of the page")
//     sidebar      from 768 px (a strip of icons under 1024 px); its code is downloaded when it first shows
//     <div column>
//       <main>     always, and always here: the screen for the route
//       tabs       under 768 px, a pill over a screen that belongs to a place
//     </div>
//     document     while a file is open (DocLayer.tsx): beside the screen, over it, or as the whole page
//     sheets       New session and search: they belong to no screen, so any screen can ask for them
//   </div>
//
// The screen is the same element at the same place whatever the width and whether or not a file is open. The sidebar,
// the tabs and the document are its siblings and come and go around it, so a window that is resized, a phone that is
// turned (844 px wide on its side) and a file that opens over the chat all leave the screen as it was: what is typed,
// an open sheet, the place in a list, and nothing is fetched again.
//
// The shell is as high as what is in view: where a phone's keyboard opens, keyboard.ts says how much is left, and the
// prompt box or the field in use ends at the keyboard.

/**
 * What stops live updates for good, until the owner does something. A connection that is only gone for now is the quiet
 * line under the screen's top bar (shared/Lines.tsx OfflineLine).
 */
function ConnBanner() {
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

/** The three places as plain links: what stands in for the sidebar or the tabs if they fail, so the app can be left. */
function PlainNav({ layout, active }: { layout: Layout; active: string | null }) {
  const wide = layout !== "phone";
  return (
    <nav aria-label="Main" data-slot="plain-nav" className={cn("relative z-10 flex shrink-0 bg-background", wide ? "h-dvh w-16 flex-col items-center gap-0.5 border-r py-4" : "border-t pb-[env(safe-area-inset-bottom)]")}>
      {TABS.map((t) => (
        <a
          key={t.id}
          href={t.href}
          aria-label={t.label}
          title={t.label}
          aria-current={active === t.id ? "page" : undefined}
          className={cn(
            "grid place-items-center rounded-xl text-muted-foreground outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 aria-[current=page]:bg-accent aria-[current=page]:text-foreground",
            wide ? "size-11" : "min-h-[58px] flex-1",
          )}
        >
          <t.icon aria-hidden="true" className="size-5" />
        </a>
      ))}
    </nav>
  );
}

const closeAsked = () => app.set({ openRequest: null });

/**
 * When a screen goes and takes the focus with it (a row that was opened, a button in its top bar), the title of the new
 * screen gets the focus: the keyboard and a screen reader go on there and not at the top of the page. A focus that is
 * somewhere of its own stays there (a link of the sidebar), and so does the page's first screen.
 */
function useTitleFocus(room: string): void {
  const first = useRef(true);
  useEffect(() => {
    if (first.current) return void (first.current = false);
    if (!focusIsLost()) return;
    document.querySelector<HTMLElement>('[data-slot="app-main"] h1[tabindex="-1"]')?.focus({ preventScroll: true });
  }, [room]);
}

/**
 * Whether the hub has said what the first screen asked it for: the lists, and on Home the words of the first question.
 * The page's own downloads for later wait so long, as the two share one line. They do not wait for a slow hub.
 */
function useAnswered(home: boolean): boolean {
  const lists = useStore(app, (s) => s.status !== null && s.sessionsLoaded && !s.stale);
  const asks = useStore(app, (s) => Object.values(s.sessions).find((x) => !x.archived && x.pendingInputs > 0)?.sessionId ?? null);
  const coming = useWordsComing(home ? asks : null);
  const [late, setLate] = useState(false);
  useEffect(() => {
    const t = window.setTimeout(() => setLate(true), D.webSlowAfterMs);
    return () => window.clearTimeout(t);
  }, []);
  return late || (lists && !coming);
}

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
  const shownKey = hrefWith(shown, { doc: null });
  const roomKey = screenKey(shown);
  // From one session to another: a room of its own, in which only the words fade in (index.css).
  const room = useRef({ key: roomKey, kind: shown.parts[0], kin: false });
  if (room.current.key !== roomKey) room.current = { key: roomKey, kind: shown.parts[0], kin: shown.parts[0] === "s" && room.current.kind === "s" };
  const place = placeOf(route, screen);
  // A document over the page: nothing behind it can be used. As the whole page (a phone) it hides the screen too.
  const modal = !!open && docMode !== "beside";
  const covered = !!open && docMode === "cover";

  // New session belongs to no screen (any of them asks for it with openNewSession, state/app.ts) and not to the sidebar
  // either: it stays, with what is typed in it, when the sidebar goes because the window got narrow. It closes when the
  // page goes elsewhere (Back).
  const creating = useStore(app, (s) => s.newSession);
  // The question of a request that waits for its folder's trust (state/app.ts), from the list or by itself, does too.
  const asked = useStore(app, (s) => s.openRequest);
  const [searching, setSearching] = useState(false);
  const search = useCallback(() => setSearching(true), []);
  const closeSearch = useCallback(() => setSearching(false), []);
  useEffect(() => {
    const close = () => {
      closeNewSession();
      closeAsked();
      closeSearch();
    };
    const onKey = (e: KeyboardEvent) => {
      // A browser that fills in a field by itself sends a key without a name.
      if (e.key?.toLowerCase() !== "k" || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return;
      e.preventDefault();
      setSearching((open) => !open);
    };
    window.addEventListener("hashchange", close);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("hashchange", close);
      window.removeEventListener("keydown", onKey);
    };
  }, [closeSearch]);

  // The page only shows how it was: a line that says that something goes on stands still (shared/making.css).
  const still = useStore(app, (s) => s.stale);
  const away = useOffline();

  const { warm } = screens;
  const answered = useAnswered(screen.tab === "home");
  useEffect(() => (answered ? whenIdle(warm) : undefined), [answered, warm]);
  // Files that two machines changed count on Home: asked for once the first screen shows (state/needs.ts).
  useEffect(() => {
    let stop: (() => void) | null = null;
    const cancel = whenIdle(() => (stop = watchTwoVersions()));
    return () => {
      cancel();
      stop?.();
    };
  }, []);
  useTitleFocus(roomKey);

  return (
    <div data-slot="app-shell" data-layout={layout} data-still={still || away || undefined} className="fixed inset-x-0 top-(--app-top,0px) flex h-(--app-height,100dvh) overflow-hidden bg-background text-foreground">
      <Light key="light" />
      {wide ? (
        <ScreenBoundary key="sidebar" resetKey={layout} fallback={<PlainNav layout={layout} active={place} />}>
          <AppSidebar
            tab={creating ? null : place}
            sessionId={kind === "s" ? (id ?? null) : null}
            collapsed={layout === "tablet"}
            inert={modal}
            home={screen.tab === "home" && !creating}
            starting={!!creating}
            onNewSession={openNewSession}
            onSearch={search}
          />
        </ScreenBoundary>
      ) : null}
      <div key="column" data-slot="app-column" className="relative flex h-full min-w-0 flex-1 flex-col">
        <main key="main" data-slot="app-main" inert={modal} className={cn("relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden", covered && "invisible")}>
          <ConnBanner />
          {/* Another screen is another room, which fades in with a mouse (index.css); the same screen with another
              query (an open file, a list shown open) keeps its room. */}
          <div key={roomKey} data-slot="screen" data-kin={room.current.kin || undefined} className="flex min-h-0 min-w-0 flex-1 flex-col">
            <ScreenBoundary resetKey={shownKey} homeHref={wide || screen.tab ? undefined : "#/"}>
              {screen.node}
            </ScreenBoundary>
          </div>
        </main>
        {!wide && screen.tab && !open ? (
          <ScreenBoundary key="tabs" resetKey={screen.tab} fallback={<PlainNav layout={layout} active={screen.tab} />}>
            <BottomTabs active={screen.tab} />
          </ScreenBoundary>
        ) : null}
      </div>
      {open ? <DocLayer key="doc" open={open} mode={docMode} banner={<ConnBanner />} /> : null}
      {creating ? <NewSessionSheet key="new-session" at={creating} onClose={closeNewSession} /> : null}
      {asked ? <NewSessionSheet key={asked.requestId} asked={asked} onClose={closeAsked} /> : null}
      {searching ? <SearchDialog key="search" onClose={closeSearch} /> : null}
    </div>
  );
}
