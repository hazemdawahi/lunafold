import type { ComponentProps, MouseEvent } from "react";
import { app } from "../../state/app.ts";
import { projectsOf } from "../../state/projects.ts";
import { withSessions } from "../../state/side.ts";
import { navigate, parseHash, screenKey } from "../router.ts";
import { behindFile, folderRoute } from "../shell/folders.ts";
import { layoutNow } from "../shell/layout.ts";

// The back arrow of a full screen. It is a link to the screen above, and when the entry before this one in the
// browser's history is that very screen it goes back to it instead: the list is where it was left, and the history does
// not grow with every way back.
//
// Without sessions of our own the first screen is the one root: the arrow goes back to the screen the person came from,
// whichever it was, and from an address that was opened from outside to the first screen.

interface Entries {
  currentEntry: { index: number } | null;
  entries(): Array<{ url: string | null }>;
}

const pageHistory = (): Entries | undefined => (window as { navigation?: Entries }).navigation;

/** The app starts at `/`, and its links to Home say `#/`: one address. */
const plain = (url: string) => new URL(url, location.href).href.replace(/#\/?$/, "");

/** Whether the history's entry before this one is `href`. A browser that does not say it answers no. */
export function cameFrom(href: string): boolean {
  const nav = pageHistory();
  const at = nav?.currentEntry?.index ?? 0;
  const url = at > 0 ? nav?.entries()[at - 1]?.url : null;
  return !!url && plain(url) === plain(href);
}

/** The screen that an address of the app shows; null for a page that is not the app's (`/setup`). */
function screenAt(url: string): string | null {
  const { pathname, hash } = new URL(url, location.href);
  if (pathname !== location.pathname) return null;
  const route = parseHash(hash);
  const { status, projects } = app.get();
  return screenKey(folderRoute(layoutNow() === "phone" ? route : behindFile(route), projectsOf(status, {}, projects)));
}

/**
 * How many entries back in the history the screen is that was there before this one. An entry of the same screen (a file
 * that was open beside it) is none. 0: there is none, the page was opened here. Null: this browser does not say.
 */
export function stepsBack(): number | null {
  const nav = pageHistory();
  if (!nav?.currentEntry) return null;
  const at = nav.currentEntry.index;
  const entries = nav.entries();
  const here = screenAt(location.href);
  for (let i = at - 1; i >= 0; i--) {
    const url = entries[i]?.url;
    const screen = url ? screenAt(url) : null;
    if (screen === null) return 0;
    if (screen !== here) return at - i;
  }
  return 0;
}

export function BackLink({ href, onClick, ...props }: ComponentProps<"a"> & { href: string }) {
  const back = (e: MouseEvent<HTMLAnchorElement>) => {
    onClick?.(e);
    // A click that opens a tab or a window is the browser's.
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    if (withSessions()) {
      if (!cameFrom(href)) return;
      e.preventDefault();
      history.back();
      return;
    }
    const steps = stepsBack();
    // The link leads to the screen above, which is a way back too.
    if (steps === null) return;
    e.preventDefault();
    if (steps > 0) history.go(-steps);
    else navigate("#/");
  };
  return <a data-slot="back-link" href={href} aria-label="Back" onClick={back} {...props} />;
}
