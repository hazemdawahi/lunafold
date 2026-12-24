import { app, type AppState } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";

/**
 * Whether the page knows which projects there are. The hub names one on every session (`projectId`) and sends the list of
 * each linked folder over the live connection, which can come after the sessions do. So while a session names its project
 * and the list of its linked folder is not here, that list is on its way: until then nothing is said to be missing, and
 * no list is drawn that the hub's own would take the place of. On the live connection the lists come ahead of the sessions
 * (contracts/stream.md §6): one that is not here then does not come, since the hub could not store it, and the page goes
 * by the folders in which sessions ran.
 */
export function projectsKnown(s: Pick<AppState, "sessions" | "projects" | "projectsCame">): boolean {
  if (s.projectsCame) return true;
  for (const x of Object.values(s.sessions)) {
    if (typeof x.projectId === "string" && s.projects[x.spaceId] === undefined) return false;
  }
  return true;
}

/** The sessions, the linked folders and the projects are here: a screen of projects can say what there is and what is not. */
export const useProjectsLoaded = (): boolean => useStore(app, (s) => s.sessionsLoaded && s.status !== null && projectsKnown(s));
