// One machine at a time for a session (modes.md §2, §5.4, §5.6; D-401, D-403, D-404): the next machine waits until the
// old one said that it stopped or its time ran out, and two computers never share one identity. Real sockets under a
// fake clock that moves second by second; every test has its own deployment.
import { evictDurableObject, reset, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, afterEach, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, connect, fails, instanceId, key, ok, registers, runOn, sleep, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const TTL = DEFAULTS.leaseTtlMs;
/** Three running systems (`hello.bootId`). */
const [A, B, C] = ["a", "b", "c"].map((c) => c.repeat(32)) as [string, string, string];

const clock = { t: Date.now() };
let fake: FakeMachineProvider;
let dep: Deployment;
let web: Web;
let peers: Peer[] = [];
let n = 0;
const nextSid = () => `0e400000-0000-4000-8000-${String(++n).padStart(12, "0")}`;
const stub = () => env.CONTROL.getByName("control");

beforeEach(async () => {
  await reset();
  clock.t = Math.max(Date.now(), clock.t);
  setClock(() => clock.t);
  fake = new FakeMachineProvider("fly", "paid");
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
});
afterEach(async () => {
  for (const p of peers) p.close();
  peers = [];
  await sleep(10);
});
afterAll(() => {
  setClock(null);
  setProviderFactory(null);
});

async function advance(ms: number): Promise<void> {
  clock.t += ms;
  await runDurableObjectAlarm(stub());
}

/** Says hello on a new connection; `answer` is the welcome, the error or `device.copied`. */
async function hello(token: string, role: "laptop" | "machine", extra: Json = {}): Promise<{ peer: Peer; answer: Json; id: string }> {
  const peer = await connect("/v1/ws/device", { token });
  peers.push(peer);
  const id: string = extra.instanceId ?? instanceId();
  const answer = await peer.request({ type: "hello", role, instanceId: id, appVersion: "0.1.0", os: "linux", arch: "arm64", agents: [], ...extra });
  return { peer, answer, id };
}
const laptop = (extra: Json = { bootId: A }) => hello(dep.laptop.token, "laptop", extra);
const machine = (extra: Json = { bootId: B }) => hello(dep.machine.token, "machine", extra);

/** A sign of life. Its answer also means that everything the router sent this peer before has arrived. */
const alive = (p: Peer) => p.request({ type: "lease.renew", leases: [] });
const grantOf = (p: Peer, sid: string): Json => p.messages.find((m) => m.type === "lease.granted" && m.lease.sessionId === sid);

/** Moves the clock second by second until `p` is granted `sid`; the time since `from` then, null after `max`. */
async function grantedAfter(p: Peer, sid: string, from: number, max = 2 * TTL): Promise<number | null> {
  for (;;) {
    await alive(p);
    if (grantOf(p, sid)) return clock.t - from;
    if (clock.t - from >= max) return null;
    await advance(1000);
  }
}

const registration = (sid: string): Json => ({
  sessionId: sid, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null,
});

/** `p` runs a reply in a new session and has just renewed its lease; returns the epoch. */
async function runReply(p: Peer, sid: string): Promise<number> {
  await registers(p, registration(sid));
  const lease = (await p.request({ type: "lease.request", sessionId: sid, kind: "acp", reason: "local_new" })).result.lease;
  await tells(p, sid, lease.epoch, `turn:${sid}`, "turn.started", { turnId: sid, promptId: null, source: "terminal", prompt: null });
  await p.request({ type: "session.state", sessionId: sid, epoch: lease.epoch, state: "running" });
  expect(await renews(p, sid, lease.epoch)).toBe(true);
  return lease.epoch;
}
const tells = async (p: Peer, sid: string, epoch: number, eventKey: string, type: string, data: Json) =>
  p.request({ type: "session.events", sessionId: sid, epoch, events: [{ eventKey, type, ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data }] });
const renews = async (p: Peer, sid: string, epoch: number): Promise<boolean> => (await p.request({ type: "lease.renew", leases: [{ sessionId: sid, epoch }] })).result.leases[0].ok;
const release = (p: Peer, sid: string, epoch: number) =>
  p.request({
    type: "lease.release",
    sessionId: sid,
    epoch,
    continuation: { needed: true, reason: "mode_change", turnState: "mid_turn", turnId: sid, cutAt: clock.t, fromDeviceId: null },
    resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null },
  });

