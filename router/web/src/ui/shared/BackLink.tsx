import type { ComponentProps, MouseEvent } from "react";

// The back arrow of a full screen. It is a link to the screen above, and when the entry before this one in the
// browser's history is that very screen it goes back to it instead: the list is where it was left, and the history does
// not grow with every way back.

interface Entries {
  currentEntry: { index: number } | null;
  entries(): Array<{ url: string | null }>;
}

/** The app starts at `/`, and its links to Home say `#/`: one address. */
const plain = (url: string) => new URL(url, location.href).href.replace(/#\/?$/, "");

/** Whether the history's entry before this one is `href`. A browser that does not say it answers no. */
export function cameFrom(href: string): boolean {
  const nav = (window as { navigation?: Entries }).navigation;
  const at = nav?.currentEntry?.index ?? 0;
  const url = at > 0 ? nav?.entries()[at - 1]?.url : null;
  return !!url && plain(url) === plain(href);
}

export function BackLink({ href, onClick, ...props }: ComponentProps<"a"> & { href: string }) {
  const back = (e: MouseEvent<HTMLAnchorElement>) => {
    onClick?.(e);
    // A click that opens a tab or a window is the browser's.
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    if (!cameFrom(href)) return;
    e.preventDefault();
    history.back();
  };
  return <a data-slot="back-link" href={href} aria-label="Back" onClick={back} {...props} />;
}
