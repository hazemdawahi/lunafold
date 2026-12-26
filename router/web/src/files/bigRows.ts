import type { DataLine, DataView } from "../contract.ts";
import { isFolder } from "../state/bigFileWords.ts";
import type { FolderRow } from "./folder.ts";

// Big files stand in their folder like the others, though the hub has them in a list of their own (contracts/data-moves.md
// §7): a file, a folder that is one line, and the folders that nothing but big files is in.

export interface BigRow {
  path: string;
  folder: boolean;
  /** Null for a folder that only holds some further down. */
  line: DataLine | null;
}
export type ListRow = FolderRow | BigRow;
export const pathOf = (r: ListRow): string => ("entry" in r ? r.entry.path : r.path);

export const lineOf = (view: DataView | null | undefined, path: string): DataLine | null => view?.lines.find((l) => l.path === path) ?? null;
/** The folder of which a path is a part, where that folder is one line. */
export const lineAround = (view: DataView | null | undefined, path: string): DataLine | null => view?.lines.find((l) => path.startsWith(`${l.path}/`) && isFolder(l)) ?? null;

/** What the folder `dir` has of them, by path. */
export function bigIn(view: DataView | null | undefined, dir: string): ReadonlyMap<string, BigRow> {
  const rows = new Map<string, BigRow>();
  const below = dir === "" ? "" : `${dir}/`;
  for (const line of view?.lines ?? []) {
    if (!line.path.startsWith(below)) continue;
    const end = line.path.indexOf("/", below.length);
    const path = end < 0 ? line.path : line.path.slice(0, end);
    if (end < 0) rows.set(path, { path, folder: isFolder(line), line });
    else if (!rows.has(path)) rows.set(path, { path, folder: true, line: null });
  }
  return rows;
}

/** Two lists in the order of their paths, as one. */
function merged(a: readonly ListRow[], b: readonly ListRow[]): ListRow[] {
  const out: ListRow[] = [];
  let i = 0;
  for (const row of a) {
    while (i < b.length && pathOf(b[i]!) < pathOf(row)) out.push(b[i++]!);
    out.push(row);
  }
  return [...out, ...b.slice(i)];
}

/**
 * The rows of a folder with its big files among them, folders first. `upTo` is the last path of a folder that has more
 * than was read: what comes after it shows with the rest. Of those that only this list has at most `max` show, and `more`
 * says that there are others.
 */
export function withBigFiles(rows: readonly FolderRow[], big: ReadonlyMap<string, BigRow>, { whole, upTo, max }: { whole: boolean; upTo: string | null; max: number }): { rows: ListRow[]; more: boolean } {
  const left = new Map(big);
  const own: ListRow[] = [];
  for (const row of rows) {
    const { entry } = row;
    const there = left.get(entry.path);
    left.delete(entry.path);
    // Its entry is what it was before it became a big one. In a list that has all of them, one without a line was deleted.
    if (there?.line) own.push(there);
    else if (!(entry.data && whole)) own.push(row);
  }
  const rest = [...left.values()].filter((r) => upTo === null || r.path <= upTo).sort((a, b) => (a.path < b.path ? -1 : 1));
  const shown = rest.slice(0, max);
  const isDir = (r: ListRow) => ("entry" in r ? r.entry.kind === "dir" : r.folder);
  const part = (dirs: boolean) => merged(own.filter((r) => isDir(r) === dirs), shown.filter((r) => isDir(r) === dirs));
  return { rows: [...part(true), ...part(false)], more: rest.length > max };
}
