import { useCallback, useEffect, useState } from "react";
import type { Entry, Lock } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { fileKind } from "../../files/fileTypes.ts";
import { lockOf } from "../../files/folder.ts";
import { listedFile } from "../../files/listed.ts";
import { baseName } from "../../files/paths.ts";
import { warmContents } from "../../files/readFile.ts";
import { drafts, openInApp, type Draft, type OpenInAppRecord } from "../../files/records.ts";
import { useKept } from "../../state/kept.ts";
import { loadTwoVersions, twoVersions } from "../../state/needs.ts";
import { useStore } from "../../state/store.ts";
import { useGone, useLiveEntry } from "./useEntry.ts";

export interface OpenFile {
  /** The file itself. A version that another machine left beside it opens the file it is a version of. */
  path: string;
  entry: Entry | null;
  /** The versions other machines wrote at the same moment (files-api.md §8.7). */
  copies: readonly Entry[];
  /** The one of them that was asked for by its own address. */
  asked: Entry | null;
  lock: Lock | null;
  /** This browser opened it in another app, and its edited version is not back yet. */
  opened: OpenInAppRecord | null;
  /** Changes from this browser's editor that were not saved. */
  draft: Draft | null;
  gone: boolean;
  error: unknown;
  /** Not everything that stands over the contents is known yet. */
  waiting: boolean;
  reload: () => void;
  /** Reads again what this browser itself keeps of the file. */
  recheck: () => void;
}

/** What stands over the contents comes with the entry. It holds the page back so long at the most. */
const WAIT_MAX_MS = 600;
const NO_COPIES: readonly Entry[] = [];

/** One open file, with all that belongs to it, for its page (FileViewer.tsx) and for a document (shell/DocView.tsx). */
export function useOpenFile(ns: string, asked: string): OpenFile {
  const first = useLiveEntry(ns, asked);
  const original = first.data?.conflictOf?.path ?? null;
  const second = useLiveEntry(ns, original);
  const main = original === null ? first : second;
  const path = original ?? asked;
  const gone = useGone(`${ns}:${path}`, main);
  // The last answer about a file that has gone since is no news of it any more.
  const entry = gone ? null : main.data;

  const listed = useStore(twoVersions, (s) => s.byNs[ns]);
  const [unlisted, setUnlisted] = useState(false);
  useEffect(() => {
    if (!twoVersions.get().byNs[ns]) loadTwoVersions(ns).catch(() => setUnlisted(true));
  }, [ns]);
  // The list of the whole workspace says it. Until that is there, the one that was opened by its own address does.
  const found = listed ? listed.filter((e) => e.conflictOf?.path === path) : first.data?.conflictOf ? [first.data] : NO_COPIES;

  const locks = useKept(`locks:${ns}:${path}`, () => filesApi.locks(ns, path));

  const [own, setOwn] = useState<{ opened: OpenInAppRecord | null; draft: Draft | null }>({ opened: null, draft: null });
  const [tick, setTick] = useState(0);
  useEffect(() => {
    let live = true;
    // A browser that keeps nothing (private mode) has neither.
    void Promise.all([openInApp.get(ns, path).catch(() => undefined), drafts.get(ns, path).catch(() => undefined)]).then(([opened, draft]) => live && setOwn({ opened: opened ?? null, draft: draft ?? null }));
    return () => void (live = false);
  }, [ns, path, tick]);

  const there = entry !== null;
  const [late, setLate] = useState(false);
  useEffect(() => {
    if (!there) return;
    const t = window.setTimeout(() => setLate(true), WAIT_MAX_MS);
    return () => window.clearTimeout(t);
  }, [there]);

  // Its contents are on their way while the rest of the page is still asked for.
  useEffect(() => {
    if (!entry || entry.kind !== "file") return;
    const { preview } = fileKind(baseName(entry.path));
    if (preview === "text" || preview === "image" || preview === "svg") warmContents({ ns, entry });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ns, entry?.path, entry?.etag]);

  const { reload: reloadMain } = main;
  const { reload: reloadLocks } = locks;
  const reload = useCallback(() => {
    reloadMain();
    reloadLocks();
  }, [reloadMain, reloadLocks]);
  const recheck = useCallback(() => setTick((n) => n + 1), []);
  // Until the hub has said who has it in use, its folder has.
  const locked = locks.data?.locks ?? listedFile(ns, path)?.locks;
  const known = (listed !== undefined || unlisted) && (locked !== undefined || !!locks.error);
  return {
    path,
    entry,
    copies: found,
    asked: original === null ? null : first.data,
    lock: lockOf(path, locked ?? []),
    ...own,
    gone,
    error: gone ? null : main.error,
    waiting: !there && !gone ? !main.error : !gone && !known && !late,
    reload,
    recheck,
  };
}
