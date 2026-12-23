import type { Project } from "../../src/contract.ts";
import type { State } from "./state.ts";
import { fail, ok, ulid, type ApiReq, type Out } from "./util.ts";
import type { Viewers } from "./viewer.ts";

// Projects of the mock router (state.md §17, files-api.md §6.1): the list of contracts/examples, and the one thing the
// page does that adds to it, a new session in a folder that is in no project.

const nameOf = (root: string) => root.slice(root.lastIndexOf("/") + 1);

/** The projects of one space, or of all, by space and folder as the router orders them. */
export function projectsOf(st: State, spaceId: string | null): Project[] {
  const spaces = st.spaces.filter((s) => !spaceId || s.spaceId === spaceId);
  return spaces.flatMap((s) => st.projects.filter((p) => p.spaceId === s.spaceId).sort((a, b) => (a.root < b.root ? -1 : 1)));
}

/** The project of a session that is started in `cwd` (state.md §17.4): the innermost one around it, else the folder itself. */
export function projectIdOf(st: State, viewers: Viewers, spaceId: string, cwd: string): string {
  const around = projectsOf(st, spaceId).filter((p) => p.root === "" || p.root === cwd || cwd.startsWith(`${p.root}/`)).at(-1)!;
  if (around.root !== "" || cwd === "") return around.projectId;
  const projectId = `prj_${ulid()}`;
  st.projects.push({ projectId, spaceId, root: cwd, kind: "folder", name: nameOf(cwd), mainProjectId: null, parentProjectId: null, state: "present", lastActivityAt: Date.now() });
  viewers.projectsChanged(spaceId);
  return projectId;
}

export function projectsRoutes(st: State, r: ApiReq, viewers: Viewers): Out | null {
  if (r.method === "GET" && r.path === "/v1/projects") return ok({ projects: projectsOf(st, r.query.get("spaceId")) });
  const m = /^\/v1\/projects\/([^/]+)$/.exec(r.path);
  if (!m || r.method !== "PATCH") return null;
  const { name } = (r.body ?? {}) as { name?: string | null };
  if (name != null && (typeof name !== "string" || name === "" || [...name].length > 64)) fail(422, "invalid_request", { field: "name" });
  const p = st.projects.find((x) => x.projectId === decodeURIComponent(m[1]!));
  if (!p) fail(404, "not_found");
  if (name !== undefined) {
    p!.name = name ?? (nameOf(p!.root) || st.spaces.find((s) => s.spaceId === p!.spaceId)!.name);
    viewers.projectsChanged(p!.spaceId);
  }
  return ok(p);
}
