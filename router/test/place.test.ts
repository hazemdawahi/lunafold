// Where a session runs (modes.md §1, §4, §4.1; D-450 to D-453): where the owner put it, and nowhere else. A session of a
// sleeping laptop waits for it: no machine starts, no alarm runs, and it goes on there after the wake or on the device the
// owner picks. A machine that lost its runner gets its session again. The way back from the machine is in
// stay-in-cloud.test.ts and tui-return.test.ts. One deployment for the file, FakeMachineProvider under a fake clock.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, copyOf, device, fails, key, ok, runOn, sleep, stepUp, storeConversation, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() + 3_600_000 };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let web: Web;
let laptopId: string;
let machineId: string;
const peers: Peer[] = [];
let k = 80_000;
const sid = (n: number) => `9b1ace00-0000-4000-8000-${String(n).padStart(12, "0")}`;
const RESUME_FROM = { agentSeq: 0, spaceSeqs: {}, transcript: null };
const REST = { needed: false, reason: "none", turnState: "idle" };

const withApp = <T>(fn: (app: App) => T): Promise<T> => runInDurableObject(env.CONTROL.getByName("control"), async (instance: Control) => fn((instance as unknown as { app: App }).app));
const session = (id: string): Promise<Json> => ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }));
const starts = () => fake.calls.filter((c) => c === "start").length;
const grantOf = (p: Peer, id: string) => p.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id, `lease.granted for ${id}`);
const revokeOf = (p: Peer, id: string) => p.wait((m) => m.type === "lease.revoke" && m.sessionId === id, `lease.revoke for ${id}`);
const start = (extra: Json, idempotencyKey = key(++k)) =>
  call("POST", "/v1/sessions", { cookie: web.cookie }, { idempotencyKey, agent: "claude", spaceId: dep.space.spaceId, cwd: "", prompt: [{ type: "text", text: "go" }], ...extra });
