// Idempotency keys for WebDAV commits: one lowercase Crockford ULID per logical commit (state.md §4.1).

const CROCKFORD = "0123456789abcdefghjkmnpqrstvwxyz";

export function newUlid(nowMs: number): string {
  let time = "";
  let t = Math.max(0, Math.floor(nowMs));
  for (let i = 0; i < 10; i++) {
    time = CROCKFORD[t % 32] + time;
    t = Math.floor(t / 32);
  }
  let random = "";
  for (const b of crypto.getRandomValues(new Uint8Array(16))) random += CROCKFORD[b % 32];
  return time + random;
}
