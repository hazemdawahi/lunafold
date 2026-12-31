import { useLayoutEffect, useRef, type RefObject } from "react";

/** The shape that went last: when it had come, and when it went. */
let last = { came: 0, went: -Infinity };

/** What comes so soon after a shape went stands in its place: the same frame, or the next one. */
const SAME_PLACE_MS = 50;

/** A shape shows itself so long after it took its room (index.css `appear-late`): before that nobody has seen one. */
const SEEN_AFTER_MS = 120;

/** Calls `seen` once the shape that comes in this frame was in view, counted from the one whose place it takes. It gives what stops that. */
export function whenSeen(seen: () => void): () => void {
  const now = performance.now();
  const stood = now - last.went < SAME_PLACE_MS ? now - last.came : 0;
  if (stood >= SEEN_AFTER_MS) {
    seen();
    return () => undefined;
  }
  const t = window.setTimeout(seen, SEEN_AFTER_MS - stood);
  return () => window.clearTimeout(t);
}

/**
 * For what stands in the place of words that are on their way (index.css `appear-late`, `breathe`). One wait often has
 * two shapes: the one of a screen whose code is coming, then the screen's own. The second one goes on from where the
 * first one was: it says how long that one had been there (`--lf-since`), so it does not go away and come in again.
 */
export function useWaited<T extends HTMLElement>(): RefObject<T | null> {
  const shape = useRef<T>(null);
  // React takes the old one away before it asks the new one, and both before the browser draws.
  useLayoutEffect(() => {
    const now = performance.now();
    const came = now - last.went < SAME_PLACE_MS ? last.came : now;
    if (came < now) shape.current?.style.setProperty("--lf-since", `${Math.round(came - now)}ms`);
    return () => void (last = { came, went: performance.now() });
  }, []);
  return shape;
}
