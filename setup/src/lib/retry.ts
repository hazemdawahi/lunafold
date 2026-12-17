import { DEFAULTS, ProviderError } from "../contract.ts";
import { ApiError } from "../errors.ts";
import type { Clock } from "../io/types.ts";

/** Backoff before attempt `n + 1` (n ≥ 1): the reconnect schedule of config.md §9. */
export const backoffMs = (n: number): number =>
  Math.min(DEFAULTS.reconnectMaxMs, DEFAULTS.reconnectBaseMs * DEFAULTS.reconnectFactor ** (n - 1));

export const isRetryable = (e: unknown): boolean => e instanceof ApiError && e.retryable;

/** Runs `fn` until it succeeds, a non-retryable error is thrown, or `attempts` (default `setupHttpAttempts`) are used up. */
export async function withRetry<T>(
  clock: Clock,
  fn: () => Promise<T>,
  opts: { attempts?: number; retryIf?: (e: unknown) => boolean; onRetry?: (e: unknown, delayMs: number) => void } = {},
): Promise<T> {
  const attempts = opts.attempts ?? DEFAULTS.setupHttpAttempts;
  const retryIf = opts.retryIf ?? isRetryable;
  for (let n = 1; ; n++) {
    try {
      return await fn();
    } catch (e) {
      if (n >= attempts || !retryIf(e)) throw e;
      const hinted = (e instanceof ApiError || e instanceof ProviderError) && e.retryAfterMs !== undefined ? e.retryAfterMs : 0;
      const delay = Math.max(backoffMs(n), hinted);
      opts.onRetry?.(e, delay);
      await clock.sleep(delay);
    }
  }
}
