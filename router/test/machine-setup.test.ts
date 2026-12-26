// modes.md §8 and stream.md §5 (D-133, D-134) under a fake clock with FakeMachineProvider: a runner whose hello says
// `setup: "running"` keeps the machine `starting`, without a grant, until its `presence.awake` or
// machineSetupTimeoutMs; a runner lost during its set-up is a failed start attempt, not a new start cycle; an own
// machine is `starting` the same way. One deployment for the file: every test first brings the machine to `stopped`.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, connect, instanceId, key, ok, sleep, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let web: Web;
let k = 70_000;
const open: Peer[] = [];
const stub = () => env.CONTROL.getByName("control");
const inApp = <T>(fn: (app: App) => T) => runInDurableObject(stub(), async (instance: Control) => fn((instance as unknown as { app: App }).app));
const machine = () => ok(call("GET", "/v1/machine", { cookie: web.cookie }));
const request = (id: string) => ok(call("GET", `/v1/session-requests/${id}`, { cookie: web.cookie }));
const starts = () => fake.calls.filter((c) => c === "start").length;
const slowWarnings = async () => ((await ok(call("GET", "/v1/status", { cookie: web.cookie }))).warnings as Json[]).filter((w) => w.code === "machine_setup_slow");
/** When the Durable Object's alarm is set to run next. */
const alarmAt = () => runInDurableObject(stub(), async (_instance: Control, state: DurableObjectState) => state.storage.getAlarm());
const statusCalls = () => fake.calls.filter((c) => c === "status").length;

async function advance(ms: number): Promise<void> {
  clock.t += ms;
  await runDurableObjectAlarm(stub());
}

async function until(cond: () => Promise<boolean>, what: string): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (await cond()) return;
    await sleep(5);
  }
  throw new Error(`timed out: ${what}`);
}

/** A runner socket after hello/welcome. `instance` is its process: the same one again is a reconnect of that process. */
async function runner(setup: "running" | "done" | null, instance = instanceId()): Promise<{ peer: Peer; instance: string }> {
  const peer = await connect("/v1/ws/device", { token: dep.machine.token });
  open.push(peer);
  const hello = { type: "hello", role: "machine", instanceId: instance, appVersion: "0.2.0", os: "linux", arch: "amd64", agents: [{ agent: "claude", auth: "subscription", version: "2.1.0" }] };
  expect((await peer.request(setup === null ? hello : { ...hello, setup })).type).toBe("welcome");
  return { peer, instance };
}

/** Closes a runner socket and waits until the router has seen the close. */
async function drop(peer: Peer): Promise<void> {
  peer.close();
  await until(() => inApp((app) => app.devices.machine()?.closedAt != null), "the router saw the runner's socket close");
}

/** Lets `ms` pass in steps under offlineAfterMs, with a frame from the runner in each, so that it stays seen. */
async function pass(peer: Peer, ms: number): Promise<void> {
  for (let left = ms; left > 0; left -= 20_000) {
    expect((await peer.request({ type: "lease.renew", leases: [] })).type).toBe("ack");
    await advance(Math.min(20_000, left));
  }
}

/** No runner, no session that wants the machine, and the machine `stopped`. */
async function stopped(): Promise<void> {
  for (const p of open.splice(0)) p.close();
  await until(async () => {
    await advance(DEFAULTS.offlineAfterMs + 1);
    return (await machine()).state === "stopped";
  }, "machine stopped");
}

const start = () => ok(call("POST", "/v1/machine/start", { cookie: web.cookie }, {}), 202);

/** A session started from the phone on the machine: it wants the machine until `end` answers its `session.create`. */
async function newSession(on: Json = { deviceId: dep.machine.device.deviceId }): Promise<{ requestId: string; end: (peer: Peer) => Promise<void> }> {
  const body = { idempotencyKey: key(++k), agent: "claude", spaceId: dep.space.spaceId, cwd: "", ...on, prompt: [{ type: "text", text: "go" }] };
  const created = await ok(call("POST", "/v1/sessions", { cookie: web.cookie }, body), 202);
  const requestId = created.requestId as string;
  return {
    requestId,
    end: async (peer) => {
      const create = await peer.next("session.create");
      expect(create.requestId).toBe(requestId);
      const failed = { type: "session.create_failed", requestId, error: { code: "create_failed", message: "the test ends here", retryable: false } };
      expect((await peer.request(failed)).type).toBe("ack");
    },
  };
}

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
});

afterAll(() => {
  for (const p of open) p.close();
  setClock(null);
  setProviderFactory(null);
});

