// Another agent goes on with a conversation (handoff.md §13, files-api.md §10.10, D-739): the old session stays the current one
// until the new agent has answered, whatever cuts the change and whenever the hub's object starts again. One hub for the
// file, with a clock that only the test moves.
import { evictDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS, HANDOVER_START } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { SessionRec } from "../src/control/sessions/model.ts";
import { call, copyOf, fails, key, ok, runOn, sleep, stepUp, storeConversation, viewer, type Json, type Peer } from "./helpers/client.ts";
import { Held, inApp, PushBed } from "./helpers/push.ts";
import { expectFits } from "./helpers/schema.ts";

const bed = new PushBed();
const CAN = ["acp", "agent_mode", "owner_yes", "agents"];
const ready = (agent: string, more: Json = {}): Json => ({ agent, kind: "subscription", ok: true, state: "ready", modes: [{ id: "ask", name: "Ask" }, { id: "all", name: "All" }], phoneModes: ["ask"], ...more });
const claude = { agent: "claude", kind: "subscription", ok: true, state: "ready" };
const agents = (...more: Json[]) => ({ capabilities: CAN, agents: [claude, ...more] });
const both = agents(ready("goose"), ready("cline"));
const web = () => ({ cookie: bed.web.cookie });
let n = 0;
const nextKey = () => key(700_000 + ++n);

const say = async (id: string, text: string): Promise<string> =>
  (await ok(call("POST", `/v1/sessions/${id}/prompt`, web(), { idempotencyKey: nextKey(), content: [{ type: "text", text }] }), 202)).prompt.promptId;
const change = (id: string, agent: string, more: Json = {}) => call("POST", `/v1/sessions/${id}/agent`, web(), { idempotencyKey: nextKey(), agent, when: "turn_end", ...more });
const words = (text: string) => ({ prompt: [{ type: "text", text }] });
const giveUp = (id: string) => call("POST", `/v1/sessions/${id}/agent/cancel`, web(), {});
const view = (id: string): Promise<Json> => ok(call("GET", `/v1/sessions/${id}`, web()));
const list = async (): Promise<Json[]> => (await ok(call("GET", "/v1/sessions", web()))).sessions;
const rec = (id: string): Promise<SessionRec> => inApp((app) => structuredClone(app.sessions.get(id)!));
/** What a person sees: the sessions that nobody goes on with. */
const seen = async () => (await list()).filter((s) => s.continuedBy === undefined).map((s) => s.sessionId);

/** The hub's object is gone from memory and starts again; the sockets stay open. */
async function evict(): Promise<void> {
  await evictDurableObject(env.CONTROL.getByName("control"));
  await bed.restart();
}

const got = (p: Peer, type: string, id: string) => p.wait((m) => m.type === type && (m.sessionId ?? m.lease?.sessionId) === id, `${type} for ${id}`);
const ack = (p: Peer, m: Json) => p.send({ type: "ack", replyTo: m.id });
const createOf = (p: Peer, agent: string) => p.wait((m) => m.type === "session.create" && m.agent === agent, `session.create of ${agent}`);
const none = async (p: Peer, type: string) => {
  await sleep(50);
  expect(p.messages.filter((m) => m.type === type)).toEqual([]);
};

/** The old agent lets go. */
async function letsGo(h: Held, p = bed.laptop): Promise<void> {
  ack(p, await got(p, "lease.revoke", h.id));
  await releases(h);
}
const version = (id: string) => inApp((app) => app.sessions.transcript(app.sessions.get(id)!)!.version);
/** With what is stored of the conversation, as after its flush. */
const releases = async (h: Held, continuation: Json = {}, spaceSeqs: Json = {}) => h.release(continuation, (await inApp((app) => app.sessions.transcript(app.sessions.get(h.id)!))) as Json, spaceSeqs);

/** The new agent starts: its session is there, and it said nothing yet. `early`: the device named that session as its own before. */
async function begins(msg: Json, p = bed.laptop, early = false): Promise<Held> {
  expectFits(msg.handoverFrom, "HandoverFrom", "stream.json");
  ack(p, msg);
  const sessionId = `a9e17000-0000-4000-8000-${String(++n).padStart(12, "0")}`;
  const at = bed.clock.t;
  const session = { sessionId, agent: msg.agent, spaceId: msg.spaceId, cwd: msg.cwd, title: null, kind: "acp", stateSync: "metadata", stateBytes: null, updatedAt: at, createdAt: at, attached: null, requestId: msg.requestId };
  if (early) expect((await p.request({ type: "session.register", session: { ...session, requestId: undefined } })).type).toBe("ack");
  expect((await p.request({ type: "session.register", session })).type).toBe("ack");
  const h = new Held(bed, p, sessionId, msg.lease.epoch);
  if (msg.prompt !== null) await h.start(0, { promptId: msg.prompt.promptId, source: "viewer" });
  return h;
}

/** One change that works, from an idle session. */
async function changed(h: Held, agent: string, text = "go on"): Promise<Held> {
  await ok(change(h.id, agent, words(text)), 202);
  await letsGo(h);
  const next = await begins(await createOf(bed.laptop, agent));
  await next.text("Here I am.");
  await storeConversation(bed.laptop, next.id, "{}\n", undefined, agent);
  return next;
}

/** The queue is delivered to `h`, and the text of each message comes back, in order. */
async function hears(h: Held, count: number): Promise<string[]> {
  const out: string[] = [];
  for (let i = 0; i < count; i++) {
    const m = await got(h.peer, "session.prompt", h.id);
    ack(h.peer, m);
    out.push(m.prompt.content[0].text);
    await h.start(0, { promptId: m.prompt.promptId, source: "viewer" });
    await h.end();
  }
  return out;
}

