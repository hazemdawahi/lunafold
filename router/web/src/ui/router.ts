import { useSyncExternalStore } from "react";
import { flushSync } from "react-dom";
import { newAddress, parseHash, type Route } from "./addresses.ts";
import { motionBetween, noteOwnMove, tookBySystem, withMotion } from "./motion.ts";

export { href, hrefWith, parseHash, screenKey, type Route } from "./addresses.ts";

// The address the page is at: one store with one listener. An address changes only through `location.hash` (navigate, or
// a link) and never through pushState, so `hashchange` tells every part of the page about it.

let current: Route = { parts: [], query: new URLSearchParams() };
/** The hash `current` was read from; null before the first read. */
let readFrom: string | null = null;
const watchers = new Set<() => void>();

/** The route of the address bar. An address of an earlier version is replaced by its new one before anything renders. */
function read(): Route {
  let route = parseHash(location.hash);
  const moved = newAddress(route);
  if (moved !== null) {
    history.replaceState(history.state, "", moved);
    route = parseHash(moved);
  }
  readFrom = location.hash;
  return route;
}

function publish(next: Route): void {
  current = next;
  for (const fn of [...watchers]) fn();
}

function onHashChange(): void {
  if (location.hash === readFrom) return;
  const from = current;
  const next = read();
  const at = readFrom;
  const motion = tookBySystem() ? "none" : motionBetween(from, next);
  // Drawn inside the call: a view transition takes the picture of the new screen when its update returns. The picture of the
  // old one comes first, and by then the owner may have gone back.
  withMotion(motion, () => {
    if (readFrom === at) flushSync(() => publish(next));
  });
}

function subscribe(onChange: () => void): () => void {
  if (watchers.size === 0) {
    window.addEventListener("hashchange", onHashChange);
    // The address changed between the first render and now, before anyone listened (a deep link opened while booting).
    if (location.hash !== readFrom) current = read();
  }
  watchers.add(onChange);
  return () => {
    watchers.delete(onChange);
    if (watchers.size === 0) window.removeEventListener("hashchange", onHashChange);
  };
}

/** The route the page shows. While nothing listens yet (before the first screen) it is read from the address bar. */
export function currentRoute(): Route {
  if (watchers.size === 0 && location.hash !== readFrom) current = read();
  return current;
}

export function useRoute(): Route {
  return useSyncExternalStore(subscribe, currentRoute);
}

/**
 * Whether the address bar still has the address that the page shows. A tap may have changed it a moment ago, and the page
 * hears of that with the next event: what puts another address in the place of this one by itself looks here first.
 */
export function atAddress(): boolean {
  return watchers.size === 0 || location.hash === readFrom;
}

export function navigate(to: string, replace = false): void {
  noteOwnMove();
  if (replace) location.replace(to);
  else location.hash = to.startsWith("#") ? to.slice(1) : to;
}
