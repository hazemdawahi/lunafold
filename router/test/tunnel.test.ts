// The tunnel of two devices (stream.md §12.2): who gets one, what passes, and everything that ends it. Fake clock; one
// deployment for the file, on the Paid plan (daycount.test.ts has the Free plan's day).
import { evictDurableObject, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS, TUNNEL_SUBPROTOCOL } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import type { Env } from "../src/env.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, connect, device, fails, instanceId, node, ok, Peer, portReport, received, sleep, tunnel, upgrade, webLogin, type Deployment, type Json, type Who } from "./helpers/client.ts";

const LISTS = "forwards.changed";
const MAX = DEFAULTS.tunnelMessageMaxBytes;
const GONE = { code: 1001, reason: "peer_gone" };
const clock = { t: Date.now() };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let laptopId: string;
let machineId: string;
let forwardId: string;
let laptop: Peer;
let machine: Peer;

const stub = () => env.CONTROL.getByName("control");
const inside = <T>(fn: (app: App, state: DurableObjectState) => T | Promise<T>): Promise<T> =>
  runInDurableObject(stub(), (control: Control, state) => fn((control as unknown as { app: App }).app, state));
const connectLaptop = async () => (await device(dep.laptop.token, "laptop", { capabilities: ["forwards"] })).peer;
const connectMachine = async () => (await device(dep.machine.token, "machine", { capabilities: ["ports"] })).peer;
const laptopEnd = () => tunnel(dep.laptop.token, machineId);
const machineEnd = () => tunnel(dep.machine.token, laptopId);
const openPort = async (who: Who, port: number): Promise<string> => (await ok(call("POST", "/v1/forwards", who, { port }), 201)).forwardId;

/** Both ends of a new tunnel, ready to send. */
async function joined(): Promise<[Peer, Peer]> {
  const ends: [Peer, Peer] = [await laptopEnd(), await machineEnd()];
  for (const end of ends) await end.next("tunnel.ready");
  return ends;
}

/** The laptop's end, which reads nothing until it is accepted. */
async function deafLaptopEnd(): Promise<WebSocket> {
  const res = await upgrade(`/v1/ws/tunnel?peer=${machineId}`, { token: dep.laptop.token }, TUNNEL_SUBPROTOCOL);
  expect(res.status).toBe(101);
  return res.webSocket!;
}

/**
 * The router hears of no closed connection until the returned function is called, as when the network lost the other
 * end's answer.
 */
async function holdCloses(): Promise<() => Promise<void>> {
  const held: (() => Promise<void>)[] = [];
  await inside((app) => {
    const { wsClose } = app;
    app.wsClose = (socket, code) => new Promise((done, fail) => void held.push(() => wsClose.call(app, socket, code).then(done, fail)));
  });
  return () =>
    inside(async (app) => {
      delete (app as Partial<App>).wsClose;
      for (const close of held) await close();
    });
}

async function until(cond: () => Promise<boolean>, what: string): Promise<void> {
  for (let i = 0; !(await cond()); i++) {
    if (i > 1000) throw new Error(`timed out: ${what}`);
    await sleep(5);
  }
}

const isBinary = (m: Json) => m instanceof ArrayBuffer;
const binaries = (peer: Peer): ArrayBuffer[] => peer.messages.filter(isBinary);

function random(size: number): Uint8Array {
  const out = new Uint8Array(size);
  for (let i = 0; i < size; i += 65_536) crypto.getRandomValues(out.subarray(i, i + 65_536));
  return out;
}

