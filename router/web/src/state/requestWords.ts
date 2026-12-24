import type { AcpToolCallUpdate } from "../contract.ts";
import { isObject } from "../lib/isObject.ts";

// What a tool wants to do, in words, with nothing hidden (contracts/DECISIONS.md D-413, auth.md §9): the command or the
// files stand in a box of their own, exactly as the agent sent them, and every other field of the input is listed under
// it by its name. An input of another shape is shown whole, as JSON. Nothing here is shortened: a screen that folds a
// long box shows no Allow beside it until it is open.

export interface RequestField {
  name: string;
  value: string;
}

export interface RequestWords {
  /** The agent's own title for the call. */
  title: string;
  command: string | null;
  files: string[];
  rest: RequestField[];
  /** The whole input, for a shape without a command or a file; undefined when the agent sent none. */
  whole: unknown;
}

const COMMAND = ["command", "cmd"];
const FILE = ["file_path", "notebook_path", "path", "paths", "files"];

const isText = (v: unknown): v is string => typeof v === "string";

/** A value as it is: text stays text, everything else is JSON. */
function shown(v: unknown): string {
  return isText(v) ? v : (JSON.stringify(v, null, 2) ?? String(v));
}

export function requestWords(call: Pick<AcpToolCallUpdate, "title" | "rawInput"> | null | undefined): RequestWords {
  const title = isText(call?.title) && call.title ? call.title : "Use a tool";
  const input = call?.rawInput;
  const words: RequestWords = { title, command: null, files: [], rest: [], whole: undefined };
  if (!isObject(input)) return { ...words, whole: input };
  for (const [name, value] of Object.entries(input)) {
    if (words.command === null && COMMAND.includes(name) && isText(value)) words.command = value;
    else if (FILE.includes(name) && isText(value)) words.files.push(value);
    else if (FILE.includes(name) && Array.isArray(value) && value.length > 0 && value.every(isText)) words.files.push(...value);
    else words.rest.push({ name, value: shown(value) });
  }
  if (words.command === null && words.files.length === 0) return { title, command: null, files: [], rest: [], whole: input };
  return words;
}

/** How many lines a box holds: more than its place shows, and it is folded. */
export const lineCount = (text: string): number => text.split("\n").length;
