// Forwarded ports (stream.md §7.8, §12.1, files-api.md §13.1): the state of a forward and the one list each change sends,
// who may open which port, every refusal, and what a machine may claim. Fake clock; one deployment for the file.
import { evictDurableObject, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, device, fails, node, ok, portReport, received, sleep, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";

const LISTS = "forwards.changed";
const clock = { t: Date.now() };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let laptopId: string;
let machineId: string;
let LAPTOP: Who;
let WEB: Web;
let laptop: Peer;
let machine: Peer;
let page: Peer;

const stub = () => env.CONTROL.getByName("control");
const connectLaptop = async (token = dep.laptop.token, capabilities = ["forwards"]) => (await device(token, "laptop", { capabilities })).peer;
const connectMachine = async (capabilities = ["ports"]) => (await device(dep.machine.token, "machine", { capabilities })).peer;
const open = (who: Who, body: Json) => call("POST", "/v1/forwards", who, body);
const ports = () => ok(call("GET", "/v1/ports", LAPTOP));

/** The machine's next status, as far from the last one as a server keeps them. */
async function report(list: unknown): Promise<void> {
  clock.t += DEFAULTS.deviceStatusMinIntervalMs;
  machine.send(portReport(list));
  await received(machine, "none");
}

/** The laptop says that it listens; the answer. */
const listens = (forwardId: string, localPort: unknown) => laptop.request({ type: "forward.listening", forwardId, localPort });

/** Closes a device's connection and waits until the router has seen it. */
async function leave(peer: Peer, deviceId: string): Promise<void> {
  peer.close();
  for (let i = 0; (await runInDurableObject(stub(), (_c, s) => s.getWebSockets(`device:${deviceId}`).length)) > 0; i++) {
    if (i > 1000) throw new Error("the router still has the connection");
    await sleep(5);
  }
}

/** Both devices got one new list, with this one forward in this state, and the page and `GET /v1/ports` say the same. */
async function changedTo(state: string, localPort: number | null): Promise<void> {
  const want = [expect.objectContaining({ port: 3000, state, localPort })];
  for (const peer of [laptop, machine]) {
    expect((await received(peer, LISTS)).map((m) => m.forwards)).toEqual([want]);
  }
  expect((await received(page, "status.changed")).at(-1)?.status.ports.forwards).toEqual(want);
  expect((await ports()).forwards).toEqual(want);
}

const nothingSent = async (...peers: Peer[]) => {
  for (const peer of peers) expect(await received(peer, LISTS)).toEqual([]);
};

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  laptopId = dep.laptop.device.deviceId;
  machineId = dep.machine.device.deviceId;
  LAPTOP = { token: dep.laptop.token };
  WEB = await webLogin(dep.admin.token);
  page = (await viewer(WEB.cookie, ["status"])).peer;
  laptop = await connectLaptop();
  machine = await connectMachine();
});

afterAll(() => {
  setClock(null);
  setProviderFactory(null);
});