/** Sends both ways at once; every message arrives once, whole, unchanged and in order, and none comes back. */
async function exchange([a, b]: [Peer, Peer]): Promise<void> {
  const [up, down] = [
    [1, 0, 1000, MAX, 37].map(random),
    [MAX, 5, 65_536, 1, 9000].map(random),
  ];
  for (let i = 0; i < up.length; i++) {
    a.ws.send(up[i]!);
    b.ws.send(down[i]!);
  }
  for (const [peer, sent] of [[b, up], [a, down]] as const) {
    for (const bytes of sent) expect(await sha256Hex(new Uint8Array(await peer.wait(isBinary, "a binary message")))).toBe(await sha256Hex(bytes));
  }
  expect([...binaries(a), ...binaries(b)]).toEqual([]);
}

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  laptopId = dep.laptop.device.deviceId;
  machineId = dep.machine.device.deviceId;
  laptop = await connectLaptop();
  machine = await connectMachine();
  machine.send(portReport([node(3000)]));
  forwardId = await openPort({ token: dep.laptop.token }, 3000);
});

beforeEach(() => {
  clock.t += 1; // a connection is told from the one before by the time it was opened
});

afterAll(() => {
  setClock(null);
  setProviderFactory(null);
});

describe("the relay", () => {
  it("passes bytes unchanged both ways, also after the object hibernated between two messages", async () => {
    const ends = await joined();
    await exchange(ends);
    for (const peer of [laptop, machine]) await received(peer, LISTS);
    await evictDurableObject(stub());
    await exchange(ends);
    // A message does not run what ends every other entry: there each device would get its list again.
    expect([...laptop.messages, ...machine.messages]).toEqual([]);
  });

  it("lets a side wait for the other one, however long that takes", async () => {
    const first = await machineEnd();
    await evictDurableObject(stub());
    expect(first.messages).toEqual([]);
    const second = await laptopEnd();
    for (const end of [first, second]) await end.next("tunnel.ready");
    await exchange([second, first]);
  });

  it("writes no row for a message, and none for the day on the Paid plan", async () => {
    const ends = await joined();
    const { written, row } = await inside(async (app) => ({ written: app.db.takeRowsWritten(), row: app.db.getMeta("tunnel_messages") }));
    expect(row).toBeNull();
    void written;
    await exchange(ends);
    expect(await inside((app) => [app.db.takeRowsWritten(), app.day.pausedUntil(clock.t)])).toEqual([0, null]);
  });
});

describe("who gets a tunnel: refused before the upgrade, in this order", () => {
  const ask = (who: Who, peer = machineId, protocol = TUNNEL_SUBPROTOCOL) => upgrade(`/v1/ws/tunnel?peer=${peer}`, who, protocol);

  it("needs an upgrade, the subprotocol, a device's token, a forward, and the device's own connection", async () => {
    const web = await webLogin(dep.admin.token);
    const other = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Other" }), 201);
    await fails(call("GET", "/v1/ws/tunnel?peer=dev_x"), 426, "upgrade_required");
    await fails(ask({}, "dev_x", "lunafold.v1"), 400, "unsupported_version");
    await fails(ask({}, "dev_x"), 401, "unauthorized");
    await fails(ask({ cookie: web.cookie }), 403, "forbidden");
    await fails(ask({ token: dep.admin.token }), 403, "forbidden");
    // The other laptop is not connected either: the missing forward is what it hears about.
    for (const peer of [machineId, laptopId, "dev_x", ""]) await fails(ask({ token: other.token }, peer), 403, "forbidden");
    await fails(ask({ token: dep.laptop.token }, laptopId), 403, "forbidden");

    const { peer } = await device(other.token, "laptop", { capabilities: ["forwards"] });
    await openPort({ token: other.token }, 3000);
    peer.close();
    await until(() => inside((app) => !app.hub.connected(other.device.deviceId)), "the end of the connection");
    await fails(ask({ token: other.token }), 409, "invalid_state");

    await ok(call("DELETE", `/v1/devices/${other.device.deviceId}`, { token: dep.admin.token }), 204);
    await fails(ask({ token: other.token }), 401, "unauthorized");
  });
});

