// Verification edge cases of modes.md §2, §5–§7, files-api.md §10 and stream.md §6, §8–§10 (B1-verify), under a fake
// clock: permission and elicitation answers (option and schema checks, stepUpApproveMaxAgeMs, first answer wins,
// input_closed), the prompt queue (queue_full, delete rules, redelivery after promptDeliveryAckTimeoutMs), cancel /
// bring-back / retry answers, presence transitions, WS replay limits and reset, and sessionEventsMaxBytes purging.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, key, ok, sleep, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

// One hour ahead of real time: alarms the router schedules never fire on their own during the run.
const clock = { t: Date.now() + 3_600_000 };
let dep: Deployment;
let web: Web;
let k = 20_000;
const nextKey = () => key(++k);
const stub = () => env.CONTROL.getByName("control");

async function withApp<T>(fn: (app: App) => T | Promise<T>): Promise<T> {
  return runInDurableObject(stub(), async (instance: Control) => fn((instance as unknown as { app: App }).app));
}

async function ev(eventKey: string, type: string, data: Json): Promise<Json> {
  return { eventKey, type, ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data };
}

/** A laptop socket holding a fresh terminal lease of `sid`; with `wrapper`, attached through a prompt-injecting wrapper (modes.md §7). */
async function holder(sid: string, wrapper = false): Promise<{ peer: Peer; epoch: number }> {
  const { peer } = await device(dep.laptop.token, "laptop", wrapper ? { capabilities: ["wrapper", "prompt_injection"] } : {});
  const attached = wrapper ? { kind: "tui", wrapped: true } : null;
  const session = { sessionId: sid, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "tui", stateSync: "metadata", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached };
  expect((await peer.request({ type: "session.register", session })).type).toBe("ack");
  const granted = await peer.request({ type: "lease.request", sessionId: sid, kind: "tui", reason: "tui_started" });
  expect(granted.type).toBe("ack");
  return { peer, epoch: granted.result.lease.epoch as number };
}

const sessionPath = (sid: string, rest = "") => `/v1/sessions/${sid}${rest}`;

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
});

afterAll(() => setClock(null));

describe("permission answers (files-api.md §10.8, auth.md §4.4)", () => {
  it("checks the option, needs a step-up younger than stepUpApproveMaxAgeMs for allow_* on a laptop, and lets the first answer win", async () => {
    const sid = "a1a1a1a1-0000-4000-8000-000000000001";
    const { peer, epoch } = await holder(sid);
    await peer.request({ type: "session.state", sessionId: sid, epoch, state: "awaiting_permission" });
    const options = [
      { optionId: "allow", name: "Allow", kind: "allow_once" },
      { optionId: "deny", name: "Deny", kind: "reject_once" },
    ];
    const ask = (id: string) => ev(`perm:${id}`, "permission.requested", { requestId: id, toolCall: { toolCallId: `c-${id}`, title: "Edit a file" }, options });
    expect((await peer.request({ type: "session.events", sessionId: sid, epoch, events: [await ask("p1"), await ask("p2")] })).type).toBe("ack");
    const answer = (id: string, optionId: string) => call("POST", sessionPath(sid, `/permissions/${id}`), { cookie: web.cookie }, { outcome: { outcome: "selected", optionId } });

    expect((await fails(answer("p1", "nope"), 422, "invalid_request")).details).toEqual({ field: "outcome.optionId", reason: "unknown_option" });
    await fails(answer("p9", "allow"), 404, "not_found");
    // No step-up on this web session yet: allow_* on a laptop needs one; a reject option does not.
    await fails(answer("p1", "allow"), 403, "step_up_required");
    expect(await ok(answer("p2", "deny"))).toEqual({ resolved: true });
    expect(await peer.next("session.permission_response")).toMatchObject({ sessionId: sid, epoch, requestId: "p2", outcome: { outcome: "selected", optionId: "deny" } });
    await fails(answer("p2", "allow"), 409, "already_resolved");
    // Older than stepUpMaxAgeMs but within stepUpApproveMaxAgeMs: still good for approving.
    await stepUp(web);
    clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
    expect(await ok(answer("p1", "allow"))).toEqual({ resolved: true });
    expect(await peer.next("session.permission_response")).toMatchObject({ requestId: "p1", outcome: { outcome: "selected", optionId: "allow" } });
    // Past stepUpApproveMaxAgeMs: refused again.
    await peer.request({ type: "session.events", sessionId: sid, epoch, events: [await ask("p3")] });
    clock.t += DEFAULTS.stepUpApproveMaxAgeMs - DEFAULTS.stepUpMaxAgeMs;
    await fails(answer("p3", "allow"), 403, "step_up_required");

    const page = await ok(call("GET", sessionPath(sid, "/events?afterSeq=0"), { cookie: web.cookie }));
    const resolved = (page.events as Json[]).filter((e) => e.type === "permission.resolved").map((e) => [e.data.requestId, e.data.by, e.data.principal.kind]);
    expect(resolved).toEqual([
      ["p2", "viewer", "web_session"],
      ["p1", "viewer", "web_session"],
    ]);
    peer.close();
  });

  it("closes open inputs on presence.sleeping: later answers get input_closed (modes.md §5.5)", async () => {
    const sid = "a1a1a1a1-0000-4000-8000-000000000002";
    const { peer, epoch } = await holder(sid);
    const options = [{ optionId: "deny", name: "Deny", kind: "reject_once" }];
    await peer.request({
      type: "session.events",
      sessionId: sid,
      epoch,
      events: [
        await ev("perm:p3", "permission.requested", { requestId: "p3", toolCall: { toolCallId: "c3", title: "Run" }, options }),
        await ev("elic:e1", "elicitation.requested", { requestId: "e1", message: "Name?", requestedSchema: { type: "object", properties: {} }, toolCallId: null }),
      ],
    });
    expect((await peer.request({ type: "presence.sleeping", reason: "user" })).type).toBe("ack");
    await fails(call("POST", sessionPath(sid, "/permissions/p3"), { cookie: web.cookie }, { outcome: { outcome: "selected", optionId: "deny" } }), 409, "input_closed");
    await fails(call("POST", sessionPath(sid, "/elicitations/e1"), { cookie: web.cookie }, { response: { action: "decline" } }), 409, "input_closed");
    expect((await peer.request({ type: "presence.awake" })).type).toBe("ack");
    peer.close();
  });
});

