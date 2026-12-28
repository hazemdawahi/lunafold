import { createElement, useLayoutEffect, useRef, useState, useSyncExternalStore, type ComponentType, type FunctionComponent } from "react";
import { hubAway } from "../../state/app.ts";
import { focusIsLost } from "../focus.ts";

// A part of the page that is downloaded when it first shows, not at start-up (scripts/check-build.mjs has the
// budget): the sidebar, an open document, the chat and every screen but Home and Needs you.
//
// Not React.lazy with Suspense: React holds back what follows a Suspense fallback until the fallback has shown for
// 300 ms, which made the chat appear 0.3 s later than its download. Here a part shows in the render after it has
// arrived, and with no waiting state at all when it arrived before it was asked for (preload).

export interface Part<P> extends FunctionComponent<P> {
  /** Starts the download before the part shows (the route at start-up, the likely next screen). Ends when that has, either way. */
  preload(): Promise<void>;
}

/** A download that failed is tried again after so long. */
const AGAIN_AFTER_MS = 2000;

/** The net can go a moment before the page hears of it: one download that got lost is no fault yet, and is tried once more. */
const twice = <M,>(load: () => Promise<M>): Promise<M> =>
  load().catch(async () => {
    await new Promise((again) => setTimeout(again, AGAIN_AFTER_MS));
    return load();
  });

/** What each download has brought, for every part that comes with it: a page of a place that is open shows at once. */
const brought = new WeakMap<() => Promise<unknown>, unknown>();

/** The title of a screen, which takes the focus when the screen comes (AppShell.tsx useTitleFocus). */
const TITLE = 'h1[tabindex="-1"]';

/** The focus on the stand-in's title goes on to the title of the screen that takes its place. */
function useTitleHandover(there: boolean): void {
  const held = useRef(false);
  const was = useRef(there);
  // Read before the stand-in goes: with it the browser takes the focus away.
  if (there && !was.current) held.current = document.activeElement?.matches(TITLE) === true;
  useLayoutEffect(() => {
    was.current = there;
    if (!held.current) return;
    held.current = false;
    if (focusIsLost()) document.querySelector<HTMLElement>(`[data-slot="app-main"] ${TITLE}`)?.focus({ preventScroll: true });
  }, [there]);
}

/**
 * `load` is the dynamic import of one file under parts/ (one file is one download); `pick` takes the component out of
 * it; `waiting` stands in its place until it is there, a skeleton of the same shape (shared/Waiting.tsx).
 *
 * A download that failed twice throws where the part shows, for the error boundary around it (ScreenBoundary.tsx). The
 * next time the part is shown anew (another route and back, the boundary's retry) the download is tried again. While the
 * page knows that the hub cannot be reached it is no failure: `waiting` stays, and the download goes on by itself. That
 * every browser asks again for a file that got lost is the work of the build (scripts/files-first.ts).
 */
export function part<M, P extends object>(load: () => Promise<M>, pick: (module: M) => ComponentType<P>, waiting: ComponentType<P>): Part<P> {
  // What the components that show the part read; it changes only when the download ends.
  let state: { component?: ComponentType<P>; error?: unknown } = {};
  let download: Promise<void> | null = null;
  const watchers = new Set<() => void>();
  const settle = (next: typeof state) => {
    state = next;
    for (const fn of [...watchers]) fn();
  };
  const start = (): Promise<void> =>
    (download ??= twice(load).then(
      (m) => {
        brought.set(load, m);
        settle({ component: pick(m) });
      },
      (error: unknown) => {
        if (!hubAway()) return settle({ error: error ?? new Error("The part could not be loaded") });
        // The hub is away, not the part: its stand-in stays, and the download goes on when the hub is back.
        setTimeout(() => {
          download = null;
          if (watchers.size > 0) void start();
        }, AGAIN_AFTER_MS);
      },
    ));
  const watch = (fn: () => void) => {
    watchers.add(fn);
    return () => void watchers.delete(fn);
  };
  /** What there is to show; another part of the same download may have brought it already. */
  const read = () => {
    if (!state.component && state.error === undefined && brought.has(load)) state = { component: pick(brought.get(load) as M) };
    return state;
  };
  const Shown = (props: P) => {
    // Shown anew after a failure: forget the failure, so this showing tries again.
    useState(() => {
      if (state.error === undefined) return;
      state = {};
      download = null;
    });
    const now = useSyncExternalStore(watch, read);
    useTitleHandover(now.component !== undefined);
    if (now.error !== undefined) throw now.error;
    if (now.component) return createElement(now.component, props);
    void start();
    return createElement(waiting, props);
  };
  return Object.assign(Shown, { preload: start });
}