describe("the life of a forward (stream.md §12.1)", () => {
  let forwardId: string;

  it("sends each device its list after the welcome, also when it is empty", async () => {
    for (const peer of [laptop, machine]) expect(await received(peer, LISTS)).toEqual([{ v: 1, ts: clock.t, type: LISTS, forwards: [], pausedUntil: null }]);
  });

  it("goes from waiting to opening to open, and back, with one list for each change", async () => {
    const created = await ok(open(LAPTOP, { port: 3000 }), 201);
    expect(created).toEqual({ forwardId: expect.stringMatching(/^fwd_[0-7][0-9a-hjkmnp-tv-z]{25}$/), machineId, port: 3000, deviceId: laptopId, localPort: null, state: "waiting", createdAt: clock.t });
    forwardId = created.forwardId;
    await changedTo("waiting", null);
    await report([node(3000), node(5432)]);
    await changedTo("opening", null);
    expect((await listens(forwardId, 3001)).type).toBe("ack");
    await changedTo("open", 3001);
    await report([node(3000)]); // another port went: nothing changed for this forward
    await nothingSent(laptop, machine);
    await listens(forwardId, 3002); // the owner started a server of his own on 3001
    await changedTo("open", 3002);
    await report([]);
    await changedTo("waiting", 3002);
  });

  it("is opening when the program is back, never open before the laptop listens again", async () => {
    await report([node(3000)]);
    await changedTo("opening", 3002);
    await listens(forwardId, 3000);
    await changedTo("open", 3000);
  });

  it("waits while the laptop sleeps", async () => {
    await laptop.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
    await changedTo("waiting", 3000);
    await laptop.request({ type: "presence.awake" });
    await changedTo("opening", 3000);
    await listens(forwardId, 3000);
    await changedTo("open", 3000);
  });

  it("stays open while the machine is away for less than the grace, also when the router had not noticed it leave", async () => {
    await leave(machine, machineId);
    machine = await connectMachine();
    expect((await received(machine, LISTS)).map((m) => m.forwards[0].state)).toEqual(["open"]);
    machine = await connectMachine(); // replaces the connection before
    expect((await received(machine, LISTS)).map((m) => m.forwards[0].state)).toEqual(["open"]);
    await nothingSent(laptop);
  });

  it("waits once the grace is over: the router wakes itself for that", async () => {
    await leave(machine, machineId);
    expect(await runInDurableObject(stub(), (_c, s) => s.storage.getAlarm())).toBeLessThanOrEqual(clock.t + DEFAULTS.wsCloseGraceMs);
    clock.t += DEFAULTS.wsCloseGraceMs;
    await runDurableObjectAlarm(stub());
    expect((await laptop.next(LISTS)).forwards).toEqual([expect.objectContaining({ state: "waiting", localPort: 3000 })]);
    expect((await ports()).machines).toEqual([{ deviceId: machineId, name: "cloud", online: false, ports: null }]);

    machine = await connectMachine();
    await changedTo("opening", 3000);
    await listens(forwardId, 3000);
    await changedTo("open", 3000);
  });

  it("asks a laptop that connects again to say so again: what it said ends with its connection", async () => {
    clock.t += 1;
    laptop = await connectLaptop();
    await changedTo("opening", 3000);
    await listens(forwardId, 3000);
    await changedTo("open", 3000);
  });

  it("is still open after a hibernation", async () => {
    await evictDurableObject(stub());
    expect((await ports()).forwards[0]).toMatchObject({ state: "open", localPort: 3000 });
  });

  it("closes no port when the router restarts, which ends every connection at once", async () => {
    await evictDurableObject(stub(), { webSockets: "close" });
    for (const peer of [laptop, machine, page]) await peer.waitClosed();
    clock.t += 1;
    laptop = await connectLaptop();
    // The machine is not back yet, but it may still come: the laptop keeps listening.
    expect((await received(laptop, LISTS)).map((m) => m.forwards)).toEqual([[expect.objectContaining({ forwardId, state: "opening", localPort: 3000 })]]);
    machine = await connectMachine();
    await nothingSent(laptop);
    expect((await received(machine, LISTS)).map((m) => m.forwards[0].state)).toEqual(["opening"]);

    clock.t += DEFAULTS.wsCloseGraceMs; // the time of the first restart is forgotten
    await evictDurableObject(stub(), { webSockets: "close" });
    clock.t += 1;
    laptop = await connectLaptop();
    expect((await received(laptop, LISTS)).at(-1).forwards[0].state).toBe("opening");
    clock.t += DEFAULTS.wsCloseGraceMs - 1;
    await evictDurableObject(stub()); // a router that slept still knows when it noticed, and sends the list once more
    expect((await ports()).forwards[0].state).toBe("opening");
    expect((await received(laptop, LISTS)).map((m) => m.forwards[0].state)).toEqual(["opening"]);
    clock.t += 1;
    await runDurableObjectAlarm(stub());
    expect((await laptop.next(LISTS)).forwards[0].state).toBe("waiting"); // it did not come back
    machine = await connectMachine();
    page = (await viewer(WEB.cookie, ["status"])).peer;
    await received(laptop, LISTS);
    await received(machine, LISTS);
  });

  it("answers not_found for a forward that is gone or another device's, and refuses a port that is none", async () => {
    expect(await listens("fwd_01m6q3w0c8d5kxv2zj7r4t9ynb", 3000)).toMatchObject({ type: "error", code: "not_found" });
    expect(await machine.request({ type: "forward.listening", forwardId, localPort: 3000 })).toMatchObject({ type: "error", code: "not_found" });
    for (const bad of [0, 65536, 30.5, "3000", undefined]) expect(await listens(forwardId, bad)).toMatchObject({ type: "error", code: "invalid_message" });
    await nothingSent(laptop, machine);
  });

  it("is closed by its laptop, and both devices lose it", async () => {
    await ok(call("DELETE", `/v1/forwards/${forwardId}`, LAPTOP), 204);
    for (const peer of [laptop, machine]) expect((await received(peer, LISTS)).map((m) => m.forwards)).toEqual([[]]);
    await fails(call("DELETE", `/v1/forwards/${forwardId}`, LAPTOP), 404, "not_found");
  });
});

