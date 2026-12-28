// The free day (stream.md §12.5, D-528): what counts as a request, what a hibernation and a restart leave of the count,
// and what happens at the share of the day where forwarding stops. Fake clock; one deployment for the file.
import { evictDurableObject, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import { DEFAULTS, FREE_PLAN_DEFAULTS, TUNNEL_SUBPROTOCOL } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { ownDay } from "../src/control/db.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { HOUR_MS, nextUtcMidnight, setClock, utcDay } from "../src/lib/clock.ts";
import { bootstrap, call, device, fails, key, node, ok, portReport, received, sleep, tunnel, upgrade, viewer, webLogin, type Deployment, type Peer } from "./helpers/client.ts";

const LISTS = "forwards.changed";
const SHARE = (FREE_PLAN_DEFAULTS.doRequestsPerDay * DEFAULTS.forwardDaySharePercent) / 100;
/** Noon of a day that has not begun: no alarm set on this clock runs by itself during the test. */
const clock = { t: nextUtcMidnight(Date.now()) + 12 * HOUR_MS };
const fake = new FakeMachineProvider("fly", "free");
let dep: Deployment;
let cookie: string;
let laptopId: string;
let machineId: string;
let laptop: Peer;
let machine: Peer;
let page: Peer;
let k = 0;

const stub = () => env.CONTROL.getByName("control");
const inside = <T>(fn: (app: App, state: DurableObjectState) => T | Promise<T>): Promise<T> =>
  runInDurableObject(stub(), (control: Control, state) => fn((control as unknown as { app: App }).app, state));
/** The day's requests as forwarding sees them, and the tunnels' part of them, which alone survives a hibernation exactly. */
const used = () => inside((app) => app.day.used(clock.t));
const forwarded = () => inside((app) => app.day.forwarded(clock.t));
const row = () => inside((app) => app.db.getMeta<{ day: string; used: number; at: number; paused: boolean }>("tunnel_messages"));
const health = () => ok(call("GET", "/v1/health"));
const ask = () => upgrade(`/v1/ws/tunnel?peer=${machineId}`, { token: dep.laptop.token }, TUNNEL_SUBPROTOCOL);

// wrangler.json has the Paid plan. Here every instance of the object counts for the Free one, also those that a wake makes.
// `woken`: the day's quota makes up for what a hibernation forgot at a random moment (own-meter.test.ts), which no exact
// number can stand beside.
const { init } = App.prototype;
App.prototype.init = function (this: App) {
  Object.assign(this.quota, { limit: ownDay(FREE_PLAN_DEFAULTS.doRowsWrittenPerDay) });
  Object.defineProperty(this.quota, "woken", { get: () => null, set: () => {} });
  Object.assign(this.day, { limit: SHARE });
  return init.call(this);
};

async function connectAll(): Promise<void> {
  laptop = (await device(dep.laptop.token, "laptop", { capabilities: ["forwards"] })).peer;
  machine = (await device(dep.machine.token, "machine", { capabilities: ["ports"] })).peer;
  machine.send(portReport([node(3000)]));
  page = (await viewer(cookie, ["status"])).peer;
}

async function joined(): Promise<[Peer, Peer]> {
  const ends: [Peer, Peer] = [await tunnel(dep.laptop.token, machineId), await tunnel(dep.machine.token, laptopId)];
  for (const end of ends) await end.next("tunnel.ready");
  return ends;
}

/** Sends `n` small messages and waits until the other side has them all. */
async function pass(from: Peer, to: Peer, n: number): Promise<void> {
  for (let i = 0; i < n; i++) from.ws.send(new Uint8Array(1));
  for (let i = 0; i < n; i++) await to.wait((m) => m instanceof ArrayBuffer, "a binary message");
}

async function noTunnels(): Promise<void> {
  for (let i = 0; (await inside((_app, s) => s.getWebSockets("kind:tunnel").length)) > 0; i++) {
    if (i > 1000) throw new Error("the router still has a tunnel's socket");
    await sleep(5);
  }
}

/** The first request dayCountSaveMs after the last save: the row has every message of the tunnels, and none is left to lose. */
async function saved(): Promise<number> {
  clock.t += DEFAULTS.dayCountSaveMs;
  await health();
  const n = await forwarded();
  expect((await row())?.used ?? 0).toBe(n);
  return n;
}

/** The day has this many requests, all of tunnels; the object forgets what it had in memory. */
async function setUsed(n: number): Promise<void> {
  await saved();
  await inside((app) => {
    app.db.setMeta("tunnel_messages", { day: utcDay(clock.t), used: n, at: clock.t, paused: false });
    app.db.deleteMeta("rows_written");
  });
  await evictDurableObject(stub());
  expect(await used()).toBe(n);
}

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  cookie = (await webLogin(dep.admin.token)).cookie;
  laptopId = dep.laptop.device.deviceId;
  machineId = dep.machine.device.deviceId;
  await connectAll();
  await ok(call("POST", "/v1/forwards", { token: dep.laptop.token }, { port: 3000 }), 201);
});

