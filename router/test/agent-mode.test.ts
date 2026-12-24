// files-api.md §10.9, stream.md §5 `session.set_mode` (D-143): the owner changes the agent's permission mode of a
// running session through real sockets. Covered: who is offered the change (`canSetAgentMode`, capability
// `agent_mode`), the route's errors, the step-up for a mode that approves by itself on a laptop, the holder's ack and
// refusal, the prompt that waits for the mode, and a wish kept while no device holds the session. Also the counts of
// dropped live frames (D-144).
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { droppedEphemeral } from "../src/control/sessions/device.ts";
import { bootstrap, call, copyOf, device, fails, key, ok, registers, sleep, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

let dep: Deployment;
let web: Web;
let spaceId: string;
const fake = new FakeMachineProvider("fly", "paid");
let k = 5000;
const nextKey = () => key(++k);
const MODES = ["acp", "agent_mode"];
const RELEASE = { continuation: { needed: false, reason: "none", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null }, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } };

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

function registration(sessionId: string, kind: "acp" | "tui"): Json {
  const at = Date.now();
  return { sessionId, agent: "claude", spaceId, cwd: "", title: "Mode test", kind, stateSync: "full", stateBytes: null, updatedAt: at, createdAt: at, attached: null };
}

const session = (sid: string): Promise<Json> => ok(call("GET", `/v1/sessions/${sid}`, { cookie: web.cookie }));
const setMode = (sid: string, agentModeId: unknown, who = { cookie: web.cookie } as Parameters<typeof call>[2]) => call("POST", `/v1/sessions/${sid}/agent-mode`, who, { agentModeId });
const prompt = (sid: string, text: string): Promise<Json> => ok(call("POST", `/v1/sessions/${sid}/prompt`, { cookie: web.cookie }, { idempotencyKey: nextKey(), content: [{ type: "text", text }] }), 202);

/** A laptop that holds `sid` over ACP and reported idle; returns the lease epoch. */
async function hold(peer: Peer, sid: string, kind: "acp" | "tui" = "acp"): Promise<number> {
  expect((await registers(peer, registration(sid, kind))).type).toBe("ack");
  const granted = await peer.request({ type: "lease.request", sessionId: sid, kind, reason: kind === "acp" ? "local_new" : "tui_started" });
  expect(granted.type).toBe("ack");
  const epoch = granted.result.lease.epoch as number;
  expect((await peer.request({ type: "session.state", sessionId: sid, epoch, state: "idle" })).type).toBe("ack");
  return epoch;
}

/** The grant of `sid`: sessions of the tests before still have prompts waiting, so this laptop is granted those too. */
const granted = (peer: Peer, sid: string): Promise<Json> => peer.wait((m) => m.type === "lease.granted" && m.lease.sessionId === sid, `lease.granted of ${sid}`);

/** Whether a frame of `type` arrives within `ms`. */
async function arrives(peer: Peer, type: string, ms = 300): Promise<boolean> {
  try {
    await peer.next(type, ms);
    return true;
  } catch {
    return false;
  }
}

/**
 * The cloud machine holds `sid` and is letting it go; the owner picks `mode` there, then switches the session to the
 * laptop. Returns the laptop's socket once it holds the session and reported idle.
 */
async function pickOnMachineThenSwitch(sid: string, mode: string): Promise<Peer> {
  const machine = await device(dep.machine.token, "machine", { capabilities: MODES });
  const epoch = await hold(machine.peer, sid);
  // On the cloud machine no step-up is asked (auth.md §4.4).
  expect((await ok(setMode(sid, mode), 202)).session.where).toBe("cloud");
  const sent = await machine.peer.wait((m) => m.type === "session.set_mode" && m.sessionId === sid, "session.set_mode");
  machine.peer.send({ type: "error", replyTo: sent.id, code: "invalid_state", message: "the session is leaving this device", retryable: false });
  const laptop = await device(dep.laptop.token, "laptop", { capabilities: MODES });
  await ok(call("POST", `/v1/sessions/${sid}/bring-back`, { cookie: web.cookie }, {}), 202);
  const revoke = await machine.peer.wait((m) => m.type === "lease.revoke" && m.sessionId === sid, "lease.revoke");
  machine.peer.send({ type: "ack", replyTo: revoke.id });
  expect((await machine.peer.request({ type: "lease.release", sessionId: sid, epoch, ...RELEASE })).type).toBe("ack");
  const grant = await granted(laptop.peer, sid);
  laptop.peer.send({ type: "ack", replyTo: grant.id });
  expect((await laptop.peer.request({ type: "session.state", sessionId: sid, epoch: grant.lease.epoch, state: "idle" })).type).toBe("ack");
  machine.peer.close();
  return laptop.peer;
}

