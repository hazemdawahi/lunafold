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

export function formatDateTime(ts: number | null | undefined): string {
  if (ts == null) return "–";
  return new Date(ts).toLocaleString();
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
