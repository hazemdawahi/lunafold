// Delayed actions of the mock router (scripted agent turns, machine transitions), all cancelled on reset.

const timers = new Set<ReturnType<typeof setTimeout>>();

export function later(ms: number, fn: () => void): void {
  const t = setTimeout(() => {
    timers.delete(t);
    fn();
  }, ms);
  timers.add(t);
}

export function stopTimers(): void {
  for (const t of timers) clearTimeout(t);
  timers.clear();
}