describe("who opens which port (files-api.md §13.1, D-529)", () => {
  let second: Json;
  let secondPeer: Peer;

  it("asks a web page for the passkey, since programs of a laptop go to fixed ports by themselves", async () => {
    await fails(open(WEB, { port: 4000 }), 403, "step_up_required");
    await stepUp(WEB);
  });

  it("does not take a laptop that never connected for a present one", async () => {
    second = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Second" }), 201);
    await fails(open(WEB, { port: 4000, deviceId: second.device.deviceId }), 409, "laptop_not_present");
    clock.t += 1000;
    secondPeer = await connectLaptop(second.token);
  });

  it("lets a laptop open for itself only, and gives the forward that exists", async () => {
    const mine = await ok(open(LAPTOP, { port: 4000, deviceId: laptopId, machineId }), 201);
    expect(await ok(open(LAPTOP, { port: 4000 }))).toEqual(mine);
    await fails(open(LAPTOP, { port: 4000, deviceId: second.device.deviceId }), 403, "forbidden");
    const theirs = await ok(open({ token: second.token }, { port: 4000 }), 201);
    expect(theirs).toMatchObject({ deviceId: second.device.deviceId, port: 4000 });
    expect(theirs.forwardId).not.toBe(mine.forwardId);
    // Each laptop is told about its own forwards only, the machine about both.
    expect((await received(secondPeer, LISTS)).at(-1).forwards).toEqual([theirs]);
    expect((await received(laptop, LISTS)).at(-1).forwards).toEqual([mine]);
    expect((await received(machine, LISTS)).at(-1).forwards).toEqual([mine, theirs]);
    await fails(call("DELETE", `/v1/forwards/${theirs.forwardId}`, LAPTOP), 403, "forbidden");
    await fails(call("DELETE", `/v1/forwards/${theirs.forwardId}`, { token: dep.machine.token }), 403, "forbidden");
    await ok(call("DELETE", `/v1/forwards/${theirs.forwardId}`, { token: dep.admin.token }), 204);
    await ok(call("DELETE", `/v1/forwards/${mine.forwardId}`, WEB), 204);
  });

  it("lets the web page open on a present laptop: the primary one, else the one seen last", async () => {
    const third = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Third" }), 201);
    clock.t += 1000;
    const thirdPeer = await connectLaptop(third.token);
    const openedOn = async (body: Json) => {
      const f = await ok(open(WEB, { port: 4001, ...body }), 201);
      await ok(call("DELETE", `/v1/forwards/${f.forwardId}`, WEB), 204);
      return f.deviceId;
    };
    expect(await openedOn({})).toBe(laptopId);
    expect(await openedOn({ deviceId: second.device.deviceId })).toBe(second.device.deviceId);
    await laptop.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
    expect(await openedOn({})).toBe(third.device.deviceId);
    await fails(open(WEB, { port: 4001, deviceId: laptopId }), 409, "laptop_not_present");
    for (const peer of [secondPeer, thirdPeer]) await peer.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
    await fails(open(WEB, { port: 4001 }), 409, "laptop_not_present");
    await laptop.request({ type: "presence.awake" });
    await secondPeer.request({ type: "presence.awake" });
  });

  it("never picks a Windows PC, which opens no port of a server, and says so when it is named", async () => {
    const pc = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "PC" }), 201);
    clock.t += 1000;
    const { peer } = await device(pc.token, "laptop", { os: "windows", capabilities: ["acp"] });
    const asleep = (awake: boolean) => laptop.request(awake ? { type: "presence.awake" } : { type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
    await asleep(false); // the PC is the one seen last now
    const f = await ok(open(WEB, { port: 4002 }), 201);
    expect(f.deviceId).toBe(second.device.deviceId);
    await ok(call("DELETE", `/v1/forwards/${f.forwardId}`, WEB), 204);
    const no = await fails(open(WEB, { port: 4002, deviceId: pc.device.deviceId }), 501, "not_supported");
    expect(no).toMatchObject({ message: "PC is a Windows PC, which opens no port of a server", details: { capability: "forwards" } });
    await asleep(true);
    peer.close();
    await ok(call("DELETE", `/v1/devices/${pc.device.deviceId}`, { token: dep.admin.token }), 204);
  });

  it("refuses a machine, an admin token and nobody at all", async () => {
    await fails(open({ token: dep.machine.token }, { port: 4000 }), 403, "forbidden");
    await fails(open({ token: dep.admin.token }, { port: 4000 }), 403, "forbidden");
    await fails(open({}, { port: 4000 }), 401, "unauthorized");
    for (const who of [LAPTOP, WEB, { token: dep.machine.token }, { token: dep.admin.token }]) await ok(call("GET", "/v1/ports", who));
    await fails(call("GET", "/v1/ports"), 401, "unauthorized");
  });

  it("answers each mistake with its own error", async () => {
    for (const port of [undefined, 0, 65536, 3000.5, "3000", null]) {
      expect((await fails(open(LAPTOP, { port }), 422, "invalid_request")).details.field).toBe("port");
    }
    await fails(open(LAPTOP, { port: 4000, machineId: "dev_01m3f0e8y8fyaaajtar921sh8d" }), 404, "not_found");
    await fails(open(LAPTOP, { port: 4000, machineId: laptopId }), 404, "not_found");
    await fails(open(WEB, { port: 4000, deviceId: machineId }), 404, "not_found");
    await fails(call("DELETE", "/v1/forwards/fwd_01m6q3w0c8d5kxv2zj7r4t9ynb", WEB), 404, "not_found");
  });

  it("stores forwardsMax forwards and refuses one more", async () => {
    const all: string[] = [];
    for (let i = 0; i < DEFAULTS.forwardsMax; i++) all.push((await ok(open(LAPTOP, { port: 10_000 + i }), 201)).forwardId);
    expect((await fails(open(LAPTOP, { port: 9999 }), 413, "too_large")).details).toEqual({ limitName: "forwardsMax", limit: DEFAULTS.forwardsMax });
    await ok(open(LAPTOP, { port: 10_000 })); // the one that exists is no new one
    for (const id of all) await ok(call("DELETE", `/v1/forwards/${id}`, LAPTOP), 204);
  });

  it("deletes a revoked laptop's forwards and tells the machine", async () => {
    await ok(open({ token: second.token }, { port: 4000 }), 201);
    const mine = await ok(open(LAPTOP, { port: 4000 }), 201);
    await received(machine, LISTS);
    await ok(call("DELETE", `/v1/devices/${second.device.deviceId}`, { token: dep.admin.token }), 204);
    expect((await received(machine, LISTS)).map((m) => m.forwards)).toEqual([[mine]]);
    await fails(open(WEB, { port: 4000, deviceId: second.device.deviceId }), 404, "not_found");
  });
});