const prompt = (id: string, text: string) => ok(call("POST", `/v1/sessions/${id}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++k), content: [{ type: "text", text }] }), 202);

async function connected(token: string, role: "laptop" | "machine", extra: Json = {}): Promise<Peer> {
  const { peer } = await device(token, role, extra);
  peers.push(peer);
  return peer;
}

async function acked(p: Peer, msg: Json): Promise<Json> {
  const res = await p.request(msg);
  expect(res.type, JSON.stringify(res)).toBe("ack");
  return res.result;
}

async function register(p: Peer, id: string, extra: Json = {}): Promise<Json> {
  if (extra.stateSync !== "metadata") await storeConversation(p, id);
  return acked(p, { type: "session.register", session: { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null, ...extra } });
}
const report = (p: Peer, id: string, epoch: number, state: "idle" | "running") => acked(p, { type: "session.state", sessionId: id, epoch, state });
const release = (p: Peer, id: string, epoch: number, continuation: Json = REST) => acked(p, { type: "lease.release", sessionId: id, epoch, continuation, resumeFrom: RESUME_FROM });

const event = async (p: Peer, id: string, epoch: number, type: string, data: Json) =>
  acked(p, { type: "session.events", sessionId: id, epoch, events: [{ eventKey: `test:${++k}`, type, ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data }] });

/** `p` asks for `id` and holds it in `state`; returns the epoch. */
async function hold(p: Peer, id: string, state: "idle" | "running"): Promise<number> {
  const { epoch } = (await acked(p, { type: "lease.request", sessionId: id, kind: "acp", reason: "local_resume" })).lease;
  await report(p, id, epoch, state);
  return epoch;
}

/** `p` takes the grant of `id` and reports idle; with a cut reply there is nothing to go on with (modes.md §5.2, D-603). */
async function take(p: Peer, id: string): Promise<Json> {
  const grant = await grantOf(p, id);
  p.send({ type: "ack", replyTo: grant.id });
  await acked(p, { type: "session.state", sessionId: id, epoch: grant.lease.epoch, state: "idle", ...(grant.continuation === null ? {} : { cutReply: "done" }) });
  return grant;
}

async function noGrant(p: Peer, id: string): Promise<void> {
  await sleep(50);
  expect(p.messages.filter((m) => m.type === "lease.granted" && m.lease.sessionId === id)).toEqual([]);
}

async function until(cond: () => Promise<boolean>, what: string): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (await cond()) return;
    await sleep(10);
  }
  throw new Error(`timed out: ${what}`);
}

/** `ms` later the router's alarm runs. */
async function later(ms: number): Promise<void> {
  clock.t += ms;
  await runDurableObjectAlarm(env.CONTROL.getByName("control"));
}

/** The socket of `p` is gone, and `ms` later the router's alarm runs. */
async function gone(p: Peer, ms: number): Promise<void> {
  p.close();
  await sleep(100);
  await later(ms);
}

const deadline = () => withApp((app) => [app.sessions.nextDeadline(clock.t), app.machine.nextDeadline(clock.t)]);

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  laptopId = dep.laptop.device.deviceId;
  machineId = dep.machine.device.deviceId;
});

afterAll(() => {
  for (const p of peers) p.close();
  setClock(null);
  setProviderFactory(null);
});

describe("the laptop sleeps (D-450, D-453)", () => {
  it("Stop drops a cut reply that waits to go on; an error and a plain `claude` wait without an alarm", async () => {
    const laptop = await connected(dep.laptop.token, "laptop");
    const [cut, broken, open] = [sid(20), sid(21), sid(22)];
    for (const id of [cut, broken, open]) await register(laptop, id);
    const running = await hold(laptop, cut, "running");
    const epoch = await hold(laptop, broken, "idle");
    await event(laptop, broken, epoch, "session.error", { error: { code: "agent_crashed", message: "gone", retryable: false } });
    await release(laptop, broken, epoch);
    await acked(laptop, { type: "presence.sleeping", reason: "system_sleep" });
    await release(laptop, cut, running, { needed: true, reason: "sleep", turnState: "mid_turn", turnId: null, cutAt: clock.t, fromDeviceId: laptopId });
    expect((await session(cut)).pausedReason).toBe("laptop_away");
    for (const sent of [true, false]) expect(await ok(call("POST", `/v1/sessions/${cut}/cancel`, { cookie: web.cookie }, {}), 202)).toEqual({ sent });
    await prompt(broken, "once it is mended");
    await prompt(open, "once that terminal closes");
    await register(laptop, open, { kind: "tui", attached: { kind: "tui", wrapped: false, pid: 7 } });
    await acked(laptop, { type: "presence.awake" });
    const states = [];
    for (const id of [cut, broken, open]) states.push(await session(id).then((s) => [s.state, s.pausedReason]));
    expect(states).toEqual([["idle", null], ["error", null], ["paused", "open_in_stale_terminal"]]);
    expect(await deadline()).toEqual([null, null]);
  });

  it("the hub writes the end of a cut reply when the laptop slept before it could", async () => {
    const id = sid(30);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id);
    const epoch = await hold(laptop, id, "running");
    await event(laptop, id, epoch, "turn.started", { turnId: "cut", promptId: null, source: "viewer", prompt: null });
    await release(laptop, id, epoch, { needed: true, reason: "agent_restarted", turnState: "unknown", turnId: null, cutAt: null, fromDeviceId: laptopId });
    const { events } = await ok(call("GET", `/v1/sessions/${id}/events`, { cookie: web.cookie }));
    expect(events.filter((e: Json) => e.type === "turn.ended").map((e: Json) => [e.deviceId, e.epoch, e.data])).toEqual([["router", epoch, { turnId: "cut", stopReason: "handoff", error: null }]]);
    expect(await take(laptop, id)).toMatchObject({ lease: { epoch: epoch + 1 }, continuation: { needed: true, reason: "agent_restarted" } });
  });

  it("a reply that began just before the laptop vanished waits for it, though the laptop never said that it runs", async () => {
    const id = sid(31);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id);
    const epoch = await hold(laptop, id, "idle");
    await prompt(id, "go");
    const { promptId } = (await laptop.next("session.prompt")).prompt;
    await event(laptop, id, epoch, "turn.started", { turnId: "new", promptId, source: "viewer", prompt: null });
    await gone(laptop, DEFAULTS.leaseTtlMs + 1);
    expect(await session(id)).toMatchObject({ state: "paused", pausedReason: "laptop_away", currentTurn: null });
    const awake = await connected(dep.laptop.token, "laptop");
    expect(await take(awake, id)).toMatchObject({ lease: { epoch: epoch + 1 }, continuation: { needed: true, reason: "lease_expired", turnId: "new" } });
  });

  it("a queued prompt waits for it and says so, with no machine start and no alarm, and runs there after the wake", async () => {
    const id = sid(1);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id);
    await acked(laptop, { type: "presence.sleeping", reason: "system_sleep" });
    await prompt(id, "after the wake");
    const waits = await session(id);
    expect([waits.state, waits.pausedReason, waits.queueLength, waits.continueOn, waits.canSwitchToLaptop]).toEqual(["paused", "laptop_away", 1, machineId, undefined]);
    expect(await deadline()).toEqual([null, null]);
    await gone(laptop, DEFAULTS.wsCloseGraceMs + 1);
    expect(await deadline()).toEqual([null, null]);
    expect([starts(), (await session(id)).pausedReason]).toEqual([0, "laptop_away"]);

    const awake = await connected(dep.laptop.token, "laptop");
    const grant = await take(awake, id);
    expect(grant).toMatchObject({ reason: "prompt", lease: { holderDeviceId: laptopId, epoch: 1 } });
    const delivery = await awake.next("session.prompt");
    expect(delivery.prompt.content).toEqual([{ type: "text", text: "after the wake" }]);
    expect([starts(), (await session(id)).continueOn]).toEqual([0, undefined]);
  });

  it("one that went silent long ago is not back when its dead connection closes: what waits for it waits on", async () => {
    const id = sid(32);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id);
    const seen = clock.t;
    clock.t += 600_000; // its cable is out, and nothing closes the connection
    await prompt(id, "once it is back");
    const waits = await session(id);
    expect([waits.state, waits.pausedReason]).toEqual(["paused", "laptop_away"]);
    laptop.close(); // the platform gives it up
    await sleep(100);
    await prompt(id, "and one more");
    expect(await session(id)).toMatchObject({ state: "paused", pausedReason: "laptop_away", lease: null, epoch: waits.epoch });
    const { devices } = await ok(call("GET", "/v1/devices", { token: dep.admin.token }));
    expect(devices.find((d: Json) => d.deviceId === laptopId)).toMatchObject({ presence: "offline", lastSeenAt: seen });
  });

  it("a dead connection that a newer one replaced says nothing when it closes: the laptop was last seen on the newer one", async () => {
    await connected(dep.laptop.token, "laptop");
    let dead: WebSocket;
    await withApp((app) => void (dead = app.hub.deviceSockets(laptopId)[0]!));
    clock.t += 600_000; // its network changed, and nothing closes that connection
    const laptop = await connected(dep.laptop.token, "laptop");
    laptop.close();
    await sleep(100);
    const left = clock.t;
    clock.t += 600_000;
    await withApp((app) => app.wsClose(dead, 1006)); // the platform gives it up only now
    const { devices } = await ok(call("GET", "/v1/devices", { token: dep.admin.token }));
    expect(devices.find((d: Json) => d.deviceId === laptopId)).toMatchObject({ presence: "offline", lastSeenAt: left });
  });

  it("an idle session changes nothing for a page: no change is sent, and its agent mode can still be picked", async () => {
    const id = sid(2);
    const laptop = await connected(dep.laptop.token, "laptop", { capabilities: ["acp", "agent_mode"] });
    await register(laptop, id);
    const { peer: view } = await viewer(web.cookie, ["sessions"]);
    peers.push(view);
    await view.wait((m) => m.type === "sessions.changed" && m.snapshot?.done === true, "the snapshot");
    await acked(laptop, { type: "presence.sleeping", reason: "system_sleep" });
    await sleep(50);
    expect(view.messages.filter((m) => m.type === "sessions.changed" && m.sessions.some((s: Json) => s.sessionId === id))).toEqual([]);
    const s = await session(id);
    expect([s.state, s.canSetAgentMode, s.continueOn]).toEqual(["idle", true, undefined]);
  });
});

describe("the owner picks the machine (D-452)", () => {
  it("while a reply runs on the awake laptop it ends there first; the machine starts only for the next prompt", async () => {
    const id = sid(3);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id);
    const epoch = await hold(laptop, id, "running");
    const { session: moving } = await ok(runOn(web, id, machineId), 202);
    expect([moving.state, moving.where, moving.lease.status, moving.moveAtTurnEnd, moving.switchAtTurnEnd]).toEqual(["handoff", "laptop", "revoking", machineId, undefined]);
    expect(await revokeOf(laptop, id)).toMatchObject({ epoch, reason: "owner", when: "turn_end", deadlineMs: null });
    await report(laptop, id, epoch, "idle");
    await release(laptop, id, epoch, { ...REST, reason: "owner" });
    const there = await session(id);
    expect([there.state, there.where, there.canSwitchToLaptop, starts()]).toEqual(["idle", "cloud", true, 0]);
    await prompt(id, "on the machine");
    await until(async () => starts() === 1, "machine start");
    const machine = await connected(dep.machine.token, "machine");
    expect(await take(machine, id)).toMatchObject({ reason: "prompt", lease: { holderDeviceId: machineId, epoch: epoch + 1 } });
    await noGrant(laptop, id);
  });

  it("now cuts the reply, which goes on on the machine", async () => {
    const id = sid(4);
    const laptop = await connected(dep.laptop.token, "laptop");
    const machine = await connected(dep.machine.token, "machine");
    await register(laptop, id);
    const epoch = await hold(laptop, id, "running");
    await ok(runOn(web, id, machineId, "now"), 202);
    expect(await revokeOf(laptop, id)).toMatchObject({ epoch, reason: "owner", when: "now", deadlineMs: DEFAULTS.revokeDeadlineMs });
    await release(laptop, id, epoch, { needed: true, reason: "owner", turnState: "mid_turn", turnId: null, cutAt: clock.t, fromDeviceId: laptopId });
    // Until the machine takes it nobody writes its conversation, and the refusal names who gets it (state.md §13.4).
    const write = { changes: [{ op: "mkdir", path: `sessions/${id}`, base: { absent: true }, mtimeMs: clock.t }], options: { autoParents: true } };
    for (const [token, given] of [[dep.laptop.token, epoch], [dep.machine.token, epoch + 1]] as const) {
      const refused = await fails(call("POST", "/v1/ns/agt_claude/commit", { token }, { idempotencyKey: key(++k), epochs: { [id]: given }, ...write }), 409, "stale_epoch");
      expect(refused.details).toEqual({ sessionId: id, currentEpoch: epoch + 1, holderDeviceId: machineId });
    }
    expect(await take(machine, id)).toMatchObject({ reason: "handoff", lease: { epoch: epoch + 1 }, continuation: { needed: true, reason: "owner" } });
  });

  it("now, the holder has its 30 s from its ack; one that hears nothing keeps the session until its lease runs out", async () => {
    const laptop = await connected(dep.laptop.token, "laptop");
    const holds = async (id: string) => (await session(id)).lease?.holderDeviceId === laptopId;
    for (const heard of [true, false]) {
      const id = sid(heard ? 23 : 24);
      await register(laptop, id);
      await hold(laptop, id, "running");
      await ok(runOn(web, id, machineId, "now"), 202);
      const revoke = await revokeOf(laptop, id);
      await later(5_000); // on its way
      if (heard) laptop.send({ type: "ack", replyTo: revoke.id });
      await acked(laptop, { type: "presence.awake" });
      await later(DEFAULTS.revokeDeadlineMs - 1);
      expect(await holds(id)).toBe(true);
      await later(2);
      expect(await holds(id)).toBe(!heard);
      await later(DEFAULTS.leaseTtlMs - DEFAULTS.revokeDeadlineMs);
      expect(await holds(id)).toBe(false);
    }
  });

  it("the laptop uploads a conversation that only it has at the pick, so the machine can run it with the lid closed", async () => {
    const id = sid(25);
    const laptop = await connected(dep.laptop.token, "laptop");
    const machine = await connected(dep.machine.token, "machine");
    await register(laptop, id, { stateSync: "metadata" });
    await ok(runOn(web, id, machineId), 202);
    expect(await laptop.wait((m) => m.type === "session.upload_request" && m.sessionId === id, "the upload request")).toMatchObject({ scope: "resume" });
    await register(laptop, id, { stateSync: "partial" });
    await acked(laptop, { type: "presence.sleeping", reason: "system_sleep" });
    await prompt(id, "with the lid closed");
    await take(machine, id);
  });

  it("a prompt typed in the laptop's terminal does not undo a pick that is on its way", async () => {
    const id = sid(26);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id);
    const epoch = await hold(laptop, id, "idle");
    await ok(runOn(web, id, machineId), 202);
    const typed = await laptop.request({ type: "lease.request", sessionId: id, kind: "tui", reason: "tui_prompt" });
    expect(typed).toMatchObject({ type: "error", code: "lease_held", details: { holderDeviceId: machineId, holderKind: "machine" } });
    await release(laptop, id, epoch, { ...REST, reason: "owner" });
    expect((await session(id)).where).toBe("cloud");
  });

  it("the laptop gets a session it was picked for once it hears of it, also when nothing waits in it", async () => {
    const id = sid(27);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id);
    await ok(runOn(web, id, machineId), 202);
    await ok(runOn(web, id, laptopId), 202);
    const lost = await grantOf(laptop, id);
    await later(DEFAULTS.leaseGrantAckTimeoutMs + 1);
    const again = await laptop.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id && m.lease.epoch > lost.lease.epoch, "the second grant");
    expect(again.reason).toBe("bring_back");
    laptop.send({ type: "ack", replyTo: again.id });
    await report(laptop, id, again.lease.epoch, "idle");
    await release(laptop, id, again.lease.epoch);
    await later(DEFAULTS.leaseGrantAckTimeoutMs + 1);
    expect(await session(id)).toMatchObject({ state: "idle", where: "laptop", lease: null, epoch: again.lease.epoch });
  });

  it("a session in error on the machine goes on on the laptop once the owner picks it", async () => {
    const id = sid(5);
    const laptop = await connected(dep.laptop.token, "laptop");
    const machine = await connected(dep.machine.token, "machine");
    await register(laptop, id);
    await ok(runOn(web, id, machineId), 202);
    const epoch = await hold(machine, id, "idle");
    await event(machine, id, epoch, "session.error", { error: { code: "resume_failed", message: "no transcript", retryable: false } });
    await release(machine, id, epoch);
    await prompt(id, "go on");
    expect([(await session(id)).state, (await session(id)).errorReason]).toEqual(["error", "resume_failed"]);
    await noGrant(machine, id);
    await ok(runOn(web, id, laptopId), 202);
    expect(await take(laptop, id)).toMatchObject({ reason: "bring_back", lease: { holderDeviceId: laptopId } });
    expect((await session(id)).errorReason).toBeNull();
  });
});

describe("the picked machine loses its runner (modes.md §5.5)", () => {
  it("a runner that restarted, or whose lease ran out, gets its session again; the awake laptop never does", async () => {
    const id = sid(6);
    const laptop = await connected(dep.laptop.token, "laptop");
    await withApp((app) => Object.defineProperty(app.machine, "kind", { configurable: true, get: () => "own" }));
    try {
      const first = await connected(dep.machine.token, "machine");
      await register(laptop, id);
      await ok(runOn(web, id, machineId), 202);
      await prompt(id, "a long reply");
      const { epoch } = (await take(first, id)).lease;
      await report(first, id, epoch, "running");
      // Another process of the runner: the old one's lease ends, and it continues the cut reply.
      const instanceId = "RUNNERPROCESS2".padEnd(26, "0");
      const second = await connected(dep.machine.token, "machine", { instanceId });
      expect(await take(second, id)).toMatchObject({ lease: { holderDeviceId: machineId, epoch: epoch + 1 }, continuation: { needed: true, reason: "lease_expired" } });
      await report(second, id, epoch + 1, "running");
      // The machine is cut off past its lease: the session waits for it and offers the laptop.
      await gone(second, DEFAULTS.leaseTtlMs + 1);
      await acked(laptop, { type: "presence.awake" });
      const waits = await session(id);
      expect([waits.state, waits.pausedReason, waits.lease, waits.continueOn]).toEqual(["paused", "machine_offline", null, laptopId]);
      expect((await fails(runOn(web, id, machineId), 409, "machine_unavailable")).details).toEqual({ deviceId: machineId, reason: "machine_offline" });
      await noGrant(laptop, id);
      const back = await connected(dep.machine.token, "machine", { instanceId });
      expect(await take(back, id)).toMatchObject({ lease: { holderDeviceId: machineId, epoch: epoch + 2 }, continuation: { needed: true, reason: "lease_expired" } });
      await release(back, id, epoch + 2);
    } finally {
      await withApp((app) => delete (app.machine as unknown as Record<string, unknown>)["kind"]);
    }
  });
});

describe("a new session (files-api.md §10.3)", () => {
  it("starts on the device the owner picks, and stays there while the other one is awake", async () => {
    const laptop = await connected(dep.laptop.token, "laptop");
    const machine = await connected(dep.machine.token, "machine");
    for (const [peer, other, deviceId, where] of [[machine, laptop, machineId, "cloud"], [laptop, machine, laptopId, "laptop"]] as const) {
      const { requestId } = await ok(start({ deviceId }), 202);
      const create = await peer.wait((m) => m.type === "session.create" && m.requestId === requestId, "session.create");
      peer.send({ type: "ack", replyTo: create.id });
      const id = sid(where === "cloud" ? 7 : 8);
      await register(peer, id, { requestId });
      await report(peer, id, create.lease.epoch, "idle");
      const s = await session(id);
      expect([s.where, s.canSwitchToLaptop]).toEqual([where, where === "cloud" ? true : undefined]);
      await sleep(20);
      expect(other.messages.filter((m) => m.type === "session.create")).toEqual([]);
    }
  });

  it("is refused for a device that cannot take it, and nothing is kept; with no device named it waits for the laptop", async () => {
    const laptop = await connected(dep.laptop.token, "laptop");
    await acked(laptop, { type: "presence.sleeping", reason: "system_sleep" });
    const kept = () => withApp((app) => app.sessions.store.list().filter((s) => s.request?.state === "pending").length);
    const before = await kept();
    const again = key(++k);
    await fails(start({ deviceId: laptopId }, again), 409, "laptop_not_present");
    expect((await fails(start({ deviceId: "dev_nobody" }), 422, "invalid_request")).details).toEqual({ field: "deviceId", reason: "unknown" });
    expect(await kept()).toBe(before);
    const waits = await ok(start({}), 202);
    expect([waits.state, waits.pausedReason]).toEqual(["pending", "laptop_away"]);
    await acked(laptop, { type: "presence.awake" });
    await laptop.wait((m) => m.type === "session.create" && m.requestId === waits.requestId, "session.create");
    await ok(start({ deviceId: laptopId }, again), 202);
  });

  it("that waits is on the page's list and can be cancelled, also when its laptop left while it was starting", async () => {
    const { peer: view } = await viewer(web.cookie, ["sessions"]);
    peers.push(view);
    const listed = (requestId: string): Json | undefined =>
      view.messages.filter((m) => m.type === "sessions.changed" && m.requests !== undefined).at(-1)?.requests.find((r: Json) => r.requestId === requestId);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { requestId: starting } = await ok(start({ deviceId: laptopId }), 202);
    const create = await laptop.wait((m) => m.type === "session.create" && m.requestId === starting, "session.create");
    laptop.send({ type: "ack", replyTo: create.id });
    await acked(laptop, { type: "presence.sleeping", reason: "system_sleep" });
    await release(laptop, starting, create.lease.epoch);
    const { requestId: waiting } = await ok(start({}), 202);
    for (const id of [starting, waiting]) {
      await until(async () => listed(id) !== undefined, "the request on the list");
      expect(listed(id)).toMatchObject({ state: "pending", pausedReason: "laptop_away", spaceId: dep.space.spaceId, cwd: "" });
      expect((await ok(call("DELETE", `/v1/session-requests/${id}`, { cookie: web.cookie }))).state).toBe("cancelled");
      await until(async () => listed(id) === undefined, "the request off the list");
    }
    await acked(laptop, { type: "presence.awake" });
    await sleep(50);
    expect(laptop.messages.filter((m) => m.type === "session.create" && [starting, waiting].includes(m.requestId))).toEqual([]);
  });

  it("started by hand on the machine stays there: its next prompt from the phone runs there", async () => {
    const id = sid(28);
    const laptop = await connected(dep.laptop.token, "laptop");
    const machine = await connected(dep.machine.token, "machine");
    await register(machine, id);
    await release(machine, id, await hold(machine, id, "idle"));
    await prompt(id, "go on");
    await take(machine, id);
    await noGrant(laptop, id);
  });
});

describe("the stored mode (D-451)", () => {
  it("an install that stored `auto` reads `laptop`, on the page and in a device's welcome", async () => {
    await withApp((app) => {
      app.db.setMeta("settings", { ...app.settings(), mode: "auto" });
      app.settingsStore.reset();
    });
    expect((await ok(call("GET", "/v1/mode", { cookie: web.cookie }))).mode).toBe("laptop");
    const { peer, welcome } = await device(dep.laptop.token, "laptop");
    peers.push(peer);
    expect(welcome.settings.mode).toBe("laptop");
  });
});

describe("a part of the session is on one device alone (stream.md §7.5, modes.md §4)", () => {
  const asks = (p: Peer, id: string) => p.wait((m) => m.type === "session.upload_request" && m.sessionId === id, `the upload request for ${id}`);

  it("goes up before another device gets the session, whatever any other one says", async () => {
    const id = sid(33);
    const laptop = await connected(dep.laptop.token, "laptop");
    const machine = await connected(dep.machine.token, "machine");
    await register(laptop, id, { behind: true });
    await ok(runOn(web, id, machineId), 202);
    expect(await asks(laptop, id)).toMatchObject({ scope: "resume" });
    await prompt(id, "go on there");
    await register(machine, id);
    await register(laptop, id, { behind: true });
    await noGrant(machine, id);
    expect(await session(id)).toMatchObject({ state: "handoff", pausedReason: null });
    await register(laptop, id);
    await take(machine, id);
    expect(laptop.messages.filter((m) => m.type === "session.upload_request" && m.sessionId === id)).toEqual([]);
    // From here on the machine has the last word, also one that it says after its release.
    await register(laptop, id, { behind: true });
    expect(await withApp((app) => app.sessions.get(id)!.behind)).toBeNull();
    await register(machine, id, { behind: true });
    await release(machine, id, (await session(id)).epoch);
    await ok(runOn(web, id, laptopId), 202);
    await asks(machine, id);
    await noGrant(laptop, id);
    await register(machine, id);
    expect(await take(laptop, id)).toMatchObject({ reason: "bring_back" });
  });

  it("is waited for while its device is away, and is no more once that device is removed", async () => {
    const id = sid(34);
    const { device: pc, token } = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "My PC" }), 201);
    const first = await connected(token, "laptop");
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(first, id, { behind: true });
    const typed = await laptop.request({ type: "lease.request", sessionId: id, kind: "tui", reason: "tui_prompt" });
    expect(typed).toMatchObject({ type: "error", code: "lease_held", details: { holderDeviceId: pc.deviceId, holderKind: "laptop" } });
    await gone(first, DEFAULTS.wsCloseGraceMs + 1);
    expect((await fails(runOn(web, id, laptopId), 409, "state_unavailable")).details).toEqual({ deviceId: pc.deviceId });

    const back = await connected(token, "laptop");
    await ok(runOn(web, id, laptopId), 202);
    await asks(back, id);
    await gone(back, DEFAULTS.wsCloseGraceMs + 1);
    await acked(laptop, { type: "presence.awake" });
    expect(await session(id)).toMatchObject({ state: "paused", pausedReason: "state_unavailable" });
    await noGrant(laptop, id);
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${pc.deviceId}`, { cookie: web.cookie }), 204);
    expect(await take(laptop, id)).toMatchObject({ reason: "bring_back" });
  });

  it.each([
    [35, { code: "insufficient_storage", message: "the hub is full", retryable: false, details: { limitName: "storageBudgetBytes" } }],
    [36, { code: "internal", message: "the hub's free day is used up", retryable: false, details: { cause: "platform_quota_exceeded" } }],
  ])("keeps the session on its device when the hub refuses that part after all (%i)", async (n, error) => {
    const id = sid(n);
    const laptop = await connected(dep.laptop.token, "laptop");
    const machine = await connected(dep.machine.token, "machine");
    await register(laptop, id);
    const epoch = await hold(laptop, id, "idle");
    await ok(runOn(web, id, machineId), 202);
    await revokeOf(laptop, id);
    await event(laptop, id, epoch, "session.error", { error });
    await register(laptop, id, { behind: true });
    await release(laptop, id, epoch, { ...REST, reason: "owner" });
    const { reason, lease } = await take(laptop, id);
    expect(reason).toBe("bring_back"); // the terminal that he left has it back
    expect(await session(id)).toMatchObject({ state: "idle", errorReason: null, where: "laptop" });

    // The same for a device that is asked, and holds nothing any more. No terminal waits there, so nobody is woken.
    await release(laptop, id, lease.epoch);
    await ok(runOn(web, id, machineId), 202);
    await asks(laptop, id);
    await later(1000); // nothing waits for the machine, and the hub looks at its sessions meanwhile
    await event(laptop, id, lease.epoch, "session.error", { error });
    await register(laptop, id, { behind: true });
    await noGrant(laptop, id);
    expect(await session(id)).toMatchObject({ state: "idle", errorReason: null, where: "laptop" });
    await prompt(id, "then here");
    const last = await take(laptop, id);
    expect(last.reason).toBe("prompt");
    await noGrant(machine, id);

    // With no pick on its way such an error is one like any other.
    await event(laptop, id, last.lease.epoch, "session.error", { error });
    expect(await session(id)).toMatchObject({ state: "error", errorReason: "internal" });
  });

  it("is not picked for another device while the hub would refuse that part, and nothing changes", async () => {
    const [whole, rest, old] = [sid(37), sid(38), sid(39)];
    const laptop = await connected(dep.laptop.token, "laptop");
    await connected(dep.machine.token, "machine");
    await register(laptop, whole);
    await register(laptop, rest, { behind: true });
    await register(laptop, old, { stateSync: "metadata" });
    const stored = await withApp((app) => app.storageBytes());
    await withApp((app) => app.db.setMeta("storage_bytes", 20_000_000_000));
    try {
      for (const id of [rest, old]) {
        const before = await session(id);
        expect((await fails(runOn(web, id, machineId), 507, "insufficient_storage")).details).toEqual({ limitName: "storageBudgetBytes" });
        expect(await session(id)).toEqual(before);
      }
      // All of this one is there, until a device runs it: its next words may not be.
      await ok(runOn(web, whole, machineId), 202);
      await ok(runOn(web, whole, laptopId), 202);
      await take(laptop, whole);
      await fails(runOn(web, whole, machineId), 507, "insufficient_storage");
      expect(await ok(runOn(web, whole, laptopId))).toEqual({ changed: false });
    } finally {
      await withApp((app) => app.db.setMeta("storage_bytes", stored));
    }
    await ok(runOn(web, rest, machineId), 202);
    await asks(laptop, rest);
  });
});

