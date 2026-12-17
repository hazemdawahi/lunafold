import { serverClock } from "./clock.ts";

// Lowercase Crockford base32 ULIDs (README.md §4).
const ALPHABET = "0123456789abcdefghjkmnpqrstvwxyz";
const ULID_RE = /^[0-7][0-9a-hjkmnp-tv-z]{25}$/;

let lastTime = -1;
let lastRandom: number[] = [];

function encodeTime(ms: number): string {
  let out = "";
  let t = Math.floor(ms);
  for (let i = 0; i < 10; i++) {
    out = ALPHABET[t % 32] + out;
    t = Math.floor(t / 32);
  }
  return out;
}

function randomDigits(): number[] {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b % 32);
}

/** Increments the 80-bit random part (base-32 digits); false on overflow. */
function increment(digits: number[]): boolean {
  for (let i = digits.length - 1; i >= 0; i--) {
    if (digits[i]! < 31) {
      digits[i]! += 1;
      return true;
    }
    digits[i] = 0;
  }
  return false;
}

/** A ULID for time `ms`; monotonic within the same millisecond. */
export function ulid(ms: number = serverClock.now()): string {
  const time = Math.max(0, Math.floor(ms));
  if (time === lastTime && increment(lastRandom)) {
    // same millisecond: keep ordering
  } else {
    lastTime = time;
    lastRandom = randomDigits();
  }
  return encodeTime(time) + lastRandom.map((d) => ALPHABET[d]).join("");
}

export function isUlid(s: string): boolean {
  return ULID_RE.test(s);
}

/** Milliseconds encoded in a ULID. */
export function ulidTime(id: string): number {
  let t = 0;
  for (const ch of id.slice(0, 10)) t = t * 32 + ALPHABET.indexOf(ch);
  return t;
}

/** A new idempotency key (files-api.md §1): a ULID on the router's clock, reused verbatim on retries. */
export function idempotencyKey(): string {
  return ulid(serverClock.now());
}
