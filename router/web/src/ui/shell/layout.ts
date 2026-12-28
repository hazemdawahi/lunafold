import { useSyncExternalStore } from "react";

// The widths of the app shell. They are Tailwind's md, lg and xl breakpoints, which the shell's classes and
// components/ui/sidebar.tsx (its "mobile" is under 768 px) use too. The shell is one tree for every width
// (AppShell.tsx): these only say which of its parts show, never which tree is built.

export type Layout = "phone" | "tablet" | "laptop";

/** How an open document sits: as the whole page, as a layer over the dimmed page, or in a column beside the screen. */
export type DocMode = "cover" | "over" | "beside";

export const TABLET_MIN_PX = 768;
export const LAPTOP_MIN_PX = 1024;
/** Sidebar, screen and document side by side need this much; under it the document lies over the screen. */
export const BESIDE_MIN_PX = 1280;

/** Phone: one screen at a time with tabs. Tablet: the sidebar collapsed to icons. Laptop: the sidebar open. */
export function layoutFor(width: number): Layout {
  return width < TABLET_MIN_PX ? "phone" : width < LAPTOP_MIN_PX ? "tablet" : "laptop";
}

export function docModeFor(width: number): DocMode {
  return width < TABLET_MIN_PX ? "cover" : width < BESIDE_MIN_PX ? "over" : "beside";
}

const EDGES = [TABLET_MIN_PX, LAPTOP_MIN_PX, BESIDE_MIN_PX];
let queries: MediaQueryList[] | null = null;
const edgeQueries = (): MediaQueryList[] => (queries ??= typeof window.matchMedia === "function" ? EDGES.map((edge) => window.matchMedia(`(min-width: ${edge}px)`)) : []);

/**
 * The page's width as CSS sees it: the widest edge it reaches. The media queries are asked, not innerWidth, because a
 * pinch zoom changes innerWidth on iOS but not what `md:` matches, and the classes and the tree must agree.
 */
function width(): number {
  const list = edgeQueries();
  if (list.length === 0) return window.innerWidth;
  let w = 0;
  list.forEach((q, i) => {
    if (q.matches) w = EDGES[i]!;
  });
  return w;
}

function subscribe(onChange: () => void): () => void {
  const list = edgeQueries();
  for (const q of list) q.addEventListener("change", onChange);
  window.addEventListener("resize", onChange);
  return () => {
    for (const q of list) q.removeEventListener("change", onChange);
    window.removeEventListener("resize", onChange);
  };
}

/** The layout now, for what asks once, on a tap. */
export const layoutNow = (): Layout => layoutFor(width());

/**
 * The layout for the window's width. A change renders before the browser paints the new width (a synchronous store
 * read), so the classes for the new width never show around the parts of the old one.
 */
export function useLayout(): Layout {
  return useSyncExternalStore(subscribe, () => layoutFor(width()));
}

export function useDocMode(): DocMode {
  return useSyncExternalStore(subscribe, () => docModeFor(width()));
}
