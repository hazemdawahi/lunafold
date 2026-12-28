import { useMemo } from "react";
import type { DeploymentStatus, KeptFolder, Project, ProjectKind, SessionSummary } from "../contract.ts";
import { projectsApi } from "../api/routes.ts";
import { baseName } from "../files/paths.ts";
import { href } from "../ui/addresses.ts";
import { app } from "./app.ts";
import type { SessionMap } from "./sessions.ts";
import { useStore } from "./store.ts";

// The projects of the linked folders. The hub sends them (`projects.changed`, contracts/state.md §17). Until its list is
// here, and while it cannot make one, each folder where a session was started is one, and a folder inside another belongs
// to the outer one. Every linked folder also has a view of itself (`root: ""`, "All of dev"): what is in no project is
// there.

/** The hub's list of each linked folder. */
export type HubProjects = Readonly<Record<string, readonly Project[]>>;
/** The folders of each linked folder that the hub has closed, since one computer keeps them for itself (contracts/keep-here.md §5). */
export type HubKept = Readonly<Record<string, readonly KeptFolder[]>>;

export interface ProjectView {
  id: string;
  /** The hub's id for it; null for a project this page found by itself. */
  hubId: string | null;
  spaceId: string;
  /** Its folder in the space; "" is the linked folder itself. */
  root: string;
  name: string;
  kind: ProjectKind;
  /** Its folder is gone, and sessions still belong to it. */
  missing: boolean;
  lastActivityAt: number | null;
  /** The servers that have its files; null: the hub names none, and every server holds the whole folder (state/places.ts). */
  servers: readonly string[] | null;
  /** The computer that keeps it for itself: the hub has closed it, and it is in no list but `useListed`. */
  keptOn?: string;
  /** What a computer said of a click that it has not finished yet (`keeping` in state/app.ts), only in `useListed`. */
  note?: string | undefined;
  /** Its page. */
  href: string;
}

/** The servers that the hub names for a project. Its own type, until the contract has the field. */
export const serversNamed = (p: Project & { servers?: readonly string[] | null }): readonly string[] | null => p.servers ?? null;

const inside = (path: string, root: string) => root === "" || path === root || path.startsWith(`${root}/`);

/** A project of the page's own, while the hub's list is not here. */
function found(spaceId: string, root: string, name: string, lastActivityAt: number | null): ProjectView {
  return { id: `${spaceId}:${root}`, hubId: null, spaceId, root, name, kind: root ? "folder" : "workspace", missing: false, lastActivityAt, servers: null, href: href(["p", spaceId], { root: root || undefined }) };
}

function fromSessions(spaceId: string, spaceName: string, sessions: readonly SessionSummary[]): ProjectView[] {
  const last = new Map<string, number>();
  for (const s of sessions) last.set(s.cwd, Math.max(last.get(s.cwd) ?? 0, s.lastActivityAt));
  const folders = [...last.keys()].filter((f) => f !== "");
  const tops = folders.filter((f) => !folders.some((o) => o !== f && inside(f, o)));
  const views = tops.map((root) => found(spaceId, root, baseName(root), Math.max(...folders.filter((f) => inside(f, root)).map((f) => last.get(f)!))));
  return [found(spaceId, "", spaceName, last.get("") ?? null), ...views];
}

/** Newest activity first, projects without a session after them by name; the linked folder itself comes last. */
function inOrder(views: ProjectView[]): ProjectView[] {
  return views.sort((a, b) => Number(a.root === "") - Number(b.root === "") || (b.lastActivityAt ?? 0) - (a.lastActivityAt ?? 0) || a.name.localeCompare(b.name) || a.root.localeCompare(b.root));
}

