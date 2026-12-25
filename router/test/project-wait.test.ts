// A message that waits until its project is ready (environment.md §10.1, D-789) stays in the hub's queue until its agent
// gets it, so it goes to the next holder when that one is gone. Real sockets under a fake clock.
import { reset, runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, afterEach, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, key, ok, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: 0 };
const id = "4e000000-0000-4000-8000-000000000001";
let dep: Deployment;
let web: Web;
let n = 0;
let mac: Peer = null!;

const session = (sid = id): Promise<Json> => ok(call("GET", `/v1/sessions/${sid}`, { cookie: web.cookie }));
const chat = async (): Promise<Json[]> => (await ok(call("GET", `/v1/sessions/${id}/events?afterSeq=0`, { cookie: web.cookie }))).events;
const acked = async (msg: Json): Promise<Json> => {
  const answer = await mac.request(msg);
  expect(answer, JSON.stringify(answer)).toMatchObject({ type: "ack" });
  return answer.result;
};
const registration = (more: Json = {}): Json => ({ type: "session.register", session: { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "shop", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null, ...more } });
const says = (epoch: number, state: string) => acked({ type: "session.state", sessionId: id, epoch, state, turnId: null, snapshot: null });
const starts = async (epoch: number, promptId: string, waits: boolean, turnId = "trn_1") => {
  const data = { turnId, promptId: waits ? null : promptId, source: "viewer", prompt: [{ type: "text", text: "fix it" }], ...(waits ? { waits: promptId } : {}) };
  await acked({ type: "session.events", sessionId: id, epoch, events: [{ eventKey: `turn:${turnId}:start`, type: "turn.started", ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data }] });
};
const release = (epoch: number, continuation: Json = {}) =>
  acked({ type: "lease.release", sessionId: id, epoch, continuation: { needed: false, reason: "sleep", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null, ...continuation }, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } });
