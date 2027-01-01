// The separate way for very large files is asleep (data-moves.md §2.1): what the hub says and refuses, that a start on another
// device needs none of it, and what becomes of the records of a hub in which that way was awake. Every test begins with it
// awake, as in the program of before, and falls asleep where it says so.
import { evictDurableObject, reset, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, afterEach, beforeEach, describe, expect, it } from "vitest";
import { contentIdOf, crc32, crc32Hex } from "../../contracts/ts/src/files-service.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { newId } from "../src/lib/ids.ts";
import { bootstrap, call, device, fails, key, ok, received, stepUp, upgrade, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { gone, GB, manifest, put } from "./helpers/data.ts";
import { joinComputer } from "./helpers/join.ts";
import { answer, order, said as saidIn } from "./helpers/orders.ts";
import { expectFits } from "./helpers/schema.ts";

const vars = env as { LUNAFOLD_BIG_FILES?: string | undefined };
const given = vars.LUNAFOLD_BIG_FILES;
const FILE = "train/corpus.bin";
const clock = { t: 0 };
let dep: Deployment;
let web: Web;
let space = "";
let k = 0;
let id: { mac: string; air: string; gpu: string };
let airToken = "";
let peers: Peer[] = [];

const stub = () => env.CONTROL.getByName("control");
const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), (c: Control) => fn((c as unknown as { app: App }).app)) as Promise<T>;
const MAC = (): Who => ({ token: dep.laptop.token });
const AIR = (): Who => ({ token: airToken });
const owner = (): Who => ({ cookie: web.cookie });

/** What a program says of itself: the one of before knows big files, the one of now does not. */
const before = { capabilities: ["data", "data_relay", "job_start"] };
const now = { capabilities: ["job_start"] };
const home = () => ({ paths: { home: "/Users/me", spaces: { [space]: "/Users/me/dev" } } });
async function joins(token: string, role: "laptop" | "machine", program: Json): Promise<{ peer: Peer; welcome: Json }> {
  const d = await device(token, role, { ...program, ...(role === "laptop" ? home() : { os: "linux" }) });
  peers.push(d.peer);
  return d;
}
const mac = (program: Json) => joins(dep.laptop.token, "laptop", program);
const air = (program: Json) => joins(airToken, "laptop", program);
const gpu = (program: Json) => joins(dep.machine.token, "machine", program);

