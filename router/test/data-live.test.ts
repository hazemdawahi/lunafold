// Big files through the real hub (data-moves.md): real sockets, routes and commits. A computer and a server that know big
// files, and a computer that does not. The devices say and do only what a test tells them; every test has a hub of its own
// under a fake clock, so no alarm is due by itself.
import { evictDurableObject, reset, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS, FREE_PLAN_DEFAULTS } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex, symlinkContentIdOf } from "../../contracts/ts/src/files-service.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, key, ok, received, sleep, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { GB, gone, manifest, move, put } from "./helpers/data.ts";
import { joinComputer } from "./helpers/join.ts";
import { expectFits } from "./helpers/schema.ts";

const SIZE = 40 * GB;
const FILE = "train/corpus.bin";
const clock = { t: 0 };
let dep: Deployment;
let web: Web;
let space = "";
let k = 0;
/** Their ids. `air` is the computer that knows no big files. */
let id: { mac: string; air: string; gpu: string };
let mac: Peer;
let gpu: Peer;
let air: Peer;
let airToken = "";

const stub = () => env.CONTROL.getByName("control");
const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), (c: Control) => fn((c as unknown as { app: App }).app)) as Promise<T>;
const owner = (): Who => ({ cookie: web.cookie });
const big = (path: string, base: number, word: string, over: Json = {}) => put(path, base, word, { spaceId: space, size: SIZE, ...over });

const data = { capabilities: ["data"] };
const home = () => ({ paths: { home: "/Users/me", spaces: { [space]: "/Users/me/dev" } } });
const connectMac = async () => (await device(dep.laptop.token, "laptop", { ...data, ...home() })).peer;
const connectGpu = async () => (await device(dep.machine.token, "machine", data)).peer;

const disk = () => ({ spaceIds: [space], free: 900 * GB, total: 1000 * GB, reserve: 50 * GB, promised: 0, trash: 0, yields: 0 });
const report = (reach: string[], transfers: string[] = []) => ({ type: "data.report", disks: [disk()], reach: reach.map((deviceId) => ({ deviceId, ownNetwork: false })), busy: [], costly: false, transfers });

const acked = async (p: Peer, msg: Json): Promise<Json> => {
  const answer = await p.request(msg);
  expect(answer).toMatchObject({ type: "ack" });
  return answer.result;
};
const says = async (p: Peer, ...changes: Json[]): Promise<Json[]> => {
  const said = await acked(p, { type: "data.say", changes });
  expectFits(said, "DataSaid", "data-moves.json");
  return said.answers;
};
const moved = (p: Peer, transferId: string, state: string, bytes: number, over: Json = {}) => p.request({ type: "data.moved", transferId, state, pieces: Math.ceil(bytes / 4e6), bytes, left: SIZE - bytes, ...over });
const takes = (p: Peer, order: Json, result: Json = {}) => p.send({ type: "ack", replyTo: order.id, result });

/** What is in a message of the hub is what the contract says. */
const fits = ({ v: _v, ts: _ts, id: _id, type: _type, ...msg }: Json, def: string) => expectFits(msg, def, "data-moves.json");

/** The hub plans at most once a second: by its clock, and else by a timer. */
const second = () => void (clock.t += 1001);
/** The next order of a device, which it takes. */
const order = async (p: Peer): Promise<Json> => {
  const o = await p.next("data.transfer");
  fits(o, "DataTransferOrder");
  takes(p, o);
  return o;
};
const holders = (path: string) => withApp((app) => app.data.desk.records.holders(space, path));
const rowsOf = (table: string) => withApp((app) => app.db.all<Json>(`SELECT * FROM ${table}`));
const everything = () => withApp((app) => JSON.stringify(app.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE '\\_%' ESCAPE '\\' AND name NOT LIKE 'sqlite%'").map(({ name }) => app.db.all(`SELECT * FROM ${name}`))));
const lines = async (who: Who = owner()): Promise<Json[]> => {
  const view = await ok(call("GET", `/v1/data?spaceId=${space}`, who));
  expectFits(view, "DataView", "data-moves.json");
  return view.lines;
};

/** The transfer has its row, which it gets after a few seconds of real time. */
const kept = () => vi.waitFor(async () => expect(await rowsOf("data_move")).toHaveLength(1), { interval: 50, timeout: 20_000 });

/** The owner starts a session of the project `train` on the server. */
async function startOnGpu(cwd = "train"): Promise<void> {
  await ok(call("POST", "/v1/sessions", owner(), { idempotencyKey: key(++k), agent: "claude", spaceId: space, cwd, deviceId: id.gpu, prompt: [{ type: "text", text: "go" }] }), 202);
  takes(gpu, await gpu.next("session.create"));
}
/** The server is picked for the project `train`, and no session of it costs a row. */
const pickGpu = () => withApp((app) => app.data.sessionOn({ spaceId: space, cwd: "train" }, app.devices.get(id.gpu)!, clock.t));
/** The file is on its way from the Mac to the server; both have taken the order. */
async function goesUp(): Promise<string> {
  await startOnGpu();
  await says(mac, big(FILE, 0, "m1"));
  const { transfer } = await order(gpu);
  expect((await order(mac)).transfer).toEqual(transfer);
  return transfer.transferId;
}

/** An ordinary file, with the text of its own. */
async function file(path: string, text: string, who: Who, base: Json = { absent: true }, over: Json = {}): Promise<Json> {
  const bytes = new TextEncoder().encode(text);
  const sha256 = await sha256Hex(bytes);
  await (await call("PUT", `/v1/blobs/${sha256}`, who, bytes)).text();
  const chunks = [{ sha256, size: bytes.byteLength }];
  return { op: "put", path, base, kind: "file", mtimeMs: 1, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks), ...over };
}
const commit = (who: Who, changes: Json[]) => call("POST", `/v1/ns/${space}/commit`, who, { idempotencyKey: key(++k), changes, options: { autoParents: true } });
const MAC = (): Who => ({ token: dep.laptop.token });
const AIR = (): Who => ({ token: airToken });

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000;
  setClock(() => clock.t);
  const fake = new FakeMachineProvider("fly", "paid");
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  space = dep.space.spaceId;
  web = await webLogin(dep.admin.token);
  const joined = await joinComputer(web, "Air");
  airToken = joined.token;
  id = { mac: dep.laptop.device.deviceId, air: joined.device.deviceId, gpu: dep.machine.device.deviceId };
  mac = await connectMac();
  gpu = await connectGpu();
  air = (await device(airToken, "laptop", home())).peer;
  await ok(commit(AIR(), ["train", "other"].map((path) => ({ op: "mkdir", path, base: { absent: true }, mtimeMs: 1 }))));
  await acked(gpu, report([]));
  await acked(mac, report([id.gpu]));
  second();
});
afterEach(() => {
  for (const p of [mac, gpu, air]) p.close();
});
afterAll(() => {
  setClock(null);
  setProviderFactory(null);
});