describe("elicitation answers (files-api.md §10.8)", () => {
  it("validates accepted content against requestedSchema and lets the first answer win", async () => {
    const sid = "a1a1a1a1-0000-4000-8000-000000000003";
    const { peer, epoch } = await holder(sid);
    const requestedSchema = {
      type: "object",
      properties: {
        name: { type: "string", maxLength: 5 },
        count: { type: "integer", minimum: 1 },
        color: { type: "string", enum: ["red", "blue"] },
        tags: { type: "array", items: { enum: ["a", "b"] } },
      },
      required: ["name"],
    };
    await peer.request({ type: "session.events", sessionId: sid, epoch, events: [await ev("elic:e2", "elicitation.requested", { requestId: "e2", message: "Details?", requestedSchema, toolCallId: null })] });
    const reply = (response: Json) => call("POST", sessionPath(sid, "/elicitations/e2"), { cookie: web.cookie }, { response });
    const refused = async (response: Json, field: string, reason: string) => {
      expect((await fails(reply(response), 422, "invalid_request")).details).toEqual({ field, reason });
    };
    await refused({ action: "maybe" }, "response.action", "enum");
    await refused({ action: "accept" }, "response.content", "type");
    await refused({ action: "accept", content: {} }, "response.content.name", "required");
    await refused({ action: "accept", content: { name: "too long" } }, "response.content.name", "length");
    await refused({ action: "accept", content: { name: "ok", count: 1.5 } }, "response.content.count", "type");
    await refused({ action: "accept", content: { name: "ok", count: 0 } }, "response.content.count", "range");
    await refused({ action: "accept", content: { name: "ok", color: "green" } }, "response.content.color", "enum");
    await refused({ action: "accept", content: { name: "ok", tags: ["c"] } }, "response.content.tags", "enum");
    await refused({ action: "accept", content: { name: "ok", extra: true } }, "response.content.extra", "unknown");
    const content = { name: "ok", count: 2, color: "red", tags: ["a"] };
    expect(await ok(reply({ action: "accept", content }))).toEqual({ resolved: true });
    expect(await peer.next("session.elicitation_response")).toMatchObject({ sessionId: sid, epoch, requestId: "e2", response: { action: "accept", content } });
    expect((await fails(reply({ action: "decline" }), 409, "already_resolved")).details).toEqual({ same: false });
    expect((await fails(reply({ action: "accept", content: { tags: ["a"], color: "red", count: 2, name: "ok" } }), 409, "already_resolved")).details).toEqual({ same: true });
    peer.close();
  });
});

