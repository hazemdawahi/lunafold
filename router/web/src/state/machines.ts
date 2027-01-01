import { useMemo } from "react";
import type { DeploymentStatus, Device, MachinePower, MachinePowerState, MachineState, MachineStatus, Presence, SessionRequest, SessionSummary } from "../contract.ts";
import { app } from "./app.ts";
import { factOf } from "./machineFacts.ts";
import { movesAtTurnEnd, type SessionMap } from "./sessions.ts";
import { useStore } from "./store.ts";

// The machines of a deployment as the screens show them: every computer and every server in one list, each with its own
// name and one state. The hub has what each of the owner's servers does in `status.machines`, and the machine of a
// provider in `status.machine` alone; names and presence are in `status.devices`. A screen reads this list, never the raw
// status.

export type MachineStateName = "online" | "asleep" | "offline" | "starting" | "stopping" | "off" | "failed" | "not_set_up";

export interface Machine {
  /** The device id; "server" for the server that has no device yet. The machine's page is `#/machines/<id>`. */
  id: string;
  kind: "computer" | "server";
  name: string;
  /** What it is good at, in a few words (machineFacts.ts); null when it has said nothing about itself. */
  fact: string | null;
  state: MachineStateName;
  /** When it was last there, for one that is not; null when the hub has never seen it. */
  since: number | null;
  /** The first one proposed for a new session, before any session says where the last one ran. */
  startsNew: boolean;
  can: { start: boolean; stop: boolean };
  /** The Stop and Start of a server of the owner's own (state/serverPower.ts); null where the hub or the server is older. */
  power: MachinePower | null;
  /** How many sessions work here right now. */
  sessions: number;
  device: Device | null;
  server: MachineStatus | null;
}

/** The id of a server that is set up but has not connected: it has no device yet. */
export const SERVER_ID = "server";

const PRESENCE: Record<Presence, MachineStateName> = { online: "online", sleeping: "asleep", offline: "offline" };
/** The connection of a computer that fell asleep ends soon after: from then on `asleep` says why nobody hears of it. */
const presenceOf = (d: Device): MachineStateName => (d.presence === "offline" && d.asleep ? "asleep" : (PRESENCE[d.presence] ?? "offline"));

/** Also for a server whose `power` the hub knows; while that is on, its connection says the rest. */
const POWER: Record<MachineState, MachineStateName> & Partial<Record<MachinePowerState, MachineStateName>> = {
  not_configured: "not_set_up",
  stopped: "off",
  off: "off",
  starting: "starting",
  ready: "online",
  draining: "stopping",
  stopping: "stopping",
  failed: "failed",
  not_started: "failed",
  offline: "offline",
};

const NOTHING = { start: false, stop: false };

/** Whether the deployment has a server at all: set up, or set up and not connected yet. */
export function hasServer(m: Pick<MachineStatus, "provider">): boolean {
  return m.provider !== "none";
}

function powerOf(m: MachineStatus): Machine["can"] {
  if (!hasServer(m) || m.state === "not_configured") return NOTHING;
  return {
    start: !m.alwaysOn && (m.state === "stopped" || m.state === "failed" || m.state === "offline"),
    // One that is stopping already (`draining`) cannot be stopped once more.
    stop: !m.alwaysOn && (m.state === "ready" || m.state === "starting"),
  };
}

/** Whether a session works right now: one that asks waits in the middle of its reply, and one that moves after it is still at work. */
export const works = (s: SessionSummary) => !s.archived && (s.state === "running" || s.state === "awaiting_permission" || movesAtTurnEnd(s));

/**
 * The machines in the order of every list: the owner's home computer, his other computers, then the servers. One that he
 * removed is not among them.
 */
export function machinesOf(status: Pick<DeploymentStatus, "devices" | "machine" | "machines" | "mode"> | null, sessions: SessionMap = {}): Machine[] {
  if (!status) return [];
  const devices = status.devices.filter((d) => d.revokedAt === null);
  const servers: Machine[] = [];
  const said = new Set<Device>();
  for (const machine of status.machines ?? [status.machine]) {
    const own = devices.find((d) => d.kind === "machine" && d.deviceId === machine.deviceId) ?? null;
    if (own) said.add(own);
    // One of several without a device was removed here a moment ago.
    if (!hasServer(machine) || (status.machines && !own)) continue;
    const power = (own && machine.power) ?? null;
    servers.push({
      id: own?.deviceId ?? SERVER_ID,
      kind: "server",
      name: own?.name ?? "Your server",
      fact: factOf(own),
      state: (power && POWER[power.state]) ?? POWER[machine.state] ?? "offline",
      since: own?.lastSeenAt ?? null,
      startsNew: false,
      can: power?.can ?? powerOf(machine),
      power,
      sessions: 0,
      device: own,
      server: machine,
    });
  }
  const seen = (d: Device, kind: Machine["kind"]): Machine => ({
    id: d.deviceId,
    kind,
    name: d.name,
    fact: factOf(d),
    state: presenceOf(d),
    since: d.lastSeenAt,
    startsNew: false,
    can: NOTHING,
    power: null,
    sessions: 0,
    device: d,
    server: null,
  });
  // A device of an earlier server: its presence is all the hub says. Without a server set up, a machine device that has
  // never connected is only the place where one would be.
  for (const d of devices) if (d.kind === "machine" && !said.has(d) && (hasServer(status.machine) || d.lastSeenAt !== null)) servers.push(seen(d, "server"));
  const computers = devices.filter((d) => d.kind === "laptop").map((d) => seen(d, "computer"));
  computers.sort((a, b) => Number(b.device!.primary) - Number(a.device!.primary) || a.name.localeCompare(b.name));
  const all = [...computers, ...servers];
  for (const s of Object.values(sessions)) {
    if (!works(s)) continue;
    const at = machineOf(s, all);
    if (at) at.sessions++;
  }
  const first = startsOn(status.mode, all);
  if (first) first.startsNew = true;
  return all;
}

