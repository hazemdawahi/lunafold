import { app, type AppState } from "../../state/app.ts";
import type { Machine } from "../../state/machines.ts";
import { emptyServer } from "../../state/places.ts";
import type { ProjectView } from "../../state/projects.ts";
import { useStore } from "../../state/store.ts";

/** The hub's list of each linked folder is here. */
const allListed = (s: Pick<AppState, "status" | "projects">): boolean => s.status !== null && s.status.spaces.every((x) => s.projects[x.spaceId] !== undefined);

/**
 * Whether the page knows which projects there are. The hub names one on every session (`projectId`) and sends the list of
 * each linked folder over the live connection, which can come after the sessions do. So while a session names its project
 * and the list of its linked folder is not here, that list is on its way: until then nothing is said to be missing, and
 * no list is drawn that the hub's own would take the place of. On the live connection the lists come ahead of the sessions
 * (contracts/stream.md §6): one that is not here then does not come, since the hub could not store it, and the page goes
 * by the folders in which sessions ran.
 *
 * Without sessions of our own no session names a project: the list of each linked folder has to be here, or all of them came.
 */
export function projectsKnown(s: Pick<AppState, "ourSessions" | "status" | "sessions" | "projects" | "projectsCame">): boolean {
  if (s.projectsCame) return true;
  if (!s.ourSessions) return allListed(s);
  for (const x of Object.values(s.sessions)) {
    if (typeof x.projectId === "string" && s.projects[x.spaceId] === undefined) return false;
  }
  return true;
}

/** The sessions, the linked folders and the projects are here: a screen of projects can say what there is and what is not. */
export const useProjectsLoaded = (): boolean => useStore(app, (s) => s.sessionsLoaded && s.status !== null && projectsKnown(s));

/**
 * Says of a server that it has no project yet, on the page without sessions of our own (D-1064). That needs every list: one
 * that is missing may name the server, also where the hub has sent all that it could. The copy of last time says nothing.
 */
export function useEmptyServer(projects: readonly ProjectView[]): (m: Machine) => boolean {
  const known = useStore(app, (s) => !s.ourSessions && !s.stale && allListed(s));
  return (m) => known && emptyServer(m, projects);
}
