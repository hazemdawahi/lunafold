// Display formatting helpers.

export function formatBytes(n: number | null | undefined): string {
  if (n == null || !Number.isFinite(n)) return "–";
  if (n < 1024) return `${n} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 100 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`;
}

export function relativeTime(ts: number | null | undefined, now: number = Date.now()): string {
  if (ts == null) return "never";
  const s = Math.round((now - ts) / 1000);
  if (Math.abs(s) < 45) return s >= 0 ? "just now" : "in a moment";
  const fmt = (v: number, unit: string) => (s >= 0 ? `${v} ${unit} ago` : `in ${v} ${unit}`);
  const a = Math.abs(s);
  if (a < 3600) return fmt(Math.round(a / 60), "min");
  if (a < 86400) return fmt(Math.round(a / 3600), "h");
  if (a < 86400 * 30) return fmt(Math.round(a / 86400), "d");
  return new Date(ts).toLocaleDateString();
}

/**
 * The mark between the parts of a line under a title ("added Dec 16 · used 4 d ago"). The space before the dot does
 * not break, so a line that wraps ends with the dot and never starts with it.
 */
export const DOT = " · ";

/** A short part of such a line that no line breaks ("used 4 d ago", "active just now"): its spaces do not break. */
export function oneLine(text: string): string {
  return text.replace(/ /g, " ");
}

/**
 * A date with its time, short and plain: "Dec 16, 2026, 6:24 AM" in English, the month as a word and no seconds. A
 * line may break between the date and the time, never inside "Dec 16" or between the time and its AM or PM. Safari
 * says "Dec 16, 2026 at 6:24 AM": there "at" stays with the time, so a line never ends with it.
 * `locale` is for the tests; the page uses the browser's.
 */
export function formatDateTime(ts: number | null | undefined, locale?: string): string {
  if (ts == null) return "–";
  const text = new Date(ts).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" }).replace(/ at (?=\d)/, " at ");
  return text.replace(/^([A-Za-z]{3,}\.?) (\d)/, "$1 $2").replace(/(\d)[  ]([AaPp]\.?[Mm]\.?)/g, "$1 $2");
}

export function formatDuration(s: number): string {
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.round(s / 60)} min`;
  return `${(s / 3600).toFixed(1)} h`;
}

export function toHex(buf: ArrayBuffer): string {
  return Array.from(new Uint8Array(buf), (b) => b.toString(16).padStart(2, "0")).join("");
}

export async function sha256Hex(data: BufferSource | string): Promise<string> {
  const bytes = typeof data === "string" ? new TextEncoder().encode(data) : data;
  return toHex(await crypto.subtle.digest("SHA-256", bytes));
}
