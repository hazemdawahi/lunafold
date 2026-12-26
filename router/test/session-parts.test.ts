// What the parts of a session add at its moments (handoff.md §2.4, D-993): when each one is called, in which order, and
// what its answer does. Real sockets and routes, a fake clock; the parts here are made for the test.
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { copies } from "../src/control/sessions/copies.ts";
import { jobs } from "../src/control/sessions/jobs.ts";
import { limits } from "../src/control/sessions/limits.ts";
import type { SessionRec } from "../src/control/sessions/model.ts";
import { PARTS, type Part, type Why } from "../src/control/sessions/parts.ts";
import type { Lacks } from "../src/control/sessions/sessions.ts";
import { silent } from "../src/control/sessions/silent.ts";
import { stays } from "../src/control/sessions/stays.ts";
import { call, copyOf, fails, key, ok, received, runOn, type Json, type Peer } from "./helpers/client.ts";
import { Held, inApp, PushBed } from "./helpers/push.ts";

const bed = new PushBed();
let k = 930_000;
const nextKey = () => key(++k);
const web = () => ({ cookie: bed.web.cookie });
const laptopId = () => bed.dep.laptop.device.deviceId as string;
const serverId = () => bed.dep.machine.device.deviceId as string;
const view = (id: string): Promise<Json> => ok(call("GET", `/v1/sessions/${id}`, web()));
const rec = (id: string): Promise<SessionRec> => inApp((app) => structuredClone(app.sessions.get(id)!));
const say = (id: string) => ok(call("POST", `/v1/sessions/${id}/prompt`, web(), { idempotencyKey: nextKey(), content: [{ type: "text", text: "go" }] }), 202);
const pick = (id: string, deviceId: string) => ok(runOn(bed.web, id, deviceId), 202);
const use = (...parts: Part[]) => inApp((app) => void (app.sessions.parts = parts));
/** The router looks at every session again, and tells the pages. */
const looks = () => inApp((app) => (app.run(() => app.sessions.evaluateAll(bed.clock.t)), app.afterEntry(bed.clock.t)));
const no = (reason: "agent_not_available" | "state_unavailable" | "budget_exceeded"): Lacks => ({ kind: "paused", reason });
const bars = (why: Why, answer: () => Lacks | null): Part => ({ bars: (_ss, _s, _d, _at, w) => (w === why ? answer() : null) });

/** A part that adds nothing and notes each call. */
function noting(name: string, calls: string[]): Part {
  const note = (what: string) => void calls.push(`${name} ${what}`);
  return {
    bars: (_ss, _s, _d, _at, why) => (note(`bars ${why}`), null),
    adds: () => (note("adds"), {}),
    asked: () => note("asked"),
    gives: (_ss, _s, d) => (note(`gives ${d.kind}`), {}),
    registers: (_ss, s, d, session) => note(`registers ${d.kind} ${String(session["sessionId"] === s.sessionId)}`),
    releases: (_ss, s, d, msg) => note(`releases ${d.kind} ${String(s.lease !== null && msg["epoch"] === s.lease.epoch)}`),
    tick: () => note("tick"),
    next: () => (note("next"), null),
  };
}

/** The calls of the moments that happen once; the others are asked at each look. */
const once = (calls: string[]) => calls.splice(0).filter((c) => !/ (bars|adds|next)/.test(c));

/** A page that has the list and this session open, and heard all of it so far. */
async function page(id: string): Promise<Peer> {
  const { peer } = await bed.page();
  await peer.request({ type: "subscribe", topics: ["sessions"] });
  await peer.request({ type: "session.subscribe", sessionId: id, sinceSeq: 0 });
  await received(peer, "session.changed");
  await received(peer, "sessions.changed");
  return peer;
}

async function take(p: Peer, id: string): Promise<{ held: Held; grant: Json }> {
  const grant = await p.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id, "the grant");
  p.send({ type: "ack", replyTo: grant.id });
  return { held: new Held(bed, p, id, grant.lease.epoch), grant };
}

