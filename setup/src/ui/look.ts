// What setup's lines look like: the marks, the colors of the logo, and where a text breaks. Nothing here prints.
import { stripVTControlCharacters } from "node:util";
import type { Problem } from "../io/types.ts";
import { onWindows } from "../lib/windows.ts";

/** What a stream can show. */
export interface Look {
  /** Escape codes: colors, and lines that change. Not with NO_COLOR, not in a pipe, not where TERM is dumb. */
  color: boolean;
  /** More than ASCII. A locale that is not set counts as UTF-8. */
  unicode: boolean;
  /** A code to scan: any terminal that has the blocks for it, with NO_COLOR too. */
  draws: boolean;
  /** What COLORFGBG says; most terminals do not set it. */
  background: "dark" | "light" | null;
  /** Infinity in a pipe: nothing is wrapped there, because a log is searched by its sentences. */
  columns(): number;
  rows(): number;
}

type Stream = Partial<Pick<NodeJS.WriteStream, "isTTY" | "columns" | "rows">>;

export function lookOf(stream: Stream, env: Readonly<Record<string, string | undefined>> = process.env): Look {
  const terminal = stream.isTTY === true;
  const escapes = terminal && env.TERM !== "dumb";
  const locale = env.LC_ALL || env.LC_CTYPE || env.LANG || "";
  const unicode = locale === "" || /utf-?8/i.test(locale);
  const ground = /;(\d+)$/.exec(env.COLORFGBG ?? "")?.[1];
  return {
    color: escapes && !env.NO_COLOR,
    unicode,
    draws: escapes && unicode,
    background: ground === undefined ? null : ground === "7" || ground === "15" ? "light" : "dark",
    // A terminal that does not know its size says 0.
    columns: () => (terminal ? stream.columns || 80 : Infinity),
    rows: () => (terminal ? stream.rows || 24 : Infinity),
  };
}

/** Numbers of the 256 colors: for a background that nobody named (they read on both), for a dark one, for a light one. */
const COLORS = {
  violet: [99, 141, 62],
  gold: [172, 221, 136],
  green: [35, 114, 29],
  red: [203, 210, 160],
  grey: [244, 245, 243],
} as const;
export type Color = keyof typeof COLORS;

export function paint(look: Look, color: Color, text: string): string {
  if (!look.color) return text;
  return `\u001b[38;5;${COLORS[color][look.background === null ? 0 : look.background === "dark" ? 1 : 2]}m${text}\u001b[39m`;
}
export const bold = (look: Look, text: string): string => (look.color ? `\u001b[1m${text}\u001b[22m` : text);

/**
 * A text without escape sequences and control characters, but for its line ends: names and answers come from outside.
 * The marks that turn the direction of writing go too, because they show a name as another one.
 */
export const plain = (text: string): string =>
  stripVTControlCharacters(text)
    .replaceAll("\t", " ")
    .replace(/(?!\n)[\p{Cc}\u2028\u2029\u202a-\u202e\u2066-\u2069]/gu, "");

/** A name that somebody else chose (an account, a workspace, a computer): one line of it, and no command in it. */
export const oneLine = (text: string): string => text.replace(/[\s\p{C}`]+/gu, " ").trim();

const NO_ROOM = /[\p{M}\u200b-\u200f\ufe0f]/u;
const WIDE = /[\u1100-\u115f\u2e80-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe6f\uff00-\uff60\uffe0-\uffe6\u{20000}-\u{3fffd}]|\p{Emoji_Presentation}/u;
/** The columns a line takes on the screen; its colors take none. */
export function widthOf(line: string): number {
  let columns = 0;
  for (const c of stripVTControlCharacters(line)) columns += NO_ROOM.test(c) ? 0 : WIDE.test(c) ? 2 : 1;
  return columns;
}

/** Whole `commands`, links, and words that a no-break space holds together. */
const WORDS = /(?:`[^`]*`|[^ ])+/g;
/** With color a command needs no backticks. */
const bare = (look: Look, text: string): string => (look.color ? text.replace(/`([^`]*)`/g, "$1") : text);

/** Breaks a text at its spaces. A line that begins with a space is as its caller laid it out: it stays whole. */
function wrap(look: Look, text: string, width: number): string[] {
  return plain(text)
    .split("\n")
    .flatMap((paragraph) => {
      if (paragraph.startsWith(" ") || widthOf(bare(look, paragraph)) <= width) return [paragraph];
      const lines: string[] = [];
      let line = "";
      for (const word of paragraph.match(WORDS) ?? []) {
        const longer = line === "" ? word : `${line} ${word}`;
        if (line !== "" && widthOf(bare(look, longer)) > width) {
          lines.push(line);
          line = word;
        } else line = longer;
      }
      return [...lines, line];
    });
}

/** One line with its commands in violet; `rest` paints the other words. */
export function styled(look: Look, line: string, rest: (text: string) => string = (text) => text): string {
  const shown = line.replaceAll("\u00a0", " ");
  if (!look.color) return shown;
  return shown
    .split(/(`[^`]*`)/)
    .map((part) => (/^`[^]*`$/.test(part) ? paint(look, "violet", part.slice(1, -1)) : part === "" ? "" : rest(part)))
    .join("");
}

