import type { Route } from "./addresses.ts";
import { screenKey } from "./addresses.ts";
import { byFinger, lessMotion } from "./device.ts";

// What moves between two screens (contracts/DECISIONS.md D-411). Under a finger the page uses a view transition of the
// screen alone: a deeper screen comes from the right, a less deep one from the left, and places fade. A browser gives no
// taps to what a view transition moves, so the first touch ends it and lands on the new screen. With a mouse there is no
// transition: the new screen fades in (index.css). How long things move is in index.css (--motion-*).

/** What a script moves asks this first. */
export { lessMotion };

export type Motion = "forward" | "back" | "fade" | "none";

/** How deep a screen lies: a place is 0; a file, the editor and a session lie over everything else. */
export function depthOf(r: Route): number {
  const [a, b] = r.parts;
  const levels = (path: string | null) => (path ? path.split("/").length : 0);
  switch (a) {
    case "needs":
    case "p":
    case "share":
      return 1;
    case "machines":
      return b ? 1 : 0;
    case "settings":
      return Math.min(r.parts.length, 3);
    case "files":
      return 2 + levels(r.query.get("path"));
    case "deleted":
      return 3 + levels(r.query.get("prefix"));
    case "file":
      return 40;
    case "edit":
      return 50;
    case "s":
      return 60;
    default:
      return 0;
  }
}

/** Deeper goes forward, less deep goes back, the same depth fades. The same screen with another query does not move. */
export function motionBetween(from: Route, to: Route): Motion {
  if (screenKey(from) === screenKey(to)) return "none";
  // The two tabs of a project: its sessions and its files.
  const tabs = [from.parts[0], to.parts[0]];
  if (tabs.includes("p") && tabs.includes("files")) return "fade";
  const d = depthOf(to) - depthOf(from);
  return d > 0 ? "forward" : d < 0 ? "back" : "fade";
}

interface ViewTransition {
  ready: Promise<void>;
  finished: Promise<void>;
  updateCallbackDone: Promise<void>;
  skipTransition(): void;
}
type Starter = Document & { startViewTransition?: (update: () => void) => ViewTransition };

/** A time of index.css (--motion-*) in milliseconds. The built page may say 320ms as .32s. */
export function motionMs(name: string): number {
  const value = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return (parseFloat(value) || 0) * (value.endsWith("ms") ? 1 : 1000);
}

/** The curve of what comes in or finds its place (index.css --ease-out-soft), for an animation that a script starts. */
export const SOFT = "cubic-bezier(0.22, 1, 0.36, 1)";

/** What goes has gone by then, whether or not the browser says so: a tab that is out of sight ends no animation. */
export const LEAVE_MAX_MS = 400;

/**
 * `el` has a new place, `by` pixels under the one where it was seen last (or `right` of it), and is seen to go there: only
 * a transform moves.
 */
export function slideFrom(el: Element | null, by: number, right = 0): void {
  if (!el || (by === 0 && right === 0) || typeof el.animate !== "function" || document.visibilityState !== "visible" || lessMotion()) return;
  el.animate([{ translate: `${right}px ${by}px` }, { translate: "0 0" }], { duration: motionMs("--motion-base"), easing: SOFT });
}

let running: ViewTransition | null = null;

/** The end of the movement between two screens that goes on now; null when none does. */
export const slideEnd = (): Promise<void> | null => running && running.finished.catch(() => undefined);

/** Runs `update`, which draws the new screen before it returns, inside a view transition where one is wanted. */
export function withMotion(motion: Motion, update: () => void): void {
  const doc = document as Starter;
  if (
    motion === "none" ||
    typeof doc.startViewTransition !== "function" ||
    document.visibilityState !== "visible" ||
    !byFinger() ||
    lessMotion()
  ) {
    update();
    return;
  }
  const root = document.documentElement;
  // Before the call: the picture of the old screen is taken by the names that index.css gives while this is set.
  root.dataset.motion = motion;
  const t = doc.startViewTransition(update);
  running = t;
  // A transition that is skipped (a tap, the next address) rejects `ready`; nobody else would catch it.
  t.ready.catch(() => undefined);
  void t.finished
    .catch(() => undefined)
    .then(() => {
      if (running !== t) return;
      running = null;
      delete root.dataset.motion;
    });
}

/** When a tap, a key or the page itself last asked for something. */
let ownMoveAt = -Infinity;
const OWN_MOVE_MS = 1000;
/** Set by `popstate`, which comes right before `hashchange`: the system has shown the way back with a swipe of its own. */
let systemMoved = false;

export function noteOwnMove(): void {
  ownMoveAt = performance.now();
}

/** Whether the address changed by a swipe that the system animated: then the page must not animate it again. */
export function tookBySystem(): boolean {
  const was = systemMoved;
  systemMoved = false;
  return was;
}

function onPopState(e: PopStateEvent): void {
  const told = (e as PopStateEvent & { hasUAVisualTransition?: boolean }).hasUAVisualTransition;
  // Where the browser does not say it, a change that no tap and no key on the page asked for is a swipe.
  systemMoved = told ?? performance.now() - ownMoveAt > OWN_MOVE_MS;
}

/** Called once, before the page renders (main.tsx). */
export function installMotion(): void {
  // The first touch during a transition ends it, so the same tap lands on the new screen.
  window.addEventListener("pointerdown", () => running?.skipTransition(), { capture: true, passive: true });
  window.addEventListener("popstate", onPopState);
  for (const type of ["click", "keydown"]) window.addEventListener(type, noteOwnMove, { capture: true, passive: true });
  // Safari shows `:active` (the press of a card or a button) only on a page that listens to touches.
  document.addEventListener("touchstart", () => undefined, { passive: true });
}
