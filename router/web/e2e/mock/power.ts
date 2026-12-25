import type { Device, MachinePower, MachineStatus, PowerStopRequest, SessionDetail } from "../../src/contract.ts";
import { requireStepUp } from "./auth.ts";
import type { State, WebSessionRec } from "./state.ts";
import { fail, noContent, ok, type ApiReq, type Out } from "./util.ts";

// Stop and Start of the owner's own server in the mock hub (contracts/power.md §14, modes.md §8.1). A tap takes the first
// step, and no clock takes the next one: a test says when the server has gone on (`POST /__mock/power`), so that it can look
// at each step for as long as it likes. Without that call the hub is an older one, whose status has no `power`.

type Tell = (st: State, s: SessionDetail, patch: Partial<SessionDetail>) => void;

const isOff = (p: MachinePower) => p.state === "off" || p.state === "not_started";
/** Nobody works there: it stops, is off, or starts. */
export const powerAway = (st: State): boolean => {
  const p = st.status.machine.power;
  return p !== undefined && p.state !== "on" && p.state !== "not_stopped";
};
/** A pick of the server turns it on (modes.md §8.1). */
export const pickStarts = (st: State, id: unknown): boolean => id === st.status.machine.deviceId && st.status.machine.power !== undefined && isOff(st.status.machine.power);

/** The older fields of a page that does not know `power` (power.md §14). */
const OLDER: Partial<Record<MachinePower["state"], MachineStatus["state"]>> = { stopping: "stopping", off: "stopped", starting: "starting", not_started: "failed" };

const here = (st: State): SessionDetail[] => [...st.sessions.values()].filter((s) => !s.archived && (s.lease?.holderDeviceId ?? s.lastHolderDeviceId) === st.status.machine.deviceId);
const replies = (st: State): string[] => here(st).flatMap((s) => (s.currentTurn !== null && (s.state === "running" || s.state === "awaiting_permission") ? [s.sessionId] : []));

/** What a machine without a word of a test says: AWS, on, and it can be stopped. */
const FIRST = (): MachinePower => ({ state: "on", since: Date.now(), can: { start: false, stop: true, restart: false }, by: ["computer"], provider: "aws", key: "ready" });

const NOW_CAN: Record<MachinePower["state"], MachinePower["can"]> = {
  on: { start: false, stop: true, restart: false },
  stopping: { start: true, stop: true, restart: false },
  off: { start: true, stop: false, restart: false },
  starting: { start: false, stop: true, restart: false },
  not_started: { start: true, stop: false, restart: false },
  not_stopped: { start: false, stop: true, restart: false },
};

/**
 * The server's power from now on: the fields of `patch` over the ones it has; a new `state` begins with nothing of the one
 * before but what the server is. `null` makes the hub an older one again.
 */
export function setPower(st: State, patch: Partial<MachinePower> | null, tell: Tell): void {
  const m = st.status.machine;
  if (patch === null) return void delete m.power;
  const was = m.power ?? FIRST();
  const state = patch.state ?? was.state;
  const { since, provider, key, keyOffer, noPlan, erases, programs, by } = was;
  const same = JSON.parse(JSON.stringify({ since, provider, key, keyOffer, noPlan, erases, programs, by })) as Partial<MachinePower>;
  const p = (state === was.state && m.power ? { ...was, ...patch } : { ...same, since: Date.now(), can: NOW_CAN[state], ...patch, state }) as MachinePower;
  Object.assign(m, { power: p, alwaysOn: p.noPlan !== undefined, state: OLDER[state] ?? "ready", lastError: null, retry: null });
  const server = st.devices.find((d) => d.deviceId === m.deviceId) as Device;
  server.presence = isOff(p) || state === "starting" ? "offline" : "online";
  if (isOff(p)) for (const s of here(st)) if (s.lease !== null || s.runnerDeviceId !== null) tell(st, s, { lease: null, runnerDeviceId: null, lastHolderDeviceId: m.deviceId, ...(s.currentTurn === null ? {} : { state: "paused", pausedReason: "machine_offline", currentTurn: null }) });
}

/** `POST /v1/machines/{id}/…` and `DELETE /v1/devices/{id}/start-key`: what the owner taps. */
export function powerRoutes(st: State, r: ApiReq, ws: WebSessionRec | null, tell: Tell, push: () => void): Out | null {
  const m = st.status.machine;
  if (r.method === "DELETE" && m.power && r.path === `/v1/devices/${m.deviceId}/start-key`) {
    requireStepUp(ws);
    setPower(st, { key: "none", keyOffer: true }, tell);
    push();
    return noContent();
  }
  const at = /^\/v1\/machines\/([^/]+)\/(stop|start|restart|start-key)$/.exec(r.path);
  if (!at || r.method !== "POST") return null;
  const p = m.power;
  if (!p || decodeURIComponent(at[1]!) !== m.deviceId) return fail(404, "not_found");
  const set = (patch: Partial<MachinePower>) => {
    setPower(st, patch, tell);
    push();
    return ok(structuredClone(st.status.machine), 202);
  };
  if (at[2] === "start-key") {
    requireStepUp(ws);
    if (!p.keyOffer) fail(409, "invalid_state", { state: "no_laptop" });
    return set({ keyOffer: undefined, key: "checking" });
  }
  if (at[2] === "start") return startPower(st, ws, set);
  if (at[2] === "restart") {
    if (!p.can.restart) fail(409, "invalid_state", { state: p.state });
    if (p.programs?.length && !(r.body as PowerStopRequest).endPrograms) fail(409, "machine_busy", { programs: p.programs });
    const waitsFor = replies(st);
    return set({ state: "stopping", restarting: true, step: waitsFor.length > 0 ? "reply" : "saving", ...(waitsFor.length > 0 && { waitsFor }) });
  }
  if (p.noPlan) fail(409, "machine_always_on");
  if (p.state === "off") return ok(structuredClone(m), 202);
  if (p.state === "starting") return set({ next: "stop" });
  if (p.step === "going_off") return set({ next: undefined });
  const body = (r.body ?? {}) as PowerStopRequest;
  if (p.state !== "stopping" && p.erases && !body.eraseOK) fail(409, "would_erase", { erases: p.erases });
  if (p.state !== "stopping" && p.programs?.length && !body.endPrograms) fail(409, "machine_busy", { programs: p.programs });
  const waitsFor = replies(st);
  if (waitsFor.length > 0 && !body.now) return set({ state: "stopping", step: "reply", waitsFor });
  return set({ state: "stopping", step: "saving", waitsFor: undefined, left: { files: 214, bytes: 9_000_000 } });
}

/** The owner's Start, also by a pick: with the unlock where it turns the server on. */
export function startPower<T>(st: State, ws: WebSessionRec | null, set: (patch: Partial<MachinePower>) => T): T {
  const p = st.status.machine.power!;
  if (p.state === "stopping") return set(p.step === "going_off" ? { next: "start" } : { state: "on" });
  if (p.state === "starting") return set({ next: undefined });
  requireStepUp(ws);
  if (!p.can.start) fail(409, "invalid_state", { state: "no_way" });
  return set({ state: "starting" });
}