/** The old session is as it was before the change: the one a person sees, and its agent gets the messages that wait, in order. */
async function asBefore(id: string, texts: string[], p = bed.laptop): Promise<Held> {
  expect(await seen()).toEqual([id]);
  const grant = await got(p, "lease.granted", id);
  ack(p, grant);
  const h = new Held(bed, p, id, grant.lease.epoch);
  await h.state("idle");
  expect(await hears(h, texts.length)).toEqual(texts);
  expect((await view(id)).queueLength).toBe(0);
  return h;
}

beforeAll(async () => {
  await bed.open();
  await stepUp(bed.web);
  for (const kind of ["goose", "cline"]) await ok(call("POST", "/v1/agents", web(), { kind }));
});
afterAll(() => bed.close());
beforeEach(async () => {
  await bed.clean();
  await bed.connect("laptop", both);
});

describe("a change that works", () => {
  for (const restarts of [false, true]) {
    it(`Claude to Goose to Cline and back: one session, and no message is lost or said twice${restarts ? ", with a restart after each step" : ""}`, async () => {
      const step = async () => (restarts ? evict() : undefined);
      const first = await bed.session();
      await ok(call("PATCH", `/v1/sessions/${first.id}`, web(), { title: "The shop", pinned: true }));
      await first.start();
      const page = await viewer(bed.web.cookie, ["sessions"]);
      await say(first.id, "two");
      const { session } = await ok(change(first.id, "goose", words("one")), 202);
      expect(session, "the old agent works on, and he can stop it").toMatchObject({ sessionId: first.id, state: "running", agentChange: { agent: "goose", state: "waiting" } });
      await step();
      const revoke = await got(bed.laptop, "lease.revoke", first.id);
      expect(revoke, "nothing moves: the project stays where it is").toMatchObject({ reason: "stop", when: "turn_end", agent: "goose" });
      await first.end();
      await step();
      await none(bed.laptop, "session.create");
      expect((await view(first.id)).state).toBe("handoff");
      await releases(first);
      await step();
      const msg = await createOf(bed.laptop, "goose");
      expect(msg).toMatchObject({ agentModeId: "ask", prompt: { content: [{ text: "one" }] }, handoverFrom: { agent: "claude", sessionId: first.id, transcript: { version: await version(first.id) } } });
      expect([msg.handoverFrom.cut, msg.handoverFrom.earlier]).toEqual([undefined, undefined]);
      await step();
      const goose = await begins(msg);
      await step();
      await say(first.id, "three");
      expect(await seen(), "nobody answered yet").toEqual([first.id]);
      expect(await view(first.id)).toMatchObject({ state: "handoff", queueLength: 2, agentChange: { state: "starting" } });
      expect(await list()).toHaveLength(1);
      await goose.text("Hello.");
      await step();
      expect(await seen()).toEqual([goose.id]);
      const now = await view(goose.id);
      expect(now).toMatchObject({ agent: "goose", state: "running", title: "The shop", pinned: true, conversationId: first.id, continues: first.id, queueLength: 2 });
      const old = await view(first.id);
      expect(old).toMatchObject({ state: "idle", continuedBy: goose.id, conversationId: first.id, queueLength: 0, lease: null });
      expect(old.agentChange).toBeUndefined();
      await page.peer.wait((m) => m.type === "sessions.changed" && m.sessions.some((s: Json) => s.sessionId === first.id && s.continuedBy === goose.id), "the page hears of it");
      page.peer.close();
      await goose.end();
      expect(await hears(goose, 2)).toEqual(["two", "three"]);

      const cline = await (async () => {
        await ok(change(goose.id, "cline"), 202);
        await step();
        await storeConversation(bed.laptop, goose.id, "{}\n", undefined, "goose");
        await letsGo(goose);
        await step();
        const m = await createOf(bed.laptop, "cline");
        expect(m).toMatchObject({ prompt: null, handoverFrom: { agent: "goose", sessionId: goose.id, earlier: [{ agent: "claude", sessionId: first.id, transcript: { version: await version(first.id) } }] } });
        const h = await begins(m);
        await h.start();
        await step();
        await h.text("On it.");
        await h.end();
        return h;
      })();
      await storeConversation(bed.laptop, cline.id, "{}\n", undefined, "cline");
      await ok(change(cline.id, "claude", words("back")), 202);
      await letsGo(cline);
      const m = await createOf(bed.laptop, "claude");
      expect(m).toMatchObject({ agentModeId: "default", handoverFrom: { agent: "cline", earlier: [{ sessionId: first.id }, { sessionId: goose.id }] } });
      const last = await begins(m);
      await step();
      await last.text("Back.");
      expect(await seen()).toEqual([last.id]);
      expect(last.id, "a session of its own, with all that was said").not.toBe(first.id);
      expect(await view(last.id)).toMatchObject({ title: "The shop", conversationId: first.id });
      expect(await list(), "an old page sees all of them, and can read each").toHaveLength(4);
      for (const id of [first.id, goose.id, cline.id]) expect((await ok(call("GET", `/v1/sessions/${id}/events`, web()))).events.length).toBeGreaterThan(0);
    });
  }

  it("what counts as an answer: words, a thought, a tool call, a question, and a reply that ends well; a start does not", async () => {
    const live = (h: Held, sessionUpdate: string) =>
      bed.laptop.send({ type: "session.ephemeral", sessionId: h.id, epoch: h.epoch, events: [{ n: 1, ts: bed.clock.t, update: { sessionUpdate, content: { type: "text", text: "H" } } }] });
    const ways: Record<string, (h: Held) => Promise<unknown>> = {
      words: (h) => h.text("Hi."),
      thought: (h) => h.event("think:1", "acp.update", { update: { sessionUpdate: "agent_thought_chunk", content: { type: "text", text: "hm" } }, source: "transcript", promptId: null, recordUuid: null, truncated: null }),
      tool: (h) => h.event("tool:1", "acp.update", { update: { sessionUpdate: "tool_call", toolCallId: "t", title: "ls" }, source: "runner", promptId: null, recordUuid: null, truncated: null }),
      permission: (h) => h.ask(),
      question: (h) => h.form(),
      end: (h) => h.end(),
      live: async (h) => live(h, "agent_message_chunk"),
    };
    for (const [name, way] of Object.entries(ways)) {
      const old = await bed.session();
      await ok(change(old.id, "goose", words("go")), 202);
      await letsGo(old);
      const h = await begins(await createOf(bed.laptop, "goose"));
      const prompt = (await rec(old.id)).changing!.prompt!;
      await h.event(`msg:${prompt.promptId}:0`, "acp.update", copyOf(prompt.promptId));
      expect((await view(old.id)).continuedBy, `${name}: his own message is none`).toBeUndefined();
      await way(h);
      for (let i = 0; (await rec(old.id)).continuedBy === undefined && i < 200; i++) await sleep(10);
      expect((await view(old.id)).continuedBy, name).toBe(h.id);
      await inApp((app) => app.run(() => [old.id, h.id].forEach((id) => app.sessions.remove(id))));
    }
  });

  it("`now` stops the reply, and nobody goes on with it: the new agent hears that it was cut", async () => {
    const old = await bed.session();
    const promptId = await say(old.id, "long work");
    ack(bed.laptop, await got(bed.laptop, "session.prompt", old.id));
    await old.start(0, { promptId, source: "viewer" });
    await ok(change(old.id, "goose", { when: "now", ...words("do it like this") }), 202);
    expect((await got(bed.laptop, "session.cancel", old.id)).reason).toBe("owner");
    ack(bed.laptop, await got(bed.laptop, "lease.revoke", old.id));
    await old.event(`msg:${promptId}:0`, "acp.update", copyOf(promptId));
    await releases(old, { needed: true, reason: "owner", turnState: "mid_turn", turnId: old.turnId });
    const msg = await createOf(bed.laptop, "goose");
    expect(msg.handoverFrom.cut).toBe(true);
    const next = await begins(msg);
    await next.text("Yes.");
    await next.end();
    expect(await view(next.id)).toMatchObject({ queueLength: 0, state: "idle" });
    await none(bed.laptop, "session.prompt");
  });

  it("the computer names the new session as its own before it answers the request: it is the change's all the same (D-986)", async () => {
    const old = await bed.session();
    await ok(change(old.id, "goose", words("go on")), 202);
    await letsGo(old);
    const next = await begins(await createOf(bed.laptop, "goose"), bed.laptop, true);
    expect(await seen(), "nobody sees the new one before its agent has answered").toEqual([old.id]);
    await next.text("Here I am.");
    expect(await seen()).toEqual([next.id]);
    expect((await view(old.id)).continuedBy).toBe(next.id);
  });

  it("a change that he gave up: its session comes late, and the computer named it before. Nobody sees it (D-986)", async () => {
    const old = await bed.session();
    await ok(change(old.id, "goose", words("go on")), 202);
    await letsGo(old);
    const msg = await createOf(bed.laptop, "goose");
    await ok(giveUp(old.id), 202);
    await begins({ ...msg, prompt: null }, bed.laptop, true);
    expect(await seen()).toEqual([old.id]);
  });

  it("starts in the owner's mode for new sessions only when he answers in it: his tap here was no passkey", async () => {
    const ids = ["ask", "plan", "code"]; // of this agent nobody knows whether it asks in `code`
    for (const [own, starts] of [["plan", "plan"], ["code", "ask"], ["gone", "ask"]] as const) {
      await bed.clean();
      await bed.connect("laptop", agents(ready("cline", { modes: ids.map((id) => ({ id, name: id })), phoneModes: ids })));
      await inApp((app) => app.updateSettings({ newSessionModes: { cline: own } }, bed.clock.t));
      const h = await bed.session();
      await ok(change(h.id, "cline"), 202);
      await letsGo(h);
      expect((await createOf(bed.laptop, "cline")).agentModeId, own).toBe(starts);
    }
    await inApp((app) => app.updateSettings({ newSessionModes: {} }, bed.clock.t));
  });

  it("a message whose delivery nobody knows of goes along only when the old conversation lacks it", async () => {
    const old = await bed.session();
    const [has, lacks] = [await say(old.id, "it has this one"), await say(old.id, "it lacks this one")];
    await old.event(`msg:${has}:0`, "acp.update", copyOf(has));
    await releases(old);
    await inApp((app) => {
      const s = app.sessions.get(old.id)!;
      for (const q of s.queue) Object.assign(q, { state: "queued", deliveredEpoch: s.epoch, deliveredAt: bed.clock.t });
      app.sessions.store.save(s);
    });
    const grant = bed.laptop.messages.find((m) => m.type === "lease.granted");
    if (grant !== undefined) ack(bed.laptop, grant);
    await ok(change(old.id, "goose", words("go")), 202);
    if (grant !== undefined) await releases(new Held(bed, bed.laptop, old.id, grant.lease.epoch));
    const next = await begins(await createOf(bed.laptop, "goose"));
    await next.text("Hi.");
    await next.end();
    expect(await hears(next, 1)).toEqual(["it lacks this one"]);
    expect((await rec(next.id)).queue).toEqual([]);
    expect([has, lacks]).toHaveLength(2);
  });
});

