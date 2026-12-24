// Verification edge cases of modes.md §8, §9, §11 and files-api.md §13 (B1-verify) with FakeMachineProvider under a fake
// clock: an owner stop drains the runner before provider.stop(), a stopped machine is resized through the provider, a
// pick of the laptop revokes a machine lease with reason bring_back, and machine run time over machineDailyRunMaxS
// pauses sessions with budget_exceeded until the next UTC day.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import type { Env } from "../src/env.ts";
import { DAY_MS, setClock, utcDay } from "../src/lib/clock.ts";
import { BOOTSTRAP_TOKEN, bootstrap, call, device, fails, key, ok, runOn, sleep, webLogin, type Deployment, type Json, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() + 3_600_000 };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let web: Web;
let k = 40_000;
const nextKey = () => key(++k);
const machine = () => ok(call("GET", "/v1/machine", { cookie: web.cookie }));

async function until(cond: () => Promise<boolean>, what: string): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (await cond()) return;
    await sleep(5);
  }
  throw new Error(`timed out: ${what}`);
}

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
});

afterAll(() => {
  setClock(null);
  setProviderFactory(null);
});

describe("owner stop and resize (modes.md §8, files-api.md §13)", () => {
  it("drains the runner, then stops the machine through the provider", async () => {
    expect((await ok(call("POST", "/v1/machine/start", { cookie: web.cookie }, {}), 202)).state).toBe("starting");
    await until(async () => fake.calls.includes("start"), "provider start");
    const runner = await device(dep.machine.token, "machine");
    expect((await machine()).state).toBe("ready");
    const stopping = await ok(call("POST", "/v1/machine/stop", { cookie: web.cookie }, {}), 202);
    expect(stopping.state).toBe("draining");
    expect(await runner.peer.next("device.drain")).toMatchObject({ reason: "stop", deadlineMs: DEFAULTS.revokeDeadlineMs });
    expect(fake.calls).not.toContain("stop");
    // No machine leases: the next alarm ends the drain and calls provider.stop().
    clock.t += 1;
    expect(await runDurableObjectAlarm(env.CONTROL.getByName("control"))).toBe(true);
    await until(async () => (await machine()).state === "stopped", "machine stopped");
    expect(fake.calls).toContain("stop");
    runner.peer.close();
  });

  it("resizes a stopped machine through the provider and refuses unknown sizes", async () => {
    const sizes = await ok(call("GET", "/v1/machine/sizes", { cookie: web.cookie }));
    expect((sizes.sizes as Json[]).map((s) => s.id)).toEqual(["small", "medium", "large"]);
    expect((await fails(call("POST", "/v1/machine/resize", { cookie: web.cookie }, { size: "huge" }), 422, "invalid_request")).details).toEqual({ field: "size", reason: "unknown" });
    await ok(call("POST", "/v1/machine/resize", { cookie: web.cookie }, { size: "medium" }), 202);
    expect(fake.calls).toContain("resize");
    expect(fake.size).toBe("medium");
    expect((await ok(call("GET", "/v1/settings", { cookie: web.cookie }))).machineSize).toBe("medium");
    expect((await ok(call("GET", "/v1/machine/sizes", { cookie: web.cookie }))).current).toBe("medium");
  });
});

describe("a pick of the laptop (modes.md §4.1)", () => {
  it("revokes a machine-held lease now with reason bring_back; the session then waits for the laptop when it left meanwhile", async () => {
    const created = await ok(
      call("POST", "/v1/sessions", { cookie: web.cookie }, { idempotencyKey: nextKey(), agent: "claude", spaceId: dep.space.spaceId, cwd: "", deviceId: dep.machine.device.deviceId, prompt: [{ type: "text", text: "go" }] }),
      202,
    );
    await until(async () => (await machine()).state === "starting", "machine starting");
    const runner = await device(dep.machine.token, "machine");
    const create = await runner.peer.next("session.create");
    expect(create.requestId).toBe(created.requestId);
    runner.peer.send({ type: "ack", replyTo: create.id });
    const sid = "b2b2b2b2-0000-4000-8000-000000000001";
    const session = { sessionId: sid, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null, requestId: created.requestId };
    expect((await runner.peer.request({ type: "session.register", session })).type).toBe("ack");
    await runner.peer.request({ type: "session.state", sessionId: sid, epoch: create.lease.epoch, state: "idle" });

    const laptop = await device(dep.laptop.token, "laptop");
    await ok(runOn(web, sid, dep.laptop.device.deviceId, "now"), 202);
    const revoke = await runner.peer.next("lease.revoke");
    expect(revoke).toMatchObject({ sessionId: sid, epoch: create.lease.epoch, reason: "bring_back", when: "now", deadlineMs: DEFAULTS.revokeDeadlineMs });
    expect((await laptop.peer.request({ type: "presence.sleeping", reason: "user" })).type).toBe("ack");
    const released = await runner.peer.request({
      type: "lease.release",
      sessionId: sid,
      epoch: create.lease.epoch,
      continuation: { needed: false, reason: "bring_back", turnState: "idle" },
      resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null },
    });
    expect(released.type).toBe("ack");
    const view = await ok(call("GET", `/v1/sessions/${sid}`, { cookie: web.cookie }));
    expect(view.lease).toBeNull();
    // The laptop is away, and nothing else may run it.
    await ok(call("POST", `/v1/sessions/${sid}/prompt`, { cookie: web.cookie }, { idempotencyKey: nextKey(), content: [{ type: "text", text: "next" }] }), 202);
    const paused = await ok(call("GET", `/v1/sessions/${sid}`, { cookie: web.cookie }));
    expect([paused.state, paused.pausedReason]).toEqual(["paused", "laptop_away"]);
    laptop.peer.close();
    runner.peer.close();
  });
});

