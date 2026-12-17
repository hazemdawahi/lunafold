import { D } from "../contract.ts";

/**
 * Full-jitter reconnect delay (stream.md §4.3): attempt n (0-based) waits
 * random(0, min(reconnectMaxMs, reconnectBaseMs × reconnectFactor^n)).
 */
export function backoffDelay(attempt: number, random: () => number = Math.random): number {
  const cap = Math.min(D.reconnectMaxMs, D.reconnectBaseMs * Math.pow(D.reconnectFactor, Math.max(0, attempt)));
  return Math.floor(random() * cap);
}
