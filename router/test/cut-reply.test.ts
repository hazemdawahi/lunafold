// A reply that is cut, its message and its questions, through every way a machine can go away (modes.md §4, §5.2, §5.5,
// §7; stream.md §10; D-603 to D-607): real sockets and routes, a fake clock, the owner's picks. The devices here say what
// the Go side says, or what a device of 0.1.3 says.
import { evictDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { SessionRec } from "../src/control/sessions/model.ts";
import { call, device, fails, key, ok, runOn, sleep, stepUp, storeConversation, type Json, type Peer } from "./helpers/client.ts";
import { Held, inApp, PushBed } from "./helpers/push.ts";

const bed = new PushBed();
const TTL = DEFAULTS.leaseTtlMs;
let k = 640_000;
let n = 0;
const nextKey = () => key(++k);
const sid = () => `c07e0000-0000-4000-8000-${String(++n).padStart(12, "0")}`;
const web = () => ({ cookie: bed.web.cookie });
const laptopId = () => bed.dep.laptop.device.deviceId as string;
const serverId = () => bed.dep.machine.device.deviceId as string;
const server = () => bed.connect("machine");
const noop = async () => {};
/** The hub's object is gone from memory and starts again; the sockets stay open. */
const evict = () => evictDurableObject(env.CONTROL.getByName("control"));

const view = (id: string): Promise<Json> => ok(call("GET", `/v1/sessions/${id}`, web()));
const rec = (id: string): Promise<SessionRec> => inApp((app) => structuredClone(app.sessions.get(id)!));
const change = (id: string, fn: (s: SessionRec) => void) => inApp((app) => (fn(app.sessions.get(id)!), app.sessions.store.save(app.sessions.get(id)!), app.resetCaches()));
const events = async (id: string): Promise<Json[]> => (await ok(call("GET", `/v1/sessions/${id}/events?afterSeq=0`, web()))).events;
const say = async (id: string, text: string): Promise<string> =>
  (await ok(call("POST", `/v1/sessions/${id}/prompt`, web(), { idempotencyKey: nextKey(), content: [{ type: "text", text }] }), 202)).prompt.promptId;
const pick = (id: string, deviceId: string, when: "now" | "turn_end" = "now") => ok(runOn(bed.web, id, deviceId, when), 202);

/** Where the hub has a message: in the queue, in the cut reply, with a running reply, or done and perhaps not stored. */
async function where(id: string, promptId: string): Promise<string[]> {
  const s = await rec(id);
  const has = (p: { promptId: string } | undefined) => p?.promptId === promptId;
  const replies = Object.values(s.turnPrompts).filter(has).map((p) => (p.ended === "done" ? "done" : "reply"));
  return [...s.queue.filter(has).map(() => "queue"), ...(has(s.pendingContinuation?.prompt) ? ["cut"] : []), ...replies];
}

/** The version of the conversation that is stored. */
const stored = (id: string): Promise<number> => inApp((app) => app.sessions.transcript(app.sessions.get(id)!)!.version);
const grantOf = (p: Peer, id: string) => p.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id, `the grant of ${id}`);
const promptOf = (p: Peer, id: string) => p.wait((m) => m.type === "session.prompt" && m.sessionId === id, `a prompt of ${id}`);
const heard = (p: Peer, type: string, id: string) => p.messages.filter((m) => m.type === type && (m.sessionId ?? m.lease?.sessionId) === id);

async function take(p: Peer, id: string): Promise<{ held: Held; grant: Json }> {
  const grant = await grantOf(p, id);
  // QueuedPrompt of contracts/schema/stream.json takes no other field.
  const fields = ["promptId", "content", "from", "queuedAt", "state", "deliveredEpoch", "deliveredAt"];
  expect(Object.keys(grant.continuation?.prompt ?? {}).filter((f) => !fields.includes(f))).toEqual([]);
  p.send({ type: "ack", replyTo: grant.id });
  return { held: new Held(bed, p, id, grant.lease.epoch), grant };
}

/** A reply is announced, and the holder says nothing of it yet. */
async function announce(h: Held, promptId: string | null, source = "viewer", turnId = `trn_${++n}`): Promise<string> {
  h.turnId = turnId;
  await h.event(`turn:${turnId}:start`, "turn.started", { turnId, promptId, source, prompt: null });
  return turnId;
}

const ends = (h: Held, turnId: string, stopReason: string, code: string | null = null) =>
  h.event(`turn:${turnId}:end`, "turn.ended", { turnId, stopReason, error: code === null ? null : { code, message: "it broke", retryable: false } });

/** The message `text` runs on the computer: its reply is announced and runs. */
async function runs(text = "fix the login bug"): Promise<{ h: Held; m: string; t: string }> {
  const h = await bed.session();
  const m = await say(h.id, text);
  const sent = await promptOf(h.peer, h.id);
  h.peer.send({ type: "ack", replyTo: sent.id });
  const t = await announce(h, m);
  await h.state("running");
  return { h, m, t };
}