/** The home computer: the one the owner set Lunafold up on, else the only one. */
export function homeOf(all: readonly Machine[]): Machine | null {
  const computers = all.filter((m) => m.kind === "computer");
  return computers.find((m) => m.device?.primary) ?? computers[0] ?? null;
}

const serverOf = (all: readonly Machine[]) => all.find((m) => m.kind === "server") ?? null;
export const byId = (all: readonly Machine[], id: string | null | undefined): Machine | null => (id ? (all.find((m) => m.id === id) ?? null) : null);

/** Where a new session starts when nothing else says it: at home, or on the server where the owner stored that (modes.md §1, D-451). */
export function startsOn(mode: DeploymentStatus["mode"], all: readonly Machine[]): Machine | null {
  const [home, server] = [homeOf(all), serverOf(all)];
  return mode === "cloud" ? (server ?? home) : (home ?? server);
}

type Placed = Pick<SessionSummary, "where" | "runnerDeviceId" | "lastHolderDeviceId"> & Partial<Pick<SessionSummary, "attached" | "registeredByDeviceId">>;

/** The machine that has a session now, or had it last; null for one that none has held. */
export function machineOf(s: Placed, all: readonly Machine[]): Machine | null {
  const named = byId(all, s.runnerDeviceId) ?? byId(all, s.lastHolderDeviceId);
  // `where` is the hub's last word on the kind of machine: a name of the other kind is older than it.
  if (s.where === "cloud") return named?.kind === "server" ? named : serverOf(all);
  if (s.where === "laptop") return named?.kind === "computer" ? named : computerOf(s, all);
  return named;
}

/** The machine that would take a waiting session now ("Continue on build-box"); null when the hub names none. */
export const continueOn = (s: Pick<SessionSummary, "continueOn">, all: readonly Machine[]): Machine | null => byId(all, s.continueOn);

/** The computer a session belongs to: where its terminal is open, where it was started, else the home computer. */
export function computerOf(s: Partial<Placed>, all: readonly Machine[]): Machine | null {
  for (const id of [s.attached?.deviceId, s.runnerDeviceId, s.lastHolderDeviceId, s.registeredByDeviceId]) {
    const m = byId(all, id);
    if (m?.kind === "computer") return m;
  }
  return homeOf(all);
}

/**
 * The machine with the part of a session that the hub does not have: the one that had the session last, else the one it
 * was started on (stream.md §7.5 `behind`). A server is one too. Null when that one was removed: no other one has it.
 */
export const restOn = (s: Partial<Placed>, all: readonly Machine[]): Machine | null => byId(all, s.lastHolderDeviceId ?? s.registeredByDeviceId);

const ON_A_COMPUTER = new Set<string | null>(["laptop_away", "open_in_stale_terminal"]);

type Waiting = Placed & Pick<SessionSummary, "pausedReason" | "agent">;

/** Whose sign-in a session waits for, a server's or a computer's: where its agent was refused, or has none (agents.md §3.6). */
function signsInOn(s: Waiting, all: readonly Machine[]): Machine | null {
  const last = byId(all, s.lastHolderDeviceId);
  if (s.pausedReason === "agent_auth_failed") return last;
  const without = all.filter((m) => m.device?.agents.some((a) => a.agent === s.agent && a.kind === "none"));
  return without.find((m) => m.id === last?.id) ?? without[0] ?? null;
}

/** The machine a waiting session waits for: its computer, the server, or the one that has the rest of it. */
export function waitsFor(s: Waiting, all: readonly Machine[]): Machine | null {
  if (s.pausedReason === "state_unavailable") return restOn(s, all);
  if (ON_A_COMPUTER.has(s.pausedReason)) return computerOf(s, all);
  const signIn = s.pausedReason === "agent_auth_failed" || s.pausedReason === "agent_auth_missing" ? signsInOn(s, all) : null;
  return signIn ?? all.find((m) => m.kind === "server" && m.id === s.lastHolderDeviceId) ?? serverOf(all);
}

const ON_THE_SERVER = new Set<string | null>(["machine_offline", "machine_start_failed", "space_too_large", "budget_exceeded"]);

/** The machine a new session waits for. The hub does not name it: null where its reason leaves open which one it is. */
export function startWaitsFor(r: Pick<SessionRequest, "pausedReason">, all: readonly Machine[]): Machine | null {
  const kind = ON_THE_SERVER.has(r.pausedReason) ? "server" : r.pausedReason === "laptop_away" ? "computer" : null;
  const those = all.filter((m) => m.kind === kind);
  return those.length === 1 ? those[0]! : null;
}

/** The machines of the app's state, computed anew only when the status or the sessions change. */
export function useMachines(): Machine[] {
  const status = useStore(app, (s) => s.status);
  const sessions = useStore(app, (s) => s.sessions);
  return useMemo(() => machinesOf(status, sessions), [status, sessions]);
}