describe("a change that fails, or that the owner gives up", () => {
  const error = (code: string) => ({ code, message: "sk-secret-of-the-agent /Users/me", retryable: false });
  const failed = (requestId: string, code: string) => bed.laptop.request({ type: "session.create_failed", requestId, error: error(code) });
  /** What happens once `session.create` is there, and the code that the page gets; null: the owner gave it up. */
  const cuts: Record<string, [string | null, (msg: Json, old: Held) => Promise<Held | void>]> = {
    "its program is gone": ["agent_install_failed", async (msg) => (ack(bed.laptop, msg), void (await failed(msg.requestId, "agent_install_failed")))],
    "it is signed out": ["agent_not_signed_in", async (msg) => (ack(bed.laptop, msg), void (await failed(msg.requestId, "agent_auth_missing")))],
    "it was signed out in the middle": ["agent_not_signed_in", async (msg) => { const h = await begins(msg); await h.end("error", "agent_auth_failed"); return h; }],
    "its account is empty": ["internal", async (msg) => { const h = await begins(msg); await h.end("error", "no_money_left"); return h; }],
    "it crashed": ["agent_crashed", async (msg) => { const h = await begins(msg); await h.event("sys:1", "session.error", { error: error("agent_crashed") }); return h; }],
    "it says nothing for too long": ["agent_start_failed", async (msg) => {
      const h = await begins(msg);
      for (let t = 0; t <= DEFAULTS.agentChangeTimeoutMs; t += 30_000) await bed.later(30_000);
      return h;
    }],
    "the owner gives it up while it starts": [null, async (msg, old) => { ack(bed.laptop, msg); await ok(giveUp(old.id), 202); }],
    "the owner gives it up before it answers": [null, async (msg, old) => { const h = await begins(msg); await ok(giveUp(old.id), 202); return h; }],
  };
  for (const restarts of [false, true]) {
    for (const [name, [code, cut]] of Object.entries(cuts)) {
      it(`${name}: the old agent goes on, with every message in its order${restarts ? ", after a restart too" : ""}`, async () => {
        const old = await bed.session();
        await ok(change(old.id, "goose", words("for goose")), 202);
        await say(old.id, "one");
        await letsGo(old);
        await say(old.id, "two");
        const msg = await createOf(bed.laptop, "goose");
        if (restarts) await evict();
        const next = await cut(msg, old);
        if (restarts) await evict();
        expect(await seen()).toEqual([old.id]);
        const { agentChange } = await view(old.id);
        if (code === null) expect(agentChange).toBeUndefined();
        else {
          expect(agentChange).toMatchObject({ agent: "goose", state: "failed", error: { code } });
          expect(JSON.stringify(await rec(old.id)), "nothing that the agent said").not.toContain("sk-secret");
        }
        // Two agents never run at the same time: the old one starts when the new one is gone.
        const holds = (await rec(next?.id ?? msg.requestId)).lease !== null;
        if (holds) {
          await none(bed.laptop, "lease.granted");
          const id = next?.id ?? msg.requestId;
          ack(bed.laptop, await got(bed.laptop, "lease.revoke", id));
          await new Held(bed, bed.laptop, id, msg.lease.epoch).release();
        }
        if (restarts) await evict();
        await asBefore(old.id, ["one", "two"]);
        // Its files go, and it does not come back when its device says something late.
        await bed.settled();
        if (next !== undefined) {
          expect((await rec(next.id)).purged).toBe(true);
          await fails(call("GET", `/v1/sessions/${next.id}`, web()), 404, "session_not_found");
        } else {
          const at = bed.clock.t;
          const sessionId = `a9e17000-0000-4000-8000-${String(++n).padStart(12, "0")}`;
          await bed.laptop.request({ type: "session.register", session: { sessionId, agent: "goose", spaceId: msg.spaceId, cwd: msg.cwd, title: null, kind: "acp", stateSync: "metadata", stateBytes: null, updatedAt: at, createdAt: at, attached: null, requestId: msg.requestId } });
        }
        expect(await seen()).toEqual([old.id]);
        expect(await list()).toHaveLength(1);
      });
    }
  }

  it("the files of a new session that was given up are gone from its agent's namespace", async () => {
    const old = await bed.session();
    await ok(change(old.id, "goose", words("go")), 202);
    await letsGo(old);
    const next = await begins(await createOf(bed.laptop, "goose"));
    await storeConversation(bed.laptop, next.id, "{}\n", undefined, "goose");
    const files = () => inApp((app) => app.files.tree.get("agt_goose", `sessions/${next.id}/transcript.jsonl`));
    expect(await files()).not.toBeNull();
    await ok(giveUp(old.id), 202);
    ack(bed.laptop, await got(bed.laptop, "lease.revoke", next.id));
    await next.release();
    await bed.settled();
    expect(await files()).toBeNull();
  });

  it("the computer leaves: before the new agent starts, and while it starts", async () => {
    const waits = await bed.session();
    await waits.start();
    await ok(change(waits.id, "goose", words("go")), 202);
    bed.laptop.close();
    await sleep(100);
    await bed.later(DEFAULTS.leaseTtlMs + 60_000);
    expect((await view(waits.id)).agentChange).toMatchObject({ state: "failed", error: { code: "laptop_not_present" } });
    await inApp((app) => app.run(() => app.sessions.remove(waits.id)));

    await bed.connect("laptop", both);
    const old = await bed.session();
    await say(old.id, "one");
    ack(bed.laptop, await got(bed.laptop, "session.prompt", old.id));
    await old.start(0, { promptId: (await rec(old.id)).queue[0]!.promptId, source: "viewer" });
    await old.end();
    await ok(change(old.id, "goose", words("go")), 202);
    await say(old.id, "two");
    await letsGo(old);
    await begins(await createOf(bed.laptop, "goose"));
    bed.laptop.close();
    await sleep(100);
    await bed.later(DEFAULTS.leaseTtlMs + 60_000);
    expect(await view(old.id)).toMatchObject({ agentChange: { state: "failed", error: { code: "laptop_not_present" } }, queueLength: 1, state: "paused", pausedReason: "laptop_away" });
    await bed.connect("laptop", both);
    await asBefore(old.id, ["two"]);
  });

  it("given up while the old reply still runs: that reply goes on, and its holder keeps the session", async () => {
    const old = await bed.session();
    await old.start();
    await ok(change(old.id, "goose", words("go")), 202);
    await ok(giveUp(old.id), 202);
    await got(bed.laptop, "lease.revoke_cancel", old.id);
    expect(await view(old.id)).toMatchObject({ state: "running", queueLength: 0 });
    expect((await view(old.id)).agentChange).toBeUndefined();
    await fails(giveUp(old.id), 409, "invalid_state");
    await old.end();
    await none(bed.laptop, "session.create");
  });

  it("given up while the new agent runs: the next change waits until that one is gone, whichever agent it is", async () => {
    const old = await bed.session();
    await ok(change(old.id, "goose"), 202);
    await letsGo(old);
    const goose = await begins(await createOf(bed.laptop, "goose"));
    await ok(giveUp(old.id), 202);
    await ok(change(old.id, "cline"), 202);
    await bed.later(1000);
    await none(bed.laptop, "session.create");
    expect((await view(old.id)).agentChange).toMatchObject({ agent: "cline", state: "waiting" });
    await letsGo(goose);
    const cline = await begins(await createOf(bed.laptop, "cline"));
    await cline.text("Here I am.");
    expect(await seen()).toEqual([cline.id]);
  });

  it("the page may read why it failed until he goes on: his next message, or his tap, takes it away", async () => {
    for (const goesOn of [(id: string) => say(id, "go on"), async (id: string) => ok(giveUp(id), 202)]) {
      const old = await bed.session();
      await ok(change(old.id, "goose", words("go")), 202);
      await letsGo(old);
      const msg = await createOf(bed.laptop, "goose");
      await failed(msg.requestId, "agent_start_failed");
      expect((await view(old.id)).agentChange.state).toBe("failed");
      await goesOn(old.id);
      expect((await view(old.id)).agentChange).toBeUndefined();
      await inApp((app) => app.run(() => app.sessions.remove(old.id)));
    }
  });
});

