// The end of a Markdown text that is still being written, closed where it stands open. Without this a reader sees the
// stars of a bold word, half a link, or a line that is a big heading for a moment because its list has only its dash.

/** Marks alone on the last line: what they begin is not there yet. */
const LONE_MARK = /(^|\n)[ \t]*(?:[-*+]|\d{1,3}[.)]|#{1,6}|>|[-=*_]{1,3}|`{1,2}|\||[-*+][ \t]+\[[ xX]?\]?)[ \t]*$/;
const FENCE = /^ {0,3}(?:`{3,}|~{3,})/;

/** Whether a code block is open at the end: its lines are code, whatever they look like. */
function inFence(text: string): boolean {
  let open = false;
  for (const line of text.split("\n")) if (FENCE.test(line)) open = !open;
  return open;
}

/** Rows of a table before the line that makes them one: they would show as text with bars in it. */
function withoutTableHead(text: string): string {
  const lines = text.replace(/\n$/, "").split("\n");
  let from = lines.length;
  while (from > 0 && /^\s*\|/.test(lines[from - 1]!)) from--;
  if (from === lines.length || lines.length - from > 2) return text;
  const [head, second] = [lines[from]!, lines[from + 1]];
  const cells = (row: string) => row.trim().replace(/^\||\|$/g, "").split("|").length;
  if (second !== undefined && /^\s*\|(?:\s*:?-+:?\s*\|)+\s*$/.test(second) && cells(second) >= cells(head)) return text;
  return lines.slice(0, from).join("\n");
}

const count = (text: string, mark: RegExp): number => (text.match(mark) ?? []).length;

/** Marks at the very end whose word has not begun. */
const WAITING_MARK = /(^|[\s(])(?:\*{1,3}|_{1,3}|~{1,2}|`{1,2})$/;

/** Closes `mark` when it stands open, or drops it when nothing has come after it. */
function closed(text: string, mark: string, open: boolean): string {
  if (!open) return text;
  let bare = text.trimEnd();
  if (bare.endsWith(mark)) return bare.slice(0, -mark.length);
  // The first half of the mark that closes it.
  if (mark.length === 2 && bare.endsWith(mark[0]!)) bare = bare.slice(0, -1);
  return bare + mark;
}

export function mend(text: string): string {
  if (inFence(text)) return text;
  let out = withoutTableHead(text.replace(LONE_MARK, "")).replace(WAITING_MARK, "$1");
  const start = out.lastIndexOf("\n\n") + 1;
  let end = out.slice(start);
  // A link whose address is still on its way is its words.
  end = end.replace(/!?\[([^\]\n]*)\](?:\([^)\n]*)?$/, "$1").replace(/!?\[([^\]\n]*)$/, "$1");
  const ticks = count(end, /`/g);
  if (ticks % 2 === 1) end = closed(end, "`", true);
  else {
    // What stands in code is no mark.
    const words = end.replace(/`[^`]*`/g, "");
    end = closed(end, "**", count(words, /\*\*/g) % 2 === 1);
    end = closed(end, "~~", count(words, /~~/g) % 2 === 1);
    const single = words.replace(/\*\*/g, "");
    if (count(single, /(?<![\w*])\*(?=\S)/g) > count(single, /(?<=\S)\*(?![\w*])/g)) end = closed(end, "*", true);
    if (count(single, /(?<!\w)_(?=\S)/g) > count(single, /(?<=\S)_(?!\w)/g)) end = closed(end, "_", true);
  }
  out = out.slice(0, start) + end;
  return out;
}
