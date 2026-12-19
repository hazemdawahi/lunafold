import type { ProviderExit, ProviderState } from "../contracts.ts";
import type { FlyExitEvent, FlyMachineEvent } from "./types.ts";

/** machine.md §3.2: Fly machine state → ProviderState; anything else is `unknown`. */
const STATE_MAP: Readonly<Record<string, ProviderState>> = {
  created: "stopped",
  stopped: "stopped",
  suspended: "stopped",
  archived: "stopped",
  creating: "starting",
  pending: "starting",
  starting: "starting",
  restarting: "starting",
  updating: "starting",
  replacing: "starting",
  replaced: "starting",
  migrating: "starting",
  migrated: "starting",
  started: "started",
  stopping: "stopping",
  suspending: "stopping",
  failed: "failed",
  launch_failed: "failed",
  destroying: "destroyed",
  destroyed: "destroyed",
};

export function mapFlyState(state: string): ProviderState {
  return Object.hasOwn(STATE_MAP, state) ? (STATE_MAP[state] as ProviderState) : "unknown";
}

/** Event ids are ULIDs, so they sort by time; events without ids compare by timestamp. */
export function isNewer(a: FlyMachineEvent, b: FlyMachineEvent): boolean {
  if (typeof a.id === "string" && typeof b.id === "string") return a.id > b.id;
  return (a.timestamp ?? 0) > (b.timestamp ?? 0);
}

export function newestEvent(events: readonly FlyMachineEvent[] | undefined): FlyMachineEvent | undefined {
  let newest: FlyMachineEvent | undefined;
  for (const e of events ?? []) if (newest === undefined || isNewer(e, newest)) newest = e;
  return newest;
}

function exitEventOf(e: FlyMachineEvent): FlyExitEvent | undefined {
  if (e.type !== "exit" || e.request === undefined) return undefined;
  return e.request.MonitorEvent?.exit_event ?? e.request.exit_event;
}

/**
 * The newest `exit` event (machine.md §3.2 `lastExit`), optionally only one newer than `after`. A missing
 * `exit_code` is 0 (Fly omits zero values).
 */
export function lastExit(events: readonly FlyMachineEvent[] | undefined, after?: FlyMachineEvent): ProviderExit | null {
  let newest: FlyMachineEvent | undefined;
  for (const e of events ?? []) {
    if (exitEventOf(e) === undefined) continue;
    if (after !== undefined && !isNewer(e, after)) continue;
    if (newest === undefined || isNewer(e, newest)) newest = e;
  }
  if (newest === undefined) return null;
  const exit = exitEventOf(newest) as FlyExitEvent;
  return {
    exitCode: typeof exit.exit_code === "number" ? exit.exit_code : 0,
    oomKilled: exit.oom_killed === true,
    at: typeof newest.timestamp === "number" ? newest.timestamp : 0,
  };
}

export function isCrash(exit: ProviderExit | null): boolean {
  return exit !== null && (exit.exitCode !== 0 || exit.oomKilled);
}
