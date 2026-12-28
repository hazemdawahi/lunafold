// A big file between two computers (data-moves.md §5.8, stream.md §12.2), through the real hub: who gets its tunnel, what ends
// it, how it goes on after a cut and after a used-up day, and that nothing of it stays in the hub. The computers say and do only
// what a test tells them. Fake clock: no alarm is due by itself.
import { reset, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, afterEach, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS, TUNNEL_SUBPROTOCOL } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { nextUtcMidnight, setClock } from "../src/lib/clock.ts";
import { bootstrap, call, connect, device, fails, key, node, ok, Peer, portReport, received, sleep, tunnel, upgrade, webLogin, type Deployment, type Json, type Web } from "./helpers/client.ts";
import { GB, put } from "./helpers/data.ts";
import { joinComputer } from "./helpers/join.ts";
import { expectFits } from "./helpers/schema.ts";

const MAX = DEFAULTS.tunnelMessageMaxBytes;
const SIZE = 40 * GB;
const NORMAL = { code: 1000, reason: "normal" };
const GONE = { code: 1001, reason: "peer_gone" };
const clock = { t: 0 };
let dep: Deployment;
let web: Web;
let space = "";
/** The Mac starts a command of the project `train` on the PC. The Air is a third computer, gpu a server. */
let mac: Peer, pc: Peer, air: Peer, gpu: Peer;
const ids = { mac: "", pc: "", air: "", gpu: "" };
const tokens = { mac: "", pc: "", air: "", gpu: "" };
type Name = keyof typeof ids;

const withApp = <T>(fn: (app: App, state: DurableObjectState) => T | Promise<T>): Promise<T> =>
  runInDurableObject(env.CONTROL.getByName("control"), (c: Control, state) => fn((c as unknown as { app: App }).app, state)) as Promise<T>;
const big = (path: string, word = "m1") => put(path, 0, word, { spaceId: space, size: SIZE });
const report = (over: Json = {}) => ({
  type: "data.report", reach: [], busy: [], costly: false, transfers: [], ...over,
  disks: [{ spaceIds: [space], free: 900 * GB, total: 1000 * GB, reserve: 50 * GB, promised: 0, trash: 0, yields: 0 }],
});
const acked = async (p: Peer, msg: Json): Promise<Json> => {
  const answer = await p.request(msg);
  expect(answer).toMatchObject({ type: "ack" });
  return answer.result;
};
const moved = (p: Peer, transferId: string, state: string, bytes: number, over: Json = {}) =>
  p.request({ type: "data.moved", transferId, state, pieces: Math.ceil(bytes / 4e6), bytes, left: SIZE - bytes, ...over });
/** The hub plans at most once a second. */
const second = () => void (clock.t += 1001);
/** Both computers are still there after a while, and the hub plans anew. */
const planned = async (later = 0) => {
  clock.t += later;
  for (const p of [mac, pc]) await p.request({ type: "test.probe" });
  second();
  await withApp((app) => app.run(() => app.data.desk.changed()));
};
const starts = (on: Name, by: Name, cwd = "train") => withApp((app) => app.run(() => app.data.startOn(app.devices.get(ids[on])!, ids[by], space, cwd, clock.t, "job")));

/** The next order of a computer, which it takes. */
const order = async (p: Peer): Promise<Json> => {
  const o = await p.next("data.transfer");
  const { v: _v, ts: _ts, id, type: _type, ...msg } = o;
  expectFits(msg, "DataTransferOrder", "data-moves.json");
  p.send({ type: "ack", replyTo: id, result: {} });
  return o;
};
const dials = (me: Name, peer: Name, query = "&for=data") => upgrade(`/v1/ws/tunnel?peer=${ids[peer]}${query}`, { token: tokens[me] }, TUNNEL_SUBPROTOCOL);
const end = (me: Name, peer: Name): Promise<Peer> => connect(`/v1/ws/tunnel?peer=${ids[peer]}&for=data`, { token: tokens[me] }, TUNNEL_SUBPROTOCOL);