describe("two taps, and what comes in the middle", () => {
  it("two phones: one change. A tap that is sent twice: one change, and the same answer, also after it is done", async () => {
    const old = await bed.session();
    const body = { idempotencyKey: nextKey(), agent: "goose", when: "turn_end", ...words("go") };
    const tap = () => call("POST", `/v1/sessions/${old.id}/agent`, web(), body);
    const [one, two] = await Promise.all([ok(tap(), 202), ok(tap(), 202)]);
    expect(two).toEqual(one);
    expect((await fails(change(old.id, "cline"), 409, "invalid_state")).details).toMatchObject({ state: "agent_change" });
    await letsGo(old);
    const next = await begins(await createOf(bed.laptop, "goose"));
    expect((await fails(change(old.id, "cline"), 409, "invalid_state")).details).toMatchObject({ state: "agent_change" });
    await next.text("Hi.");
    expect(await ok(tap(), 202)).toEqual(one);
    await none(bed.laptop, "session.create");
    expect(await ok(change(next.id, "goose"))).toEqual({ changed: false });
  });

  it("what is for a session that is not the current one names the current one", async () => {
    const old = await bed.session();
    const next = await changed(await changed(old, "goose"), "cline");
    const gone = { state: "not_current", sessionId: next.id };
    const asks = [
      call("POST", `/v1/sessions/${old.id}/prompt`, web(), { idempotencyKey: nextKey(), content: [{ type: "text", text: "x" }] }),
      runOn(bed.web, old.id, bed.dep.laptop.device.deviceId),
      call("POST", `/v1/sessions/${old.id}/agent-mode`, web(), { agentModeId: "default" }),
      change(old.id, "goose"),
      giveUp(old.id),
    ];
    for (const ask of asks) expect((await fails(ask, 409, "invalid_state")).details).toMatchObject(gone);
    expect((await rec(old.id)).queue).toEqual([]);
    const res = await bed.laptop.request({ type: "lease.request", sessionId: old.id, kind: "tui", reason: "tui_prompt" });
    expect(res).toMatchObject({ type: "error", code: "lease_held", details: { agent: "cline", sessionId: next.id, holderDeviceId: bed.dep.laptop.device.deviceId } });
  });

  it("a message that he sent twice since, for the lack of an answer, is said once", async () => {
    const old = await bed.session();
    await ok(change(old.id, "goose", words("go")), 202);
    const body = { idempotencyKey: nextKey(), content: [{ type: "text", text: "and this" }] };
    const sends = () => ok(call("POST", `/v1/sessions/${old.id}/prompt`, web(), body), 202);
    const first = await sends();
    await letsGo(old);
    const next = await begins(await createOf(bed.laptop, "goose"));
    await next.text("Hi.");
    expect(await sends()).toEqual(first);
    await next.end();
    expect(await hears(next, 1)).toEqual(["and this"]);
    await none(bed.laptop, "session.prompt");
  });

  it("a move that is picked while the old reply ends: the new agent starts there. Once it starts, a move waits for its answer", async () => {
    const server = await bed.connect("machine", agents(ready("goose")));
    const machineId = bed.dep.machine.device.deviceId as string;
    const old = await bed.session();
    await old.start();
    await ok(change(old.id, "goose", words("go")), 202);
    await ok(runOn(bed.web, old.id, machineId, "turn_end"), 202);
    await old.end();
    await letsGo(old);
    const msg = await createOf(server, "goose");
    await none(bed.laptop, "session.create");
    expect((await fails(runOn(bed.web, old.id, bed.dep.laptop.device.deviceId), 409, "invalid_state")).details).toMatchObject({ state: "agent_change" });
    const next = await begins(msg, server);
    await next.text("Hi from here.");
    expect(await view(next.id)).toMatchObject({ where: "cloud", runnerDeviceId: machineId });
  });

  it("a move to a machine that lacks the new agent is refused, and the change goes on where it was", async () => {
    await bed.connect("machine", agents(ready("goose", { state: "installing", ok: false })));
    const old = await bed.session();
    await old.start();
    await ok(change(old.id, "goose", words("go")), 202);
    expect((await fails(runOn(bed.web, old.id, bed.dep.machine.device.deviceId, "turn_end"), 409, "agent_not_available")).details).toMatchObject({ reason: "installing" });
    await old.end();
    await letsGo(old);
    await createOf(bed.laptop, "goose");
  });

  it("a change in the middle of a move: the new agent starts where the session goes", async () => {
    const server = await bed.connect("machine", both);
    const old = await bed.session();
    await old.start();
    await ok(runOn(bed.web, old.id, bed.dep.machine.device.deviceId, "turn_end"), 202);
    await ok(change(old.id, "goose", words("go")), 202);
    await old.end();
    await letsGo(old);
    const next = await begins(await createOf(server, "goose"), server);
    await next.text("Hi.");
    expect(await seen()).toEqual([next.id]);
  });

  describe("another agent and another machine at once (D-980)", () => {
    const files = async (seq: number) => ({ [(await rec((await seen())[0]!)).spaceId]: seq });
    /** The old agent was on the server, whose last files are version 40, and the computer is asked to start the new one. */
    async function comes(): Promise<{ old: Held; msg: Json }> {
      const server = await bed.connect("machine", both);
      const old = await bed.session({ peer: server });
      await old.start();
      await ok(runOn(bed.web, old.id, bed.dep.laptop.device.deviceId, "turn_end"), 202);
      await ok(change(old.id, "goose", words("go")), 202);
      await old.end();
      ack(server, await got(server, "lease.revoke", old.id));
      await releases(old, {}, await files(40));
      const msg = await createOf(bed.laptop, "goose");
      expect(msg.handoverFrom.spaceSeqs, "as a grant names them").toEqual(await files(40));
      ack(bed.laptop, msg);
      return { old, msg };
    }
    const reports = async (msg: Json, appliedSeq: number) => {
      const report = { namespace: msg.spaceId, appliedSeq, pendingUploads: 0, pendingDownloads: 3, lastError: null };
      bed.laptop.send({ type: "device.status", status: { sync: { state: "syncing", namespaces: [report], guards: [] }, agents: both.agents, diskFreeBytes: null, uptimeS: 60, warnings: [] } });
      await sleep(20);
    };
    const time = async (ms: number, msg: Json, appliedSeq: number) => {
      for (let t = 0; t < ms; t += 30_000) {
        await bed.later(30_000);
        await reports(msg, appliedSeq);
      }
    };

    it("the time in which the last files come does not count for the new agent", async () => {
      const { old, msg } = await comes();
      await time(DEFAULTS.agentChangeTimeoutMs * 2, msg, 39);
      expect((await view(old.id)).agentChange).toMatchObject({ state: "starting" });
      const next = await begins(msg);
      await next.text("Hi from here.");
      expect(await seen()).toEqual([next.id]);
    });

    it("once they are there it counts, and it is over as ever", async () => {
      const { old, msg } = await comes();
      await time(DEFAULTS.agentChangeTimeoutMs * 2, msg, 39);
      await time(DEFAULTS.agentChangeTimeoutMs + 30_000, msg, 40);
      expect((await view(old.id)).agentChange).toMatchObject({ state: "failed", error: { code: "agent_start_failed" } });
    });

    it("nothing comes any more: the computer says so, and the old agent is still there", async () => {
      const { old, msg } = await comes();
      await bed.laptop.request({ type: "session.create_failed", requestId: msg.requestId, error: { code: "sync_timeout", message: "/Users/me", retryable: false } });
      expect((await view(old.id)).agentChange).toMatchObject({ state: "failed", error: { code: "sync_timeout", message: "The newest files did not arrive on that device in time." } });
    });
  });

  describe("a cut reply whose files did not all go up", () => {
    const pendingPaths = ["src/cart.ts", "src/new.css"];
    const cutOf = (h: Held) => ({ needed: true, reason: "owner", turnState: "mid_turn", turnId: h.turnId, fromDeviceId: bed.dep.laptop.device.deviceId, spaceComplete: false, pendingPaths });

    for (const moves of [true, false]) {
      it(moves ? "the new agent on another device hears which ones" : "the new agent on the same device has them", async () => {
        const server = await bed.connect("machine", both);
        const old = await bed.session();
        await old.start();
        if (moves) await ok(runOn(bed.web, old.id, bed.dep.machine.device.deviceId, "now"), 202);
        await ok(change(old.id, "goose", { when: "now", ...words("go") }), 202);
        ack(bed.laptop, await got(bed.laptop, "lease.revoke", old.id));
        await releases(old, cutOf(old));
        const msg = await createOf(moves ? server : bed.laptop, "goose");
        expect(msg.handoverFrom).toMatchObject({ sessionId: old.id, cut: true });
        expect(msg.handoverFrom.pendingPaths).toEqual(moves ? pendingPaths : undefined);
        await begins(msg, moves ? server : bed.laptop);
      });
    }

    it("the server had the reply already, and did not get to it: the new agent there hears of them too", async () => {
      const server = await bed.connect("machine", both);
      const old = await bed.session();
      await old.start();
      await ok(runOn(bed.web, old.id, bed.dep.machine.device.deviceId, "now"), 202);
      ack(bed.laptop, await got(bed.laptop, "lease.revoke", old.id));
      await releases(old, cutOf(old));
      const grant = await got(server, "lease.granted", old.id);
      expect(grant.continuation).toMatchObject({ needed: true, pendingPaths });
      ack(server, grant);
      const there = new Held(bed, server, old.id, grant.lease.epoch);
      await there.state("running");
      await ok(change(old.id, "goose", { when: "now", ...words("go") }), 202);
      ack(server, await got(server, "lease.revoke", old.id));
      await releases(there, cutOf(old));
      const msg = await createOf(server, "goose");
      expect(msg.handoverFrom).toMatchObject({ cut: true, pendingPaths });
      await begins(msg, server);
    });
  });
});