describe("prompt queue (modes.md §7, files-api.md §10.6)", () => {
  it("refuses prompts beyond promptQueueMax, keeps a delivering entry, and re-delivers an unacked prompt", async () => {
    const sid = "a1a1a1a1-0000-4000-8000-000000000004";
    const { peer, epoch } = await holder(sid, true);
    await peer.request({ type: "session.state", sessionId: sid, epoch, state: "idle" });
    const prompt = (text: string) => call("POST", sessionPath(sid, "/prompt"), { cookie: web.cookie }, { idempotencyKey: nextKey(), content: [{ type: "text", text }] });
    const first = await ok(prompt("p0"), 202);
    expect(first.position).toBe(0);
    const delivered = await peer.next("session.prompt");
    expect(delivered).toMatchObject({ sessionId: sid, epoch, prompt: { promptId: first.prompt.promptId } });
    const ids: string[] = [first.prompt.promptId];
    for (let i = 1; i < DEFAULTS.promptQueueMax; i++) {
      const r = await ok(prompt(`p${i}`), 202);
      expect(r.position).toBe(i);
      ids.push(r.prompt.promptId);
    }
    expect((await fails(prompt("one too many"), 409, "queue_full")).details).toEqual({ limit: DEFAULTS.promptQueueMax });
    expect((await fails(call("DELETE", sessionPath(sid, `/queue/${ids[0]}`), { cookie: web.cookie }), 409, "invalid_state")).details).toEqual({ state: "delivering" });
    await ok(call("DELETE", sessionPath(sid, `/queue/${ids[5]}`), { cookie: web.cookie }), 204);
    await fails(call("DELETE", sessionPath(sid, `/queue/${ids[5]}`), { cookie: web.cookie }), 404, "not_found");
    await ok(prompt("fits again"), 202);

    // No ack within promptDeliveryAckTimeoutMs: the entry goes back to queued and is delivered again (at-least-once).
    clock.t += DEFAULTS.promptDeliveryAckTimeoutMs + 1;
    expect(await runDurableObjectAlarm(stub())).toBe(true);
    const again = await peer.next("session.prompt");
    expect(again.prompt.promptId).toBe(ids[0]);
    expect(again.id).not.toBe(delivered.id);
    // Acked now: it stays delivering until its turn.started, so it cannot be deleted.
    peer.send({ type: "ack", replyTo: again.id });
    await sleep(20);
    await fails(call("DELETE", sessionPath(sid, `/queue/${ids[0]}`), { cookie: web.cookie }), 409, "invalid_state");
    await peer.request({ type: "session.events", sessionId: sid, epoch, events: [await ev("turn:q0", "turn.started", { turnId: "q0", promptId: ids[0], source: "viewer", prompt: null })] });
    await fails(call("DELETE", sessionPath(sid, `/queue/${ids[0]}`), { cookie: web.cookie }), 404, "not_found");
    peer.close();
  });
});

describe("cancel, picks and retry (files-api.md §10.7)", () => {
  it("answers per the route table", async () => {
    const sid = "a1a1a1a1-0000-4000-8000-000000000005";
    const { peer, epoch } = await holder(sid);
    const post = (what: string) => call("POST", sessionPath(sid, `/${what}`), { cookie: web.cookie }, {});
    await peer.request({ type: "session.state", sessionId: sid, epoch, state: "idle" });
    expect(await ok(post("cancel"), 202)).toEqual({ sent: false });
    await peer.request({ type: "session.state", sessionId: sid, epoch, state: "running" });
    expect(await ok(post("cancel"), 202)).toEqual({ sent: true });
    expect(await peer.next("session.cancel")).toMatchObject({ sessionId: sid, epoch, reason: "owner" });
    expect((await fails(post("retry"), 409, "invalid_state")).details).toEqual({ state: "running" });
    // Not on the machine: nothing to bring back.
    expect(await ok(post("bring-back"))).toEqual({ changed: false });
    await peer.request({ type: "session.state", sessionId: sid, epoch, state: "idle" });
    await peer.request({ type: "presence.sleeping", reason: "user" });
    await fails(post("bring-back"), 409, "laptop_not_present");
    const laptopId = dep.laptop.device.deviceId as string;
    const runOn = (body: unknown) => call("POST", sessionPath(sid, "/run-on"), { cookie: web.cookie }, body);
    await fails(runOn({ deviceId: laptopId }), 409, "laptop_not_present");
    await peer.request({ type: "presence.awake" });
    // The stored mode forbids nothing (D-451).
    await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "cloud" }));
    expect(await ok(post("bring-back"))).toEqual({ changed: false });
    await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "laptop" }));
    // `when` is "now" or "turn_end" (no body or no `when`: now, for run-on turn_end); anything else is a bad field.
    const bringBack = (body: unknown) => call("POST", sessionPath(sid, "/bring-back"), { cookie: web.cookie }, body);
    for (const when of ["later", null, 1]) {
      expect((await fails(bringBack({ when }), 422, "invalid_request")).details).toEqual({ field: "when", reason: "enum" });
      expect((await fails(runOn({ deviceId: laptopId, when }), 422, "invalid_request")).details).toEqual({ field: "when", reason: "enum" });
    }
    for (const deviceId of [undefined, 7, "", "dev_unknown"]) expect((await fails(runOn({ deviceId }), 422, "invalid_request")).details).toEqual({ field: "deviceId", reason: "unknown" });
    expect(await ok(bringBack({ when: "turn_end" }))).toEqual({ changed: false });
    expect(await ok(runOn({ deviceId: laptopId }))).toEqual({ changed: false });
    // A session whose place is the cloud machine, with no lease (modes.md §4.1), is switched: 202, and the laptop is
    // granted it with reason bring_back.
    const released = { needed: false, reason: "none", turnState: "idle" };
    const resumeFrom = { agentSeq: 0, spaceSeqs: {}, transcript: null };
    expect((await peer.request({ type: "lease.release", sessionId: sid, epoch, continuation: released, resumeFrom })).type).toBe("ack");
    await withApp((app) => {
      const s = app.sessions.get(sid)!;
      s.staysInCloud = true;
      app.sessions.store.save(s);
    });
    const switched = await ok(bringBack({ when: "turn_end" }), 202);
    expect(switched.session.sessionId).toBe(sid);
    const granted = await peer.wait((m) => m.type === "lease.granted" && m.lease.sessionId === sid, `lease.granted for ${sid}`);
    expect(granted).toMatchObject({ reason: "bring_back", lease: { holderDeviceId: dep.laptop.device.deviceId, epoch: epoch + 1 } });
    expect(await withApp((app) => app.sessions.get(sid)!.staysInCloud)).toBe(false);
    peer.close();
  });
});