describe("what a machine says (stream.md §7.8)", () => {
  const spaced = (extra: Json) => ({ port: 3000, program: "node", spaceId: dep.space.spaceId, cwd: "my-app/web", ...extra });
  const listed = async () => (await ports()).machines[0].ports;

  it("is shown with the program and its folder, and says nothing before its first list", async () => {
    await report(undefined);
    expect(await listed()).toBeNull();
    await report([]);
    expect(await listed()).toEqual([]);
    const good = [spaced({}), spaced({ port: 65535, program: "python3.13", cwd: "" }), node(5432)];
    await report(good);
    expect(await listed()).toEqual(good);
    expect((await ok(call("GET", "/v1/status", WEB))).ports.machines[0].ports).toEqual(good);
  });

  it("reaches nobody when it breaks the format: such a port is left out, such a label is unknown", async () => {
    await report([null, 7, "3000", {}, { port: 0 }, { port: 65536 }, { port: "3000" }, { port: 1.5 }]);
    expect(await listed()).toEqual([]);
    for (const program of ["", "a b", "\u001b[31mnode", "x".repeat(33), 5, undefined]) {
      await report([spaced({ program })]);
      expect(await listed()).toEqual([spaced({ program: null })]);
    }
    for (const where of [{ spaceId: null }, { cwd: null }, { spaceId: "spc_x" }, { cwd: "/etc" }, { cwd: "../.." }, { cwd: "a\nb" }, { spaceId: 4, cwd: 4 }]) {
      await report([spaced(where)]);
      expect(await listed()).toEqual([spaced({ spaceId: null, cwd: null })]);
    }
    for (const list of [null, "3000", { 0: node(3000) }]) {
      await report(list);
      expect(await listed()).toBeNull();
    }
  });

  it("is heard however soon after the last status, and a status that says nothing new of the ports is dropped as ever", async () => {
    await report([node(3000)]);
    for (const list of [[node(3000), node(3001)], [node(3001)], []]) { // a slow network can bring them together
      machine.send(portReport(list));
      await received(machine, "none");
      expect(await listed()).toEqual(list);
    }
    const early = portReport([]);
    machine.send({ ...early, status: { ...(early["status"] as Json), diskFreeBytes: 5 } });
    await received(machine, "none");
    const device = (await ok(call("GET", "/v1/devices", LAPTOP))).devices.find((d: Json) => d.deviceId === machineId);
    expect(device.diskFreeBytes ?? null).toBeNull();
  });

  it("is cut at portsListMax", async () => {
    await report(Array.from({ length: DEFAULTS.portsListMax + 5 }, (_, i) => node(1000 + i)));
    expect(await listed()).toHaveLength(DEFAULTS.portsListMax);
  });
});