/** The file is on its way from the Mac to the PC: both have taken the order and hold their ends. */
async function goes(path = "train/corpus.bin"): Promise<{ id: string; gives: Peer; takes: Peer }> {
  await starts("pc", "mac");
  await acked(mac, { type: "data.say", changes: [big(path)] });
  return runs(path);
}
async function runs(path = "train/corpus.bin"): Promise<{ id: string; gives: Peer; takes: Peer }> {
  const { transfer } = await order(mac);
  expect(transfer).toMatchObject({ from: ids.mac, to: ids.pc, set: { path } });
  const gives = await end("mac", "pc");
  expect((await order(pc)).transfer).toEqual(transfer);
  const takes = await end("pc", "mac");
  for (const side of [gives, takes]) await side.next("tunnel.ready");
  return { id: transfer.transferId, gives, takes };
}
const passes = async (from: Peer, to: Peer, messages = 1): Promise<void> => {
  const bytes = new Uint8Array(MAX);
  for (let i = 0; i < messages; i++) {
    crypto.getRandomValues(bytes.subarray(0, 65_536));
    from.ws.send(bytes);
    const got = new Uint8Array(await to.wait((m) => m instanceof ArrayBuffer, "the bytes"));
    if (got.length !== MAX || got.some((b, n) => b !== bytes[n])) throw new Error("other bytes came");
  }
};

beforeEach(async () => {
  await reset();
  clock.t = nextUtcMidnight(Date.now() + 365 * 86_400_000) + 12 * 3_600_000;
  setClock(() => clock.t);
  const fake = new FakeMachineProvider("fly", "paid");
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  space = dep.space.spaceId;
  web = await webLogin(dep.admin.token);
  Object.assign(tokens, { mac: dep.laptop.token, gpu: dep.machine.token });
  Object.assign(ids, { mac: dep.laptop.device.deviceId, gpu: dep.machine.device.deviceId });
  for (const [name, title] of [["pc", "My-PC"], ["air", "Air"]] as const) {
    const joined = await joinComputer(web, title);
    [tokens[name], ids[name]] = [joined.token, joined.device.deviceId];
  }
  const computer = async (token: string) => (await device(token, "laptop", { capabilities: ["data", "data_relay", "forwards"], paths: { home: "/Users/me", spaces: { [space]: "/Users/me/dev" } } })).peer;
  [mac, pc, air] = [await computer(tokens.mac), await computer(tokens.pc), await computer(tokens.air)];
  gpu = (await device(tokens.gpu, "machine", { capabilities: ["data", "ports"] })).peer;
  const dirs = ["train", "other"].map((path) => ({ op: "mkdir", path, base: { absent: true }, mtimeMs: 1 }));
  await ok(call("POST", `/v1/ns/${space}/commit`, { token: tokens.mac }, { idempotencyKey: key(1), changes: dirs, options: { autoParents: true } }));
  for (const p of [mac, pc, air, gpu]) await acked(p, report());
  second();
});
afterEach(() => {
  for (const p of [mac, pc, air, gpu]) p.close();
});
afterAll(() => {
  setClock(null);
  setProviderFactory(null);
});

