import type { Machine } from "./machines.ts";
import type { ProjectView } from "./projects.ts";
import { plural } from "./words.ts";

// Where the files of a project are, for its row and its page (D-1064).

/** So many servers are named, and more are counted. */
const NAMED_MAX = 2;

/** Where a private project is. */
export const onlyOn = (computer: string): string => `Only on ${computer}`;

/** A machine that has connected: one that is still being added has no files yet. */
export const cameIn = (m: Machine): boolean => m.device !== null && m.device.lastSeenAt !== null && m.state !== "not_set_up";
const serversIn = (machines: readonly Machine[]) => machines.filter((m) => m.kind === "server" && cameIn(m));

/**
 * "Only on MacBook Air" for one that the hub has closed. "All computers + gpu-box", or the name of the one computer there is.
 * While a computer works on a click, what it said stands there instead. Names from outside: draw it as remote text.
 */
export function placeOf(project: Pick<ProjectView, "servers" | "keptOn" | "note">, machines: readonly Machine[]): string {
  if (project.keptOn !== undefined) return onlyOn(project.keptOn);
  if (project.note) return project.note;
  const all = machines.filter((m) => m.kind === "computer");
  // Before the first computer has said hello, the one that is set up is the place.
  const computers = all.some(cameIn) ? all.filter(cameIn) : all;
  const servers = serversOf(project, machines);
  const own = computers.length === 1 && serversIn(machines).length === 0 ? computers[0]!.name : computers.length > 0 ? "All computers" : null;
  const there = servers.length > NAMED_MAX ? [plural(servers.length, "server")] : servers.map((m) => m.name);
  return [...(own === null ? [] : [own]), ...there].join(" + ");
}

/** The servers that have a project's files: the ones that the hub names, else every server that is set up. */
export function serversOf({ servers }: Pick<ProjectView, "servers">, machines: readonly Machine[]): Machine[] {
  const there = serversIn(machines);
  return servers === null ? there : there.filter((m) => servers.includes(m.id));
}

/**
 * Whether a server has no project yet. Only a hub that names the servers of a project can say so, and it names a server once
 * that has said how its files stand; without that, false. Screens ask `useEmptyServer` (ui/projects/known.ts).
 */
export function emptyServer(machine: Machine, projects: readonly ProjectView[]): boolean {
  const named = projects.flatMap((p) => (p.servers === null ? [] : [p.servers]));
  return serversIn([machine]).length > 0 && Boolean(machine.device?.fileSync) && !machine.device?.waitsForYes && named.length > 0 && !named.some((servers) => servers.includes(machine.id));
}

/**
 * Whether one computer can keep a project for itself (contracts/keep-here.md §1): a repository or a folder of the hub's own
 * list. The linked folder itself cannot, a worktree goes with its repository, and one click at a time is enough.
 */
export const canBeKept = ({ hubId, root, kind, note }: Pick<ProjectView, "hubId" | "root" | "kind" | "note">): boolean => !note && hubId !== null && root !== "" && (kind === "repository" || kind === "folder");