/** The hub starts again as the one that people get, or as one in which a test wakes that way. */
async function hub(word: string | undefined): Promise<void> {
  for (const p of peers) p.close();
  peers = [];
  vars.LUNAFOLD_BIG_FILES = word;
  await evictDurableObject(stub());
}
async function file(path: string, text: string, who: Who, base: Json = { absent: true }): Promise<Json> {
  const bytes = new TextEncoder().encode(text);
  const sha256 = await sha256Hex(bytes);
  await (await call("PUT", `/v1/blobs/${sha256}`, who, bytes)).text();
  const chunks = [{ sha256, size: bytes.byteLength }];
  return { op: "put", path, base, kind: "file", mtimeMs: 1, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
}
const commit = (who: Who, changes: Json[]) => call("POST", `/v1/ns/${space}/commit`, who, { idempotencyKey: key(++k), changes, options: { autoParents: true } });
const entry = (path = FILE, who = AIR()) => ok(call("GET", `/v1/ns/${space}/entry?path=${encodeURIComponent(path)}`, who));
const missing = (who: Who, more = "") => call("GET", `/v1/data/missing?spaceId=${space}&cwd=train${more}`, who);
const holders = (path = FILE) => withApp((app) => app.data.desk.records.holders(space, path));

/** In the hub of before: the file was an ordinary one, and grew to 40 GB on the Mac, which alone has it. The version of its entry. */
async function grew(path = FILE): Promise<number> {
  const { peer } = await mac(before);
  await ok(commit(AIR(), [await file(path, "small", AIR())]));
  const { version } = await entry(path);
  const said = await peer.request<Json>({ type: "data.say", changes: [put(path, 0, "m1", { spaceId: space, size: 40 * GB, entry: { version, same: true } })] });
  expect(said.result.answers[0].error).toBeUndefined();
  expect(await entry(path)).toMatchObject({ data: true });
  return version;
}

beforeEach(async () => {
  await reset();
  vars.LUNAFOLD_BIG_FILES = "on";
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
});
afterEach(() => {
  for (const p of peers) p.close();
  peers = [];
});
afterAll(() => {
  vars.LUNAFOLD_BIG_FILES = given;
  setClock(null);
  setProviderFactory(null);
});

describe("the hub that people get", () => {
  it.each([undefined, "", "off", "ON", "1", "on "])("does not say that it knows big files, whatever a device says of itself (the switch is %j)", async (word) => {
    await hub(word);
    for (const { welcome } of [await mac(before), await gpu(before), await air(now)]) expect(welcome).not.toHaveProperty("data");
  });

  it("refuses each message of theirs by name, writes nothing, and the connection goes on", async () => {
    await hub(undefined);
    const { peer } = await mac(before);
    for (const msg of [
      { type: "data.say", changes: [put(FILE, 0, "m1", { spaceId: space })] },
      { type: "data.report", disks: [], reach: [], busy: [], costly: false, transfers: [] },
      { type: "data.only" },
      { type: "data.moved", transferId: "dtr_01m9zkt2v4c8w6n1x5r9d3f7hb", state: "placed", pieces: 1, bytes: 1, left: 0 },
    ]) {
      expect(await peer.request<Json>(msg), msg.type).toMatchObject({ type: "error", code: "not_supported", details: { capability: "data" } });
    }
    expect(await peer.request<Json>({ type: "lease.renew", leases: [] })).toMatchObject({ type: "ack" });
    expect(await holders()).toEqual({});
  });

  it("opens no tunnel for them between two computers", async () => {
    await hub(undefined);
    await mac(before);
    await air(before);
    const res = await upgrade(`/v1/ws/tunnel?peer=${id.air}&for=data`, MAC(), "lunafold.tunnel.v1");
    expect(res.status).toBeGreaterThanOrEqual(400);
    expect(res.webSocket ?? null).toBeNull();
  });

  it("the page gets no list of them and can bring none; a computer still reads what the records name", async () => {
    await grew();
    await hub(undefined);
    await fails(call("GET", `/v1/data?spaceId=${space}`, owner()), 501, "not_supported");
    await fails(call("POST", "/v1/data/bring", owner(), { spaceId: space, path: FILE, deviceId: id.gpu }), 501, "not_supported");
    await fails(call("POST", "/v1/data/forget", owner(), { spaceId: space, path: FILE }), 501, "not_supported");
    expectFits(await ok(call("GET", `/v1/data?spaceId=${space}`, MAC())), "DataView", "data-moves.json");
  });
});

it("a delete of large files that waited for a yes asks nobody any more, and nothing is deleted", async () => {
  const path = "train/images";
  const { peer } = await mac(before);
  await peer.request({ type: "data.say", changes: [put(path, 0, "p", { spaceId: space, size: GB, kind: "pack", files: 400 })] });
  await withApp((app) => app.data.desk.records.placed(id.gpu, { spaceId: space, path }, 1, manifest("p"), Infinity));
  await peer.request({ type: "data.say", changes: [gone("delete", path, 1, { spaceId: space, kind: "pack" })] });
  const asked = async () => [(await ok(call("GET", "/v1/guards?state=pending", MAC()))).guards.length, (await ok(call("GET", "/v1/status", owner()))).guards.length];
  expect(await asked()).toEqual([1, 1]);
  await hub(undefined);
  expect(await asked()).toEqual([0, 0]);
  expect((await withApp((app) => app.data.desk.records.get(space, path)))!.set.deletedAt).toBeUndefined();
});

describe("a start on another device", () => {
  it("goes to a server and to a computer that know no big files, and no row of theirs is written", async () => {
    await hub(undefined);
    await mac(now);
    for (const [to, { peer }] of [[id.gpu, await gpu(now)], [id.air, await air(now)]] as const) {
      const jobId = newId("job_");
      const said = call("PUT", `/v1/devices/${to}/jobs/${jobId}`, MAC(), order(id.mac, to, jobId, clock.t, { spaceId: space, cwd: "train", command: "make", seq: 1 }));
      const asked = await peer.next("job.start");
      peer.send({ type: "ack", replyTo: asked.id, result: answer(to, asked, "start", clock.t, { state: "runs", jobId, startedAt: clock.t }) });
      expect(saidIn(await ok(said)).result).toMatchObject({ state: "runs", jobId });
    }
    expect(await withApp((app) => app.db.all("SELECT * FROM data_use"))).toEqual([]);
  });

  it("a server of before that asks what it still needs hears: nothing, and starts", async () => {
    await grew();
    await hub(undefined);
    const { welcome } = await gpu(before);
    expect(welcome).not.toHaveProperty("data");
    const seq = await withApp((app) => app.files.nsRow(space)!.head_seq);
    const said = await ok(missing({ token: dep.machine.token }));
    expectFits(said, "DataMissing", "data-moves.json");
    expect(said).toEqual({ files: 0, bytes: 0, seq });
    expect(await ok(missing({ token: dep.machine.token }, `&on=${id.gpu}`))).toEqual({ files: 0, bytes: 0, seq });
    await air(now);
    await fails(missing(AIR(), `&on=${id.gpu}`), 501, "not_supported");
  });
});

describe("a file of which the hub has an older version only", () => {
  it("is named with the machine that has the newer one, in each list, while that machine runs the program of before", async () => {
    const version = await grew();
    await hub(undefined);
    await mac(before);
    const e = await entry();
    expectFits(e, "Entry", "state.json");
    expect(e).toMatchObject({ version, size: 5, data: true, dataOn: "Test MacBook" });
    const { changes } = await ok(call("GET", `/v1/ns/${space}/changes?since=0`, AIR()));
    expect(changes.flatMap((c: Json) => c.items).find((it: Json) => it.path === FILE).entry).toMatchObject({ data: true, dataOn: "Test MacBook" });
    // Its content is there as it was: nothing is empty and nothing is deleted.
    expect(await (await call("GET", `/v1/ns/${space}/file?path=${FILE}`, AIR())).text()).toBe("small");
  });

  it("is an ordinary one as soon as that machine has the program of now, which brings its file by itself", async () => {
    const version = await grew();
    await hub(undefined);
    await mac(now);
    const old = await entry();
    expect(old).not.toHaveProperty("data");
    expect(old).not.toHaveProperty("dataOn");
    await ok(commit(MAC(), [await file(FILE, "what grew on the Mac", MAC(), { version })]));
    expect(await entry()).toMatchObject({ size: 20 });
    // The record is over: also the program of before finds nothing marked any more.
    expect(await holders()).toEqual({});
    await hub("on");
    expect(await entry()).not.toHaveProperty("data");
  });

  it("goes on naming the machine when another one writes on top of the older version", async () => {
    const version = await grew();
    await hub(undefined);
    await mac(before);
    await ok(commit(AIR(), [await file(FILE, "of the Air", AIR(), { version })]));
    expect(await entry()).toMatchObject({ size: 10, data: true, dataOn: "Test MacBook" });
    expect(await holders()).toEqual({ [id.mac]: 1 });
  });

  it("names a machine that was removed, too, until somebody writes the file anew", async () => {
    const version = await grew();
    await hub(undefined);
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${id.mac}`, owner()), 204);
    expect(await entry()).toMatchObject({ data: true, dataOn: "Test MacBook" });
    await ok(commit(AIR(), [await file(FILE, "anew", AIR(), { version })]));
    expect(await entry()).not.toHaveProperty("data");
  });

  it("the page can write and delete it as any other file", async () => {
    const version = await grew();
    await grew("train/second.bin");
    await hub(undefined);
    await ok(commit(owner(), [await file(FILE, "typed", owner(), { version })]));
    await ok(commit(owner(), [{ op: "delete", path: "train/second.bin", base: { any: true } }]));
    expect((await call("GET", `/v1/ns/${space}/entry?path=train/second.bin`, AIR())).status).toBe(404);
  });
});

it("nothing is planned and nothing is sent while that way is asleep", async () => {
  await grew();
  await hub(undefined);
  const { peer } = await mac(before);
  const server = await gpu(before);
  await withApp((app) => app.data.sessionOn({ spaceId: space, cwd: "train" }, app.devices.get(id.gpu)!, clock.t));
  clock.t += 60_000;
  await peer.request({ type: "lease.renew", leases: [] });
  for (const p of [peer, server.peer]) for (const type of ["data.transfer", "data.changed"]) expect(await received(p, type)).toEqual([]);
  expect(await withApp((app) => app.db.all("SELECT * FROM data_use"))).toEqual([]);
});