describe("changing the agent mode of a running session (files-api.md §10.9)", () => {
  it("offers the change only where a device with agent_mode runs the session over ACP", async () => {
    const sid = "11111111-1111-4111-8111-111111111111";
    // An older daemon (no agent_mode) is never asked.
    const old = await device(dep.laptop.token, "laptop", { capabilities: ["acp"] });
    await hold(old.peer, sid);
    expect((await session(sid)).canSetAgentMode).toBeUndefined();
    expect((await fails(setMode(sid, "plan"), 409, "invalid_state")).details.state).toBe("idle");
    expect(await arrives(old.peer, "session.set_mode")).toBe(false);
    old.peer.close();

    // A session a terminal runs keeps its own mode.
    const tui = "22222222-2222-4222-8222-222222222222";
    const { peer } = await device(dep.laptop.token, "laptop", { capabilities: [...MODES, "tui_hooks"] });
    await hold(peer, tui, "tui");
    expect((await session(tui)).canSetAgentMode).toBeUndefined();
    await fails(setMode(tui, "plan"), 409, "invalid_state");

    // The same laptop, with agent_mode, holding the first session over ACP.
    await hold(peer, sid);
    expect((await session(sid)).canSetAgentMode).toBe(true);
    await fails(setMode(sid, "plan", { token: dep.laptop.token }), 403, "forbidden");
    expect((await fails(setMode(sid, ""), 422, "invalid_request")).details.field).toBe("agentModeId");
    expect((await fails(setMode(sid, 7), 422, "invalid_request")).details.field).toBe("agentModeId");
    peer.close();
  });

  it("sends session.set_mode to the holder; its ack sets the mode, and a prompt waits for it", async () => {
    const sid = "33333333-3333-4333-8333-333333333333";
    const { peer } = await device(dep.laptop.token, "laptop", { capabilities: MODES });
    const epoch = await hold(peer, sid);
    const res = await ok(setMode(sid, "plan"), 202);
    expect(res.session.wantedAgentModeId).toBe("plan");
    expect(res.session.agentModeId).toBeNull();
    const msg = await peer.next("session.set_mode");
    expect([msg.sessionId, msg.epoch, msg.agentModeId, typeof msg.id]).toEqual([sid, epoch, "plan", "string"]);

    // The prompt must run in the new mode: it is not delivered before the holder answered.
    const queued = await prompt(sid, "run in plan mode");
    expect(await arrives(peer, "session.prompt")).toBe(false);
    peer.send({ type: "ack", replyTo: msg.id });
    const delivery = await peer.next("session.prompt");
    expect(delivery.prompt.promptId).toBe(queued.prompt.promptId);
    const after = await session(sid);
    expect([after.agentModeId, after.wantedAgentModeId]).toEqual(["plan", undefined]);
    peer.close();
  });

  it("answers 422 for a mode the session's agent does not offer", async () => {
    const sid = "44444444-4444-4444-8444-444444444444";
    const { peer } = await device(dep.laptop.token, "laptop", { capabilities: MODES });
    const epoch = await hold(peer, sid);
    const agentModes = { currentModeId: "default", availableModes: [{ id: "default", name: "Default" }, { id: "plan", name: "Plan Mode" }] };
    await peer.request({ type: "session.state", sessionId: sid, epoch, state: "idle", snapshot: { agentModes } });
    const err = await fails(setMode(sid, "acceptEdits"), 422, "invalid_request");
    expect(err.details).toMatchObject({ field: "agentModeId", reason: "not_offered" });
    expect(await arrives(peer, "session.set_mode")).toBe(false);
    await ok(setMode(sid, "plan"), 202);
    expect((await peer.next("session.set_mode")).agentModeId).toBe("plan");
    peer.close();
  });

  it("answers 422 not_allowed for a mode in which a model or nothing answers, on a laptop and on the machine (D-342)", async () => {
    const sessions = { laptop: "f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1", machine: "f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2" };
    for (const kind of ["laptop", "machine"] as const) {
      const sid = sessions[kind];
      const { peer } = await device(kind === "laptop" ? dep.laptop.token : dep.machine.token, kind, { capabilities: MODES });
      const epoch = await hold(peer, sid);
      // The agent offers Auto and Bypass permissions (the adapter does where it is not root): the refusal comes first.
      const availableModes = ["default", "acceptEdits", "plan", "auto", "bypassPermissions"].map((id) => ({ id, name: id }));
      await peer.request({ type: "session.state", sessionId: sid, epoch, state: "idle", snapshot: { agentModes: { currentModeId: "default", availableModes } } });
      for (const mode of ["auto", "bypassPermissions", "dontAsk"]) {
        const err = await fails(setMode(sid, mode), 422, "invalid_request");
        expect(err.details, `${kind} ${mode}`).toMatchObject({ field: "agentModeId", reason: "not_allowed" });
      }
      expect(await arrives(peer, "session.set_mode")).toBe(false);
      expect((await session(sid)).wantedAgentModeId).toBeUndefined();
      peer.close();
    }
  });

  it("does not send a laptop a mode that approves by itself and was picked without the laptop's step-up", async () => {
    // The web session of this file has made no step-up yet: an unlocked phone someone else holds.
    const sid = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
    const laptop = await pickOnMachineThenSwitch(sid, "acceptEdits");
    expect(await arrives(laptop, "session.set_mode"), "the pick skipped the step-up of a laptop").toBe(false);
    const moved = await session(sid);
    expect([moved.where, moved.wantedAgentModeId]).toEqual(["laptop", undefined]);
    // On the laptop the same pick is refused until the step-up.
    await fails(setMode(sid, "acceptEdits"), 403, "step_up_required");
    laptop.close();

    // A mode in which the agent asks first needs no step-up anywhere: it moves with the session.
    const asks = await pickOnMachineThenSwitch("cccccccc-cccc-4ccc-8ccc-cccccccccccc", "plan");
    expect((await asks.next("session.set_mode")).agentModeId).toBe("plan");
    asks.close();
  });

  it("needs the step-up of an allow answer for a mode that approves by itself on a laptop", async () => {
    const sid = "55555555-5555-4555-8555-555555555555";
    const { peer } = await device(dep.laptop.token, "laptop", { capabilities: MODES });
    await hold(peer, sid);
    // The web session of this file has made no step-up yet (the tests before it pick modes in which the agent asks).
    // A mode in which the agent asks first grants nothing: no step-up.
    await ok(setMode(sid, "default"), 202);
    await fails(setMode(sid, "acceptEdits"), 403, "step_up_required");
    // A mode this router does not know may approve by itself: the same check.
    await fails(setMode(sid, "someNewMode"), 403, "step_up_required");
    await stepUp(web);
    const res = await ok(setMode(sid, "acceptEdits"), 202);
    expect(res.session.wantedAgentModeId).toBe("acceptEdits");
    // An admin token was approved with a step-up of its own (auth.md §4.1).
    await ok(setMode(sid, "acceptEdits", { token: dep.admin.token }), 202);
    peer.close();
  });

  it("sends a laptop the mode picked on the machine when the request had the laptop's step-up", async () => {
    // The test before made the step-up: the pick is cleared for a laptop, so it moves with the session.
    const laptop = await pickOnMachineThenSwitch("dddddddd-dddd-4ddd-8ddd-dddddddddddd", "acceptEdits");
    expect((await laptop.next("session.set_mode")).agentModeId).toBe("acceptEdits");
    laptop.close();
  });

  it("drops a refused mode and delivers the waiting prompt; a holder that is leaving keeps the wish", async () => {
    const sid = "66666666-6666-4666-8666-666666666666";
    const { peer } = await device(dep.laptop.token, "laptop", { capabilities: MODES });
    const epoch = await hold(peer, sid);
    await ok(setMode(sid, "plan"), 202);
    const first = await peer.next("session.set_mode");
    await prompt(sid, "after the refusal");
    peer.send({ type: "error", replyTo: first.id, code: "mode_not_allowed", message: "not allowed from the web on this laptop", retryable: false });
    await peer.next("session.prompt");
    const refused = await session(sid);
    expect([refused.agentModeId, refused.wantedAgentModeId]).toEqual([null, undefined]);

    // invalid_state: the holder was already letting the session go. The wish stays for the next holder.
    await ok(setMode(sid, "plan"), 202);
    const second = await peer.next("session.set_mode");
    peer.send({ type: "error", replyTo: second.id, code: "invalid_state", message: "the session is leaving this device", retryable: false });
    await sleep(50);
    expect((await session(sid)).wantedAgentModeId).toBe("plan");
    expect(epoch).toBeGreaterThan(0);
    peer.close();
  });

  it("keeps the wish while no device holds the session and sends it with the next grant, before the prompt", async () => {
    const sid = "77777777-7777-4777-8777-777777777777";
    const { peer } = await device(dep.laptop.token, "laptop", { capabilities: MODES });
    const first = await hold(peer, sid);
    expect((await peer.request({ type: "lease.release", sessionId: sid, epoch: first, ...RELEASE })).type).toBe("ack");
    const idle = await session(sid);
    expect([idle.lease, idle.state, idle.canSetAgentMode]).toEqual([null, "idle", true]);

    const res = await ok(setMode(sid, "plan"), 202);
    expect(res.session.wantedAgentModeId).toBe("plan");
    expect(await arrives(peer, "session.set_mode")).toBe(false);

    // The next grant: the mode goes out after the holder's first state and before the prompt.
    const queued = await prompt(sid, "the prompt that runs in plan mode");
    const grantAndApply = async (): Promise<{ epoch: number; delivery: Json }> => {
      const grant = await granted(peer, sid);
      // Named also once the router knows the session in it: a cut reply goes on before the message comes (auth.md §4.4).
      expect(grant.session.wantedAgentModeId).toBe("plan");
      peer.send({ type: "ack", replyTo: grant.id });
      const epoch = grant.lease.epoch as number;
      expect((await peer.request({ type: "session.state", sessionId: sid, epoch, state: "idle" })).type).toBe("ack");
      const mode = await peer.next("session.set_mode");
      expect([mode.epoch, mode.agentModeId]).toEqual([epoch, "plan"]);
      expect(await arrives(peer, "session.prompt")).toBe(false);
      peer.send({ type: "ack", replyTo: mode.id });
      const delivery = await peer.next("session.prompt");
      expect(delivery.prompt.promptId).toBe(queued.prompt.promptId);
      return { epoch, delivery };
    };
    const one = await grantAndApply();
    expect((await session(sid)).agentModeId).toBe("plan");

    // Released before any reply started: the agent's transcript does not carry the mode yet, so the next holder gets
    // it again (the adapter resumes with the mode of the last reply). The prompt is delivered again too (modes.md §7).
    await peer.request({ type: "lease.release", sessionId: sid, epoch: one.epoch, ...RELEASE });
    const two = await grantAndApply();
    expect(two.epoch).toBeGreaterThan(one.epoch);
    peer.send({ type: "ack", replyTo: two.delivery.id });
    const started = await event("turn:t-mode", "turn.started", { turnId: "t-mode", promptId: two.delivery.prompt.promptId, source: "viewer", prompt: [{ type: "text", text: "the prompt that runs in plan mode" }] });
    await peer.request({ type: "session.events", sessionId: sid, epoch: two.epoch, events: [started, await event("msg:t-mode:0", "acp.update", copyOf(two.delivery.prompt.promptId))] });
    const ended = await event("turn:t-mode:end", "turn.ended", { turnId: "t-mode", stopReason: "end_turn", error: null });
    await peer.request({ type: "session.events", sessionId: sid, epoch: two.epoch, events: [ended] });

    // A reply started in the mode: later grants do not send it again.
    await peer.request({ type: "lease.release", sessionId: sid, epoch: two.epoch, ...RELEASE });
    await prompt(sid, "third prompt");
    const grant = await granted(peer, sid);
    expect([grant.session.agentModeId, grant.session.wantedAgentModeId]).toEqual(["plan", undefined]);
    peer.send({ type: "ack", replyTo: grant.id });
    await peer.request({ type: "session.state", sessionId: sid, epoch: grant.lease.epoch, state: "idle" });
    await peer.next("session.prompt");
    expect(await arrives(peer, "session.set_mode", 150)).toBe(false);
    peer.close();
  });
});