/** The holder gets the message that waits, answers it, and the conversation with it is stored. */
async function answers(h: Held): Promise<void> {
  const { id, prompt } = await h.peer.next("session.prompt");
  h.peer.send({ type: "ack", replyTo: id });
  await h.start(0, { promptId: prompt.promptId, source: "viewer" });
  await h.event(`msg:${prompt.promptId}:0`, "acp.update", copyOf(prompt.promptId));
  await h.text("Hi.");
  await h.end();
}

/** Rows that `fn` wrote, and how often it wrote a session. */
async function rows(fn: () => Promise<unknown>): Promise<{ all: number; sessions: number }> {
  const cursors: { q: string; c: { rowsWritten: number } }[] = [];
  await inApp((app) => {
    const { sql } = app.db;
    const exec = sql.exec.bind(sql);
    (sql as { exec: unknown }).exec = (q: string, ...args: never[]) => {
      const c = exec(q, ...args);
      cursors.push({ q, c });
      return c;
    };
  });
  await fn();
  return inApp((app) => {
    delete (app.db.sql as { exec?: unknown }).exec;
    return { all: cursors.reduce((n, { c }) => n + c.rowsWritten, 0), sessions: cursors.filter(({ q }) => q.includes("INTO sess ")).length };
  });
}

beforeAll(() => bed.open());
afterEach(async () => {
  await use(...PARTS);
  await bed.clean();
});
afterAll(() => bed.close());

it("the parts stand in the order of the contract", () => {
  const order = [stays, limits, silent, copies, jobs];
  expect(PARTS.map((p) => order.indexOf(p))).toEqual([0, 1, 2, 3, 4]); // toEqual takes one empty part for another
});

describe("when a part is called", () => {
  it("each moment once for each part, in their order", async () => {
    const calls: string[] = [];
    await use(noting("a", calls), noting("b", calls));
    const server = await bed.connect("machine");
    const h = await bed.session();
    expect(once(calls)).toEqual(["a registers laptop true", "b registers laptop true"]); // it asked for the lease: no message
    await say(h.id);
    expect(once(calls)).toEqual(["a asked", "b asked"]);
    await answers(h);
    expect(once(calls)).toEqual([]);
    await h.release();
    expect(once(calls)).toEqual(["a releases laptop true", "b releases laptop true"]);
    await pick(h.id, serverId());
    expect(once(calls)).toEqual(["a asked", "b asked"]);
    await say(h.id);
    await take(server, h.id);
    expect(once(calls)).toEqual(["a asked", "b asked", "a gives machine", "b gives machine"]);
    await bed.fire();
    expect(once(calls)).toEqual(["a tick", "b tick"]);
  });

  it("the moments of each look come in their order too", async () => {
    const calls: string[] = [];
    await use(noting("a", calls), noting("b", calls));
    const h = await bed.session();
    await say(h.id);
    calls.length = 0;
    await looks();
    for (const what of ["bars run", "adds", "next"]) {
      const names = calls.filter((c) => c.endsWith(` ${what}`)).map((c) => c[0]);
      expect(names.length, what).toBeGreaterThan(0);
      expect(names.join(""), what).toMatch(/^(ab)+$/);
    }
  });

  it("a lease.release of an old epoch, and a session.register that is refused, reach no part", async () => {
    const calls: string[] = [];
    const h = await bed.session();
    await use(noting("a", calls));
    const release = { type: "lease.release", sessionId: h.id, epoch: h.epoch + 1, continuation: { needed: false, reason: "none", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null }, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } };
    expect((await h.peer.request({ ...release })).result).toEqual({ stale: true });
    expect((await h.peer.request({ type: "session.register", session: { sessionId: h.id } })).type).toBe("error");
    expect(once(calls)).toEqual([]);
  });
});

