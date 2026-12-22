import type { PushMessage } from "../contract.ts";

// What a push shows and where a tap on it leads (push.md §5, §8). Without the worker's types, so that the page and the
// unit tests can read this file too.

/** The message with which a tapped notification tells an open page where to go: `{ type: OPEN_PATH, path }`. */
export const OPEN_PATH = "lunafold.open";

/** The app's first screen, where nothing says more. */
export const HOME = "/#/";

const ICON = "/icons/icon-192.png";

export interface Shown {
  title: string;
  options: { body: string; icon: string; data: { path: string }; tag?: string; renotify?: true };
}

/** An address without its origin, or null when it is not on `origin`: a push never opens another site. */
function ownPath(address: unknown, origin: string): string | null {
  if (typeof address !== "string") return null;
  try {
    const url = new URL(address, origin);
    const path = url.pathname + url.search + url.hash;
    // `https://hub//other.example/x` is on this origin, and its path alone is the address of another site.
    return url.origin === origin && new URL(path, origin).origin === origin ? path : null;
  } catch {
    return null;
  }
}

/** The notification for a push's text. There is always one: Safari takes the permission back for a push that shows nothing. */
export function shownFor(text: string, origin: string): Shown {
  try {
    const { title, body, navigate, tag } = (JSON.parse(text) as PushMessage).notification;
    if (typeof title === "string" && typeof body === "string") {
      const options = { body, icon: ICON, data: { path: ownPath(navigate, origin) ?? HOME } };
      // A browser refuses `renotify` without a tag.
      return { title, options: typeof tag === "string" && tag ? { ...options, tag, renotify: true } : options };
    }
  } catch {
    // Not a message of this version.
  }
  return { title: "Lunafold", options: { body: "Open the app to see what is new.", icon: ICON, data: { path: HOME } } };
}
