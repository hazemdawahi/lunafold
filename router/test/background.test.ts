// Without sessions of our own (config.md §3, D-1082 to D-1086): what the hub refuses, what stays, and that the conversations
// of the terminals go on between two computers. Every test here runs with the switch off, but where it says so.
import { evictDurableObject, runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import refusal from "../../contracts/examples/common/ErrorResponse.sessions-off.json";
import { contentIdOf, crc32, crc32Hex, sha256Hex } from "../../contracts/ts/src/files-service.ts";
import { DEFAULTS, MESSAGE_TYPES } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import { MESSAGES, ORDERS, refuseWhileOff, ROUTES } from "../src/control/background.ts";
import { route, type Route } from "../src/control/http.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, device, fails, key, ok, received, stepUp, storeConversation, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { inApp } from "./helpers/push.ts";

const vars = env as { LUNAFOLD_SESSIONS?: string | undefined };
const given = vars.LUNAFOLD_SESSIONS;
const clock = { t: Date.now() };
const cloud = new FakeMachineProvider("fly", "paid");
const TITLE = "The plan that nobody else reads";
const NO = refusal.error;
let dep: Deployment;
let web: Web;
let who: Record<"page" | "laptop" | "machine" | "admin", Who>;
let pc = { id: "", token: "" };
const peers: Peer[] = [];
let n = 0;

const stub = () => env.CONTROL.getByName("control");
const sid = () => `ba000000-0000-4000-8000-${String(++n).padStart(12, "0")}`;
/** The hub starts again, with the switch on or off. */
async function start(word: "on" | undefined): Promise<void> {
  vars.LUNAFOLD_SESSIONS = word;
  await evictDurableObject(stub());
}
async function open(token: string, role: "laptop" | "machine", extra: Json = {}): Promise<{ peer: Peer; welcome: Json }> {
  const d = await device(token, role, { agents: [], ...extra });
  peers.push(d.peer);
  return d;
}
const mac = () => open(dep.laptop.token, "laptop");
const server = () => open(dep.machine.token, "machine");
const acked = async (p: Peer, msg: Json): Promise<Json> => {
  const answer = await p.request(msg);
  expect(answer).toMatchObject({ type: "ack" });
  return answer.result;
};
/** A computer lists a conversation of its terminal. */
const register = (p: Peer, sessionId: string, more: Json = {}) =>
  acked(p, {
    type: "session.register",
    session: { sessionId, agent: "claude", spaceId: dep.space.spaceId, cwd: "shop", title: TITLE, kind: "tui", stateSync: "metadata", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null, ...more },
  });
const lease = async (p: Peer, sessionId: string): Promise<number> => (await acked(p, { type: "lease.request", sessionId, kind: "tui", reason: "tui_prompt" })).lease.epoch;
const says = (p: Peer, sessionId: string, epoch: number, state: string, more: Json = {}) => acked(p, { type: "session.state", sessionId, epoch, state, turnId: null, snapshot: null, ...more });
const release = (p: Peer, sessionId: string, epoch: number, how: Json = {}, transcript: Json | null = null) =>
  acked(p, {
    type: "lease.release", sessionId, epoch,
    continuation: { needed: false, reason: "none", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null, ...how },
    resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript },
  });
