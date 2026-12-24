// What a device says of itself, from its socket to a page and to the other devices (files-api.md §12, D-611).
import { afterAll, beforeAll, expect, it } from "vitest";
import example from "../../contracts/examples/stream/DeviceStatusMsg.hardware.json";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, device, ok, viewer, webLogin, type Json } from "./helpers/client.ts";

const clock = { t: Date.now() };
beforeAll(() => setClock(() => clock.t));
afterAll(() => setClock(null));

it("a report is checked, and a page hears of it only when it is news", async () => {
  const dep = await bootstrap("own");
  const web = await webLogin(dep.admin.token);
  const { code } = await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "gpu-box" }), 201);
  const server = await ok(call("POST", "/v1/enroll", {}, { code, appVersion: "0.1.3", os: "linux", arch: "amd64" }), 201);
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