describe("a wish the agent's own mode change overtakes (files-api.md §10.9)", () => {
  it("ends the wish when the agent leaves the picked mode by itself during a reply", async () => {
    const sid = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee";
    const { peer } = await device(dep.laptop.token, "laptop", { capabilities: MODES });
    const epoch = await hold(peer, sid);
    const ownMode = (key: string, currentModeId: string): Promise<Json> =>
      event(`mode:${key}`, "acp.update", { update: { sessionUpdate: "current_mode_update", currentModeId }, source: "runner", promptId: null, recordUuid: null, truncated: null });
    const pick = async (mode: string): Promise<void> => {
      await ok(setMode(sid, mode), 202);
      const msg = await peer.next("session.set_mode");
      expect((await peer.request({ type: "session.events", sessionId: sid, epoch, events: [await ownMode(`record-${mode}`, mode)] })).type).toBe("ack");
      peer.send({ type: "ack", replyTo: msg.id });
      // An acked request after the ack: the ack was handled.
      await peer.request({ type: "session.state", sessionId: sid, epoch, state: (await session(sid)).state });
    };

    // No reply runs: a mode the holder reports then (an adapter's late frame of an earlier change) ends no wish.
    await pick("plan");
    await peer.request({ type: "session.events", sessionId: sid, epoch, events: [await ownMode("late-frame", "default")] });
    const idle = await session(sid);
    expect([idle.agentModeId, idle.wantedAgentModeId]).toEqual(["default", "plan"]);

    // A reply runs and the owner picks plan mode during it.
    await prompt(sid, "plan the change");
    const delivery = await peer.next("session.prompt");
    peer.send({ type: "ack", replyTo: delivery.id });
    const started = await event("turn:t-own", "turn.started", { turnId: "t-own", promptId: delivery.prompt.promptId, source: "viewer", prompt: delivery.prompt.content });
    await peer.request({ type: "session.events", sessionId: sid, epoch, events: [started, await event("msg:t-own:0", "acp.update", copyOf(delivery.prompt.promptId))] });
    await peer.request({ type: "session.state", sessionId: sid, epoch, state: "running" });
    await pick("plan");
    const picked = await session(sid);
    expect([picked.agentModeId, picked.wantedAgentModeId]).toEqual(["plan", undefined]);

    // The owner approves the plan: the agent leaves plan mode by itself and says so. The wish is over.
    await peer.request({ type: "session.events", sessionId: sid, epoch, events: [await ownMode("plan-approved", "acceptEdits")] });
    const left = await session(sid);
    expect([left.agentModeId, left.wantedAgentModeId]).toEqual(["acceptEdits", undefined]);

    // The next holder is not put back into plan mode.
    const ended = await event("turn:t-own:end", "turn.ended", { turnId: "t-own", stopReason: "end_turn", error: null });
    await peer.request({ type: "session.events", sessionId: sid, epoch, events: [ended] });
    await peer.request({ type: "session.state", sessionId: sid, epoch, state: "idle" });
    await peer.request({ type: "lease.release", sessionId: sid, epoch, ...RELEASE });
    await prompt(sid, "go on");
    const grant = await granted(peer, sid);
    peer.send({ type: "ack", replyTo: grant.id });
    await peer.request({ type: "session.state", sessionId: sid, epoch: grant.lease.epoch, state: "idle" });
    await peer.next("session.prompt");
    expect(await arrives(peer, "session.set_mode", 150)).toBe(false);
    peer.close();
  });
});