/** Every project, space by space in the hub's order. Each space ends with the view of the linked folder itself. */
export function projectsOf(status: Pick<DeploymentStatus, "spaces"> | null, sessions: SessionMap, fromHub: HubProjects = {}): ProjectView[] {
  const all = Object.values(sessions);
  const names = new Map((status?.spaces ?? []).map((s) => [s.spaceId, s.name]));
  // Sessions can arrive before the status: their folder has a place at once, and its name a moment later.
  for (const s of all) if (!names.has(s.spaceId)) names.set(s.spaceId, "");
  return [...names].flatMap(([spaceId, spaceName]) => {
    const given = fromHub[spaceId];
    const own = all.filter((s) => s.spaceId === spaceId);
    if (!given) return inOrder(fromSessions(spaceId, spaceName, own));
    const newest = new Map<string | undefined, number>();
    for (const s of own) newest.set(s.projectId, Math.max(newest.get(s.projectId) ?? 0, s.lastActivityAt));
    const views = given.map((p): ProjectView => {
      const last = Math.max(p.lastActivityAt ?? 0, newest.get(p.projectId) ?? 0);
      return { id: p.projectId, hubId: p.projectId, spaceId, root: p.root, name: p.name, kind: p.kind, missing: p.state === "missing", lastActivityAt: last || null, servers: serversNamed(p), href: href(["p", p.projectId]) };
    });
    if (!views.some((v) => v.root === "")) views.push(found(spaceId, "", spaceName, null));
    return inOrder(views);
  });
}

/** The innermost project that holds a path; the linked folder itself when none does. Null for a space nobody knows. */
export function projectAt(spaceId: string, path: string, all: readonly ProjectView[]): ProjectView | null {
  let best: ProjectView | null = null;
  for (const p of all) if (p.spaceId === spaceId && inside(path, p.root) && (!best || p.root.length > best.root.length)) best = p;
  return best;
}

/** The project of a session: the one the hub names, else the one that holds its folder. */
export function projectOf(session: Pick<SessionSummary, "spaceId" | "cwd" | "projectId">, all: readonly ProjectView[]): ProjectView | null {
  const id = session.projectId;
  return (id ? all.find((p) => p.hubId === id) : undefined) ?? projectAt(session.spaceId, session.cwd, all);
}

/** The project of an address: `#/p/<projectId>`, or `#/p/<spaceId>?root=` from before the hub had one. */
export function projectByAddress(id: string, root: string, all: readonly ProjectView[]): ProjectView | null {
  return all.find((p) => p.hubId === id) ?? all.find((p) => p.spaceId === id && p.root === root) ?? null;
}

/** "shop", or "All of dev" for the linked folder itself. */
export function projectName(p: Pick<ProjectView, "root" | "name">): string {
  return p.root === "" ? `All of ${projectInWords(p)}` : p.name;
}

/** The same in a sentence: "the packages of shop", and "of dev" for the linked folder itself. */
export function projectInWords(p: Pick<ProjectView, "name">): string {
  return p.name || "your folder";
}

/** Gives a project the owner's name, or its folder's name again (null). Only the hub's own projects can have one. */
export async function renameProject(p: ProjectView, name: string | null): Promise<void> {
  if (p.hubId === null) throw new Error("Your hub cannot rename a project yet.");
  const next = await projectsApi.rename(p.hubId, name);
  app.set((s) => {
    const list = s.projects[p.spaceId];
    return list ? { projects: { ...s.projects, [p.spaceId]: list.map((x) => (x.projectId === next.projectId ? next : x)) } } : {};
  });
}

export function useProjects(): ProjectView[] {
  const spaces = useStore(app, (s) => s.status?.spaces ?? null);
  const sessions = useStore(app, (s) => s.sessions);
  const fromHub = useStore(app, (s) => s.projects);
  return useMemo(() => projectsOf(spaces ? { spaces } : null, sessions, fromHub), [spaces, sessions, fromHub]);
}

/** The projects as a list of them shows them: with the closed ones, whose old copy can be read. No session starts there and nothing is put there. */
export function useListed(): ProjectView[] {
  const projects = useProjects();
  const kept = useStore(app, (s) => s.kept);
  const keeping = useStore(app, (s) => s.keeping);
  return useMemo(
    () => [
      ...projects.map((p) => ({ ...p, note: keeping[`${p.spaceId}:${p.root}`] })),
      ...Object.values(kept)
        .flat()
        .map((k): ProjectView => ({ ...found(k.spaceId, k.path, k.name, k.since), href: href(["files", k.spaceId], { path: k.path }), keptOn: k.deviceName })),
    ],
    [projects, kept, keeping],
  );
}
