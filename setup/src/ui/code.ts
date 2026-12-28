// A link as a code to scan, whole in the window, or the link itself where no code fits.
import type { FitCode } from "../lib/qr.ts";
import { lay, type Look, widthOf } from "./look.ts";

/** What stands over a code, and what stands over the link when there is none. Without `open` the link stands above already. */
export interface OverCode {
  scan: string;
  open?: string;
}

/** White on black whatever the colors of the terminal: a code in other colors, or turned around, is not read everywhere. */
const FIXED = "\u001b[38;5;231;48;5;16m";
const RESET = "\u001b[0m";
/** The blocks draw the white parts. In dark ink on a light background they have to draw the black ones. */
const TURNED: Record<string, string> = { "█": " ", " ": "█", "▀": "▄", "▄": "▀" };

const drawn = (look: Look, row: string): string => {
  if (look.color) return `${FIXED}${row}${RESET}`;
  return look.background === "light" ? [...row].map((block) => TURNED[block] ?? block).join("") : row;
};

/** The lines over the waiting line, whose words are `words`, for the window as it is now. */
export function codeLines(look: Look, link: string, fit: FitCode | undefined, over: OverCode | undefined, words: string): string[] {
  // Where nothing moves, the words take all the rows they need, and the cursor stands on one more.
  const under = look.color ? 0 : lay(look, words).length;
  const say = (text: string | undefined) => (text === undefined ? [] : lay(look, text));
  // A link that is longer than the window takes more than one row.
  const rowsOf = (lines: string[]) => lines.reduce((rows, line) => rows + Math.max(1, Math.ceil(widthOf(line) / look.columns())), 0);
  const fitted = (words: string[]) => (look.draws ? fit?.(link, { columns: look.columns(), rows: look.rows() - under - rowsOf(words) }) : undefined);
  // A smaller code before one without its words. Words that would leave the window are left out, their last line last: it can
  // be the link.
  let code: ReturnType<typeof fitted>;
  for (const said of [say(over?.scan), say(over?.scan.split("\n").at(-1)), []]) {
    code = fitted(said);
    if (code?.lines) return [...said, ...code.lines.map((row) => `  ${drawn(look, row)}`)];
  }
  const larger = code && `Make this window larger (${code.need.columns} x ${code.need.rows + under}) and a code to scan appears.`;
  const bare = over !== undefined && over.open === undefined ? [] : [...say(over?.open), ...lay(look, link)];
  return [...bare, ...say(larger)];
}
