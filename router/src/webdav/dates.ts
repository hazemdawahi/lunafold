// Dates for `getlastmodified`/`Last-Modified` (RFC 1123 / IMF-fixdate) and `creationdate` (RFC 3339).

const clampMs = (ms: number) => Math.min(Math.max(Number.isFinite(ms) ? ms : 0, -8.64e15), 8.64e15);

export function httpDate(ms: number): string {
  return new Date(clampMs(ms)).toUTCString();
}

/** RFC 3339 `date-time` without fractional seconds (some clients choke on them). */
export function isoDate(ms: number): string {
  return new Date(clampMs(ms)).toISOString().replace(/\.\d{3}Z$/, "Z");
}

/** Parses an HTTP date (IMF-fixdate or the obsolete forms `Date.parse` accepts); null when invalid. */
export function parseHttpDate(value: string): number | null {
  const ms = Date.parse(value);
  return Number.isNaN(ms) ? null : ms;
}
