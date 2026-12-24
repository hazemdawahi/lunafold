import { DEFAULTS } from "../contract.ts";

const ALNUM = "abcdefghijklmnopqrstuvwxyz0123456789";

/** `n` characters `[a-z0-9]`, without modulo bias. */
function randomChars(bytes: (n: number) => Uint8Array, n: number): string {
  let out = "";
  while (out.length < n) {
    for (const b of bytes(16)) {
      // 252 = 7 * 36: drop bytes ≥ 252 so every character is equally likely.
      if (b < 252 && out.length < n) out += ALNUM.charAt(b % 36);
    }
  }
  return out;
}

/** `<rand6>` of config.md §7. */
export const rand6 = (bytes: (n: number) => Uint8Array): string => randomChars(bytes, 6);
/** `<rand4>`: the part of a new workers.dev name that is drawn. */
export const rand4 = (bytes: (n: number) => Uint8Array): string => randomChars(bytes, 4);

/** Worker name: ≤ 63 chars `[a-z0-9-]` (config.md §4), Cloudflare's script name rule. */
export function validateWorkerName(name: string): string | null {
  if (!/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(name)) {
    return "use 1–63 lowercase letters, digits and dashes, not starting or ending with a dash";
  }
  return null;
}

/** workers.dev subdomain: same rule as a DNS label. */
export const validateSubdomain = validateWorkerName;

export function validateHost(host: string): string | null {
  const h = host.toLowerCase();
  if (h.length > 253) return "host name too long";
  const labels = h.split(".");
  if (labels.length < 2) return "use a full host name such as files.example.com";
  for (const label of labels) {
    if (!/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(label)) return `invalid label "${label}"`;
  }
  if (h.endsWith(".workers.dev")) return "a workers.dev name is not a custom domain";
  return null;
}

/** DeviceName: 1–32 chars `[A-Za-z0-9 _-]` (config.md §1). */
export function validateDeviceName(name: string): string | null {
  if (name.length < 1 || name.length > DEFAULTS.deviceNameMaxChars) {
    return `use 1–${DEFAULTS.deviceNameMaxChars} characters`;
  }
  if (!/^[A-Za-z0-9 _-]+$/.test(name)) return "use letters, digits, spaces, `_` and `-`";
  if (name.trim() !== name) return "no leading or trailing spaces";
  return null;
}

/** A device name from the host name: `Hazems-MacBook-Pro.local` → `Hazems-MacBook-Pro`; `fallback` where nothing is left of it. */
export function deviceNameFromHostname(hostname: string, fallback = "Mac"): string {
  const base = hostname.replace(/\.local$/i, "").split(".")[0] ?? "";
  const cleaned = base
    .replace(/[^A-Za-z0-9 _-]+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^[-\s]+|[-\s]+$/g, "")
    .slice(0, DEFAULTS.deviceNameMaxChars)
    .trim();
  return cleaned === "" ? fallback : cleaned;
}

/** DisplayName of a space or app password: up to displayNameMaxChars, no control characters. */
export function validateDisplayName(name: string): string | null {
  if (name.trim() === "") return "must not be empty";
  if ([...name].length > DEFAULTS.displayNameMaxChars) return `use at most ${DEFAULTS.displayNameMaxChars} characters`;
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f]/.test(name)) return "no control characters";
  return null;
}
