// A change of the agent beside everything else that a session can be in (handoff.md §13, D-739, D-740): its server stops, is
// off or starts, the router has no room, only one device has the end of the conversation, a message waits for its project,
// and a cut reply waits with its message. The real router and sockets, with a clock that only the test moves.
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import { DEFAULTS, PROJECT_DEFAULTS } from "../../contracts/ts/src/index.ts";
import { call, copyOf, fails, key, ok, sleep, type Json } from "./helpers/client.ts";
import { evict, soon, withApp, World, type Live, type Reply } from "./helpers/power.ts";
import { Held } from "./helpers/push.ts";
import { expectFits } from "./helpers/schema.ts";

const MIN = 60_000;
const claude = { agent: "claude", kind: "subscription", ok: true, state: "ready" };
const goose = (more: Json = {}): Json => ({ agent: "goose", kind: "subscription", ok: true, state: "ready", modes: [{ id: "ask", name: "Ask" }], phoneModes: ["ask"], ...more });
const can = (agent: Json) => ({ capabilities: ["power", "acp", "agent_mode", "owner_yes", "agents"], agents: [claude, agent] });

let w: World;
let n = 0;
beforeEach(async () => {
  w = await World.make();
  await w.unlock();
  await ok(w.post("/v1/agents", { kind: "goose" }));
  w.clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
});
afterEach(() => w.end());

const server = (system = "a", agent = goose()): Promise<Live> => w.server(system, undefined, can(agent));
const laptop = (): Promise<Live> => w.laptop(undefined, undefined, can(goose()));
const words = (text: string) => ({ prompt: [{ type: "text", text }] });
const change = (sid: string, more: Json = {}) => w.post(`/v1/sessions/${sid}/agent`, { idempotencyKey: key(800_000 + ++n), agent: "goose", when: "turn_end", ...more });
const giveUp = (sid: string) => w.post(`/v1/sessions/${sid}/agent/cancel`);
const sent = (d: Live, type: string) => d.peer.messages.filter((m) => m.type === type);
/** What a person sees: the sessions that nobody goes on with. */
const seen = async (): Promise<string[]> => (await ok(call("GET", "/v1/sessions", w.owner()))).sessions.filter((s: Json) => s.continuedBy === undefined).map((s: Json) => s.sessionId);

/** The device is told to let go of the session, for a change that stays where it is. */
async function revoked(d: Live, sid: string, when = "now"): Promise<void> {
  const m = await d.peer.wait((x) => x.type === "lease.revoke" && x.sessionId === sid, "lease.revoke");
  expect(m).toMatchObject({ reason: "stop", when });
  d.peer.send({ type: "ack", replyTo: m.id });
}
/** The device gives the session back, with its whole conversation in the router. */
const letsGo = (d: Live, r: Reply, midTurn = false, reason = "shutdown") => w.releases(d, r, midTurn, reason, true);

interface New {
  create: Json;
  r: Reply;
  next: Held;
}
/** The new agent takes its request. Its message is with it, or `waits` for the project; it said nothing yet. */
async function starts(d: Live, waits = false): Promise<New> {
  const create = await soon(() => {
    const m = d.peer.messages.find((x) => x.type === "session.create" && x.agent === "goose");
    expect(m, "session.create").toBeDefined();
    return m!;
  });
  expectFits(create.handoverFrom, "HandoverFrom", "stream.json");
  const r = await w.takes(d, create.requestId, waits);
  return { create, r, next: new Held(w, d.peer, r.sid, r.epoch) };
}
/** One that ran on `d`, and rests there. */
async function rests(d: Live): Promise<Reply> {
  const r = await w.reply(d);
  await w.ends(d, r);
  return r;
}

