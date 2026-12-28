import type { Project } from "../../src/contract.ts";
import { keepRoutes, keptOf } from "./keep.ts";
import type { State } from "./state.ts";
import { fail, ok, ulid, type ApiReq, type Out } from "./util.ts";
import type { Viewers } from "./viewer.ts";

// Projects of the mock router (state.md §17, files-api.md §6.1): the list of contracts/examples, or the one of a scene or a
// test (setProjects); the project of each session; and what the page does that changes the list, a new session in a
// folder that is in no project and a new name.

const NAME_MAX = 64;
const nameOf = (root: string) => root.slice(root.lastIndexOf("/") + 1);
const inside = (path: string, root: string) => root === "" || path === root || path.startsWith(`${root}/`);

/** The projects of one space, or of all, by space and folder as the router orders them. */
export function projectsOf(st: State, spaceId: string | null): Project[] {
  const spaces = st.spaces.filter((s) => !spaceId || s.spaceId === spaceId);
  return spaces.flatMap((s) => st.projects.filter((p) => p.spaceId === s.spaceId).sort((a, b) => (a.root < b.root ? -1 : 1)));
}

/** What each server has of the linked folder (server-projects.md §6), by its name: not the same, and no other server has any. */
const LISTS: Record<string, string[]> = { "build-box": ["lunafold", "shop"], "render-box": ["shop"] };
const serversOf = (st: State, root: string) => st.devices.filter((d) => d.kind === "machine" && LISTS[d.name]?.includes(root)).map((d) => d.deviceId);

/** The innermost project around a folder: the linked folder's own where no other is. */
const around = (st: State, spaceId: string, cwd: string): Project | undefined => projectsOf(st, spaceId).filter((p) => inside(cwd, p.root)).at(-1);

/** An id made from another one: 26 characters, the same each time. */
const idOf = (spaceId: string, n: number) => `prj_${spaceId.slice(4, -4)}${String(n).padStart(4, "0")}`;

/**
 * Other projects from now on: the ones given, else a repository for each folder at the top of a space in which a session
 * ran. Every space has one more, the linked folder itself.
 */
export function setProjects(st: State, given?: Array<Partial<Project> & { root: string }>): void {
  st.projects = st.spaces.flatMap((space) => {
    const sessions = [...st.sessions.values()].filter((s) => s.spaceId === space.spaceId);
    const roots = given ? given.filter((p) => (p.spaceId ?? st.spaces[0]!.spaceId) === space.spaceId) : [...new Set(sessions.map((s) => s.cwd.split("/")[0]!).filter(Boolean))].sort().map((root) => ({ root }));
    const project = (p: Partial<Project> & { root: string }, n: number): Project => ({
      projectId: idOf(space.spaceId, n),
      spaceId: space.spaceId,
      kind: "repository",
      name: nameOf(p.root),
      mainProjectId: null,
      parentProjectId: null,
      state: "present",
      lastActivityAt: Math.max(0, ...sessions.filter((s) => inside(s.cwd, p.root)).map((s) => s.lastActivityAt)) || null,
      servers: serversOf(st, p.root),
      ...p,
    });
    return [project({ root: "", kind: "workspace", name: space.name, lastActivityAt: null }, 0), ...roots.map((p, i) => project(p, i + 1))];
  });
  for (const s of st.sessions.values()) stampProject(st, s);
}

/** Puts the project of its folder on a session: the innermost one (state.md §17.4). */
export function stampProject(st: State, s: { spaceId: string; cwd: string }): void {
  const p = around(st, s.spaceId, s.cwd);
  if (p) Object.assign(s, { projectId: p.projectId });
}

/** The project of a session that is started in `cwd` (state.md §17.4): the innermost one around it, else the folder itself. */
export function projectIdOf(st: State, viewers: Viewers, spaceId: string, cwd: string): string {
  const there = around(st, spaceId, cwd)!;
  if (there.root !== "" || cwd === "") return there.projectId;
  const projectId = `prj_${ulid()}`;
  st.projects.push({ projectId, spaceId, root: cwd, kind: "folder", name: nameOf(cwd), mainProjectId: null, parentProjectId: null, state: "present", lastActivityAt: Date.now(), servers: [] });
  viewers.projectsChanged(spaceId);
  return projectId;
}

export function projectsRoutes(st: State, r: ApiReq, viewers: Viewers): Out | null {
  if (r.method === "GET" && r.path === "/v1/projects") return ok({ projects: projectsOf(st, r.query.get("spaceId")), kept: keptOf(st, r.query.get("spaceId")) });
  const m = /^\/v1\/projects\/([^/]+)$/.exec(r.path);
  if (!m || r.method !== "PATCH") return keepRoutes(st, r, viewers);
  const { name } = (r.body ?? {}) as { name?: string | null };
  if (name != null && (typeof name !== "string" || name.trim() === "" || [...name].length > NAME_MAX)) fail(422, "invalid_request", { field: "name" });
  const p = st.projects.find((x) => x.projectId === decodeURIComponent(m[1]!));
  if (!p) fail(404, "not_found");
  if (name !== undefined) {
    // No name of the owner's own: the folder's name again.
    p!.name = name ?? (nameOf(p!.root) || st.spaces.find((s) => s.spaceId === p!.spaceId)!.name);
    viewers.projectsChanged(p!.spaceId);
  }
  return ok(p);
}
