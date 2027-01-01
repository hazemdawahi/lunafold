// Which paths of a space belong to a server with a list of projects (contracts/server-projects.md §1).
import { DEFAULTS, type Entry } from "../../../../contracts/ts/src/index.ts";
import { FilesError, foldPath, validatePath } from "../../../../contracts/ts/src/files-service.ts";
import { isRecord } from "../../lib/json.ts";
import { nameOf, parentOf } from "./tree.ts";

/** What a caller does not see of a space (keep-here.md §5): of the `closed` folders a server knows the names, and nothing at or below one. */
export interface Sight {
  hides: (path: string) => boolean;
  /** The entry is from when a project that is in a closed folder now was at another place. */
  was: (e: Pick<Entry, "path" | "committedAt">) => boolean;
  closed: string[];
}

/** Whether a path is an entry of the list, at or below one, and whether a folder is above one; the linked folder always is. */
function placed(list: readonly string[], key: (p: string) => string) {
  const at = new Set(list.map(key));
  const above = new Set([""]);
  for (const p of at) for (let d = parentOf(p); d !== ""; d = parentOf(d)) above.add(d);
  const inside = (p: string): boolean => {
    for (let q = p; q !== ""; q = parentOf(q)) if (at.has(q)) return true;
    return false;
  };
  return { at, inside, above };
}
const keyOf = (caseInsensitive: boolean) => (caseInsensitive ? foldPath : (p: string) => p);

/**
 * `null` stands for the whole linked folder, an empty list for no project. `folder`: the path is a folder, or a delete,
 * which does not say what it deletes.
 */
export function within(list: readonly string[] | null, caseInsensitive: boolean): (path: string, folder: boolean) => boolean {
  if (list === null || list.includes("")) return () => true;
  const key = keyOf(caseInsensitive);
  const { inside, above } = placed(list, key);
  return (path, folder) => {
    const p = key(path);
    if (inside(p) || (folder && above.has(p))) return true;
    const name = nameOf(p);
    return (name === ".gitignore" || name === ".lunafoldignore") && above.has(parentOf(p));
  };
}

/** Whether a server with this list has the project in a folder or a part of it (server-projects.md §6): the linked folder itself only whole. */
export function holds(list: readonly string[] | null, caseInsensitive: boolean): (root: string) => boolean {
  if (list === null || list.includes("")) return () => true;
  const key = keyOf(caseInsensitive);
  const { inside, above } = placed(list, key);
  return (root) => root !== "" && (inside(key(root)) || above.has(key(root)));
}

/** Whether a path is an entry of this list or a folder above one: a page of the feed ends with its delete (server-projects.md §2). */
export function carries(list: readonly string[], caseInsensitive: boolean): (path: string) => boolean {
  const key = keyOf(caseInsensitive);
  const { at, above } = placed(list, key);
  return (path) => !at.has("") && (at.has(key(path)) || above.has(key(path)));
}

/** The length of a text in an address, never more than `contract.WithinChars` counts for the same one. */
export const addressChars = (text: string): number => encodeURIComponent(text).replaceAll("%20", "+").length;

const wrong = (reason: string) => new FilesError("invalid_request", `invalid within: ${reason}`, { field: "within", reason });

function parsed(text: string, maxChars: number): unknown {
  if (addressChars(text) > maxChars) throw wrong("length");
  try {
    return JSON.parse(text);
  } catch {
    throw wrong("format");
  }
}

function checked(list: unknown): string[] {
  if (!Array.isArray(list) || !list.every((p) => typeof p === "string")) throw wrong("type");
  try {
    for (const p of list) validatePath(p, true);
  } catch {
    throw wrong("path");
  }
  return list;
}

/** The query `within` of the index and the feed (files-api.md §7.1); null when it is absent. */
export const readWithin = (text: string | undefined): string[] | null => (text === undefined ? null : checked(parsed(text, DEFAULTS.serverProjectsMaxChars)));

/** The query `within` of the question for values, the lists of a server by space (values.md §6.1); null when it is absent. */
export function readLists(text: string | undefined): Map<string, string[]> | null {
  if (text === undefined) return null;
  const lists = parsed(text, 2 * DEFAULTS.serverProjectsMaxChars);
  if (!isRecord(lists)) throw wrong("type");
  return new Map(Object.entries(lists).map(([space, list]) => [space, checked(list)]));
}
