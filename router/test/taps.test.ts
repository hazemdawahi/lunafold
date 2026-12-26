// What the owner taps arrives, and counts once (files-api.md §10.8, D-684, D-687): an answer while the device is away, the
// same question on two signed-in browsers, a message that is sent again, and a Stop that comes late. Real sockets, fake clock.
import { reset, runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, cookieOf, device, fails, key, ok, received, registers, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: 0 };
const SID = "b2b2b2b2-0000-4000-8000-000000000001";
const INSTANCE = "TAPS0000000000000000000001";
let dep: Deployment;
let web: Web;
let k = 90_000;

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000;
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
});
afterAll(() => setClock(null));

const stub = () => env.CONTROL.getByName("control");
const path = (rest = "") => `/v1/sessions/${SID}${rest}`;
const session = (): Promise<Json> => ok(call("GET", path(), { cookie: web.cookie }));
const events = async (type: string): Promise<Json[]> => (await ok(call("GET", path("/events?afterSeq=0"), { cookie: web.cookie }))).events.filter((e: Json) => e.type === type);
const event = async (eventKey: string, type: string, data: Json): Promise<Json> => ({ eventKey, type, ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data });
const turn = (turnId: string) => event(`turn:${turnId}:start`, "turn.started", { turnId, promptId: null, source: "terminal", prompt: null });
const ended = (turnId: string) => event(`turn:${turnId}:end`, "turn.ended", { turnId, stopReason: "end_turn", error: null });
const question = (requestId: string) =>
  event(`perm:${requestId}`, "permission.requested", {
    requestId,
    toolCall: { toolCallId: `call-${requestId}`, title: "make deploy" },
    options: [{ optionId: "allow", name: "Allow", kind: "allow_once" }, { optionId: "deny", name: "Deny", kind: "reject_once" }],
  });
const answer = (cookie: string, requestId: string, optionId: string) => call("POST", path(`/permissions/${requestId}`), { cookie }, { outcome: { outcome: "selected", optionId } });
const stop = async (body?: Json): Promise<Json> => ok(call("POST", path("/cancel"), { cookie: web.cookie }, body), 202);

/** The computer runs the session in a wrapped terminal. */
async function holder(): Promise<{ peer: Peer; epoch: number; says: (state: string, ...news: Json[]) => Promise<void> }> {
  const { peer } = await device(dep.laptop.token, "laptop", { instanceId: INSTANCE });
  await registers(peer, { sessionId: SID, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "tui", stateSync: "metadata", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: { kind: "tui", wrapped: true, pid: 5252 } });
  const { epoch } = (await peer.request({ type: "lease.request", sessionId: SID, kind: "tui", reason: "tui_started" })).result.lease;
  const says = async (state: string, ...news: Json[]): Promise<void> => {
    if (news.length > 0) expect((await peer.request({ type: "session.events", sessionId: SID, epoch, events: news })).type).toBe("ack");
    expect((await peer.request({ type: "session.state", sessionId: SID, epoch, state })).type).toBe("ack");
  };
  return { peer, epoch, says };
}

/** Another browser of the owner, signed in with the same passkey a moment ago. */
async function otherBrowser(): Promise<string> {
  const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) });
  const cookie = cookieOf(res);
  await ok(res);
  return cookie!;
}

describe("an answer", () => {
  it("counts once from two browsers: the first one wins, the other one sees what was said, and the device hears one", async () => {
    const { peer, says } = await holder();
    await says("awaiting_permission", await turn("t1"), await question("p1"));
    await stepUp(web);
    const desktop = await otherBrowser();
    const page = (await viewer(desktop, ["sessions"])).peer;
    await page.request({ type: "session.subscribe", sessionId: SID, sinceSeq: 0 });
    const both = await Promise.all([answer(web.cookie, "p1", "allow"), answer(desktop, "p1", "deny")]);
    expect(both.map((r) => r.status).sort()).toEqual([200, 409]);
    const won = both[0].status === 200 ? "allow" : "deny";
    expect((await fails(both.find((r) => r.status === 409)!, 409, "already_resolved")).details).toEqual({ same: false });
    // The same tap once more changes nothing either, and its page hears whether it is the one that counted.
    for (const option of ["allow", "deny"]) expect((await fails(answer(web.cookie, "p1", option), 409, "already_resolved")).details).toEqual({ same: option === won });
    const seen = await page.wait((m) => m.type === "session.events" && m.events.some((e: Json) => e.type === "permission.resolved"), "the answer on the desktop");
    expect(seen.events.find((e: Json) => e.type === "permission.resolved").data.outcome).toEqual({ outcome: "selected", optionId: won });
    expect(await events("permission.resolved")).toHaveLength(1);
    expect(await received(peer, "session.permission_response")).toMatchObject([{ requestId: "p1", outcome: { optionId: won } }]);
  });

  it("given while the device is away waits for it, and a page that comes back sees what is still open", async () => {
    const { peer, epoch, says } = await holder();
    await says("awaiting_permission", await turn("t1"), await question("p1"), await question("p2"));
    await stepUp(web);
    peer.close();
    await expect.poll(async () => (await answer(web.cookie, "p1", "allow")).status, { timeout: 10_000 }).toBeOneOf([200, 409]);
    await fails(answer(web.cookie, "p1", "deny"), 409, "already_resolved");
    const page = (await viewer(web.cookie, ["sessions"])).peer;
    await page.request({ type: "session.subscribe", sessionId: SID, sinceSeq: 0 });
    expect((await page.next("session.changed")).session.permissions.map((p: Json) => p.requestId)).toEqual(["p2"]);

    // The same process comes back within its lease, twice: until it said that it has the answer it gets it again.
    for (let i = 0; i < 2; i++) {
      const back = await device(dep.laptop.token, "laptop", { instanceId: INSTANCE, held: [{ sessionId: SID, epoch }] });
      expect(back.welcome.leases.map((l: Json) => l.epoch)).toEqual([epoch]);
      const got = await back.peer.next("session.permission_response");
      expect(got).toMatchObject({ sessionId: SID, epoch, requestId: "p1", outcome: { outcome: "selected", optionId: "allow" } });
      if (i === 1) back.peer.send({ type: "ack", replyTo: got.id });
      await back.peer.request({ type: "from.a.newer.version" });
      back.peer.close();
    }
    const last = await device(dep.laptop.token, "laptop", { instanceId: INSTANCE, held: [{ sessionId: SID, epoch }] });
    expect(await received(last.peer, "session.permission_response")).toEqual([]);
  });

  it("to a question whose device went away for good is refused, and the conversation says how the question ended", async () => {
    const { peer, says } = await holder();
    await says("awaiting_permission", await turn("t1"), await question("p1"));
    expect((await peer.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 20_000 })).type).toBe("ack");
    peer.close();
    await expect.poll(async () => {
      clock.t += DEFAULTS.leaseTtlMs + 60_000;
      await runDurableObjectAlarm(stub());
      return (await session()).pendingInputs;
    }, { timeout: 10_000 }).toBe(0);
    expect((await events("permission.resolved")).map((e) => [e.data.requestId, e.data.outcome, e.data.by])).toEqual([["p1", { outcome: "cancelled" }, "router"]]);
    await stepUp(web);
    await fails(answer(web.cookie, "p1", "allow"), 409, "input_closed");
  });
});

