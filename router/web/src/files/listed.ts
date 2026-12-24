import type { Entry, Lock } from "../contract.ts";
import { filesApi } from "../api/routes.ts";
import { kept } from "../state/kept.ts";
import { parentOf } from "./paths.ts";

// What is in a folder, as the hub listed it last on this page. A file that is opened from its folder shows at once with
// what the list said about it, while the hub is asked for the file itself.

export interface FolderPage {
  entries: Entry[];
  locks: Lock[];
  /** The folder has more than this. */
  nextCursor: string | null;
  /** The hub's head the list was read at; a word about a change up to it is no news. */
  asOfSeq: number | null;
}

const folders = kept<FolderPage>(24);
const keyOf = (ns: string, dir: string) => `${ns}:${dir}`;

/** The folder from its start, or with `before` what comes after that. */
export async function loadFolder(ns: string, dir: string, before?: FolderPage): Promise<FolderPage> {
  const { entries, locks, nextCursor, asOfSeq } = await filesApi.entries(ns, dir, before?.nextCursor);
  const page = before ? { ...before, entries: [...before.entries, ...entries], locks: [...before.locks, ...locks], nextCursor } : { entries, locks, nextCursor, asOfSeq: asOfSeq ?? null };
  folders.set(keyOf(ns, dir), page);
  return page;
}

/** Folders that are read a moment before they open (ui/files/warm.ts): the screen takes the answer that is on its way. */
const ahead = new Map<string, Promise<FolderPage>>();

export function readAhead(ns: string, dir: string): void {
  const key = keyOf(ns, dir);
  if (folders.get(key) || ahead.has(key)) return;
  const page = loadFolder(ns, dir);
  const over = () => void (ahead.get(key) === page && ahead.delete(key));
  ahead.set(key, page);
  page.then(over, over);
}

/** The folder from its start, for who has just opened it. */
export function openFolder(ns: string, dir: string): Promise<FolderPage> {
  const key = keyOf(ns, dir);
  const page = ahead.get(key);
  ahead.delete(key);
  return page ?? loadFolder(ns, dir);
}

export const listedFolder = (ns: string, dir: string): FolderPage | undefined => folders.get(keyOf(ns, dir));

/** A file as its folder has it, with the locks there; undefined where that folder was not read, or is longer than what was. */
export function listedFile(ns: string, path: string): { entry: Entry; locks: readonly Lock[] } | undefined {
  const page = listedFolder(ns, parentOf(path));
  const entry = page?.entries.find((e) => e.path === path);
  return page && entry ? { entry, locks: page.locks } : undefined;
}
