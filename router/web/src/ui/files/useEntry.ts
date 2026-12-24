import { useEffect, useRef } from "react";
import type { Entry } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { listedFile } from "../../files/listed.ts";
import { filesChanged, retainTopic } from "../../state/app.ts";
import { useKept, type KeptState } from "../../state/kept.ts";

/** How long the page waits after a change before it reads again: a burst of commits is one read. */
export const FOLLOW_DELAY_MS = 400;

/**
 * Whether the hub says that what `key` names is not there. While it is asked again its last word stands: the page would
 * go from "This file is gone" to a skeleton and back with every change in the linked folder.
 */
export function useGone(key: string, { error, refreshing }: Pick<KeptState<unknown>, "error" | "refreshing">): boolean {
  const said = useRef({ key, gone: false });
  if (said.current.key !== key) said.current = { key, gone: false };
  if (!refreshing) said.current.gone = isApiError(error, "not_found");
  return said.current.gone;
}

/** For no path: nothing is asked, and nothing comes. */
const nothing = () => new Promise<never>(() => undefined);

/**
 * A file's entry that follows the file: while it is shown the page listens to its space (topic `files:<ns>`,
 * stream.md §6) and reads the entry again after every change there. What shows the file's content keys it by the
 * entry's ETag, so a new version is fetched and an unchanged file is not. The entry that was read stays in `data`
 * while the next one is on its way, and when that read fails; one that was open before shows at once, and so does one
 * that is opened from its folder, as the folder has it.
 */
export function useLiveEntry(ns: string, path: string | null): KeptState<Entry> {
  const res = useKept<Entry>(path === null ? "entry:none" : `entry:${ns}:${path}`, path === null ? nothing : () => filesApi.entry(ns, path));
  const { reload } = res;
  const off = path === null;
  useEffect(() => {
    if (off) return;
    const release = retainTopic(`files:${ns}`);
    let timer: number | undefined;
    let first = true;
    const stop = filesChanged.on((e) => {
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
      stop();
      window.clearTimeout(timer);
    };
  }, [ns, off, reload]);
  const listed = path === null || res.data || res.error ? undefined : listedFile(ns, path);
  return listed ? { ...res, data: listed.entry } : res;
}