const prompt = async (text = "fix it"): Promise<string> =>
  (await ok(call("POST", `/v1/sessions/${id}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++n), content: [{ type: "text", text }] }), 202)).prompt.promptId;
const granted = async (): Promise<Json> => {
  const grant = await mac.next("lease.granted");
  mac.send({ type: "ack", replyTo: grant.id });
  return grant;
};
const stop = (): Promise<Json> => ok(call("POST", `/v1/sessions/${id}/cancel`, { cookie: web.cookie }, {}), 202);
/** Its lease runs out, and it is back a moment later. */
const comesBack = async (): Promise<void> => {
  mac.close();
  await mac.waitClosed();
  clock.t += DEFAULTS.leaseTtlMs + DEFAULTS.wsCloseGraceMs;
  await runDurableObjectAlarm(env.CONTROL.getByName("control"));
  mac = (await device(dep.laptop.token, "laptop")).peer;
};
/** A message reaches the device; with `waits` its project is not ready yet. Returns the message's id and the epoch. */
async function sent(waits: boolean): Promise<[string, number]> {
  await acked(registration());
  const { lease } = await acked({ type: "lease.request", sessionId: id, kind: "acp", reason: "local_new" });
  await says(lease.epoch, "idle");
  const promptId = await prompt();
  const m = await mac.next("session.prompt");
  mac.send({ type: "ack", replyTo: m.id });
  await starts(lease.epoch, promptId, waits);
  await says(lease.epoch, "running");
  return [promptId, lease.epoch];
}

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000;
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  mac = (await device(dep.laptop.token, "laptop")).peer;
});
afterEach(() => mac.close());
afterAll(() => setClock(null));

describe("a message that waits for its project", () => {
  it("goes to the next holder as it is when the device is gone", async () => {
    const [promptId, epoch] = await sent(true);
    expect(await session()).toMatchObject({ state: "running", queue: [], queueLength: 0, currentTurn: { turnId: "trn_1", promptId } });
    await comesBack();
    expect((await chat()).find((e) => e.type === "turn.ended")).toMatchObject({ data: { turnId: "trn_1", stopReason: "lease_lost" } });
    const grant = await granted();
    expect(grant.continuation).toBeNull();
    await says(grant.lease.epoch, "idle");
    expect((await mac.next("session.prompt")).prompt).toMatchObject({ promptId, deliveredEpoch: epoch, content: [{ type: "text", text: "fix it" }] });
  });

  it("goes on as a reply that was cut once the agent has it", async () => {
    const [promptId, epoch] = await sent(true);
    await starts(epoch, promptId, false);
    await comesBack();
    expect((await granted()).continuation).toMatchObject({ needed: true, turnId: "trn_1", turnState: "mid_turn" });
    expect(await session()).toMatchObject({ queue: [] });
  });

  // The conversation can have it since that wait: an agent of a new session wrote it down as the session left.
  it("belongs to the reply that first waited with it, for whoever looks for it in the conversation later", async () => {
    const [promptId, epoch] = await sent(true);
    await release(epoch);
    const { lease } = await granted();
    await says(lease.epoch, "idle");
    await mac.next("session.prompt");
    await starts(lease.epoch, promptId, true, "trn_2");
    await starts(lease.epoch, promptId, false, "trn_2");
    await comesBack();
    expect((await granted()).continuation).toMatchObject({ needed: true, turnId: "trn_1", prompt: { promptId } });
  });

  it("is in the queue again after a release that has no reply to go on with", async () => {
    const [promptId, epoch] = await sent(true);
    const next = await prompt("and then this");
    await release(epoch);
    expect((await chat()).find((e) => e.type === "turn.ended")).toMatchObject({ data: { stopReason: "handoff" } });
    expect((await session()).queue.map((q: Json) => q.promptId)).toEqual([promptId, next]);
    expect((await granted()).continuation).toBeNull();
  });
});

describe("Stop while a message waits for its project", () => {
  // Its holder never said how that ended: the owner's Stop counts, and nobody runs the message.
  for (const [how, ends] of [["is gone", (_epoch: number) => comesBack()], ["gives the session back", (epoch: number) => release(epoch).then(() => undefined)]] as const) {
    it(`takes the message out of the queue when the device ${how}`, async () => {
      const [, epoch] = await sent(true);
      const next = await prompt("and then this");
      expect(await stop()).toEqual({ sent: true });
      await ends(epoch);
      expect((await chat()).filter((e) => e.type === "turn.ended")).toMatchObject([{ data: { turnId: "trn_1", stopReason: "cancelled" } }]);
      const grant = await granted();
      expect(grant.continuation).toBeNull();
      await says(grant.lease.epoch, "idle");
      expect((await mac.next("session.prompt")).prompt).toMatchObject({ promptId: next });
      expect(await session()).toMatchObject({ queueLength: 1 });
    });
  }

  it("counts too when the agent gets the message in that moment", async () => {
    const [promptId, epoch] = await sent(true);
    await stop();
    await starts(epoch, promptId, false);
    await comesBack();
    expect((await chat()).filter((e) => e.type === "turn.ended")).toMatchObject([{ data: { stopReason: "cancelled" } }]);
    expect(await session()).toMatchObject({ state: "idle", lease: null, queue: [] });
  });
});

describe("Stop while a cut reply waits on its device", () => {
  it("reaches the device, and the reply does not go on", async () => {
    await sent(false);
    await comesBack();
    const { lease, continuation } = await granted();
    expect(continuation.needed).toBe(true);
    expect(await stop()).toEqual({ sent: true });
    expect(await mac.next("session.cancel")).toMatchObject({ sessionId: id, epoch: lease.epoch });
    await release(lease.epoch);
    expect(await session()).toMatchObject({ state: "idle", lease: null });
    expect(await stop()).toEqual({ sent: false });
  });
});

describe("Try again for a new session whose agent ended before its first message", () => {
  const begins = async (waits: boolean, stopped = false): Promise<void> => {
    const body = { idempotencyKey: key(++n), agent: "claude", spaceId: dep.space.spaceId, cwd: "", prompt: [{ type: "text", text: "fix it" }], agentModeId: "plan" };
    const { requestId } = await ok(call("POST", "/v1/sessions", { cookie: web.cookie }, body), 202);
    const create = await mac.next("session.create");
    mac.send({ type: "ack", replyTo: create.id });
    await acked(registration({ requestId, cwd: "" }));
    await starts(create.lease.epoch, create.prompt.promptId, waits);
    await prompt("and then this");
    await says(create.lease.epoch, "running");
    if (stopped) await stop();
    const data = { error: { code: "session_not_found", message: "no conversation", retryable: false } };
    await acked({ type: "session.events", sessionId: id, epoch: create.lease.epoch, events: [{ eventKey: "err:1", type: "session.error", ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data }] });
    await release(create.lease.epoch);
    expect(await session()).toMatchObject({ state: "error" });
  };
  const again = (): Promise<Json> => ok(call("POST", `/v1/sessions/${id}/retry`, { cookie: web.cookie }, {}), 202);

  it("starts another one with all its words, in its mode", async () => {
    await begins(true);
    const { request } = await again();
    const create = await mac.next("session.create");
    expect(create).toMatchObject({ requestId: request.requestId, agentModeId: "plan", prompt: { content: [{ type: "text", text: "fix it" }, { type: "text", text: "and then this" }] } });
    expect(create.prompt.deliveredEpoch).toBeUndefined();
    await fails(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }), 404, "session_not_found");
  });

  it("starts another one with the words that he did not stop", async () => {
    await begins(true, true);
    await again();
    expect((await mac.next("session.create")).prompt.content).toEqual([{ type: "text", text: "and then this" }]);
  });

  it("keeps the session that had a message", async () => {
    await begins(false);
    expect(await again()).not.toHaveProperty("request");
    expect(await session()).toMatchObject({ sessionId: id });
  });
});
