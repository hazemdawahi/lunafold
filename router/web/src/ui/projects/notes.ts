import type { Machine } from "../../state/machines.ts";
import { projectAt, type ProjectView } from "../../state/projects.ts";
import { loneFiles, type LoneFile } from "../../state/syncWords.ts";
import type { PlacedWarning } from "../../state/warnings.ts";

/**
 * What a project's page has to say of its files: the warnings about it, and its files that are only on one machine. What
 * belongs to no project of its own, the linked folder itself, stands on Projects.
 */
export function projectNotes(p: ProjectView | null, projects: readonly ProjectView[], machines: readonly Machine[], warnings: readonly PlacedWarning[], now: number): { said: PlacedWarning[]; lone: LoneFile[] } {
  if (!p || p.root === "") return { said: [], lone: [] };
  const own = (ns: string, path: string) => projectAt(ns, path, projects)?.id === p.id;
  return {
    said: warnings.filter((w) => w.place.at === "project" && own(w.place.ns, w.place.path)),
    lone: machines.flatMap((m) => loneFiles(m, warnings, now).files.map((f) => ({ ...f, key: `${m.id}:${f.key}` }))).filter((f) => own(f.spaceId ?? p.spaceId, f.path)),
  };
}
