import type { AppPassword, Passkey, WebSession } from "../../contract.ts";
import { relativeTime } from "../../lib/format.ts";

// The words of Settings. `locale` is for the tests; the page uses the browser's.

const MONTH = 30 * 86_400_000;

/** "Dec 2", with the year when it is not this one. */
export function dayWords(at: number, now: number, locale?: string): string {
  const then = new Date(at);
  return then.toLocaleDateString(locale, { month: "short", day: "numeric", ...(then.getFullYear() === new Date(now).getFullYear() ? {} : { year: "numeric" }) });
}

/** "10:34 AM" on one line: the time alone, for what ends within the hour. */
export const timeWords = (at: number, locale?: string): string => new Date(at).toLocaleTimeString(locale, { timeStyle: "short" }).replace(/\s/g, String.fromCharCode(160));

/** "just now", "4 d ago", and the day once it is long ago; null is never. */
export const lately = (at: number, now: number, locale?: string): string => (now - at < MONTH ? relativeTime(at, now) : dayWords(at, now, locale));

/** "Used 4 d ago". */
export const usedWords = (at: number | null, now: number, locale?: string): string => (at === null ? "Not used yet" : `Used ${lately(at, now, locale)}`);

/** "iPhone", "iPhone and Studio MacBook", "iPhone and 2 more". The names are remote text. */
export function namesInShort(names: readonly string[]): string {
  return names.length <= 2 ? names.join(" and ") : `${names[0]} and ${names.length - 1} more`;
}

/** The one that is in use here comes first. */
export function ownFirst<T>(list: readonly T[], isOwn: (x: T) => boolean): T[] {
  return [...list.filter(isOwn), ...list.filter((x) => !isOwn(x))];
}

/** What stands beside Passkeys in Settings: the one this browser signed in with, then the others. */
export function passkeysInShort(list: readonly Passkey[], current: string | null): string {
  return namesInShort(ownFirst(list, (p) => p.passkeyId === current).map((p) => p.name)) || "None";
}

/** What stands beside Signed-in browsers. */
export function browsersInShort(list: readonly WebSession[]): string {
  const others = list.filter((s) => !s.current).length;
  return others === 0 ? "Only this one" : `This one and ${others} more`;
}

/** What stands beside File apps: the names of the app passwords. */
export function appsInShort(list: readonly AppPassword[]): string {
  return namesInShort(list.map((p) => p.name)) || "None yet";
}
