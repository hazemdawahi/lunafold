// What a page sees of a server's power (power.md §14), from the record and the facts of the moment.
import type { MachinePower, MachinePowerState, MachineState, PowerError, PowerReport, PowerWay, SessionId, StartKeyState } from "../../../../contracts/ts/src/index.ts";
import type { PowerRecord } from "./orders.ts";

export interface PowerFacts {
  report: PowerReport;
  connected: boolean;
  busy: SessionId[];
  /** The ways that work now. */
  stop: PowerWay[];
  start: PowerWay[];
  /** A way to stop it and one to start it again exist; a laptop that sleeps counts. */
  switchable: boolean;
  /** The kernel that starts next is not whole. */
  badKernel: boolean;
  asleep: boolean;
  key: StartKeyState;
  keyOffer: boolean;
  keyError?: PowerError;
}

/** What a Start, a Stop and a Restart would do right now. */
function can(r: PowerRecord | undefined, f: PowerFacts): MachinePower["can"] {
  const start = f.start.length > 0;
  const stop = f.switchable && f.stop.length > 0;
  switch (r?.state) {
    case "stopping": {
      const late = r.step === "going_off";
      // Too late to change what goes on, a tap waits for its end.
      return { start: !late || (start && !r.restarting && r.next !== "start"), stop: f.switchable && (!late || r.next === "start" || (r.restarting === true && r.next !== "stop")), restart: false };
    }
    case "off":
      return { start, stop: false, restart: false };
    case "starting":
      return { start: r.next === "stop", stop: f.switchable && r.next !== "stop", restart: false };
    case "not_started":
      // Without its `hello` it may run and cost money.
      return { start, stop: stop && r.idle === true && r.mayRun === true, restart: false };
    default:
      return { start: start && !f.connected, stop: stop && (f.connected || r?.idle === true), restart: f.connected && f.report.restart === true && !f.badKernel };
  }
}

export function machinePower(r: PowerRecord | undefined, f: PowerFacts): MachinePower {
  const { plan, noPlan, provider } = f.report;
  const state = r?.state ?? "on";
  const on = state === "stopping" || ((state === "on" || state === "not_stopped") && f.connected);
  const programs = r?.programs ?? f.report.programs;
  // A session that is still being created has no id to show.
  const waitsFor = r?.step === "reply" ? f.busy.filter((id) => !id.startsWith("req_")) : [];
  return {
    state,
    since: r?.since ?? 0,
    ...(state === "stopping" && { step: r!.step }),
    ...(r?.restarting && { restarting: true }),
    ...(r?.next !== undefined && { next: r.next }),
    ...(waitsFor.length > 0 && { waitsFor }),
    ...(r?.left !== undefined && { left: r.left }),
    can: can(r, f),
    by: on ? f.stop : f.start,
    ...(f.asleep && { asleep: true }),
    provider,
    ...(noPlan !== undefined && { noPlan }),
    ...(plan !== undefined && plan.localDisks !== "no" && { erases: plan.localDisks }),
    ...(programs !== undefined && programs.length > 0 && { programs }),
    ...(r?.result !== undefined && { result: r.result }),
    ...(r?.state === "not_started" && r.mayRun && { mayRun: true }),
    key: f.key,
    ...(f.keyOffer && { keyOffer: true }),
    ...(f.keyError !== undefined && { keyError: f.keyError }),
  };
}

/** The same for the server's own token, which its agents can use: a provider's words name the owner's account. */
export function withoutWords(p: MachinePower): MachinePower {
  const bare = (e: PowerError): PowerError => ({ class: e.class, message: "" });
  return { ...p, ...(p.result !== undefined && { result: bare(p.result) }), ...(p.keyError !== undefined && { keyError: bare(p.keyError) }) };
}

export interface OlderFields {
  /** Absent: as before. */
  state?: MachineState;
  alwaysOn: boolean;
}

/** The older fields of MachineStatus, for a page that does not know `power`; `switchable` as in PowerFacts. */
export function olderFields(state: MachinePowerState, switchable: boolean): OlderFields {
  const older: Partial<Record<MachinePowerState, MachineState>> = { stopping: "stopping", off: "stopped", starting: "starting", not_started: "failed" };
  return { ...(older[state] !== undefined && { state: older[state] }), alwaysOn: !switchable };
}
