// Router clock (modes.md §2: every stored deadline is router time). Tests replace it with a fake clock; production
// code always reads time through now().
let override: (() => number) | null = null;

export function now(): number {
  return override === null ? Date.now() : override();
}

/** Test seam: a fake clock for lease, queue and machine timers. Null restores the real clock. */
export function setClock(fn: (() => number) | null): void {
  override = fn;
}

export const DAY_MS = 86_400_000;
export const HOUR_MS = 3_600_000;

/** UTC day of a timestamp as `YYYY-MM-DD`. */
export function utcDay(ms: number): string {
  return new Date(ms).toISOString().slice(0, 10);
}

/** Start of the next UTC day (quota resets, daily budgets). */
export function nextUtcMidnight(ms: number): number {
  return (Math.floor(ms / DAY_MS) + 1) * DAY_MS;
}
