import type { KeepAnswer, KeepProjectRequest, KeptFolder } from "../../src/contract.ts";
import type { State } from "./state.ts";
import { fail, ok, type ApiReq, type Out } from "./util.ts";
import type { Viewers } from "./viewer.ts";

// "Keep on one computer" of the mock router (contracts/keep-here.md, files-api.md §6.2): the folders that are closed, and
// the one computer that a page asks. Its answer is that the project was in the hub, unless a test says another one.

export const CAN_KEEP = "keep_here";
const at = (n: number) => `kep_01m9vpv580rhem3e2msh${String(n).padStart(6, "0")}`;
const below = (path: string, root: string) => path === root || path.startsWith(`${root}/`);

export const keptOf = (st: State, spaceId: string | null): KeptFolder[] => st.kept.filter((k) => !spaceId || k.spaceId === spaceId);

/** The folder is closed from now on, and its project is in the other list. */
export function close(st: State, spaceId: string, path: string, deviceId: string, since = Date.now()): void {
  st.projects = st.projects.filter((p) => p.spaceId !== spaceId || p.root === "" || !below(p.root, path));
  const deviceName = st.devices.find((d) => d.deviceId === deviceId)!.name;
  st.kept.push({ id: at(st.kept.length + 1), spaceId, path, name: path.slice(path.lastIndexOf("/") + 1), deviceId, deviceName, since });
}

/** The computer has finished the click that it said "stopping" of: the hub has closed the folder. */
export function closes(st: State, root: string): void {
  const p = st.projects.find((x) => x.root === root)!;
  close(st, p.spaceId, root, st.devices.find((d) => d.kind === "laptop")!.deviceId);
}

/** A change at or below a closed folder, or of a folder around it: `423 locked` with the lock made from its row. */
export function checkClosed(st: State, spaceId: string, paths: readonly string[]): void {
  for (const path of paths) {
    const k = keptOf(st, spaceId).find((f) => below(path, f.path));
    if (!k) continue;
    const lock = { lockId: k.id.replace("kep_", "lck_"), token: null, namespace: spaceId, path: k.path, depth: "infinity", scope: "exclusive", kind: "advisory", reason: "user", informational: false, holder: { kind: "device", id: k.deviceId, name: k.deviceName }, owner: null, timeoutS: 3600, createdAt: k.since, expiresAt: k.since + 86_400_000, lockNull: false, baseEtag: null, kept: true };
    fail(423, "locked", { path, lock });
  }
}

export function keepRoutes(st: State, r: ApiReq, viewers: Viewers): Out | null {
  const m = /^\/v1\/projects\/([^/]+)\/keep$/.exec(r.path);
  if (!m || r.method !== "POST") return null;
  const p = st.projects.find((x) => x.projectId === decodeURIComponent(m[1]!));
  const d = st.devices.find((x) => x.deviceId === (r.body as KeepProjectRequest | undefined)?.deviceId);
  if (!p || !d) return fail(404, "not_found");
  if (p.root === "") fail(400, "invalid_request", { field: "projectId" });
  if (d.kind !== "laptop") fail(400, "invalid_request", { field: "deviceId" });
  if (!d.capabilities?.includes(CAN_KEEP)) fail(501, "not_supported", { capability: CAN_KEEP });
  if (d.presence !== "online" || st.keepSays === "silent") fail(503, "unavailable");
  const answer: KeepAnswer = (st.keepSays as KeepAnswer | undefined) ?? { state: "kept", hubCopy: true, ...(st.devices.length > 1 ? { others: true as const } : {}) };
  if (answer.state === "kept" && answer.hubCopy) {
    close(st, p.spaceId, p.root, d.deviceId);
    viewers.projectsChanged(p.spaceId);
  }
  return ok(answer);
}
