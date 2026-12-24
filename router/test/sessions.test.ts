// stream.md and modes.md through real sockets: upgrade errors, hello/welcome, auto ping, replacement, session
// registry, leases and fencing, events (idempotent insert, replay), the prompt queue and the web session request
// flow onto the machine with FakeMachineProvider, and DO eviction mid-operation.
import { evictDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { bootstrap, call, connect, device, fails, instanceId, key, ok, runOn, sleep, upgrade, viewer, webLogin, type Deployment, type Json, type Web } from "./helpers/client.ts";

let dep: Deployment;
let web: Web;
let spaceId: string;
const fake = new FakeMachineProvider("fly", "paid");
let k = 1000;
const nextKey = () => key(++k);

beforeAll(async () => {
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  spaceId = dep.space.spaceId;
});

afterAll(() => setProviderFactory(null));

async function event(eventKey: string, type: string, data: Json): Promise<Json> {
  return { eventKey, type, ts: Date.now(), contentHash: await sha256Hex(JSON.stringify(data)), data };
}

function registration(sessionId: string, extra: Json = {}): Json {
  const at = Date.now();
  return { sessionId, agent: "claude", spaceId, cwd: "", title: "Test session", kind: "tui", stateSync: "metadata", stateBytes: null, updatedAt: at, createdAt: at, attached: null, ...extra };
}

describe("socket protocol (stream.md §1–§3)", () => {
  it("answers upgrade errors before any socket exists", async () => {
    await fails(call("GET", "/v1/ws/device", { token: dep.laptop.token }), 426, "upgrade_required");
    // fails() reads each body. These responses come from the object itself, and an unread body keeps its request open
    // until garbage collection, so the eviction test below hung: evictDurableObject waits until the object is idle.
    await fails(upgrade("/v1/ws/device", {}), 401, "unauthorized");
    await fails(upgrade("/v1/ws/device", { token: dep.admin.token }), 403, "forbidden");
    await fails(upgrade("/v1/ws/view", { token: dep.laptop.token }), 403, "origin_mismatch");
    await fails(upgrade("/v1/ws/view", { cookie: web.cookie, origin: "https://evil.example" }), 403, "origin_mismatch");
    await fails(upgrade("/v1/ws/device", { token: dep.laptop.token }, "lunafold.v9"), 400, "unsupported_version");
  });

  it("closes 4403 when hello.role is not the device kind", async () => {
    const peer = await connect("/v1/ws/device", { token: dep.laptop.token });
    peer.send({ type: "hello", role: "machine", instanceId: instanceId() });
    expect((await peer.next("error")).code).toBe("forbidden");
    expect((await peer.waitClosed()).code).toBe(4403);
  });

  it("welcomes, answers pings without waking the object, and replaces an older connection with 4409", async () => {
    const first = await device(dep.laptop.token, "laptop");
    expect(first.welcome.protocol).toBe(1);
    expect(first.welcome.deploymentId).toBe(dep.deploymentId);
    expect(typeof first.welcome.serverTime).toBe("number");
    first.peer.ws.send('{"v":1,"type":"ping"}');
    expect(await first.peer.wait((m) => m.type === "pong")).toEqual({ v: 1, type: "pong" });
    const second = await device(dep.laptop.token, "laptop");
    expect((await first.peer.waitClosed()).code).toBe(4409);
    second.peer.close();
  });

  it("refuses frames before welcome, binary frames and other protocol versions", async () => {
    const a = await connect("/v1/ws/device", { token: dep.laptop.token });
    for (let i = 0; i < 3; i++) a.send({ type: "lease.renew", leases: [] });
    expect((await a.waitClosed()).code).toBe(4000);
    const b = await connect("/v1/ws/device", { token: dep.laptop.token });
    b.ws.send(new Uint8Array([1, 2, 3]));
    expect((await b.waitClosed()).code).toBe(4000);
    const c = await device(dep.laptop.token, "laptop");
    c.peer.ws.send(JSON.stringify({ v: 2, type: "lease.renew", id: "x1", ts: 1 }));
    expect((await c.peer.next("error")).code).toBe("unsupported_version");
    c.peer.close();
  });
});

describe("terminal sessions on the laptop (modes.md §5–§7)", () => {
  const sid = "6f1c2d3e-4b5a-4c6d-8e7f-90a1b2c3d4e5";

  it("registers, leases with an epoch and fences stale writers", async () => {
    const { peer } = await device(dep.laptop.token, "laptop");
    const reg = await peer.request({ type: "session.register", session: registration(sid) });
    expect(reg.type).toBe("ack");
    const granted = await peer.request({ type: "lease.request", sessionId: sid, kind: "tui", reason: "tui_started" });
    expect(granted.type).toBe("ack");
    const lease = granted.result.lease;
    expect(lease.epoch).toBe(1);
    expect(lease.holderDeviceId).toBe(dep.laptop.device.deviceId);

    const stale = await peer.request({ type: "session.events", sessionId: sid, epoch: 7, events: [await event("turn:t0", "turn.started", { turnId: "t0", promptId: null, source: "terminal", prompt: null })] });
    expect(stale.type).toBe("error");
    expect(stale.code).toBe("stale_epoch");

    const started = await event("turn:t1", "turn.started", { turnId: "t1", promptId: null, source: "terminal", prompt: null });
    const r1 = await peer.request({ type: "session.events", sessionId: sid, epoch: 1, events: [started] });
    expect(r1.type).toBe("ack");
    const r2 = await peer.request({ type: "session.events", sessionId: sid, epoch: 1, events: [started] });
    expect(r2.result.lastSeq).toBe(r1.result.lastSeq);
    const st = await peer.request({ type: "session.state", sessionId: sid, epoch: 1, state: "running" });
    expect(st.type).toBe("ack");

    const session = await ok(call("GET", `/v1/sessions/${sid}`, { cookie: web.cookie }));
    expect(session.session?.state ?? session.state).toBe("running");
    await ok(call("GET", `/v1/sessions/${sid}/event-keys`, { token: dep.laptop.token }));
    await fails(call("GET", `/v1/sessions/${sid}/event-keys`, { token: dep.machine.token }), 403, "forbidden");

    const ended = await event("turnend:t1", "turn.ended", { turnId: "t1", stopReason: "end_turn", error: null });
    await peer.request({ type: "session.events", sessionId: sid, epoch: 1, events: [ended] });
    await peer.request({ type: "session.state", sessionId: sid, epoch: 1, state: "idle" });
    peer.close();
  });

  it("replays events to a subscribed viewer and pages them over HTTP", async () => {
    const { peer } = await viewer(web.cookie, ["sessions"]);
    const snapshot = await peer.next("sessions.changed");
    expect(snapshot.sessions.map((s: Json) => s.sessionId)).toContain(sid);
    const ack = await peer.request({ type: "session.subscribe", sessionId: sid, sinceSeq: 0 });
    expect(ack.type).toBe("ack");
    const replay = await peer.wait((m) => m.type === "session.events" && m.replay !== null);
    // modes.md §5.2 step 3: the first grant differs from lastHolderDeviceId (none), so the router wrote handoff:1.
    expect(replay.events.map((e: Json) => e.eventKey)).toEqual(["handoff:1", "turn:t1", "turnend:t1"]);
    expect(replay.events.map((e: Json) => e.seq)).toEqual([1, 2, 3]);
    const page = await ok(call("GET", `/v1/sessions/${sid}/events?afterSeq=0&limit=1`, { cookie: web.cookie }));
    expect(page.events.length).toBe(1);
    expect(page.hasMoreAfter).toBe(true);
    peer.close();
  });

  it("queues a web prompt, delivers it to the lease holder, and drops it at turn.started", async () => {
    // modes.md §7: a tui holder takes prompts only through an attached wrapper with prompt_injection.
    const { peer } = await device(dep.laptop.token, "laptop", { capabilities: ["wrapper", "prompt_injection"] });
    await peer.request({ type: "session.register", session: registration(sid, { attached: { kind: "tui", wrapped: true } }) });
    const lease = (await peer.request({ type: "lease.request", sessionId: sid, kind: "tui", reason: "tui_started" })).result.lease;
    await peer.request({ type: "session.state", sessionId: sid, epoch: lease.epoch, state: "idle" });
    const queued = await ok(call("POST", `/v1/sessions/${sid}/prompt`, { cookie: web.cookie }, { idempotencyKey: nextKey(), content: [{ type: "text", text: "hello agent" }] }), 202);
    const promptId = queued.prompt.promptId;
    const delivery = await peer.next("session.prompt");
    expect(delivery.prompt.promptId).toBe(promptId);
    expect(delivery.epoch).toBe(lease.epoch);
    peer.send({ type: "ack", replyTo: delivery.id });
    const started = await event("turn:t2", "turn.started", { turnId: "t2", promptId, source: "viewer", prompt: [{ type: "text", text: "hello agent" }] });
    await peer.request({ type: "session.events", sessionId: sid, epoch: lease.epoch, events: [started] });
    const s = await ok(call("GET", `/v1/sessions/${sid}`, { cookie: web.cookie }));
    expect(JSON.stringify(s)).not.toContain(`"promptId":"${promptId}","state"`);
    await fails(call("POST", `/v1/sessions/${sid}/prompt`, { token: dep.laptop.token }, { idempotencyKey: nextKey(), content: [{ type: "text", text: "x" }] }), 403, "forbidden");
    await fails(call("POST", `/v1/sessions/${sid}/prompt`, { cookie: web.cookie }, { idempotencyKey: nextKey(), content: [] }), 422, "invalid_request");
    peer.close();
  });

  it("revokes the laptop's lease when the owner picks the machine, and refuses the laptop's terminal from then on", async () => {
    const { peer } = await device(dep.laptop.token, "laptop");
    await peer.request({ type: "session.register", session: registration(sid) });
    const { epoch } = (await peer.request({ type: "lease.request", sessionId: sid, kind: "tui", reason: "tui_started" })).result.lease;
    await ok(runOn(web, sid, dep.machine.device.deviceId, "now"), 202);
    const revoke = await peer.wait((m) => m.type === "lease.revoke" || m.type === "lease.lost", "revoke");
    expect(revoke).toMatchObject({ type: "lease.revoke", sessionId: sid, epoch, reason: "owner", when: "now" });
    peer.send({ type: "ack", replyTo: revoke.id });
    const release = { type: "lease.release", sessionId: sid, epoch, continuation: { needed: false, reason: "owner", turnState: "idle" }, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } };
    expect((await peer.request(release)).type).toBe("ack");
    const refused = await peer.request({ type: "lease.request", sessionId: sid, kind: "tui", reason: "tui_prompt" });
    expect(refused).toMatchObject({ code: "lease_held", details: { holderDeviceId: dep.machine.device.deviceId, holderKind: "machine" } });
    peer.close();
  });
});

