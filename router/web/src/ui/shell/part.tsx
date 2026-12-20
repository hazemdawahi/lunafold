import { createElement, useState, useSyncExternalStore, type ComponentType, type FunctionComponent } from "react";
import { Spinner } from "../kit.tsx";

// A part of the page that is downloaded when it first shows, not at start-up (scripts/check-build.mjs has the
// budget): the sidebar, an open document, the chat and every screen but the list of sessions.
//
// Not React.lazy with Suspense: React holds back what follows a Suspense fallback until the fallback has shown for
// 300 ms, which made the chat appear 0.3 s later than its download. Here a part shows in the render after it has
// arrived, and with no waiting state at all when it arrived before it was asked for (preload).

export interface Part<P> extends FunctionComponent<P> {
  /** Starts the download before the part shows (the route at start-up, the likely next screen). */
  preload(): void;
}

function Waiting() {
  return (
    <div data-slot="part-loading" className="grid min-h-0 flex-1 place-items-center">
      <Spinner />
    </div>
  );
}

/**
 * `load` is the dynamic import of one file under parts/ (one file is one download); `pick` takes the component out of
 * it; `waiting` stands in its place until it is there (a spinner where nothing else is given).
 *
 * A download that failed throws where the part shows, for the error boundary around it (ScreenBoundary.tsx). The next
 * time the part is shown anew (another route and back, the boundary's retry) the download is tried again.
 */
export function part<M, P extends object>(load: () => Promise<M>, pick: (module: M) => ComponentType<P>, waiting: ComponentType<P> = Waiting): Part<P> {
  // What the components that show the part read; it changes only when the download ends.
  let state: { component?: ComponentType<P>; error?: unknown } = {};
  let started = false;
  const watchers = new Set<() => void>();
  const settle = (next: typeof state) => {
    state = next;
    for (const fn of [...watchers]) fn();
  };
  const start = () => {
    if (started) return;
    started = true;
    load().then(
      (m) => settle({ component: pick(m) }),
      (error: unknown) => settle({ error: error ?? new Error("The part could not be loaded") }),
    );
  };
  const watch = (fn: () => void) => {
    watchers.add(fn);
    return () => void watchers.delete(fn);
  };
  const Shown = (props: P) => {
    // Shown anew after a failure: forget the failure, so this showing tries again.
    useState(() => {
      if (state.error === undefined) return;
      state = {};
      started = false;
    });
    const now = useSyncExternalStore(watch, () => state);
    if (now.error !== undefined) throw now.error;
    if (now.component) return createElement(now.component, props);
    start();
    return createElement(waiting, props);
  };
  return Object.assign(Shown, { preload: start });
}