describe("two laptops (modes.md §2, §6)", () => {
  it("one that only reports a session does not take it; a prompt in its terminal, or a pick, does", async () => {
    const id = sid(9);
    const { device: other, token } = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Desktop" }), 201);
    const laptop = await connected(dep.laptop.token, "laptop");
    const desktop = await connected(token, "laptop");
    await register(laptop, id);
    await register(desktop, id, { kind: "tui", attached: { kind: "tui", wrapped: true, pid: 77 } });
    const { prompt: queued } = await prompt(id, "on the first one");
    const { lease } = await take(laptop, id);
    await event(laptop, id, lease.epoch, "turn.started", { turnId: "t1", promptId: queued.promptId, source: "viewer", prompt: queued.content });
    await event(laptop, id, lease.epoch, "acp.update", copyOf(queued.promptId));
    await event(laptop, id, lease.epoch, "turn.ended", { turnId: "t1", stopReason: "end_turn", error: null });
    await release(laptop, id, lease.epoch);
    const taken = await acked(desktop, { type: "lease.request", sessionId: id, kind: "tui", reason: "tui_prompt" });
    expect(taken.lease).toMatchObject({ holderDeviceId: other.deviceId, kind: "tui" });
    await report(desktop, id, taken.lease.epoch, "idle");
    await ok(runOn(web, id, laptopId), 202);
    expect(await revokeOf(desktop, id)).toMatchObject({ reason: "bring_back", when: "now" });
    await release(desktop, id, taken.lease.epoch, { ...REST, reason: "bring_back" });
    expect(await take(laptop, id)).toMatchObject({ reason: "bring_back", lease: { holderDeviceId: laptopId } });
    // One whose conversation only the first laptop has cannot go on on the other.
    const old = sid(29);
    await register(laptop, old, { stateSync: "metadata" });
    expect((await fails(runOn(web, old, other.deviceId), 409, "state_unavailable")).details).toEqual({ deviceId: laptopId });
    await register(laptop, old, { stateSync: "partial" });
    await ok(runOn(web, old, other.deviceId), 202);
    await take(desktop, old);
  });
});