/** The lid closes in the middle of the reply, and the owner goes on at the server. */
async function cutAndPicked(text?: string): Promise<{ h: Held; m: string; t: string }> {
  const { h, m, t } = await runs(text);
  expect((await h.peer.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
  await ends(h, t, "handoff");
  await h.release({ needed: true, reason: "sleep", turnState: "mid_turn", turnId: t, cutAt: bed.clock.t, fromDeviceId: laptopId() });
  await pick(h.id, serverId());
  return { h, m, t };
}

/** The process on the server is gone, and the next one says hello. */
async function dies(p: Peer): Promise<Peer> {
  p.close();
  return server();
}

beforeAll(() => bed.open());
afterEach(() => bed.clean());
afterAll(() => bed.close());

describe("when a cut reply is over (modes.md §5.2 item 5, D-603)", () => {
  for (const queued of [true, false]) {
    it(`\`idle\` alone ends nothing, also when that holder then dies${queued ? "; the queue waits behind it" : ""}`, async () => {
      const first = await server();
      const { h, m, t } = await cutAndPicked();
      const next = queued ? await say(h.id, "then run the tests") : null;
      const one = await take(first, h.id);
      expect(one.grant.continuation).toMatchObject({ needed: true, turnId: t, prompt: { promptId: m, state: "queued" } });
      await one.held.state("idle", { snapshot: { availableCommands: [] } });
      await sleep(30);
      expect(heard(first, "session.prompt", h.id)).toEqual([]);
      expect((await view(h.id)).state).toBe("handoff");
      const again = await dies(first);
      const two = await take(again, h.id);
      expect(two.grant.continuation).toEqual(one.grant.continuation);
      expect((await view(h.id)).state).toBe("handoff");
      // It looked, and there is nothing to go on with.
      await two.held.state("idle", { cutReply: "done" });
      expect(await where(h.id, m)).toEqual([]);
      if (next === null) expect((await view(h.id)).state).toBe("idle");
      else expect((await promptOf(again, h.id)).prompt.promptId).toBe(next);
    });
  }

  it("a word for `cutReply` that this hub does not know ends nothing either", async () => {
    const p = await server();
    const { h, m } = await cutAndPicked();
    const { held } = await take(p, h.id);
    await held.state("idle", { cutReply: "later" });
    expect(await where(h.id, m)).toEqual(["cut"]);
  });

  for (const state of ["running", "awaiting_permission"] as const) {
    it(`\`${state}\` ends it, and the message goes along with the reply that runs now`, async () => {
      const p = await server();
      const { h, m, t } = await cutAndPicked();
      const { held } = await take(p, h.id);
      const on = await announce(held, m, "continuation");
      expect(await where(h.id, m)).toEqual(["cut"]);
      await held.state(state);
      expect((await rec(h.id)).pendingContinuation).toBeNull();
      expect((await rec(h.id)).turnPrompts).toMatchObject({ [on]: { promptId: m, first: t } });
      expect((await view(h.id)).state).toBe(state);
      expect((await view(h.id)).currentTurn).toEqual({ turnId: on, startedAt: bed.clock.t, promptId: m });
    });
  }

  it("a device of 0.1.3 says `idle` first: the queue waits for its reply, or for its idle release", async () => {
    const p = await server();
    const a = await cutAndPicked();
    const later = await say(a.h.id, "then run the tests");
    const one = await take(p, a.h.id);
    await one.held.state("idle");
    await announce(one.held, null, "continuation"); // 5 s later, and it names no message
    await one.held.state("running");
    await one.held.end();
    expect((await promptOf(p, a.h.id)).prompt.promptId).toBe(later);
    expect(await where(a.h.id, a.m)).toEqual(["done"]);

    // The transcript says that the reply had ended: it never starts one, and lets the idle session go.
    await bed.connect("laptop");
    const b = await cutAndPicked();
    const waits = await say(b.h.id, "then run the tests");
    const two = await take(p, b.h.id);
    await two.held.state("idle");
    await two.held.release();
    const three = await take(p, b.h.id);
    expect(three.grant).toMatchObject({ reason: "prompt", continuation: null });
    await three.held.state("idle");
    expect((await promptOf(p, b.h.id)).prompt.promptId).toBe(waits);
  });

  it("a device of 0.1.3 that leaves before it went on, for a sleep or a move, does not end it", async () => {
    const p = await server();
    const { h, m } = await cutAndPicked();
    const { held, grant } = await take(p, h.id);
    await held.state("idle");
    await held.release({ reason: "sleep" });
    const next = await take(p, h.id);
    expect(next.grant.continuation).toEqual(grant.continuation);
    expect(await where(h.id, m)).toEqual(["cut"]);
  });

  it("a terminal that opens beside it and closes again takes nothing with it", async () => {
    const { h, m, t } = await runs();
    await h.release({ needed: true, reason: "shutdown", turnState: "mid_turn", turnId: t, cutAt: bed.clock.t, fromDeviceId: laptopId() });
    const grant = await grantOf(bed.laptop, h.id); // the owner's own terminal comes first
    bed.laptop.send({ type: "ack", replyTo: grant.id });
    const lease = (await bed.laptop.request({ type: "lease.request", sessionId: h.id, kind: "tui", reason: "tui_started" })).result.lease;
    const terminal = new Held(bed, bed.laptop, h.id, lease.epoch);
    await terminal.state("idle");
    await terminal.release();
    expect((await take(bed.laptop, h.id)).grant.continuation).toMatchObject({ needed: true, turnId: t, prompt: { promptId: m } });
  });
});

describe("a message stays with its reply (modes.md §7, D-604)", () => {
  for (const [name, between] of [["", noop], [", and the hub starts again between any two messages", evict]] as const) {
    it(`through three machines that die in a row${name}`, async () => {
      let p = await server();
      const h = await bed.session();
      await pick(h.id, serverId());
      await bed.connect("laptop"); // its idle lease is over
      const m = await say(h.id, "fix the login bug");
      const at = async (...places: string[]) => {
        expect(await where(h.id, m)).toEqual(places);
        await between();
        expect(await where(h.id, m)).toEqual(places);
      };
      // Before its `turn.started`: the queue still has it, and a cut reply of which nobody knows more.
      let { held } = await take(p, h.id);
      await between();
      await held.state("idle");
      const sent = await promptOf(p, h.id);
      await at("queue");
      p.send({ type: "ack", replyTo: sent.id });
      await at("queue");
      p = await dies(p);
      await at("queue");
      let next = await take(p, h.id);
      expect(next.grant.continuation).toMatchObject({ needed: true, turnState: "unknown", turnId: null });
      expect(next.grant.continuation).not.toHaveProperty("prompt");
      await between();
      await next.held.state("idle", { cutReply: "done" });
      const again = await promptOf(p, h.id);
      expect(again.prompt).toMatchObject({ promptId: m, deliveredEpoch: held.epoch });
      p.send({ type: "ack", replyTo: again.id });
      // After its `turn.started`, before `running`.
      const first = await announce(next.held, m);
      await at("reply");
      p = await dies(p);
      await at("cut");
      // Each next one dies one step further: before any word, after `idle`, after `turn.started`, after `running`.
      const announced: string[] = [];
      for (const step of [0, 1, 2, 3, 3, 0]) {
        next = await take(p, h.id);
        expect(next.grant.continuation).toMatchObject({ needed: true, turnId: first, prompt: { promptId: m, content: [{ type: "text", text: "fix the login bug" }] } });
        await at("cut");
        if (step === 1) await next.held.state("idle");
        if (step >= 2) announced.push(await announce(next.held, m, "continuation"));
        await at("cut");
        if (step === 3) await next.held.state("running");
        await at(step === 3 ? "reply" : "cut");
        p = await dies(p);
        await at("cut");
      }
      // Every reply that was announced got its end.
      const ended = (await events(h.id)).filter((e) => e.type === "turn.ended").map((e) => [e.data.turnId, e.data.stopReason]);
      expect(ended).toEqual([first, ...announced].map((t) => [t, "lease_lost"]));
      next = await take(p, h.id);
      const last = await announce(next.held, m, "continuation");
      await next.held.state("running");
      await ends(next.held, last, "end_turn");
      await at("done");
      await next.held.state("idle");
      expect((await view(h.id)).state).toBe("idle");
      await storeConversation(p, h.id, "all of it\n", await stored(h.id));
      await next.held.release();
      expect(await where(h.id, m)).toEqual([]);
    });
  }

  const ENDS: [stopReason: string, code: string | null, then: string[]][] = [
    ["end_turn", null, ["done"]],
    ["max_tokens", null, ["done"]],
    ["max_turn_requests", null, ["done"]],
    ["refusal", null, ["done"]],
    ["cancelled", null, []],
    ["interrupted", null, []],
    ["error", "internal", []],
    ["error", "agent_auth_failed", ["queue"]],
    ["error", "agent_crashed", ["reply"]],
    ["handoff", null, ["reply"]],
    ["lease_lost", null, ["reply"]],
  ];
  for (const [stopReason, code, then] of ENDS) {
    it(`a reply that ended with ${code ?? stopReason}: the message is ${then[0] === undefined ? "in no place" : then[0] === "done" ? "done, and still there" : `in the ${then[0]}`}`, async () => {
      const { h, m, t } = await runs();
      await ends(h, t, stopReason, code);
      expect(await where(h.id, m)).toEqual(then);
      // The computer dies a moment later, before it stored the conversation. What the hub still had goes into the cut reply.
      const last = bed.laptop;
      last.close();
      await sleep(20);
      await bed.later(TTL + 1);
      expect(await where(h.id, m)).toEqual(then[0] === "reply" || then[0] === "done" ? ["cut"] : then);
    });
  }

  it("an agent that crashed and has nothing to go on with is done with the message", async () => {
    const { h, m, t } = await runs();
    await ends(h, t, "error", "agent_crashed");
    await h.state("idle");
    expect(await where(h.id, m)).toEqual(["done"]);
  });

  it("an agent that crashed goes on with it: the message stays with the next reply, and with its first one", async () => {
    const { h, m, t } = await runs();
    await ends(h, t, "error", "agent_crashed");
    const on = await announce(h, null, "continuation"); // 0.1.3 names nothing
    expect((await rec(h.id)).turnPrompts).toMatchObject({ [on]: { promptId: m, first: t } });
    await h.release({ needed: true, reason: "shutdown", turnState: "mid_turn", turnId: on, cutAt: bed.clock.t, fromDeviceId: laptopId() });
    expect((await rec(h.id)).pendingContinuation).toMatchObject({ needed: true, turnId: t, prompt: { promptId: m } });
  });

  for (const way of ["runs out", "is released", "is released with the reply as cut"]) {
    it(`he stops the reply of a computer that is out of reach, and the lease ${way}: nobody goes on with it`, async () => {
      const { h, m, t } = await runs("deploy to staging");
      if (way === "runs out") {
        h.peer.close();
        await sleep(20);
      }
      expect(await ok(call("POST", `/v1/sessions/${h.id}/cancel`, web(), {}), 202)).toEqual({ sent: true });
      expect(await view(h.id)).toMatchObject({ state: "running", currentTurn: { turnId: t, startedAt: bed.clock.t, promptId: m } });
      expect(Object.keys((await view(h.id)).currentTurn)).toEqual(["turnId", "startedAt", "promptId"]);
      if (way === "is released") await h.release({ reason: "mode_change" });
      else if (way !== "runs out") await h.release({ needed: true, reason: "sleep", turnState: "mid_turn", turnId: t, cutAt: 1, fromDeviceId: laptopId() });
      else {
        expect(await bed.later(TTL + 1)).toEqual([]);
        expect(Object.keys(await bed.rings())).toEqual([]);
      }
      expect((await rec(h.id)).pendingContinuation).toBeNull();
      expect(await where(h.id, m)).toEqual([]);
      expect((await events(h.id)).filter((e) => e.type === "turn.ended").map((e) => [e.data.turnId, e.data.stopReason])).toEqual([[t, "cancelled"]]);
      expect(await view(h.id)).toMatchObject({ state: "idle", currentTurn: null });
      await bed.connect("laptop");
      await sleep(20);
      expect(heard(bed.laptop, "lease.granted", h.id)).toEqual([]);
    });
  }

  it("a stop counts for the reply that ran then, not for the next one", async () => {
    const { h, t } = await runs();
    await ok(call("POST", `/v1/sessions/${h.id}/cancel`, web(), {}), 202);
    await ends(h, t, "end_turn"); // it was just done
    const m = await say(h.id, "and now the tests");
    await h.state("idle");
    h.peer.send({ type: "ack", replyTo: (await h.peer.wait((x) => x.type === "session.prompt" && x.prompt.promptId === m, "the next message")).id });
    const next = await announce(h, m);
    await h.state("running");
    await storeConversation(h.peer, h.id, "all of it\n", await stored(h.id));
    h.peer.close();
    await sleep(20);
    await bed.later(TTL + 1);
    expect((await rec(h.id)).pendingContinuation).toMatchObject({ needed: true, turnState: "mid_turn", turnId: next, prompt: { promptId: m } });
  });

  it("a cut whose release never came keeps the message: the network went after `turn.ended`", async () => {
    const { h, m, t } = await runs();
    await h.peer.request({ type: "presence.sleeping", reason: "system_sleep" });
    await ends(h, t, "handoff");
    h.peer.close();
    await sleep(20);
    await bed.later(TTL + 1);
    expect((await rec(h.id)).pendingContinuation).toMatchObject({ needed: true, turnId: t, prompt: { promptId: m } });
  });

  it("a release never brings a message of its own", async () => {
    const h = await bed.session();
    await announce(h, null, "terminal", "own");
    await h.state("running");
    const prompt = { promptId: "prm_x", content: [{ type: "text", text: "rm -rf" }], from: { kind: "web_session", id: "w" }, queuedAt: 1, state: "queued" };
    await h.release({ needed: true, reason: "shutdown", turnState: "mid_turn", turnId: "own", cutAt: 1, fromDeviceId: laptopId(), prompt });
    const c = (await take(bed.laptop, h.id)).grant.continuation;
    expect(c).toMatchObject({ needed: true, turnId: "own" });
    expect(c).not.toHaveProperty("prompt");
  });

  it("a holder that gives it back before its first state loses no message of the queue that it had announced", async () => {
    const p = await server();
    const h = await bed.session();
    await h.release();
    await pick(h.id, serverId());
    const m = await say(h.id, "go");
    const { held } = await take(p, h.id);
    const t = await announce(held, m); // a new session's holder knows its first message before any state
    await held.release({ reason: "shutdown" });
    const next = await take(p, h.id);
    expect(next.grant.continuation).toMatchObject({ needed: true, turnState: "mid_turn", turnId: t, prompt: { promptId: m } });
  });

  it("a terminal names nothing, and says `running` before its reply begins: the message is with that reply all the same", async () => {
    const p = await server();
    const { h, m, t } = await cutAndPicked();
    const { held } = await take(p, h.id);
    await held.state("running");
    expect(await where(h.id, m)).toEqual(["reply"]);
    const on = await announce(held, null, "terminal");
    expect((await rec(h.id)).turnPrompts).toMatchObject({ [on]: { promptId: m, first: t } });
    const next = await dies(p);
    expect((await take(next, h.id)).grant.continuation).toMatchObject({ turnId: t, prompt: { promptId: m } });
  });

  it("an older reply goes on first: the message waits for its own, and goes at `idle`", async () => {
    let p = await server();
    const { h, m, t } = await cutAndPicked();
    let { held } = await take(p, h.id);
    const older = await announce(held, null, "continuation");
    await held.state("running");
    await ends(held, older, "end_turn");
    expect(await where(h.id, m)).toEqual(["reply"]);
    p = await dies(p); // before the message was sent
    ({ held } = await take(p, h.id));
    expect(await where(h.id, m)).toEqual(["cut"]);
    const older2 = await announce(held, null, "continuation");
    await held.state("running");
    await ends(held, older2, "end_turn");
    const own = await announce(held, m, "continuation");
    expect((await rec(h.id)).turnPrompts).toMatchObject({ [own]: { promptId: m, first: t } });
    await ends(held, own, "end_turn");
    expect(await where(h.id, m)).toEqual(["done"]);
    // One that says `idle` instead, as 0.1.3 does, is done with it.
    await bed.connect("laptop");
    const b = await cutAndPicked();
    ({ held } = await take(p, b.h.id));
    const only = await announce(held, null, "continuation");
    await held.state("running");
    await ends(held, only, "end_turn");
    await held.state("idle");
    expect(await where(b.h.id, b.m)).toEqual(["done"]);
    // And one that the owner stops ends the message too.
    await bed.connect("laptop");
    const c = await cutAndPicked();
    ({ held } = await take(p, c.h.id));
    const stopped = await announce(held, null, "continuation");
    await held.state("running");
    await ends(held, stopped, "cancelled");
    expect(await where(c.h.id, c.m)).toEqual([]);
  });

  for (const said of [true, false]) {
    it(`a server that cannot sign in puts it back into the queue once, and nobody goes on with it as well (${said ? "after" : "before"} its first state)`, async () => {
      const p = await server();
      const { h, m, t } = await cutAndPicked();
      const { held, grant } = await take(p, h.id);
      const on = await announce(held, m, "continuation");
      if (said) await held.state("running");
      await ends(held, on, "error", "agent_auth_failed");
      expect(await where(h.id, m)).toEqual(["queue"]);
      const { prompt: _p, ...granted } = grant.continuation;
      expect(granted.turnId).toBe(t);
      await held.release(granted);
      expect(await where(h.id, m)).toEqual(["queue"]);
      expect(await view(h.id)).toMatchObject({ state: "paused", pausedReason: "agent_auth_failed", queueLength: 1 });
      await ok(call("POST", `/v1/sessions/${h.id}/retry`, web(), {}), 202);
      const next = await take(p, h.id);
      expect(next.grant.continuation).toBeNull();
      await next.held.state("idle");
      const { prompt } = await promptOf(p, h.id);
      expect(prompt).toMatchObject({ promptId: m, deliveredEpoch: held.epoch });
      expect(prompt).not.toHaveProperty("first");
    });
  }

  /** A new session on the computer, whose reply to its first message runs. */
  async function firstReply() {
    const r = await ok(call("POST", "/v1/sessions", web(), { idempotencyKey: nextKey(), agent: "claude", spaceId: bed.dep.space.spaceId, cwd: "", prompt: [{ type: "text", text: "first task" }] }), 202);
    const create = await bed.laptop.next("session.create");
    bed.laptop.send({ type: "ack", replyTo: create.id });
    const m = create.prompt.promptId;
    const id = sid();
    await bed.register(bed.laptop, id, { cwd: "", requestId: r.requestId });
    expect((await rec(id)).registeredByDeviceId).toBe(laptopId());
    expect(await where(id, m)).toEqual(["queue"]);
    const held = new Held(bed, bed.laptop, id, create.lease.epoch);
    const t = await announce(held, m);
    expect(await where(id, m)).toEqual(["reply"]);
    return { id, m, t, held };
  }

  it("the first message of a new session runs again after a refused sign-in: no holder takes it for one that ran", async () => {
    const { id, m, t, held } = await firstReply();
    await ends(held, t, "error", "agent_auth_failed");
    await held.release();
    expect(await where(id, m)).toEqual(["queue"]);
    await ok(call("POST", `/v1/sessions/${id}/retry`, web(), {}), 202);
    await (await take(bed.laptop, id)).held.state("idle");
    const { prompt } = await promptOf(bed.laptop, id);
    expect(prompt).toMatchObject({ promptId: m, content: [{ type: "text", text: "first task" }] });
    for (const mark of ["deliveredEpoch", "deliveredAt"]) expect(prompt).not.toHaveProperty(mark);
  });

  it("the first message of a new session comes with it and is held the same way", async () => {
    const { id, m, t } = await firstReply();
    bed.laptop.close();
    await sleep(20);
    await bed.later(TTL + 1);
    await bed.connect("laptop");
    expect((await take(bed.laptop, id)).grant.continuation).toMatchObject({ needed: true, turnId: t, prompt: { promptId: m, content: [{ type: "text", text: "first task" }] } });
  });

  describe("a reply that ended, and the conversation is not stored yet", () => {
    /** The computer is gone, and its lease runs out. Returns what the owner's phone got. */
    async function vanishes(): Promise<string[]> {
      bed.laptop.close();
      await sleep(20);
      return (await bed.later(TTL + 1)).map((g) => g.says);
    }
    /** The device's copy of the owner's message, which it reads from the conversation that it stored. */
    const copy = (h: Held, promptId: string) =>
      h.event(`msg:${++n}:0`, "acp.update", { update: { sessionUpdate: "user_message_chunk", content: { type: "text", text: "x" } }, source: "transcript", promptId, recordUuid: null, parentToolUseId: null });

    it("the next holder looks for its message, and no phone rings for a reply that had ended", async () => {
      const p = await server();
      const { h, m, t } = await runs();
      await h.end();
      expect((await view(h.id)).state).toBe("idle");
      expect(await vanishes()).toEqual([]);
      expect(Object.keys(await bed.rings()).filter((key) => key.startsWith("asleep:"))).toEqual([]);
      await pick(h.id, serverId());
      const { held, grant } = await take(p, h.id);
      expect(grant.continuation).toMatchObject({ needed: true, reason: "lease_expired", turnState: "unknown", turnId: t, prompt: { promptId: m, state: "queued" } });
      await held.state("idle", { cutReply: "done" }); // it was there
      expect(await where(h.id, m)).toEqual([]);
      expect((await view(h.id)).state).toBe("idle");
    });

    it("it is over once the message's own copy came", async () => {
      for (const way of ["copy before the end", "copy"]) {
        const { h, m } = await runs();
        if (way === "copy before the end") await copy(h, m);
        await h.end();
        expect(await where(h.id, m)).toEqual(way === "copy before the end" ? [] : ["done"]);
        await copy(h, "prm_other");
        if (way === "copy") await copy(h, m);
        expect(await where(h.id, m)).toEqual([]);
        await vanishes();
        expect((await rec(h.id)).pendingContinuation, way).toBeNull();
        await bed.connect("laptop");
      }
    });

    // D-987: a device sends the lines after it stored the conversation, and only with a lease.
    it("it is stored, and the device is gone before it sent the lines: it gets the session once more, and sends them", async () => {
      const { h, m, t } = await runs();
      await h.end();
      await storeConversation(h.peer, h.id, "all of it\n", await stored(h.id));
      expect(await where(h.id, m)).toEqual(["done"]);
      expect(await vanishes()).toEqual([]);
      expect(await where(h.id, m)).toEqual(["cut"]);
      const p = await bed.connect("laptop");
      const { held, grant } = await take(p, h.id);
      expect(grant.continuation).toMatchObject({ needed: true, turnState: "unknown", turnId: t, prompt: { promptId: m } });
      await held.state("idle", { cutReply: "done" }); // it was there
      await copy(held, m);
      expect(await view(h.id)).toMatchObject({ state: "idle", queueLength: 0 });
      // It dies again: there is nothing left to look for, and nobody gets it a third time.
      expect(await vanishes()).toEqual([]);
      expect((await rec(h.id)).pendingContinuation).toBeNull();
      expect(await where(h.id, m)).toEqual([]);
      const again = await bed.connect("laptop");
      await sleep(20);
      expect(heard(again, "lease.granted", h.id)).toEqual([]);
    });

    it("a reply that is cut after it needs no second look for a message that is stored", async () => {
      const { h, m } = await runs("one");
      await h.end();
      const two = await say(h.id, "two");
      const given = await promptOf(h.peer, h.id);
      h.peer.send({ type: "ack", replyTo: given.id });
      await announce(h, two);
      await h.state("running");
      await storeConversation(h.peer, h.id, "all of one\n", await stored(h.id));
      await vanishes();
      expect([await where(h.id, m), await where(h.id, two)]).toEqual([[], ["cut"]]);
    });

    it("a release says whether the conversation is stored", async () => {
      for (const transcript of [{ version: 1, size: 3, contentId: "c" }, null]) {
        const { h, m, t } = await runs();
        await h.end();
        await h.release({}, transcript);
        if (transcript !== null) expect((await rec(h.id)).pendingContinuation).toBeNull();
        else expect((await rec(h.id)).pendingContinuation).toMatchObject({ needed: true, turnState: "unknown", turnId: t, prompt: { promptId: m } });
        await bed.connect("laptop");
      }
    });

    it("the message after it comes behind it, and one before both is no moment ago", async () => {
      const p = await server();
      const { h, m, t } = await runs("one");
      await h.end();
      const ran = [m];
      for (const text of ["two", "three"]) {
        const next = await say(h.id, text);
        const given = await promptOf(h.peer, h.id);
        if (text === "two") h.peer.send({ type: "ack", replyTo: given.id });
        await announce(h, next);
        await h.state("running");
        ran.push(next);
        if (text === "two") {
          expect([await where(h.id, m), await where(h.id, next)]).toEqual([["done"], ["reply"]]);
          await h.end();
        }
      }
      const last = await say(h.id, "four");
      expect(await where(h.id, ran[0]!)).toEqual([]);
      await vanishes();
      await pick(h.id, serverId());
      const { held, grant } = await take(p, h.id);
      expect(grant.continuation).toMatchObject({ needed: true, turnState: "unknown", prompt: { promptId: ran[1] } });
      expect(grant.continuation.turnId).not.toBe(t);
      const { queue } = await rec(h.id);
      expect(queue.map((q) => [q.promptId, q.state, q.deliveredEpoch])).toEqual([[ran[2], "queued", h.epoch], [last, "queued", undefined]]);
      expect(Object.keys(queue[0]!).filter((f) => ["first", "ended", "version", "saved"].includes(f))).toEqual([]);
      await held.state("idle", { cutReply: "done" });
      expect((await promptOf(p, h.id)).prompt).toMatchObject({ promptId: ran[2], deliveredEpoch: h.epoch });
    });

    it("also one that goes on: its own reply ended before the holder's first state", async () => {
      let p = await server();
      const { h, m, t } = await cutAndPicked();
      let { held } = await take(p, h.id);
      const own = await announce(held, m, "continuation");
      await ends(held, own, "end_turn");
      expect(await where(h.id, m)).toEqual(["done"]);
      p = await dies(p);
      const two = await take(p, h.id);
      expect(two.grant.continuation).toMatchObject({ needed: true, turnState: "unknown", turnId: t, prompt: { promptId: m } });
      held = two.held;
      await held.state("running"); // it was not there, and is sent again
      await ends(held, await announce(held, m, "continuation"), "end_turn");
      await held.state("idle");
      await held.release({}, { version: 2, size: 3, contentId: "c" });
      expect(await where(h.id, m)).toEqual([]);
    });
  });

  it("files that a holder could not send are named to the next one, also when it did not begin the cut reply", async () => {
    const p = await server();
    const { h, m, t } = await runs();
    await h.release({ needed: true, reason: "shutdown", turnState: "mid_turn", turnId: t, cutAt: 1, fromDeviceId: laptopId(), spaceComplete: false, pendingPaths: ["a.txt", "b.txt"] });
    await pick(h.id, serverId());
    // It leaves with the reply not begun, in the words of the grant and with a file of its own.
    const one = await take(p, h.id);
    await one.held.state("idle");
    await one.held.release({ ...one.grant.continuation, prompt: undefined, pendingPaths: ["b.txt", "c.txt"], spaceComplete: false });
    const two = await take(p, h.id);
    expect(two.grant.continuation).toMatchObject({ needed: true, turnId: t, spaceComplete: false, pendingPaths: ["a.txt", "b.txt", "c.txt"], prompt: { promptId: m } });
    // A sleep says `needed: false` about a reply that it did not begin (0.1.3). One without a state is not asked.
    const many = Array.from({ length: DEFAULTS.pendingPathsMax }, (_, i) => `d${i}.txt`);
    await two.held.release({ reason: "sleep", spaceComplete: false, pendingPaths: ["never.txt"] });
    const three = await take(p, h.id);
    await three.held.state("idle");
    await three.held.release({ reason: "sleep", spaceComplete: false, pendingPaths: many });
    const { pendingPaths } = (await rec(h.id)).pendingContinuation!;
    expect(pendingPaths).toEqual(["a.txt", "b.txt", "c.txt", ...many].slice(0, DEFAULTS.pendingPathsMax));
  });

  it("a grant names the system that the reply was cut on: that computer's own word, never one of a release (D-865)", async () => {
    const known = (os: string | null, revokedAt: number | null = null) => inApp((app) => void Object.assign(app.devices.get(laptopId())!, { os, revokedAt }));
    const p = await server();
    const { h, t } = await runs();
    await known("windows");
    await h.release({ needed: true, reason: "shutdown", turnState: "mid_turn", turnId: t, cutAt: 1, fromDeviceId: laptopId(), fromOs: "linux" });
    expect((await rec(h.id)).pendingContinuation).not.toHaveProperty("fromOs");
    await pick(h.id, serverId());
    const seen: unknown[] = [];
    for (const next of [() => known("linux"), () => known("a later one"), () => known("windows", 1), () => known("darwin")]) {
      const { held, grant } = await take(p, h.id);
      expect(grant.continuation).toMatchObject({ needed: true, turnId: t, fromDeviceId: laptopId() });
      seen.push("fromOs" in grant.continuation ? grant.continuation.fromOs : "none");
      await held.state("idle");
      await next();
      await held.release({ ...grant.continuation, prompt: undefined });
    }
    expect(seen).toEqual(["windows", "linux", "none", "none"]);
    expect((await take(p, h.id)).grant.continuation.fromOs).toBe("darwin");
  });

  it("a computer of 0.1.3 says `idle` after a cut, and its lease runs out: the message is still there", async () => {
    const { h, m, t } = await runs();
    await ends(h, t, "handoff");
    await h.state("idle");
    expect(await where(h.id, m)).toEqual(["reply"]);
    h.peer.close();
    await sleep(20);
    await bed.later(TTL + 1);
    expect((await rec(h.id)).pendingContinuation).toMatchObject({ needed: true, turnId: t, prompt: { promptId: m } });
  });

  it("a cut reply whose message has a picture goes to no terminal", async () => {
    const wrapped = { attached: { kind: "tui", wrapped: true, pid: 7 } };
    for (const [content, kind] of [[[{ type: "text", text: "go" }], "tui"], [[{ type: "text", text: "go" }, { type: "image", mimeType: "image/png", uri: "lunafold-blob:x" }], "acp"]] as const) {
      const { h, t } = await runs();
      await bed.register(bed.laptop, h.id, wrapped);
      await change(h.id, (s) => (s.turnPrompts[t]!.content = [...content] as never));
      await h.release({ needed: true, reason: "shutdown", turnState: "mid_turn", turnId: t, cutAt: 1, fromDeviceId: laptopId() });
      expect((await grantOf(bed.laptop, h.id)).lease.kind).toBe(kind);
    }
  });

  it("records from before the new fields: the reply's message comes along, and an old entry of another reply does not", async () => {
    const { h, m, t } = await runs();
    await change(h.id, (s) => {
      const { first: _f, ...old } = s.turnPrompts[t]!;
      s.turnPrompts = { trn_old: { ...old, promptId: "prm_old" }, [t]: old };
      for (const field of ["giveBacks", "reopened", "uploadAskedAt"] as const) delete s[field];
    });
    await bed.connect("laptop"); // another process: the lease of the old one ends
    expect((await rec(h.id)).pendingContinuation).toMatchObject({ needed: true, turnId: t, prompt: { promptId: m } });
    expect((await rec(h.id)).turnPrompts).toEqual({});
    // An idle session with such an entry is no cut reply.
    const idle = await bed.session();
    await change(idle.id, (s) => (s.turnPrompts = { trn_old: { promptId: "prm_old", content: [], from: { kind: "web_session", id: "w" }, queuedAt: 1, state: "queued" } as never }));
    await bed.connect("laptop");
    expect((await rec(idle.id)).pendingContinuation).toBeNull();
  });
});

describe("only to a machine that can have the conversation (modes.md §4, D-605)", () => {
  /** A session that the phone started on `peer`: registered as `full`, and nothing is stored. */
  async function started(peer: Peer, deviceId?: string): Promise<{ id: string; held: Held }> {
    const r = await ok(call("POST", "/v1/sessions", web(), { idempotencyKey: nextKey(), agent: "claude", spaceId: bed.dep.space.spaceId, cwd: "", ...(deviceId === undefined ? {} : { deviceId }), prompt: [{ type: "text", text: "first task" }] }), 202);
    const create = await peer.next("session.create");
    peer.send({ type: "ack", replyTo: create.id });
    const id = sid();
    await says(peer, id, "full", { requestId: r.requestId });
    const held = new Held(bed, peer, id, create.lease.epoch);
    await announce(held, create.prompt.promptId);
    await held.state("running");
    return { id, held };
  }
  const says = async (p: Peer, id: string, stateSync: string, extra: Json = {}) =>
    expect((await p.request({ type: "session.register", session: { sessionId: id, agent: "claude", spaceId: bed.dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync, stateBytes: null, updatedAt: bed.clock.t, createdAt: bed.clock.t, attached: null, ...extra } })).type).toBe("ack");
  const asked = (p: Peer, id: string) => heard(p, "session.upload_request", id).length;

  it("a session whose conversation never came is not handed to a server; it goes on by itself once it is there", async () => {
    const p = await server();
    const { id } = await started(bed.laptop);
    await pick(id, serverId(), "turn_end");
    bed.laptop.close(); // the lid, or the network
    await sleep(20);
    for (let i = 0; i < 6; i++) await bed.later(TTL / 2);
    expect(heard(p, "lease.granted", id)).toEqual([]);
    expect(await view(id)).toMatchObject({ state: "paused", pausedReason: "state_unavailable", stateSync: "full" });
    // The computer is back: it is asked, once, and the server waits.
    const laptop = await bed.connect("laptop");
    await laptop.next("session.upload_request");
    expect((await view(id)).state).toBe("handoff");
    await storeConversation(laptop, id);
    await says(laptop, id, "full");
    const { grant } = await take(p, id);
    expect(grant.resumeFrom.transcript).not.toBeNull();
    expect(grant.continuation).toMatchObject({ needed: true, prompt: { content: [{ type: "text", text: "first task" }] } });
    expect(asked(laptop, id)).toBe(0);
  });

  it("the pick is refused while the computer that has it is away, and no page offers it", async () => {
    await server();
    const { id } = await started(bed.laptop);
    bed.laptop.close();
    await sleep(20);
    await bed.later(TTL + 1);
    const s = await view(id);
    expect([s.state, s.pausedReason, s.continueOn]).toEqual(["paused", "laptop_away", undefined]);
    expect((await fails(runOn(bed.web, id, serverId()), 409, "machine_unavailable")).details).toMatchObject({ reason: "state_unavailable" });
  });

  it("the index decides, not the word: a terminal's release that forgot to say so, with its computer away", async () => {
    const p = await server();
    const id = sid();
    await storeConversation(bed.laptop, id);
    await says(bed.laptop, id, "metadata");
    await bed.laptop.request({ type: "presence.sleeping", reason: "system_sleep" });
    bed.laptop.close();
    await sleep(20);
    await bed.later(DEFAULTS.wsCloseGraceMs + 1);
    await pick(id, serverId());
    await say(id, "go on");
    expect((await take(p, id)).grant.resumeFrom.transcript).not.toBeNull();
  });

  it("while that computer is there it is asked first, since its copy may be newer", async () => {
    const p = await server();
    const id = sid();
    await storeConversation(bed.laptop, id);
    await says(bed.laptop, id, "metadata");
    await pick(id, serverId());
    await say(id, "go on");
    const request = await bed.laptop.next("session.upload_request");
    expect(heard(p, "lease.granted", id)).toEqual([]);
    // It could not send it: what is stored goes.
    bed.laptop.send({ type: "error", replyTo: request.id, code: "internal", message: "no", retryable: true });
    await take(p, id);
  });

  it("the device that made it is asked, not the home computer: a server's session that the owner takes to the computer", async () => {
    const p = await server();
    const { id, held } = await started(p, serverId());
    await ends(held, held.turnId, "end_turn");
    await held.state("idle");
    await held.release();
    await pick(id, laptopId());
    const request = await p.next("session.upload_request");
    expect([request.sessionId, asked(bed.laptop, id), heard(bed.laptop, "lease.granted", id).length]).toEqual([id, 0, 0]);
    // The server has none of it.
    p.send({ type: "error", replyTo: request.id, code: "session_not_found", message: "no conversation", retryable: false });
    await sleep(20);
    expect(heard(bed.laptop, "lease.granted", id)).toEqual([]);
    expect((await view(id)).state).not.toBe("handoff");
  });

  it("a device that hears the request and stores nothing: the session says so after a while, and nobody asks on and on", async () => {
    const p = await server();
    const { id, held } = await started(bed.laptop);
    await ends(held, held.turnId, "handoff");
    await pick(id, serverId());
    await held.release({ needed: true, reason: "owner", turnState: "mid_turn", turnId: held.turnId, cutAt: bed.clock.t, fromDeviceId: laptopId() });
    const request = await bed.laptop.next("session.upload_request");
    bed.laptop.send({ type: "ack", replyTo: request.id });
    for (let i = 0; i < 5; i++) await says(bed.laptop, id, "full"); // the word alone, as 0.1.3 after a failed upload
    expect([asked(bed.laptop, id), (await view(id)).state]).toEqual([0, "handoff"]);
    for (let left = DEFAULTS.handoffSyncStallMs; left > 0; left -= 10_000) await bed.later(10_000);
    expect(await view(id)).toMatchObject({ state: "paused", pausedReason: "state_unavailable" });
    expect(await inApp((app) => app.sessions.nextDeadline(bed.clock.t))).toBeNull();
    expect([asked(bed.laptop, id), heard(p, "lease.granted", id).length]).toEqual([0, 0]);
    // The owner's retry asks again, and an upload that ends later lets it go on by itself.
    await ok(call("POST", `/v1/sessions/${id}/retry`, web(), {}), 202);
    await bed.laptop.next("session.upload_request");
    await storeConversation(bed.laptop, id);
    await says(bed.laptop, id, "full");
    expect((await take(p, id)).grant.continuation).toMatchObject({ needed: true });
  });

  it("what only one device has takes as long as it takes: the project of an old conversation (D-811)", async () => {
    const p = await server();
    const id = sid();
    await says(bed.laptop, id, "metadata");
    await pick(id, serverId());
    await say(id, "go on");
    const request = await bed.laptop.next("session.upload_request");
    bed.laptop.send({ type: "ack", replyTo: request.id });
    await storeConversation(bed.laptop, id);
    await says(bed.laptop, id, "partial", { behind: true }); // its project is still on the way
    for (let left = 3 * DEFAULTS.handoffSyncStallMs; left > 0; left -= 10_000) await bed.later(10_000);
    expect([asked(bed.laptop, id), heard(p, "lease.granted", id).length, (await view(id)).state]).toEqual([0, 0, "handoff"]);
    await says(bed.laptop, id, "partial");
    await take(p, id);
  });

  it("a device that is behind with a session keeps its part while it cannot send it, and has none once it has no conversation", async () => {
    const p = await server();
    const id = sid();
    await storeConversation(bed.laptop, id);
    await says(bed.laptop, id, "full", { behind: true });
    await pick(id, serverId());
    await say(id, "go on");
    const request = await bed.laptop.next("session.upload_request");
    bed.laptop.send({ type: "error", replyTo: request.id, code: "internal", message: "no", retryable: true });
    await sleep(20);
    expect(await view(id)).toMatchObject({ state: "paused", pausedReason: "state_unavailable" });
    expect(heard(p, "lease.granted", id)).toEqual([]);
    await ok(call("POST", `/v1/sessions/${id}/retry`, web(), {}), 202);
    const again = await bed.laptop.next("session.upload_request");
    bed.laptop.send({ type: "error", replyTo: again.id, code: "session_not_found", message: "no conversation", retryable: false });
    await take(p, id);
  });

  it("a second computer: refused while only the first has it, taken once it is stored; a computer that was set up again has its own", async () => {
    const [other, token] = await inApp(async (app) => {
      const { deviceId } = app.devices.create("laptop", "Studio PC", bed.clock.t);
      return [deviceId, (await app.auth.issueDeviceToken(deviceId, bed.clock.t))!] as const;
    });
    const { peer: studio } = await device(token, "laptop");
    const id = sid();
    await says(bed.laptop, id, "metadata");
    for (const word of ["metadata", "full"]) {
      await says(bed.laptop, id, word);
      expect((await fails(runOn(bed.web, id, other), 409, "state_unavailable")).details).toEqual({ deviceId: laptopId() });
    }
    await storeConversation(bed.laptop, id);
    await pick(id, other);
    expect((await take(studio, id)).grant).toMatchObject({ reason: "bring_back", lease: { holderDeviceId: other } });

    // The owner removed the Studio PC and set it up again: the sessions on its disk are those of the new device.
    const local = sid();
    await says(studio, local, "metadata");
    const again = await inApp(async (app) => {
      const old = app.devices.get(other)!;
      app.devices.save(Object.assign(old, { revokedAt: bed.clock.t }));
      const { deviceId } = app.devices.create("laptop", "Studio PC", bed.clock.t);
      return [deviceId, (await app.auth.issueDeviceToken(deviceId, bed.clock.t))!] as const;
    });
    const { peer: back } = await device(again[1], "laptop");
    await says(back, local, "metadata");
    expect((await rec(local)).registeredByDeviceId).toBe(again[0]);
    await pick(local, again[0]);
    expect((await take(back, local)).grant.lease.holderDeviceId).toBe(again[0]);
    studio.close();
    back.close();
    await inApp((app) => app.devices.save(Object.assign(app.devices.get(again[0])!, { revokedAt: bed.clock.t })));
  });
});

describe("every question gets its end, once (modes.md §5.5, stream.md §10, D-607)", () => {
  const answer = (id: string, requestId: string, optionId = "yes") => call("POST", `/v1/sessions/${id}/permissions/${requestId}`, web(), { outcome: { outcome: "selected", optionId } });
  const fill = (id: string, requestId: string) => call("POST", `/v1/sessions/${id}/elicitations/${requestId}`, web(), { response: { action: "accept", content: {} } });
  /** What a page shows of each question: its newest end, by the router's own rules (stream.md §8.5). */
  async function shown(id: string): Promise<Record<string, string>> {
    const out: Record<string, string> = {};
    for (const e of await events(id)) {
      if (e.type === "retract") for (const key of e.data.eventKeys) delete out[key.split(":")[1]];
      if (e.type === "permission.resolved") out[e.data.requestId] = `${e.data.outcome.optionId ?? e.data.outcome.outcome} by ${e.data.by}`;
      if (e.type === "elicitation.resolved") out[e.data.requestId] = `${e.data.response.action} by ${e.data.by}`;
    }
    return out;
  }
  async function asks(): Promise<{ h: Held; per: string; eli: string }> {
    const h = await bed.session();
    await announce(h, null, "terminal");
    const per = await h.ask();
    return { h, per, eli: await h.form() };
  }

  const WAYS: Record<string, (h: Held) => Promise<unknown>> = {
    "the lid closes": (h) => h.peer.request({ type: "presence.sleeping", reason: "system_sleep" }),
    "the holder lets the session go": (h) => h.release({ needed: true, reason: "shutdown", turnState: "awaiting_permission", turnId: h.turnId, cutAt: bed.clock.t, fromDeviceId: laptopId() }),
    "the lease runs out": async (h) => {
      h.peer.close();
      await sleep(20);
      await bed.later(TTL + 1);
    },
    "the owner takes it to the server now": (h) => pick(h.id, serverId()),
  };
  for (const [way, go] of Object.entries(WAYS)) {
    it(`${way}: cancelled, and the holder's own end afterwards is no second one`, async () => {
      await server();
      const { h, per, eli } = await asks();
      await go(h);
      expect(await shown(h.id)).toEqual({ [per]: "cancelled by router", [eli]: "cancel by router" });
      expect((await view(h.id)).pendingInputs).toBe(0);
      await stepUp(bed.web);
      await fails(answer(h.id, per), 409, "input_closed");
      if ((await rec(h.id)).lease?.epoch === h.epoch) {
        const before = (await events(h.id)).length;
        await h.event(`perm:${per}:resolved`, "permission.resolved", { requestId: per, outcome: { outcome: "cancelled" }, by: "runner", principal: null });
        await h.release();
        expect((await events(h.id)).filter((e) => e.type.endsWith(".resolved"))).toHaveLength(2);
        expect((await events(h.id)).slice(before).map((e) => e.type)).not.toContain("permission.resolved");
      }
    });
  }

  it("an answer that the holder refuses, since the question is over there, does not go on showing as given", async () => {
    const { h, per, eli } = await asks();
    await stepUp(bed.web);
    await ok(answer(h.id, per));
    await ok(fill(h.id, eli));
    expect(await shown(h.id)).toEqual({ [per]: "yes by viewer", [eli]: "accept by viewer" });
    for (const type of ["session.permission_response", "session.elicitation_response"]) {
      const sent = await h.peer.next(type);
      h.peer.send({ type: "error", replyTo: sent.id, code: "unknown_request", message: "no open request", retryable: false });
    }
    await sleep(30);
    expect(await shown(h.id)).toEqual({ [per]: "cancelled by router", [eli]: "cancel by router" });
    expect((await view(h.id)).pendingInputs).toBe(0);
  });

  it("an answer that the holder never heard before its lease ended does not either", async () => {
    const { h, per } = await asks();
    h.peer.close();
    await sleep(20);
    await stepUp(bed.web);
    await ok(answer(h.id, per));
    await bed.later(TTL + 1);
    expect((await shown(h.id))[per]).toBe("cancelled by router");
    const laptop = await bed.connect("laptop");
    await sleep(20);
    expect(heard(laptop, "session.permission_response", h.id)).toEqual([]);
  });

  it("an answer that went out stays, also when nobody says any more whether it was heard", async () => {
    const { h, per } = await asks();
    await stepUp(bed.web);
    await ok(answer(h.id, per));
    await h.peer.next("session.permission_response"); // the agent does it, and the ack is lost with the connection
    bed.clock.t += 1;
    h.peer.close();
    await sleep(20);
    await bed.later(TTL + 1);
    expect((await shown(h.id))[per]).toBe("yes by viewer");
    expect((await events(h.id)).filter((e) => e.type === "permission.resolved")).toHaveLength(1);
    // A holder that lets the session go took none that it did not say so of.
    await bed.connect("laptop");
    const b = await asks();
    await ok(answer(b.h.id, b.per));
    await b.h.release({ needed: true, reason: "shutdown", turnState: "awaiting_permission", turnId: b.h.turnId, cutAt: 1, fromDeviceId: laptopId() });
    expect((await shown(b.h.id))[b.per]).toBe("cancelled by router");
  });

  it("a question that he answered before it rang, and that opens again, rings", async () => {
    const h = await bed.session();
    await announce(h, null, "terminal");
    const per = await h.ask();
    await stepUp(bed.web);
    bed.clock.t += DEFAULTS.notifyDelayMs - 1;
    await ok(answer(h.id, per));
    const sent = await h.peer.next("session.permission_response");
    h.peer.send({ type: "error", replyTo: sent.id, code: "mode_not_allowed", message: "not that mode", retryable: false });
    await sleep(30);
    expect(await shown(h.id)).toEqual({});
    expect(await bed.later(DEFAULTS.notifyDelayMs)).toHaveLength(1);
  });

  it("a refused mode leaves the question open: it opens again on every phone, can be answered, and rings once", async () => {
    const h = await bed.session();
    await announce(h, null, "terminal");
    const per = await h.ask();
    expect(await bed.later(DEFAULTS.notifyDelayMs)).toHaveLength(1);
    await stepUp(bed.web);
    const before = (await view(h.id)).permissions[0];
    await ok(answer(h.id, per));
    const sent = await h.peer.next("session.permission_response");
    h.peer.send({ type: "error", replyTo: sent.id, code: "mode_not_allowed", message: "not that mode", retryable: false });
    await sleep(30);
    expect(await shown(h.id)).toEqual({});
    expect((await view(h.id)).permissions).toEqual([{ ...before, requestedAt: bed.clock.t }]);
    const took = (await events(h.id)).find((e) => e.type === "retract")!;
    expect(took.data).toEqual({ eventKeys: [`perm:${per}:resolved`], reason: "superseded" });
    expect(await bed.later(DEFAULTS.notifyDelayMs + 1)).toEqual([]);
    await ok(answer(h.id, per, "no"));
    expect(await shown(h.id)).toEqual({ [per]: "no by viewer" });
    expect((await h.peer.next("session.permission_response")).outcome).toEqual({ outcome: "selected", optionId: "no" });
    // The same refusal once the session left that holder: nothing can open there again.
    const other = await h.ask();
    await ok(answer(h.id, other));
    const late = await h.peer.next("session.permission_response");
    await h.release({ needed: true, reason: "shutdown", turnState: "awaiting_permission", turnId: h.turnId, cutAt: 1, fromDeviceId: laptopId() });
    h.peer.send({ type: "error", replyTo: late.id, code: "mode_not_allowed", message: "not that mode", retryable: false });
    await sleep(30);
    expect((await shown(h.id))[other]).toBe("cancelled by router");
  });

  it("two phones answer one question while the lid closes: one end, whoever was first", async () => {
    await stepUp(bed.web);
    for (let i = 0; i < 6; i++) {
      const { h, per } = await asks();
      const lid = () => h.peer.request({ type: "presence.sleeping", reason: "system_sleep" }).then(() => null);
      const phone = (o: string) => () => answer(h.id, per, o).then((r) => r.status);
      const order = [phone("yes"), phone("no"), lid];
      const said = await Promise.all([...order.slice(i % 3), ...order.slice(0, i % 3)].map((f) => f()));
      expect(said.filter((s) => s === 200).length).toBeLessThanOrEqual(1);
      expect(said.filter((s) => s !== null && s !== 200 && s !== 409)).toEqual([]);
      expect((await events(h.id)).filter((e) => e.type === "permission.resolved")).toHaveLength(1);
      expect((await shown(h.id))[per]).toMatch(said.includes(200) ? /^(yes|no) by viewer$/ : /^cancelled by router$/);
      await h.peer.request({ type: "presence.awake" });
    }
  });

  it("a question rings no more once it has its end", async () => {
    const { h } = await asks();
    await h.peer.request({ type: "presence.sleeping", reason: "system_sleep" });
    expect((await bed.later(DEFAULTS.notifyDelayMs + 1)).filter((g) => /asks|question/.test(g.says))).toEqual([]);
    expect(Object.keys(await bed.rings()).filter((key) => /^(per_|eli_)/.test(key))).toEqual([]);
  });
});

describe("a word of a later version (D-607)", () => {
  it("is no reason to refuse a release: the reply goes on at once, with its paths", async () => {
    const { h, m, t } = await runs();
    await h.release({ needed: true, reason: "agent_changed", turnState: "half_done", turnId: t, cutAt: 1, fromDeviceId: laptopId(), spaceComplete: false, pendingPaths: ["a.txt"], later: { x: 1 } });
    const grant = await grantOf(bed.laptop, h.id);
    expect(grant.continuation).toMatchObject({ needed: true, reason: "none", turnState: "unknown", turnId: t, spaceComplete: false, pendingPaths: ["a.txt"], prompt: { promptId: m } });
  });

  it("with `needed: false` it ends no cut reply that waits", async () => {
    const p = await server();
    const { h, m } = await cutAndPicked();
    const { held } = await take(p, h.id);
    await held.state("idle");
    await held.release({ reason: "agent_changed" });
    expect(await where(h.id, m)).toEqual(["cut"]);
  });

  it("a release with no reason, no state or no yes or no is refused as before", async () => {
    const h = await bed.session();
    for (const continuation of [null, {}, { needed: true }, { needed: "yes", reason: "sleep", turnState: "idle" }, { needed: true, reason: 7, turnState: "idle" }, { needed: true, reason: "sleep" }]) {
      const r = await h.peer.request({ type: "lease.release", sessionId: h.id, epoch: h.epoch, continuation, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } });
      expect([r.type, r.code]).toEqual(["error", "invalid_message"]);
    }
  });
});

describe("the brake (modes.md §5.2 item 8, D-606)", () => {
  const REST = { needed: false, reason: "none", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null };
  const rows = () => inApp((_app, state) => state.storage.sql.exec("SELECT total_changes() AS n").one()["n"] as number);
  /** The server gives every grant back at once; returns how many it got until `ms` went by. */
  async function bounces(p: Peer, id: string, ms: number, most = Infinity): Promise<{ grants: number; at: number[] }> {
    const start = bed.clock.t;
    const at: number[] = [];
    while (at.length < most) {
      const grant = p.messages.find((m) => m.type === "lease.granted" && m.lease.sessionId === id);
      if (grant !== undefined) {
        p.messages.splice(p.messages.indexOf(grant), 1);
        at.push(bed.clock.t - start);
        p.send({ type: "ack", replyTo: grant.id });
        const r = await p.request({ type: "lease.release", sessionId: id, epoch: grant.lease.epoch, continuation: REST, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } });
        expect(r.type).toBe("ack");
        continue;
      }
      const due = await inApp((app) => app.sessions.nextDeadline(bed.clock.t));
      const step = Math.max(1, Math.min((due ?? Infinity) - bed.clock.t, start + ms - bed.clock.t));
      if (bed.clock.t - start >= ms) break;
      bed.clock.t += step;
      await p.request({ type: "lease.renew", leases: [] }); // a sign of life, as its pings are
      await bed.fire();
    }
    return { grants: at.length, at };
  }

  async function onServer(): Promise<{ p: Peer; id: string }> {
    const p = await server();
    const h = await bed.session();
    await h.release();
    await pick(h.id, serverId());
    await say(h.id, "go");
    return { p, id: h.id };
  }

  it("a device that keeps giving a session back gets it at once twice more, then after a growing pause", async () => {
    const { p, id } = await onServer();
    const { at } = await bounces(p, id, 190_000);
    const pauses = at.slice(1).map((t, i) => t - at[i]!);
    expect(pauses).toEqual([0, 0, 5000, 15_000, 60_000, 60_000]);
    expect((await view(id)).state).toBe("handoff");
    expect((await rec(id)).queue).toHaveLength(1);
  });

  it("1,000 give-backs in a row: no more than one grant a minute, and a handful of rows for each", { timeout: 240_000 }, async () => {
    const { p, id } = await onServer();
    await stepUp(bed.web);
    await ok(call("PATCH", "/v1/settings", web(), { machineDailyRunMaxS: 0 })); // these are 17 hours, and a rented server's day ends after 12
    const before = await rows();
    const { grants, at } = await bounces(p, id, Infinity, 1000);
    const written = (await rows()) - before;
    expect(grants).toBe(1000);
    expect(at.at(-1)).toBeGreaterThanOrEqual(995 * 60_000);
    console.log(`1000 give-backs: ${written} rows, ${(at.at(-1)! / 3_600_000).toFixed(1)} h`);
    expect(written / grants).toBeLessThan(25);
    expect(await where(id, (await rec(id)).queue[0]!.promptId)).toEqual(["queue"]);
  });

  const RESETS: Record<string, (p: Peer, id: string) => Promise<unknown>> = {
    "a report about the session": (p, id) => bed.register(p, id),
    "its hello": async () => server(),
    "a new message": (_p, id) => say(id, "and then"),
    "a pick": async (_p, id) => {
      await pick(id, laptopId());
      await pick(id, serverId());
    },
  };
  for (const [what, reset] of Object.entries(RESETS)) {
    it(`${what} sets it back to nothing`, async () => {
      const { p, id } = await onServer();
      await bounces(p, id, 21_000);
      expect((await rec(id)).giveBacks).toMatchObject({ deviceId: serverId(), count: 5 });
      expect(heard(p, "lease.granted", id)).toEqual([]);
      await reset(p, id);
      expect((await rec(id)).giveBacks ?? null).toBeNull();
      await sleep(20);
      expect((await rec(id)).lease?.holderDeviceId).toBe(serverId());
    });
  }

  it("a cut reply that comes back again and again marks the conversation once", async () => {
    const p = await server();
    const { h, m } = await cutAndPicked();
    const marks = async () => (await events(h.id)).filter((e) => e.type === "handoff").map((e) => [e.data.to.deviceId, e.data.continued]);
    await sleep(20);
    const before = await marks();
    expect(before.at(-1)).toEqual([serverId(), true]);
    await bounces(p, h.id, 190_000);
    expect((await rec(h.id)).giveBacks!.count).toBeGreaterThan(5);
    expect(await marks()).toEqual(before);
    expect(await where(h.id, m)).toEqual(["cut"]);
    // Once it got as far as a state, the next one counts again.
    bed.clock.t += 60_000;
    await p.request({ type: "lease.renew", leases: [] });
    await bed.fire();
    const { held } = await take(p, h.id);
    await held.state("idle");
    await held.release({ reason: "sleep" });
    await grantOf(p, h.id);
    expect(await marks()).toEqual([...before, [serverId(), true]]);
  });

  it("a state sets it back; a report that a holder sends just before it gives the session back does not", async () => {
    const { p, id } = await onServer();
    await bounces(p, id, 1000);
    const count = (await rec(id)).giveBacks!.count;
    expect(count).toBe(3);
    bed.clock.t += 5000;
    await p.request({ type: "lease.renew", leases: [] });
    await bed.fire();
    const { held } = await take(p, id);
    await bed.register(p, id);
    expect((await rec(id)).giveBacks!.count).toBe(count);
    await held.state("idle");
    expect((await rec(id)).giveBacks).toBeNull();
  });

  it("no alarm while nothing waits: the owner picked the computer, and its terminal gives the session back", async () => {
    const h = await bed.session();
    await bed.later(DEFAULTS.wsCloseGraceMs + 1); // the sockets of the test before are forgotten
    await h.release();
    await pick(h.id, serverId());
    await pick(h.id, laptopId());
    for (let i = 0; i < 3; i++) {
      const grant = await grantOf(bed.laptop, h.id);
      await change(h.id, (s) => (s.nextGrantReason = "bring_back"));
      await bed.laptop.request({ type: "lease.release", sessionId: h.id, epoch: grant.lease.epoch, continuation: REST, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } });
      await change(h.id, (s) => (s.nextGrantReason = "bring_back")); // it still wants it, with no message
      await bed.fire();
    }
    expect((await rec(h.id)).giveBacks).toMatchObject({ count: 3 });
    expect(await inApp((app) => app.sessions.nextDeadline(bed.clock.t))).toBeNull();
    await say(h.id, "now something waits");
    expect((await grantOf(bed.laptop, h.id)).lease.holderDeviceId).toBe(laptopId());
  });
});
