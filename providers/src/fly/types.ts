// The parts of Fly Machines API shapes the provider reads (docs/research/fly.md §1; Fly OpenAPI spec
// https://docs.fly.io/api/machines/openapi.json). Unknown fields are kept and passed back untouched on update.
import { isObject, malformed } from "../errors.ts";

export interface FlyGuest {
  cpu_kind?: string;
  cpus?: number;
  memory_mb?: number;
  [key: string]: unknown;
}

export interface FlyMachineConfig {
  image?: string;
  guest?: FlyGuest;
  env?: Record<string, string>;
  [key: string]: unknown;
}

export interface FlyExitEvent {
  exit_code?: number;
  oom_killed?: boolean;
  [key: string]: unknown;
}

export interface FlyMachineEvent {
  id?: string;
  type?: string;
  status?: string;
  timestamp?: number;
  request?: { exit_event?: FlyExitEvent; MonitorEvent?: { exit_event?: FlyExitEvent }; [key: string]: unknown };
}

export interface FlyMachine {
  id: string;
  name?: string;
  state: string;
  region?: string;
  version?: string;
  updated_at?: string;
  /** Absent while the machine's host is unreachable (Fly sends null); `incomplete_config` is never read. */
  config?: FlyMachineConfig;
  events?: FlyMachineEvent[];
}

export interface FlyVolume {
  id: string;
  name?: string;
  region?: string;
  state?: string;
  attached_machine_id?: string | null;
}

export function asMachine(body: unknown, what: string): FlyMachine {
  if (!isObject(body) || typeof body.id !== "string" || typeof body.state !== "string") {
    throw malformed(what, "expected a Machine with id and state");
  }
  // Spec, Machine.config: null when the host is not reachable (`host_status` is not `ok`), the same as no config.
  if (body.config === null) delete body.config;
  const m = body as unknown as FlyMachine;
  if (m.events !== undefined && !Array.isArray(m.events)) throw malformed(what, "events is not a list");
  if (m.config !== undefined && !isObject(m.config)) throw malformed(what, "config is not an object");
  return m;
}

export function asMachines(body: unknown, what: string): FlyMachine[] {
  if (!Array.isArray(body)) throw malformed(what, "expected a list of machines");
  return body.map((m) => asMachine(m, what));
}

export function asEvents(body: unknown, what: string): FlyMachineEvent[] {
  if (!Array.isArray(body)) throw malformed(what, "expected a list of events");
  return body.filter(isObject) as FlyMachineEvent[];
}

export function asVolumes(body: unknown, what: string): FlyVolume[] {
  if (!Array.isArray(body)) throw malformed(what, "expected a list of volumes");
  return body.filter((v): v is FlyVolume => isObject(v) && typeof v.id === "string");
}
