// Canonical JSON (sorted keys) for request hashes: the same body in another key order hashes the same.
export function canonicalJson(value: unknown): string {
  if (value === null || typeof value !== "object") return JSON.stringify(value) ?? "null";
  if (Array.isArray(value)) return "[" + value.map((v) => canonicalJson(v === undefined ? null : v)).join(",") + "]";
  const keys = Object.keys(value as Record<string, unknown>)
    .filter((k) => (value as Record<string, unknown>)[k] !== undefined)
    .sort();
  return "{" + keys.map((k) => JSON.stringify(k) + ":" + canonicalJson((value as Record<string, unknown>)[k])).join(",") + "}";
}

/** The bytes of canonicalJson in half the time, for a large body of ours whose keys are names: never whole numbers, never `__proto__`. */
export function sortedJson(value: object): string {
  return JSON.stringify(sorted(value));
}

function sorted(value: unknown): unknown {
  if (value === null || typeof value !== "object") return value;
  if (Array.isArray(value)) return value.map(sorted);
  const out: Record<string, unknown> = {};
  for (const k of Object.keys(value).sort()) out[k] = sorted((value as Record<string, unknown>)[k]);
  return out;
}

export function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

/** The blob of a chunk, or of a cut event's `truncated.ref`. */
export const CHUNK_SHA = /"sha256":"([0-9a-f]{64})"/g;
/** An image in an event or a prompt. */
export const BLOB_URI = /lunafold-blob:([0-9a-f]{64})/g;

/** Adds the hashes that `pattern` finds in `text`, as copies: a string cut out of a text keeps the whole text in memory. */
export function addHashes(into: Set<string>, text: string, pattern: RegExp): void {
  for (const m of text.matchAll(pattern)) into.add(` ${m[1]!}`.slice(1));
}

/** UTF-8 byte length of a string. */
export function utf8Bytes(s: string): number {
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 0x80) n += 1;
    else if (c < 0x800) n += 2;
    else if (c >= 0xd800 && c <= 0xdbff && i + 1 < s.length) {
      n += 4;
      i++;
    } else n += 3;
  }
  return n;
}