beforeEach(() => {
  clock.t += 1;
});

afterAll(() => {
  App.prototype.init = init;
  setClock(null);
  setProviderFactory(null);
});

describe("the count of the day", () => {
  it("counts each call of the Worker, upgrade, socket message and alarm as one, refused ones too", async () => {
    const costs = async (n: number, what: () => Promise<unknown>) => {
      const before = await used();
      await what();
      expect((await used()) - before).toBe(n);
    };
    await costs(1, health);
    await costs(1, () => fails(call("GET", "/v1/nothing"), 404, "not_found"));
    await costs(1, () => stub().getSettings());
    await costs(1, () => laptop.request({ type: "test.probe" }));
    await costs(2, async () => (page = (await viewer(cookie, ["status"])).peer)); // the upgrade and the hello
    await costs(1, () => fails(upgrade("/v1/ws/device", {}), 401, "unauthorized"));
    await costs(1, async () => expect(await runDurableObjectAlarm(stub())).toBe(true));
    await costs(2, joined);
    const [l, m] = await joined();
    await costs(7, async () => {
      await pass(l, m, 4);
      await pass(m, l, 3);
    });
  });

  it("keeps a tunnel's messages through a hibernation, and counts them once when the tunnel ends", async () => {
    const [l, m] = await joined();
    await pass(l, m, 1);
    const before = await saved();
    await pass(l, m, 70);
    await pass(m, l, 60);
    expect(await row()).toMatchObject({ used: before });
    for (let i = 0; i < 2; i++) {
      await evictDurableObject(stub());
      expect(await forwarded()).toBe(before + 130);
    }
    l.close(); // wakes the object, which by then does not list this socket any more
    await m.waitClosed();
    await noTunnels();
    expect(await forwarded()).toBe(before + 130);
    expect(await row()).toMatchObject({ used: before + 130 }); // at once: no attachment has them any more
    await evictDurableObject(stub());
    expect(await forwarded()).toBe(before + 130);
  });

  it("counts them once also when the runtime still lists the socket whose end it reports, as wrangler dev does", async () => {
    const [l, m] = await joined();
    const before = await saved();
    await pass(l, m, 70);
    await inside((app, s) => app.wsClose(s.getWebSockets(`tdev:${laptopId}`)[0]!, 1000));
    expect(await forwarded()).toBe(before + 70);
    for (const end of [l, m]) await end.waitClosed();
    await noTunnels();
    expect(await forwarded()).toBe(before + 70);
  });

  it("counts what still arrives from a side that was closed", async () => {
    const [l, m] = await joined();
    const before = await saved();
    l.ws.send("no text here");
    l.ws.send(new Uint8Array(1));
    l.ws.send(new Uint8Array(1));
    expect((await l.waitClosed()).code).toBe(4000);
    await m.waitClosed();
    await noTunnels();
    expect(await forwarded()).toBe(before + 3);
  });

  it("writes the row with the first message dayCountSaveMs after the last save, and none when no message came", async () => {
    const [l, m] = await joined();
    await pass(l, m, 1);
    const before = await saved();
    const written = { day: utcDay(clock.t), used: before, at: clock.t, paused: false };
    expect(await row()).toEqual(written);
    clock.t += DEFAULTS.dayCountSaveMs - 1;
    await pass(l, m, 1);
    await health();
    expect(await row()).toEqual(written);
    clock.t += 1;
    await pass(l, m, 1);
    const next = { ...written, used: before + 2, at: clock.t };
    expect(await row()).toEqual(next);
    clock.t += DEFAULTS.dayCountSaveMs;
    await health();
    expect(await row()).toEqual(next);
  });

  it("goes on where it is on a day without a free row, and holds up nothing", async () => {
    const [l, m] = await joined();
    await pass(l, m, 1);
    const before = await saved();
    const { setMeta } = await inside((app) => {
      const own = app.db.setMeta;
      app.db.setMeta = function (key, value) {
        if (key === "tunnel_messages") throw new FilesError("platform_quota_exceeded", "no row is left for today");
        return own.call(this, key, value);
      };
      return { setMeta: own };
    });
    clock.t += DEFAULTS.dayCountSaveMs;
    await pass(l, m, 5);
    await health();
    expect(await forwarded()).toBe(before + 5);
    expect(await row()).toMatchObject({ used: before });
    expect([l.closed, m.closed, laptop.closed]).toEqual([null, null, null]);
    await inside((app) => void (app.db.setMeta = setMeta));
    expect(await saved()).toBe(before + 5);
  });

  it("loses in a restart of the router only what came after the last save, for a tunnel too", async () => {
    const [l, m] = await joined();
    await pass(l, m, 1);
    const before = await saved();
    await pass(l, m, 40);
    clock.t += DEFAULTS.dayCountSaveMs;
    await pass(m, l, 1);
    expect(await row()).toMatchObject({ used: before + 41 });
    await pass(l, m, 10);
    await evictDurableObject(stub(), { webSockets: "close" });
    expect(await forwarded()).toBe(before + 41);
    await connectAll();
  });
});