describe("dropped live frames are counted (stream.md §8.6, D-144)", () => {
  it("counts a live frame of another epoch, of a session it does not know and of a device that is not the holder", async () => {
    const sid = "88888888-8888-4888-8888-888888888888";
    const { peer } = await device(dep.laptop.token, "laptop", { capabilities: MODES });
    const epoch = await hold(peer, sid);
    const before = droppedEphemeral();
    const chunk = { n: 1, ts: Date.now(), update: { sessionUpdate: "agent_message_chunk", messageId: "m1", content: { type: "text", text: "never logged" } } };
    const live = (m: Json) => peer.ws.send(JSON.stringify({ v: 1, ts: Date.now(), type: "session.ephemeral", ...m }));
    live({ sessionId: sid, epoch: epoch + 3, events: [chunk] });
    live({ sessionId: "99999999-9999-4999-8999-999999999999", epoch: 1, events: [chunk] });
    live({ sessionId: sid, epoch, events: [] });
    live({ sessionId: sid, epoch, events: [chunk] });
    // An acked request after them: the frames above were handled.
    await peer.request({ type: "session.state", sessionId: sid, epoch, state: "idle" });
    const after = droppedEphemeral();
    const delta = (reason: string) => (after[reason] ?? 0) - (before[reason] ?? 0);
    expect([delta("stale_epoch"), delta("unknown_session"), delta("bad_frame")]).toEqual([1, 1, 1]);
    expect(JSON.stringify(after)).not.toContain("never logged");

    const machine = await device(dep.machine.token, "machine", { capabilities: MODES });
    machine.peer.ws.send(JSON.stringify({ v: 1, ts: Date.now(), type: "session.ephemeral", sessionId: sid, epoch, events: [chunk] }));
    await machine.peer.request({ type: "lease.renew", leases: [] });
    expect((droppedEphemeral()["not_holder"] ?? 0) - (before["not_holder"] ?? 0)).toBe(1);
    machine.peer.close();
    peer.close();
  });

  it("relays a terminal's live text and its end to a subscribed viewer (D-145)", async () => {
    const sid = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
    const { peer } = await device(dep.laptop.token, "laptop", { capabilities: [...MODES, "tui_hooks"] });
    const epoch = await hold(peer, sid, "tui");
    const v = await viewer(web.cookie);
    expect((await v.peer.request({ type: "session.subscribe", sessionId: sid, sinceSeq: 0 })).type).toBe("ack");
    const before = droppedEphemeral()["bad_event"] ?? 0;
    const events = [
      { n: 1, ts: Date.now(), update: { sessionUpdate: "terminal_message_chunk", messageId: "d1", content: { type: "text", text: "Here is the plan:\n" } } },
      { n: 2, ts: Date.now(), update: { sessionUpdate: "terminal_message_end", messageId: "d1", canonicalMessageId: "msg_1" } },
      { n: 3, ts: Date.now(), update: { sessionUpdate: "made_up_kind", messageId: "d1" } },
    ];
    peer.ws.send(JSON.stringify({ v: 1, ts: Date.now(), type: "session.ephemeral", sessionId: sid, epoch, events }));
    const frame = await v.peer.next("session.ephemeral");
    expect(frame.sessionId).toBe(sid);
    expect(frame.events).toEqual(events.slice(0, 2));
    expect((droppedEphemeral()["bad_event"] ?? 0) - before).toBe(1);
    v.peer.close();
    peer.close();
  });
});
