// A session the owner put on the cloud machine stays there until he picks the laptop (modes.md §1, §4.1, handoff.md §5,
// §6; D-129, D-450, D-452). Only a pick moves it (run-on, or bring-back with `when: now | turn_end`): not a wake, a
// crash, the machine's idle exit, a stop or a resize, an own machine's restart, the stored mode, nor a machine that
// cannot run it, which the session waits for. A pick stands when the picked laptop leaves before the session came to it.
// One deployment for the file, FakeMachineProvider under a fake clock; tests run in order and leave their sessions idle,
// because the idle exit and the machine's stop look at every session.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider, ProviderError } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, copyOf, device, fails, giveYes, key, ok, registers, runOn, sleep, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() + 3_600_000 };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let web: Web;
const peers: Peer[] = [];
let k = 9000;
const sid = (n: number) => `5a7c10d0-0000-4000-8000-${String(n).padStart(12, "0")}`;
const RESUME_FROM = { agentSeq: 0, spaceSeqs: {}, transcript: null };
const WRAPPED = { kind: "tui", wrapped: true, pid: 5252 };
const idle = (reason: string) => ({ needed: false, reason, turnState: "idle" });
const stub = () => env.CONTROL.getByName("control");

const session = (id: string): Promise<Json> => ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }));
const machineState = async (): Promise<string> => (await ok(call("GET", "/v1/machine", { cookie: web.cookie }))).state;
const setMode = (mode: string) => ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode }));
const switchTo = (id: string, body?: Json) => call("POST", `/v1/sessions/${id}/bring-back`, { cookie: web.cookie }, body);
const grantOf = (p: Peer, id: string) => p.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id, `lease.granted for ${id}`);
const revokeOf = (p: Peer, id: string, when: string) =>
  p.wait((m) => m.type === "lease.revoke" && m.sessionId === id && m.when === when, `lease.revoke ${when} for ${id}`);
const starts = () => fake.calls.filter((c) => c === "start").length;
const down = () => new ProviderError("provider_unavailable", "the provider is down", { retryAfterMs: 1000 });

async function withApp<T>(fn: (app: App) => T | Promise<T>): Promise<T> {
  return runInDurableObject(stub(), async (instance: Control) => fn((instance as unknown as { app: App }).app));
}

const flag = (id: string) => withApp((app) => app.sessions.get(id)?.staysInCloud === true);

async function advance(ms: number): Promise<void> {
  clock.t += ms;
  await runDurableObjectAlarm(stub());
}

async function until(cond: () => Promise<boolean>, what: string): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (await cond()) return;
    await sleep(10);
  }
  throw new Error(`timed out: ${what}`);
}

async function connected(token: string, role: "laptop" | "machine", extra: Json = {}): Promise<Peer> {
  const { peer } = await device(token, role, extra);
  peers.push(peer);
  return peer;
}

async function register(p: Peer, id: string, attached: Json): Promise<void> {
  const s = { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: attached === null ? "acp" : "tui", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached };
  expect((await registers(p, s)).type).toBe("ack");
}

async function event(eventKey: string, type: string, data: Json): Promise<Json> {
  return { eventKey, type, ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data };
}