describe("at the share of the day that forwarding may use", () => {
  const midnight = nextUtcMidnight(clock.t);

  it("closes the tunnels and tells the devices and the page until when; sync and the routes go on", async () => {
    const ends = await joined();
    await setUsed(SHARE - 10);
    await pass(ends[0], ends[1], 9);
    expect(await used()).toBe(SHARE - 1);
    expect(ends.map((end) => end.closed)).toEqual([null, null]);
    await pass(ends[1], ends[0], 1);
    for (const end of ends) expect(await end.waitClosed()).toEqual({ code: 4429, reason: "rate_limited" });
    for (const peer of [laptop, machine]) {
      expect(await peer.wait((m) => m.type === LISTS && m.pausedUntil !== null)).toMatchObject({ pausedUntil: midnight, forwards: [{ port: 3000 }] });
    }
    expect((await page.wait((m) => m.type === "status.changed" && m.status.ports.pausedUntil !== null)).status.ports.pausedUntil).toBe(midnight);

    const refused = await ask();
    expect(refused.headers.get("Retry-After")).toBe(String(Math.ceil((midnight - clock.t) / 1000)));
    expect((await fails(refused, 503, "platform_quota_exceeded")).details).toEqual({ quota: "doRequestsPerDay", resetAt: midnight, retryAfterMs: midnight - clock.t });

    const change = { op: "mkdir", path: "still-syncs", base: { absent: true }, mtimeMs: clock.t };
    await ok(call("POST", `/v1/ns/${dep.space.spaceId}/commit`, { token: dep.laptop.token }, { idempotencyKey: key(++k), changes: [change] }));
    const forward = await ok(call("POST", "/v1/forwards", { token: dep.laptop.token }, { port: 8000 }), 201);
    await ok(call("DELETE", `/v1/forwards/${forward.forwardId}`, { cookie }), 204);
    expect((await ok(call("GET", "/v1/ports", { cookie }))).pausedUntil).toBe(midnight);
  });

  it("stays paused through a hibernation and a restart, and says so after a welcome", async () => {
    await evictDurableObject(stub());
    await fails(ask(), 503, "platform_quota_exceeded");
    await evictDurableObject(stub(), { webSockets: "close" });
    await fails(ask(), 409, "invalid_state"); // its own connection comes first
    await connectAll();
    for (const peer of [laptop, machine]) expect((await received(peer, LISTS))[0].pausedUntil).toBe(midnight);
    await fails(ask(), 503, "platform_quota_exceeded");
  });

  it("goes on with the next UTC day", async () => {
    clock.t = midnight - 1;
    await fails(ask(), 503, "platform_quota_exceeded");
    clock.t = midnight;
    const [l, m] = await joined();
    await pass(l, m, 3);
    for (const peer of [laptop, machine]) expect((await received(peer, LISTS)).at(-1).pausedUntil).toBeNull();
    expect(await used()).toBeLessThan(20);
  });

  it("is reached by any request, not only by forwarded ones, and closes the tunnels whatever else fails", async () => {
    const ends = await joined();
    await setUsed(SHARE - 1);
    const failing = () => {
      throw new FilesError("platform_quota_exceeded", "no row is left for today");
    };
    await inside((app) => {
      Object.assign(app.sessions, { flush: failing });
    });
    await health();
    for (const end of ends) expect((await end.waitClosed()).code).toBe(4429);
  });
});