describe("web sessions onto the machine (modes.md §8, machine.md §2)", () => {
  it("starts the machine through the provider, creates the session there and re-keys the request", async () => {
    // An older page names no device: the stored mode says where the session starts (modes.md §1).
    await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "cloud" }));
    const created = await ok(
      call("POST", "/v1/sessions", { cookie: web.cookie }, { idempotencyKey: nextKey(), agent: "claude", spaceId, cwd: "", prompt: [{ type: "text", text: "build it" }] }),
      202,
    );
    const requestId = created.requestId;
    expect(requestId).toMatch(/^req_/);
    for (let i = 0; i < 50 && !fake.calls.includes("start"); i++) await sleep(10);
    expect(fake.calls).toContain("start");
    const m = await ok(call("GET", "/v1/machine", { cookie: web.cookie }));
    expect(["starting", "ready"]).toContain(m.state);

    const { peer } = await device(dep.machine.token, "machine");
    const create = await peer.next("session.create");
    expect(create.requestId).toBe(requestId);
    expect(create.prompt.content ?? create.prompt).toBeTruthy();
    // D-341: the request named no mode, so the router names the one that asks.
    expect(create.agentModeId).toBe("default");
    peer.send({ type: "ack", replyTo: create.id });
    const sid = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d";
    const reg = await peer.request({ type: "session.register", session: registration(sid, { kind: "acp", stateSync: "full", requestId }) });
    expect(reg.type).toBe("ack");
    const req = await ok(call("GET", `/v1/session-requests/${requestId}`, { cookie: web.cookie }));
    expect(req.state).toBe("created");
    expect(req.sessionId).toBe(sid);
    expect((await ok(call("GET", `/v1/sessions/${sid}`, { cookie: web.cookie }))).agentModeId).toBe("default");

    // A running turn makes a plain stop refuse (files-api.md §13).
    await peer.request({ type: "session.state", sessionId: sid, epoch: create.lease.epoch, state: "running" });
    const busy = await fails(call("POST", "/v1/machine/stop", { cookie: web.cookie }, {}), 409, "machine_busy");
    expect(busy.details.sessions).toEqual([sid]);
    await fails(call("POST", "/v1/machine/start", { token: dep.laptop.token }, {}), 403, "forbidden");
    peer.close();
  });

  it("survives eviction mid-operation: state reloads from SQLite and the outbox is resent", async () => {
    const created = await ok(
      call("POST", "/v1/sessions", { cookie: web.cookie }, { idempotencyKey: nextKey(), agent: "claude", spaceId, cwd: "", prompt: [{ type: "text", text: "second" }] }),
      202,
    );
    const first = await device(dep.machine.token, "machine");
    const create = await first.peer.next("session.create");
    expect(create.requestId).toBe(created.requestId);
    // No ack: the grant is in flight when the object goes away.
    await evictDurableObject(env.CONTROL.getByName("control"), { webSockets: "close" });
    const again = await device(dep.machine.token, "machine");
    const resent = await again.peer.next("session.create");
    expect(resent.requestId).toBe(created.requestId);
    const listed = await ok(call("GET", `/v1/session-requests/${created.requestId}`, { cookie: web.cookie }));
    expect(["pending", "starting"]).toContain(listed.state);
    again.peer.close();
  });

  it("refuses a new session in a mode in which a model or nothing answers (D-342)", async () => {
    for (const agentModeId of ["auto", "bypassPermissions", "dontAsk"]) {
      const body = { idempotencyKey: nextKey(), agent: "claude", spaceId, cwd: "", prompt: null, agentModeId };
      const err = await fails(call("POST", "/v1/sessions", { cookie: web.cookie }, body), 422, "invalid_request");
      expect(err.details).toMatchObject({ field: "agentModeId", reason: "not_allowed" });
    }
  });
});
