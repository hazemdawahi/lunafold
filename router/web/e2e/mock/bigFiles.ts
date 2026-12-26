import type { DataBringRequest, DataForgetRequest, DataLine, DataOnlyFile, DataView } from "../../src/contract.ts";
import type { State } from "./state.ts";
import { fail, ok, type ApiReq, type Out } from "./util.ts";
import type { Viewers } from "./viewer.ts";

// Big files in the mock hub (contracts/data-moves.md §7, §8). A test says where each one is and what comes; nothing moves by
// itself. Without a word of a test a workspace has none.

type Views = Map<string, DataView>;
/** What the tests have said, by the state it is for; null is an older hub, which has no such routes. */
const said = new WeakMap<State, Views | null>();

export interface BigFilesSaid {
  spaceId?: string;
  lines?: DataLine[];
  more?: true;
  /** The servers that a computer has a way to. */
  ways?: string[];
  /** An older hub. */
  older?: true;
  /** The machines that know big files, by their id; all of them where it is not given. */
  capable?: string[];
}

/** `POST /__mock/big-files`: the whole view of one workspace from now on, and the pages that show it hear of it. */
export function setBigFiles(st: State, viewers: Viewers, body: BigFilesSaid): void {
  if (body.older) return void said.set(st, null);
  for (const d of st.devices) {
    const others = (d.capabilities ?? []).filter((c) => c !== "data");
    d.capabilities = !body.capable || body.capable.includes(d.deviceId) ? [...others, "data"] : others;
  }
  const spaceId = body.spaceId ?? st.spaces[0]!.spaceId;
  const lines = body.lines ?? [];
  const views: Views = said.get(st) ?? new Map();
  said.set(st, views.set(spaceId, { spaceId, lines, ...(body.more && { more: true }), ...(body.ways && { ways: body.ways }) }));
  // The entry of a file that is a big one now stays as it was, and is marked (data-moves.md §4.5).
  const big = new Set(lines.map((l) => l.path));
  for (const { entry } of st.ns.get(spaceId)?.files.values() ?? []) if (big.has(entry.path) && entry.kind === "file") entry.data = true;
  viewers.bigFilesChanged(spaceId);
}

/** Whether a file of the page would take the place of a big one, which the hub refuses. */
export const isBig = (st: State, spaceId: string, path: string): boolean => said.get(st)?.get(spaceId)?.lines.some((l) => l.path === path) ?? false;

export function bigFilesRoutes(st: State, r: ApiReq, viewers: Viewers): Out | null {
  const views = said.get(st);
  if (views === null) return null;
  if (r.method === "GET" && r.path === "/v1/data") {
    const spaceId = r.query.get("spaceId") ?? "";
    if (!st.ns.has(spaceId)) return fail(404, "not_found");
    return ok(views?.get(spaceId) ?? { spaceId, lines: [] });
  }
  if (r.method === "GET" && r.path === "/v1/data/only") {
    const id = r.query.get("deviceId");
    const files = [...(views ?? [])].flatMap(([spaceId, v]) => v.lines.filter((l) => l.on.length === 1 && l.on[0] === id).map((l): DataOnlyFile => ({ spaceId, path: l.path, size: l.size })));
    return ok({ files: files.sort((a, b) => b.size - a.size) });
  }
  if (r.method === "POST" && r.path === "/v1/data/forget") {
    const { spaceId, path } = r.body as DataForgetRequest;
    const view = views?.get(spaceId);
    const at = view?.lines.findIndex((l) => l.path === path) ?? -1;
    if (at < 0) return fail(404, "not_found");
    if (view!.lines[at]!.on.length > 0) return fail(409, "conflict");
    view!.lines.splice(at, 1);
    viewers.bigFilesChanged(spaceId);
    return { status: 204 };
  }
  if (r.method !== "POST" || r.path !== "/v1/data/bring") return null;
  const { spaceId, path, deviceId } = r.body as DataBringRequest;
  const line = views?.get(spaceId)?.lines.find((l) => l.path === path);
  const to = st.devices.find((d) => d.deviceId === deviceId);
  if (!line || !to) return fail(404, "not_found");
  if (!to.capabilities?.includes("data")) return fail(501, "not_supported");
  const from = st.devices.find((d) => line.on.includes(d.deviceId));
  const others = line.coming.filter((c) => c.to !== deviceId);
  if (!line.on.includes(deviceId)) {
    const c = { to: deviceId, left: line.size, ...(from && { device: from.deviceId }) };
    line.coming = [...others, from?.presence === "online" ? { ...c, state: "moving" } : { ...c, state: "waits", why: "asleep" }];
  }
  viewers.bigFilesChanged(spaceId);
  return ok(line);
}