describe("what is refused, and changes nothing", () => {
  const refused = async (id: string, code: string, details: Json, agent = "goose") => {
    const before = await rec(id);
    expect((await fails(change(id, agent, words("go")), 409, code)).details ?? {}).toMatchObject(details);
    const { updatedAt: _u, ...after } = await rec(id);
    expect({ ...after, updatedAt: before.updatedAt }).toEqual(before);
  };

  it("an agent that the device cannot start, with the reason", async () => {
    const deviceId = bed.dep.laptop.device.deviceId as string;
    const old = await bed.session();
    await refused(old.id, "agent_not_available", { deviceId, reason: "not_added" }, "kiro");
    for (const state of ["installing", "failed", "unsupported"]) {
      await inApp((app) => Object.assign(app.devices.get(deviceId)!.agents.find((a) => a.agent === "goose")!, { state, ok: false }));
      await refused(old.id, "agent_not_available", { deviceId, reason: state });
    }
    await inApp((app) => Object.assign(app.devices.get(deviceId)!.agents.find((a) => a.agent === "goose")!, { state: "sign_in", kind: "none" }));
    await refused(old.id, "agent_not_signed_in", { deviceId });
  });

  it("a computer from before this gets no session of another agent, and no change", async () => {
    await bed.connect("laptop");
    const old = await bed.session();
    await refused(old.id, "agent_not_available", { reason: "device_outdated" });
    await none(bed.laptop, "session.create");
  });

  it("a computer from before this takes the text between two agents for his words: nobody is shown it", async () => {
    await bed.connect("laptop");
    const h = await bed.session();
    await inApp((app) => Object.assign(app.sessions.get(h.id)!, { continues: "a9e17000-0000-4000-8000-00000000dead" }));
    const said = (key: string, text: string) => h.event(key, "acp.update", { update: { sessionUpdate: "user_message_chunk", messageId: "m1", content: { type: "text", text } }, source: "transcript", promptId: null, recordUuid: null, truncated: false });
    await said("msg:m1:0", `${HANDOVER_START}a conversation that the user had with Goose in this folder.`);
    await said("msg:m1:1", "go on");
    const { events } = await ok(call("GET", `/v1/sessions/${h.id}/events`, web()));
    expect(events.flatMap((e: Json) => e.data.update?.content?.text ?? [])).toEqual(["go on"]);
  });

  it("a computer that is away, and a conversation that is only on one that is away", async () => {
    bed.clock.t += DEFAULTS.wsCloseGraceMs + 1000; // the server of an earlier test
    const old = await bed.session();
    await releases(old);
    await inApp((app) => app.files.tree.write("agt_claude", new Map([[`sessions/${old.id}/transcript.jsonl`, null]]))());
    await inApp((app) => app.sessions.store.save(Object.assign(app.sessions.get(old.id)!, { registeredByDeviceId: bed.dep.machine.device.deviceId })));
    await refused(old.id, "state_unavailable", {});
    bed.laptop.close();
    await sleep(100);
    bed.clock.t += DEFAULTS.wsCloseGraceMs + 1000;
    await refused(old.id, "laptop_not_present", {});
  });

  it("a terminal that Lunafold did not start has the session open", async () => {
    const old = await bed.session({ attached: { kind: "tui", wrapped: false, pid: 1 } });
    await refused(old.id, "open_in_terminal", {});
  });
});