it("a message that is sent again with its key is one message; with another key it is another one", async () => {
  const { peer } = await device(dep.laptop.token, "laptop");
  await registers(peer, { sessionId: SID, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null });
  const send = (idempotencyKey: string) => ok(call("POST", path("/prompt"), { cookie: web.cookie }, { idempotencyKey, content: [{ type: "text", text: "deploy to staging" }] }), 202);
  const one = key(++k);
  const [a, b] = await Promise.all([send(one), send(one)]);
  expect(b.prompt.promptId).toBe(a.prompt.promptId);
  expect((await session()).queueLength).toBe(1);
  expect((await send(key(++k))).prompt.promptId).not.toBe(a.prompt.promptId);
  expect((await session()).queueLength).toBe(2);
});

describe("a Stop", () => {
  it("with the id of the reply before stops nothing; with its own, or without one, it stops the reply that runs", async () => {
    const { peer, says } = await holder();
    await says("running", await turn("t1"));
    await says("idle", await ended("t1"));
    expect(await stop({ turnId: "t1" }), "no reply runs").toEqual({ sent: false });
    await says("running", await turn("t2"));
    expect(await stop({ turnId: "t1" })).toEqual({ sent: false });
    expect(await received(peer, "session.cancel")).toEqual([]);
    expect(await stop({ turnId: "t2" })).toEqual({ sent: true });
    expect(await received(peer, "session.cancel")).toMatchObject([{ sessionId: SID, reason: "owner", turnId: "t2" }]);
    expect(await stop()).toEqual({ sent: true });
    const [old] = await received(peer, "session.cancel");
    expect(old).not.toHaveProperty("turnId");
    await fails(call("POST", path("/cancel"), { cookie: web.cookie }, { turnId: 5 }), 422, "invalid_request");
  });

  it("that is sent again while the computer is away reaches it once", async () => {
    const { peer, epoch, says } = await holder();
    await says("running", await turn("t1"));
    peer.close();
    for (let i = 0; i < 2; i++) expect(await stop({ turnId: "t1" })).toEqual({ sent: true });
    const back = await device(dep.laptop.token, "laptop", { instanceId: INSTANCE, held: [{ sessionId: SID, epoch }] });
    const got = await received(back.peer, "session.cancel");
    expect(got).toMatchObject([{ sessionId: SID, epoch, turnId: "t1" }]);
    back.peer.send({ type: "ack", replyTo: got[0].id });
    await back.peer.request({ type: "from.a.newer.version" });
    // The reply went on all the same, and he taps once more.
    expect(await stop({ turnId: "t1" })).toEqual({ sent: true });
    expect(await received(back.peer, "session.cancel")).toHaveLength(1);
  });

  it("between two replies stops nothing, also while the next message is on its way", async () => {
    const { peer, epoch, says } = await holder();
    await says("running", await turn("t1"), await ended("t1"));
    // The holder says `running` before the start of its next reply came: nobody can have meant that one.
    expect(await stop({ turnId: "t1" })).toEqual({ sent: false });
    expect(await received(peer, "session.cancel")).toEqual([]);
    expect(epoch).toBeGreaterThan(0);
  });

  it("of a reply that was cut and waits to go on drops it, by the id that the page last saw", async () => {
    const { peer, says } = await holder();
    await says("running", await turn("t0"), await ended("t0"), await turn("t1"));
    peer.close();
    await expect.poll(async () => {
      clock.t += DEFAULTS.leaseTtlMs + 60_000;
      await runDurableObjectAlarm(stub());
      return (await session()).lease;
    }, { timeout: 10_000 }).toBeNull();
    expect(await stop({ turnId: "t0" })).toEqual({ sent: false });
    expect(await stop({ turnId: "t1" })).toEqual({ sent: true });
    expect(await stop({ turnId: "t1" }), "it waits no longer").toEqual({ sent: false });
  });
});
