// Fake time for provider tests: only setTimeout, clearTimeout and Date are faked, so fetch, Response bodies and
// promise jobs run as usual while waits, pacing and deadlines take no real time.
import { vi } from "vitest";

declare function setImmediate(callback: () => void): unknown;

export const T0 = Date.UTC(2026, 11, 1, 12, 0, 0);

export function useFakeTime(): void {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"], now: T0 });
}

/** Runs fake time timer by timer until `p` settles, so the clock stops exactly where `p` finished. */
export async function drive<T>(p: Promise<T>): Promise<T> {
  let settled = false;
  p.then(
    () => {
      settled = true;
    },
    () => {
      settled = true;
    },
  );
  for (let step = 0; step < 100_000; step++) {
    await flush();
    if (settled) return p;
    if (vi.getTimerCount() === 0) throw new Error("drive: the promise is pending and no timer is left");
    await vi.advanceTimersToNextTimerAsync();
  }
  throw new Error("drive: too many steps");
}

/** Lets pending I/O callbacks and promise jobs run (real macrotasks; setImmediate is not faked). */
export async function flush(): Promise<void> {
  for (let i = 0; i < 5; i++) await new Promise<void>((resolve) => setImmediate(resolve));
}

export function elapsed(): number {
  return Date.now() - T0;
}