/** The new agent of `old` waits until the owner trusts the folder. */
async function waitsForTrust(old: Held): Promise<Json> {
  await ok(change(old.id, "goose", words("go")), 202);
  await letsGo(old);
  const msg = await createOf(bed.laptop, "goose");
  ack(bed.laptop, msg);
  const details = { items: [{ group: "hooks", name: "PreToolUse", digest: "a".repeat(64) }], agentTrusted: false };
  await bed.laptop.request({ type: "session.create_failed", requestId: msg.requestId, error: { code: "trust_required", message: "not trusted", retryable: false, details } });
  return msg;
}

describe("the folder's trust", () => {
  it("is asked for the new agent under the old session's name; his time does not count, and one tap starts it", async () => {
    const old = await bed.session();
    const msg = await waitsForTrust(old);
    await evict();
    const waits = await view(old.id);
    expect(waits).toMatchObject({ state: "paused", pausedReason: "trust_needed", agentChange: { state: "waiting" }, trust: { listedAt: bed.clock.t } });
    const pushes = await bed.later(DEFAULTS.notifyDelayMs + 1000);
    expect(pushes.map((p) => p.says)).toEqual(["Goose waits until you trust this folder."]);
    await bed.later(DEFAULTS.agentChangeTimeoutMs * 2);
    expect((await view(old.id)).agentChange.state).toBe("waiting");
    await stepUp(bed.web);
    await ok(call("POST", `/v1/sessions/${old.id}/trust`, web(), { listedAt: waits.trust.listedAt }), 202);
    const again = await createOf(bed.laptop, "goose");
    expect(again.requestId).toBe(msg.requestId);
    expect((await view(old.id)).agentChange.state).toBe("starting");
    const next = await begins(again);
    await next.text("Hi.");
    expect(await seen()).toEqual([next.id]);
  });
});