describe("the server of a session", () => {
  /** The server is off. One session was on it, and nothing in it waits. */
  async function off(agent = goose()): Promise<{ l: Live; r: Reply }> {
    const s = await server("a", agent);
    const l = await laptop();
    const r = await rests(s);
    await ok(w.tap("stop"), 202);
    await letsGo(s, r);
    await w.goesOff(s);
    return { l, r };
  }
  /** The laptop does the start that it was asked for, and the server is there again. */
  async function on(l: Live, agent = goose()): Promise<Live> {
    await w.answers(l, await w.order(l, "start"), "ok", "starting");
    return server("b", agent);
  }
  const start = async (l: Live): Promise<Live> => {
    await w.unlock();
    await ok(w.tap("start"), 202);
    return on(l);
  };
  const waits = { state: "paused", pausedReason: "machine_offline", agentChange: { agent: "goose", state: "waiting" } };

  it("is off: the change is his Start, with the unlock, and the new agent starts once it is set up there", async () => {
    const { l, r } = await off();
    await fails(change(r.sid, words("go on")), 403, "step_up_required");
    expect((await w.session(r.sid)).agentChange).toBeUndefined();
    expect(w.orders(l.peer)).toEqual([]);

    await w.unlock();
    const { session } = await ok(change(r.sid, words("go on")), 202);
    expect(session).toMatchObject(waits);
    expect((await w.power()).state).toBe("starting");
    await evict(); // the change is stored
    await w.pass(MIN);
    const s = await on(l, goose({ state: "installing", ok: false }));
    await w.pass(2 * MIN);
    expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "waiting" });
    expect([...sent(s, "session.create"), ...sent(s, "lease.granted")]).toEqual([]);
    await w.says(s, { agents: [claude, goose()] });
    const { next, create } = await starts(s);
    expect(create).toMatchObject({ prompt: { content: [{ text: "go on" }] }, handoverFrom: { sessionId: r.sid, transcript: { version: expect.any(Number) } } });
    await next.text("Here I am.");
    expect(await w.session(next.id)).toMatchObject({ state: "running", continues: r.sid });
    expect(await seen()).toEqual([next.id]);
  });

  it("is on, and never gets the agent ready: the change waits no longer than for an answer, and the old agent goes on", async () => {
    const s = await server();
    const r = await rests(s);
    await w.says(s, { agents: [claude, goose({ state: "installing", ok: false })] });
    await fails(change(r.sid, words("go on")), 409, "agent_not_available"); // up front he hears it at once
    await w.says(s, { agents: [claude, goose()] });
    await ok(change(r.sid, words("go on")), 202);
    await w.says(s, { agents: [claude, goose({ state: "installing", ok: false })] }); // an update of it, just now
    await revoked(s, r.sid);
    await letsGo(s, r);
    await w.pass(DEFAULTS.agentChangeTimeoutMs - MIN);
    expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "waiting" });
    await w.pass(2 * MIN);
    expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "failed", error: { code: "agent_not_available" } });
    expect(sent(s, "session.create")).toEqual([]);
  });

  it("is off, and nobody can start it, or its image starts Claude alone: refused, and nothing changes", async () => {
    const { l, r } = await off();
    await w.unlock();
    await l.peer.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
    expect((await fails(change(r.sid), 409, "machine_unavailable")).details).toEqual({ deviceId: w.id, reason: "machine_offline" });
    await l.peer.request({ type: "presence.awake" });
    await withApp((app) => void (app.devices.get(w.id)!.capabilities = ["power"]));
    expect((await fails(change(r.sid), 409, "agent_not_available")).details).toEqual({ deviceId: w.id, reason: "device_outdated" });
    expect((await w.session(r.sid)).agentChange).toBeUndefined();
    expect(w.orders(l.peer)).toEqual([]);
  });

  it("stops while the change waits for the reply: the new agent starts after his Start", async () => {
    const s = await server();
    const l = await laptop();
    const r = await w.reply(s);
    await ok(change(r.sid, words("go on")), 202);
    await ok(w.tap("stop"), 202);
    expect(await w.power()).toMatchObject({ state: "stopping", step: "reply", waitsFor: [r.sid] });
    await fails(change(r.sid), 409, "invalid_state"); // one change at a time
    await w.ends(s, r);
    await letsGo(s, r);
    expect(await w.session(r.sid)).toMatchObject(waits);
    await w.goesOff(s);
    expect(sent(s, "session.create")).toEqual([]);
    await w.pass(20 * MIN);
    expect(await w.session(r.sid)).toMatchObject(waits);

    const { next } = await starts(await start(l));
    await next.text("Hi.");
    expect(await seen()).toEqual([next.id]);
  });

  it("stops: a change is refused as a pick is, until he wants it back", async () => {
    const s = await server();
    await laptop();
    const r = await rests(s);
    await ok(w.tap("stop"), 202);
    await letsGo(s, r);
    const { orderId } = await w.off(s, "save");
    await w.offState(s, orderId, "save", "saved");
    await w.unlock();
    expect((await fails(change(r.sid), 409, "machine_unavailable")).details).toEqual({ deviceId: w.id, reason: "machine_offline" });
    await ok(w.tap("start"), 202);
    expect((await ok(change(r.sid), 202)).session).toMatchObject(waits);
    expect(sent(s, "session.create")).toEqual([]);
  });

  it("a Stop waits for the new agent as for any reply, and names the session that he sees", async () => {
    const s = await server();
    const l = await laptop();
    const r = await rests(s);
    await ok(change(r.sid, words("go on")), 202);
    await revoked(s, r.sid);
    await letsGo(s, r);
    const { next, r: mine } = await starts(s);
    await ok(w.tap("stop"), 202);
    expect(await w.power()).toMatchObject({ step: "reply", waitsFor: [r.sid] });
    await w.pass(MIN);
    expect(w.orders(s.peer)).toEqual([]);
    await next.text("Hi.");
    expect(await w.power()).toMatchObject({ step: "reply", waitsFor: [mine.sid] });
    await w.ends(s, mine);
    await letsGo(s, mine);
    await w.goesOff(s);
    expect(await seen()).toEqual([mine.sid]);
    expect(await w.session(mine.sid)).toMatchObject({ state: "idle", continues: r.sid });
    expect(sent(l, "lease.granted")).toEqual([]);
  });

  it("goes off before the new agent answered: another one starts after his Start, and the first leaves nothing", async () => {
    const s = await server();
    const l = await laptop();
    const r = await rests(s);
    await ok(change(r.sid, words("go on")), 202);
    await revoked(s, r.sid);
    await letsGo(s, r);
    const first = await starts(s);
    await w.pass(2 * MIN);
    await ok(w.tap("stop", { now: true }), 202);
    await letsGo(s, first.r, true);
    await w.goesOff(s);
    expect(await w.session(r.sid)).toMatchObject(waits);
    await w.pass(20 * MIN);
    expect(await w.session(r.sid)).toMatchObject(waits);
    expect(await seen()).toEqual([r.sid]);

    const again = await start(l);
    const second = await starts(again);
    expect(second.create.requestId).not.toBe(first.create.requestId);
    expect(second.create.prompt.content).toEqual([{ type: "text", text: "go on" }]);
    // It has its whole time again.
    await w.pass(DEFAULTS.agentChangeTimeoutMs - MIN);
    expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "starting" });
    await second.next.text("Hi.");
    expect(await seen()).toEqual([second.next.id]);
    await w.pass(MIN);
    await fails(call("GET", `/v1/sessions/${first.r.sid}`, w.owner()), 404, "session_not_found");
    expect(sent(again, "lease.granted")).toEqual([]);
  });

  it("falls silent in a Stop that then did not work: the change ends as with any server that nobody reaches, and nothing is lost", async () => {
    const s = await server();
    await laptop();
    const r = await rests(s);
    await ok(change(r.sid, words("go on")), 202);
    await revoked(s, r.sid);
    await letsGo(s, r);
    await starts(s);
    await w.prompt(r.sid);
    await ok(w.tap("stop"), 202);
    await w.pass(3 * MIN, [s]);
    expect(await w.session(r.sid)).toMatchObject(waits); // it may still go off
    await w.pass(DEFAULTS.powerOffWaitMs, [s]);
    expect((await w.power()).state).toBe("not_stopped");
    expect(await w.session(r.sid)).toMatchObject({ state: "paused", pausedReason: "machine_offline", queueLength: 1, agentChange: { state: "failed", error: { code: "machine_unavailable" } } });
    const again = await server("b");
    await w.granted(again, r.sid);
    expect((await again.peer.wait((m) => m.type === "session.prompt", "his message")).prompt.content[0].text).toBe("next");
  });

  it("is off, and he gives the change up: the old agent goes on after the Start, and what he wrote for the new one is gone", async () => {
    const { l, r } = await off();
    await w.unlock();
    await ok(change(r.sid, words("for goose")), 202);
    await w.prompt(r.sid);
    const { session } = await ok(giveUp(r.sid), 202);
    expect(session).toMatchObject({ state: "paused", pausedReason: "machine_offline", queueLength: 1 });
    expect(session.agentChange).toBeUndefined();
    const s = await on(l);
    await w.granted(s, r.sid);
    expect((await s.peer.wait((m) => m.type === "session.prompt", "the message")).prompt.content[0].text).toBe("next");
    expect(sent(s, "session.create")).toEqual([]);
  });

  it("a new session with an agent that the server lacks: picked while it is off, it starts once the agent is set up", async () => {
    const { l } = await off(goose({ state: "installing", ok: false }));
    await w.unlock();
    const requestId = await w.create(w.id, "go", "goose");
    const s = await on(l, goose({ state: "installing", ok: false }));
    await w.pass(MIN);
    expect(sent(s, "session.create")).toEqual([]);
    await w.says(s, { agents: [claude, goose()] });
    const r = await w.takes(s, requestId);
    expect(await w.session(r.sid)).toMatchObject({ agent: "goose", state: "running" });
  });
});