describe("a file of 40 GB", () => {
  it("goes to the server by itself: the server hears of it first, and the page sees it", async () => {
    const page = (await viewer(web.cookie, [`files:${space}`])).peer;
    await startOnGpu();
    expect((await says(mac, big(FILE, 0, "m1")))[0]).toMatchObject({ set: { path: FILE, version: 1, home: id.mac } });
    const first = await gpu.next("data.transfer");
    expect(first.transfer).toMatchObject({ from: id.mac, to: id.gpu, secret: expect.stringMatching(/^[0-9a-f]{64}$/), set: { path: FILE } });
    expect(await received(mac, "data.transfer")).toEqual([]);
    takes(gpu, first);
    const other = await order(mac);
    expect(other.transfer).toEqual(first.transfer);
    const { transferId, secret } = first.transfer;
    fits(await page.next("data.view_changed"), "DataViewChanged");

    clock.t += DEFAULTS.dataSaveAfterMs + 1;
    expect((await moved(gpu, transferId, "moving", 10 * GB)).type).toBe("ack");
    await kept();
    clock.t += DEFAULTS.dataProgressMs;
    expect((await moved(gpu, transferId, "moving", 20 * GB)).type).toBe("ack");
    expect(await lines()).toEqual([expect.objectContaining({ path: FILE, size: SIZE, on: [id.mac], coming: [expect.objectContaining({ to: id.gpu, state: "moving", left: 20 * GB, secondsLeft: 60 })] })]);
    expect(await everything()).toContain(transferId);
    expect(await everything()).not.toContain(secret);

    await moved(gpu, transferId, "placed", SIZE);
    expect(await holders(FILE)).toEqual({ [id.mac]: 1, [id.gpu]: 1 });
    expect(await lines(MAC())).toEqual([{ path: FILE, size: SIZE, on: expect.arrayContaining([id.mac, id.gpu]), coming: [] }]);
    // The server sees the files of its projects by themselves, and has no page.
    await fails(call("GET", `/v1/data?spaceId=${space}`, { token: dep.machine.token }), 403, "forbidden");
    page.close();
  });

  it("comes home as a result, and the server that sends it still hears of it first", async () => {
    await startOnGpu();
    await says(gpu, big("train/out/model.pt", 0, "r1"));
    const first = await gpu.next("data.transfer");
    expect(first.transfer).toMatchObject({ from: id.gpu, to: id.mac });
    expect(await received(mac, "data.transfer")).toEqual([]);
    takes(gpu, first);
    expect((await order(mac)).transfer).toEqual(first.transfer);
    await moved(mac, first.transfer.transferId, "placed", SIZE);
    expect(await holders("train/out/model.pt")).toEqual({ [id.mac]: 1, [id.gpu]: 1 });
  });

  it("what only the server has is known before it stops or goes, and a file that went with it leaves the list when the owner says so", async () => {
    await startOnGpu();
    const [best, made] = ["train/out/best.pt", "train/data/made.bin"];
    await says(gpu, big(best, 0, "r1"), big(made, 0, "d1", { size: 5 * GB }));
    const files = [{ spaceId: space, path: best, size: SIZE, coming: true }, { spaceId: space, path: made, size: 5 * GB }];
    const said = await acked(gpu, { type: "data.only" });
    expect(said).toEqual({ files });
    expectFits(said, "DataOnly", "data-moves.json");
    const only = `/v1/data/only?deviceId=${id.gpu}`;
    for (const who of [owner(), MAC()]) expect(await ok(call("GET", only, who))).toEqual({ files });
    await fails(call("GET", only, { token: dep.machine.token }), 403, "forbidden");
    await fails(call("GET", "/v1/data/only?deviceId=dev_01m9zkxhfgt1v2w3x4y5z60009", owner()), 404, "not_found");
    const forget = (path: string, who: Who = owner()) => call("POST", "/v1/data/forget", who, { spaceId: space, path });
    await fails(forget(best), 409, "conflict");
    await fails(forget("train/out/none.pt"), 404, "not_found");
    await fails(forget(best, { token: dep.machine.token }), 403, "forbidden");
    expect((await call("DELETE", `/v1/devices/${id.gpu}`, owner())).status).toBe(204);
    await fails(call("GET", only, owner()), 404, "not_found");
    const { name } = dep.machine.device;
    expect(await lines()).toEqual([{ path: best, size: SIZE, on: [], coming: [], wasOn: name }, { path: "train/data", size: 5 * GB, on: [], coming: [], wasOn: name }]);
    expect((await forget("train/data")).status).toBe(204);
    expect((await lines()).map((l: Json) => l.path)).toEqual([best]);
  });

  it("many small files go one after the other, and none waits for the next second", async () => {
    await startOnGpu();
    const n = 30;
    await says(mac, ...Array.from({ length: n }, (_, i) => big(`train/logs/${i}.bin`, 0, `m${i}`, { size: 1000 })));
    const first = await order(gpu);
    await order(mac);
    const began = Date.now();
    await moved(gpu, first.transfer.transferId, "placed", 1000, { left: 0 });
    for (let i = 1; i < n; i++) {
      const { transferId } = (await order(gpu)).transfer;
      await order(mac);
      await moved(gpu, transferId, "placed", 1000, { left: 0 });
    }
    expect(Date.now() - began).toBeLessThan((n * 1000) / 2);
    expect((await lines()).every((l) => l.coming.length === 0)).toBe(true);
  });

  it("goes to no server before a session of its project is there", async () => {
    await says(mac, big(FILE, 0, "m1"));
    second();
    await acked(mac, report([id.gpu]));
    await sleep(2000);
    expect(await received(gpu, "data.transfer")).toEqual([]);
    await startOnGpu("other");
    await sleep(2000);
    expect(await received(gpu, "data.transfer")).toEqual([]);
    second();
    await startOnGpu();
    expect((await order(gpu)).transfer.set.path).toBe(FILE);
  });

  it("a server that never connected yet has what the owner picked it for from its first word on", async () => {
    gpu.close();
    await withApp((app) => void (app.devices.get(id.gpu)!.instanceId = null));
    await pickGpu();
    await says(mac, big(FILE, 0, "m1"));
    gpu = await connectGpu();
    second();
    await acked(gpu, report([]));
    expect((await order(gpu)).transfer.set.path).toBe(FILE);
  });
});

describe("a server that the owner did not pick for a project", () => {
  const TAXES = "other/data/2026.db";
  /** A session of the server's own, as it says it. */
  const session = (sessionId: string, cwd: string, more: Json = {}) => ({ type: "session.register", session: { sessionId, agent: "claude", spaceId: space, cwd, title: null, kind: "acp", stateSync: "metadata", stateBytes: null, updatedAt: clock.t, createdAt: null, attached: null, ...more } });
  const nothing = async () => {
    second();
    await acked(gpu, report([]));
    await sleep(2000);
    expect(await received(gpu, "data.transfer")).toEqual([]);
  };

  beforeEach(async () => void (await says(mac, big(TAXES, 0, "m1"))));

  it("gets nothing of it for a session that it registers and leases itself", async () => {
    const sessionId = "11111111-2222-4333-8444-555555555555";
    await acked(gpu, session(sessionId, "other"));
    expect((await gpu.request({ type: "lease.request", sessionId, kind: "acp", reason: "local_new" })).type).toBe("ack");
    await nothing();
    expect(await rowsOf("data_use")).toEqual([]);
  });

  it("gets nothing of it when a session of another project goes on there, also at its next connection", async () => {
    await ok(call("POST", "/v1/sessions", owner(), { idempotencyKey: key(++k), agent: "claude", spaceId: space, cwd: "train", deviceId: id.gpu, prompt: [{ type: "text", text: "go" }] }), 202);
    const create = await gpu.next("session.create");
    takes(gpu, create);
    const sessionId = "33333333-2222-4333-8444-555555555555";
    await acked(gpu, session(sessionId, "train", { requestId: create.requestId }));
    await acked(gpu, session(sessionId, "other"));
    gpu.close();
    await sleep(300);
    gpu = await connectGpu();
    await nothing();
    expect((await rowsOf("data_use")).map((r) => r.root)).toEqual(["train"]);
  });

  it("says nothing of it either: what it makes there stays there, and what the others have stays theirs", async () => {
    await startOnGpu();
    const said = await says(gpu, big(TAXES, 1, "x"), big("other/new.pt", 0, "x"), big("train/sub/new.pt", 0, "x"), move("train/sub/new.pt", "other/new.pt", 1, "x", { spaceId: space }));
    expect(said.map((a) => a.error?.code ?? "ok")).toEqual(["forbidden", "forbidden", "ok", "forbidden"]);
    // It claims to hold it: that counts for nothing.
    const held = [{ path: TAXES, version: 1, manifestId: manifest("m1") }];
    await acked(gpu, { type: "data.hold", spaceId: space, count: 1, digest: manifest("x"), held, last: true });
    expect(await holders(TAXES)).toEqual({ [id.mac]: 1 });
  });

  it("has all of it once the owner brings a file of it there", async () => {
    await says(mac, big("other/data/2025.db", 0, "m2"));
    await ok(call("POST", "/v1/data/bring", owner(), { spaceId: space, path: TAXES, deviceId: id.gpu }));
    expect((await order(gpu)).transfer.set.path).toBe(TAXES);
    expect((await rowsOf("data_use")).map((r) => [r.root, r.device])).toEqual([["other", id.gpu]]);
    expect((await says(gpu, big("other/run/new.pt", 0, "x")))[0]!.set.version).toBe(1);
  });
});

