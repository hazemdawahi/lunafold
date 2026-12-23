// modes.md §5.4, §5.5, §8 and stream.md §8.5/§10 under a fake clock: grant-ack timeout, lease expiry with the
// continuation, machine start retries and the start timeout with FakeMachineProvider, the socket rate limit and event
// retention. Alarms run through runDurableObjectAlarm; the router's clock is the test's.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider, ProviderError } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, key, ok, sleep, webLogin, type Deployment, type Json, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let web: Web;
let k = 5000;
const nextKey = () => key(++k);
const stub = () => env.CONTROL.getByName("control");

async function advance(ms: number): Promise<void> {
  clock.t += ms;
  fake.now = () => clock.t;
  await runDurableObjectAlarm(stub());
}

async function until(cond: () => Promise<boolean>, what: string): Promise<void> {
  for (let i = 0; i < 100; i++) {
    if (await cond()) return;
    await sleep(10);
  }
  throw new Error(`timed out: ${what}`);
}

async function event(eventKey: string, type: string, data: Json): Promise<Json> {
  return { eventKey, type, ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data };
}

beforeAll(async () => {
  setClock(() => clock.t);
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
});

afterAll(() => {
  setClock(null);
  setProviderFactory(null);
});

describe("lease expiry (modes.md §5.5)", () => {
  it("ends a running turn with lease_lost, records the continuation and tells the device", async () => {
    const sid = "11111111-2222-4333-8444-555555555555";
    const { peer } = await device(dep.laptop.token, "laptop");
    await peer.request({
      type: "session.register",
      session: { sessionId: sid, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "tui", stateSync: "metadata", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null },
    });
    const lease = (await peer.request({ type: "lease.request", sessionId: sid, kind: "tui", reason: "tui_started" })).result.lease;
    await peer.request({ type: "session.events", sessionId: sid, epoch: lease.epoch, events: [await event("turn:x1", "turn.started", { turnId: "x1", promptId: null, source: "terminal", prompt: null })] });
    await peer.request({ type: "session.state", sessionId: sid, epoch: lease.epoch, state: "running" });

    await advance(DEFAULTS.leaseTtlMs / 2);
    const renewed = await peer.request({ type: "lease.renew", leases: [{ sessionId: sid, epoch: lease.epoch }] });
    expect(renewed.type).toBe("ack");

    await advance(DEFAULTS.leaseTtlMs + 1);
    const lost = await peer.next("lease.lost");
    expect(lost).toMatchObject({ sessionId: sid, epoch: lease.epoch, reason: "expired" });
    const page = await ok(call("GET", `/v1/sessions/${sid}/events?afterSeq=0`, { token: dep.laptop.token }));
    const ended = page.events.find((e: Json) => e.type === "turn.ended");
    expect(ended.data).toMatchObject({ turnId: "x1", stopReason: "lease_lost" });
    const late = await peer.request({ type: "session.state", sessionId: sid, epoch: lease.epoch, state: "idle" });
    expect(late.code).toBe("stale_epoch");
    peer.close();
  });
});

describe("grant acknowledgement timeout (modes.md §5.4)", () => {
  it("withdraws an unacked grant, re-grants with epoch + 1 and answers the late ack with stale_epoch", async () => {
    await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "cloud" }));
    const created = await ok(
      call("POST", "/v1/sessions", { cookie: web.cookie }, { idempotencyKey: nextKey(), agent: "claude", spaceId: dep.space.spaceId, cwd: "", prompt: [{ type: "text", text: "go" }] }),
      202,
    );
    for (let i = 0; i < 50 && !fake.calls.includes("start"); i++) await sleep(10);
    const { peer } = await device(dep.machine.token, "machine");
    const first = await peer.next("session.create");
    expect(first.requestId).toBe(created.requestId);
    await advance(DEFAULTS.leaseGrantAckTimeoutMs + 1);
    const second = await peer.next("session.create");
    expect(second.lease.epoch).toBe(first.lease.epoch + 1);
    peer.send({ type: "ack", replyTo: first.id });
    const late = await peer.next("error");
    expect(late.code).toBe("stale_epoch");
    peer.send({ type: "ack", replyTo: second.id });
    peer.close();
    await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "auto" }));
  });
});