describe("a part that says no", () => {
  it("`run`: nobody gets the session, the first reason shows, and it goes on when the part says yes", async () => {
    let shut = true;
    await use(bars("run", () => null), bars("run", () => (shut ? no("agent_not_available") : null)), bars("run", () => no("budget_exceeded")));
    const server = await bed.connect("machine");
    const h = await bed.session();
    await h.release();
    await pick(h.id, serverId());
    await say(h.id);
    expect(await view(h.id)).toMatchObject({ state: "paused", pausedReason: "agent_not_available", lease: null, queueLength: 1 });
    expect(await received(server, "lease.granted")).toEqual([]);
    shut = false;
    await looks();
    expect((await view(h.id)).pausedReason).toBe("budget_exceeded");
    await use();
    await looks();
    await take(server, h.id);
  });

  it("`run`: a device that holds the session gets no message meanwhile", async () => {
    await use(bars("run", () => no("agent_not_available")));
    const h = await bed.session();
    await say(h.id);
    expect(await received(h.peer, "session.prompt")).toEqual([]);
    expect((await rec(h.id)).queue).toMatchObject([{ state: "queued" }]);
    await use();
    await looks();
    await h.peer.next("session.prompt");
  });

  it("no part is asked about a device that cannot have the session", async () => {
    const calls: string[] = [];
    const h = await bed.session();
    await h.release();
    await h.peer.request({ type: "presence.sleeping", reason: "system_sleep" });
    await use(noting("a", calls));
    await say(h.id);
    expect((await view(h.id)).pausedReason).toBe("laptop_away");
    expect(calls).not.toContain("a bars run");
  });

  it("`pick`: 409 with the reason, and nothing changes; one that waits is no refusal", async () => {
    await bed.connect("machine");
    const h = await bed.session();
    await h.release();
    let answer: Lacks | null = no("budget_exceeded");
    await use(bars("pick", () => answer));
    const before = await rec(h.id);
    expect((await fails(runOn(bed.web, h.id, serverId()), 409, "machine_unavailable")).details).toEqual({ deviceId: serverId(), reason: "budget_exceeded" });
    expect(await rec(h.id)).toEqual(before);
    answer = await inApp((app): Lacks => ({ kind: "wait", device: app.devices.get(serverId())!, from: app.devices.get(laptopId())! }));
    await pick(h.id, serverId());
    expect((await rec(h.id)).staysInCloud).toBe(true);
  });

  it("`pick` now, while a reply runs: it goes on", async () => {
    await bed.connect("machine");
    const h = await bed.session();
    await say(h.id);
    const { id, prompt } = await h.peer.next("session.prompt");
    h.peer.send({ type: "ack", replyTo: id });
    await h.start(0, { promptId: prompt.promptId, source: "viewer" });
    await use(bars("pick", () => no("budget_exceeded")));
    await fails(runOn(bed.web, h.id, serverId(), "now"), 409, "machine_unavailable");
    expect((await view(h.id)).state).toBe("running");
    expect([await received(h.peer, "lease.revoke"), await received(h.peer, "session.cancel")]).toEqual([[], []]);
  });

  it("`offer`: hides `continueOn` alone, and the pick still works", async () => {
    await bed.connect("machine");
    const h = await bed.session();
    await h.release();
    await h.peer.request({ type: "presence.sleeping", reason: "system_sleep" });
    await say(h.id);
    expect(await view(h.id)).toMatchObject({ pausedReason: "laptop_away", continueOn: serverId() });
    await use(bars("offer", () => no("agent_not_available")));
    await looks();
    const hidden = await view(h.id);
    expect([hidden.pausedReason, hidden.continueOn]).toEqual(["laptop_away", undefined]);
    await pick(h.id, serverId());
  });

  it("`canSwitchToLaptop` follows `pick`, not `offer`", async () => {
    await bed.connect("machine");
    const h = await bed.session();
    await h.release();
    await pick(h.id, serverId());
    await use(bars("offer", () => no("agent_not_available")));
    await looks();
    expect((await view(h.id)).canSwitchToLaptop).toBe(true);
    await use(bars("pick", () => no("agent_not_available")));
    await looks();
    expect((await view(h.id)).canSwitchToLaptop).toBeUndefined();
  });
});

