// What a session began with, for the sessions that this page has started: until the agent gives one a title of its own,
// the first line of its first message says best what it is about. In this page's memory only.

/** In place of a session's id: the one that is on its way. */
export const STARTING = "starting";

/** So much of a line is a title; the page cuts what does not fit its place. */
const LONGEST = 120;

const words = new Map<string, string>();

/** Notes the first message of a session. One without words has no title in them. */
export function noteFirstWords(sessionId: string, text: string): void {
  const line = text.trim().split("\n")[0]!.trim();
  if (line) words.set(sessionId, line.length > LONGEST ? `${line.slice(0, LONGEST).trimEnd()}…` : line);
  else words.delete(sessionId);
}

export const firstWordsOf = (sessionId: string): string | null => words.get(sessionId) ?? null;

export const forgetFirstWords = (): void => words.clear();
