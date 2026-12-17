// Router time for anything the router compares (ULID times, step-up age): modes.md §2 "Clocks".
let offsetMs = 0;

export const serverClock = {
  /** Record a router timestamp (`welcome.serverTime`, `DeploymentStatus.serverTime`). */
  sync(serverTime: number, localNow: number = Date.now()): void {
    if (Number.isFinite(serverTime) && serverTime > 0) offsetMs = serverTime - localNow;
  },
  now(): number {
    return Date.now() + offsetMs;
  },
  offset(): number {
    return offsetMs;
  },
  reset(): void {
    offsetMs = 0;
  },
};