async function prompt(id: string, text: string): Promise<string> {
  const r = await ok(call("POST", `/v1/sessions/${id}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++k), content: [{ type: "text", text }] }), 202);
  return r.prompt.promptId as string;
}

async function startTurn(p: Peer, id: string, epoch: number, turnId: string): Promise<string> {
  const delivery = await p.wait((m) => m.type === "session.prompt" && m.sessionId === id, `session.prompt for ${id}`);
  p.send({ type: "ack", replyTo: delivery.id });
  const started = await event(`turn:${turnId}`, "turn.started", { turnId, promptId: delivery.prompt.promptId, source: "viewer", prompt: delivery.prompt.content });
  expect((await p.request({ type: "session.events", sessionId: id, epoch, events: [started] })).type).toBe("ack");
  expect((await p.request({ type: "session.state", sessionId: id, epoch, state: "running" })).type).toBe("ack");
  const promptId = delivery.prompt.promptId as string;
  const copy = await event(`msg:${promptId}:0`, "acp.update", copyOf(promptId)); // the conversation is stored as it grows
  expect((await p.request({ type: "session.events", sessionId: id, epoch, events: [copy] })).type).toBe("ack");
  return promptId;
}

async function endTurn(p: Peer, id: string, epoch: number, turnId: string): Promise<void> {
  const ended = await event(`turn:${turnId}:end`, "turn.ended", { turnId, stopReason: "end_turn", error: null });
  expect((await p.request({ type: "session.events", sessionId: id, epoch, events: [ended] })).type).toBe("ack");
  expect((await p.request({ type: "session.state", sessionId: id, epoch, state: "idle" })).type).toBe("ack");
}

/** The holder gives the idle session back on its own (modes.md §5.7). */
async function idleRelease(p: Peer, id: string, epoch: number): Promise<void> {
  expect((await p.request({ type: "lease.release", sessionId: id, epoch, continuation: idle("none"), resumeFrom: RESUME_FROM })).type).toBe("ack");
}

/** `p` takes its grant of `id` and runs the waiting prompt (to its end unless `busy`). */
async function runTurn(p: Peer, id: string, turnId: string, busy = false): Promise<{ epoch: number; turnId: string; grant: Json }> {
  const grant = await grantOf(p, id);
  p.send({ type: "ack", replyTo: grant.id });
  const epoch = grant.lease.epoch as number;
  expect((await p.request({ type: "session.state", sessionId: id, epoch, state: "idle" })).type).toBe("ack");
  await startTurn(p, id, epoch, turnId);
  if (!busy) await endTurn(p, id, epoch, turnId);
  return { epoch, turnId, grant };
}

/**
 * The laptop has `id` open (a wrapped terminal or none) and sleeps; the phone's prompt waits for it until the owner
 * continues the session on the machine, where a new runner runs the turn.
 */
async function toCloud(laptop: Peer, id: string, attached: Json, busy = false): Promise<{ machine: Peer; epoch: number; turnId: string }> {
  await register(laptop, id, attached);
  if (attached !== null) {
    const lease = (await laptop.request({ type: "lease.request", sessionId: id, kind: "tui", reason: "tui_started" })).result.lease;
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: lease.epoch, state: "idle" })).type).toBe("ack");
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
    expect((await laptop.request({ type: "lease.release", sessionId: id, epoch: lease.epoch, continuation: idle("sleep"), resumeFrom: RESUME_FROM })).type).toBe("ack");
  } else {
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
  }
  await prompt(id, "fake:echo hello from the cloud");
  const waits = await session(id);
  expect([waits.state, waits.pausedReason, waits.continueOn]).toEqual(["paused", "laptop_away", dep.machine.device.deviceId]);
  await ok(runOn(web, id, dep.machine.device.deviceId), 202);
  const machine = await connected(dep.machine.token, "machine");
  const { epoch, turnId } = await runTurn(machine, id, `cloud${id.slice(-3)}`, busy);
  expect(await flag(id)).toBe(true);
  return { machine, epoch, turnId };
}

async function wake(laptop: Peer): Promise<void> {
  expect((await laptop.request({ type: "presence.awake" })).type).toBe("ack");
}

/** No revoke reached the machine, and the summary offers the switch. */
async function staysOnMachine(machine: Peer, id: string): Promise<void> {
  await sleep(50);
  expect(machine.messages.filter((m) => m.type === "lease.revoke" && m.sessionId === id)).toEqual([]);
  const s = await session(id);
  expect([s.where, s.canSwitchToLaptop]).toEqual(["cloud", true]);
}

const noGrant = async (p: Peer, id: string) => {
  await sleep(50);
  expect(p.messages.filter((m) => m.type === "lease.granted" && m.lease.sessionId === id)).toEqual([]);
};

/** The machine's process dies: its socket closes without the idle exit, and after wsCloseGraceMs it counts as stopped. */
async function crash(machine: Peer): Promise<void> {
  machine.close();
  await sleep(100);
  await advance(DEFAULTS.wsCloseGraceMs + 1);
  await until(async () => (await machineState()) === "stopped", "machine stopped after the crash");
}

/** Runs fn with the deployment's machine taken as an own machine (machine.md §1.6: idleExitS 0; the test env says fly). */
async function asOwnMachine(fn: () => Promise<void>): Promise<void> {
  await withApp((app) => Object.defineProperty(app.machine, "kind", { configurable: true, get: () => "own" }));
  try {
    await fn();
  } finally {
    await withApp((app) => delete (app.machine as unknown as Record<string, unknown>)["kind"]);
  }
}

/** Switch {when: turn_end} while the machine has the phone's prompt but has sent no `running` state yet. */
async function switchWhileTheReplyStarts(machine: Peer, laptop: Peer, id: string, epoch: number, started: boolean): Promise<void> {
  const delivery = await machine.wait((m) => m.type === "session.prompt" && m.sessionId === id, `session.prompt for ${id}`);
  machine.send({ type: "ack", replyTo: delivery.id });
  const turnId = `start${id.slice(-3)}`;
  const { promptId } = delivery.prompt;
  const begin = [await event(`turn:${turnId}`, "turn.started", { turnId, promptId, source: "viewer", prompt: delivery.prompt.content }), await event(`msg:${promptId}:0`, "acp.update", copyOf(promptId))];
  if (started) expect((await machine.request({ type: "session.events", sessionId: id, epoch, events: begin })).type).toBe("ack");
  const switched = await ok(switchTo(id, { when: "turn_end" }), 202);
  expect(switched.session.switchAtTurnEnd).toBe(true);
  const revoke = await revokeOf(machine, id, "turn_end");
  expect(revoke).toMatchObject({ epoch, reason: "bring_back", deadlineMs: null });
  machine.send({ type: "ack", replyTo: revoke.id });
  // The reply runs and ends on the machine; then the session moves with no continuation.
  if (!started) expect((await machine.request({ type: "session.events", sessionId: id, epoch, events: begin })).type).toBe("ack");
  expect((await machine.request({ type: "session.state", sessionId: id, epoch, state: "running" })).type).toBe("ack");
  await endTurn(machine, id, epoch, turnId);
  expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: idle("bring_back"), resumeFrom: RESUME_FROM })).type).toBe("ack");
  const back = await grantOf(laptop, id);
  expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1 }, continuation: null });
  laptop.send({ type: "ack", replyTo: back.id });
  expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
  await idleRelease(laptop, id, epoch + 1);
}

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
});

afterAll(() => {
  for (const p of peers) p.close();
  setClock(null);
  setProviderFactory(null);
});

describe("the machine is lost while a session's place is there (modes.md §1)", () => {
  it("a machine crash moves nothing: the next prompt starts the machine again and runs there", async () => {
    const id = sid(1);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await idleRelease(machine, id, epoch);
    await wake(laptop);
    await crash(machine);
    const s = await session(id);
    expect([s.where, s.lease, s.canSwitchToLaptop]).toEqual(["cloud", null, true]);
    const before = starts();
    await prompt(id, "fake:echo the machine starts again");
    await until(async () => starts() > before, "machine start");
    expect((await session(id)).state).toBe("handoff");
    await noGrant(laptop, id);
    const again = await connected(dep.machine.token, "machine");
    const { epoch: next, grant } = await runTurn(again, id, `again${id.slice(-3)}`);
    expect(grant).toMatchObject({ reason: "prompt", lease: { holderDeviceId: dep.machine.device.deviceId, epoch: epoch + 1 } });
    await idleRelease(again, id, next);
    await noGrant(laptop, id);
  });

  it("a session whose cloud machine cannot start waits there, offers the awake laptop, and runs on it once the owner picks it", async () => {
    const id = sid(2);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await idleRelease(machine, id, epoch);
    await wake(laptop);
    await crash(machine);
    fake.failNext("start", down());
    await prompt(id, "fake:echo the machine is down");
    await until(async () => (await ok(call("GET", "/v1/machine", { cookie: web.cookie }))).lastError?.code === "provider_unavailable", "first start failure");
    // It waits while the machine retries its start.
    await noGrant(laptop, id);
    expect((await session(id)).canSwitchToLaptop).toBe(true);
    for (const delay of DEFAULTS.machineStartRetryDelaysMs) {
      fake.failNext("start", down());
      const n = starts();
      await advance(delay + 1);
      await until(async () => starts() > n, "retry attempt");
    }
    await until(async () => (await machineState()) === "failed", "failed after the retries");
    // The laptop's heartbeats (auto-answered pings, real time) do not follow the fake clock, so the retries took it past
    // offlineAfterMs: a first message makes it seen again, and its next presence.awake re-evaluates with it present.
    await wake(laptop);
    await wake(laptop);
    await noGrant(laptop, id);
    const waits = await session(id);
    expect([waits.state, waits.pausedReason, waits.where, waits.continueOn, waits.canSwitchToLaptop]).toEqual(["paused", "machine_start_failed", "cloud", dep.laptop.device.deviceId, true]);
    // A machine that cannot take it refuses the pick, and nothing changes.
    expect((await fails(runOn(web, id, dep.machine.device.deviceId), 409, "machine_unavailable")).details).toEqual({ deviceId: dep.machine.device.deviceId, reason: "machine_start_failed" });
    await ok(runOn(web, id, waits.continueOn), 202);
    const { epoch: next, grant } = await runTurn(laptop, id, `lap${id.slice(-3)}`);
    expect(grant).toMatchObject({ reason: "bring_back", lease: { holderDeviceId: dep.laptop.device.deviceId, epoch: epoch + 1 } });
    expect(await flag(id)).toBe(false);
    await idleRelease(laptop, id, next);
    expect((await session(id)).canSwitchToLaptop).toBeUndefined();
    // The owner starts the machine again: it takes picks from then on.
    await ok(call("POST", "/v1/machine/start", { cookie: web.cookie }, {}), 202);
    await connected(dep.machine.token, "machine");
    expect(await machineState()).toBe("ready");
  });
});

describe("while a session's place is the machine (modes.md §4.1, §6)", () => {
  it("a terminal's lease request gets lease_held naming the machine, also once the machine released the session", async () => {
    const id = sid(3);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, WRAPPED);
    await wake(laptop);
    await staysOnMachine(machine, id);
    const held = { holderDeviceId: dep.machine.device.deviceId, holderKind: "machine" };
    expect(await laptop.request({ type: "lease.request", sessionId: id, kind: "tui", reason: "tui_prompt" })).toMatchObject({ type: "error", code: "lease_held", details: held });
    await idleRelease(machine, id, epoch);
    for (const reason of ["tui_prompt", "tui_started", "local_resume"]) {
      expect(await laptop.request({ type: "lease.request", sessionId: id, kind: "tui", reason }), reason).toMatchObject({ type: "error", code: "lease_held", details: held });
    }
    expect(await laptop.request({ type: "lease.request", sessionId: id, kind: "acp", reason: "local_resume" })).toMatchObject({ type: "error", code: "lease_held", details: held });
    const s = await session(id);
    expect([s.state, s.where, s.lease, s.canSwitchToLaptop]).toEqual(["idle", "cloud", null, true]);
  });

  it("canSwitchToLaptop follows the laptop's presence, and sessions.changed carries it", async () => {
    const id = sid(4);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await idleRelease(machine, id, epoch);
    const { peer: view } = await viewer(web.cookie, ["sessions"]);
    peers.push(view);
    const pushed = (can: boolean) =>
      view.wait(
        (m) => m.type === "sessions.changed" && m.sessions.some((x: Json) => x.sessionId === id && (x.canSwitchToLaptop === true) === can),
        `sessions.changed with canSwitchToLaptop ${can}`,
      );
    await pushed(false); // the snapshot: the laptop sleeps
    await wake(laptop);
    await pushed(true);
    expect((await laptop.request({ type: "presence.sleeping", reason: "user" })).type).toBe("ack");
    await pushed(false);
    await fails(switchTo(id, {}), 409, "laptop_not_present");
    await wake(laptop);
    await pushed(true);
    expect(await flag(id)).toBe(true);
  });
});

describe("the machine stops by itself (modes.md §8: the idle exit moves nothing)", () => {
  it("the idle exit is acked; a session open in a wrapped terminal comes back into it only when the owner picks the laptop, and the others run where they ran", async () => {
    const wrapped = sid(5);
    const plain = sid(6);
    const laptop = await connected(dep.laptop.token, "laptop");
    const a = await toCloud(laptop, wrapped, WRAPPED);
    await idleRelease(a.machine, wrapped, a.epoch);
    const b = await toCloud(laptop, plain, null);
    await idleRelease(b.machine, plain, b.epoch);
    await wake(laptop);
    await noGrant(laptop, wrapped);
    expect((await session(wrapped)).canSwitchToLaptop).toBe(true);
    // idleExitS without leases or work: the runner asks to exit and the router accepts.
    expect((await b.machine.request({ type: "presence.sleeping", reason: "shutdown" })).type).toBe("ack");
    expect(await machineState()).toBe("stopping");
    await noGrant(laptop, wrapped);
    expect([await flag(wrapped), await flag(plain), await flag(sid(4))]).toEqual([true, true, true]);
    await ok(switchTo(wrapped, {}), 202);
    const back = await grantOf(laptop, wrapped);
    expect(back).toMatchObject({ reason: "bring_back", lease: { holderDeviceId: dep.laptop.device.deviceId, epoch: a.epoch + 1, kind: "tui" } });
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: wrapped, epoch: a.epoch + 1, state: "idle" })).type).toBe("ack");
    await idleRelease(laptop, wrapped, a.epoch + 1);
    await noGrant(laptop, plain);
    const s = await session(plain);
    expect([s.where, s.lease, s.canSwitchToLaptop]).toEqual(["cloud", null, true]);
    // Its next prompt starts the machine again and runs there.
    b.machine.close();
    await until(async () => (await machineState()) === "stopped", "machine stopped after its idle exit");
    const before = starts();
    await prompt(plain, "fake:echo on the machine again");
    await until(async () => starts() > before, "machine start");
    const again = await connected(dep.machine.token, "machine");
    const { epoch } = await runTurn(again, plain, `again${plain.slice(-3)}`);
    await idleRelease(again, plain, epoch);
    await noGrant(laptop, plain);
  });

  it("a refused idle exit (a prompt waits for the machine) moves nothing either", async () => {
    const id = sid(7);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await idleRelease(machine, id, epoch);
    await wake(laptop);
    await prompt(id, "fake:echo while the machine idles out");
    const refused = await machine.request({ type: "presence.sleeping", reason: "shutdown" });
    expect(refused).toMatchObject({ type: "error", code: "machine_busy" });
    expect(await machineState()).toBe("ready");
    expect(await flag(id)).toBe(true);
    expect((await session(id)).canSwitchToLaptop).toBe(true);
    const { epoch: next, grant } = await runTurn(machine, id, `next${id.slice(-3)}`);
    expect(grant).toMatchObject({ reason: "prompt", lease: { holderDeviceId: dep.machine.device.deviceId } });
    await idleRelease(machine, id, next);
    await noGrant(laptop, id);
  });
});

describe("the owner stops the machine (modes.md §8, D-453)", () => {
  it("a cut reply waits there and starts nothing; the wrapped terminal gets it when the owner picks the laptop, and a prompt to another session there starts the machine", async () => {
    const id = sid(8);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch, turnId } = await toCloud(laptop, id, WRAPPED, true);
    await wake(laptop);
    await staysOnMachine(machine, id);
    await ok(call("POST", "/v1/machine/stop", { cookie: web.cookie }, { force: true }), 202);
    expect(await machine.next("device.drain")).toMatchObject({ reason: "stop" });
    const cut = { needed: true, reason: "shutdown", turnState: "mid_turn", turnId, cutAt: clock.t, fromDeviceId: dep.machine.device.deviceId };
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: cut, resumeFrom: RESUME_FROM })).type).toBe("ack");
    machine.close();
    // The runner's connection breaks and comes back meanwhile: the stop goes on, and nothing runs there.
    const reconnected = await connected(dep.machine.token, "machine");
    await noGrant(reconnected, id);
    expect(await machineState()).toBe("draining");
    reconnected.close();
    const before = starts();
    await advance(1);
    await until(async () => (await machineState()) === "stopped", "machine stopped by its owner");
    await wake(laptop);
    await advance(DEFAULTS.presenceCheckIntervalMs + 1);
    expect([starts(), await machineState(), await flag(id)]).toEqual([before, "stopped", true]);
    await noGrant(laptop, id);
    const waits = await session(id);
    expect([waits.state, waits.pausedReason, waits.where, waits.continueOn]).toEqual(["paused", "machine_offline", "cloud", dep.laptop.device.deviceId]);
    await ok(switchTo(id, {}), 202);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "tui" }, continuation: { needed: true, reason: "shutdown", turnId } });
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    await idleRelease(laptop, id, epoch + 1);
    expect(starts()).toBe(before);
    const plain = sid(6);
    await prompt(plain, "fake:echo please start again");
    await until(async () => starts() > before, "machine start");
    const again = await connected(dep.machine.token, "machine");
    const { epoch: next } = await runTurn(again, plain, `stop${plain.slice(-3)}`);
    await idleRelease(again, plain, next);
  });
});

describe("the stored mode (modes.md §1, D-451)", () => {
  it("moves nothing: a session stays where the owner put it through every value, and `auto` reads as `laptop`", async () => {
    const id = sid(9);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await wake(laptop);
    for (const [mode, stored] of [["cloud", "cloud"], ["laptop", "laptop"], ["auto", "laptop"]] as const) {
      expect((await setMode(mode)).mode).toBe(stored);
      await staysOnMachine(machine, id);
    }
    await idleRelease(machine, id, epoch);
    await noGrant(laptop, id);
    await ok(switchTo(id, {}), 202);
    const back = await grantOf(laptop, id);
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: back.lease.epoch, state: "idle" })).type).toBe("ack");
    await setMode("cloud");
    expect([await flag(id), (await session(id)).canSwitchToLaptop]).toEqual([false, undefined]);
    await idleRelease(laptop, id, back.lease.epoch);
    await prompt(id, "fake:echo on the laptop");
    const { epoch: next, grant } = await runTurn(laptop, id, `lap${id.slice(-3)}`);
    expect(grant).toMatchObject({ reason: "prompt", lease: { holderDeviceId: dep.laptop.device.deviceId } });
    await idleRelease(laptop, id, next);
    await setMode("laptop");
  });
});

describe("the laptop wakes before the machine ran anything (handoff.md §9)", () => {
  it("it takes nothing back; once the owner picks it, the cut reply goes on there", async () => {
    const id = sid(10);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id, null);
    const lease = (await laptop.request({ type: "lease.request", sessionId: id, kind: "acp", reason: "local_resume" })).result.lease;
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: lease.epoch, state: "running" })).type).toBe("ack");
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
    const cut = { needed: true, reason: "sleep", turnState: "mid_turn", turnId: null, cutAt: clock.t, fromDeviceId: dep.laptop.device.deviceId };
    expect((await laptop.request({ type: "lease.release", sessionId: id, epoch: lease.epoch, continuation: cut, resumeFrom: RESUME_FROM })).type).toBe("ack");
    await ok(runOn(web, id, dep.machine.device.deviceId), 202);
    const machine = await connected(dep.machine.token, "machine");
    const granted = await grantOf(machine, id);
    expect(granted).toMatchObject({ reason: "handoff", continuation: { needed: true, reason: "sleep" } });
    machine.send({ type: "ack", replyTo: granted.id });
    await sleep(20);
    // No session.state yet (the machine still syncs).
    await wake(laptop);
    await staysOnMachine(machine, id);
    await ok(switchTo(id, {}), 202);
    const revoke = await revokeOf(machine, id, "now");
    expect(revoke).toMatchObject({ epoch: granted.lease.epoch, reason: "bring_back" });
    machine.send({ type: "ack", replyTo: revoke.id });
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch: granted.lease.epoch, continuation: cut, resumeFrom: RESUME_FROM })).type).toBe("ack");
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: granted.lease.epoch + 1 }, continuation: { needed: true, reason: "sleep" } });
    expect(await flag(id)).toBe(false);
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: granted.lease.epoch + 1, state: "idle" })).type).toBe("ack");
    await idleRelease(laptop, id, granted.lease.epoch + 1);
  });
});

describe("Switch to laptop (handoff.md §6, D-129)", () => {
  it("a state the machine sends during the switch's revoke does not put the session back there", async () => {
    const id = sid(11);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await wake(laptop);
    await staysOnMachine(machine, id);
    await ok(switchTo(id, {}), 202);
    const revoke = await revokeOf(machine, id, "now");
    expect(revoke).toMatchObject({ epoch, reason: "bring_back" });
    machine.send({ type: "ack", replyTo: revoke.id });
    expect((await machine.request({ type: "session.state", sessionId: id, epoch, state: "idle" })).type).toBe("ack");
    expect(await flag(id)).toBe(false);
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: idle("bring_back"), resumeFrom: RESUME_FROM })).type).toBe("ack");
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { holderDeviceId: dep.laptop.device.deviceId, epoch: epoch + 1 } });
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    await idleRelease(laptop, id, epoch + 1);
  });

  it("when the reply ends: the reply finishes on the machine, then the session moves with no continuation", async () => {
    const id = sid(12);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch, turnId } = await toCloud(laptop, id, WRAPPED, true);
    await wake(laptop);
    await staysOnMachine(machine, id);
    const switched = await ok(switchTo(id, { when: "turn_end" }), 202);
    expect([switched.session.where, switched.session.switchAtTurnEnd, switched.session.canSwitchToLaptop]).toEqual(["cloud", true, undefined]);
    const revoke = await revokeOf(machine, id, "turn_end");
    expect(revoke).toMatchObject({ epoch, reason: "bring_back", deadlineMs: null });
    machine.send({ type: "ack", replyTo: revoke.id });
    await noGrant(laptop, id);
    // The reply ends on the machine; its states during the revoke do not put the session back there.
    await endTurn(machine, id, epoch, turnId);
    const waiting = await session(id);
    expect([waiting.switchAtTurnEnd, waiting.lease?.status]).toEqual([true, "revoking"]);
    expect(await flag(id)).toBe(false);
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: idle("bring_back"), resumeFrom: RESUME_FROM })).type).toBe("ack");
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "tui" } });
    expect(back.continuation).toBeNull();
    const after = await session(id);
    expect([after.switchAtTurnEnd, after.canSwitchToLaptop, after.where]).toEqual([undefined, undefined, "laptop"]);
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    await register(laptop, id, null);
    await idleRelease(laptop, id, epoch + 1);
  });

  it("when the reply ends, on an idle session: it moves at once", async () => {
    const id = sid(13);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await wake(laptop);
    await staysOnMachine(machine, id);
    const switched = await ok(switchTo(id, { when: "turn_end" }), 202);
    expect(switched.session.switchAtTurnEnd).toBeUndefined();
    const revoke = await revokeOf(machine, id, "now");
    expect(revoke).toMatchObject({ epoch, reason: "bring_back", deadlineMs: DEFAULTS.revokeDeadlineMs });
    machine.send({ type: "ack", replyTo: revoke.id });
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: idle("bring_back"), resumeFrom: RESUME_FROM })).type).toBe("ack");
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1 } });
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    await idleRelease(laptop, id, epoch + 1);
  });

  it("an invalid when is refused; no body means now (0.1.0 clients), which replaces a pending switch at the reply's end", async () => {
    const id = sid(14);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch, turnId } = await toCloud(laptop, id, null, true);
    await wake(laptop);
    await staysOnMachine(machine, id);
    for (const when of ["soon", "", null, true]) expect((await fails(switchTo(id, { when }), 422, "invalid_request")).details).toEqual({ field: "when", reason: "enum" });
    expect(await flag(id)).toBe(true);
    await ok(switchTo(id, { when: "turn_end" }), 202);
    const first = await revokeOf(machine, id, "turn_end");
    machine.send({ type: "ack", replyTo: first.id });
    const now = await ok(switchTo(id), 202);
    expect(now.session.switchAtTurnEnd).toBeUndefined();
    const second = await revokeOf(machine, id, "now");
    expect(second).toMatchObject({ epoch, reason: "bring_back", deadlineMs: DEFAULTS.revokeDeadlineMs });
    machine.send({ type: "ack", replyTo: second.id });
    const cut = { needed: true, reason: "bring_back", turnState: "mid_turn", turnId, cutAt: clock.t, fromDeviceId: dep.machine.device.deviceId };
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: cut, resumeFrom: RESUME_FROM })).type).toBe("ack");
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1 }, continuation: { needed: true, reason: "bring_back", turnId } });
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    await idleRelease(laptop, id, epoch + 1);
  });

  it("the owner picks the machine again while a switch waits for the reply's end: the switch is taken back at once", async () => {
    const id = sid(15);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch, turnId } = await toCloud(laptop, id, null, true);
    await wake(laptop);
    await ok(switchTo(id, { when: "turn_end" }), 202);
    const revoke = await revokeOf(machine, id, "turn_end");
    machine.send({ type: "ack", replyTo: revoke.id });
    const { session: kept } = await ok(runOn(web, id, dep.machine.device.deviceId), 202);
    const cancel = await machine.next("lease.revoke_cancel");
    expect(cancel).toMatchObject({ sessionId: id, epoch });
    machine.send({ type: "ack", replyTo: cancel.id });
    expect(await flag(id)).toBe(true);
    expect([kept.state, kept.lease?.status, kept.switchAtTurnEnd, kept.canSwitchToLaptop]).toEqual(["running", "active", undefined, true]);
    // The laptop sleeps and wakes while the same reply runs, before any new state: no move at the reply's end.
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
    await wake(laptop);
    await staysOnMachine(machine, id);
    expect((await session(id)).switchAtTurnEnd).toBeUndefined();
    await endTurn(machine, id, epoch, turnId);
    expect(await flag(id)).toBe(true);
    await staysOnMachine(machine, id);
    await noGrant(laptop, id);
    await idleRelease(machine, id, epoch);
  });

  it("the laptop sleeps while a switch waits for the reply's end: the pick stands, and the session comes to it at the wake", async () => {
    const id = sid(22);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch, turnId } = await toCloud(laptop, id, null, true);
    await wake(laptop);
    await ok(switchTo(id, { when: "turn_end" }), 202);
    const revoke = await revokeOf(machine, id, "turn_end");
    machine.send({ type: "ack", replyTo: revoke.id });
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
    const kept = await session(id);
    expect([kept.state, kept.lease?.status, kept.switchAtTurnEnd]).toEqual(["handoff", "revoking", true]);
    await endTurn(machine, id, epoch, turnId);
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: idle("bring_back"), resumeFrom: RESUME_FROM })).type).toBe("ack");
    expect(machine.messages.filter((m) => m.type === "lease.revoke_cancel")).toEqual([]);
    const waits = await session(id);
    expect([waits.state, waits.pausedReason, waits.where, waits.continueOn]).toEqual(["paused", "laptop_away", "laptop", dep.machine.device.deviceId]);
    await noGrant(machine, id);
    await wake(laptop);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1 }, continuation: null });
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    await idleRelease(laptop, id, epoch + 1);
  });

  it("a switch whose laptop left waits for it; when the owner picks the machine instead, that grant is not labeled bring_back", async () => {
    const id = sid(16);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch, turnId } = await toCloud(laptop, id, null, true);
    await wake(laptop);
    await ok(switchTo(id, { when: "now" }), 202);
    const revoke = await revokeOf(machine, id, "now");
    machine.send({ type: "ack", replyTo: revoke.id });
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
    const cut = { needed: true, reason: "bring_back", turnState: "mid_turn", turnId, cutAt: clock.t, fromDeviceId: dep.machine.device.deviceId };
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: cut, resumeFrom: RESUME_FROM })).type).toBe("ack");
    await noGrant(machine, id);
    const waits = await session(id);
    expect([waits.state, waits.pausedReason, waits.continueOn]).toEqual(["paused", "laptop_away", dep.machine.device.deviceId]);
    await ok(runOn(web, id, waits.continueOn), 202);
    const again = await grantOf(machine, id);
    expect(again).toMatchObject({ reason: "handoff", lease: { holderDeviceId: dep.machine.device.deviceId, epoch: epoch + 1 }, continuation: { needed: true, reason: "bring_back" } });
    const events = await ok(call("GET", `/v1/sessions/${id}/events?afterSeq=0`, { cookie: web.cookie }));
    const handoffs = (events.events as Json[]).filter((e) => e.type === "handoff").map((e) => e.data.reason);
    expect(handoffs.at(-1)).toBe("handoff");
    machine.send({ type: "ack", replyTo: again.id });
    expect((await machine.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    expect(await flag(id)).toBe(true);
    await idleRelease(machine, id, epoch + 1);
  });

  it("when the reply ends, with a prompt the machine has but has not started: it waits for that reply", async () => {
    const id = sid(17);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await wake(laptop);
    await staysOnMachine(machine, id);
    await prompt(id, "fake:echo a reply about to start");
    await switchWhileTheReplyStarts(machine, laptop, id, epoch, false);
  });

  it("when the reply ends, with a reply the machine started but not yet reported running: it waits for that reply", async () => {
    const id = sid(18);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await wake(laptop);
    await staysOnMachine(machine, id);
    await prompt(id, "fake:echo a reply that just started");
    await switchWhileTheReplyStarts(machine, laptop, id, epoch, true);
  });

  it("a switch whose laptop leaves before the grant waits for it, starts no machine, and is granted when it connects again", async () => {
    const id = sid(19);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await idleRelease(machine, id, epoch);
    await wake(laptop);
    await crash(machine);
    // The laptop's socket drops; within wsCloseGraceMs it still counts as present, so the switch is accepted.
    laptop.close();
    await sleep(100);
    expect((await ok(switchTo(id, {}), 202)).session.state).toBe("handoff");
    const before = starts();
    await advance(DEFAULTS.wsCloseGraceMs + 1);
    await sleep(50);
    expect(starts()).toBe(before);
    const s = await session(id);
    expect([s.state, s.pausedReason, s.where, s.lease]).toEqual(["paused", "laptop_away", "laptop", null]);
    expect(await withApp((app) => app.sessions.machineWanted(clock.t))).toBe(false);
    const back = await connected(dep.laptop.token, "laptop");
    const grant = await grantOf(back, id);
    expect(grant).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1 }, continuation: null });
    back.send({ type: "ack", replyTo: grant.id });
    expect((await back.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    await idleRelease(back, id, epoch + 1);
    expect(starts()).toBe(before);
  });
});

describe("the machine stops for the owner's resize, an own machine restarts (modes.md §8: nothing moves)", () => {
  it("after the owner's resize the session is still on the machine: the runner's shutdown during it moves nothing; the next prompt runs there", async () => {
    const id = sid(20);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, WRAPPED);
    await idleRelease(machine, id, epoch);
    await wake(laptop);
    await noGrant(laptop, id);
    const size = fake.size === "medium" ? "large" : "medium";
    await ok(call("POST", "/v1/machine/resize", { cookie: web.cookie }, { size }), 202);
    // (The outbox sends the earlier owner stop's unacked drain to every new runner socket too.)
    await machine.wait((m) => m.type === "device.drain" && m.reason === "resize", "device.drain resize");
    await advance(1);
    await until(async () => (await machineState()) === "stopped" && fake.size === size, "machine stopped and resized");
    // The provider's stop sends SIGTERM: the runner says presence.sleeping {shutdown}, as at its idle exit.
    expect((await machine.request({ type: "presence.sleeping", reason: "shutdown" })).type).toBe("ack");
    machine.close();
    await noGrant(laptop, id);
    expect(await flag(id)).toBe(true);
    const s = await session(id);
    expect([s.where, s.lease, s.canSwitchToLaptop]).toEqual(["cloud", null, true]);
    const before = starts();
    await prompt(id, "fake:echo after the resize");
    await until(async () => starts() > before, "machine start");
    const again = await connected(dep.machine.token, "machine");
    const { epoch: next, grant } = await runTurn(again, id, `size${id.slice(-3)}`);
    expect(grant).toMatchObject({ reason: "prompt", lease: { holderDeviceId: dep.machine.device.deviceId } });
    await idleRelease(again, id, next);
    await noGrant(laptop, id);
  });

  it("after an own machine's restart the session is still there: its shutdown is acked and moves nothing; the next prompt runs there", async () => {
    const id = sid(21);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, WRAPPED);
    await idleRelease(machine, id, epoch);
    await wake(laptop);
    await asOwnMachine(async () => {
      expect(await machineState()).toBe("ready");
      // A docker restart, a host reboot or an image update: SIGTERM, then the runner connects again.
      expect((await machine.request({ type: "presence.sleeping", reason: "shutdown" })).type).toBe("ack");
      machine.close();
      await noGrant(laptop, id);
      expect(await flag(id)).toBe(true);
      const again = await connected(dep.machine.token, "machine");
      const s = await session(id);
      expect([s.where, s.lease, s.canSwitchToLaptop]).toEqual(["cloud", null, true]);
      await prompt(id, "fake:echo after the restart");
      const { epoch: next, grant } = await runTurn(again, id, `own${id.slice(-3)}`);
      expect(grant).toMatchObject({ reason: "prompt", lease: { holderDeviceId: dep.machine.device.deviceId } });
      await idleRelease(again, id, next);
      await noGrant(laptop, id);
    });
  });
});

describe("an own machine goes away in the middle of a reply", () => {
  const BYPASS = "bypassPermissions";
  const CAN = { capabilities: ["acp", "agent_mode", "owner_yes"] };

  it.each([
    ["the owner's pick takes it to the laptop, in Bypass permissions, which he picked for the machine", 40, true],
    ["one that an older router let go there with no pick goes on in the mode that asks", 41, false],
  ])("it waits, and the laptop takes nothing by itself: %s (modes.md §6.1)", async (_what, n, picked) => {
    const id = sid(n);
    await giveYes(web);
    const laptop = await connected(dep.laptop.token, "laptop", CAN);
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
    const machine = await connected(dep.machine.token, "machine", CAN);
    await asOwnMachine(async () => {
      const body = { idempotencyKey: key(++k), agent: "claude", spaceId: dep.space.spaceId, cwd: "", deviceId: dep.machine.device.deviceId, prompt: [{ type: "text", text: "clean up" }], agentModeId: BYPASS };
      const { requestId } = await ok(call("POST", "/v1/sessions", { cookie: web.cookie }, body), 202);
      const { lease, prompt: first } = await machine.wait((m) => m.type === "session.create" && m.requestId === requestId, "session.create");
      const reg = { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null, requestId };
      expect((await registers(machine, reg)).type).toBe("ack");
      expect((await machine.request({ type: "session.state", sessionId: id, epoch: lease.epoch, state: "running" })).type).toBe("ack");
      const started = await event("turn:cut", "turn.started", { turnId: "cut", promptId: first.promptId, source: "viewer", prompt: first.content });
      expect((await machine.request({ type: "session.events", sessionId: id, epoch: lease.epoch, events: [started] })).type).toBe("ack");
      await wake(laptop);
      machine.close();
      for (let waited = 0; waited < 2 * DEFAULTS.leaseTtlMs; waited += 5000) {
        await sleep(20);
        await advance(5000);
        await wake(laptop);
      }
      await noGrant(laptop, id);
      const waits = await session(id);
      expect([waits.state, waits.pausedReason, waits.where, waits.continueOn, waits.agentModeId]).toEqual(["paused", "machine_offline", "cloud", dep.laptop.device.deviceId, BYPASS]);
      if (picked) await ok(runOn(web, id, dep.laptop.device.deviceId), 202);
      else {
        await withApp((app) => {
          const s = app.sessions.get(id)!;
          delete s.staysInCloud;
          app.sessions.evaluate(s, clock.t);
        });
      }
      const grant = await grantOf(laptop, id);
      expect(grant).toMatchObject({ reason: picked ? "bring_back" : "handoff", continuation: { needed: true, reason: "lease_expired" }, session: { agentModeId: BYPASS } });
      expect([grant.pickedModeId, grant.session.wantedAgentModeId]).toEqual(picked ? [BYPASS, undefined] : [undefined, "default"]);
      laptop.send({ type: "ack", replyTo: grant.id });
      expect((await laptop.request({ type: "session.state", sessionId: id, epoch: grant.lease.epoch, state: "idle" })).type).toBe("ack");
      if (!picked) expect((await laptop.wait((m) => m.type === "session.set_mode" && m.sessionId === id, "session.set_mode")).agentModeId).toBe("default");
      expect(laptop.messages.filter((m) => m.type === "session.set_mode" && m.sessionId === id)).toEqual([]);
      await idleRelease(laptop, id, grant.lease.epoch);
    });
  });
});