describe("a router without room for the end of the conversation", () => {
  const full = (code: "insufficient_storage" | "platform_quota_exceeded") => withApp((app) => void (app.checkDeviceUpload = () => { throw new FilesError(code, "no room"); }));

  it("says so before anything changes", async () => {
    const l = await laptop();
    const r = await rests(l);
    for (const [code, status] of [["insufficient_storage", 507], ["platform_quota_exceeded", 503]] as const) {
      await full(code);
      await fails(change(r.sid, words("go on")), status, code);
      expect((await w.session(r.sid)).agentChange).toBeUndefined();
    }
    expect(sent(l, "lease.revoke")).toEqual([]);
    // A session that is whole in the router needs none.
    await letsGo(l, r);
    await ok(change(r.sid, words("go on")), 202);
    await starts(l);
  });

  // What the device says: the second one is no reason of a session, so it stands in the details (stream.md §3.2).
  const refusals = [
    ["insufficient_storage", { code: "insufficient_storage", details: { limitName: "storageBudgetBytes" } }],
    ["platform_quota_exceeded", { code: "internal", details: { cause: "platform_quota_exceeded" } }],
  ] as const;
  for (const [code, said] of refusals) {
    it(`${code} as the end of the conversation goes up: the old agent goes on, and the page can say why`, async () => {
      const l = await laptop();
      const r = await rests(l);
      await ok(change(r.sid, words("for goose")), 202);
      await revoked(l, r.sid);
      await w.registers(l, r.sid, true);
      await w.releases(l, r); // its last part did not go up
      await l.peer.wait((m) => m.type === "session.upload_request" && m.sessionId === r.sid, "the upload request");
      await new Held(w, l.peer, r.sid, r.epoch).event("room:1", "session.error", { error: { message: "sk-secret /Users/me", retryable: false, ...said } });
      await w.registers(l, r.sid, true);
      const s = await w.session(r.sid);
      expect(s).toMatchObject({ state: "idle", errorReason: null, agentChange: { agent: "goose", state: "failed", error: { code } } });
      expect(JSON.stringify(s)).not.toContain("sk-secret");
      await w.prompt(r.sid);
      await w.granted(l, r.sid);
      expect((await l.peer.wait((m) => m.type === "session.prompt", "the next message")).prompt.content[0].text).toBe("next");
      expect(sent(l, "session.create")).toEqual([]);
    });
  }

  it("as the session moves with its new agent: it stays where it is, with the old one", async () => {
    const s = await server();
    const l = await laptop();
    const r = await w.reply(l);
    await ok(w.moves(r.sid, w.id, "turn_end"), 202);
    await ok(change(r.sid, words("for goose")), 202);
    await w.ends(l, r);
    await l.peer.wait((m) => m.type === "lease.revoke" && m.sessionId === r.sid, "lease.revoke");
    await w.noRoom(l, r);
    await w.releases(l, r);
    expect(await w.session(r.sid)).toMatchObject({ where: "laptop", errorReason: null, agentChange: { state: "failed", error: { code: "insufficient_storage" } } });
    await w.granted(l, r.sid);
    expect([...sent(s, "session.create"), ...sent(l, "session.create"), ...sent(s, "lease.granted")]).toEqual([]);
  });
});