describe("a big file between two computers", () => {
  it("goes for a start: the giver hears of it first, and nobody else hears of it at all", async () => {
    await acked(mac, { type: "data.say", changes: [big("train/corpus.bin"), big("other/corpus.bin", "m2")] });
    await planned();
    for (const p of [mac, pc, air]) expect(await received(p, "data.transfer")).toEqual([]); // nothing asks for it
    await starts("pc", "mac");
    const first = await mac.next("data.transfer");
    expect(first).toMatchObject({ relay: true, background: false, transfer: { from: ids.mac, to: ids.pc, set: { path: "train/corpus.bin" } } });
    expect(await received(pc, "data.transfer")).toEqual([]);
    mac.send({ type: "ack", replyTo: first.id, result: {} });
    const { transferId } = (await order(pc)).transfer;
    const [gives, takes] = [await end("mac", "pc"), await end("pc", "mac")];
    for (const side of [gives, takes]) await side.next("tunnel.ready");
    await passes(takes, gives);
    await passes(gives, takes);

    // All of it came: the two close by themselves. The next one of the pair does not lose its tunnel when this one is placed.
    second();
    await moved(pc, transferId, "whole", SIZE);
    for (const side of [gives, takes]) side.close();
    await acked(mac, { type: "data.say", changes: [big("train/more.bin", "m3")] });
    second();
    await planned();
    const next = await runs("train/more.bin");
    await moved(pc, transferId, "placed", SIZE);
    await passes(next.gives, next.takes);
    await moved(pc, next.id, "placed", SIZE);
    for (const side of [next.gives, next.takes]) expect(await side.waitClosed()).toEqual(NORMAL);

    // Neither the other project nor the third computer, nor a computer for itself.
    await planned();
    for (const p of [mac, pc, air, gpu]) expect(await received(p, "data.transfer")).toEqual([]);
  });

  it("brings the result back to the computer that asked, once nothing works there", async () => {
    await starts("pc", "mac");
    second();
    await acked(pc, report({ busy: [{ spaceId: space, root: "train" }] }));
    await acked(pc, { type: "data.say", changes: [big("train/runs/last.pt")] });
    await planned();
    for (const p of [mac, pc, air]) expect(await received(p, "data.transfer")).toEqual([]);
    second();
    await acked(pc, report());
    await planned();
    expect((await order(pc)).transfer).toMatchObject({ from: ids.pc, to: ids.mac, set: { path: "train/runs/last.pt" } });
    expect((await order(mac)).relay).toBe(true);
    expect(await received(air, "data.transfer")).toEqual([]);
  });

  it("takes the next version too, in both directions, when the other computer has the one before", async () => {
    const say = async (p: Peer, path: string, base: number, word: string): Promise<Json> =>
      (await acked(p, { type: "data.say", changes: [{ ...big(path, word), base }] })).answers[0];
    const { id } = await goes("train/data/corpus.bin");
    await moved(pc, id, "placed", SIZE);
    second();
    const data = await say(mac, "train/data/corpus.bin", 1, "m2");
    expect(data.waits, "changed data goes to the computer that trains with it").toBeUndefined();
    expect(data.set.version).toBe(2);
    second();
    await planned();
    const again = await runs("train/data/corpus.bin");
    await moved(pc, again.id, "placed", SIZE);

    // The result of a training, and the one of the next training over it.
    for (const [base, word] of [[0, "r1"], [1, "r2"]] as const) {
      second();
      const result = await say(pc, "train/runs/last.pt", base, word);
      expect(result.waits).toBeUndefined();
      expect(result.set.version).toBe(base + 1);
      second();
      await planned();
      const { transfer } = await order(pc);
      expect(transfer).toMatchObject({ from: ids.pc, to: ids.mac, set: { path: "train/runs/last.pt", version: base + 1 } });
      await order(mac);
      await moved(mac, transfer.transferId, "placed", SIZE);
    }
    // Data that the computer changed that only runs the commands has no way, so its version is nobody's.
    expect((await say(pc, "train/data/corpus.bin", 2, "m3")).waits).toBe("no_path");
  });

  it("goes on at once after a cut that some of it came before, and waits after one that brought nothing", async () => {
    const one = await goes();
    await passes(one.gives, one.takes);
    await moved(pc, one.id, "moving", 0);
    second();
    one.gives.close();
    expect(await one.takes.waitClosed()).toEqual(GONE);
    await moved(pc, one.id, "failed", 8 * GB, { code: "unavailable" });
    second();
    await planned();
    const two = await runs();
    expect(two.id).not.toBe(one.id);
    await moved(pc, two.id, "failed", 0, { code: "unavailable", left: 32 * GB });
    for (const side of [two.gives, two.takes]) expect(await side.waitClosed()).toEqual(NORMAL);
    await planned();
    expect(await received(mac, "data.transfer")).toEqual([]);
    await planned(DEFAULTS.dataRetryMs);
    await runs();
  });

  it("stops on a day that is used up, says until when, and goes on by itself the next day", async () => {
    const one = await goes();
    const midnight = nextUtcMidnight(clock.t);
    await moved(pc, one.id, "moving", 4 * GB);
    await withApp((app) => void Object.assign(app.day, { limit: app.day.used(clock.t) + 8 }));
    for (let i = 0; i < 8; i++) one.gives.ws.send(new Uint8Array(MAX));
    for (const side of [one.gives, one.takes]) expect((await side.waitClosed()).code).toBe(4429);
    await moved(pc, one.id, "failed", 5 * GB, { code: "unavailable" });
    await planned();
    for (const p of [mac, pc]) expect(await received(p, "data.transfer")).toEqual([]);
    const waits = await withApp((app) => app.data.desk.transfers.waits!.filter((w) => w.to === ids.pc));
    expect(waits).toMatchObject([{ path: "train/corpus.bin", to: ids.pc, why: "day", againAt: midnight }]);
    await fails(dials("mac", "pc"), 403, "forbidden");
    clock.t = midnight + 1;
    await withApp((app) => void Object.assign(app.day, { limit: 1e9 }));
    for (const p of [mac, pc]) await p.request({ type: "test.probe" }); // still there
    await runDurableObjectAlarm(env.CONTROL.getByName("control"));
    expect((await order(mac)).transfer.set.path).toBe("train/corpus.bin");
  });

  it("leaves nothing in the hub: no row and no byte for what it passes on", async () => {
    const { id, gives, takes } = await goes();
    await moved(pc, id, "moving", 0);
    const stored = () => withApp((app, state) => ({ rows: app.db.takeRowsWritten(), bytes: state.storage.sql.databaseSize }));
    const { bytes } = await stored();
    await passes(gives, takes, 64); // 16 MiB
    expect(await stored()).toEqual({ rows: 0, bytes });
  });
});

