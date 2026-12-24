import { useCallback, useEffect, useRef } from "react";
import { listedFolder, loadFolder, openFolder, type FolderPage } from "../../files/listed.ts";
import { uploadEnded } from "../../files/uploads.ts";
import { filesChanged, retainTopic } from "../../state/app.ts";
import { useKept } from "../../state/kept.ts";
import { FOLLOW_DELAY_MS, useGone } from "./useEntry.ts";

export interface FolderState {
  page: FolderPage | null;
  /** The hub says that there is no such folder. */
  gone: boolean;
  /** Any other reason why it cannot be read. */
  error: unknown;
  reload: () => void;
  /** Adds the next page of a long folder. */
  more: () => Promise<void>;
}

/** Whether a list that was read at `at` has the change `seq`. */
const known = (seq: number, at: number | null): boolean => seq >= 0 && at !== null && seq <= at;

/**
 * What is in a folder. One that was open before shows at once as it was and is read again behind that (state/kept.ts),
 * as far down as it was open. While it is on the screen it follows every change in its linked folder.
 */
export function useFolder(ns: string, dir: string): FolderState {
  const open = useRef(0);
  const res = useKept<FolderPage>(`folder:${ns}:${dir}`, async () => {
    let page = await openFolder(ns, dir);
    while (page.nextCursor && page.entries.length < open.current) page = await loadFolder(ns, dir, page);
    return page;
  });
  open.current = res.data?.entries.length ?? 0;
  /** Where the list was read, and whether it is being read right now. */
  const read = useRef<{ at: number | null; now: boolean }>({ at: null, now: true });
  read.current = { at: res.data?.asOfSeq ?? null, now: res.refreshing };
  /** The change the hub told of while the list was on its way: a number, less than 0 for one without. */
  const told = useRef<number | null>(null);
  const { reload, setData } = res;

  useEffect(() => {
    const release = retainTopic(`files:${ns}`);
    let timer: number | undefined;
    const offChange = filesChanged.on((e) => {
      // The first word after a subscription is most often the head the list was read at.
      if (e.namespace !== ns || known(e.seq, read.current.at)) return;
      // The answer on its way may have it already: it is looked at when it is there.
      if (read.current.now) return void (told.current = told.current !== null && told.current < 0 ? told.current : e.seq);
      window.clearTimeout(timer);
      timer = window.setTimeout(reload, FOLLOW_DELAY_MS);
    });
    const offUpload = uploadEnded.on((e) => {
      if (e.ns === ns && e.dir === dir) reload();
    });
    return () => {
      release();
      offChange();
      offUpload();
      window.clearTimeout(timer);
      told.current = null;
    };
  }, [ns, dir, reload]);
  useEffect(() => {
    if (res.refreshing || told.current === null) return;
    const missed = !known(told.current, read.current.at);
    told.current = null;
    if (missed) reload();
  }, [res.refreshing, reload]);

  const more = useCallback(async () => {
    if (res.data?.nextCursor) setData(await loadFolder(ns, dir, res.data));
  }, [ns, dir, res.data, setData]);

  const gone = useGone(`${ns}:${dir}`, res);
  // Read on the way here (warm.ts), before this showed.
  const ahead = res.data === null && !res.error ? (listedFolder(ns, dir) ?? null) : null;
  // The last answer about a folder that has gone since is no news of it any more.
  return { page: gone ? null : (res.data ?? ahead), gone, error: gone ? null : res.error, reload, more };
}
