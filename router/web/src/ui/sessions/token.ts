/** The word at the caret that opens a list (Suggest.tsx): a command at the start of a prompt, or a file anywhere. */
export interface Token {
  sign: "/" | "@";
  /** What stands after the sign, up to the caret. */
  letters: string;
  /** Where the sign stands in the text. */
  from: number;
}

export function tokenAt(text: string, caret: number): Token | null {
  const before = text.slice(0, caret);
  const command = /^\/([^\s/]*)$/.exec(before);
  if (command) return { sign: "/", letters: command[1]!, from: 0 };
  const file = /(?:^|[\s(])@([^\s"@]*)$/.exec(before);
  return file ? { sign: "@", letters: file[1]!, from: caret - file[1]!.length - 1 } : null;
}

/** The text with the word at the caret replaced, and where the caret stands then. */
export function putWords(text: string, token: Token, caret: number, words: string): { text: string; caret: number } {
  const after = text.slice(caret);
  // One space between what was put in and what follows it.
  const rest = words.endsWith(" ") && /^\s/.test(after) ? after.slice(1) : after;
  return { text: text.slice(0, token.from) + words + rest, caret: token.from + words.length };
}
