import { parseValuesYes, valuesYesCovers, type ValuesCopy, type ValuesFile, type ValuesProject, type ValuesView, type ValuesYesStatement } from "../../../../contracts/ts/src/values.ts";
import { baseName } from "../files/paths.ts";
import type { JobView } from "../contract.ts";
import { parseHash } from "../ui/addresses.ts";
import { projectAt, projectInWords, projectName, type ProjectView } from "./projects.ts";

// The values of the projects on one server (values.md §5, §6.1), as its page shows them: which project has the owner's
// yes, which was started without it, and which computer has to wake up before they come. Names and places, never a value.

/** A project with values, on one server. */
export interface ServerValues {
  project: ValuesProject;
  /** The files with a name in them, by their path. */
  files: ValuesFile[];
  /** How many names they hold together. */
  names: number;
  /** The yeses that give them to this server; empty when the owner has not given them. */
  yeses: ServerYes[];
  /** The computer whose values are not sealed for this server yet, one that sleeps first; null when all are. */
  waitsFor: { computer: string; awake: boolean } | null;
}
export interface ServerYes {
  yesId: string;
  says: ValuesYesStatement;
}

const same = (a: ValuesProject, b: ValuesProject) => a.spaceId === b.spaceId && a.root === b.root;

/** The files of one project that hold a name, by their path. */
export function filesOf(view: ValuesView, project: ValuesProject): ValuesFile[] {
  return view.files.filter((f) => same(f, project) && f.names.length > 0).sort((a, b) => (a.name < b.name ? -1 : 1));
}

/**
 * The projects with values that the owner gave this server, and those of `worked` that he did not give it: the ones a
 * session or a job (`startedIn`) ran in there, or waits to. A yes that vouches for no key of this server (values.md §3.3)
 * counts once a copy for its key is there, as it does for the server itself (§6.1).
 */
export function valuesOn(view: ValuesView, server: { deviceId: string; sealKey: string }, worked: readonly ValuesProject[], awake: (deviceId: string) => boolean): ServerValues[] {
  const yeses = view.yeses.flatMap(({ yesId, statement }): ServerYes[] => {
    const says = parseValuesYes(statement);
    return says ? [{ yesId, says }] : [];
  });
  const projects = view.files.filter((f, i) => view.files.findIndex((g) => same(f, g)) === i);
  return projects
    .map(({ spaceId, root }): ServerValues => {
      const project = { spaceId, root };
      const files = filesOf(view, project);
      const here = (f: ValuesFile) => f.copies.some((c) => c.to === server.deviceId && c.sealKey === server.sealKey);
      const vouches = (y: ServerYes) => y.says.project !== null && y.says.keys.some((k) => k.deviceId === server.deviceId && k.sealKey === server.sealKey);
      const covering = yeses.filter((y) => valuesYesCovers(y.says, project, server.deviceId, server.sealKey));
      const given = covering.some(vouches) || files.some(here) ? covering : [];
      const missing = given.length > 0 ? files.filter((f) => !here(f)) : [];
      const waits = missing.find((f) => !awake(f.by)) ?? missing[0];
      return { project, files, names: files.reduce((n, f) => n + f.names.length, 0), yeses: given, waitsFor: waits ? { computer: waits.by, awake: awake(waits.by) } : null };
    })
    .filter((v) => v.names > 0 && (v.yeses.length > 0 || worked.some((w) => same(w, v.project))))
    .sort((a, b) => (a.project.root < b.project.root ? -1 : 1));
}

/** The projects of the jobs on one server, also of those that still wait: the owner can give their values there. */
export const startedIn = (jobs: readonly JobView[], deviceId: string, projects: readonly ProjectView[]): ValuesProject[] =>
  jobs.filter((j) => j.deviceId === deviceId).flatMap((j) => projectAt(j.spaceId, j.cwd, projects) ?? []);

/** The start whose line was pressed because it needs the owner's yes, for as long as he is on the page of its server. */
let pressed: JobView | null = null;
export function askValuesFor(job: JobView): void {
  pressed = job;
  window.addEventListener("hashchange", forgetOnLeaving);
}
/** By the address and not by the page's own end: a page that is drawn anew has not closed. */
function forgetOnLeaving(): void {
  if (pressed && parseHash(location.hash).parts[1] === pressed.deviceId) return;
  pressed = null;
  window.removeEventListener("hashchange", forgetOnLeaving);
}

/** The values that this start waits for: the server's page opens with their question, once. */
export function valuesAskedFor(all: readonly ServerValues[], deviceId: string, projects: readonly ProjectView[]): ServerValues | null {
  if (pressed?.deviceId !== deviceId || all.length === 0) return null;
  const [project] = startedIn([pressed], deviceId, projects);
  pressed = null;
  return all.find((v) => project && same(v.project, project) && v.yeses.length === 0) ?? null;
}

/** What a project is called where its values are spoken of: by its folder's path when another project has the same name. */
export function valuesProjectName(project: ValuesProject, projects: readonly ProjectView[]): string {
  const known = projects.find((p) => same(p, project));
  const name = known ? projectInWords(known) : baseName(project.root) || "This folder";
  const twin = projects.some((p) => !same(p, project) && projectInWords(p) === name);
  return twin ? project.root || projectName({ root: "", name }) : name;
}

/** What "Take back" does, before the owner says yes to it: also that a yes for more than this ends for all of it. */
export function takeBackText(v: Pick<ServerValues, "yeses">, project: string, machine: string): string {
  const wide = v.yeses
    .filter(({ says }) => says.deviceId === null || says.project === null)
    .map(({ says }) => `${says.project === null ? "every project" : project} on ${says.deviceId === null ? "all your machines" : machine}`);
  return [
    wide.length > 0 ? `You gave them for ${[...new Set(wide)].join(" and ")}, so they are taken out everywhere there.` : `${machine} takes them out of the files of ${project}.`,
    "What a program has read already stays with it: change a secret that must end.",
  ].join(" ");
}

// The values on a server as the page shows them with a list of machines: by the copies that the hub has for it.

/** The copy of a file that the hub has for a machine; undefined for none, and once it holds no bytes of it any more. */
export const sentTo = (f: ValuesFile, deviceId: string): ValuesCopy | undefined => f.copies.find((c) => c.to === deviceId && c.sealKey !== null);

/** A project whose values the hub has for one server. */
export interface SentValues {
  project: ValuesProject;
  files: ValuesFile[];
  names: number;
  /** When the newest of them came. */
  at: number;
}

/** With a list of machines (contracts/values.md §12) a yes stands in no answer of the hub: what is there are the copies. */
export function valuesSentTo(view: ValuesView, deviceId: string): SentValues[] {
  const there = view.files.filter((f) => f.names.length > 0 && sentTo(f, deviceId));
  return there
    .filter((f, i) => there.findIndex((g) => g.spaceId === f.spaceId && g.root === f.root) === i)
    .map(({ spaceId, root }) => {
      const files = filesOf(view, { spaceId, root }).filter((f) => sentTo(f, deviceId));
      return { project: { spaceId, root }, files, names: files.reduce((n, f) => n + f.names.length, 0), at: Math.max(...files.map((f) => sentTo(f, deviceId)!.at)) };
    })
    .sort((a, b) => (a.project.root < b.project.root ? -1 : 1));
}