describe("the conversation as one", () => {
  it("is deleted whole, each part from its own agent's namespace", async () => {
    const old = await bed.session();
    const next = await changed(old, "goose");
    await next.end();
    await stepUp(bed.web);
    await fails(call("DELETE", `/v1/sessions/${next.id}?purge=1`, web()), 409, "invalid_state");
    await releases(next);
    expect((await call("DELETE", `/v1/sessions/${next.id}?purge=1`, web())).status).toBe(204);
    const left = await inApp((app) => [app.sessions.get(old.id), app.sessions.get(next.id), app.files.tree.get("agt_claude", `sessions/${old.id}/transcript.jsonl`), app.files.tree.get("agt_goose", `sessions/${next.id}/transcript.jsonl`)]);
    expect(left).toEqual([null, null, null, null]);
    expect(await list()).toEqual([]);
  });

  it("counts once in the status, and is archived whole", async () => {
    const next = await changed(await bed.session(), "goose");
    expect((await ok(call("GET", "/v1/status", web()))).sessions).toMatchObject({ total: 1, running: 1 });
    await ok(call("PATCH", `/v1/sessions/${next.id}`, web(), { archived: true }));
    expect(await list()).toEqual([]);
  });

  it("a session whose agent was never changed is stored as before this, so a hub from before reads it and this one reads its own", async () => {
    const old = await bed.session();
    await old.reply("Hi.");
    const row = await inApp((_app, state) => String(state.storage.sql.exec("SELECT data FROM sess WHERE id = ?", old.id).one()["data"]));
    for (const field of ["conversationId", "continues", "continuedBy", "agentChange", "changing", "changeOf", "changeOver", "leftover", "keptTitle"]) expect(row).not.toContain(field);
    expect(await view(old.id)).toMatchObject({ state: "idle", agent: "claude" });
  });
});