describe("what closes a tunnel", () => {
  it.each([
    ["a text message", () => "hello", 4000, "invalid_message"],
    ["one byte over the limit", () => new Uint8Array(MAX + 1), 1009, "too_big"],
  ])("%s: the sender gets the code, the other side 1001", async (_what, message, code, reason) => {
    for (const from of [0, 1]) {
      const ends = await joined();
      const [sender, other] = [ends[from]!, ends[1 - from]!];
      sender.ws.send(message());
      // Already on their way when the router closes: nobody gets them.
      sender.ws.send(new Uint8Array(1));
      sender.ws.send(new Uint8Array(2));
      expect(await sender.waitClosed()).toEqual({ code, reason });
      expect(await other.waitClosed()).toEqual(GONE);
      expect(binaries(other)).toEqual([]);
    }
  });

  it("a binary message before tunnel.ready", async () => {
    const end = await laptopEnd();
    end.ws.send(new Uint8Array(1));
    expect(await end.waitClosed()).toEqual({ code: 4000, reason: "invalid_message" });
  });

  it("more than tunnelMessagesPerSecondMax, measured over 10 s", async () => {
    const [l, m] = await joined();
    const burst = DEFAULTS.tunnelMessagesPerSecondMax * 10;
    for (let round = 0; round < 2; round++) {
      for (let i = 0; i < burst; i++) m.ws.send(new Uint8Array(1));
      await until(async () => binaries(l).length === burst, "the whole burst");
      l.messages.splice(0);
      clock.t += 10_000 * (1 - round);
    }
    m.ws.send(new Uint8Array(1));
    expect(await m.waitClosed()).toEqual({ code: 4429, reason: "rate_limited" });
    expect(await l.waitClosed()).toEqual(GONE);
    expect(binaries(l)).toEqual([]);
  });

  it("a side that does not read, once more waits for it than its streams can hold", async () => {
    const deaf = await deafLaptopEnd();
    const m = await machineEnd();
    await m.next("tunnel.ready");
    const waiting = () => inside((_app, s) => s.getWebSockets(`tdev:${laptopId}`).find((ws) => ws.readyState === WebSocket.OPEN)?.bufferedAmount ?? 0);
    const full = new Uint8Array(MAX);
    const room = DEFAULTS.tunnelBufferBytes;
    for (let n = 0; n < room; n += MAX) m.ws.send(full);
    await until(async () => (await waiting()) >= room, "all that the streams can hold");
    expect(m.closed).toBeNull();
    m.ws.send(full);
    expect(await m.waitClosed()).toEqual({ code: 4429, reason: "rate_limited" });
    deaf.accept();
    expect(await new Peer(deaf).waitClosed()).toEqual(GONE);
  });

  it("the other side's leaving", async () => {
    for (const leaves of [0, 1]) {
      const ends = await joined();
      ends[leaves]!.close();
      expect(await ends[1 - leaves]!.waitClosed()).toEqual(GONE);
    }
  });

  it("a newer socket of the same side; the late end of the old ones does the new tunnel no harm", async () => {
    const [l1, m1] = await joined();
    const release = await holdCloses();
    const l2 = await laptopEnd();
    expect(await l1.waitClosed()).toEqual({ code: 4409, reason: "replaced" });
    expect(await m1.waitClosed()).toEqual(GONE);
    const m2 = await machineEnd();
    for (const end of [l2, m2]) await end.next("tunnel.ready");
    await release();
    await exchange([l2, m2]);
  });

  it("never joins a new socket to a side that was joined to another one", async () => {
    const [l1, m1] = await joined();
    const release = await holdCloses();
    l1.close(); // the router has not heard of it when the laptop is back
    await until(() => inside((_app, s) => s.getWebSockets(`tdev:${laptopId}`).every((ws) => ws.readyState !== WebSocket.OPEN)), "the laptop's close");
    const l2 = await laptopEnd();
    expect(await m1.waitClosed()).toEqual(GONE);
    expect([...l2.messages, ...m1.messages]).toEqual([]);
    const m2 = await machineEnd();
    for (const end of [l2, m2]) await end.next("tunnel.ready");
    await release();
    await exchange([l2, m2]);
  });

  it("the end of a device's own connection, when it leaves and when it is replaced", async () => {
    const [l1, m1] = await joined();
    machine.close();
    expect(await m1.waitClosed()).toEqual({ code: 1001, reason: "going_away" });
    expect(await l1.waitClosed()).toEqual(GONE);
    machine = await connectMachine();

    const [l2, m2] = await joined();
    const release = await holdCloses();
    const before = laptop;
    laptop = await connectLaptop();
    expect((await before.waitClosed()).code).toBe(4409);
    expect(await l2.waitClosed()).toEqual({ code: 1001, reason: "going_away" });
    expect(await m2.waitClosed()).toEqual(GONE);
    const next = await joined();
    await release(); // the end of the laptop's old connection takes nothing from the new one
    await exchange(next);
  });

  it("no hello of a copied server: it ends no connection of the first one", async () => {
    const system = (letter: string) => ({ capabilities: ["ports"], bootId: letter.repeat(32) });
    machine = (await device(dep.machine.token, "machine", system("a"))).peer;
    const ends = await joined();
    const copy = await connect("/v1/ws/device", { token: dep.machine.token });
    const hello = { type: "hello", role: "machine", instanceId: instanceId(), appVersion: "0.1.0", os: "linux", arch: "arm64", agents: [], ...system("b") };
    expect(await copy.request(hello)).toMatchObject({ type: "error", code: "unavailable" });
    await exchange(ends);
    copy.close();
  });

  it("the last forward between the two", async () => {
    const ends = await joined();
    const second = await openPort({ token: dep.laptop.token }, 8000);
    await ok(call("DELETE", `/v1/forwards/${forwardId}`, { token: dep.laptop.token }), 204);
    await exchange(ends);
    await ok(call("DELETE", `/v1/forwards/${second}`, { token: dep.laptop.token }), 204);
    for (const end of ends) expect(await end.waitClosed()).toEqual({ code: 1000, reason: "normal" });
    forwardId = await openPort({ token: dep.laptop.token }, 3000);
  });

  it("the revocation of a device, and nothing of another laptop's", async () => {
    const lost = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Lost" }), 201);
    const lostId = lost.device.deviceId as string;
    await device(lost.token, "laptop", { capabilities: ["forwards"] });
    await openPort({ token: lost.token }, 3000);
    const theirs = [await tunnel(lost.token, machineId), await tunnel(dep.machine.token, lostId)] as const;
    for (const end of theirs) await end.next("tunnel.ready");
    const mine = await joined();
    await ok(call("DELETE", `/v1/devices/${lostId}`, { token: dep.admin.token }), 204);
    expect(await theirs[0].waitClosed()).toEqual({ code: 4401, reason: "unauthorized" });
    expect(await theirs[1].waitClosed()).toEqual(GONE);
    await exchange(mine);
  });

  it("a recovery, which deletes the forwards too", async () => {
    const ends = await joined();
    const token = "lfb_" + "tunnel-recovery-".padEnd(43, "0");
    const hash = await sha256Hex(token);
    await inside((app) => void Object.assign(app, { env: { ...app.env, LUNAFOLD_BOOTSTRAP_SHA256: hash } as Env }));
    const recovered = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: { name: "Mac", appVersion: "0.1.0", os: "darwin", arch: "arm64" } }), 201);
    for (const end of ends) expect(await end.waitClosed()).toEqual({ code: 4401, reason: "unauthorized" });
    await fails(upgrade(`/v1/ws/tunnel?peer=${machineId}`, { token: dep.laptop.token }, TUNNEL_SUBPROTOCOL), 401, "unauthorized");
    expect((await ok(call("GET", "/v1/ports", { token: recovered.laptop.token }))).forwards).toEqual([]);
  });
});