describe("own machine (modes.md §8)", () => {
  it("is offline without its runner and answers start/stop with 409 machine_always_on", async () => {
    // Its own Durable Object with LUNAFOLD_MACHINE_PROVIDER=own (the test env says fly), driven through App.api.
    await runInDurableObject(env.CONTROL.getByName("own-machine"), async (_instance: Control, state: DurableObjectState) => {
      const app = new App(state, { ...(env as Env), LUNAFOLD_MACHINE_PROVIDER: "own" } as Env);
      await app.init();
      const auth = (authorization: string | null, method = "POST") => ({ method, authorization, cookie: null, origin: null, csrf: null, ip: "192.0.2.10", userAgent: null });
      const laptop = { name: "Own MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" };
      const boot = await app.api({ method: "POST", path: "/v1/bootstrap", query: {}, auth: auth(`Bearer ${BOOTSTRAP_TOKEN}`), body: { laptop, space: { name: "Files" }, machine: { provider: "own", name: "box" } } });
      expect(boot.status).toBe(201);
      const b = boot.body as Json;
      const enrolled = await app.api({ method: "POST", path: "/v1/enroll", query: {}, auth: auth(null), body: { code: b.machine.enrollmentCode, appVersion: "0.1.0", os: "linux", arch: "amd64" } });
      expect(enrolled.status).toBe(201);
      const admin = `Bearer ${b.admin.token}`;
      const view = await app.api({ method: "GET", path: "/v1/machine", query: {}, auth: auth(admin, "GET") });
      expect(view.body).toMatchObject({ provider: "own", state: "offline", alwaysOn: true, deviceId: (enrolled.body as Json).device.deviceId });
      for (const path of ["/v1/machine/start", "/v1/machine/stop"]) {
        const r = await app.api({ method: "POST", path, query: {}, auth: auth(admin), body: {} });
        expect([r.status, (r.body as Json).error.code]).toEqual([409, "machine_always_on"]);
      }
    });
  });
});

describe("machine time budget (modes.md §11)", () => {
  it("pauses sessions that need the machine once today's run time reaches machineDailyRunMaxS, until the next UTC day", async () => {
    // Start of a UTC day, so the run time below stays inside one day.
    clock.t = Math.ceil(clock.t / DAY_MS) * DAY_MS + 60_000;
    await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "cloud" }));
    const before = await machine();
    if (before.state !== "ready") {
      if (before.state === "stopped" || before.state === "failed") await ok(call("POST", "/v1/machine/start", { cookie: web.cookie }, {}), 202);
    }
    const runner = await device(dep.machine.token, "machine");
    await until(async () => (await machine()).state === "ready", "machine ready");
    const limit = (await ok(call("GET", "/v1/settings", { cookie: web.cookie }))).machineDailyRunMaxS as number;
    expect(limit).toBe(DEFAULTS.machineDailyRunMaxS);
    clock.t += limit * 1000;
    const m = await machine();
    expect(m.usageToday.day).toBe(utcDay(clock.t));
    expect(m.usageToday.runS).toBeGreaterThanOrEqual(limit);
    const body = { agent: "claude", spaceId: dep.space.spaceId, cwd: "", prompt: [{ type: "text", text: "over budget" }] };
    const created = await ok(call("POST", "/v1/sessions", { cookie: web.cookie }, { ...body, idempotencyKey: nextKey() }), 202);
    expect([created.state, created.pausedReason]).toEqual(["pending", "budget_exceeded"]);
    // A pick of the machine is refused meanwhile, and starts nothing (modes.md §4.1).
    const { deviceId } = dep.machine.device;
    expect((await fails(call("POST", "/v1/sessions", { cookie: web.cookie }, { ...body, idempotencyKey: nextKey(), deviceId }), 409, "machine_unavailable")).details).toEqual({ deviceId, reason: "budget_exceeded" });
    // The next UTC day starts a new budget.
    clock.t = Math.ceil(clock.t / DAY_MS) * DAY_MS + 1000;
    const next = await ok(call("GET", `/v1/session-requests/${created.requestId}`, { cookie: web.cookie }));
    expect(next.pausedReason).toBeNull();
    expect((await machine()).usageToday.runS).toBeLessThan(limit);
    runner.peer.close();
  });
});