describe("what it costs", () => {
  /** Rows that `fn` wrote, and messages that went to devices. */
  async function costs(fn: () => Promise<unknown>): Promise<{ rows: number; device: number }> {
    const before = bed.laptop.messages.length;
    const count = { rows: 0 };
    const undo = await inApp((app: App) => {
      const { sql } = app.db;
      const exec = sql.exec.bind(sql);
      const cursors: { rowsWritten: number }[] = [];
      (sql as { exec: unknown }).exec = (q: string, ...args: never[]) => {
        const c = exec(q, ...args);
        cursors.push(c);
        return c;
      };
      return () => {
        delete (sql as { exec?: unknown }).exec;
        count.rows = cursors.reduce((sum, c) => sum + c.rowsWritten, 0);
      };
    });
    await fn();
    await inApp(() => undo());
    return { rows: count.rows, device: bed.laptop.messages.length - before };
  }

  it("each step is a few rows, and an added agent that nobody uses is none", async () => {
    const old = await bed.session();
    const idle = await costs(async () => {
      for (let i = 0; i < 5; i++) await inApp((app) => app.run(() => app.sessions.evaluateAll(bed.clock.t)));
    });
    expect(idle).toEqual({ rows: 0, device: 0 });
    let msg: Json;
    let next: Held;
    const steps = {
      tap: await costs(() => ok(change(old.id, "goose", words("go")), 202)),
      letsGo: await costs(async () => { await letsGo(old); msg = await createOf(bed.laptop, "goose"); }),
      starts: await costs(async () => { next = await begins(msg); }),
      answers: await costs(() => next.text("Hi.")),
    };
    for (const [name, { rows }] of Object.entries(steps)) expect(rows, `${name}: ${JSON.stringify(steps)}`).toBeLessThanOrEqual(30);
  });
});

// The last one of the file: the computer does not come back.
describe("the machine is no longer his", () => {
  it("a change that waits for the folder's trust there ends, and says so", async () => {
    const old = await bed.session();
    await waitsForTrust(old);
    await stepUp(bed.web);
    await ok(call("DELETE", `/v1/devices/${bed.dep.laptop.device.deviceId}`, web()), 204);
    await bed.later(60_000);
    expect((await view(old.id)).agentChange).toMatchObject({ agent: "goose", state: "failed", error: { code: "laptop_not_present" } });
  });
});
