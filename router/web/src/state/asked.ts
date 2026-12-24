import type { AcpToolCallUpdate } from "../contract.ts";
import { isObject } from "../lib/isObject.ts";
import { diffOf, wordsGone, type DiffRow } from "./diff.ts";
import { requestWords, type RequestField } from "./requestWords.ts";

// A request as its card shows it (ui/shared/RequestWords.tsx), with nothing of its input left out (contracts/auth.md §9,
// DECISIONS.md D-413). What it is about stands in a box, as the agent sent it: the command, the files, an address. A
// change to a file is the lines that go and the lines that come, a plan is its own text, and every other field stands
// under it by its name.

export type AskedCall = Pick<AcpToolCallUpdate, "title" | "rawInput"> & Partial<Pick<AcpToolCallUpdate, "kind" | "content">>;

export interface AskedChange {
  path: string;
  /** Every line of the change, the ones that stay too. A line that comes has its new words marked. */
  rows: DiffRow[];
  /** The whole text of a file, and nobody says what was there before. */
  plain: boolean;
}

export interface Asked {
  /** What is asked, for the words of the card (ui/home/words.ts): ACP's kind, or a closer one where the input says more. */
  kind: string | null;
  box: string | null;
  /** The box holds a command. */
  command: boolean;
  /** The files beside a command, in a box of their own. */
  files: string | null;
  change: AskedChange | null;
  plan: string | null;
  rest: RequestField[];
}

const isText = (v: unknown): v is string => typeof v === "string";
const json = (v: unknown): string => JSON.stringify(v, null, 2) ?? String(v);

/** The names a whole new text of a file comes under. */
const NEW_TEXT = ["content", "file_text", "file_content"];
/** What a look at the web or a search is about. */
const ABOUT = ["url", "query", "pattern"];
/** These say something only when they are on: off is what the tool does without them. */
const OFF = new Set(["replace_all", "run_in_background"]);

/** A piece of a line without the spaces at its two ends. */
function inked(text: string, from: number, to: number): [number, number] {
  const piece = text.slice(from, to);
  return [from + piece.length - piece.trimStart().length, to - piece.length + piece.trimEnd().length];
}

/** Every line of a change. A diff leaves out lines that stay; a request leaves out none. */
function allRows(oldText: string | null, newText: string): DiffRow[] {
  const lines = newText.split("\n");
  const rows = diffOf(oldText, newText).rows.flatMap((row): DiffRow[] =>
    row.kind === "gap" ? Array.from({ length: row.hidden ?? 0 }, (_, i) => ({ kind: "same", line: null, at: row.at + i, text: lines[row.at + i] ?? "" })) : [row],
  );
  // Lines that come stand under the ones they take the place of, one for one: what of them is new is marked.
  let gone: string[] = [];
  return rows.map((row) => {
    if (row.kind === "removed") gone.push(row.text);
    else if (row.kind === "same") gone = [];
    if (row.kind !== "added") return row;
    const was = gone.shift();
    const marks = was === undefined ? [] : wordsGone(row.text, was).map(([from, to]) => inked(row.text, from, to));
    return marks.length > 0 ? { ...row, marks } : row;
  });
}

/** What the file says now, where the agent has read it for this request. */
function textBefore(content: unknown, path: string, newText: string): string | null {
  const seen = Array.isArray(content) ? content.find((c) => isObject(c) && c.type === "diff" && c.path === path && c.newText === newText) : undefined;
  return isObject(seen) && isText(seen.oldText) ? seen.oldText : null;
}

/** The change of one file, and the fields that hold it; null when the input is no change that lines can show. */
function changeOf(path: string, call: AskedCall): { change: AskedChange; fields: string[]; whole: boolean } | null {
  const input = call.rawInput as Record<string, unknown>;
  const { old_string: was, new_string: now } = input;
  const edit = isText(was) && isText(now);
  const field = edit ? undefined : NEW_TEXT.find((name) => isText(input[name]));
  if (!edit && field === undefined) return null;
  const newText = edit ? now : (input[field!] as string);
  const rows = allRows(edit ? was : textBefore(call.content, path, newText), newText);
  // Two texts that differ only where lines do not show it (the end of the last line): their names and values say it.
  if (rows.every((row) => row.kind === "same")) return null;
  return { change: { path, rows, plain: !edit && rows.every((row) => row.kind === "added") }, fields: edit ? ["old_string", "new_string"] : [field!], whole: !edit };
}

export function askedOf(call: AskedCall | null | undefined): Asked {
  const { command, files, rest, whole } = requestWords(call);
  const said = rest.filter((f) => !(OFF.has(f.name) && f.value === "false"));
  const asked: Asked = { kind: isText(call?.kind) ? call.kind : null, box: command, command: command !== null, files: null, change: null, plan: null, rest: said };
  if (command !== null) return { ...asked, files: files.length > 0 ? files.join("\n") : null };
  if (files.length > 0) {
    const found = files.length === 1 ? changeOf(files[0]!, call!) : null;
    if (!found) return { ...asked, box: files.join("\n") };
    return { ...asked, kind: found.whole && asked.kind === "edit" ? "write" : asked.kind, change: found.change, rest: said.filter((f) => !found.fields.includes(f.name)) };
  }
  if (!isObject(whole)) return { ...asked, box: whole === undefined ? null : isText(whole) ? whole : json(whole) };
  // Neither a command nor a file: names and values, and over them what the names already say it is about.
  const list = (but?: string): RequestField[] => Object.entries(whole).flatMap(([name, v]) => (name === but ? [] : [{ name, value: isText(v) ? v : json(v) }]));
  if (asked.kind === "switch_mode") {
    if (isText(whole.plan) && whole.plan.trim()) return { ...asked, kind: "plan", plan: whole.plan, rest: list("plan") };
    return { ...asked, kind: call?.title === "EnterPlanMode" ? "enter_plan" : asked.kind, rest: list() };
  }
  const about = ABOUT.find((name) => isText(whole[name]) && whole[name].trim() !== "");
  return about === undefined ? { ...asked, rest: list() } : { ...asked, box: whole[about] as string, rest: list(about) };
}