describe("the end of the conversation, which the new agent reads in the router", () => {
  const asked = (l: Live, sid: string) => l.peer.wait((m) => m.type === "session.upload_request" && m.sessionId === sid, "the upload request");

  it("is there, and only project files are missing: the new agent on that device waits for nothing", async () => {
    const l = await laptop();
    const r = await rests(l);
    await w.registers(l, r.sid, true, "full", { filesOnly: true });
    await letsGo(l, r);
    await ok(change(r.sid, words("go on")), 202);
    await starts(l);
    expect(sent(l, "session.upload_request")).toEqual([]);
  });

  it("is only on the device itself: that one sends it first", async () => {
    const l = await laptop();
    const r = await rests(l);
    await w.registers(l, r.sid, true);
    await w.releases(l, r); // it names no conversation: the last part did not go up
    await ok(change(r.sid, words("go on")), 202);
    await asked(l, r.sid);
    await w.pass(5 * MIN); // a big one takes its time
    expect(sent(l, "session.create")).toEqual([]);
    expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "waiting" });
    await w.registers(l, r.sid, true, "full", { filesOnly: true });
    await starts(l);
  });

  it("is only on the computer, and the session moves to the server: the new agent starts there once all of it came", async () => {
    const s = await server();
    const l = await laptop();
    const r = await rests(l);
    await w.registers(l, r.sid, true);
    await w.releases(l, r); // it names no conversation: the last part did not go up
    await ok(w.moves(r.sid, w.id), 202);
    await asked(l, r.sid);
    await ok(change(r.sid, words("go on")), 202);
    await w.registers(l, r.sid, true, "full", { filesOnly: true });
    await w.pass(MIN);
    expect([...sent(l, "session.create"), ...sent(s, "session.create")], "there it needs the project files too").toEqual([]);
    await w.registers(l, r.sid, false);
    const { next } = await starts(s);
    await next.text("Hi.");
    expect(await w.session(next.id)).toMatchObject({ where: "cloud" });
  });

  it("is only on a computer that left: refused up front, and a change that waits for it ends with the reason", async () => {
    const s = await server();
    const l = await laptop();
    const [r, q] = [await rests(l), await rests(l)];
    for (const x of [r, q]) {
      await w.registers(l, x.sid, true);
      await w.releases(l, x);
      await ok(w.moves(x.sid, w.id), 202);
    }
    await ok(change(q.sid, words("go on")), 202);
    await w.cut(l);
    await w.pass(3 * MIN);
    expect((await fails(change(r.sid, words("go on")), 409, "state_unavailable")).details).toEqual({ deviceId: l.deviceId });
    expect((await w.session(q.sid)).agentChange).toMatchObject({ state: "failed", error: { code: "state_unavailable", details: { deviceId: l.deviceId } } });
    expect(sent(s, "session.create")).toEqual([]);
  });

  it("of a lease that ran out without a word: its device is asked first, and what is stored counts when it says nothing", async () => {
    for (const answers of [true, false]) {
      const l = await laptop();
      const r = await rests(l);
      await w.cut(l);
      await w.pass(DEFAULTS.leaseTtlMs + MIN);
      expect((await w.session(r.sid)).lease).toBeNull();
      const back = await laptop();
      await ok(change(r.sid, words("go on")), 202);
      await asked(back, r.sid);
      await w.pass(DEFAULTS.handoffSyncStallMs / 2);
      expect(sent(back, "session.create")).toEqual([]);
      if (answers) await w.registers(back, r.sid, false);
      else await w.pass(DEFAULTS.handoffSyncStallMs / 2 + 1000);
      const { next } = await starts(back);
      await next.text("Hi.");
      await w.cut(back);
    }
  });

  it("of a server that ran it last and starts again before it sent it: that server is asked again, not the computer that made it", async () => {
    const l = await laptop();
    const r = await rests(l);
    await letsGo(l, r);
    const s = await server();
    await ok(w.moves(r.sid, w.id), 202);
    const { prompt } = await ok(w.post(`/v1/sessions/${r.sid}/prompt`, { idempotencyKey: key(800_000 + ++n), content: words("more").prompt }), 202);
    const there = { sid: r.sid, epoch: (await w.granted(s, r.sid)).lease.epoch };
    await w.begins(s, there, prompt.promptId);
    await w.ends(s, there);
    await ok(change(r.sid, words("go on")), 202);
    await revoked(s, r.sid);
    await w.releases(s, there); // it names no conversation: the last part did not go up
    s.peer.send({ type: "ack", replyTo: (await asked(s, r.sid)).id });
    await w.cut(s);
    const back = await server();
    await asked(back, r.sid);
    expect([sent(l, "session.upload_request"), sent(back, "session.create")]).toEqual([[], []]);
    await w.registers(back, r.sid, false);
    const { next } = await starts(back);
    await next.text("Hi.");
  });
});

