import type { SessionSummary } from "../../contract.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { projectName, type ProjectView } from "../../state/projects.ts";
import { sessionTitle } from "../../state/sessions.ts";
import { shortList } from "./nowWords.ts";

// What a few typed letters find among the projects and the sessions the page holds. The field of Projects and the search
// over the whole app (SearchDialog.tsx) use the same rule, and neither asks the hub.

/**
 * How well a row fits what was typed: every word of it is in the row's name or its project's, best at the start of the
 * name, then of a word. 0 hides the row. A row's `value` is its id, a space and its name: the id is no name.
 */
export function fits(value: string, typed: string, keywords: readonly string[] = []): number {
  const name = value.slice(value.indexOf(" ") + 1).toLowerCase();
  const around = keywords.join(" ").toLowerCase();
  let worst = 1;
  for (const word of typed.toLowerCase().split(/\s+/).filter(Boolean)) {
    const at = name.indexOf(word);
    const score = at === 0 ? 1 : at > 0 ? (/[\s/._-]/.test(name[at - 1]!) ? 0.8 : 0.5) : around.includes(word) ? 0.2 : 0;
    if (score === 0) return 0;
    worst = Math.min(worst, score);
  }
  return worst;
}

/** A row of the search over the whole app: where it leads, its name, and what else finds it (a session's project). */
export interface SearchRow {
  /** Different for each row, and no name: nobody types it. */
  id: string;
  name: string;
  words?: readonly string[];
}

/** What the search field compares with: `fits` takes the id off again. A folder's path can be part of an id, and has spaces. */
export const rowValue = (r: SearchRow): string => `${r.id.replaceAll(" ", "\u00a0")} ${r.name}`;

/**
 * The groups of the search as they stand for what is typed: the one with the best fit first, so that Enter opens it. Of
 * two that fit as well the first of the list stays first. The rows of a group are sorted by the list itself (cmdk).
 */
export function bestFirst<G extends { rows: readonly SearchRow[] }>(groups: readonly G[], typed: string): G[] {
  const best = (g: G) => g.rows.reduce((n, r) => Math.max(n, fits(rowValue(r), typed, r.words)), 0);
  return groups
    .map((g) => ({ g, score: best(g) }))
    .sort((a, b) => b.score - a.score)
    .map(({ g }) => g);
}

/** The most sessions of one project that a search shows: the rest is a word more away. */
const FOUND_MAX = 8;

export interface Found {
  project: ProjectView;
  sessions: SessionSummary[];
}

/**
 * The projects with something that fits: one whose name does shows as it always does; else the sessions of it that fit
 * show under it. The best fit comes first. `sessionsOf` gives a project's sessions in their order.
 */
export function find(typed: string, projects: readonly ProjectView[], sessionsOf: (p: ProjectView) => readonly SessionSummary[]): Found[] {
  const found = projects.flatMap((project) => {
    const name = escapeRemote(projectName(project));
    const own = sessionsOf(project);
    const byName = fits(` ${name}`, typed);
    if (byName > 0) return [{ project, sessions: shortList(own), score: byName }];
    const hits = own.map((s) => ({ s, score: fits(` ${escapeRemote(sessionTitle(s))}`, typed, [name]) })).filter((h) => h.score > 0);
    if (hits.length === 0) return [];
    const list = hits.map((h) => h.s).slice(0, FOUND_MAX);
    // A session's title is a longer text than a project's name: at the same place in it a project comes first.
    return [{ project, sessions: list, score: Math.max(...hits.map((h) => h.score)) - 0.1 }];
  });
  return found.sort((a, b) => b.score - a.score).map(({ project, sessions }) => ({ project, sessions }));
}
