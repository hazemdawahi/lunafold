import { useEffect } from "react";
import type { Entry } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { filesChanged, retainTopic } from "../../state/app.ts";
import { useAsync, type AsyncState } from "../kit.tsx";

/** How long the page waits after a change before it reads again: a burst of commits is one read. */
export const FOLLOW_DELAY_MS = 400;

/**
 * A file's entry that follows the file: while it is shown the page listens to its space (topic `files:<ns>`,
 * stream.md §6) and reads the entry again after every change there. What shows the file's content keys it by the
 * entry's ETag, so a new version is fetched and an unchanged file is not. The entry that was read stays in `data`
 * while the next one is on its way, and when that read fails.
 */
export function useLiveEntry(ns: string, path: string): AsyncState<Entry> {
  const res = useAsync(() => filesApi.entry(ns, path), [ns, path]);
  const { reload } = res;
  useEffect(() => {
    const release = retainTopic(`files:${ns}`);
    let timer: number | undefined;
    let first = true;
    const off = filesChanged.on((e) => {
      if (e.namespace !== ns) return;
      window.clearTimeout(timer);
      // The first word is most often the router's answer to the new subscription: the space's head, which may be
      // newer than the read that was already on its way. Read again at once, so that the file shows as it is before
      // anything else happens on the page; later changes come in bursts and are read once, a moment after the last.
      if (first) {
        first = false;
        reload();
        return;
      }
      timer = window.setTimeout(reload, FOLLOW_DELAY_MS);
    });
    return () => {
      release();
      off();
      window.clearTimeout(timer);
    };
  }, [ns, reload]);
  return res;
}