describe("web blob reads (files-api.md §5)", () => {
  it("serves a web session only blobs referenced by that session's events", async () => {
    const sid = "a1a1a1a1-0000-4000-8000-000000000009";
    const { peer, epoch } = await holder(sid);
    const bytes = new TextEncoder().encode("offloaded tool output");
    const sha = await sha256Hex(bytes);
    const other = await sha256Hex(new TextEncoder().encode("never referenced"));
    for (const [h, b] of [
      [sha, bytes],
      [other, new TextEncoder().encode("never referenced")],
    ] as const) {
      expect([200, 201]).toContain((await call("PUT", `/v1/blobs/${h}`, { token: dep.laptop.token }, b, { "Content-Type": "application/octet-stream" })).status);
    }
    const update = { update: { sessionUpdate: "tool_call_update", toolCallId: "t1", content: [{ type: "resource_link", uri: `lunafold-blob:${sha}`, name: "out" }] } };
    await peer.request({ type: "session.events", sessionId: sid, epoch, events: [await ev("tool:t1", "acp.update", update)] });
    const read = (h: string, q: string) => call("GET", `/v1/blobs/${h}${q}`, { cookie: web.cookie });
    const res = await read(sha, `?sessionId=${sid}`);
    expect(res.status).toBe(200);
    expect(await res.text()).toBe("offloaded tool output");
    await fails(read(other, `?sessionId=${sid}`), 404, "not_found");
    await fails(read(sha, ""), 404, "not_found");
    await fails(read(sha, "?sessionId=a1a1a1a1-0000-4000-8000-000000000001"), 404, "not_found");
    peer.close();
  });
});

describe("presence (stream.md §3, modes.md §2)", () => {
  const laptopView = async () => ((await ok(call("GET", "/v1/devices", { cookie: web.cookie }))).devices as Json[]).find((d) => d.deviceId === dep.laptop.device.deviceId);

  it("is sleeping only while online, offline after wsCloseGraceMs, and offline after offlineAfterMs of silence", async () => {
    const { peer } = await device(dep.laptop.token, "laptop");
    expect((await laptopView()).presence).toBe("online");
    await peer.request({ type: "presence.sleeping", reason: "system_sleep" });
    expect((await laptopView()).presence).toBe("sleeping");
    await peer.request({ type: "presence.awake" });
    expect((await laptopView()).presence).toBe("online");
    await peer.request({ type: "presence.sleeping", reason: "system_sleep" });
    clock.t += 1;
    const closedAt = clock.t;
    peer.close();
    for (let i = 0; i < 200 && (await laptopView()).lastSeenAt !== closedAt; i++) await sleep(5);
    expect((await laptopView()).lastSeenAt).toBe(closedAt);
    // Within the close grace the laptop still counts as online, and it is not awake.
    expect((await laptopView()).presence).toBe("sleeping");
    clock.t += DEFAULTS.wsCloseGraceMs;
    expect((await laptopView()).presence).toBe("offline");

    const again = await device(dep.laptop.token, "laptop");
    expect((await laptopView()).presence).toBe("online");
    clock.t += DEFAULTS.offlineAfterMs + 1;
    expect((await laptopView()).presence).toBe("offline");
    again.peer.close();
  });
});

