import { useCallback, useEffect, useState } from "react";
import { D } from "../../contract.ts";
import { app, closeNewSession, openNewSession } from "../../state/app.ts";
import { useWordsComing } from "../../state/details.ts";
import { useStore } from "../../state/store.ts";
import { useOffline } from "../hooks.ts";
import { useRoute } from "../router.ts";
import { Light } from "../shared/Ground.tsx";
import { BottomTabs } from "./BottomTabs.tsx";
import { DocLayer } from "./DocLayer.tsx";
import { useDocMode, useLayout, type Layout } from "./layout.ts";
import { TABS } from "./nav.ts";
import { ScreenBoundary } from "./ScreenBoundary.tsx";
import { ConnBanner, useOpenFile, useRoom, useTitleFocus, useTwoVersions, whenIdle } from "./ShellParts.tsx";
import { AppSidebar, appScreens, NewSessionSheet, placeOf, SearchDialog, type Screens } from "./screens.tsx";
import { cn } from "@/lib/utils";

// The app shell of the page with sessions of our own (`app.ourSessions`): one layout for every width. Without them the page
// has WorkspaceShell.tsx, and loads none of this.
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

export function AppShell({ screens = appScreens }: { screens?: Screens }) {
  const route = useRoute();
  const layout = useLayout();
  const docMode = useDocMode();
  const wide = layout !== "phone";
  const { shown, open } = useOpenFile(route, wide);
  const [kind, id] = route.parts;
  const screen = screens.screenFor(shown);
  const { shownKey, roomKey, kin } = useRoom(shown);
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
  useTwoVersions();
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
          <div key={roomKey} data-slot="screen" data-kin={kin || undefined} className="flex min-h-0 min-w-0 flex-1 flex-col">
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
