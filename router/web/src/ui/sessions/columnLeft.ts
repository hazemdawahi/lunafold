import { useLayoutEffect, useState } from "react";
import { flushSync } from "react-dom";

/** The left edge of the main column in the window: New session begins there, and goes along when the sidebar opens or folds. */
export function useColumnLeft(): number {
  const [left, setLeft] = useState(0);
  useLayoutEffect(() => {
    const column = document.querySelector('[data-slot="app-column"]');
    if (!column) return;
    const read = () => Math.round(column.getBoundingClientRect().left);
    setLeft(read());
    if (typeof ResizeObserver === "undefined") return;
    // Drawn in the frame in which the column moved: while the sidebar opens or folds, the page under the room never
    // shows in a strip between the two.
    const watch = new ResizeObserver(() => flushSync(() => setLeft(read())));
    watch.observe(column);
    return () => watch.disconnect();
  }, []);
  return left;
}