/** The owner picks where the session runs; a reply that runs elsewhere is cut (modes.md §4.1). */
const pick = (sid: string, to: "laptop" | "machine") => ok(runOn(web, sid, dep[to].device.deviceId, "now"), 202);
/** `p` hears that it must stop, so its deadline runs (modes.md §5.6), and hangs: it never says that its agent is gone. */
async function hangs(p: Peer): Promise<void> {
  p.send({ type: "ack", replyTo: (await p.next("lease.revoke")).id });
  await alive(p);
}
const session = (sid: string): Promise<Json> => ok(call("GET", `/v1/sessions/${sid}`, { cookie: web.cookie }));
const prompt = (sid: string) => ok(call("POST", `/v1/sessions/${sid}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++n), content: [{ type: "text", text: "hi" }] }), 202);
const warnings = async (code: string): Promise<Json[]> => (await ok(call("GET", "/v1/status", { cookie: web.cookie }))).warnings.filter((w: Json) => w.code === code);

describe("the next machine waits for the old one (D-401)", () => {
  it("a revoke deadline hands on no earlier than the old lease's time, and starts the machine meanwhile", async () => {
    const sid = nextSid();
    const { peer: old } = await laptop();
    await runReply(old, sid);
    const from = clock.t;
    await advance(1000);
    await pick(sid, "machine");
    await hangs(old);
    expect(fake.calls).not.toContain("start");
    await advance(DEFAULTS.revokeDeadlineMs);
    expect(await session(sid)).toMatchObject({ state: "handoff", lease: null });
    expect(fake.calls).toContain("start");
    const { peer: next } = await machine();
    expect(await grantedAfter(next, sid, from, TTL - 2000)).toBeNull();
    // The alarm is set for that moment, not for the next regular check.
    expect(await runInDurableObject(stub(), (_i, state) => state.storage.getAlarm())).toBe(from + TTL);
    expect(await grantedAfter(next, sid, from)).toBe(TTL);
    expect(grantOf(next, sid)).toMatchObject({ lease: { epoch: 2 }, continuation: { needed: true, turnState: "mid_turn" } });
  });

  it("a holder that does not hear of the pick keeps its lease, and nobody waits longer than that", async () => {
    const sid = nextSid();
    const { peer: next } = await machine();
    const { peer: old } = await laptop();
    await runReply(old, sid);
    const from = clock.t;
    await advance(1000);
    await pick(sid, "machine"); // on a dead link nobody answers the revoke
    expect(await grantedAfter(next, sid, from, DEFAULTS.revokeDeadlineMs + 5000)).toBeNull();
    expect(await session(sid)).toMatchObject({ state: "handoff", lease: { holderDeviceId: dep.laptop.device.deviceId } });
    expect(await grantedAfter(next, sid, from)).toBe(TTL);
  });

  it("the old holder's late release ends the wait", async () => {
    const sid = nextSid();
    const { peer: next } = await machine();
    const { peer: old } = await laptop();
    const epoch = await runReply(old, sid);
    const from = clock.t;
    await pick(sid, "machine");
    await hangs(old);
    expect(await grantedAfter(next, sid, from, DEFAULTS.revokeDeadlineMs + 3000)).toBeNull();
    // Only its word about that lease counts.
    expect((await release(old, sid, epoch + 7)).result).toEqual({ stale: true });
    expect((await release(next, sid, epoch)).result).toEqual({ stale: true });
    await alive(next);
    expect(grantOf(next, sid)).toBeUndefined();
    expect((await release(old, sid, epoch)).result).toEqual({ stale: true });
    await alive(next);
    expect(grantOf(next, sid)).toMatchObject({ lease: { epoch: epoch + 1 }, continuation: { needed: true } });
  });

  it("the old holder's own process waits for nothing", async () => {
    const sid = nextSid();
    const { peer: old } = await laptop();
    const epoch = await runReply(old, sid);
    await pick(sid, "machine");
    await hangs(old);
    await advance(DEFAULTS.revokeDeadlineMs);
    expect((await session(sid)).lease).toBeNull();
    await pick(sid, "laptop");
    await alive(old);
    expect(grantOf(old, sid)).toMatchObject({ lease: { epoch: epoch + 1 } });
  });

  it("a removed device's session waits for its time, also after a restart of the router", async () => {
    const extra = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Second" }), 201);
    const sid = nextSid();
    const { peer: old } = await hello(extra.token, "laptop", { bootId: C });
    await runReply(old, sid);
    const from = clock.t;
    await advance(1000);
    await ok(call("DELETE", `/v1/devices/${extra.device.deviceId}`, { token: dep.admin.token }), 204);
    expect((await old.waitClosed()).code).toBe(4401);
    await evictDurableObject(stub(), { webSockets: "close" });
    const { peer: next } = await laptop();
    await prompt(sid); // its cut reply does not go on by itself on another computer (new-laptop.test.ts)
    expect(await grantedAfter(next, sid, from)).toBe(TTL);
  });

  it("a terminal that asks meanwhile hears who may still run it", async () => {
    const sid = nextSid();
    const { peer: old } = await machine();
    const { peer: next } = await laptop();
    await runReply(old, sid);
    const from = clock.t;
    await pick(sid, "laptop");
    await hangs(old);
    await advance(DEFAULTS.revokeDeadlineMs);
    const asked = await next.request({ type: "lease.request", sessionId: sid, kind: "tui", reason: "tui_prompt" });
    expect(asked).toMatchObject({ type: "error", code: "lease_held", details: { holderDeviceId: dep.machine.device.deviceId, holderKind: "machine" } });
    expect(await grantedAfter(next, sid, from)).toBe(TTL);
  });

  it("a terminal that has the session open gets it back no earlier", async () => {
    const sid = nextSid();
    const { peer: old } = await machine();
    const { peer: next } = await laptop();
    const epoch = await runReply(old, sid);
    await tells(old, sid, epoch, `turn:${sid}:end`, "turn.ended", { turnId: sid, stopReason: "end_turn", error: null });
    await old.request({ type: "session.state", sessionId: sid, epoch, state: "idle" });
    await registers(next, { ...registration(sid), kind: "tui", attached: { kind: "tui", wrapped: true } });
    const from = clock.t;
    await pick(sid, "laptop");
    await hangs(old);
    expect(await grantedAfter(next, sid, from)).toBe(TTL);
    expect(grantOf(next, sid)).toMatchObject({ reason: "bring_back", lease: { kind: "tui" }, continuation: null });
  });

  it("a drain deadline waits for the machine's lease", async () => {
    const sid = nextSid();
    const { peer: old } = await machine();
    await runReply(old, sid);
    const from = clock.t;
    const { peer: next } = await laptop();
    await advance(1000);
    await ok(call("POST", "/v1/machine/stop", { cookie: web.cookie }, { force: true }), 202);
    await old.next("device.drain");
    expect(await grantedAfter(next, sid, from, DEFAULTS.revokeDeadlineMs + 2000)).toBeNull();
    expect((await session(sid)).lease).toBeNull();
    await pick(sid, "laptop"); // the server stays off: the owner goes on here
    expect(await grantedAfter(next, sid, from)).toBe(TTL);
  });

  it("a lease that runs out by itself leaves nothing to wait for", async () => {
    const sid = nextSid();
    const { peer: next } = await machine();
    const { peer: old } = await laptop();
    await runReply(old, sid);
    const from = clock.t;
    old.close();
    await pick(sid, "machine");
    expect(await grantedAfter(next, sid, from)).toBe(TTL);
  });
});

describe("two computers never share one identity (D-403)", () => {
  it("a new process of the same system closes the first and gets its sessions at once", async () => {
    const sid = nextSid();
    const first = await laptop();
    const epoch = await runReply(first.peer, sid);
    const second = await laptop();
    expect(second.answer).toMatchObject({ type: "welcome", leases: [] });
    expect((await first.peer.waitClosed()).code).toBe(4409);
    await alive(second.peer);
    expect(grantOf(second.peer, sid)).toMatchObject({ lease: { epoch: epoch + 1 } });
    expect(await warnings("duplicate_instance"), "the first one may have been killed").toEqual([]);
    // It runs all the same, and comes back after its wait (stream.md §4.3).
    await advance(DEFAULTS.reconnectMaxMs);
    await alive(second.peer);
    await laptop({ bootId: A, instanceId: first.id });
    expect((await second.peer.waitClosed()).code).toBe(4409);
    expect(await warnings("duplicate_instance")).toHaveLength(1);
  });

  it.each([
    ["at once", 0, { bootId: A }],
    ["just before the hub calls it offline", DEFAULTS.offlineAfterMs, { bootId: A }],
    ["at once, and names no system", 0, {}],
  ])("a program that was killed and is back %s runs once, also when the hub never heard its line end", async (_what, ms, system) => {
    let last = await laptop(system);
    // Twice, and each time the hub starts again and the newest process connects anew.
    for (let i = 0; i < 2; i++) {
      await advance(ms);
      const next = await laptop(system);
      expect(next.answer.type).toBe("welcome");
      expect((await last.peer.waitClosed()).code).toBe(4409);
      await evictDurableObject(stub());
      last = await laptop({ ...system, instanceId: next.id });
      expect(last.answer.type).toBe("welcome");
    }
    expect(await warnings("duplicate_instance")).toEqual([]);
  });

  it.each([
    ["is there", 0, 1],
    ["went silent", DEFAULTS.offlineAfterMs + 1, 0],
  ])("the replaced process speaks again while the newer one %s: %i ms, %i warnings", async (_what, silent, count) => {
    const first = await machine({ bootId: A });
    const second = await machine({ bootId: A });
    await evictDurableObject(stub()); // who was replaced is stored
    await alive(second.peer);
    clock.t += silent;
    expect((await machine({ bootId: A, instanceId: first.id })).answer.type).toBe("welcome");
    expect(await warnings("duplicate_instance")).toHaveLength(count);
  });

  it("the warning that a device runs twice goes with the device", async () => {
    const first = await machine({ bootId: A });
    await machine({ bootId: A });
    await machine({ bootId: A, instanceId: first.id });
    expect((await warnings("duplicate_instance")).map((w) => w.details.deviceId)).toEqual([dep.machine.device.deviceId]);
    await ok(call("DELETE", `/v1/devices/${dep.machine.device.deviceId}`, { token: dep.admin.token }), 204);
    expect(await warnings("duplicate_instance")).toEqual([]);
  });

  it("it also ends the wait for a lease that its earlier process lost", async () => {
    const sid = nextSid();
    const { peer: next } = await machine();
    const { peer: old } = await laptop();
    await runReply(old, sid);
    await pick(sid, "machine");
    await hangs(old);
    await advance(DEFAULTS.revokeDeadlineMs);
    await alive(next);
    expect(grantOf(next, sid)).toBeUndefined();
    await laptop(); // the daemon started again: the process that may still have run it is gone
    await alive(next);
    expect(grantOf(next, sid)).toBeDefined();
  });

  it("devices that do not name their system: the newest process wins, as before", async () => {
    for (const [one, two] of [[{}, {}], [{ bootId: A }, {}], [{}, { bootId: B }]]) {
      const sid = nextSid();
      const first = await laptop(one);
      await runReply(first.peer, sid);
      const second = await laptop(two);
      expect(second.answer.type).toBe("welcome");
      await alive(second.peer);
      expect(grantOf(second.peer, sid)).toBeDefined();
      second.peer.close();
      await second.peer.waitClosed();
    }
  });

  it("another system waits while the first is alive, then hears that it is a copy; the first keeps all it runs", async () => {
    const sid = nextSid();
    const first = await machine({ bootId: A });
    const epoch = await runReply(first.peer, sid);
    const copy = await machine({ bootId: B });
    expect(copy.answer).toMatchObject({ type: "error", code: "unavailable", retryable: true, retryAfterMs: DEFAULTS.duplicateCheckMs });
    expect((await copy.peer.waitClosed()).code).toBe(4429);
    // It came back early, before a sign of life of the first: that proves nothing yet.
    await advance(1000);
    const early = await machine({ bootId: B, instanceId: copy.id });
    expect(early.answer.code).toBe("unavailable");
    await advance(9000);
    expect(await renews(first.peer, sid, epoch)).toBe(true); // a heartbeat of the first
    await advance(5000);
    const again = await machine({ bootId: B, instanceId: copy.id });
    expect(again.answer).toMatchObject({ type: "device.copied", deviceName: "cloud", expiresAt: clock.t + DEFAULTS.enrollmentCodeTtlMs });
    expect(again.answer.enrollmentCode).toMatch(/^lfe_/);
    expect((await again.peer.waitClosed()).code).toBe(4403);
    expect(first.peer.closed).toBeNull();
    expect(await renews(first.peer, sid, epoch)).toBe(true);
    expect(await session(sid)).toMatchObject({ state: "running", epoch });
  });

  it("the code makes servers of their own, one per copy, and leaves the first one as it is", async () => {
    const INFO = { appVersion: "0.1.0", os: "linux", arch: "arm64" };
    const enroll = (code: string) => call("POST", "/v1/enroll", {}, { code, ...INFO });
    const first = await machine({ bootId: A });
    const b = await machine({ bootId: B });
    const c = await machine({ bootId: C }); // two servers made from one disk
    await advance(10_000);
    await alive(first.peer);
    const code = async (x: { id: string }, bootId: string): Promise<string> => (await machine({ bootId, instanceId: x.id })).answer.enrollmentCode;
    const lost = await code(b, B);
    const got = await code(b, B); // it did not hear the first answer
    const other = await code(c, C);
    await fails(enroll(lost), 401, "code_invalid");
    const second = await ok(enroll(got), 201);
    clock.t += 1000;
    await fails(enroll(got), 401, "code_invalid");
    const third = await ok(enroll(other), 201);
    expect([second.device.name, third.device.name]).toEqual(["cloud 2", "cloud 3"]);
    const devices = (await ok(call("GET", "/v1/devices", { cookie: web.cookie }))).devices.filter((d: Json) => d.kind === "machine" && d.revokedAt === null);
    expect(devices.map((d: Json) => d.name).sort()).toEqual(["cloud", "cloud 2", "cloud 3"]);
    for (const token of [dep.machine.token, second.token, third.token]) await ok(call("GET", "/v1/status", { token }));
    expect((await hello(second.token, "machine", { bootId: B })).answer).toMatchObject({ type: "welcome", deviceName: "cloud 2" });
    expect(first.peer.closed).toBeNull();
    expect((await warnings("security_event")).filter((w) => w.details.copyOf === dep.machine.device.deviceId).map((w) => w.details.event)).toEqual(["enrollment_code_created", "machine_enrolled", "machine_enrolled"]);
  });

  it.each([
    ["the first one is told to stop", { bootId: A }],
    ["also a first one that never named its system", {}],
  ])("a server that takes the first one's place with an ordinary code is no copy: %s", async (_what, old) => {
    const sid = nextSid();
    const first = await machine(old);
    await runReply(first.peer, sid);
    const from = clock.t;
    await advance(1000);
    const { code } = await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "box" }), 201);
    const { device, token } = await ok(call("POST", "/v1/enroll", {}, { code, appVersion: "0.1.0", os: "linux", arch: "arm64" }), 201);
    expect(device.deviceId).toBe(dep.machine.device.deviceId);
    expect((await first.peer.waitClosed()).code).toBe(4401);
    const next = await hello(token, "machine", { bootId: B });
    expect(next.answer).toMatchObject({ type: "welcome", leases: [] });
    expect(await grantedAfter(next.peer, sid, from)).toBe(TTL); // its reply waits for the first one's time
  });

  it("another system is served once the first went silent, but the old reply waits for its time", async () => {
    const sid = nextSid();
    const first = await machine({ bootId: A });
    await runReply(first.peer, sid);
    const from = clock.t;
    await advance(DEFAULTS.duplicateCheckMs - 1);
    const early = await machine({ bootId: B });
    expect(early.answer.code).toBe("unavailable");
    await advance(1);
    const next = await machine({ bootId: B, instanceId: early.id });
    expect(next.answer).toMatchObject({ type: "welcome", leases: [] });
    expect((await first.peer.waitClosed()).code).toBe(4409);
    expect(await warnings("duplicate_instance"), "a server that started again, as after a power cut, does not run twice").toEqual([]);
    expect(await grantedAfter(next.peer, sid, from)).toBe(TTL);
  });

  it("a system that starts again after a power cut is served at once, and its reply waits for its time", async () => {
    const sid = nextSid();
    const first = await laptop({ bootId: A });
    await runReply(first.peer, sid);
    const from = clock.t;
    first.peer.close();
    await first.peer.waitClosed();
    const next = await laptop({ bootId: B });
    expect(next.answer.type).toBe("welcome");
    expect(await grantedAfter(next.peer, sid, from)).toBe(TTL);
  });

  it("a grant that was sent to the old process is not the new system's", async () => {
    const sid = nextSid();
    const first = await laptop({ bootId: A });
    await runReply(first.peer, sid);
    const from = clock.t;
    await pick(sid, "machine");
    await hangs(first.peer);
    await advance(DEFAULTS.revokeDeadlineMs);
    await pick(sid, "laptop"); // its own process is granted the session again, and does not answer
    await alive(first.peer);
    expect(grantOf(first.peer, sid)).toBeDefined();
    first.peer.close();
    await first.peer.waitClosed();
    const next = await laptop({ bootId: B });
    expect(await grantedAfter(next.peer, sid, from)).toBe(TTL);
  });

  it("a copied laptop gets no code and stops; the first one is untouched", async () => {
    const sid = nextSid();
    const first = await laptop({ bootId: A });
    const epoch = await runReply(first.peer, sid);
    const copy = await laptop({ bootId: B });
    await advance(10_000);
    await alive(first.peer);
    const again = await laptop({ bootId: B, instanceId: copy.id });
    expect(again.answer).toMatchObject({ type: "device.copied", deviceName: "Test MacBook", enrollmentCode: null, expiresAt: null });
    expect((await again.peer.waitClosed()).code).toBe(4403);
    expect(first.peer.closed).toBeNull();
    expect(await renews(first.peer, sid, epoch)).toBe(true);
    expect((await warnings("duplicate_instance")).map((w) => w.details.deviceId)).toEqual([dep.laptop.device.deviceId]);
  });

  it("a hello that arrives after the one of a newer connection counts for nothing", async () => {
    const sid = nextSid();
    const now = await laptop();
    const epoch = await runReply(now.peer, sid);
    clock.t -= 1000; // the process gave this connection up and made the other one; its upgrade began before that one's
    const late = await connect("/v1/ws/device", { token: dep.laptop.token });
    peers.push(late);
    clock.t += 1000;
    late.send({ type: "hello", role: "laptop", instanceId: now.id, bootId: A, appVersion: "0.1.0", os: "linux", arch: "arm64", agents: [] });
    expect((await late.waitClosed()).code).toBe(4409);
    expect(now.peer.closed).toBeNull();
    expect(await renews(now.peer, sid, epoch)).toBe(true);
  });

  it("a second machine device changes nothing of the machine and is granted nothing, until the first is removed", async () => {
    const first = await machine({ bootId: A });
    const copy = await machine({ bootId: B });
    await advance(10_000);
    await alive(first.peer);
    const { enrollmentCode } = (await machine({ bootId: B, instanceId: copy.id })).answer;
    const second = await ok(call("POST", "/v1/enroll", {}, { code: enrollmentCode, appVersion: "0.1.0", os: "linux", arch: "arm64" }), 201);
    const view = () => ok(call("GET", "/v1/machine", { cookie: web.cookie }));
    const before = await view();
    expect(before).toMatchObject({ state: "ready", deviceId: dep.machine.device.deviceId });
    const { peer } = await hello(second.token, "machine", { bootId: B, setup: "running" });
    expect(await view()).toEqual(before);
    expect((await peer.request({ type: "presence.awake" })).type).toBe("ack");
    expect(await view()).toEqual(before);
    expect((await peer.request({ type: "presence.sleeping", reason: "shutdown", flushBudgetMs: 1000 })).type).toBe("ack");
    expect(await view()).toEqual(before);
    peer.close();
    await peer.waitClosed();
    await sleep(20);
    expect(await view()).toEqual(before);

    const sid = nextSid();
    const { peer: again } = await hello(second.token, "machine", { bootId: B });
    await registers(again, registration(sid));
    first.peer.close();
    await prompt(sid);
    expect(await grantedAfter(again, sid, clock.t, 30_000)).toBeNull();
    await ok(call("DELETE", `/v1/devices/${dep.machine.device.deviceId}`, { token: dep.admin.token }), 204);
    expect((await view()).deviceId).toBe(second.device.deviceId);
    expect(await grantedAfter(again, sid, clock.t)).not.toBeNull();
  });

  it("a copied server is no place for a session: no pick, no new session and no request of its own puts one there", async () => {
    const first = await machine({ bootId: A });
    const copy = await machine({ bootId: B });
    await advance(10_000);
    await alive(first.peer);
    const { enrollmentCode } = (await machine({ bootId: B, instanceId: copy.id })).answer;
    const second = await ok(call("POST", "/v1/enroll", {}, { code: enrollmentCode, appVersion: "0.1.0", os: "linux", arch: "arm64" }), 201);
    const { peer } = await hello(second.token, "machine", { bootId: B });
    const { peer: mac } = await laptop({ bootId: C });
    const sid = nextSid();
    await registers(mac, registration(sid));
    const deviceId = second.device.deviceId as string;
    const unknown = { field: "deviceId", reason: "unknown" };
    expect((await fails(runOn(web, sid, deviceId), 422, "invalid_request")).details).toEqual(unknown);
    const start = { idempotencyKey: key(++n), agent: "claude", spaceId: dep.space.spaceId, cwd: "", prompt: null, deviceId };
    expect((await fails(call("POST", "/v1/sessions", { cookie: web.cookie }, start), 422, "invalid_request")).details).toEqual(unknown);
    const asks = (id: string) => peer.request({ type: "lease.request", sessionId: id, kind: "acp", reason: "local_resume" });
    const held = (holder: "laptop" | "machine") => ({ type: "error", code: "lease_held", details: { holderDeviceId: dep[holder].device.deviceId, holderKind: holder } });
    expect(await asks(sid)).toMatchObject(held("laptop"));
    await pick(sid, "machine");
    expect(await asks(sid)).toMatchObject(held("machine"));
    const lease = await first.peer.request({ type: "lease.request", sessionId: sid, kind: "acp", reason: "local_resume" });
    expect(lease.result.lease.holderDeviceId).toBe(dep.machine.device.deviceId);
  });

  it("a server that enrolled and never connected is not the machine once the first is removed", async () => {
    const first = await machine({ bootId: A });
    const copy = await machine({ bootId: B });
    await advance(10_000);
    await alive(first.peer);
    const enrolled = async (id: string): Promise<Json> => {
      const code = (await machine({ bootId: B, instanceId: id })).answer.enrollmentCode;
      return ok(call("POST", "/v1/enroll", {}, { code, appVersion: "0.1.0", os: "linux", arch: "arm64" }), 201);
    };
    await enrolled(copy.id); // the answer is lost, and the copy starts again
    clock.t += 1000;
    await alive(first.peer);
    const again = await machine({ bootId: B });
    await advance(10_000);
    await alive(first.peer);
    const runs = await enrolled(again.id);
    expect((await hello(runs.token, "machine", { bootId: B })).answer.type).toBe("welcome");
    await ok(call("DELETE", `/v1/devices/${dep.machine.device.deviceId}`, { token: dep.admin.token }), 204);
    expect(await ok(call("GET", "/v1/machine", { cookie: web.cookie }))).toMatchObject({ deviceId: runs.device.deviceId });
  });

  it("after a recovery the new computer gets the old one's reply only once its time ran out", async () => {
    for (const old of [{ bootId: A }, {}]) {
      const sid = nextSid();
      const { peer } = await laptop(old);
      await runReply(peer, sid);
      const from = clock.t;
      const token = "lfb_" + `recovery-${n}-`.padEnd(43, "0");
      const hash = await sha256Hex(token);
      await runInDurableObject(stub(), (instance: Control) => {
        const app = (instance as unknown as { app: { env: App["env"] } }).app;
        app.env = { ...app.env, LUNAFOLD_BOOTSTRAP_SHA256: hash };
      });
      const rec = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: { name: "New MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" } }), 201);
      expect((await peer.waitClosed()).code).toBe(4401);
      dep.laptop.token = rec.laptop.token;
      const next = await laptop({ bootId: B });
      expect(next.answer).toMatchObject({ type: "welcome", leases: [] });
      expect(await grantedAfter(next.peer, sid, from)).toBe(TTL);
      next.peer.close();
      await next.peer.waitClosed();
    }
  });
});

describe("a grant counts once the device has it (D-404)", () => {
  /** A prompt waits for a runner, so the laptop's next hello is followed by a grant. */
  async function waiting(): Promise<string> {
    const sid = nextSid();
    const { peer } = await laptop();
    await registers(peer, registration(sid));
    peer.close();
    await peer.waitClosed();
    await prompt(sid);
    return sid;
  }

  it("a grant that hello.held names is active, listed and not sent again; one of another epoch is", async () => {
    const sid = await waiting();
    const one = await laptop();
    const g = await one.peer.wait((m) => m.type === "lease.granted", "the grant");
    one.peer.close(); // its ack is lost with the network
    await advance(1000);
    const other = await laptop({ bootId: A, instanceId: one.id, held: [{ sessionId: sid, epoch: g.lease.epoch - 1 }] });
    expect(other.answer.leases).toEqual([]);
    await alive(other.peer);
    expect(grantOf(other.peer, sid).lease.epoch).toBe(g.lease.epoch);
    other.peer.close();
    const two = await laptop({ bootId: A, instanceId: one.id, held: [{ sessionId: sid, epoch: g.lease.epoch }] });
    expect(two.answer.leases.map((l: Json) => [l.sessionId, l.epoch, l.status])).toEqual([[sid, g.lease.epoch, "active"]]);
    await alive(two.peer);
    expect(grantOf(two.peer, sid)).toBeUndefined();
    expect(await renews(two.peer, sid, g.lease.epoch)).toBe(true);
  });

  it("a new session's grant too, which the device names by its request", async () => {
    const one = await laptop();
    const body = { idempotencyKey: key(++n), agent: "claude", spaceId: dep.space.spaceId, cwd: "", prompt: null };
    const { requestId } = await ok(call("POST", "/v1/sessions", { cookie: web.cookie }, body), 202);
    const create = await one.peer.next("session.create");
    one.peer.close();
    await advance(1000);
    const two = await laptop({ bootId: A, instanceId: one.id, held: [{ sessionId: requestId, epoch: create.lease.epoch }] });
    expect(two.answer.leases.map((l: Json) => [l.sessionId, l.epoch, l.status])).toEqual([[requestId, create.lease.epoch, "active"]]);
    await alive(two.peer);
    expect(two.peer.messages.filter((m) => m.type === "session.create")).toEqual([]);
  });

  it("a grant that the device refuses is followed at once by one above every epoch it knows", async () => {
    const sid = await waiting();
    const { peer } = await laptop();
    const refuse = (m: Json, currentEpoch: number) =>
      peer.send({ type: "error", replyTo: m.id, code: "stale_epoch", message: "this device ended that epoch", retryable: false, details: { sessionId: m.lease.sessionId, currentEpoch, holderDeviceId: null } });
    const g = await peer.next("lease.granted");
    refuse(g, g.lease.epoch + 4);
    const g2 = await peer.next("lease.granted");
    expect(g2.lease).toMatchObject({ sessionId: sid, epoch: g.lease.epoch + 5 });

    const body = { idempotencyKey: key(++n), agent: "claude", spaceId: dep.space.spaceId, cwd: "", prompt: null };
    const { requestId } = await ok(call("POST", "/v1/sessions", { cookie: web.cookie }, body), 202);
    const c = await peer.next("session.create");
    refuse(c, c.lease.epoch);
    const c2 = await peer.next("session.create");
    expect(c2).toMatchObject({ requestId, lease: { epoch: c.lease.epoch + 1 } });
  });

  it("a pick outlives a grant that was refused for its epoch, and ends with one refused for anything else (modes.md §4.1)", async () => {
    const sid = nextSid();
    await machine();
    const { peer } = await laptop();
    await registers(peer, registration(sid));
    await pick(sid, "machine");
    await pick(sid, "laptop"); // nothing waits in the session: only the pick asks for the laptop
    const refuse = (m: Json, code: string) => peer.send({ type: "error", replyTo: m.id, code, message: "no", retryable: false, details: { sessionId: sid, currentEpoch: m.lease.epoch + 2, holderDeviceId: null } });
    const one = await peer.next("lease.granted");
    refuse(one, "stale_epoch");
    const two = await peer.next("lease.granted");
    expect([one.reason, two.reason, two.lease.epoch]).toEqual(["bring_back", "bring_back", one.lease.epoch + 3]);
    refuse(two, "internal");
    expect(await grantedAfter(peer, sid, clock.t, TTL)).toBeNull();
    expect(await session(sid)).toMatchObject({ state: "idle", lease: null });
  });
});