describe("a message that waits for its project", () => {
  /** Claude needs a file to go on with: its device leaves the words of a new session's first message there, as those of a stopped reply (D-966). */
  async function leavesWords(d: Live, r: Reply): Promise<void> {
    const [q] = await withApp((app) => app.sessions.get(r.sid)!.queue);
    const h = new Held(w, d.peer, r.sid, r.epoch);
    await h.event(`msg:${q!.promptId}:0`, "acp.update", copyOf(q!.promptId));
    await h.event("sys:00000000-0000-4000-8000-000000000001", "acp.update", { update: { sessionUpdate: "notice", severity: "info", title: "Interrupted", description: "" }, source: "transcript", promptId: null, recordUuid: null, truncated: false });
  }
  /** His messages at the new agent, the one that it was given first. */
  const gets = async ({ create, next }: New) => [create.prompt?.content[0].text, ...((await w.session(next.id)).queue as Json[]).map((q) => q.content[0].text)];

  for (const [whose, leaves] of [["a basic agent's", async () => {}], ["Claude's, whose file has its words", leavesWords]] as const) {
    it(`${whose}: it goes to the new agent. Nobody stops a reply for it, and there it waits again while the time stands still`, async () => {
      const l = await laptop();
      const r = await w.takes(l, await w.create(l.deviceId, "fix it"), true);
      const { session } = await ok(change(r.sid), 202);
      expect(session.agentChange).toMatchObject({ state: "waiting" });
      await revoked(l, r.sid); // now, though he asked for the end of a reply: none runs
      await leaves(l, r);
      await letsGo(l, r);
      expect(sent(l, "session.cancel")).toEqual([]);

      const { create, next } = await starts(l, true);
      expect(create.prompt.content).toEqual([{ type: "text", text: "fix it" }]);
      expect(create.handoverFrom, "no reply was cut").toEqual({ agent: "claude", sessionId: r.sid, spaceSeqs: {}, transcript: expect.toSatisfy((t) => t === null || typeof t === "object") });
      expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "starting", project: true });
      await w.pass(PROJECT_DEFAULTS.projectReadyWaitMs - MIN);
      expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "starting", project: true });
      // The agent has it now, and its own time runs.
      await next.start(0, { promptId: create.prompt.promptId, source: "viewer" });
      expect((await w.session(r.sid)).agentChange).toEqual({ agent: "goose", state: "starting", at: expect.any(Number) });
      await w.pass(DEFAULTS.agentChangeTimeoutMs - 2 * MIN);
      expect(await seen()).toEqual([r.sid]);
      await next.text("Hi.");
      expect(await w.session(next.id)).toMatchObject({ queueLength: 0, state: "running" });
      await next.end();
      expect(sent(l, "session.prompt"), "said once").toEqual([]);
    });
  }

  it("and another one behind it go to the new agent in their order, also after a stop of the server", async () => {
    const s = await server();
    const l = await laptop();
    const r = await w.takes(s, await w.create(s.deviceId, "fix it"), true);
    await w.prompt(r.sid);
    await ok(w.tap("stop"), 202);
    s.peer.send({ type: "ack", replyTo: (await s.peer.wait((m) => m.type === "lease.revoke" && m.sessionId === r.sid, "lease.revoke")).id });
    await leavesWords(s, r);
    await letsGo(s, r);
    await w.goesOff(s);
    await w.unlock();
    await ok(change(r.sid), 202); // his Start too
    await w.answers(l, await w.order(l, "start"), "ok", "starting");
    const there = await starts(await server("b"));
    await there.next.text("Hi.");
    expect(await gets(there)).toEqual(["fix it", "next"]);
  });

  it("is no message that an agent had: one whose reply was cut, and could not sign in after that, is not said again", async () => {
    const l = await laptop();
    const r = await w.takes(l, await w.create(l.deviceId, "fix it"));
    const promptId = await withApp((app) => Object.values(app.sessions.get(r.sid)!.turnPrompts)[0]!.promptId);
    await new Held(w, l.peer, r.sid, r.epoch).event(`msg:${promptId}:0`, "acp.update", copyOf(promptId));
    await letsGo(l, r, true, "agent_restarted");
    const again = new Held(w, l.peer, r.sid, (await w.granted(l, r.sid)).lease.epoch);
    await again.start(0, { promptId, source: "continuation" });
    await again.end("error", "agent_auth_failed");
    expect((await w.session(r.sid)).queueLength).toBe(1);
    await ok(change(r.sid, words("go on")), 202);
    await revoked(l, r.sid);
    await letsGo(l, { sid: r.sid, epoch: again.epoch });
    const there = await starts(l);
    expect(there.create.handoverFrom).toMatchObject({ cut: true });
    await there.next.text("Hi.");
    expect(await gets(there)).toEqual(["go on"]);
  });

  it("and its device leaves before the agent has it: the change starts another one, once, with the same message", async () => {
    const l = await laptop();
    const r = await rests(l);
    await letsGo(l, r);
    await ok(change(r.sid, words("go on")), 202);
    const first = await starts(l, true);
    await letsGo(l, first.r);
    const second = await starts(l, true);
    expect(second.create.prompt.content).toEqual([{ type: "text", text: "go on" }]);
    expect(second.create.requestId).not.toBe(first.create.requestId);
    await letsGo(l, second.r);
    expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "failed", error: { code: "agent_start_failed" } });
  });

  it("without a message: the time of the new agent begins with its reply, and the device says nothing before", async () => {
    const l = await laptop();
    const r = await rests(l);
    await letsGo(l, r);
    await ok(change(r.sid), 202);
    const { create, next } = await starts(l);
    expect(create.prompt).toBeNull();
    await w.pass(PROJECT_DEFAULTS.projectReadyWaitMs);
    expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "starting" });
    await next.start(0, { source: "continuation" });
    await w.pass(DEFAULTS.agentChangeTimeoutMs - MIN);
    expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "starting" });
    await w.pass(2 * MIN);
    expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "failed", error: { code: "agent_start_failed" } });
  });
});

