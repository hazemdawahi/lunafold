// modes.md §11, machine.md §1.1 and config.md §8–§9 under a fake clock with FakeMachineProvider: API spend on the
// machine pauses work with budget_exceeded until the next UTC day, a machine reporting another image than the
// recorded reference raises a security_event, and the Free plan refuses writes once its daily row quota is spent.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import { DEFAULTS, FREE_PLAN_DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import type { Env } from "../src/env.ts";
import { DAY_MS, setClock, utcDay } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { BOOTSTRAP_TOKEN, bootstrap, call, device, key, ok, sleep, webLogin, type Deployment, type Json, type Web } from "./helpers/client.ts";

const API_KEY_AGENT = { agent: "claude", kind: "api_key", method: "ANTHROPIC_API_KEY", ok: true, cliVersion: "2.1.0", adapterVersion: "0.1.0", credentialSetAt: null, loginExpiresAt: null };
const clock = { t: Date.now() };
const fake = new FakeMachineProvider("fly", "paid");
fake.image = env.LUNAFOLD_MACHINE_IMAGE ?? null;
let dep: Deployment;
let web: Web;
let k = 7000;
const nextKey = () => key(++k);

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

const imageWarning = (status: Json) => (status.warnings as Json[]).find((w) => w.code === "security_event" && w.details?.event === "machine_image_mismatch");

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

describe("machine budgets (modes.md §11)", () => {
  it("pauses machine work once today's API spend reaches apiSpendDailyMaxUsd, until the next UTC day", async () => {
    const created = await ok(
      call("POST", "/v1/sessions", { cookie: web.cookie }, { idempotencyKey: nextKey(), agent: "claude", spaceId: dep.space.spaceId, cwd: "", deviceId: dep.machine.device.deviceId, prompt: [{ type: "text", text: "spend" }] }),
      202,
    );
    await until(async () => fake.calls.includes("start"), "machine start");
    const { peer } = await device(dep.machine.token, "machine", { agents: [API_KEY_AGENT] });
    const create = await peer.next("session.create");
    peer.send({ type: "ack", replyTo: create.id });
    const sid = "0b1c2d3e-4f50-4617-8293-a4b5c6d7e8f9";
    const epoch = create.lease.epoch;
    const session = { sessionId: sid, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null, requestId: created.requestId };
    expect((await peer.request({ type: "session.register", session })).type).toBe("ack");
    // The image the provider reports matches the recorded reference: no warning.
    expect(imageWarning(await ok(call("GET", "/v1/status", { cookie: web.cookie })))).toBeUndefined();

    const spend = DEFAULTS.apiSpendDailyMaxUsd + 5;
    const usage = { update: { sessionUpdate: "usage_update", used: 1000, size: 200000, cost: { amount: spend, currency: "USD" } } };
    expect((await peer.request({ type: "session.events", sessionId: sid, epoch, events: [await event("usage:1", "acp.update", usage)] })).type).toBe("ack");
    const revoke = await peer.next("lease.revoke");
    expect(revoke.sessionId).toBe(sid);
    expect(revoke.reason).toBe("stop");
    const machine = await ok(call("GET", "/v1/machine", { cookie: web.cookie }));
    expect(machine.usageToday.apiCostUsd).toBe(spend);
    const s = await ok(call("GET", `/v1/sessions/${sid}`, { cookie: web.cookie }));
    const view = s.session ?? s;
    expect([view.state, view.pausedReason]).toEqual(["paused", "budget_exceeded"]);

    // Usage counts per UTC day (MachineUsage.day).
    clock.t = Math.ceil((clock.t + 1) / DAY_MS) * DAY_MS + 1000;
    const next = await ok(call("GET", "/v1/machine", { cookie: web.cookie }));
    expect(next.usageToday.day).toBe(utcDay(clock.t));
    expect(next.usageToday.apiCostUsd).toBe(0);
    peer.close();
  });

  it("raises a security_event when the machine runs another image than the recorded reference (machine.md §1.1)", async () => {
    fake.image = "registry.fly.io/lunafold:tampered";
    const { peer } = await device(dep.machine.token, "machine", { agents: [API_KEY_AGENT] });
    let warning: Json;
    await until(async () => {
      warning = imageWarning(await ok(call("GET", "/v1/status", { cookie: web.cookie })));
      return warning !== undefined;
    }, "image warning");
    expect(warning.details).toMatchObject({ expected: env.LUNAFOLD_MACHINE_IMAGE, actual: "registry.fly.io/lunafold:tampered" });
    peer.close();
  });
});

describe("Free plan caps (config.md §8–§9)", () => {
  const auth = { method: "POST", authorization: `Bearer ${BOOTSTRAP_TOKEN}`, cookie: null, origin: null, csrf: null, ip: "192.0.2.10", userAgent: null };
  const laptop = { name: "Free MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" };

  /** A router App on the Free plan over its own Durable Object storage, with `used` rows already written today. */
  async function freeApp<T>(name: string, used: number, fn: (app: App) => Promise<T>): Promise<T> {
    return runInDurableObject(env.CONTROL.getByName(name), async (_instance: Control, state: DurableObjectState) => {
      const app = new App(state, { ...(env as Env), LUNAFOLD_PLAN: "free" } as Env);
      await app.init();
      app.db.setMeta("rows_written", { day: utcDay(clock.t), used });
      return fn(app);
    });
  }

  it("warns at 80 % of doRowsWrittenPerDay", async () => {
    const limit = FREE_PLAN_DEFAULTS.doRowsWrittenPerDay;
    await freeApp("free-plan-warn", Math.ceil(limit * 0.8), async (app) => {
      const w = app.status(clock.t).warnings.find((x) => x.code === "free_plan_quota");
      expect(w?.details).toEqual({ percent: 80, quota: "doRowsWrittenPerDay" });
    });
  });

  it("tells an open page once that the quota is almost used, and once that a new day began, also while nothing else is new", async () => {
    await freeApp("free-plan-told", 0, async (app) => {
      const told = vi.spyOn(app, "statusChanged");
      /** How often the pages hear at the next two looks. */
      const looks = (at: number): number => {
        told.mockClear();
        app.lookAround(at);
        app.lookAround(at);
        return told.mock.calls.length;
      };
      looks(clock.t);
      expect(looks(clock.t)).toBe(0);
      app.quota.record(clock.t, FREE_PLAN_DEFAULTS.doRequestsPerDay * 0.8);
      expect(looks(clock.t)).toBe(1);
      expect(looks(clock.t + DAY_MS)).toBe(1);
    });
  });

  it("refuses writes with platform_quota_exceeded until the next UTC day and keeps serving reads", async () => {
    await freeApp("free-plan-spent", FREE_PLAN_DEFAULTS.doRowsWrittenPerDay, async (app) => {
      const refused = await app.api({ method: "POST", path: "/v1/bootstrap", query: {}, auth, body: { laptop, space: { name: "Files" }, machine: { provider: "none" } } });
      expect(refused.status).toBe(503);
      const error = (refused.body as Json).error;
      expect(error.code).toBe("platform_quota_exceeded");
      const midnight = Math.ceil((clock.t + 1) / DAY_MS) * DAY_MS;
      expect(error.details).toEqual({ quota: "doRowsWrittenPerDay", resetAt: midnight, retryAfterMs: midnight - clock.t });
      expect(refused.headers).toContainEqual(["Retry-After", String(Math.ceil((midnight - clock.t) / 1000))]);
      const health = await app.api({ method: "GET", path: "/v1/health", query: {}, auth: { ...auth, method: "GET", authorization: null } });
      expect(health.status).toBe(200);
    });
  });
});
