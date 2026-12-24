import { useLayoutEffect, type RefObject } from "react";
import { DOT } from "../../lib/format.ts";

const APP = "Lunafold";

/**
 * What the browser's tab and its history call a page: its heading, so that two pages can be told apart. `heading` is the
 * words, or the element that has them; null while they are on their way. A page calls it, and what opens over a page (New
 * session, a sheet, a file beside a chat) does not: closing that brings back no name.
 */
export function usePageName(heading: string | null | RefObject<HTMLElement | null>): void {
  useLayoutEffect(() => {
    const words = (typeof heading === "string" ? heading : heading?.current?.textContent)?.trim().replace(/\.$/, "");
    document.title = words ? `${words}${DOT}${APP}` : APP;
  });
}