describe("what a part adds", () => {
  it("to the summary: one row and one message when it changed, none when it did not, also after a restart", async () => {
    const h = await bed.session();
    const peer = await page(h.id);
    let continues: string | undefined;
    await use({ adds: () => ({ continues }) }, { adds: () => ({}) });
    const told = async () => [(await received(peer, "session.changed")).map((m) => m.session.continues), (await received(peer, "sessions.changed")).length];
    const look = async () => (await rows(looks)).sessions;
    expect([await look(), await told()]).toEqual([0, [[], 0]]); // a field without a value is none
    continues = "one";
    expect([await look(), await told()]).toEqual([1, [["one"], 1]]);
    expect([await look(), await told()]).toEqual([0, [[], 0]]);
    await inApp((app) => app.resetCaches());
    expect([await look(), await told()]).toEqual([0, [[], 0]]);
    expect((await view(h.id)).continues).toBe("one");
    continues = undefined;
    expect([await look(), await told()]).toEqual([1, [[undefined], 1]]);
    expect((await rec(h.id)).derived).not.toHaveProperty("more");
  });

  it("a session of before has nothing added: no row and no message, and its record stays the same", async () => {
    const h = await bed.session();
    const peer = await page(h.id);
    const row = () => inApp((_app, state) => state.storage.sql.exec("SELECT data FROM sess WHERE id = ?", h.id).one()["data"]);
    const before = await row();
    await inApp((app) => app.resetCaches());
    expect((await rows(looks)).sessions).toBe(0);
    expect([await received(peer, "session.changed"), await received(peer, "sessions.changed")]).toEqual([[], []]);
    expect(await row()).toBe(before);
    expect(before).not.toContain('"more"');
  });

  it("to a grant and to a new session's message", async () => {
    await use({ gives: () => ({ first: 1 }) }, {}, { gives: (_ss, s) => ({ second: s.request !== null }) });
    const server = await bed.connect("machine");
    const h = await bed.session();
    await h.release();
    await pick(h.id, serverId());
    await say(h.id);
    expect((await take(server, h.id)).grant).toMatchObject({ first: 1, second: false, reason: "prompt" });
    await ok(call("POST", "/v1/sessions", web(), { idempotencyKey: nextKey(), agent: "claude", spaceId: bed.dep.space.spaceId, cwd: "", prompt: [{ type: "text", text: "go" }] }), 202);
    expect(await bed.laptop.next("session.create")).toMatchObject({ first: 1, second: true, agent: "claude" });
  });

  it("to the alarm: the earliest time of all, and `tick` ends it", async () => {
    const h = await bed.session();
    await h.release();
    const due = () => inApp((app) => app.sessions.nextDeadline(bed.clock.t));
    bed.clock.t += 60_000; // the connection of the test before is over
    expect(await due()).toBeNull();
    const at = bed.clock.t + 1000;
    let waits = true;
    await use({ next: () => null }, { next: () => (waits ? at : null), tick: (_ss, _s, now) => void (waits &&= now < at) }, { next: () => (waits ? at + 5000 : null) });
    expect(await due()).toBe(at);
    await looks();
    expect(await inApp((_app, state) => state.storage.getAlarm())).toBeLessThanOrEqual(at);
    bed.clock.t = at;
    await bed.fire();
    expect([waits, await due()]).toEqual([false, null]);
  });
});

describe("what it costs", () => {
  /** A reply, a move to the server and a release there, on a session of its own. */
  async function costs(server: Peer): Promise<Record<string, { all: number; sessions: number }>> {
    const h = await bed.session();
    const reply = await rows(async () => {
      await say(h.id);
      await answers(h);
    });
    let there!: Held;
    const move = await rows(async () => {
      await pick(h.id, serverId());
      await h.peer.next("lease.revoke");
      await h.release();
      await say(h.id);
      there = (await take(server, h.id)).held;
      await there.state("idle");
      await answers(there);
    });
    return { reply, move, release: await rows(() => there.release()) };
  }

  it("parts that add nothing write no row in a reply, a move and a release", async () => {
    const server = await bed.connect("machine");
    await use();
    await costs(server); // the first session of a day makes rows of its own
    const without = await costs(server);
    await use(noting("a", []), noting("b", []));
    expect(await costs(server)).toEqual(without);
  });
});
