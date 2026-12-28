import { randomBytes } from "node:crypto";
import { D, type Device, type ServerAdd } from "../../src/contract.ts";
import { requireStepUp } from "./auth.ts";
import { later } from "./clock.ts";
import { ownServers } from "./power.ts";
import type { State, WebSessionRec } from "./state.ts";
import { currentStatus } from "./status.ts";
import { fail, noContent, ok, ulid, type ApiReq, type Out } from "./util.ts";
import type { Viewers } from "./viewer.ts";

// New servers of the mock router (auth.md §3.1, files-api.md §12): the routes the page calls, and `newServer`, with which
// a test plays the server and the computer that adds it (POST /__mock/server).

const HOUR_MS = 3_600_000;
/** A server that was let in asks for its token this soon, and is among the devices then. */
const ASKS_AGAIN_MS = 400;

const addsOf = (st: State): ServerAdd[] => (st.status.adds ??= []);
const tell = (st: State, viewers: Viewers) => viewers.statusChanged(currentStatus(st));
const drop = (st: State, a: ServerAdd) => void (st.status.adds = addsOf(st).filter((x) => x !== a));

/** A hub takes so many servers of the owner's own, one after the other or at once. */
const full = (st: State) => ownServers(st).length >= D.machinesMax;
const connects = (st: State) => void (st.status.connects = full(st) ? ["computer"] : ["computer", "server", "line"]);

/** The token of a new server: it is a device from now on, and `status.machine` stays the one that came first. */
function comesIn(st: State, a: ServerAdd): void {
  const like = st.devices[0]!;
  const device = { ...like, deviceId: `dev_${ulid(1)}`, kind: "machine", name: a.name!, primary: false, lastSeenAt: null, presence: "offline", hardware: undefined, agents: [], addedVia: a.via, ...(a.by ? { addedBy: a.by } : {}) } as Device;
  st.devices.push(device);
  a.deviceId = device.deviceId;
  const is = { provider: "own", state: "offline", deviceId: device.deviceId, alwaysOn: true, startedAt: null } as const;
  if (ownServers(st).length === 0) Object.assign(st.status.machine, is);
  else (st.moreServers ??= []).push({ ...is, size: null, region: null, image: null, claudeCodeVersion: null, lastError: null, retry: null });
  connects(st);
}

export function addsRoutes(st: State, r: ApiReq, ws: WebSessionRec | null, viewers: Viewers): Out | null {
  const body = (r.body ?? {}) as Record<string, unknown>;
  if (r.method === "POST" && r.path === "/v1/enrollment-codes") {
    if (body.for !== "new" || body.via !== "line") fail(403, "forbidden");
    requireStepUp(ws);
    if (full(st)) fail(409, "invalid_state", { state: "too_many", limit: D.machinesMax });
    if (!st.status.connects?.includes("line")) fail(409, "invalid_state", { state: "no_line" });
    const now = Date.now();
    const code = `lfe_${randomBytes(32).toString("base64url")}`;
    const add: ServerAdd = { addId: `add_${ulid(1)}`, via: "line", state: "waiting", name: null, createdAt: now, expiresAt: now + HOUR_MS };
    st.status.adds = [add, ...addsOf(st).filter((a) => a.via !== "line")];
    tell(st, viewers);
    return ok({ code, expiresAt: add.expiresAt, addId: add.addId, command: `LUNAFOLD_ENROLL_CODE=${code} sh -c 'echo a line of the tests; echo it is long, as the real one is'` }, 201);
  }
  const match = /^\/v1\/adds\/([^/]+)(\/answer)?$/.exec(r.path);
  if (!match) return null;
  const a = addsOf(st).find((x) => x.addId === decodeURIComponent(match[1]!));
  if (match[2] && r.method === "POST") {
    if (body.yes === true) requireStepUp(ws);
    if (!a) return fail(404, "not_found");
    if (a.state !== "asks") fail(409, a.state === "waiting" ? "already_resolved" : "invalid_state", { state: a.state });
    delete a.word;
    if (body.yes === true) {
      a.state = "waiting";
      later(ASKS_AGAIN_MS, () => {
        comesIn(st, a);
        tell(st, viewers);
      });
    } else drop(st, a);
    tell(st, viewers);
    return noContent();
  }
  if (!match[2] && r.method === "DELETE") {
    if (!a) return fail(404, "not_found");
    drop(st, a);
    tell(st, viewers);
    return noContent();
  }
  return null;
}

/**
 * What happens away from the page. `none`: a hub without a server, that says of itself `connects`. `asks`: a server uses the
 * newest line, and shows `word`. `ssh`: a computer adds `name` at `address`. `in`: that one has its token. `stopped`: the
 * newest add stopped. `ended`: the newest add is over and gone. `hello`: the server is there. With a `name`, the last four
 * are about the add of that name.
 */
export function newServer(st: State, viewers: Viewers, body: Record<string, unknown>): unknown {
  const now = Date.now();
  const newest = addsOf(st)[0];
  const meant = addsOf(st).find((a) => a.name === body.name) ?? newest;
  switch (body.does) {
    case "none":
      st.devices = st.devices.filter((d) => d.kind !== "machine");
      Object.assign(st.status.machine, { provider: "none", state: "not_configured", deviceId: null, size: null, startedAt: null });
      delete st.moreServers;
      st.status.connects = (body.connects as string[] | undefined) ?? ["computer", "server", "line"];
      st.status.adds = [];
      break;
    case "asks": {
      // Without a line of the page's own: somebody made one on another device.
      const line: ServerAdd = newest ?? { addId: `add_${ulid(1)}`, via: "line", state: "waiting", name: null, createdAt: now, expiresAt: now + HOUR_MS };
      Object.assign(line, { state: "asks", name: String(body.name ?? "fsn1"), word: String(body.word ?? "K7QM") });
      if (!newest) st.status.adds = [line];
      break;
    }
    case "ssh":
      addsOf(st).unshift({ addId: `add_${ulid(1)}`, via: "ssh", state: "waiting", name: String(body.name ?? "fsn1"), address: String(body.address ?? "root@203.0.113.7"), by: st.devices.find((d) => d.kind === "laptop")!.deviceId, createdAt: now, expiresAt: now + HOUR_MS });
      break;
    case "in":
      comesIn(st, meant!);
      break;
    case "stopped":
      meant!.state = "stopped";
      delete meant!.word;
      break;
    case "ended":
      drop(st, meant!);
      break;
    case "hello": {
      const server = st.devices.find((d) => d.deviceId === meant!.deviceId)!;
      Object.assign(server, { lastSeenAt: now, presence: "online" });
      Object.assign(ownServers(st).find((m) => m.deviceId === server.deviceId)!, { state: "ready", startedAt: now });
      drop(st, meant!);
      break;
    }
    default:
      fail(422, "invalid_request", { field: "does" });
  }
  tell(st, viewers);
  return st.status.adds;
}