async function put(by: Who, path: string, text: string): Promise<Json> {
  const bytes = new TextEncoder().encode(text);
  const chunks = [{ sha256: await sha256Hex(bytes), size: bytes.byteLength }];
  await (await call("PUT", `/v1/blobs/${chunks[0]!.sha256}`, by, bytes, { "Content-Type": "application/octet-stream" })).text();
  return { op: "put", path, base: { absent: true }, kind: "file", mtimeMs: 1, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
}
const commit = (by: Who, ns: string, changes: Json[], idempotencyKey = key(++n)) => call("POST", `/v1/ns/${ns}/commit`, by, { idempotencyKey, changes, options: { autoParents: true } });
const projects = async (): Promise<string[]> => (await ok(call("GET", `/v1/projects?spaceId=${dep.space.spaceId}`, who.page))).projects.map((p: Json) => p.root);
/** Every row of the hub, but the count of the day's rows. */
const rows = (): Promise<Json> =>
  inApp((app) => {
    const tables = app.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE '\\_%' ESCAPE '\\'").map((t) => t.name);
    return Object.fromEntries(tables.map((t) => [t, app.db.all(`SELECT * FROM ${t}`).filter((r) => t !== "meta" || !["rows_written", "requests"].includes(String((r as Json).k)))]));
  });
const table = (name: string): Promise<Json[]> => inApp((app) => app.db.all(`SELECT * FROM ${name}`));

beforeAll(async () => {
  vars.LUNAFOLD_SESSIONS = undefined;
  setClock(() => clock.t);
  cloud.now = () => clock.t;
  setProviderFactory(() => cloud);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  await stepUp(web);
  who = { page: web, laptop: { token: dep.laptop.token }, machine: { token: dep.machine.token }, admin: { token: dep.admin.token } };
  const second = await ok(call("POST", "/v1/devices", who.admin, { kind: "laptop", name: "PC" }), 201);
  pc = { id: second.device.deviceId, token: second.token };
});
beforeEach(async () => {
  for (const p of peers.splice(0)) p.close();
  if (vars.LUNAFOLD_SESSIONS !== undefined) await start(undefined);
  clock.t += DEFAULTS.leaseTtlMs * 2; // what a test before held is over
  await stepUp(web);
});
afterAll(() => {
  for (const p of peers) p.close();
  vars.LUNAFOLD_SESSIONS = given;
  setClock(null);
  setProviderFactory(null);
});

describe("the lists", () => {
  const routes = () => inApp((app) => (app as unknown as { routes: Route[] }).routes.map((r) => ({ name: `${r.method} /${r.pattern.join("/")}`, allow: r.allow })));

  it("have every route of the hub exactly once, and none that it does not have", async () => {
    const listed = Object.values(ROUTES).flat();
    expect([...listed].sort()).toEqual((await routes()).map((r) => r.name).sort());
  });

  it("have every message exactly once", () => {
    expect(Object.values(MESSAGES).flat().sort()).toEqual([...new Set(Object.values(MESSAGE_TYPES))].sort());
  });

  it("refuse a route that stands in none", () => {
    const by = { kind: "device", id: "dev_x", name: "x", deviceKind: "laptop" } as const;
    expect(() => refuseWhileOff(route("POST", "/v1/sessions/{id}/new", ["laptop"], () => ({ status: 200 })), by)).toThrow(NO.message);
  });

  it("answer each refused route with the one refusal, whoever may use it, and with 401 without a credential", async () => {
    const laptopsOnly = new Set(ROUTES.laptop);
    for (const { name, allow } of await routes()) {
      if (!ROUTES.refused.includes(name) && !laptopsOnly.has(name)) continue;
      const [method, pattern] = name.split(" ") as [string, string];
      const path = pattern.replace(/\{(\w+)\}/g, (_, word: string) => (word === "kind" ? "claude" : sid()));
      const body = method === "GET" ? undefined : { idempotencyKey: key(1), mode: "laptop" };
      await fails(call(method, path, {}, body), 401, "unauthorized");
      for (const [kind, by] of Object.entries(who)) {
        const may = (allow as string[]).includes(kind === "page" ? "web" : kind);
        if (kind === "laptop" && laptopsOnly.has(name)) continue;
        const error = await fails(call(method, path, by, body), 403, "forbidden");
        if (may) expect(error, `${name} for ${kind}`).toEqual(NO);
        else expect(error.details, `${name} for ${kind}`).toHaveProperty("required");
      }
    }
  });

  it("do not change what a wrong method gets", async () => {
    await fails(call("GET", `/v1/sessions/${sid()}/prompt`, who.page), 405, "method_not_allowed");
    expect((await call("HEAD", "/v1/sessions", who.page)).status).toBe(403);
  });

  it("refuse the owner's yes to a mode, and nothing else of a sign-in", async () => {
    const ask = (by: Who) => call("POST", "/v1/auth/login/options", by, { stepUp: true, ownerYes: true });
    expect(await fails(ask(who.page), 403, "forbidden")).toEqual(NO);
    await fails(ask({}), 401, "unauthorized");
    await stepUp(web);
    expect((await call("DELETE", "/v1/owner-yes", who.page)).status).toBeLessThan(300);
  });
});

describe("messages", () => {
  it("of a session are refused for a server, many at once too, and write nothing", async () => {
    const { peer } = await server();
    const { peer: laptop } = await mac();
    const id = sid();
    await register(laptop, id);
    const before = await rows();
    const types = [...MESSAGES.laptop, "session.events", "session.create_failed", "session.trust_needed"];
    const ids = Array.from({ length: 20 }, () => types.map((type) => peer.send({ type, sessionId: id, epoch: 1, kind: "tui", reason: "tui_prompt", state: "running", leases: [], events: [] }))).flat();
    for (const one of ids) expect(await peer.reply(one)).toMatchObject({ type: "error", ...NO });
    peer.ws.send(JSON.stringify({ v: 1, ts: 1, type: "session.ephemeral", sessionId: id, epoch: 1, events: [] }));
    expect(await received(peer, "error")).toEqual([]);
    expect(await rows()).toEqual(before);
  });

  it("of a computer are taken for its terminals alone", async () => {
    const { peer } = await mac();
    const id = sid();
    await register(peer, id, { kind: "acp" }); // written by another program than the terminal's `claude`
    for (const type of ["session.events", "session.create_failed", "session.trust_needed"]) expect(await peer.request({ type, sessionId: id, epoch: 1, events: [] })).toMatchObject({ type: "error", ...NO });
    expect(await peer.request({ type: "lease.request", sessionId: id, kind: "acp", reason: "local_new" })).toMatchObject({ type: "error", ...NO });
    peer.ws.send(JSON.stringify({ v: 1, ts: 1, type: "session.ephemeral", sessionId: id, epoch: 1, events: [] }));
    expect(await received(peer, "error")).toEqual([]);
    const epoch = await lease(peer, id);
    await release(peer, id, epoch);
  });

  it("give a page its projects, one empty list of sessions, and never a title", async () => {
    const { peer } = await mac();
    const first = sid();
    await register(peer, first);
    const { peer: page } = await viewer(web.cookie, ["sessions", "status"]);
    peers.push(page);
    expect(await page.request({ type: "session.subscribe", sessionId: first, sinceSeq: 0 })).toMatchObject({ type: "error", ...NO });
    // Not even to one that the hub took for a follower of the session.
    await inApp((app) => app.hub.viewerSockets().forEach((ws) => app.hub.setInfo(ws, { ...app.hub.info(ws)!, sessions: [first] })));
    const second = sid();
    for (const id of [first, second]) {
      if (id === second) await register(peer, id);
      const epoch = await lease(peer, id);
      await says(peer, id, epoch, "running");
      await says(peer, id, epoch, "idle", { snapshot: { title: `${TITLE} again` } });
      await release(peer, id, epoch);
    }
    expect((await call("DELETE", `/v1/sessions/${second}?purge=1`, who.page)).status).toBe(204);
    await page.request({ type: "test.probe" });
    expect(page.messages.filter((m) => m.type === "sessions.changed")).toEqual([expect.objectContaining({ sessions: [], removed: [], snapshot: { done: true } })]);
    expect(page.messages.map((m) => m.type)).toContain("projects.changed");
    expect(page.messages.filter((m) => m.type.startsWith("session."))).toEqual([]);
    expect(JSON.stringify(page.messages)).not.toContain(TITLE);
    await fails(call("GET", `/v1/sessions/${second}`, who.laptop), 404, "session_not_found");
    expect((await ok(call("GET", `/v1/sessions/${first}`, who.laptop))).title).toBe(`${TITLE} again`);
  });
});

describe("orders for a session", () => {
  it("are neither stored nor sent, and one that waits in the outbox stays there", async () => {
    const { peer } = await mac();
    const id = dep.laptop.device.deviceId;
    for (const type of ORDERS) expect(await inApp((app) => app.hub.push(id, { type, sessionId: sid() }))).toMatch(/^r/);
    expect(await table("outbox")).toEqual([]);
    await peer.request({ type: "test.probe" });
    expect(peer.messages.filter((m) => ORDERS.has(m.type))).toEqual([]);
    peer.close();

    const waiting = [...ORDERS, "lease.revoke", "session.upload_request", "device.drain"].map((type) => ({ type, id: `r${type.replaceAll(".", "-")}`, sessionId: sid() }));
    await inApp((app) => {
      for (const m of waiting) app.db.run("INSERT INTO outbox (device, id, at, msg) VALUES (?, ?, ?, ?)", id, m.id, clock.t, JSON.stringify(m));
    });
    const { peer: again } = await mac();
    await again.request({ type: "test.probe" });
    const got = again.messages.map((m) => m.type).filter((t) => waiting.some((m) => m.type === t));
    expect(got.sort()).toEqual(["device.drain", "lease.revoke", "session.upload_request"]);
    expect(await table("outbox")).toHaveLength(waiting.length);
    await inApp((app) => app.hub.clearOutbox(id));
  });

  it("come from nothing that waits in a hub that had the switch on, whose start writes no row", async () => {
    await start("on");
    const { peer: laptop } = await mac();
    const id = sid();
    await register(laptop, id);
    await storeConversation(laptop, id);
    laptop.close();
    const old = { content: [{ type: "text", text: "go on" }], idempotencyKey: key(++n) };
    await ok(call("POST", `/v1/sessions/${id}/prompt`, who.page, old), 202);
    await inApp((app) => app.run(() => app.sessions.touch(Object.assign(app.sessions.require(id), { staysInCloud: true }), clock.t)));
    const change = await put(who.machine, "sessions/x/transcript.jsonl", "{}\n");
    const asked = key(++n);
    await (await commit(who.machine, "agt_claude", [change], asked)).text();
    for (const p of peers.splice(0)) p.close();
    await inApp((app) => app.afterEntry(clock.t));
    const before = await rows();

    await start(undefined);
    expect(await rows()).toEqual(before);
    const calls = cloud.calls.length;
    // The same requests again, with the keys that the hub knows.
    expect(await fails(call("POST", `/v1/sessions/${id}/prompt`, who.page, old), 403, "forbidden")).toEqual(NO);
    expect(await fails(commit(who.machine, "agt_claude", [change], asked), 403, "forbidden")).toEqual(NO);
    const { peer: box } = await server();
    const { peer: back } = await mac();
    await runDurableObjectAlarm(stub());
    for (const p of [box, back]) {
      await p.request({ type: "test.probe" });
      expect(p.messages.filter((m) => ORDERS.has(m.type) || m.type === "session.upload_request")).toEqual([]);
    }
    expect(cloud.calls.slice(calls)).not.toContain("start");
    expect(await inApp((app) => [app.sessions.require(id).queue.length, app.sessions.machineWanted(clock.t)])).toEqual([1, false]);
    await ok(call("DELETE", `/v1/sessions/${id}?purge=1`, who.page), 204);
  });
});

describe("a server", () => {
  it("reaches no namespace of an agent, by any route, and a computer does", async () => {
    const { peer } = await mac();
    await storeConversation(peer, sid());
    for (const name of ROUTES.stays.filter((r) => r.includes("/v1/ns/{ns}/"))) {
      const [method, pattern] = name.split(" ") as [string, string];
      for (const ns of ["agt_claude", "agt_codex"]) {
        const path = pattern.replace("{ns}", ns).replace("{lockId}", "lck_x");
        const res = await call(method, `${path}?path=sessions&since=0`, who.machine, method === "GET" ? undefined : { idempotencyKey: key(++n), changes: [] });
        const { error } = (await res.json()) as Json;
        if (name.endsWith("/purge") || name.endsWith("/zip") || name.includes("/keep/")) expect(res.status, name).toBe(403);
        else expect(error, name).toEqual(NO);
      }
    }
    expect((await ok(call("GET", "/v1/ns/agt_claude/changes?since=0", who.laptop))).changes.length).toBeGreaterThan(0);
    await ok(call("GET", `/v1/ns/${dep.space.spaceId}/changes?since=0`, who.machine));
  });

  it("hears of none either: no position, no hint, no lock, no held delete", async () => {
    const { peer: laptop, welcome } = await mac();
    await storeConversation(laptop, sid());
    const box = await server();
    const space = dep.space.spaceId;
    expect(Object.keys(box.welcome.heads)).toEqual([space]);
    expect(Object.keys(welcome.heads)).toContain("agt_claude");
    const { peer: other } = await open(pc.token, "laptop");

    await storeConversation(laptop, sid());
    await ok(commit(who.laptop, space, [await put(who.laptop, "notes/a.txt", "a")]));
    for (const ns of ["agt_claude", space]) await ok(call("POST", `/v1/ns/${ns}/locks`, who.laptop, { path: "x.txt", reason: "user", timeoutS: 60 }), 201);
    const report = { namespace: "agt_claude", appliedSeq: 0, pendingUploads: 0, pendingDownloads: 0, state: "idle" };
    box.peer.ws.send(JSON.stringify({ v: 1, ts: 1, type: "device.status", status: { sync: { state: "idle", namespaces: [report], guards: [] }, agents: [], diskFreeBytes: null, uptimeS: 1, warnings: [] } }));
    const hears = async (p: Peer) => {
      await p.request({ type: "test.probe" });
      const about = p.messages.filter((m) => m.type === "sync.head" || m.type === "lock.changed");
      return [...new Set(about.map((m) => `${m.type} ${m.namespace}`))].sort();
    };
    expect(await hears(box.peer)).toEqual([`lock.changed ${space}`, `sync.head ${space}`]);
    expect(await hears(other)).toEqual(["lock.changed agt_claude", `lock.changed ${space}`, "sync.head agt_claude", `sync.head ${space}`]);

    // A delete that waits for the owner names files.
    const guard = { confirmationId: "gcf_x", namespace: "agt_claude", principal: { kind: "device", id: pc.id, name: "PC" }, reason: "mass_delete", deleteCount: 60, trackedCount: 60, threshold: 50, samplePaths: ["projects/shop/memory/plan.md"], state: "pending", createdAt: clock.t, expiresAt: clock.t + 60_000, resolvedSeq: null };
    await inApp((app) => app.db.run("INSERT INTO guard (id, ns, state, req_hash, data) VALUES ('gcf_x', 'agt_claude', 'pending', '', ?)", JSON.stringify({ guard })));
    const guards = async (by: Who) => [(await ok(call("GET", "/v1/guards", by))).guards.length, (await ok(call("GET", "/v1/status", by))).guards.length];
    expect(await guards(who.machine)).toEqual([0, 0]);
    expect(await guards(who.laptop)).toEqual([1, 1]);
    expect(await guards(who.page)).toEqual([1, 1]);
    await inApp((app) => app.db.run("DELETE FROM guard"));
  });
});

describe("a conversation in a terminal", () => {
  it("goes on on the other computer, also when the hub starts again in the middle of a reply", async () => {
    const { peer: a } = await mac();
    const id = sid();
    await register(a, id);
    const epoch = await lease(a, id);
    await says(a, id, epoch, "running");
    const { peer: b } = await open(pc.token, "laptop");
    expect(await b.request({ type: "lease.request", sessionId: id, kind: "tui", reason: "tui_prompt" })).toMatchObject({ code: "lease_held", details: { holderDeviceId: dep.laptop.device.deviceId } });

    await start(undefined);
    expect((await acked(a, { type: "lease.renew", leases: [{ sessionId: id, epoch }] })).leases).toMatchObject([{ epoch, ok: true }]);
    expect(await ok(call("GET", `/v1/sessions/${id}`, who.laptop))).toMatchObject({ state: "running", lease: { epoch } });
    await storeConversation(a, id, '{"said":"on the Mac"}\n');
    await says(a, id, epoch, "idle");
    await register(a, id, { stateSync: "full" });
    await release(a, id, epoch);

    const path = `sessions/${id}/transcript.jsonl`;
    const { sync } = await ok(call("GET", "/v1/status", { token: pc.token }));
    expect(sync.namespaces.map((x: Json) => x.namespace)).toContain("agt_claude");
    expect(await (await call("GET", `/v1/ns/agt_claude/file?path=${path}`, { token: pc.token })).text()).toBe('{"said":"on the Mac"}\n');
    const { version } = await ok(call("GET", `/v1/ns/agt_claude/entry?path=${path}`, { token: pc.token }));
    await register(b, id);
    const next = await lease(b, id);
    expect(next).toBeGreaterThan(epoch);
    await says(b, id, next, "running");
    await storeConversation(b, id, '{"said":"on the Mac"}\n{"said":"on the PC"}\n', version);
    await says(b, id, next, "idle");
    await release(b, id, next);
    expect(await (await call("GET", `/v1/ns/agt_claude/file?path=${path}`, who.laptop)).text()).toContain("on the PC");
    expect(await table("outbox")).toEqual([]);
  });

  it("is not held back by another agent that once went on with it", async () => {
    const { peer } = await mac();
    const id = sid();
    await register(peer, id);
    await inApp((app) => app.run(() => app.sessions.touch(Object.assign(app.sessions.require(id), { continuedBy: sid() }), clock.t)));
    await release(peer, id, await lease(peer, id));
  });

  it("that is cut leaves nothing to go on with and rings nobody; only the end of a job and a new device ring", async () => {
    const { peer } = await mac();
    const asks = sid();
    const cut = sid();
    for (const id of [asks, cut]) await register(peer, id, { attached: { kind: "tui", wrapped: false, pid: 1 } });
    const rings = async () => (await table("push_ring")).map((r) => JSON.parse(r.data).kind).sort();
    await says(peer, asks, await lease(peer, asks), "awaiting_permission", { terminalAsk: "question" });
    expect(await rings()).toEqual([]);
    const epoch = await lease(peer, cut);
    await says(peer, cut, epoch, "running");
    await acked(peer, { type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
    await release(peer, cut, epoch, { needed: true, reason: "sleep", turnState: "mid_turn", turnId: "t1", cutAt: clock.t, fromDeviceId: dep.laptop.device.deviceId });
    expect(await rings()).toEqual([]);
    clock.t += DEFAULTS.leaseTtlMs * 2; // the other one's lease runs out
    await runDurableObjectAlarm(stub());
    for (const id of [asks, cut]) expect(await inApp((app) => { const s = app.sessions.require(id); return [s.lease, s.pendingContinuation, s.queue]; })).toEqual([null, null, []]);
    expect(await rings()).toEqual([]);

    await inApp((app) => app.run(() => {
      app.notify.jobEnded({ jobId: "j", sessionId: null, spaceId: dep.space.spaceId, cwd: "shop", deviceId: pc.id, ranMs: 60_000, failed: false }, clock.t);
      app.notify.deviceAsks("add_x", "box", "server", "/#/machines", clock.t + 60_000, clock.t);
    }));
    expect(await rings()).toEqual(["device", "job_ended"]);
    await inApp((app) => { for (const k of ["job:j", "add_x"]) app.notify.close(k); });
  });
});

it("does not list a project whose folder is gone, which only its sessions would keep", async () => {
  const { peer } = await mac();
  const space = dep.space.spaceId;
  await ok(commit(who.laptop, space, [await put(who.laptop, "old/.git/HEAD", "ref: refs/heads/main\n")]));
  await register(peer, sid(), { cwd: "old" });
  expect(await projects()).toContain("old");
  await ok(commit(who.laptop, space, [{ op: "delete", path: "old", base: { any: true }, recursive: true }]));
  expect(await projects()).not.toContain("old");
  await start("on");
  expect(await projects()).toContain("old");
});