describe("ready after the runner's set-up (modes.md §8, stream.md §5, D-133)", () => {
  it("keeps a machine whose runner says setup running in starting, without a grant, until its presence.awake", async () => {
    const session = await newSession();
    await until(async () => starts() === 1, "provider start");
    const r = await runner("running");
    expect(await machine()).toMatchObject({ state: "starting", settingUp: true, retry: null, lastError: null });
    await pass(r.peer, DEFAULTS.presenceCheckIntervalMs);
    expect((await machine()).state).toBe("starting");
    expect((await request(session.requestId)).state).toBe("pending");
    expect(r.peer.messages.filter((m) => m.type === "session.create")).toEqual([]);

    expect((await r.peer.request({ type: "presence.awake" })).type).toBe("ack");
    const m = await machine();
    expect([m.state, m.settingUp]).toEqual(["ready", undefined]);
    await session.end(r.peer);
  });

  it("calls a machine ready at a hello without setup (an older runner) or with setup done", async () => {
    for (const setup of [null, "done"] as const) {
      await stopped();
      await start();
      await runner(setup);
      const m = await machine();
      expect([m.state, m.settingUp]).toEqual(["ready", undefined]);
    }
  });

  it("calls it ready after machineSetupTimeoutMs with warning machine_setup_slow, which presence.awake clears", async () => {
    await stopped();
    await start();
    const r = await runner("running");
    await pass(r.peer, DEFAULTS.machineSetupTimeoutMs - 5_000);
    expect(await machine()).toMatchObject({ state: "starting", settingUp: true });
    expect(await slowWarnings()).toEqual([]);
    await pass(r.peer, 6_000);
    const m = await machine();
    expect([m.state, m.settingUp]).toEqual(["ready", undefined]);
    expect((await slowWarnings()).length).toBe(1);
    // The same process reconnects, still setting up: its set-up time is over, so the machine stays ready.
    const again = await runner("running", r.instance);
    expect((await machine()).state).toBe("ready");
    expect((await slowWarnings()).length).toBe(1);

    expect((await again.peer.request({ type: "presence.awake" })).type).toBe("ack");
    expect(await slowWarnings()).toEqual([]);
    expect((await machine()).state).toBe("ready");
  });

  it("leaves a drain alone when the presence.awake comes after the owner's stop", async () => {
    await stopped();
    await start();
    const r = await runner("running");
    await pass(r.peer, DEFAULTS.machineSetupTimeoutMs + 1_000);
    expect((await machine()).state).toBe("ready");
    expect((await ok(call("POST", "/v1/machine/stop", { cookie: web.cookie }, {}), 202)).state).toBe("draining");
    expect((await r.peer.request({ type: "presence.awake" })).type).toBe("ack");
    expect((await machine()).state).toBe("draining");
    expect(await slowWarnings()).toEqual([]);
    await advance(1);
    await until(async () => (await machine()).state === "stopped", "the stop went on");
  });

  it("keeps the deadline of the first hello across a reconnect of the same process, and starts again for a new one", async () => {
    await stopped();
    await start();
    const first = await runner("running");
    await pass(first.peer, 60_000);
    const again = await runner("running", first.instance);
    expect(await machine()).toMatchObject({ state: "starting", settingUp: true });
    await pass(again.peer, DEFAULTS.machineSetupTimeoutMs - 60_000 + 1_000);
    expect((await machine()).state).toBe("ready");

    // A new runner process (the machine restarted by itself) sets up again: back to starting, with a new deadline.
    await drop(again.peer);
    const next = await runner("running");
    expect(await machine()).toMatchObject({ state: "starting", settingUp: true });
    expect(await slowWarnings()).toEqual([]);
    await pass(next.peer, DEFAULTS.machineSetupTimeoutMs - 5_000);
    expect((await machine()).state).toBe("starting");
    expect((await next.peer.request({ type: "presence.awake" })).type).toBe("ack");
    expect((await machine()).state).toBe("ready");
  });

  it("sets its alarm for the set-up deadline and reads no provider status while the runner sets up", async () => {
    await stopped();
    await start();
    const r = await runner("running");
    const since = clock.t;
    await until(async () => statusCalls() > 0, "the status read at the hello");
    const reads = statusCalls();
    // Past the start deadline, whose alarm was set before the hello; nothing but the set-up deadline is left to wake for.
    await pass(r.peer, DEFAULTS.machineStartTimeoutMs + 10_000);
    expect(await machine()).toMatchObject({ state: "starting", settingUp: true });
    expect(statusCalls()).toBe(reads);
    expect(await alarmAt()).toBe(since + DEFAULTS.machineSetupTimeoutMs);
  });
});

