// Ids are `<prefix><ulid>` with a lowercase Crockford ULID (README.md §4).
import { now } from "./clock.ts";

const CROCKFORD = "0123456789abcdefghjkmnpqrstvwxyz";

export function ulid(at: number = now()): string {
  let time = "";
  let t = Math.max(0, Math.floor(at));
  for (let i = 0; i < 10; i++) {
    time = CROCKFORD[t % 32] + time;
    t = Math.floor(t / 32);
  }
  const random = crypto.getRandomValues(new Uint8Array(16));
  let rand = "";
  for (const b of random) rand += CROCKFORD[b & 31];
  return time + rand;
}

export function newId(prefix: string, at?: number): string {
  return prefix + ulid(at);
}

/**
 * Time of a ULID-shaped string (26 Crockford characters, either case), else null. Used for `idempotency_expired`
 * (files-api.md §1): only keys that are ULIDs carry a time.
 */
export function ulidTime(value: string): number | null {
  if (value.length !== 26) return null;
  const s = value.toLowerCase();
  if (!/^[0-7][0-9a-hjkmnp-tv-z]{25}$/.test(s)) return null;
  let t = 0;
  for (let i = 0; i < 10; i++) t = t * 32 + CROCKFORD.indexOf(s[i]!);
  return t;
}