describe("machine start retries and timeout (modes.md §8, machine.md §2)", () => {
  it("retries a failed start on machineStartRetryDelaysMs, then reports failed until the owner retries", async () => {
    // Laptop mode: nothing wants the machine, so the idle runner from the previous test stops for good.
    await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "laptop" }));
    await advance(DEFAULTS.offlineAfterMs + 1);
    const machine = () => ok(call("GET", "/v1/machine", { cookie: web.cookie }));
    await until(async () => (await machine()).state === "stopped", "machine stopped");
    const starts = () => fake.calls.filter((c) => c === "start").length;
    const before = starts();
    const down = () => new ProviderError("provider_unavailable", "the provider is down", { retryAfterMs: 1000 });
    fake.failNext("start", down());
    await ok(call("POST", "/v1/machine/start", { cookie: web.cookie }, {}), 202);
    await until(async () => (await machine()).lastError?.code === "provider_unavailable", "first failure recorded");
    for (const delay of DEFAULTS.machineStartRetryDelaysMs) {
      fake.failNext("start", down());
      const n = starts();
      await advance(delay + 1);
      await until(async () => starts() > n, "retry attempt");
    }
    await until(async () => (await machine()).state === "failed", "failed after the retries");
    expect(starts() - before).toBe(1 + DEFAULTS.machineStartRetryDelaysMs.length);

    await ok(call("POST", "/v1/machine/start", { cookie: web.cookie }, {}), 202);
    await until(async () => fake.state === "started", "provider started");
    expect((await machine()).state).toBe("starting");
    await advance(DEFAULTS.machineStartTimeoutMs + 1);
    await until(async () => (await machine()).lastError?.code === "machine_start_timeout", "start timeout");
    await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "auto" }));
  });
});

describe("socket rate limit (stream.md §10)", () => {
  it("answers rate_limited, then closes 4429 on the second burst", async () => {
    const { peer } = await device(dep.laptop.token, "laptop");
    for (let i = 0; i < 1100; i++) peer.ws.send(JSON.stringify({ v: 1, type: "x.noop", ts: clock.t }));
    const err = await peer.wait((m) => m.type === "error" && m.code === "rate_limited", "rate_limited");
    expect(err.retryAfterMs).toBeGreaterThan(0);
    expect((await peer.waitClosed()).code).toBe(4429);
  });
});

describe("event retention (stream.md §8.6)", () => {
  it("drops a session's events after sessionEventRetentionDays without activity", async () => {
    const sid = "11111111-2222-4333-8444-555555555555";
    const before = await ok(call("GET", `/v1/sessions/${sid}/events?afterSeq=0`, { token: dep.laptop.token }));
    expect(before.events.length).toBeGreaterThan(0);
    const lastSeq = before.events.at(-1).seq as number;
    await advance(DEFAULTS.sessionEventRetentionDays * 86_400_000 + 1);
    // files-api.md §10.4: reads below the new oldest seq answer 410 events_purged {oldestSeq}.
    const e = await fails(call("GET", `/v1/sessions/${sid}/events?afterSeq=0`, { token: dep.laptop.token }), 410, "events_purged");
    expect(e.details).toEqual({ oldestSeq: lastSeq + 1 });
    const newest = await ok(call("GET", `/v1/sessions/${sid}/events`, { token: dep.laptop.token }));
    expect(newest.events).toEqual([]);
    // Once: with a lease an alarm comes every 10 seconds, and Cloudflare's Free plan ends at 100,000 rows written a day.
    const updatedAt = () => runInDurableObject(stub(), (c) => (c as unknown as { app: App }).app.sessions.get(sid)!.updatedAt);
    const then = await updatedAt();
    await advance(10_000);
    expect(await updatedAt()).toBe(then);
  });
});
