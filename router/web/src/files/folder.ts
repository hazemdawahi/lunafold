import type { Entry, Lock } from "../contract.ts";
import { baseName, isHiddenLitter } from "./paths.ts";

// What a folder shows, made from what the hub says is in it (files-api.md §7.2): one row a file. The version of a file
// that another machine wrote at the same moment is no file of its own to the owner (files-api.md §8.7), and a lock is a
// line on what it holds, while it holds.

export interface FolderRow {
  entry: Entry;
  /** The other versions of this file, each a copy beside it: the owner picks one on the file's page. */
  copies: readonly Entry[];
  /** Who has it in use now. */
  lock: Lock | null;
}

/**
 * Whether a lock says something: it holds until it ends (the hub lists it a little longer), and the owner knows what
 * this browser itself has open (`me`, the id of its web session).
 */
export function holds(l: Pick<Lock, "expiresAt" | "informational" | "holder">, now: number, me: string | null = null): boolean {
  if (l.expiresAt <= now) return false;
  return !(l.informational && me !== null && l.holder.kind === "web_session" && l.holder.id === me);
}

/** The lock on a path: its own, or the one of a folder around it that holds everything in it. The one that blocks first. */
export function lockOf(path: string, locks: readonly Lock[]): Lock | null {
  const on = locks.filter((l) => l.path === path || (l.depth === "infinity" && (l.path === "" || path.startsWith(`${l.path}/`))));
  return on.find((l) => !l.informational) ?? on[0] ?? null;
}

/**
 * The rows of a folder: its folders, then its files, in the hub's order. A copy that a second machine left stands with
 * its file and not beside it; it has a row of its own only where its file is gone. `all` shows the system's own files.
 * `apart` where the page changes no file: nobody can choose there, so the two are two files with two names.
 */
export function folderRows(entries: readonly Entry[], locks: readonly Lock[], all = false, apart = false): FolderRow[] {
  const files = new Set(entries.filter((e) => !apart && e.kind !== "dir" && !e.conflictOf).map((e) => e.path));
  const copies = new Map<string, Entry[]>();
  for (const e of entries) {
    const of = e.conflictOf?.path;
    if (of !== undefined && files.has(of)) copies.set(of, [...(copies.get(of) ?? []), e]);
  }
  const own = entries.filter((e) => (all || !isHiddenLitter(baseName(e.path))) && !(e.conflictOf && files.has(e.conflictOf.path)));
  const row = (entry: Entry): FolderRow => ({ entry, copies: copies.get(entry.path) ?? [], lock: lockOf(entry.path, locks) });
  return [...own.filter((e) => e.kind === "dir"), ...own.filter((e) => e.kind !== "dir")].map(row);
}
