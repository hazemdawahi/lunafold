// What waits on the computers for room or for the next free day, as the status shows it (files-api.md §14.1, D-810): the
// one with the most, never a sum of two, until that computer says that nothing waits or is removed.
import { evictDurableObject, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, expect, it } from "vitest";
import type { App } from "../src/control/app.ts";
import { takeReport } from "../src/control/reports.ts";
import { bootstrap, call, device, ok, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

let dep: Deployment;
let web: Web;
let second: { id: string; token: string };
const peers: Peer[] = [];

const report = (waiting: Json[]) => ({
  sync: { state: "syncing", namespaces: waiting.map((w, i) => ({ namespace: `spc_${i}`, appliedSeq: 1, pendingUploads: 1, pendingDownloads: 0, lastError: null, ...(w === null ? {} : { waiting: w }) })), guards: [] },
  agents: [], diskFreeBytes: 1_000_000_000_000, uptimeS: 60, warnings: [],
});
const shown = async () => (await ok(call("GET", "/v1/status", { cookie: web.cookie }))).storage.waiting as Json;
/** Says it until the hub has read it: a status has no answer, and one that comes too soon after another is not read. */
async function says(id: string, peer: Peer, waiting: Json): Promise<void> {
  const read = () => {
    peer.send({ type: "device.status", status: report([waiting]) });
    return runInDurableObject(env.CONTROL.getByName("control"), (c) => (c as unknown as { app: App }).app.devices.active().find((d) => d.deviceId === id)?.report?.waiting);
  };
  await expect.poll(read, { timeout: 30_000, interval: 500 }).toEqual(kept(waiting));
}
const kept = (...waiting: Json[]) => takeReport(report(waiting)).waiting;

beforeAll(async () => {
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  const made = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "My PC" }), 201);
  second = { id: made.device.deviceId, token: made.token };
});
afterAll(() => peers.forEach((p) => p.close()));

it("counts all namespaces of one computer together, and room stands before the day", () => {
  expect(kept()).toBeUndefined();
  expect(kept(null, null)).toBeUndefined();
  expect(kept({ bytes: 5, files: 2, for: "room" }, null, { bytes: 7, files: 1, for: "room" })).toEqual({ bytes: 12, files: 3, for: "room" });
  expect(kept({ bytes: 5, files: 2, for: "day", until: 2000 }, { bytes: 7, files: 1, for: "day", until: 3000 })).toEqual({ bytes: 12, files: 3, for: "day", until: 3000 });
  for (const both of [[{ bytes: 5, files: 2, for: "day", until: 2000 }, { bytes: 7, files: 1, for: "room" }], [{ bytes: 7, files: 1, for: "room" }, { bytes: 5, files: 2, for: "day", until: 2000 }]]) {
    expect(kept(...both)).toEqual({ bytes: 12, files: 3, for: "room" });
  }
});

it("leaves out what is wrong, and what says that nothing waits", () => {
  const good = { bytes: 5, files: 2, for: "room" };
  for (const bad of [{ ...good, bytes: -1 }, { ...good, bytes: "5" }, { ...good, files: 1.5 }, { ...good, for: "money" }, { bytes: 5, files: 2 }, "much", 7, [], { bytes: 0, files: 0, for: "room" }]) {
    expect(kept(bad), JSON.stringify(bad)).toBeUndefined();
    expect(kept(bad, good), JSON.stringify(bad)).toEqual(good);
  }
  expect(kept({ ...good, until: 5, more: "x" })).toEqual(good);
  for (const sync of [null, 5, {}, { namespaces: "x" }, { namespaces: [null, 3] }]) expect(takeReport({ sync }).waiting).toBeUndefined();
});

it("names what waits, the first of all folders together, and counts the others", () => {
  const one = { bytes: 5, files: 2, for: "room", names: ["video", ""], more: 3 };
  expect(kept(one)).toEqual(one);
  expect(kept(one, null, { bytes: 1, files: 1, for: "room", names: ["demo"] })).toEqual({ bytes: 6, files: 3, for: "room", names: ["video", "", "demo"], more: 3 });
  const many = Array.from({ length: 30 }, (_, i) => `p${i}`);
  expect(kept({ ...one, names: many })).toEqual({ ...one, names: many.slice(0, 20), more: 3 });
  expect(kept({ ...one, names: many.slice(0, 15) }, { ...one, names: many.slice(15) })).toEqual({ ...one, bytes: 10, files: 4, names: many.slice(0, 20), more: 16 });
  expect(kept({ ...one, names: [5, "demo", null, "x".repeat(2000)], more: -1 })).toEqual({ bytes: 5, files: 2, for: "room", names: ["demo"] });
});

it("shows the computer on which most waits, tells the pages, and forgets it when nothing waits or it is removed", async () => {
  expect(await shown()).toBeUndefined();
  const mac = (await device(dep.laptop.token, "laptop")).peer;
  const pc = (await device(second.token, "laptop")).peer;
  const page = (await viewer(web.cookie, ["status"])).peer;
  peers.push(mac, pc, page);
  const macId = dep.laptop.device.deviceId as string;

  await says(macId, mac, { bytes: 5_000_000_000, files: 40_000, for: "room" });
  expect(await shown()).toEqual({ bytes: 5_000_000_000, files: 40_000, for: "room", deviceId: macId });
  let told: Json;
  do told = await page.next("status.changed");
  while (told.status.storage?.waiting === undefined);
  expect(told.status.storage.waiting.deviceId).toBe(macId);
  // The same folder on two computers waits twice, and needs the room once.
  await says(second.id, pc, { bytes: 4_000_000_000, files: 50_000, for: "room" });
  await says(second.id, pc, { bytes: 4_500_000_000, files: 50_000, for: "day", until: 5000 });
  expect((await shown()).bytes).toBe(5_000_000_000);
  await says(macId, mac, { bytes: 4_400_000_000, files: 30_000, for: "room" });
  expect(await shown()).toEqual({ bytes: 4_500_000_000, files: 50_000, for: "day", until: 5000, deviceId: second.id });
  // The names are for the owner's page. Another device hears how much.
  await says(macId, mac, { bytes: 4_600_000_000, files: 3, for: "room", names: ["secret-plan"], more: 1 });
  expect(await shown()).toEqual({ bytes: 4_600_000_000, files: 3, for: "room", names: ["secret-plan"], more: 1, deviceId: macId });
  const others = await ok(call("GET", "/v1/status", { token: second.token }));
  expect(others.storage.waiting).toEqual({ bytes: 4_600_000_000, files: 3, for: "room", deviceId: macId });
  expect(JSON.stringify(others)).not.toContain("secret-plan");
  await says(macId, mac, { bytes: 4_400_000_000, files: 30_000, for: "room" });

  // Its last word stays while it sleeps, also when the hub starts anew.
  pc.close();
  mac.close();
  await evictDurableObject(env.CONTROL.getByName("control"));
  expect((await shown()).deviceId).toBe(second.id);

  await stepUp(web);
  await ok(call("DELETE", `/v1/devices/${second.id}`, { cookie: web.cookie }), 204);
  expect((await shown()).deviceId).toBe(macId);
  const again = (await device(dep.laptop.token, "laptop")).peer;
  peers.push(again);
  await says(macId, again, null);
  expect(await shown()).toBeUndefined();
});
