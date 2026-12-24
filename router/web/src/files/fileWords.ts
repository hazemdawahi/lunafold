import type { HistoryVersion, Lock } from "../contract.ts";
import { oneLine, relativeTime } from "../lib/format.ts";

// What the screens of a project's files say about a file: when a version was made, who has the file in use, and which
// machine wrote what. A machine's or an app's name in them is remote text: draw it with Sentence or RemoteText.

const dayOf = (at: number) => {
  const d = new Date(at);
  return Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()) / 86_400_000;
};

/**
 * When something was, as one says it: "Today 20:31", "Yesterday 18:40", "Dec 18, 09:12", and with the year for one
 * before this year. The day and the time do not break inside themselves. `locale` is for the tests.
 */
export function dayAndTime(at: number, now: number, locale?: string): string {
  const then = new Date(at);
  const time = oneLine(then.toLocaleTimeString(locale, { timeStyle: "short" }));
  const days = dayOf(now) - dayOf(at);
  if (days === 0) return `Today ${time}`;
  if (days === 1) return `Yesterday ${time}`;
  const year = then.getFullYear() === new Date(now).getFullYear() ? {} : ({ year: "numeric" } as const);
  return `${oneLine(then.toLocaleDateString(locale, { month: "short", day: "numeric", ...year }))}, ${time}`;
}

/** The same within a sentence: "today 20:31". */
export function inSentence(at: number, now: number, locale?: string): string {
  return dayAndTime(at, now, locale).replace(/^(Today|Yesterday)/, (word) => word.toLowerCase());
}

/** So many folders of a path are said in one line. */
const PLACE_MAX = 4;

/**
 * Where a file is, in one line: "shop / docs". Of a deep path the project and the two folders right around the file say
 * most: "shop / … / forms / addresses".
 */
export function placeOf(top: string, folders: readonly string[]): string {
  const all = [top, ...folders].filter(Boolean);
  return (all.length > PLACE_MAX ? [all[0], "…", ...all.slice(-2)] : all).join(" / ");
}

/** What made a version, where it was not a plain change. */
const OPS: Record<string, string> = {
  mkdir: "created",
  delete: "deleted",
  move_in: "moved here",
  move_out: "moved away",
  copy_in: "copied here",
  restore: "restored",
};

export function versionOp(v: Pick<HistoryVersion, "op">): string | null {
  return OPS[v.op] ?? null;
}

/** The words that a person or a tool gave a version; the page's own ("web upload", "restore") say nothing new. */
export function versionNote(v: Pick<HistoryVersion, "message">): string | null {
  const text = v.message?.trim() ?? "";
  return text === "" || text === "restore" || text.startsWith("web ") ? null : text;
}

type Held = Pick<Lock, "reason" | "holder">;

/** Who has a file in use, to stand after its size: "in use by Files app", "being edited in Safari on iPhone". */
export function lockWords({ reason, holder }: Held): string {
  switch (reason) {
    case "agent_writing":
      return `being written by an agent on ${holder.name}`;
    case "uploading":
      return `being written by ${holder.name}`;
    case "editing":
      return `being edited in ${holder.name}`;
    default:
      return holder.kind === "web_session" ? `open in another app from ${holder.name}` : `in use by ${holder.name}`;
  }
}

/** The same at the start of a line: "In use by Files app". */
export function lockLine(l: Held): string {
  const words = lockWords(l);
  return `${words.charAt(0).toUpperCase()}${words.slice(1)}`;
}

/** The same as a sentence of its own, for the file, or for the whole folder it holds. */
export function lockSentence(l: Held, whole = false): string {
  return `${lockLine(l)}${whole ? ": the whole folder" : ""}.`;
}

/** "It ends in 8 min": a lock ends by itself. */
export function lockEnds(l: Pick<Lock, "expiresAt">, now: number): string {
  return `ends ${oneLine(relativeTime(Math.max(l.expiresAt, now + 60_000), now))}`;
}

/** The mark of a file that other machines changed at the same moment; `copies` are the versions kept beside it. */
export function changedTwice(copies: number): string {
  return copies === 1 ? "Changed on 2 machines" : `${copies + 1} versions to choose from`;
}