describe("replay over the viewer socket (stream.md §6)", () => {
  it("refuses more than replayMaxEvents, replays a tail, and resets a sinceSeq past lastSeq", async () => {
    const big = "a1a1a1a1-0000-4000-8000-000000000006";
    const { peer, epoch } = await holder(big);
    let lastSeq = 0;
    for (let n = 0; n <= DEFAULTS.replayMaxEvents; ) {
      const batch: Json[] = [];
      for (; batch.length < 200 && n <= DEFAULTS.replayMaxEvents; n++) {
        batch.push(await ev(`msg:${n}`, "acp.update", { update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: `m${n}` } } }));
      }
      const r = await peer.request({ type: "session.events", sessionId: big, epoch, events: batch });
      expect(r.type).toBe("ack");
      lastSeq = r.result.lastSeq;
    }
    expect(lastSeq).toBeGreaterThan(DEFAULTS.replayMaxEvents);
    const v = await viewer(web.cookie);
    const tooMany = await v.peer.request({ type: "session.subscribe", sessionId: big, sinceSeq: 0 });
    expect(tooMany).toMatchObject({ type: "error", code: "replay_too_large", details: { lastSeq } });
    const tail = await v.peer.request({ type: "session.subscribe", sessionId: big, sinceSeq: lastSeq - 3 });
    expect(tail).toMatchObject({ type: "ack", result: { lastSeq } });
    expect(tail.result.reset).toBeUndefined();
    const page = await v.peer.wait((m) => m.type === "session.events" && m.sessionId === big && m.replay !== null);
    expect(page.events.map((e: Json) => e.seq)).toEqual([lastSeq - 2, lastSeq - 1, lastSeq]);
    expect(page.replay).toEqual({ done: true });

    const small = "a1a1a1a1-0000-4000-8000-000000000007";
    const h = await holder(small);
    await h.peer.request({ type: "session.events", sessionId: small, epoch: h.epoch, events: [await ev("x:1", "acp.update", { update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "a" } } })] });
    const reset = await v.peer.request({ type: "session.subscribe", sessionId: small, sinceSeq: 999 });
    expect(reset).toMatchObject({ type: "ack", result: { lastSeq: 2, reset: true } });
    const replay = await v.peer.wait((m) => m.type === "session.events" && m.sessionId === small && m.replay !== null);
    expect(replay.events.map((e: Json) => e.eventKey)).toEqual(["handoff:1", "x:1"]);
    v.peer.close();
    h.peer.close();
    peer.close();
  });

  it("purges the oldest events once a session stores more than sessionEventsMaxBytes", async () => {
    const sid = "a1a1a1a1-0000-4000-8000-000000000008";
    const { peer, epoch } = await holder(sid);
    const events: Json[] = [];
    for (let i = 0; i < 4; i++) events.push(await ev(`m:${i}`, "acp.update", { update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: `t${i}` } } }));
    await peer.request({ type: "session.events", sessionId: sid, epoch, events });
    // White-box: count the session as holding sessionEventsMaxBytes plus exactly its first two events (256 MiB of real
    // events is too slow for a unit test); the alarm's retention pass must drop those two, oldest first.
    const cut = await withApp((app) => {
      const s = app.sessions.get(sid)!;
      const rows = app.db.all<{ seq: number; bytes: number }>("SELECT seq, bytes FROM ev WHERE sid = ? ORDER BY seq LIMIT 2", sid);
      s.eventBytes = DEFAULTS.sessionEventsMaxBytes + rows[0]!.bytes + rows[1]!.bytes;
      app.sessions.store.save(s);
      return rows[1]!.seq;
    });
    clock.t += 1;
    expect(await runDurableObjectAlarm(stub())).toBe(true);
    const e = await fails(call("GET", sessionPath(sid, "/events?afterSeq=0"), { cookie: web.cookie }), 410, "events_purged");
    expect(e.details).toEqual({ oldestSeq: cut + 1 });
    const rest = await ok(call("GET", sessionPath(sid, `/events?afterSeq=${cut}`), { cookie: web.cookie }));
    expect(rest.events.map((x: Json) => x.eventKey)).toEqual(["m:1", "m:2", "m:3"]);
    peer.close();
  });
});