describe("versions of different ages (stream.md §12, D-529)", () => {
  it("sends an older device nothing, says nothing about an older machine, and names what is missing", async () => {
    clock.t += 1;
    machine = await connectMachine(["acp"]);
    await report([node(3000)]);
    await nothingSent(machine);
    expect((await ports()).machines[0]).toMatchObject({ online: true, ports: null });
    expect((await fails(open(LAPTOP, { port: 5000 }), 501, "not_supported")).details).toEqual({ capability: "ports" });

    machine = await connectMachine();
    laptop = await connectLaptop(dep.laptop.token, []);
    await nothingSent(laptop);
    expect((await fails(open(WEB, { port: 5000, deviceId: laptopId }), 501, "not_supported")).details).toEqual({ capability: "forwards" });
    laptop = await connectLaptop();
  });
});

describe("without its machine", () => {
  it("a laptop loses the forwards of a revoked machine, and none can be opened", async () => {
    await ok(open(LAPTOP, { port: 5001 }), 201);
    await received(laptop, LISTS);
    await ok(call("DELETE", `/v1/devices/${machineId}`, { token: dep.admin.token }), 204);
    expect((await received(laptop, LISTS)).map((m) => m.forwards)).toEqual([[]]);
    await fails(open(LAPTOP, { port: 5001 }), 409, "machine_not_configured");
    expect(await ports()).toEqual({ machines: [], forwards: [], pausedUntil: null });
  });
});
