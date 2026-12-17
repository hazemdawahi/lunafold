import { D } from "../contract.ts";
import { baseName, cutUtf8, joinPath, parentOf, splitExt } from "./paths.ts";

// Conflict-copy names (state.md §8): `<stem> (conflict from <deviceName> <YYYY-MM-DD> <HHMMSS>)<ext>`, UTC,
// device name reduced to [A-Za-z0-9 _-] and cut to deviceNameMaxChars, ` 2`, ` 3`, … before the closing
// parenthesis when the name exists, and the stem cut when the name exceeds segmentMaxBytes.

const pad = (n: number, w = 2) => String(n).padStart(w, "0");

export function cleanDeviceName(name: string): string {
  return name.replace(/[^A-Za-z0-9 _-]/g, "").slice(0, D.deviceNameMaxChars);
}

export function conflictStamp(at: number): string {
  const d = new Date(at);
  return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())} ${pad(d.getUTCHours())}${pad(d.getUTCMinutes())}${pad(d.getUTCSeconds())}`;
}

/** Name of the n-th conflict copy (n = 1 is the plain one). */
export function conflictCopyName(name: string, deviceName: string, at: number, n = 1): string {
  const { stem, ext } = splitExt(name);
  const suffix = ` (conflict from ${cleanDeviceName(deviceName)} ${conflictStamp(at)}${n > 1 ? ` ${n}` : ""})${ext}`;
  const enc = new TextEncoder();
  const room = D.segmentMaxBytes - enc.encode(suffix).length;
  return cutUtf8(stem, Math.max(0, room)) + suffix;
}

export function conflictCopyPath(path: string, deviceName: string, at: number, n = 1): string {
  return joinPath(parentOf(path), conflictCopyName(baseName(path), deviceName, at, n));
}