describe("a runner lost during its set-up (modes.md §8, D-134)", () => {
  it("is a failed start attempt: machine_start_timeout, the retry delays, then failed", async () => {
    await stopped();
    const before = starts();
    const session = await newSession();
    await until(async () => starts() === before + 1, "provider start");
    for (const delay of DEFAULTS.machineStartRetryDelaysMs) {
      const r = await runner("running");
      expect((await machine()).state).toBe("starting");
      await drop(r.peer);
      await advance(DEFAULTS.wsCloseGraceMs + 1);
      const m = await machine();
      expect([m.state, m.lastError?.code, m.retry === null, m.settingUp]).toEqual(["starting", "machine_start_timeout", false, undefined]);
      const n = starts();
      await advance(delay + 1);
      await until(async () => starts() === n + 1, "the next start attempt");
    }
    const last = await runner("running");
    await drop(last.peer);
    await advance(DEFAULTS.wsCloseGraceMs + 1);
    expect((await machine()).state).toBe("failed");
    expect(starts() - before).toBe(1 + DEFAULTS.machineStartRetryDelaysMs.length);
    expect((await request(session.requestId)).pausedReason).toBe("machine_start_failed");
    await ok(call("DELETE", `/v1/session-requests/${session.requestId}`, { cookie: web.cookie }));
  });

  it("stops the machine when no session wants it", async () => {
    const before = starts();
    await start();
    await until(async () => starts() === before + 1, "provider start");
    const r = await runner("running");
    expect((await machine()).state).toBe("starting");
    await drop(r.peer);
    await advance(DEFAULTS.wsCloseGraceMs + 1);
    const m = await machine();
    expect([m.state, m.retry, starts()]).toEqual(["stopped", null, before + 1]);
  });
});

describe("the owner's start right after the runner is lost (modes.md §8)", () => {
  it.each(["done", "running"] as const)("starts the machine again before any alarm has noticed the loss (setup %s)", async (setup) => {
    await stopped();
    const before = starts();
    await start();
    await until(async () => starts() === before + 1, "provider start");
    const r = await runner(setup);
    expect((await machine()).state).toBe(setup === "done" ? "ready" : "starting");
    await drop(r.peer);
    clock.t += DEFAULTS.wsCloseGraceMs + 1;
    await start();
    await until(async () => starts() === before + 2, "the provider starts it again");
    expect((await machine()).state).toBe("starting");
    await runner("done");
    expect((await machine()).state).toBe("ready");
  });
});

describe("own machine (modes.md §8, machine.md §6)", () => {
  it("is starting while its runner sets up, ready after presence.awake, and offline without the runner", async () => {
    await stopped();
    // The file's deployment has kind fly; for this test its machine lifecycle is an own machine's (no provider call).
    await inApp((app) => void Object.defineProperty(app.machine, "kind", { get: () => "own", configurable: true }));
    try {
      const calls = fake.calls.length;
      // An older page names no device: with the stored mode `cloud` its session waits for the machine (modes.md §1).
      await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "cloud" }));
      const session = await newSession({});
      expect((await request(session.requestId)).pausedReason).toBe("machine_offline");
      const r = await runner("running");
      expect(await machine()).toMatchObject({ provider: "own", state: "starting", settingUp: true, alwaysOn: true });
      await pass(r.peer, DEFAULTS.presenceCheckIntervalMs);
      expect((await request(session.requestId)).state).toBe("pending");
      expect(r.peer.messages.filter((m) => m.type === "session.create")).toEqual([]);

      expect((await r.peer.request({ type: "presence.awake" })).type).toBe("ack");
      const m = await machine();
      expect([m.state, m.settingUp]).toEqual(["ready", undefined]);
      await session.end(r.peer);
      await drop(r.peer);
      await advance(DEFAULTS.wsCloseGraceMs + 1);
      expect((await machine()).state).toBe("offline");
      expect(fake.calls.length).toBe(calls);
    } finally {
      await inApp((app) => void delete (app.machine as unknown as { kind?: string }).kind);
    }
  });

  it("counts as ready after machineSetupTimeoutMs, with the warning, and sets its alarm for that time", async () => {
    await stopped();
    await inApp((app) => void Object.defineProperty(app.machine, "kind", { get: () => "own", configurable: true }));
    try {
      const r = await runner("running");
      const since = clock.t;
      await pass(r.peer, 20_000);
      expect(await machine()).toMatchObject({ provider: "own", state: "starting", settingUp: true });
      expect(await alarmAt()).toBe(since + DEFAULTS.machineSetupTimeoutMs);
      await pass(r.peer, DEFAULTS.machineSetupTimeoutMs);
      const m = await machine();
      expect([m.state, m.settingUp]).toEqual(["ready", undefined]);
      expect((await slowWarnings()).length).toBe(1);
      expect((await r.peer.request({ type: "presence.awake" })).type).toBe("ack");
      expect(await slowWarnings()).toEqual([]);
      expect((await machine()).state).toBe("ready");
    } finally {
      await inApp((app) => void delete (app.machine as unknown as { kind?: string }).kind);
    }
  });
});