describe("who gets its tunnel", () => {
  it("only the two computers of a transfer, while it runs", async () => {
    await fails(dials("mac", "pc"), 403, "forbidden"); // not told yet
    const { id, gives, takes } = await goes();
    for (const [me, peer] of [["air", "mac"], ["air", "pc"], ["mac", "air"], ["pc", "gpu"], ["gpu", "pc"], ["gpu", "mac"], ["mac", "mac"]] as const) await fails(dials(me, peer), 403, "forbidden");
    await fails(upgrade(`/v1/ws/tunnel?peer=${ids.pc}&for=data`, { token: dep.admin.token }, TUNNEL_SUBPROTOCOL), 403, "forbidden");
    await fails(upgrade(`/v1/ws/tunnel?peer=${ids.pc}&for=data`, { cookie: web.cookie }, TUNNEL_SUBPROTOCOL), 403, "forbidden");
    await fails(dials("mac", "pc", ""), 403, "forbidden"); // two computers never share a port
    await fails(dials("mac", "pc", "&for=ports"), 403, "forbidden");
    await passes(gives, takes);
    await moved(pc, id, "failed", GB, { code: "insufficient_storage" });
    for (const side of [gives, takes]) expect(await side.waitClosed()).toEqual(NORMAL);
    await fails(dials("mac", "pc"), 403, "forbidden");
  });

  it("a removed computer loses it at once, and the other one hears so", async () => {
    const { gives, takes } = await goes();
    await ok(call("DELETE", `/v1/devices/${ids.pc}`, { token: dep.admin.token }), 204);
    expect(await takes.waitClosed()).toEqual({ code: 4401, reason: "unauthorized" });
    expect([NORMAL, GONE]).toContainEqual(await gives.waitClosed());
    await fails(dials("pc", "mac"), 401, "unauthorized");
    await fails(dials("mac", "pc"), 403, "forbidden");
  });

  it("the tunnel of a forwarded port and this one never meet", async () => {
    gpu.send(portReport([node(3000)]));
    await ok(call("POST", "/v1/forwards", { token: tokens.mac }, { port: 3000 }), 201);
    const { gives, takes } = await goes();
    const ports = [await tunnel(tokens.mac, ids.gpu), await tunnel(tokens.gpu, ids.mac)] as const;
    for (const side of ports) await side.next("tunnel.ready");
    await passes(ports[0], ports[1]);
    await passes(gives, takes);
    await sleep(20);
    for (const side of [...ports, gives, takes]) expect(side.messages).toEqual([]);
    gives.close();
    expect(await takes.waitClosed()).toEqual(GONE);
    await passes(ports[1], ports[0]);
  });
});
