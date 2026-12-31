import { D, type DeviceSync } from "../contract.ts";
import type { Machine } from "./machines.ts";
import { sinceWords } from "./words.ts";

// What a list of machines says of a machine's files, and Home: only what stays wrong. That all is in sync, or on its way,
// is on the machine's own page (syncWords.ts). A hub that does not know a machine's files says nothing of them, and then
// nothing is said here either.

/** A number as the reader writes it: "8,100". */
export const countWords = (n: number, locale?: string): string => n.toLocaleString(locale);

export const DAY_MS = 86_400_000;

/**
 * A moment inside a sentence: "18:20" for today, "yesterday, 18:20", else "Dec 16". One that is still to come has its time
 * for a whole day ahead: the next midnight needs no date. `locale` is for the tests; the page uses the browser's.
 */
export function momentWords(at: number, now: number, locale?: string): string {
  const clock = () => new Date(at).toLocaleTimeString(locale, { timeStyle: "short" });
  if (at > now) return at - now < DAY_MS ? clock() : sinceWords(at, now, locale).slice("since ".length);
  const yesterday = new Date(now);
  yesterday.setDate(yesterday.getDate() - 1);
  if (new Date(at).toDateString() === yesterday.toDateString()) return `yesterday, ${clock()}`;
  return sinceWords(at, now, locale).slice("since ".length);
}

/** How many of its files the hub has refused for so long that a list says it. */
function refusedLong({ problems = [], problemCount = 0 }: DeviceSync, now: number): number {
  const long = problems.filter((p) => now - p.since >= D.webRefusedShowAfterMs).length;
  // The hub names only the oldest.
  return long > 0 && long === problems.length ? Math.max(long, problemCount) : long;
}

/** What is wrong with a machine's files for longer, a few words beside its name; null when nothing is. */
export function syncAlert(m: Pick<Machine, "device">, now: number, locale?: string): string | null {
  if (m.device?.waitsForYes) return "Waits for your yes";
  const sync = m.device?.fileSync;
  if (!sync || sync.state === "unknown") return null;
  if (sync.state === "folder_missing") return "Its folder is missing";
  if (sync.state === "paused" && sync.pausedReason === "space_too_large") return "Too big for its disk";
  if (sync.state === "paused") return sync.pausedUntil ? `Sync paused until ${momentWords(sync.pausedUntil, now, locale)}` : "Sync paused";
  const refused = refusedLong(sync, now);
  return refused > 0 ? `${countWords(refused, locale)} ${refused === 1 ? "file is" : "files are"} only there` : null;
}

/** "212 changes behind": where the next session picks its machine. */
export function behindWords(m: Pick<Machine, "device">, locale?: string): string | null {
  const sync = m.device?.fileSync;
  if (sync?.state !== "behind" || sync.down === 0) return null;
  return `${countWords(sync.down, locale)} ${sync.down === 1 ? "change" : "changes"} behind`;
}