describe("the computer gets no secret when the server did not take the order", () => {
  it("because it refused", async () => {
    await startOnGpu();
    await says(mac, big(FILE, 0, "m1"));
    const o = await gpu.next("data.transfer");
    gpu.send({ type: "error", replyTo: o.id, code: "insufficient_storage", message: "no room", retryable: false });
    await received(gpu, "none");
    await sleep(2000);
    expect(await received(mac, "data.transfer")).toEqual([]);
  });

  it("because it went away", async () => {
    await startOnGpu();
    await says(mac, big(FILE, 0, "m1"));
    await gpu.next("data.transfer");
    gpu.close();
    await sleep(2000);
    expect(await received(mac, "data.transfer")).toEqual([]);
  });

  it("because it said nothing", async () => {
    await startOnGpu();
    await says(mac, big(FILE, 0, "m1"));
    const o = await gpu.next("data.transfer");
    await sleep(DEFAULTS.dataAnswerMs + 1000);
    takes(gpu, o); // too late: nobody waits for it any more
    await received(gpu, "none");
    expect(await received(mac, "data.transfer")).toEqual([]);
  });

  it("because another device answered in its name", async () => {
    air.close();
    air = (await device(airToken, "laptop", { ...data, ...home() })).peer;
    await startOnGpu();
    await says(mac, big(FILE, 0, "m1"));
    const o = await gpu.next("data.transfer");
    takes(air, o);
    await received(air, "none");
    await sleep(2000);
    expect(await received(mac, "data.transfer")).toEqual([]);
    takes(gpu, o);
    const { transferId } = (await order(mac)).transfer;
    // Nor does the word of a third device end the transfer, or make it a holder.
    expect(await moved(air, transferId, "placed", SIZE)).toMatchObject({ type: "error", code: "not_found" });
    await moved(air, transferId, "failed", 0, { code: "internal" });
    expect(await holders(FILE)).toEqual({ [id.mac]: 1 });
    await moved(gpu, transferId, "placed", SIZE);
    expect(await holders(FILE)).toEqual({ [id.mac]: 1, [id.gpu]: 1 });
  });
});

describe("a hub that sleeps, and devices that go", () => {
  it("goes on with a transfer after the hub was away in the middle of it", async () => {
    const transferId = await goesUp();
    clock.t += DEFAULTS.dataSaveAfterMs + 1;
    await moved(gpu, transferId, "moving", GB);
    await kept();
    clock.t += DEFAULTS.dataProgressMs;
    await evictDurableObject(stub());
    expect((await moved(gpu, transferId, "moving", 9 * GB)).type).toBe("ack");
    clock.t += DEFAULTS.dataProgressMs;
    await acked(mac, { ...report([id.gpu]), transfers: [transferId] }); // it is still there
    await moved(gpu, transferId, "moving", 17 * GB);
    expect((await lines())[0].coming).toEqual([expect.objectContaining({ to: id.gpu, state: "moving", left: SIZE - 17 * GB })]);
    await evictDurableObject(stub());
    expect((await moved(gpu, transferId, "placed", SIZE)).type).toBe("ack");
    expect(await holders(FILE)).toEqual({ [id.mac]: 1, [id.gpu]: 1 });
    for (const p of [mac, gpu]) for (const type of ["data.transfer", "data.cancel"]) expect(await received(p, type)).toEqual([]);
  });

  it("begins anew where the line broke, with another secret", async () => {
    await startOnGpu();
    await says(mac, big(FILE, 0, "m1"));
    const first = (await order(gpu)).transfer;
    await order(mac);
    gpu.close();
    gpu = await connectGpu();
    second();
    await acked(gpu, report([])); // it has started anew, and runs nothing
    const next = (await order(gpu)).transfer;
    expect(next.transferId).not.toBe(first.transferId);
    expect(next.secret).not.toBe(first.secret);
    expect((await mac.next("data.transfer")).transfer).toEqual(next);
  });

  it("the alarm ends a transfer of which the receiver says nothing", async () => {
    const transferId = await goesUp();
    clock.t += DEFAULTS.dataSaveAfterMs + 1;
    await moved(gpu, transferId, "moving", GB);
    await kept();
    for (const p of [gpu, mac]) expect(await received(p, "data.cancel")).toEqual([]);
    // The hub sleeps all the time, and is new at each alarm.
    for (let i = 0; i < 2; i++) {
      clock.t += DEFAULTS.dataStandstillMs + 1;
      // Both devices are still there: the clock is the test's, and their connections say something now.
      for (const p of [gpu, mac]) await received(p, "none");
      await evictDurableObject(stub());
      expect(await runDurableObjectAlarm(stub())).toBe(true);
    }
    expect((await gpu.next("data.cancel")).transferId).toBe(transferId);
    expect((await mac.next("data.cancel")).transferId).toBe(transferId);
  });

  it("a removed server gets nothing more, and nothing of it is left", async () => {
    const first = await goesUp();
    // The owner asks for it, so it goes on as one that somebody waits for.
    await ok(call("POST", "/v1/data/bring", owner(), { spaceId: space, path: FILE, deviceId: id.gpu }));
    const { transferId } = (await order(gpu)).transfer;
    await order(mac);
    for (const p of [mac, gpu]) expect((await p.next("data.cancel")).transferId).toBe(first);
    clock.t += DEFAULTS.dataSaveAfterMs + 1;
    await moved(gpu, transferId, "moving", GB);
    await kept();
    expect([(await rowsOf("data_use")).length, (await rowsOf("data_want")).length, (await rowsOf("data_move")).length]).toEqual([1, 1, 1]);
    await stepUp(web);
    const gone = await call("DELETE", `/v1/devices/${id.gpu}`, owner());
    expect([200, 202, 204]).toContain(gone.status);
    await gone.text();
    expect((await gpu.waitClosed()).code).toBe(4401);
    expect((await mac.next("data.cancel")).transferId).toBe(transferId);
    second();
    await says(mac, big("train/more.bin", 0, "m2"));
    await sleep(2000);
    expect(gpu.messages.filter((m) => m.type.startsWith("data."))).toEqual([]);
    expect(await received(mac, "data.transfer")).toEqual([]);
    for (const table of ["data_use", "data_want", "data_move", "data_device"]) expect((await rowsOf(table)).filter((r) => r.device === id.gpu || r.id === transferId)).toEqual([]);
    expect(await holders(FILE)).toEqual({ [id.mac]: 1 });
  });

  it("what a workspace left behind goes with the hourly work", async () => {
    await startOnGpu();
    await says(mac, big(FILE, 0, "m1"));
    await withApp((app) => {
      app.db.run("INSERT INTO data_use (space, project, root, device) VALUES (?, '', 'x', ?)", "spc_gone", id.gpu);
      app.data.undone();
      app.data.prune();
      expect(app.db.all<Json>("SELECT space FROM data_use").map((r) => r.space)).toEqual([space]);
    });
    expect(await holders(FILE)).toEqual({ [id.mac]: 1 });
  });
});

