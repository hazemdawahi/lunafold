// What a device says of itself, from its socket to a page and to the other devices (files-api.md §12, D-611).
import { afterAll, beforeAll, expect, it } from "vitest";
import example from "../../contracts/examples/stream/DeviceStatusMsg.hardware.json";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, device, ok, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() };
let dep: Deployment;
let web: Web;
let server: Json;
beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("own");
  web = await webLogin(dep.admin.token);
  const { code } = await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "gpu-box" }), 201);
  server = await ok(call("POST", "/v1/enroll", {}, { code, appVersion: "0.1.3", os: "linux", arch: "amd64" }), 201);
});
afterAll(() => setClock(null));

it("a report is checked, and a page hears of it only when it is news", async () => {
  const { peer } = await device(server.token, "machine");
  const page = (await viewer(web.cookie, ["status"])).peer;
  const { hardware, agents } = example.status;
  const GIB = 2 ** 30;

  /** How the server stands in both lists that pages and devices read. */
  const shown = async (): Promise<Json> => {
    const { devices } = await ok(call("GET", "/v1/devices", { token: dep.admin.token }));
    const { devices: same, warnings } = await ok(call("GET", "/v1/status", { cookie: web.cookie }));
    const [d, e] = [devices, same].map((list) => list.find((x: Json) => x.deviceId === server.device.deviceId));
    expect(d).toEqual(e);
    return { hardware: d.hardware, free: d.diskFreeBytes, agents: d.agents, warnings: warnings.filter((w: Json) => w.deviceId !== null) };
  };
  /** Sends one report more: what is shown then, and how often the page heard. */
  const report = async (status: Json): Promise<Json> => {
    clock.t += DEFAULTS.deviceStatusMinIntervalMs;
    page.messages.length = 0;
    peer.send({ type: "device.status", status: { sync: { state: "idle", namespaces: [], guards: [] }, agents, diskFreeBytes: null, uptimeS: 5, warnings: [], ...status } });
    await peer.request({ type: "from.a.newer.version" }); // its answer comes after the report was read
    await page.request({ type: "unsubscribe", topics: [] }); // and this one after what the page heard
    return { heard: page.messages.filter((m) => m.type === "status.changed").length, ...(await shown()) };
  };

  const whole = { hardware, free: 100 * GIB, agents, warnings: [] };
  expect(await report({ hardware, diskFreeBytes: 100 * GIB })).toEqual({ heard: 1, ...whole });

  // A minute later nothing is news; after a restart the hardware is not read yet.
  const checked = agents.map((a) => ({ ...a, checkedAt: a.checkedAt + 60_000 }));
  expect(await report({ diskFreeBytes: 99.9 * GIB - ((99.9 * GIB) % 1), agents: checked })).toEqual({ heard: 0, ...whole, agents: checked });

  // Nothing that is wrong costs the rest, the message or anybody else's list.
  expect(await report({ hardware: { cpus: 0 }, diskFreeBytes: "much", agents: [{ agent: 5 }, null], warnings: 5 })).toEqual({ heard: 1, hardware, free: undefined, agents: [], warnings: [] });
  const w = { code: "git_locked", message: "git holds index.lock", details: { path: "demo/.git" } };
  expect(await report({ agents: [], warnings: [{ ...w, deviceId: "dev_other" }, 7] })).toEqual({ heard: 1, hardware, free: undefined, agents: [], warnings: [{ ...w, deviceId: server.device.deviceId }] });

  // A hello says its agents too.
  await device(server.token, "machine", { agents: [{ agent: 5 }, agents[0]] });
  expect((await shown()).agents).toEqual([agents[0]]);
});

it("a page hears that a device went silent, and that it is heard again, at the next report of any device", async () => {
  const laptop = (await device(dep.laptop.token, "laptop")).peer;
  const box = (await device(server.token, "machine")).peer;
  const page = (await viewer(web.cookie, ["status"])).peer;
  /** `from` says once more what it said before, `ms` later: what the page hears of the server then, each time. */
  const heard = async (from: Peer, ms: number): Promise<string[]> => {
    clock.t += ms;
    page.messages.length = 0;
    from.send({ type: "device.status", status: { sync: { state: "idle", namespaces: [], guards: [] }, agents: example.status.agents, diskFreeBytes: null, uptimeS: 5, warnings: [] } });
    await from.request({ type: "from.a.newer.version" });
    await page.request({ type: "unsubscribe", topics: [] });
    return page.messages.filter((m) => m.type === "status.changed").map((m) => m.status.devices.find((d: Json) => d.deviceId === server.device.deviceId).presence);
  };
  for (const p of [laptop, box]) await heard(p, DEFAULTS.deviceStatusMinIntervalMs);
  expect(await heard(laptop, DEFAULTS.deviceStatusMinIntervalMs)).toEqual([]);

  // Its cable is out: its socket stays open, so nothing tells the router. No session waits, so no alarm looks either.
  expect(await heard(laptop, 60_000)).toEqual(["offline"]);
  expect(await heard(laptop, 60_000)).toEqual([]);
  expect(await heard(box, DEFAULTS.deviceStatusMinIntervalMs)).toEqual(["online"]);
  expect(await heard(box, DEFAULTS.deviceStatusMinIntervalMs)).toEqual([]);
});

it("a computer that takes the server's place does not show what the one before was made of", async () => {
  const card = async (): Promise<unknown> => (await ok(call("GET", "/v1/devices", { token: dep.admin.token }))).devices.find((d: Json) => d.deviceId === server.device.deviceId).hardware;
  const enroll = async (): Promise<Json> => {
    const { code } = await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "gpu-box" }), 201);
    return ok(call("POST", "/v1/enroll", {}, { code, appVersion: "0.1.3", os: "linux", arch: "amd64" }), 201);
  };
  expect(await card()).toEqual(example.status.hardware);
  const next = await enroll();
  expect(next.device.deviceId).toBe(server.device.deviceId);
  // Its program may be an older one that never says it.
  const { peer } = await device(next.token, "machine");
  peer.send({ type: "device.status", status: { sync: { state: "idle", namespaces: [], guards: [] }, agents: example.status.agents, diskFreeBytes: null, uptimeS: 5, warnings: [] } });
  await peer.request({ type: "from.a.newer.version" });
  expect(await card()).toBeUndefined();
});

it("many capabilities are kept, not only the first 16 (D-995)", async () => {
  const names = Array.from({ length: DEFAULTS.deviceCapabilitiesMax + 5 }, (_, i) => `part_${i}`);
  await device(dep.laptop.token, "laptop", { capabilities: [...names, "part_0"] });
  const { devices } = await ok(call("GET", "/v1/devices", { token: dep.admin.token }));
  expect(devices.find((x: Json) => x.capabilities.includes("part_1")).capabilities).toEqual(names.slice(0, DEFAULTS.deviceCapabilitiesMax));
});
