import type { AgentAuthStatus, Device, SessionDetail } from "../../src/contract.ts";
import { powerAway } from "./power.ts";
import type { State } from "./state.ts";
import { configOptions, MODELS } from "./story.ts";

// Where a session of the mock hub runs, and with which model: on the machine that its request names (`deviceId`), else
// where the stored mode says (modes.md §1), and an open one goes where the owner says (`run-on`, §4.1). Nothing goes
// anywhere by itself: a request whose machine is away waits for it.
// After POST /__mock/models it is a newer hub that says which models each agent has, and starts a session with the one
// the owner names (`modelId`). No Node here, and every machine comes from the state.

/** What such a hub says of an agent on a machine: the models it can start with there. */
type Offering = AgentAuthStatus & { models?: Array<{ id: string; name: string; description?: string }> };

/** Each agent that is signed in on a machine says which models it has there; `false` takes them away. */
export function offerModels(st: State, models = true): void {
  const checkedAt = Date.now();
  const claude = { agent: "claude", kind: "subscription", method: null, ok: true, cliVersion: null, adapterVersion: null, credentialSetAt: null, loginExpiresAt: null, warnings: [], checkedAt } as unknown as AgentAuthStatus;
  for (const d of st.devices) {
    if (models && !d.agents.some((a) => a.ok) && d.presence === "online") d.agents = [claude];
    for (const a of d.agents as Offering[]) {
      const own = MODELS[a.agent];
      if (models && a.ok && own) a.models = own.map(({ value, name, description }) => ({ id: value, name, description }));
      else delete a.models;
    }
  }
}

export interface Refusal {
  status: number;
  code: string;
  details: Record<string, unknown>;
}

/** Why its server cannot take a session now; null for one that can. One that is off starts for it. */
function serverAway(st: State): string | null {
  const { machine } = st.status;
  if (machine.provider === "none" || machine.state === "not_configured" || machine.deviceId === null) return "machine_not_configured";
  if (powerAway(st)) return "machine_offline";
  return machine.state === "failed" ? "machine_start_failed" : machine.state === "offline" ? "machine_offline" : null;
}

/** The machine a request names, or why it cannot be there; null for a request that names none. */
export function pickedMachine(st: State, id: unknown): { device: Device } | { refused: Refusal } | null {
  if (id === undefined) return null;
  const device = st.devices.find((d) => d.deviceId === id && d.revokedAt === null);
  // A second server runs no session: the hub knows it only as a copy of its own (D-403).
  if (!device || (device.kind === "machine" && device.deviceId !== st.status.machine.deviceId)) return { refused: { status: 422, code: "invalid_request", details: { field: "deviceId", reason: "unknown" } } };
  if (device.kind === "laptop") return device.presence === "online" ? { device } : { refused: { status: 409, code: "laptop_not_present", details: {} } };
  const reason = serverAway(st);
  return reason === null ? { device } : { refused: { status: 409, code: "machine_unavailable", details: { deviceId: device.deviceId, reason } } };
}

/** What a session has of the machine it is on. */
export function placedOn(device: Device): Partial<SessionDetail> {
  const where = device.kind === "machine" ? "cloud" : "laptop";
  return { where, runnerDeviceId: device.deviceId, lastHolderDeviceId: device.deviceId, canSwitchToLaptop: undefined } as Partial<SessionDetail>;
}

/** The machine of a new session: the one its request names, else where the stored mode says (modes.md §1), whether that is there or not. */
export function startsAt(st: State, id: unknown): Device | undefined {
  const { machine, mode } = st.status;
  return st.devices.find((d) => d.revokedAt === null && (id !== undefined ? d.deviceId === id : mode === "cloud" ? d.deviceId === machine.deviceId : d.kind === "laptop" && d.primary));
}

/** Why a new session waits for its machine; null once that is there. */
export function startWaits(st: State, id: unknown): string | null {
  const on = startsAt(st, id);
  return on?.kind === "laptop" ? (on.presence === "online" ? null : "laptop_away") : serverAway(st);
}

/** What a new session has of its request: its machine and its model. */
export function startedAs(st: State, body: Record<string, unknown>, agent: string): Partial<SessionDetail> {
  const on = startsAt(st, body.deviceId);
  return {
    ...(on ? placedOn(on) : {}),
    ...(typeof body.modelId === "string" ? { configOptions: configOptions(agent, body.modelId) } : {}),
  };
}

/** Requests that no machine takes, and why the hub says so: `laptop_away`, `machine_start_failed`, or null for no reason. */
const held = new WeakMap<State, { reason: string | null }>();

/** New requests stay as they are, with this reason, until the hold ends (`false`). */
export function holdStarts(st: State, reason: string | null | false): void {
  if (reason === false) held.delete(st);
  else held.set(st, { reason });
}

export const heldStarts = (st: State): { reason: string | null } | null => held.get(st) ?? null;

/** Requests that a machine takes and cannot make a session of, with what it says. The hub lists each until the owner has closed it. */
const failing = new WeakMap<State, string>();

export function failStarts(st: State, why: string | false): void {
  if (why === false) failing.delete(st);
  else failing.set(st, why);
}

export const failingStarts = (st: State): string | null => failing.get(st) ?? null;

/** How long a machine takes to begin with the first prompt of a session it has made: until then the hub has it in the queue. */
const lateFirst = new WeakMap<State, number>();

export const setLateFirst = (st: State, ms: number): void => void lateFirst.set(st, ms);
export const firstIsLate = (st: State): number => lateFirst.get(st) ?? 0;

/** How long a machine takes to start its agent again for a prompt to a session at rest, as after every pause of some seconds. */
const again = new WeakMap<State, number>();

export const setStartsAgain = (st: State, ms: number): void => void again.set(st, ms);
export const startsAgain = (st: State): number => again.get(st) ?? 0;