describe("a computer that knows no big files", () => {
  it("hears nothing of them, and says nothing of them", async () => {
    expect((await device(dep.laptop.token, "laptop", { ...data, ...home() })).welcome.data).toBe(true);
    mac = await connectMac();
    const { peer, welcome } = await device(airToken, "laptop", home());
    air = peer;
    expect(welcome).not.toHaveProperty("data");
    for (const msg of [{ type: "data.say", changes: [big(FILE, 0, "m")] }, { type: "data.hold", spaceId: space, count: 0, digest: manifest("") }, report([]), { type: "data.moved" }]) {
      expect(await air.request(msg)).toMatchObject({ type: "error", code: "forbidden" });
    }
    await acked(mac, report([id.gpu]));
    const transferId = await goesUp();
    await moved(gpu, transferId, "placed", SIZE);
    await says(mac, move(FILE, "train/b.bin", 1, "m1", { spaceId: space, size: SIZE }), gone("delete", "train/b.bin", 2, { spaceId: space }));
    await received(air, "none");
    expect(air.messages.filter((m) => m.type.startsWith("data."))).toEqual([]);
  });

  it("alone costs the hub no row of theirs", async () => {
    for (const p of [mac, gpu]) p.close();
    mac = (await device(dep.laptop.token, "laptop", home())).peer;
    gpu = (await device(dep.machine.token, "machine")).peer;
    const counts = () => withApp((app) => app.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE 'data\\_%' ESCAPE '\\'").map(({ name }) => [name, app.db.one<{ n: number }>(`SELECT count(*) AS n FROM ${name} WHERE '${name}' != 'data_device'`)!.n]));
    const before = await counts();
    expect(before.length).toBeGreaterThan(4);
    second();
    await startOnGpu();
    await ok(commit(AIR(), [await file("train/a.txt", "a", AIR())]));
    await ok(commit(AIR(), [{ op: "delete", path: "train/a.txt", base: { any: true } }]));
    clock.t += 3_600_000;
    await runDurableObjectAlarm(stub());
    expect(await counts()).toEqual(before);
    expect(before.every(([, n]) => n === 0)).toBe(true);
    expect(await withApp((app) => app.data.nextDeadline())).toBeNull();
  });
});

describe("a file that changes hands", () => {
  const body = async (path: string, who: Who) => (await call("GET", `/v1/ns/${space}/${path}`, who)).text();
  const names = ["index?prefix=", "entries?path=train", `entry?path=${FILE}`, "changes?since=0", "conflicts"];
  const CONFLICT = "train/corpus (conflict from Air 2027-01-01 000000).bin";

  /** The file is an ordinary one, and then a big one of the Mac; its entry stays. */
  async function becomesBig(path = FILE, over: Json = {}): Promise<number> {
    await ok(commit(AIR(), [await file(path, "small", AIR(), { absent: true }, over)]));
    const { version } = await ok(call("GET", `/v1/ns/${space}/entry?path=${encodeURIComponent(path)}`, AIR()));
    const [a] = await says(mac, big(path, 0, "m1", { entry: { version, same: true } }));
    expect(a!.error).toBeUndefined();
    return version;
  }

  it("each list of the index says so, and says nothing else that is new", async () => {
    await ok(commit(AIR(), [await file("train/plain.txt", "plain", AIR()), await file(FILE, "small", AIR()), await file(CONFLICT, "other", AIR(), { absent: true }, { conflictOf: { path: FILE, deviceName: "Air", at: 1 } })]));
    const before = await Promise.all(names.map((n) => body(n, AIR())));
    expect(before.join("")).not.toContain('"data"');
    const version = JSON.parse(before[2]!).version;
    const copy = JSON.parse(before[4]!).items[0];
    expect(copy.path).toBe(CONFLICT);
    const said = await says(mac, big(FILE, 0, "m1", { entry: { version, same: true } }), big(CONFLICT, 0, "m2", { entry: { version: copy.version, same: true } }));
    expect(said.map((a) => a.error)).toEqual([undefined, undefined]);
    const after = await Promise.all(names.map((n) => body(n, AIR())));
    // Byte for byte what it was, and `data`.
    expect(after.map((t) => t.replaceAll(',"data":true', ""))).toEqual(before);
    expect(after.map((t) => t.split('"data":true').length - 1)).toEqual([2, 2, 1, 2, 1]);
    expect(await body(`entry?path=${FILE}&atSeq=${version}`, AIR())).not.toContain('"data"');
  });

  it("comes back with the commit that names its version, and only when that commit is done", async () => {
    const entry = await becomesBig();
    const seq = () => withApp((app) => app.files.nsRow(space)!.head_seq);
    const head = await seq();
    const back = await file(FILE, "small again", MAC(), { version: entry }, { fromData: 1 });
    await (await commit(MAC(), [back, await file("train/x.txt", "x", MAC(), { version: 99 })])).text();
    // The same commit without room for its rows: the change of the record is undone with it.
    await withApp((app) => {
      const { write } = app.files.tree;
      app.files.tree.write = () => {
        throw new Error("the storage refuses");
      };
      void app.waitUntil(sleep(3000).then(() => void (app.files.tree.write = write)));
    });
    await fails(commit(MAC(), [back]), 500, "internal");
    expect([await seq(), await holders(FILE)]).toEqual([head, { [id.mac]: 1 }]);
    expect((await ok(call("GET", `/v1/ns/${space}/entry?path=${FILE}`, MAC()))).data).toBe(true);
    await sleep(3000);
    const done = await ok(commit(MAC(), [back]));
    expect(done.conflictCopy ?? null).toBeNull();
    const now = await ok(call("GET", `/v1/ns/${space}/entry?path=${FILE}`, MAC()));
    expect(now).not.toHaveProperty("data");
    expect((await withApp((app) => app.data.desk.records.get(space, FILE)))!.set).toMatchObject({ version: 2, deletedAt: expect.any(Number), entry: now.version });
  });

  it("the others that had it hear that it is an ordinary one", async () => {
    await startOnGpu();
    const entry = await becomesBig();
    const { transferId } = (await order(gpu)).transfer;
    await order(mac);
    await moved(gpu, transferId, "placed", SIZE);
    await ok(commit(MAC(), [await file(FILE, "small again", MAC(), { version: entry }, { fromData: 1 })]));
    const news = await gpu.next("data.changed");
    fits(news, "DataChanged");
    expect(news.sets).toEqual([{ set: expect.objectContaining({ path: FILE, version: 2, deletedAt: expect.any(Number), entry: expect.any(Number) }) }]);
  });

  it("each line of the feed and the index says with which version it ended, and nobody brings it back who did not hear of its delete", async () => {
    const entry = await becomesBig();
    const lines = async () => {
      const { changes } = await ok(call("GET", `/v1/ns/${space}/changes?since=0`, MAC()));
      const items = changes.flatMap((c: Json) => c.items).filter((it: Json) => it.path === FILE);
      return items.map((it: Json) => `${it.op}${it.entry?.data ? " data" : ""} ${it.entry?.wasData ?? it.wasData ?? "-"}`);
    };
    const put = async (text: string, base: Json, over: Json = {}) => file(FILE, text, MAC(), base, over);
    expect(await lines()).toEqual(["put data -"]);
    const { seq } = await ok(commit(MAC(), [await put("small again", { version: entry }, { fromData: 1 })]));
    expect(await lines()).toEqual(["put -", "put 2"]);
    expect((await ok(call("GET", `/v1/ns/${space}/index?prefix=${FILE}`, MAC()))).entries[0].wasData).toBe(2);
    await ok(commit(MAC(), [{ op: "delete", path: FILE, base: { version: seq } }]));
    expect(await lines()).toEqual(["put -", "put 2", "delete 2"]);
    const late = await fails(commit(MAC(), [await put("small again", { absent: true }, { fromData: 1 })]), 409, "conflict");
    expect(late.details.conflicts).toEqual([expect.objectContaining({ path: FILE, data: true, current: null })]);
    const again = await ok(commit(MAC(), [await put("a new one", { absent: true })]));
    expect(await lines()).toEqual(["put -", "put 2", "delete 2", "put 2"]);
    const [a] = await says(mac, big(FILE, 0, "m3", { entry: { version: again.seq, same: true } }));
    expect(a!.set!.version).toBe(3);
    expect(await lines()).toEqual(["put data -", "put data -", "delete -", "put data -"]);
  });

  it.each(["a link", "a folder"])("%s that takes its place counts as an ordinary file does", async (kind) => {
    const mtimeMs = 1;
    const there = kind === "a folder" ? { op: "mkdir", path: FILE, mtimeMs } : { op: "put", path: FILE, mtimeMs, kind: "symlink", target: "2.pt", contentId: await symlinkContentIdOf("2.pt") };
    await pickGpu();
    await says(mac, big(FILE, 0, "m1"));
    await says(gpu, big(FILE, 0, "m1"));
    const { seq } = await ok(commit(MAC(), [{ ...there, base: { absent: true }, fromData: 1 }]));
    // The others did not hear of it: one says its edit, and one brings the file back as a small one.
    const [edit] = await says(gpu, big(FILE, 1, "the edit"));
    expect([edit!.error?.code, edit!.set?.entry]).toEqual(["conflict", seq]);
    const { details } = await fails(commit(MAC(), [await file(FILE, "small", MAC(), { absent: true }, { fromData: 1 })]), 409, "conflict");
    expect(details.conflicts).toEqual([expect.objectContaining({ path: FILE, current: expect.objectContaining({ version: seq }) })]);
    expect(details.conflicts[0]).not.toHaveProperty("data");
    const entry = await ok(call("GET", `/v1/ns/${space}/entry?path=${FILE}`, MAC()));
    expect([entry.version, entry.wasData, entry.data]).toEqual([seq, 2, undefined]);
  });

  it("a conflict has the entry as it is, and says beside it that the file is a big one", async () => {
    const version = await becomesBig();
    const { details } = await fails(commit(MAC(), [await file(FILE, "typed", MAC(), { version })]), 409, "conflict");
    expect(details.conflicts).toEqual([expect.objectContaining({ path: FILE, data: true, current: expect.objectContaining({ version }) })]);
    expect(details.conflicts[0].current).not.toHaveProperty("data");
  });

  it("neither the page nor a network drive writes over it, and an old computer may", async () => {
    const entry = await becomesBig();
    for (const [who, base] of [[owner(), { version: entry }], [MAC(), { version: entry }]] as const) {
      const e = await fails(commit(who, [await file(FILE, "typed", who, base)]), 409, "conflict");
      expect(JSON.stringify(e.details)).toContain('"data":true');
    }
    const pw = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
    const dav = `https://hub.example/dav/${dep.space.davName}/`;
    const drive = async (method: string, path: string, headers: Record<string, string> = {}, body: string | null = null) => {
      const res = await exports.default.fetch(new Request(dav + path, { method, headers: { Authorization: `Basic ${btoa(`lunafold:${pw.password}`)}`, ...headers }, body }));
      return [res.status, res.headers.get("ETag"), await res.text()] as const;
    };
    const [read, etag, text] = await drive("GET", FILE);
    expect([read, text]).toEqual([200, "small"]);
    const tries = [await drive("PUT", FILE, {}, "typed"), await drive("PUT", FILE, { "If-Match": etag! }, "typed"), await drive("COPY", FILE, { Destination: `${dav}train/away.bin` }), await drive("DELETE", FILE), await drive("PUT", `${FILE}/below.txt`, {}, "typed")];
    expect(tries.map(([status]) => status)).toEqual([409, 409, 409, 409, 409]);
    expect(await holders(FILE)).toEqual({ [id.mac]: 1 });
    await ok(commit(AIR(), [{ op: "delete", path: FILE, base: { any: true } }]));
    await ok(commit(AIR(), [await file(FILE, "of another", AIR())]));
    const next = await ok(call("GET", `/v1/ns/${space}/entry?path=${FILE}`, MAC()));
    expect(next.data).toBe(true);
    await ok(commit(AIR(), [await file(FILE, "of the old one", AIR(), { version: next.version })]));
    expect(await holders(FILE)).toEqual({ [id.mac]: 1 });
    expect((await ok(call("GET", `/v1/ns/${space}/entry?path=${FILE}`, MAC()))).data).toBe(true);
    await fails(commit(owner(), [await file("train/new.bin", "x", owner(), { absent: true }, { fromData: 1 })]), 403, "forbidden");
  });
});

describe("a folder with a big file in it", () => {
  const OLD = "train/w/m.pt";
  const NEW = "train/v/m.pt";
  let version = 0;
  const entryOf = async (path: string) => {
    const res = await call("GET", `/v1/ns/${space}/entry?path=${path}`, MAC());
    const e: Json = await res.json();
    return res.status === 200 ? { size: e.size, data: e.data } : null;
  };
  const folder = async () => ({ version: (await ok(call("GET", `/v1/ns/${space}/entry?path=train/w`, owner()))).version });
  const names = async (e: Promise<Json>) => (await e).details.conflicts.map((c: Json) => [c.path, c.data]);

  /** `m.pt` grew, `gone.pt` too and was deleted then, and git ignores `data/`. The server has `m.pt` and `data/`. */
  beforeEach(async () => {
    const small = [OLD, "train/w/gone.pt", "train/w/readme.txt"];
    await ok(commit(AIR(), await Promise.all(small.map((p) => file(p, "small", AIR())))));
    ({ version } = await ok(call("GET", `/v1/ns/${space}/entry?path=${OLD}`, AIR())));
    const entry = { entry: { version, same: true } };
    await pickGpu();
    const pack = (base: number, over: Json = {}) => put("train/w/data", base, "p1", { spaceId: space, kind: "pack", files: 3, ...over });
    expect((await says(mac, big(OLD, 0, "m1", entry), big("train/w/gone.pt", 0, "g1", entry), gone("delete", "train/w/gone.pt", 1, { spaceId: space }), pack(0))).every((a) => a.error === undefined)).toBe(true);
    await says(gpu, big(OLD, 0, "m1"), pack(0));
    second();
    for (const p of [mac, gpu]) await received(p, "data.changed");
  });

  const drive = async (method: string, path: string, headers: Record<string, string> = {}): Promise<number> => {
    const pw = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
    const dav = `https://hub.example/dav/${dep.space.davName}/`;
    const res = await exports.default.fetch(new Request(dav + path, { method, headers: { Authorization: `Basic ${btoa(`lunafold:${pw.password}`)}`, ...(headers["to"] && { Destination: dav + headers["to"] }) } }));
    await res.text();
    return res.status;
  };

  it.each(["the page", "a network drive"])("%s renames it: the big files go along, and no old version stands there as an ordinary file", async (who) => {
    if (who === "the page") await ok(commit(owner(), [{ op: "move", from: "train/w", to: "train/v", base: await folder(), toBase: { absent: true } }]));
    else expect(await drive("MOVE", "train/w/", { to: "train/v/" })).toBe(201);
    expect(await holders(NEW)).toEqual({ [id.mac]: 1, [id.gpu]: 1 });
    expect(await holders(OLD)).toEqual({});
    expect([await entryOf(OLD), await entryOf(NEW), await entryOf("train/v/gone.pt"), await entryOf("train/v/readme.txt")]).toEqual([null, { size: 5, data: true }, { size: 5, data: true }, { size: 5, data: undefined }]);
    for (const p of [mac, gpu]) {
      const { sets } = await p.next("data.changed");
      const live = sets.filter((s: Json) => s.set.deletedAt === undefined);
      expect(live.map((s: Json) => [s.from, s.set.path, s.set.version]).sort()).toEqual([["train/w/data", "train/v/data", 2], [OLD, NEW, 2]]);
      // Who did not delete the big file itself may have the small one from before it, whose entry moved along (§3.6).
      expect(sets.filter((s: Json) => !live.includes(s)).map((s: Json) => s.set.path)).toEqual(p === gpu ? ["train/v/gone.pt"] : []);
    }
    // They have renamed it, and an edit goes on top.
    for (const p of [mac, gpu]) await acked(p, { type: "data.hold", spaceId: space, count: 0, digest: manifest("x"), held: [{ path: "train/v/data", version: 2, manifestId: manifest("p1") }, { path: NEW, version: 2, manifestId: manifest("m1") }], last: true });
    expect((await says(mac, big(NEW, 2, "m2")))[0]!.set.version).toBe(3);
    // A computer that was off and has the small file of that entry gets the big one in its place.
    const entry = (await ok(call("GET", `/v1/ns/${space}/entry?path=${NEW}`, AIR()))).version;
    expect((await says(mac, big(NEW, 0, "old", { entry: { version: entry, same: true } })))[0]).toMatchObject({ older: true });
    expect((await says(mac, big(NEW, 0, "edit", { entry: { version: entry } })))[0]!.error.code).toBe("conflict");
  });

  it("neither copies nor deletes it: the answer names the big file, and nothing is changed", async () => {
    const before = await everything();
    expect(await names(fails(commit(owner(), [{ op: "copy", from: "train/w", to: "train/v", base: await folder(), toBase: { absent: true } }]), 409, "conflict"))).toEqual([[OLD, true]]);
    expect(await names(fails(commit(owner(), [{ op: "delete", path: "train/w", base: await folder(), recursive: true }]), 409, "conflict"))).toEqual([[OLD, true]]);
    expect([await drive("COPY", "train/w/", { to: "train/v/" }), await drive("DELETE", "train/w/"), await drive("DELETE", OLD)]).toEqual([409, 409, 409]);
    expect(await holders(OLD)).toEqual({ [id.mac]: 1, [id.gpu]: 1 });
    expect(before.includes(OLD)).toBe(true);
    // Without the big file both are done, and what git ignores stays on the devices as it always did.
    await says(mac, gone("delete", OLD, 1, { spaceId: space }));
    await ok(commit(owner(), [{ op: "copy", from: "train/w", to: "train/v", base: await folder(), toBase: { absent: true } }]));
    expect([await entryOf(NEW), await entryOf("train/v/gone.pt"), await entryOf("train/v/readme.txt")]).toEqual([{ size: 5, data: true }, { size: 5, data: true }, { size: 5, data: undefined }]);
    await ok(commit(owner(), [{ op: "delete", path: "train/w", base: await folder(), recursive: true }]));
    expect(await holders("train/w/data")).toEqual({ [id.mac]: 1, [id.gpu]: 1 });
  });

  it("nor is another file or folder moved to where a big one is", async () => {
    await says(mac, big("train/new/x.pt", 0, "x"));
    const readme = (await ok(call("GET", `/v1/ns/${space}/entry?path=train/w/readme.txt`, owner()))).version;
    for (const to of ["train/new", "train/new/x.pt"]) {
      expect(await names(fails(commit(owner(), [{ op: "move", from: "train/w/readme.txt", to, base: { version: readme }, toBase: { absent: true } }]), 409, "conflict"))).toContainEqual(["train/new/x.pt", true]);
    }
  });

  it("a link, a folder or a file below it does not take its place before its delete was said", async () => {
    const target = "2.pt";
    const link = async (path: string, base: Json) => ({ op: "put", path, base, kind: "symlink", mtimeMs: 1, target, contentId: await symlinkContentIdOf(target) });
    await says(mac, big("train/born.pt", 0, "b"));
    for (const [change, path] of [[await link(OLD, { version }), OLD], [await link("train/born.pt", { absent: true }), "train/born.pt"], [{ op: "mkdir", path: "train/born.pt", base: { absent: true }, mtimeMs: 1 }, "train/born.pt"], [await file("train/born.pt/a.txt", "a", MAC()), "train/born.pt/a.txt"]] as const) {
      expect(await names(fails(commit(MAC(), [change]), 409, "conflict"))).toEqual([[path, true]]);
    }
    await says(mac, gone("delete", OLD, 1, { spaceId: space }), gone("delete", "train/born.pt", 1, { spaceId: space }));
    await ok(commit(MAC(), [await link(OLD, { version }), await file("train/born.pt/a.txt", "a", MAC())]));
    expect(await entryOf(OLD)).toEqual({ size: 4, data: undefined });
  });

  it("a folder takes the place of a big file when a device says which version was there", async () => {
    const GPU: Who = { token: dep.machine.token };
    const path = "train/born";
    await says(mac, big(path, 0, "b"));
    const folderThere = (fromData: number) => ({ op: "mkdir", path, base: { absent: true }, mtimeMs: 1, fromData });
    expect(await names(fails(commit(GPU, [folderThere(2)]), 409, "conflict"))).toEqual([[path, true]]);
    await fails(commit(owner(), [folderThere(1)]), 403, "forbidden");
    await received(mac, "data.changed");
    await ok(commit(GPU, [folderThere(1)]));
    expect(await holders(path)).toEqual({});
    const { sets } = await mac.next("data.changed");
    expect(sets).toEqual([{ set: expect.objectContaining({ path, version: 2, deletedAt: expect.any(Number), entry: expect.any(Number) }) }]);
    await ok(commit(GPU, [await file(`${path}/a.txt`, "a", GPU)]));
  });

  it("a file that git has now and that was deleted meanwhile is not brought back by who gives it back", async () => {
    await says(mac, gone("delete", OLD, 1, { spaceId: space }));
    expect(await names(fails(commit({ token: dep.machine.token }, [await file(OLD, "mine", { token: dep.machine.token }, { version }, { fromData: 1 })]), 409, "conflict"))).toEqual([[OLD, true]]);
  });
});

describe("many deletes", () => {
  const BIGS = [1, 2, 3, 4, 5].map((n) => `train/shard-${n}.bin`);
  const small = Array.from({ length: 200 }, (_, i) => `train/small/${i}.txt`);
  const deletes = small.map((path) => ({ op: "delete", path, base: { any: true } }));
  const guards = async (state = "pending"): Promise<Json[]> => (await ok(call("GET", `/v1/guards?state=${state}`, MAC()))).guards;

  beforeEach(async () => {
    await ok(commit(MAC(), await Promise.all(small.map((p) => file(p, "x", MAC())))));
    clock.t += DEFAULTS.massDeleteWindowMs + 1; // else these deletes would be moves of what came just now
    await startOnGpu();
    await says(mac, ...BIGS.map((p) => big(p, 0, p)));
    await withApp((app) => {
      for (const path of BIGS) app.data.desk.records.placed(id.gpu, { spaceId: space, path }, 1, manifest(path), Infinity);
    });
  });
  const deleteBigs = () => says(mac, ...BIGS.map((p) => gone("delete", p, 1, { spaceId: space })));
  const deleteSmalls = async () => (await fails(commit(MAC(), deletes), 409, "mass_delete_guard")).details.confirmationId;
  const left = async () => [(await ok(call("GET", `/v1/ns/${space}/index?prefix=train/small`, MAC()))).entries.length, (await holders(BIGS[0]!))[id.gpu]];

  it("of both kinds are one confirmation, whichever kind comes first, and one yes does all of it", async () => {
    const held = await deleteSmalls();
    expect((await deleteBigs()).map((a) => a.held)).toEqual(BIGS.map(() => held));
    expect(await guards()).toEqual([expect.objectContaining({ confirmationId: held, deleteCount: 205, state: "pending", samplePaths: expect.arrayContaining([BIGS[0]]) })]);
    expect((await ok(call("GET", "/v1/status", owner()))).guards).toHaveLength(1);
    await stepUp(web);
    await ok(call("POST", `/v1/guards/${held}/confirm`, owner(), {}));
    expect(await guards()).toEqual([]);
    expect((await left())[0]).toBe(1); // the folder
    expect((await withApp((app) => app.data.desk.records.get(space, BIGS[0]!)))!.set.deletedAt).toBeDefined();
    const { sets } = await gpu.next("data.changed");
    expect(sets.map((s: Json) => s.set.path).sort()).toEqual(BIGS);
    await fails(call("POST", `/v1/guards/${held}/confirm`, owner(), {}), 409, "already_resolved");
  });

  it("a no leaves both kinds where they are", async () => {
    const held = await deleteSmalls();
    await deleteBigs();
    await fails(call("POST", `/v1/guards/${held}/reject`, AIR(), {}), 403, "forbidden");
    expect((await ok(call("POST", `/v1/guards/${held}/reject`, MAC(), {}))).guard.state).toBe("rejected");
    expect(await guards()).toEqual([]);
    expect((await deleteBigs()).map((a) => a.rejected)).toEqual(BIGS.map(() => true));
    expect((await left())[0]).toBe(200 + 1);
  });

  it("of big files alone wait as well, with the ordinary ones that follow", async () => {
    const pack = { kind: "pack", files: 400 };
    await says(mac, big("train/images", 0, "p", pack));
    await withApp((app) => app.data.desk.records.placed(id.gpu, { spaceId: space, path: "train/images" }, 1, manifest("p"), Infinity));
    const [a] = await says(mac, gone("delete", "train/images", 1, { spaceId: space, kind: "pack" }));
    expect(a!.held).toMatch(/^cnf_/);
    expect(await guards("all")).toEqual([expect.objectContaining({ confirmationId: a!.held, deleteCount: 400 })]);
    expect((await fails(commit(MAC(), deletes.slice(0, 3)), 409, "mass_delete_guard")).details.confirmationId).toBe(a!.held);
    expect(await guards()).toEqual([expect.objectContaining({ confirmationId: a!.held, deleteCount: 403 })]);
    await fails(call("POST", `/v1/guards/${a!.held}/confirm`, MAC(), {}), 403, "forbidden");
    await stepUp(web);
    const { guard } = await ok(call("POST", `/v1/guards/${a!.held}/confirm`, owner(), {}));
    expect(guard.state).toBe("confirmed");
    expect((await left())[0]).toBe(200 - 3 + 1);
    expect((await withApp((app) => app.data.desk.records.get(space, "train/images")))!.set.deletedAt).toBeDefined();
  });

  it("of big files alone take a yes too", async () => {
    await says(mac, big("train/images", 0, "p", { kind: "pack", files: 400 }));
    await withApp((app) => app.data.desk.records.placed(id.gpu, { spaceId: space, path: "train/images" }, 1, manifest("p"), Infinity));
    const [a] = await says(mac, gone("delete", "train/images", 1, { spaceId: space, kind: "pack" }));
    await stepUp(web);
    const out = await ok(call("POST", `/v1/guards/${a!.held}/confirm`, owner(), {}));
    expect(out).toEqual({ guard: expect.objectContaining({ state: "confirmed", deleteCount: 400 }), result: { seq: expect.any(Number), committedAt: clock.t, results: [], conflictCopy: null } });
    expect((await gpu.next("data.changed")).sets[0].set).toMatchObject({ path: "train/images", deletedAt: expect.any(Number) });
  });
});

describe("messages that are wrong", () => {
  const HEX = manifest("m");
  const good = (transferId: string): Record<string, { msg: Json; needs: string[] }> => ({
    say: { msg: { type: "data.say", changes: [big("b", 0, "m")] }, needs: ["changes"] },
    hold: { msg: { type: "data.hold", spaceId: space, count: 1, digest: HEX, held: [{ path: "b", version: 1, manifestId: HEX }], last: true }, needs: ["spaceId", "count", "digest", "held", "held.0.path", "held.0.version", "held.0.manifestId"] },
    report: { msg: report([id.gpu], [transferId]), needs: ["disks", "reach", "busy", "costly", "transfers", "disks.0.spaceIds", "disks.0.free", "disks.0.total", "disks.0.reserve", "disks.0.promised", "disks.0.trash", "disks.0.yields", "reach.0.deviceId", "reach.0.ownNetwork"] },
    moved: { msg: { type: "data.moved", transferId, state: "failed", pieces: 1, bytes: 1, left: 1, code: "internal" }, needs: ["transferId", "state", "pieces", "bytes", "left", "code"] },
  });
  /** The message with something else at this place, or without it. */
  function broken(msg: Json, at: string, value?: unknown): Json {
    const out = structuredClone(msg);
    const steps = at.split(".");
    const last = steps.pop()!;
    const into = steps.reduce((o, s) => o[s], out);
    if (value === undefined) delete into[last];
    else into[last] = value;
    return out;
  }
  const BAD: [string, unknown][] = [["missing", undefined], ["null", null], ["of another kind", { a: 1 }], ["too long", "x".repeat(5000)], ["below zero", -1]];

  it("are refused, one by one, and change nothing", async () => {
    const transferId = await goesUp();
    clock.t += DEFAULTS.dataSaveAfterMs + 1;
    await moved(gpu, transferId, "moving", GB);
    await received(mac, "none");
    await kept(); // else it comes in the middle on a slow machine
    const before = await everything();
    let tried = 0;
    for (const [name, { msg, needs }] of Object.entries(good(transferId))) {
      for (const at of needs) {
        for (const [what, value] of BAD) {
          // `held` is optional: without it the message is another one that is good.
          if (at === "held" && value === undefined) continue;
          clock.t += 250; // the limit of messages for each connection
          const answer = await mac.request(broken(msg, at, value));
          expect({ name, at, what, type: answer.type, code: answer.code }).toEqual({ name, at, what, type: "error", code: expect.stringMatching(/^(invalid_request|invalid_path|bad_message)$/) });
          tried += 1;
        }
      }
    }
    expect(tried).toBeGreaterThan(100);
    const answers = await says(mac, null, "x", {}, { ...big("b", 0, "m"), path: "x".repeat(5000) }, { ...big("b", 0, "m"), kind: 7 });
    expect(answers.map((a) => a.error?.code)).toEqual(["invalid_request", "invalid_request", "invalid_request", "invalid_path", "invalid_request"]);
    expect(await everything()).toBe(before);
    expect((await moved(gpu, transferId, "placed", SIZE)).type).toBe("ack");
  });

  it("of the owner get an answer that says so", async () => {
    await says(mac, big(FILE, 0, "m1"));
    const bring = (body: Json, who: Who = owner()) => call("POST", "/v1/data/bring", who, body);
    const fine = { spaceId: space, path: FILE, deviceId: id.gpu };
    for (const field of Object.keys(fine)) {
      for (const [, value] of BAD) {
        const res = await bring(broken(fine, field, value));
        expect([400, 404, 422]).toContain(res.status);
        await res.text();
      }
    }
    await fails(call("GET", "/v1/data?spaceId=spc_01m9zkxhfgt1v2w3x4y5z60009", owner()), 404, "not_found");
    await fails(bring({ ...fine, deviceId: id.air }), 501, "not_supported");
    await fails(bring({ ...fine, path: "nothing" }), 404, "not_found");
    await fails(bring(fine, { token: dep.machine.token }), 403, "forbidden");
    expect(await ok(bring(fine))).toMatchObject({ path: FILE, coming: [{ to: id.gpu }] });
    expect((await order(gpu)).asked).toBe(true);
  });
});

describe("what it costs a free hub", () => {
  const cost = { rows: 0, timers: 0 };
  /** Counts the rows that the hub writes from now on. */
  const watch = () =>
    withApp(({ db }) => {
      const take = db.takeRowsWritten.bind(db);
      db.takeRowsWritten = () => {
        const n = take();
        cost.rows += n;
        return n;
      };
    });
  /** How long each timer of the hub keeps it awake while `fn` runs, one added to the other. */
  async function timed(fn: () => Promise<void>): Promise<void> {
    const { setTimeout: set, clearTimeout: clear } = globalThis;
    const began = new Map<unknown, number>();
    const over = (timer: unknown) => {
      cost.timers += Date.now() - (began.get(timer) ?? Date.now());
      began.delete(timer);
    };
    globalThis.setTimeout = ((run: () => void, ms?: number) => {
      const timer = set(() => {
        over(timer);
        run();
      }, ms);
      if (new Error().stack?.includes("/src/control/") === true) began.set(timer, Date.now());
      return timer;
    }) as typeof setTimeout;
    globalThis.clearTimeout = ((timer: number) => {
      over(timer);
      clear(timer);
    }) as typeof clearTimeout;
    try {
      await fn();
    } finally {
      Object.assign(globalThis, { setTimeout: set, clearTimeout: clear });
    }
  }
  beforeEach(() => void Object.assign(cost, { rows: 0, timers: 0 }));
  const percent = FREE_PLAN_DEFAULTS.doRowsWrittenPerDay / 100;

  it("a transfer of two hours with a word every 30 seconds, between which the hub sleeps", async () => {
    const steps = (2 * 3_600_000) / DEFAULTS.dataProgressMs;
    /** Two hours in which the server says this every 30 seconds; the alarms that rang. */
    const hours = async (word: (i: number) => Promise<unknown>): Promise<number> => {
      let alarms = 0;
      Object.assign(cost, { rows: 0, timers: 0 });
      for (let i = 1; i <= steps; i++) {
        clock.t += DEFAULTS.dataProgressMs;
        await evictDurableObject(stub());
        await watch();
        if (await runInDurableObject(stub(), async (_c, s) => ((await s.storage.getAlarm()) ?? Infinity) <= clock.t)) {
          await runDurableObjectAlarm(stub());
          alarms += 1;
        }
        await received(mac, "none"); // its ping, else it would be away
        await word(i);
      }
      return alarms;
    };
    const quiet = { alarms: await hours(() => received(gpu, "none")), ...cost };
    // A result that comes home: no session has to be there for it, whose own rows would count here.
    second();
    await pickGpu();
    await says(gpu, big(FILE, 0, "r1"));
    const { transferId } = (await order(gpu)).transfer;
    await order(mac);
    clock.t += DEFAULTS.dataSaveAfterMs + 1;
    await moved(mac, transferId, "moving", 1);
    await kept();
    await timed(async () => {
      const alarms = await hours(async (i) => {
        await received(gpu, "none");
        expect((await moved(mac, transferId, "moving", Math.floor((SIZE * i) / (steps + 1)))).type).toBe("ack");
      });
      console.log(`two hours: ${steps} words, ${alarms} alarms and ${cost.rows} rows, without a transfer ${quiet.alarms} and ${quiet.rows}`);
    });
    expect(cost.rows).toBeLessThan(percent);
    expect(cost.timers).toBeLessThan(steps * 10); // nothing waits for a timer while bytes move
    for (const p of [mac, gpu]) for (const type of ["data.transfer", "data.cancel"]) expect(await received(p, type)).toEqual([]);
    expect((await moved(mac, transferId, "placed", SIZE)).type).toBe("ack");
    expect(await holders(FILE)).toEqual({ [id.mac]: 1, [id.gpu]: 1 });
  }, 180_000);

  const LAST = "train/checkpoints/last.pt";
  const comesHome = async (version: number) => {
    const { transfer } = await order(gpu);
    expect(transfer).toMatchObject({ to: id.mac, set: { path: LAST, version } });
    await order(mac);
    await moved(mac, transfer.transferId, "placed", GB, { left: 0 });
  };

  it("a day of a job that writes its checkpoint every ten minutes: the first and the last one come home", async () => {
    await startOnGpu();
    const busy = (roots: string[]) => acked(gpu, { ...report([]), busy: roots.map((root) => ({ spaceId: space, root })) });
    await busy(["train"]);
    const steps = 144;
    await watch();
    await timed(async () => {
      for (let i = 1; i <= steps; i++) {
        clock.t += Math.floor((DEFAULTS.dataResendMinMs - 60_000) / steps);
        for (const p of [gpu, mac]) await received(p, "none");
        await says(gpu, big(LAST, i - 1, `c${i}`, { size: GB }));
        if (i === 1) await comesHome(1);
      }
      for (const p of [gpu, mac]) expect(await received(p, "data.transfer")).toEqual([]);
      second();
      await busy([]);
      await comesHome(steps);
    });
    console.log(`a day: ${steps} checkpoints, ${cost.rows} rows, ${cost.timers} ms of timers`);
    expect(await holders(LAST)).toEqual({ [id.mac]: steps, [id.gpu]: steps });
    expect(cost.rows).toBeLessThan(percent);
  }, 180_000);

  it("a result that is written again follows the one before when nothing works any more", async () => {
    await pickGpu();
    for (let version = 1; version <= 3; version++) {
      await says(gpu, big(LAST, version - 1, `c${version}`, { size: GB }));
      await comesHome(version);
      clock.t += 600_000;
      for (const p of [gpu, mac]) await received(p, "none");
    }
  });
});
