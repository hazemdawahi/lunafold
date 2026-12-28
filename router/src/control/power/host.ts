// The rest of the router as the orders of a stop and a start see it (power.md §10 to §14), and what they tell it.
import { DEFAULTS, type DeviceId, type GpuReport, type MachineStatus, type PowerReport } from "../../../../contracts/ts/src/index.ts";
import { now } from "../../lib/clock.ts";
import { newId } from "../../lib/ids.ts";
import type { App } from "../app.ts";
import type { StoredDevice } from "../devices.ts";
import { notFound, type Req } from "../http.ts";
import type { PowerHost } from "./orders.ts";

/** The capability of a device that knows the messages of a stop and a start (stream.md §5). */
const POWER = "power";

/** The servers are the owner's own, also in a hub that was set up without one (D-631), and no provider's machine. */
export const takesServers = (app: App): boolean => ["own", "none"].includes(app.env.LUNAFOLD_MACHINE_PROVIDER);

/** The own servers that are there, the oldest first. Each has its own state, set-up, stop and start (modes.md §8, D-614). */
export const ownServers = (app: App): StoredDevice[] => (takesServers(app) ? app.devices.servers() : []);

export const isOwnServer = (app: App, id: DeviceId): boolean => serverOf(app, id) !== null;
const serverOf = (app: App, id: DeviceId): StoredDevice | null => ownServers(app).find((d) => d.deviceId === id) ?? null;

/** What the server said last, also while it is off. A server without the capability stays always on. */
function reportOf(app: App, id: DeviceId): PowerReport | null {
  const d = serverOf(app, id);
  const power = d?.capabilities.includes(POWER) === true ? d.report?.power : undefined;
  return power === undefined || (power.plan !== undefined && power.plan.machineId !== id) ? null : power;
}

const gpuOf = (app: App, id: DeviceId): GpuReport | null => serverOf(app, id)?.report?.gpu ?? null;

const laptops = (app: App): StoredDevice[] => app.devices.active().filter((d) => d.kind === "laptop" && d.capabilities.includes(POWER));

/**
 * It has a connection that is heard. The platform can keep one open for hours after its server lost its power (stream.md
 * §3), and `onClose` still lists the one that closes.
 */
function talks(app: App, id: DeviceId): boolean {
  const d = app.devices.get(id);
  return d !== null && d.closedAt === null && app.hub.online(id, null, now());
}

export function powerHost(app: App): PowerHost {
  return {
    now,
    load: (id) => app.db.one<{ data: string }>("SELECT data FROM power WHERE id = ?", id)?.data ?? null,
    store: (id, record) => {
      if (record === null) app.db.run("DELETE FROM power WHERE id = ?", id);
      else app.db.run("INSERT INTO power (id, data) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data", id, record);
    },
    ids: () => app.db.all<{ id: DeviceId }>("SELECT id FROM power").map((r) => r.id),
    report: (id) => reportOf(app, id),
    gpu: (id) => gpuOf(app, id),
    connected: (id) => talks(app, id),
    online: (id) => talks(app, id) || app.hub.online(id, app.devices.get(id)?.closedAt ?? null, now()),
    bootId: (id) => app.devices.get(id)?.bootId ?? null,
    // The new agent of a change under the name of the session that a person sees until it has answered (handoff.md §13).
    busy: (id) => app.sessions.store.list().filter((s) => s.lease?.holderDeviceId === id && app.sessions.works(s)).map((s) => s.changeOf ?? s.sessionId),
    computers: () => laptops(app).map((d) => ({ deviceId: d.deviceId, awake: d.awake && talks(app, d.deviceId), powers: d.report?.powers ?? [] })),
    // Never `hub.push`: the orders send again by themselves, and the outbox would bring an old one.
    send: (id, m) => app.devices.get(id)?.capabilities.includes(POWER) === true && app.hub.toDevice(id, { ...m, id: newId("msg_") }),
    key: (id) => app.startKeys.view(id),
    keyRights: () => app.startKeys.usable(),
    runKey: (plan, action, eraseOK) => app.startKeys.run(plan, action, now(), eraseOK),
    // No request follows the provider's answer, and the pages and the alarm need the end of one.
    waitUntil: (p) => app.waitUntil(p.finally(() => app.afterEntry(now()))),
    changed: () => app.powerChanged(),
  };
}

/** `machine.plans` to every laptop, or to one (power.md §10.1). */
export function sendPlans(app: App, to?: DeviceId): void {
  const servers = ownServers(app).flatMap((d) => {
    const plan = reportOf(app, d.deviceId)?.plan;
    return plan === undefined ? [] : [{ name: d.name, plan }];
  });
  for (const { deviceId } of laptops(app)) {
    if (to !== undefined && deviceId !== to) continue;
    // One that enrolled again is still his, and says soon which server it is now.
    const removed = app.orders.removed(deviceId).filter((id) => app.devices.get(id)?.revokedAt != null).slice(0, DEFAULTS.powerPlansMax);
    app.hub.toDevice(deviceId, { type: "machine.plans", servers, ...(removed.length > 0 && { removed }) });
  }
}

/** The router forgets the start key of a server, and a laptop deletes it at the provider (power.md §8.6). */
export function forgetKey(app: App, id: DeviceId, at: number): void {
  // A server that could not read what it is names no plan, and the laptop that made the key still has it.
  const plans = [app.devices.get(id)?.report?.power, ...laptops(app).flatMap((d) => d.report?.powers ?? []).filter((p) => p.machineId === id)];
  const had = app.startKeys.view(id).state !== "none";
  app.startKeys.remove(id, at);
  app.orders.keyForgotten(id, had ? plans.find((p) => p?.planHash !== undefined)?.planHash : undefined);
}

/** The server is nobody's from now on, or another one: its stop or start ends without another order (power.md §11.1). */
export function forgetServer(app: App, id: DeviceId, at: number): void {
  forgetKey(app, id, at);
  app.orders.remove(id);
}

/** The status of the server that a route names. */
export function machineStatusOf(req: Req, id: string): MachineStatus {
  const { app, at } = req;
  // A provider's machine is asked for by its id too, and has the state that the hub keeps for it.
  if (!takesServers(app) && app.devices.machine()?.deviceId === id) return app.machine.view(at);
  return app.machine.view(at, serverOf(app, id) ?? notFound("no such machine"));
}