describe("messages that wait", () => {
  /** The server was stopped in the middle of a reply, and the conversation lacks its message. */
  async function cut(): Promise<{ l: Live; r: Reply; again: () => Promise<Live> }> {
    const s = await server();
    const l = await laptop();
    const r = await w.takes(s, await w.create(w.id, "fix it"));
    await ok(w.tap("stop", { now: true }), 202);
    await letsGo(s, r, true);
    await w.goesOff(s);
    expect(await withApp((app) => app.sessions.get(r.sid)!.pendingContinuation)).toMatchObject({ needed: true, prompt: { content: [{ text: "fix it" }] } });
    await w.unlock();
    return { l, r, again: async () => (await w.answers(l, await w.order(l, "start"), "ok", "starting"), server("b")) };
  }

  it("one in a cut reply goes to the new agent, who hears that the reply was cut, and nobody goes on with that reply", async () => {
    const { r, again } = await cut();
    await ok(change(r.sid), 202);
    await w.prompt(r.sid);
    const s = await again();
    const { create, next } = await starts(s);
    expect(create).toMatchObject({ prompt: { content: [{ text: "fix it" }] }, handoverFrom: { sessionId: r.sid, cut: true } });
    await next.text("Hi.");
    expect(await w.session(next.id)).toMatchObject({ queueLength: 1 });
    await next.end();
    expect((await s.peer.wait((m) => m.type === "session.prompt", "the next one")).prompt.content[0].text).toBe("next");
    expect(await withApp((app) => app.sessions.get(r.sid)!)).toMatchObject({ pendingContinuation: null, queue: [], turnPrompts: {} });
  });

  it("and stays with the cut reply when the new agent does not start: the old one goes on with both", async () => {
    const { r, again } = await cut();
    await ok(change(r.sid, words("for goose")), 202);
    const s = await again();
    const create = await s.peer.wait((m) => m.type === "session.create", "session.create");
    expect(create).toMatchObject({ prompt: { content: [{ text: "for goose" }] }, handoverFrom: { cut: true } });
    s.peer.send({ type: "ack", replyTo: create.id });
    await s.peer.request({ type: "session.create_failed", requestId: create.requestId, error: { code: "agent_start_failed", message: "no", retryable: false } });
    expect(await w.granted(s, r.sid)).toMatchObject({ continuation: { needed: true, turnState: "mid_turn", prompt: { content: [{ text: "fix it" }] } } });
    expect((await w.session(r.sid)).agentChange).toMatchObject({ state: "failed" });
  });

  it("the one that the new agent was given can no longer be taken back, and is there for the old one when it fails", async () => {
    const l = await laptop();
    const r = await w.reply(l);
    const { prompt } = await w.prompt(r.sid);
    await ok(change(r.sid), 202);
    await revoked(l, r.sid, "turn_end");
    await w.ends(l, r);
    await letsGo(l, r);
    const create = await l.peer.wait((m) => m.type === "session.create", "session.create");
    expect(create.prompt.promptId).toBe(prompt.promptId);
    l.peer.send({ type: "ack", replyTo: create.id });
    const back = () => call("DELETE", `/v1/sessions/${r.sid}/queue/${prompt.promptId}`, w.owner());
    expect((await fails(back(), 409, "invalid_state")).details).toEqual({ state: "delivering" });
    await l.peer.request({ type: "session.create_failed", requestId: create.requestId, error: { code: "agent_auth_missing", message: "no", retryable: false } });
    expect(await w.session(r.sid)).toMatchObject({ queueLength: 1, agentChange: { state: "failed", error: { code: "agent_not_signed_in" } } });
    await w.granted(l, r.sid);
    expect((await l.peer.wait((m) => m.type === "session.prompt", "his message")).prompt.promptId).toBe(prompt.promptId);
  });

  it("nothing was said and nothing waits: the new agent is there with its first rest, and has nothing to answer", async () => {
    const l = await laptop();
    const r = await w.takes(l, await w.create(l.deviceId, null));
    await ok(change(r.sid), 202);
    await revoked(l, r.sid);
    await w.releases(l, r);
    const { create, next } = await starts(l);
    expect(create).toMatchObject({ prompt: null, handoverFrom: { transcript: null } });
    await next.state("idle");
    expect(await seen()).toEqual([next.id]);
    expect(await w.session(next.id)).toMatchObject({ state: "idle", agent: "goose" });
  });
});

describe("the list of sessions", () => {
  it("an archive in the middle of a change holds for the whole conversation, and a restart changes nothing", async () => {
    const l = await laptop();
    const r = await rests(l);
    await ok(change(r.sid, words("go on")), 202);
    await ok(call("PATCH", `/v1/sessions/${r.sid}`, w.owner(), { archived: true }));
    await revoked(l, r.sid);
    await letsGo(l, r);
    await evict();
    const { next } = await starts(l);
    await next.text("Hi.");
    await next.end();
    await sleep(20);
    const all = (await ok(call("GET", "/v1/sessions?archived=1", w.owner()))).sessions as Json[];
    expect(all.filter((s) => s.continuedBy === undefined).map((s) => [s.sessionId, s.archived])).toEqual([[next.id, true]]);
    await ok(call("PATCH", `/v1/sessions/${next.id}`, w.owner(), { archived: false }));
    for (const id of [r.sid, next.id]) expect(await w.session(id)).toMatchObject({ archived: false });
  });
});
