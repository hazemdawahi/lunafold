export interface WaitOptions {
  timeoutMs: number;
  intervalMs?: number;
}

/**
 * Polls `probe` until it returns a value other than undefined. A probe that throws ends the wait with that error.
 * On timeout the error names `what` and the last value the probe saw (`lastSeen`), so a failing step says why.
 */
export async function waitFor<T>(
  what: string,
  probe: (lastSeen: { value: unknown }) => Promise<T | undefined> | T | undefined,
  opts: WaitOptions,
): Promise<T> {
  const deadline = Date.now() + opts.timeoutMs;
  const interval = opts.intervalMs ?? 200;
  const lastSeen: { value: unknown } = { value: undefined };
  for (;;) {
    const v = await probe(lastSeen);
    if (v !== undefined) return v;
    if (Date.now() >= deadline) {
      const seen = lastSeen.value === undefined ? "" : `; last seen: ${describe(lastSeen.value)}`;
      throw new Error(`timed out after ${opts.timeoutMs} ms waiting for ${what}${seen}`);
    }
    await sleep(Math.min(interval, Math.max(0, deadline - Date.now())));
  }
}

export function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function describe(v: unknown): string {
  const s = typeof v === "string" ? v : JSON.stringify(v);
  return s.length > 2000 ? `${s.slice(0, 2000)}…` : s;
}
