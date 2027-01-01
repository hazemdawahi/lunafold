// How far each device is behind (files-api.md §12, D-682), and what its reports cost (stream.md §7.6, D-683). Real sockets
// and commits under a fake clock; every test has a deployment of its own.
import { evictDurableObject, reset, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeEach, describe, expect, it } from "vitest";
import example from "../../contracts/examples/stream/DeviceStatusMsg.sync-details.json";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, key, ok, received, registers, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";
import { expectFits } from "./helpers/schema.ts";

const clock = { t: 0 };
const HOUR = 3_600_000;
const REPORT_EVERY = 60_000; // what a computer waits between two reports without news
let dep: Deployment;
let web: Web;
let server: Json;
let ns = "";
let laptop = "";
let k = 40_000;

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000;
  setClock(() => clock.t);
  dep = await bootstrap("own");
  web = await webLogin(dep.admin.token);
  ns = dep.space.spaceId;
  laptop = dep.laptop.device.deviceId;
  const { code } = await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "gpu-box" }), 201);
  server = await ok(call("POST", "/v1/enroll", {}, { code, appVersion: "0.1.3", os: "linux", arch: "amd64" }), 201);
});
afterAll(() => setClock(null));

const stub = () => env.CONTROL.getByName("control");
const inside = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), async (c: Control) => fn((c as unknown as { app: App }).app));
/** Makes folders in one commit, one change each. Returns its seq. */
const commit = async (token: string, names: string[], space = ns): Promise<number> => {
  const changes = names.map((path) => ({ op: "mkdir", path, base: { absent: true }, mtimeMs: 1 }));
  return (await ok(call("POST", `/v1/ns/${space}/commit`, { token }, { idempotencyKey: key(++k), changes }))).seq;
};
const syncOf = async (id: string, who: Json = { cookie: web.cookie }): Promise<Json> => {
  const [a, b] = [await ok(call("GET", "/v1/devices", who)), await ok(call("GET", "/v1/status", who))].map((r) => r.devices.find((d: Json) => d.deviceId === id).fileSync);
  expect(a).toEqual(b);
  if (a !== undefined) expectFits(a, "DeviceSync", "files-api.json");
  return a;
};
/** A namespace that is level at `appliedSeq`. */
const level = (appliedSeq: number, more: Json = {}): Json => ({ namespace: ns, appliedSeq, pendingUploads: 0, pendingDownloads: 0, lastError: null, state: "idle", lastSyncAt: clock.t, ...more });
/** Sends a report, and waits until the hub has read it. */
const report = async (peer: Peer, namespaces: Json[], more: Json = {}): Promise<void> => {
  const state = namespaces[0]?.state ?? "idle";
  peer.send({ type: "device.status", status: { sync: { state, namespaces, guards: [] }, agents: [], diskFreeBytes: null, uptimeS: 5, warnings: [], ...more } });
  await peer.request({ type: "from.a.newer.version" });
};
const connectLaptop = async (): Promise<Peer> => (await device(dep.laptop.token, "laptop")).peer;
const connectServer = async (): Promise<Peer> => (await device(server.token, "machine")).peer;
/** Closes a device's connection, and waits until the hub knows. */
const leave = async (peer: Peer, id: string): Promise<void> => {
  peer.close();
  await expect.poll(() => inside((app) => app.hub.connected(id)), { timeout: 10_000 }).toBe(false);
};

