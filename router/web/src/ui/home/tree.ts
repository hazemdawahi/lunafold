import type { SessionSummary } from "../../contract.ts";
import { projectOf, type ProjectView } from "../../state/projects.ts";
import { sortedSessions, type SessionMap } from "../../state/sessions.ts";
import { goesOn } from "./words.ts";

// The workspace as Home shows it: the projects used last, and under each what goes on there and what was done last.

export const PROJECTS_SHOWN = 5;
export const ROWS_SHOWN = 3;

export interface Branch {
  project: ProjectView;
  /** What goes on, the newest first, then what was done last. */
  sessions: SessionSummary[];
  /** How many more go on there than `sessions` has. */
  more: number;
}

export interface Tree {
  branches: Branch[];
  /** Projects that are not among the branches. */
  rest: number;
  /** Every project and every session, shown or not, in the order they stand: for the next `treeOf`. */
  order: string[];
}

/**
 * A list, the newest first, in the order it was last seen in. What is new in it comes first when it is the newest of
 * all, last when it is the oldest, else right after the one it follows.
 */
export function steady<T>(list: readonly T[], keyOf: (item: T) => string, seen: ReadonlyMap<string, number>): T[] {
  const placeOf = (item: T) => seen.get(keyOf(item));
  const out = list.filter((item) => placeOf(item) !== undefined).sort((a, b) => placeOf(a)! - placeOf(b)!);
  list.forEach((item, i) => {
    if (placeOf(item) !== undefined) return;
    out.splice(i === 0 ? 0 : i === list.length - 1 ? out.length : out.indexOf(list[i - 1]!) + 1, 0, item);
  });
  return out;
}

/**
 * Three rows a project: what goes on comes first, and the session done last has a row in any case, so that yesterday's
 * is one tap away on a busy day too. When more goes on, a line says how many; a fourth row stands where that line would
 * say "1 more". A project where something goes on is always shown; the others fill the room that is left. They stand in
 * the order of their last use, whatever goes on in them.
 *
 * `before` is the order the page has shown. Two sessions that work take turns in being the newest, every few seconds:
 * while the page is looked at each keeps its place, and no row moves away under a finger.
 */
export function treeOf(sessions: SessionMap, projects: readonly ProjectView[], before: readonly string[] = []): Tree {
  const seen = new Map(before.map((key, i) => [key, i]));
  const own = new Map<string, SessionSummary[]>();
  for (const s of sortedSessions(sessions)) {
    const p = projectOf(s, projects);
    if (p) own.set(p.id, [...(own.get(p.id) ?? []), s]);
  }
  const keyOf = (s: SessionSummary) => `${goesOn(s) ? "on" : "done"}:${s.sessionId}`;
  for (const [id, mine] of own) own.set(id, [...steady(mine.filter(goesOn), keyOf, seen), ...steady(mine.filter((s) => !goesOn(s)), keyOf, seen)]);
  // The linked folder itself is no project; it shows while a session runs right in it.
  const there = projects.filter((p) => p.root !== "" || own.has(p.id)).sort((a, b) => (b.lastActivityAt ?? 0) - (a.lastActivityAt ?? 0));
  const all = steady(there, (p) => p.id, seen);
  const busy = (p: ProjectView) => own.get(p.id)?.some(goesOn) ?? false;
  const shown = new Set([...all.filter(busy), ...all.filter((p) => !busy(p))].slice(0, PROJECTS_SHOWN));
  const branches = all
    .filter((p) => shown.has(p))
    .map((project): Branch => {
      const mine = own.get(project.id) ?? [];
      const [going, done] = [mine.filter(goesOn), mine.filter((s) => !goesOn(s))];
      const last = Math.min(1, done.length);
      const first = going.length + last <= ROWS_SHOWN + 1 ? going : going.slice(0, ROWS_SHOWN - last);
      return { project, sessions: [...first, ...done.slice(0, Math.max(last, ROWS_SHOWN - first.length))], more: going.length - first.length };
    });
  return { branches, rest: all.length - branches.length, order: [...all.map((p) => p.id), ...[...own.values()].flat().map(keyOf)] };
}