/** Windows' own PowerShell runs no script until its user allows it, and `npx` is one there: every text says `npx.cmd` (D-862). */
export const forHere = (text: string): string => (onWindows() ? text.replace(/\bnpx(?= (?:--yes )?(?:lunafold|wrangler)\b)/g, "npx.cmd") : text);

/** What stands before the first line of a text. */
export interface Sign {
  text: string;
  painted: string;
}
export interface Layout {
  sign?: Sign;
  /** Spaces before the lines, where no sign stands; lines after a sign's stand under its text. */
  indent?: number;
  paint?: (text: string) => string;
}
/** A text as the lines of the screen: a margin of two, at most 64 characters, wrapped to the window. */
export function lay(look: Look, text: string, { sign, indent = 4, paint: rest }: Layout = {}): string[] {
  const pad = sign === undefined ? indent : widthOf(sign.text) + 3;
  const width = look.columns() === Infinity ? Infinity : Math.min(Math.max(look.columns(), 40) - 4, 64);
  return wrap(look, forHere(text), width - (pad - 2)).map((line, i) => {
    if (i === 0 && sign !== undefined) return `  ${sign.painted} ${styled(look, line, rest)}`;
    return line === "" ? "" : `${" ".repeat(pad)}${styled(look, line, rest)}`;
  });
}

const MARKS = {
  done: ["✓", "ok", "green"],
  look: ["!", "!", "gold"],
  failed: ["×", "x", "red"],
} as const;
/** A result, with its mark. */
export function marked(look: Look, mark: keyof typeof MARKS, text: string): string[] {
  const [sign, ascii, color] = MARKS[mark];
  const shown = look.unicode ? sign : ascii;
  return lay(look, text, { sign: { text: shown, painted: paint(look, color, shown) } });
}

/** Every error of setup: what happened, why when that adds something, and the one command or step that helps. */
export const problemLines = (look: Look, { what, why, fix }: Problem): string[] => [
  ...marked(look, "failed", what),
  ...(why ? lay(look, `Why: ${why}`) : []),
  ...(fix ? lay(look, `Fix: ${fix}`) : []),
];

// ---- what other programs print ------------------------------------------------------------------------------------

const HIDDEN = "(hidden)";
/** 20 characters or more without a break, small letters with capitals or digits among them. */
const tokenLike = (run: string): boolean => run.split("/").some((part) => part.length >= 20 && /[a-z]/.test(part) && /[A-Z\d]/.test(part));

/** What another program printed, without what may be secret: the code in a link, an email address, a token. */
export const cleaned = (text: string): string =>
  plain(text.replace(/\r\n?/g, "\n")).replace(/[^\s"'`<>()[\]{},;]+/g, (word) => {
    let shown = word.replace(/(https?:[^?#]*)[?#].*/i, "$1");
    if (shown.includes("@")) shown = shown.replace(/[^@:=/]+@[\w.-]+\.[a-z]{2,}(?![\w-])/gi, HIDDEN);
    return shown.replace(/[\w+/=-]{20,}/g, (run) => (tokenLike(run) ? HIDDEN : run));
  });

/** Lines at the end of an output that name a log, a bug tracker or a place in the code. */
const NOISE = /\blogs? (?:was|were|of|can|file)\b|\bopen an issue\b|\bis a bug\b|^at \S.*:\d+|^Node\.js v\d/i;
/** The last line of an output that says something, for a "Why:"; cleaned, without marks before it. */
export function lastUsefulLine(output: string): string | null {
  const lines = cleaned(output).split("\n").map((line) => line.replace(/^(?:[^\p{L}\d(]|(?:npm )?err(?:or|!)(?![\p{L}\d])|fatal:)+/iu, "").trim());
  return lines.findLast((line) => /\p{L}{2}/u.test(line) && !NOISE.test(line)) ?? null;
}