describe("how far a device is behind", () => {
  it("the status says how far each device is behind", async () => {
    const mac = await connectLaptop();
    expect(await syncOf(laptop), "it never reported").toBeUndefined();
    const page = (await viewer(web.cookie, ["status"])).peer;
    await report(mac, [level(0)]);
    const { reportedAt, ...first } = await syncOf(laptop);
    expect(first).toEqual({ state: "in_sync", up: 0, down: 0, lastSyncAt: clock.t });
    expect(reportedAt).toBe(clock.t);

    const since = (clock.t += 1000);
    page.messages.length = 0;
    for (const name of ["a", "b", "c"]) {
      await commit(server.token, [name]);
      clock.t += 1000;
    }
    expect(await syncOf(laptop)).toMatchObject({ state: "moving", up: 0, down: 3, behindSince: since });
    const told = (await received(page, "status.changed")).at(-1).status.devices.find((d: Json) => d.deviceId === laptop).fileSync;
    expect(told, "a page hears it").toMatchObject({ state: "moving", down: 3 });

    // The connection ends, and others go on: the number goes on too, also when the hub slept, with the time of the first.
    await leave(mac, laptop);
    expect(await syncOf(laptop)).toMatchObject({ state: "behind", down: 3, behindSince: since });
    await commit(server.token, ["d"]);
    await evictDurableObject(stub());
    expect(await syncOf(laptop)).toMatchObject({ state: "behind", up: 0, down: 4, behindSince: since, lastSyncAt: reportedAt });

    // It is back and has them all.
    const again = await connectLaptop();
    expect(await syncOf(laptop)).toMatchObject({ state: "moving", down: 4 });
    await report(again, [level(4)]);
    expect(await syncOf(laptop)).toMatchObject({ state: "in_sync", up: 0, down: 0 });
    expect(await syncOf(laptop)).not.toHaveProperty("behindSince");
  });

  it("each change of a commit counts, and what a device sent itself is nothing that it lacks", async () => {
    const mac = await connectLaptop();
    const box = await connectServer();
    for (const p of [mac, box]) await report(p, [level(0)]);
    expect(await commit(dep.laptop.token, ["x", "y"])).toBe(1);
    expect(await syncOf(laptop)).toMatchObject({ state: "in_sync", down: 0 });
    expect(await syncOf(server.device.deviceId)).toMatchObject({ state: "moving", down: 2 });

    // Another one's commit comes first: its own after that moves no position, and still counts for nothing.
    await commit(server.token, ["z"]);
    await commit(dep.laptop.token, ["w"]);
    expect(await syncOf(laptop)).toMatchObject({ state: "moving", down: 1 });
    await evictDurableObject(stub());
    expect(await syncOf(laptop), "the connection kept it").toMatchObject({ state: "moving", down: 1 });
  });

  it("a report that is too old is never in sync; a server without a session reports seldom, and has more time", async () => {
    const mac = await connectLaptop();
    const box = await connectServer();
    for (const p of [mac, box]) await report(p, [level(0)]);
    const states = async (ms: number): Promise<string[]> => {
      clock.t += ms;
      for (const p of [mac, box]) await p.request({ type: "from.a.newer.version" }); // both are heard, so they are there
      return [(await syncOf(laptop)).state, (await syncOf(server.device.deviceId)).state];
    };
    expect(await states(DEFAULTS.deviceReportStaleMs - 1)).toEqual(["in_sync", "in_sync"]);
    expect(await states(1)).toEqual(["unknown", "in_sync"]);
    expect(await states(299_000 - DEFAULTS.deviceReportStaleMs)).toEqual(["unknown", "in_sync"]);
    expect(await states(DEFAULTS.deviceStatusIdleIntervalMs + DEFAULTS.deviceReportStaleMs - 299_000)).toEqual(["unknown", "unknown"]);

    // With a session it reports as often as a computer.
    await report(box, [level(0)]);
    const sid = "68000000-0000-4000-8000-000000000001";
    await registers(box, { sessionId: sid, agent: "claude", spaceId: ns, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null });
    await ok(call("POST", `/v1/sessions/${sid}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++k), content: [{ type: "text", text: "go" }] }), 202);
    const { id, lease } = await box.next("lease.granted");
    box.send({ type: "ack", replyTo: id });
    for (const [ms, state] of [[0, "in_sync"], [DEFAULTS.deviceReportStaleMs / 2, "in_sync"], [DEFAULTS.deviceReportStaleMs / 2, "unknown"]] as const) {
      clock.t += ms;
      expect((await box.request({ type: "lease.renew", leases: [{ sessionId: sid, epoch: lease.epoch }] })).type).toBe("ack");
      expect((await syncOf(server.device.deviceId)).state).toBe(state);
    }
  });

  it("the page hears that a report got too old, at the next look", async () => {
    const mac = await connectLaptop();
    await report(mac, [level(0)]);
    const box = await connectServer();
    const page = (await viewer(web.cookie, ["status"])).peer;
    await report(box, [level(0)]);
    clock.t += DEFAULTS.deviceReportStaleMs;
    await mac.request({ type: "from.a.newer.version" });
    page.messages.length = 0;
    await report(box, [level(0)]);
    const states = (await received(page, "status.changed")).map((m) => m.status.devices.find((d: Json) => d.deviceId === laptop).fileSync.state);
    expect(states).toEqual(["unknown"]);
  });

  it("an open page hears that the only computer stands still, and nobody looks around for a page that is closed", async () => {
    const mac = await connectLaptop();
    await report(mac, [level(0)]);
    const alarm = () => runInDurableObject(stub(), (_c: Control, state) => state.storage.getAlarm());
    const old = clock.t + DEFAULTS.deviceReportStaleMs;
    expect(await alarm()).toBeGreaterThan(old);
    const page = (await viewer(web.cookie, ["status"])).peer;
    expect(await alarm()).toBe(old);
    page.messages.length = 0;
    clock.t = old;
    expect(await runDurableObjectAlarm(stub())).toBe(true);
    const states = (await received(page, "status.changed")).map((m) => m.status.devices.find((d: Json) => d.deviceId === laptop).fileSync.state);
    expect(states).toEqual(["unknown"]);
  });

  it("what a computer said before its connection ended is no longer in sync until it reports again", async () => {
    await report(await connectLaptop(), [level(0)]);
    clock.t += 1000;
    const back = await connectLaptop(); // in place of the one that broke
    expect(await syncOf(laptop)).toMatchObject({ state: "unknown", up: 0, down: 0 });
    await commit(dep.laptop.token, ["x"]);
    expect((await syncOf(laptop)).state, "a commit is no report").toBe("unknown");
    await report(back, [level(1)]);
    expect((await syncOf(laptop)).state).toBe("in_sync");
  });

  it("a computer that syncs no folder is not in sync, though the agent's own files are", async () => {
    const mac = await connectLaptop();
    await report(mac, [level(0, { namespace: "agt_claude" })]);
    expect((await syncOf(laptop)).state).toBe("unknown");
    await report(mac, [level(0, { namespace: "agt_claude" }), level(0)]);
    expect((await syncOf(laptop)).state).toBe("in_sync");
  });

  it("a computer hears what kind of trouble a server has and how many files it is about, and no name", async () => {
    await report(await connectServer(), [level(0)], {
      warnings: [
        { code: "change_not_used", message: "gpu-box deleted 51 files in salary", details: { spaceId: ns, reason: "deletes", count: 51, paths: ["salary-2027.xlsx"], place: "salary" }, deviceId: null },
        { code: "unsafe_path", message: "salary-2027.xlsx", details: { path: "salary-2027.xlsx", rule: "salary-2027.xlsx", count: "many" }, deviceId: null },
      ],
    });
    const heard = (await ok(call("GET", "/v1/status", { token: dep.laptop.token }))).warnings.filter((w: Json) => w.deviceId === server.device.deviceId);
    expect(heard).toEqual([
      { code: "change_not_used", message: "", details: { reason: "deletes", count: 51 }, deviceId: server.device.deviceId },
      { code: "unsafe_path", message: "", details: null, deviceId: server.device.deviceId },
    ]);
  });

  it("a server hears of a computer's warnings no more than their codes", async () => {
    const mac = await connectLaptop();
    const secret = { code: "invalid_name", message: "salary-2027.xlsx is too big", details: { spaceId: ns, path: "salary-2027.xlsx", rule: "maxFileBytes" }, deviceId: null };
    await report(mac, [level(0)], { warnings: [secret] });
    const seen = async (who: Json): Promise<Json[]> => (await ok(call("GET", "/v1/status", who))).warnings.filter((w: Json) => w.code === "invalid_name");
    expect(await seen({ token: server.token })).toEqual([{ code: "invalid_name", message: "", details: null, deviceId: laptop }]);
    for (const who of [{ cookie: web.cookie }, { token: dep.admin.token }]) expect(await seen(who)).toEqual([{ ...secret, deviceId: laptop }]);
  });

  it("a computer of before says no state, so it never reads as in sync", async () => {
    const mac = await connectLaptop();
    const old = (more: Json = {}) => ({ namespace: ns, appliedSeq: 0, pendingUploads: 0, pendingDownloads: 0, lastError: null, ...more });
    const says = async (more: Json = {}): Promise<Json> => (await report(mac, [old(more)]), syncOf(laptop));
    expect(await says()).toEqual({ reportedAt: clock.t, state: "unknown", up: 0, down: 0 });
    expect(await says({ pendingUploads: 2 })).toMatchObject({ state: "moving", up: 2 });
    expect(await says({ lastError: { code: "insufficient_storage", message: "full", retryable: false } })).toMatchObject({ state: "error", errorCode: "insufficient_storage", spaceId: ns });
    // A state, a count or a position that is wrong is no proof either, and a report without a folder is none.
    for (const wrong of [{ state: "level" }, { state: "idle", pendingUploads: "none" }, { state: "idle", appliedSeq: -1 }]) expect((await says(wrong)).state).toBe("unknown");
    await report(mac, []);
    expect((await syncOf(laptop)).state).toBe("unknown");
    await report(mac, [level(0), old({ namespace: "agt_claude" })]);
    expect((await syncOf(laptop)).state, "one of two says nothing").toBe("unknown");
  });

  it("two folders, one behind: the numbers are of both, and the state names the folder that it is about", async () => {
    const other = (await ok(call("POST", "/v1/spaces", { cookie: web.cookie }, { name: "Work" }), 201)).spaceId;
    const mac = await connectLaptop();
    const two = (b: Json = {}, a: Json = {}) => report(mac, [level(0, a), level(0, { namespace: other, ...b })]);
    await two();
    expect((await syncOf(laptop)).state).toBe("in_sync");
    await commit(server.token, ["a", "b"], other);
    expect(await syncOf(laptop)).toMatchObject({ state: "moving", down: 2 });
    expect(await syncOf(laptop)).not.toHaveProperty("spaceId");
    await two({ appliedSeq: 1, state: "paused_root_missing" }, { state: "paused", pausedReason: "user", pausedUntil: clock.t + HOUR, pendingUploads: 3, oldestPendingAt: 5 });
    expect(await syncOf(laptop)).toMatchObject({ state: "folder_missing", spaceId: other, up: 3, oldestUpAt: 5, pausedUntil: clock.t + HOUR, pausedReason: "user" });
    await two({ appliedSeq: 1, state: "guard_pending" }, { state: "error", pendingUploads: 1, lastError: { code: "rate_limited", message: "", retryable: true } });
    expect(await syncOf(laptop)).toMatchObject({ state: "waiting", spaceId: other });
    expect(await syncOf(laptop)).not.toHaveProperty("waiting");
    // First copies that wait for room say so only when all else is level.
    const waiting = { bytes: 10, files: 2, for: "room" };
    await two({ appliedSeq: 1, waiting }, { pendingUploads: 1, state: "syncing" });
    expect(await syncOf(laptop)).toMatchObject({ state: "moving", waiting });
    await two({ appliedSeq: 1, waiting });
    expect(await syncOf(laptop)).toMatchObject({ state: "waiting", spaceId: other, waiting });
  });

  it("an agent's own files count like a folder, and only those that are not level are listed", async () => {
    const mac = await connectLaptop();
    const agent = (name: string, more: Json = {}) => level(0, { namespace: `agt_${name}`, ...more });
    await report(mac, [level(0), agent("claude"), agent("codex")]);
    expect(await syncOf(laptop)).toEqual({ reportedAt: clock.t, lastSyncAt: clock.t, state: "in_sync", up: 0, down: 0 });
    await report(mac, [level(0), agent("claude"), agent("codex", { state: "error", pendingUploads: 1, lastError: { code: "too_large", message: "", retryable: false }, problemCount: 1, problems: [{ path: "x", code: "too_large", since: 1 }] })]);
    const s = await syncOf(laptop);
    expect(s).toMatchObject({ state: "error", up: 1, errorCode: "too_large", problemCount: 1, agentFiles: [{ agent: "codex", state: "error", up: 1, down: 0, errorCode: "too_large" }] });
    expect(s).not.toHaveProperty("spaceId");
    expect(s, "a file of no folder has no line").not.toHaveProperty("problems");
  });

  it("a server over the storage limit is refused, and the status names the file and the reason, to the owner alone", async () => {
    const box = await connectServer();
    const bytes = new TextEncoder().encode("a file of the server");
    await inside((app) => app.db.setMeta("storage_bytes", app.settings().storageBudgetBytes));
    const refused = await fails(call("PUT", `/v1/blobs/${await sha256Hex(bytes)}`, { token: server.token }, bytes, { "Lunafold-Upload": "wait" }), 507, "insufficient_storage");
    const problem = { path: "data/set.bin", code: refused.code, since: clock.t, retryAt: clock.t + 600_000 };
    await report(box, [level(0, { state: "error", pendingUploads: 1, oldestPendingAt: clock.t, lastError: refused, problems: [problem], problemCount: 1 })]);
    const id = server.device.deviceId;
    const seen = await syncOf(id);
    expect(seen).toMatchObject({ state: "error", spaceId: ns, errorCode: "insufficient_storage", up: 1, problems: [{ spaceId: ns, ...problem }], problemCount: 1 });
    expect(await syncOf(id, { token: dep.admin.token })).toEqual(seen);
    const page = (await viewer(web.cookie, ["status"])).peer;
    expect((await page.next("status.changed")).status.devices.find((d: Json) => d.deviceId === id).fileSync).toEqual(seen);
    const { problems: _names, ...rest } = seen;
    for (const token of [server.token, dep.laptop.token]) {
      expect(await syncOf(id, { token })).toEqual(rest);
      for (const path of ["/v1/devices", "/v1/status"]) expect(await (await call("GET", path, { token })).text()).not.toContain("set.bin");
    }
    // The name outlives the connection and a sleep; the device is away then.
    await leave(box, id);
    await evictDurableObject(stub());
    expect(await syncOf(id)).toMatchObject({ state: "behind", up: 1, problems: [{ path: "data/set.bin" }], problemCount: 1 });
  });

  it("what is wrong in the new fields costs nothing else", async () => {
    const mac = await connectLaptop();
    const problems = [{ path: "", code: "locked", since: 1 }, { path: "ok.txt", code: "from_a_newer_version", since: 2 }, 5, { path: "b", since: 1 }];
    await report(mac, [level(0, { state: "error", oldestPendingAt: "x", pausedUntil: -1, pausedReason: "sun", lastSyncAt: 1.5, problems, problemCount: 0, pendingUploads: 1 }), 7, { namespace: "../x" }, level(0)] as Json[]);
    expect(await syncOf(laptop)).toEqual({ reportedAt: clock.t, state: "error", spaceId: ns, up: 1, down: 0, problems: [{ spaceId: ns, path: "ok.txt", code: "internal", since: 2 }], problemCount: 1 });
  });

  it("a removed computer has none", async () => {
    const mac = await connectLaptop();
    await report(mac, [level(0)]);
    await ok(call("DELETE", `/v1/devices/${laptop}`, { token: dep.admin.token }), 204);
    const { devices } = await ok(call("GET", "/v1/devices", { cookie: web.cookie }));
    expect(devices.find((d: Json) => d.deviceId === laptop)).not.toHaveProperty("fileSync");
  });

  it("the example of the contract is read whole", async () => {
    const mac = await connectLaptop();
    const namespaces = example.status.sync.namespaces.map((n) => ({ ...n, namespace: n.namespace.startsWith("spc_") ? ns : n.namespace, appliedSeq: 0 }));
    await report(mac, namespaces);
    expect(await syncOf(laptop)).toMatchObject({ state: "error", up: 3, down: 0, oldestUpAt: 1797430260000, lastSyncAt: 1797430200000, problemCount: 1 });
  });
});

describe("the newest report counts, and few are stored (D-683)", () => {
  /** Counts the rows that the hub writes from now on, but for its own alarms, which come every hour without a device too. */
  const counted = () =>
    inside((app) => {
      const take = app.db.takeRowsWritten.bind(app.db);
      const all = { rows: 0 };
      take();
      app.db.addRows = () => undefined;
      app.db.takeRowsWritten = () => {
        const n = take();
        all.rows += n;
        return n;
      };
      return all;
    });

  it("two reports within a second: the second one is what the hub says", async () => {
    const mac = await connectLaptop();
    await report(mac, [level(0, { state: "syncing", pendingUploads: 9 })]);
    clock.t += 200;
    await report(mac, [level(0)]);
    expect((await syncOf(laptop)).state).toBe("in_sync");
  });

  it("the hub sleeps between two reports and still knows how old the last one is, and its counts", async () => {
    const mac = await connectLaptop();
    await report(mac, [level(0)]);
    clock.t += 1000;
    await report(mac, [level(0, { state: "syncing", pendingUploads: 7, oldestPendingAt: 3 })]); // counts alone: no row has them
    const [at, before] = [clock.t, await syncOf(laptop)];
    clock.t += 10_000;
    await evictDurableObject(stub());
    const stored = await runInDurableObject(stub(), (_c: Control, state) => JSON.parse(String(state.storage.sql.exec("SELECT data FROM device WHERE id = ?", laptop).one()["data"])));
    expect(stored.sync.namespaces[0].up).toBe(0);
    expect(await syncOf(laptop)).toEqual(before);
    expect(before).toMatchObject({ reportedAt: at, state: "moving", up: 7, oldestUpAt: 3 });
  });

  it("a connection that closes while the hub sleeps leaves its newest counts behind", async () => {
    const mac = await connectLaptop();
    await report(mac, [level(0)]);
    clock.t += 1000;
    await report(mac, [level(0, { state: "syncing", pendingUploads: 7, oldestPendingAt: 3 })]);
    await evictDurableObject(stub());
    mac.close();
    await expect.poll(async () => (await syncOf(laptop)).state, { timeout: 10_000 }).toBe("behind");
    await evictDurableObject(stub());
    expect(await syncOf(laptop)).toMatchObject({ reportedAt: clock.t, state: "behind", up: 7, down: 0, oldestUpAt: 3 });
  });

  it("with more namespaces than fit on a connection it says unknown after a sleep, never in sync", async () => {
    const mac = await connectLaptop();
    const many = Array.from({ length: 150 }, (_, i) => level(0, { namespace: `agt_a${String(i).padStart(28, "b")}` }));
    await report(mac, [level(0), ...many]);
    expect((await syncOf(laptop)).state).toBe("in_sync");
    clock.t += 1000;
    await report(mac, [level(0), ...many]);
    await evictDurableObject(stub());
    expect(await syncOf(laptop)).toMatchObject({ reportedAt: clock.t, state: "unknown" });
    // As many as still fit are kept. A size around the limit throws nothing.
    for (let n = 20; n < 150; n += 5) {
      clock.t += 1000;
      await report(mac, [level(0), ...many.slice(0, n)]);
      expect((await syncOf(laptop)).state).toBe("in_sync");
    }
  });

  it("a computer at rest costs one row an hour, and one that syncs without a break sixty", async () => {
    const mac = await connectLaptop();
    await report(mac, [level(0)]);
    const all = await counted();
    const hour = async (every: number, says: (i: number) => Json): Promise<number> => {
      const before = all.rows;
      for (let i = 0; i < HOUR / every; i++) {
        clock.t += every;
        await report(mac, [says(i)]);
      }
      return all.rows - before;
    };
    expect(await hour(REPORT_EVERY, () => level(0))).toBe(1);
    const busy = await hour(DEFAULTS.deviceCountsIntervalMs, (i) => level(0, i % 2 === 0 ? { state: "syncing", pendingUploads: i + 1, oldestPendingAt: clock.t } : {}));
    expect(busy).toBeGreaterThan(50);
    expect(busy).toBeLessThanOrEqual(60);
    // News is stored at once, each time.
    const before = all.rows;
    clock.t += DEFAULTS.deviceStatusMinIntervalMs;
    await report(mac, [level(0, { state: "paused", pausedReason: "user", pausedUntil: clock.t + HOUR })]);
    expect(all.rows - before).toBe(1);
  }, 60_000);

  it("on a day without free rows a report still counts", async () => {
    const mac = await connectLaptop();
    await report(mac, [level(0)]);
    const lastError = { code: "platform_quota_exceeded", message: "", retryable: true };
    await inside((app) => {
      const run = app.db.sql.exec.bind(app.db.sql);
      Object.defineProperty(app.db, "sql", { configurable: true, value: { exec: (q: string, ...args: never[]) => {
        if (/^\s*(INSERT|UPDATE|DELETE)/.test(q)) throw new Error("Exceeded allowed rows written in Durable Objects free tier.");
        return run(q, ...args);
      } } });
    });
    clock.t += DEFAULTS.deviceStatusMinIntervalMs;
    await report(mac, [level(0, { state: "error", pendingUploads: 1, lastError, problems: [{ path: "a.bin", code: lastError.code, since: clock.t }], problemCount: 1 })]);
    expect(await inside((app) => app.deviceSync(app.devices.get(laptop)!, true))).toMatchObject({ state: "error", errorCode: lastError.code, problems: [{ path: "a.bin" }] });
  });

  it("a device that stands behind and counts nothing to fetch gets the word again, once for each report", async () => {
    const mac = await connectLaptop();
    const seq = await commit(server.token, ["a"]);
    await received(mac, "sync.head");
    await report(mac, [level(0)]);
    expect(await received(mac, "sync.head")).toMatchObject([{ namespace: ns, seq }]);
    expect(await syncOf(laptop)).toMatchObject({ state: "moving", down: 1 });
    await report(mac, [level(0, { state: "syncing", pendingDownloads: 1 })]);
    await report(mac, [level(seq)]);
    expect(await received(mac, "sync.head")).toEqual([]);
    expect(await syncOf(laptop)).toMatchObject({ state: "in_sync", down: 0 });
  });

  it("a hub that is in use already gets the count of changes once, and keeps what it holds", async () => {
    const mac = await connectLaptop();
    await commit(server.token, ["a", "b"]);
    const rows = () => inside((app) => app.files.namespaces());
    const before = await rows();
    expect(before.find((n) => n.id === ns)?.changes).toBe(2);
    await inside((app) => {
      app.db.run("ALTER TABLE ns DROP COLUMN changes"); // the table as version 0.1.3 made it
      app.db.migrate();
      app.db.takeRowsWritten();
      app.db.migrate();
      expect(app.db.takeRowsWritten(), "the second start changes nothing").toBe(0);
    });
    expect(await rows()).toEqual(before.map((n) => ({ ...n, changes: 0 })));
    await report(mac, [level(1)]);
    expect((await syncOf(laptop)).state).toBe("in_sync");
    await commit(server.token, ["c", "d", "e"]);
    expect(await syncOf(laptop)).toMatchObject({ state: "moving", down: 3 });
  });
});
