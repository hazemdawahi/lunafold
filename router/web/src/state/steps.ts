import type { AcpContentBlock } from "../contract.ts";
import { baseName } from "../files/paths.ts";
import { isObject } from "../lib/isObject.ts";
import type { BlockOf, ToolState } from "./chatView.ts";
import { diffOf, type Diff } from "./diff.ts";
import { requestWords, type RequestField } from "./requestWords.ts";
import { plural } from "./words.ts";

// What an agent did, one tool call at a time (stream.md §8.3), and the few words that stand for several in a row:
// "Read 3 files", "Edited 2 files", "Ran npm test". Paths keep their tokens here (render/tokens.ts shows them).
//
// A call reaches the page twice: from the running agent, whose content is what was asked until something comes back, and
// from the transcript (agents.md §3.3), where the call holds a change and its result only says that it was made.

export type ToolBlock = BlockOf<"tool">;
/** What folds into one row: looking around, changing files, running commands, and everything else. */
export type StepGroup = "look" | "edit" | "run" | "other";

export interface DiffPiece {
  path: string;
  /** Null for a file that was not there before. */
  oldText: string | null;
  newText: string;
  /** Where it begins in the file, when the agent says so. */
  line: number | null;
}

type Picture = Extract<AcpContentBlock, { type: "image" }>;

export interface Step {
  id: string;
  group: StepGroup;
  /** The kind of the tool (ACP), and `web` for a search of the web. */
  kind: string;
  /** The agent's own name for the call. */
  title: string;
  /** What it is about where no file says it: a pattern, an address, a query, else its title. */
  about: string;
  /** A tool of the agent's own in words ("New task", "Fix the sum"); null for every other one. */
  own: OwnWords | null;
  /** `open`: the agent has not said how it ended. `refused`: the owner said no, so it was never done. */
  status: "running" | "done" | "failed" | "refused" | "open" | "stopped";
  files: string[];
  diffs: DiffPiece[];
  command: string | null;
  /** The number a command ended with, when it failed. */
  exit: number | null;
  /** The part of a file that was read, with the number of its first line. */
  read: { from: number; text: string } | null;
  /** The plan that ends Plan mode, as Markdown. */
  plan: string | null;
  /** What it answered, as plain text. */
  output: string;
  pictures: Picture[];
  /** What of its answer has no shape of its own here: shown by its type. */
  others: AcpContentBlock[];
  /** Every field of its input that nothing else shows. */
  rest: RequestField[];
  /** Its whole input, where that is no list of fields. */
  whole: unknown;
  truncated: boolean;
}

const GROUP: Record<string, StepGroup> = { read: "look", search: "look", fetch: "look", web: "look", edit: "edit", delete: "edit", move: "edit", execute: "run" };

const text = (v: unknown): string => (typeof v === "string" ? v : "");
const list = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);
const unique = (values: string[]): string[] => [...new Set(values.filter(Boolean))];

// Colours and cursor moves of a terminal, and what a progress line wrote over.
// eslint-disable-next-line no-control-regex
const ANSI = /\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)|\u001b\[[0-?]*[ -/]*[@-~]|\u001b[@-Z\\-_]/g;
export function plainOutput(s: string): string {
  const clean = s.includes("\u001b") ? s.replace(ANSI, "") : s;
  return clean.includes("\r")
    ? clean
        .replace(/\r\n/g, "\n")
        .split("\n")
        .map((line) => line.slice(line.replace(/\r+$/, "").lastIndexOf("\r") + 1).replace(/\r/g, ""))
        .join("\n")
    : clean;
}

/** The fields of an edit's input that its diff shows already. */
const SHOWN_BY_DIFF = new Set(["old_string", "new_string", "content", "edits", "old_str", "new_str", "file_text", "file_content"]);
/** What a change answers when it was made: its lines say more. */
const MADE = /^(?:The file .+ has been (?:updated|created|overwritten)|File created successfully at|Applied \d+ edits? to )/;
const EXIT = /^Exit code (\d+)(?:\n|$)/;
/** What stands in the place of an answer when the owner said no in a terminal. */
const REFUSED = /^The user doesn't want to (?:proceed with this tool use|take this action)/;

/** A value of an input: text as it is, a list of words as words, everything else as JSON. */
const valueWords = (v: unknown): string => (typeof v === "string" ? v : Array.isArray(v) && v.length > 0 && v.every((x) => typeof x === "string") ? v.join(", ") : (JSON.stringify(v) ?? String(v)));

type Item = Record<string, unknown>;
const itemsOf = (s: ToolState | null): Item[] => list(s?.content).filter(isObject);
const isDiff = (item: Item): boolean => item.type === "diff" && typeof item.newText === "string";

/** Output that a running agent put into a fence, so that no page reads it as Markdown. */
const unfenced = (s: string): string => /^(`{3,})[^\n]*\n([\s\S]*?)\n?\1\s*$/.exec(s)?.[2] ?? s;

/** A file as the agent reads it: a number before each line. The numbers stand beside the text then, and not in it. */
function numbered(s: string): { read: Step["read"]; rest: string } | null {
  const lines = s.split("\n");
  const out: string[] = [];
  let from = 0;
  for (const line of lines) {
    const m = /^\s*(\d+)(?:\t|→)(.*)$/.exec(line);
    if (!m) break;
    if (out.length === 0) from = Number(m[1]);
    else if (Number(m[1]) !== from + out.length) break;
    out.push(m[2]!);
  }
  return out.length === 0 ? null : { read: { from, text: out.join("\n") }, rest: lines.slice(out.length).join("\n").trim() };
}

interface OwnWords {
  verb: string;
  what: string | null;
  /** The field of the input that says it. */
  field: string;
}

/** The agent's tools for itself and for its owner, by what they are about: their names are the agent's, not words. */
function ownWords(title: string, input: Record<string, unknown>): OwnWords | null {
  const asked = list(input.questions).filter(isObject).flatMap((q) => (text(q.question) ? [text(q.question)] : []));
  if (asked.length > 0) return { verb: asked.length === 1 ? "Asked:" : `Asked ${asked.length} questions`, what: asked.length === 1 ? asked[0]! : null, field: "questions" };
  if (text(input.plan).trim()) return { verb: "The plan", what: null, field: "plan" };
  if (title === "EnterPlanMode") return { verb: "Began to plan", what: null, field: "" };
  if (text(input.skill)) return { verb: "Used the skill", what: text(input.skill), field: "skill" };
  if (/^(?:TaskCreate$|Create task)/.test(title) && text(input.subject)) return { verb: "New task:", what: text(input.subject), field: "subject" };
  if (/^(?:TaskUpdate$|Update task)/.test(title)) return { verb: "Went on with a task", what: null, field: "" };
  if (/^(?:TaskList|TaskGet|List tasks|Get task)$/.test(title)) return { verb: "Looked at its tasks", what: null, field: "" };
  if (/^(?:BashOutput|TaskOutput)$/.test(title)) return { verb: "Looked at a running command", what: null, field: "" };
  if (/^(?:KillShell|KillBash|TaskStop)$/.test(title)) return { verb: "Stopped a running command", what: null, field: "" };
  return null;
}

const known = new WeakMap<ToolBlock, Step>();

export function stepOf(b: ToolBlock): Step {
  let step = known.get(b);
  if (!step) known.set(b, (step = readStep(b)));
  return step;
}

function readStep(b: ToolBlock): Step {
  const all: ToolState = { ...(b.call ?? {}), ...(b.live ?? {}), ...(b.result ?? {}) };
  const input = isObject(all.rawInput) ? all.rawInput : {};
  const given = text(all.kind) || "other";
  const kind = given === "fetch" && text(input.query) && !text(input.url) ? "web" : given;
  let status: Step["status"] = b.stopped ? "stopped" : all.status === "failed" ? "failed" : all.status === "completed" || b.result !== null ? "done" : b.live ? "running" : "open";
  const ended = status === "failed" || status === "done";

  // The newest word on it, and the change from whichever of them has it.
  const states = [b.result, b.live, b.call].map(itemsOf);
  const changes = states.map((items) => items.filter(isDiff)).find((items) => items.length > 0) ?? [];
  const newest = states.find((items) => items.length > 0) ?? [];
  const asked = new Set(Object.values(input).filter((v) => typeof v === "string").map((v) => v.trim()));

  const diffs: DiffPiece[] = [];
  const pictures: Picture[] = [];
  const others: AcpContentBlock[] = [];
  const output: string[] = [];
  const locations = list(all.locations).filter(isObject);
  const lineOf = (path: string) => locations.find((l) => l.path === path && typeof l.line === "number")?.line as number | undefined;
  for (const item of [...changes, ...newest.filter((x) => !isDiff(x))]) {
    if (isDiff(item)) {
      const path = text(item.path);
      diffs.push({ path, oldText: typeof item.oldText === "string" ? item.oldText : null, newText: item.newText as string, line: lineOf(path) ?? null });
    } else if (item.type === "terminal") others.push({ type: "text", text: "[terminal output]" });
    else if (item.type === "content" && isObject(item.content)) {
      const block = item.content as unknown as AcpContentBlock;
      if (block.type === "image") pictures.push(block);
      else if (block.type !== "text") others.push(block);
      else {
        const words = unfenced(block.text);
        // Until something comes back, the content of a call is its input once more.
        if (ended || !asked.has(words.trim())) output.push(words);
      }
    }
  }
  if (output.length === 0 && all.rawOutput !== undefined && all.rawOutput !== null && diffs.length + pictures.length + others.length === 0) {
    output.push(typeof all.rawOutput === "string" ? all.rawOutput : (JSON.stringify(all.rawOutput, null, 2) ?? ""));
  }

  const words = requestWords(all as { title?: string; rawInput?: unknown });
  const files = unique([...locations.map((l) => text(l.path)), ...diffs.map((d) => d.path), ...words.files]);
  const title = text(all.title) || "Tool";
  const command = words.command ?? (kind === "execute" ? title : null);
  const own = GROUP[kind] ? null : ownWords(title, input);
  const about = (kind === "search" && text(input.pattern)) || (kind === "fetch" && text(input.url)) || (kind === "web" && text(input.query)) || title;

  let said = plainOutput(output.join("\n")).replace(/\s+$/, "");
  // Its card had the owner's answer (state/passages.ts), or the agent's record says it.
  if ((all.refused === true && status !== "done") || (status === "failed" && REFUSED.test(said))) {
    status = "refused";
    said = "";
  }
  const exit = command === null ? null : EXIT.exec(said);
  if (exit) said = said.slice(exit[0].length);
  if (diffs.length > 0 && status === "done" && MADE.test(said)) said = "";
  const read = kind === "read" && files.length === 1 ? numbered(said) : null;

  // An input without a command or a file (a tool of somebody else's) reads better as its fields than as JSON.
  const fields = isObject(words.whole) ? Object.entries(words.whole).map(([name, v]) => ({ name, value: valueWords(v) })) : words.rest;
  // A file that is read or changed is named by its own name (oneStep): then `about` stands nowhere.
  const named = files.length > 0 && (kind === "read" || GROUP[kind] === "edit") ? null : about;
  return {
    id: b.toolCallId,
    group: GROUP[kind] ?? (diffs.length > 0 ? "edit" : "other"),
    kind,
    title,
    about,
    own,
    status,
    files,
    diffs,
    command,
    exit: exit ? Number(exit[1]) : null,
    read: read?.read ?? null,
    plan: own?.field === "plan" ? text(input.plan) : null,
    output: read ? read.rest : said,
    pictures,
    others,
    rest: fields.filter(
      (f) =>
        f.value !== named &&
        f.name !== own?.field &&
        !(diffs.length > 0 && SHOWN_BY_DIFF.has(f.name)) &&
        !(f.name === "replace_all" && f.value === "false") &&
        // The numbers of the lines say which part of the file it was.
        !(read && (f.name === "offset" || f.name === "limit")),
    ),
    whole: isObject(words.whole) ? undefined : words.whole,
    truncated: b.truncated,
  };
}

const diffs = new WeakMap<DiffPiece, Diff>();

/** The rows of a change; worked out once. */
export function diffOfPiece(d: DiffPiece): Diff {
  let diff = diffs.get(d);
  if (!diff) diffs.set(d, (diff = diffOf(d.oldText, d.newText, d.line)));
  return diff;
}

/** The agent's own bookkeeping of its plan (state/tasks.ts): the plan itself shows it. */
export const isPlanStep = (b: ToolBlock): boolean => {
  const input = b.call?.rawInput ?? b.live?.rawInput;
  return (isObject(input) && Array.isArray(input.todos)) || /^(?:Update plan|Task(?:Create|Update|List|Get)|Create task\b.*|Update task\b.*|List tasks|Get task)$/.test(text(b.call?.title ?? b.live?.title));
};

export interface StepWords {
  /** "Read", "Edited", "Running": what comes before `what`. */
  verb: string;
  /** A file's name or a command, set apart from the words; null when the words say it all. */
  what: string | null;
  /** `what` is code: a command or a pattern. */
  code: boolean;
  failed: number;
  /** One of them goes on right now, and these words are about it. */
  running: boolean;
}

const RUNNING: Record<string, string> = { read: "Reading", search: "Searching for", fetch: "Opening", web: "Searching the web for", edit: "Editing", delete: "Deleting", move: "Moving", execute: "Running" };
const DONE: Record<string, string> = { read: "Read", search: "Searched for", fetch: "Opened", web: "Searched the web for", edit: "Edited", delete: "Deleted", move: "Moved", execute: "Ran" };

const NOT: Record<string, string> = { read: "Did not read", search: "Did not search for", fetch: "Did not open", web: "Did not search the web for", edit: "Did not change", delete: "Did not delete", move: "Did not move", execute: "Did not run" };

/** `mcp__github__create_issue` is "create issue" of github. */
function ownName(title: string): { verb: string; what: string | null } {
  const mcp = /^mcp__(.+?)__(.+)$/.exec(title);
  return mcp ? { verb: `Used ${mcp[1]!.replace(/_/g, " ")}:`, what: mcp[2]!.replace(/_/g, " ") } : { verb: "", what: title };
}

function oneStep(s: Step, running: boolean): Pick<StepWords, "verb" | "what" | "code"> {
  const wrote = s.kind === "edit" && s.diffs.length > 0 && s.diffs.every((d) => d.oldText === null);
  const verb = s.status === "refused" ? (NOT[s.kind] ?? "Did not use") : (running ? (wrote ? "Writing" : RUNNING[s.kind]) : wrote ? "Wrote" : DONE[s.kind]) ?? (s.group === "edit" ? (running ? "Editing" : "Edited") : "");
  switch (s.group) {
    case "run":
      return { verb, what: s.command!.trim().split("\n")[0]!, code: true };
    case "edit":
      return { verb, what: s.files.length === 1 ? baseName(s.files[0]!) : s.files.length > 1 ? plural(s.files.length, "file") : s.title, code: false };
    case "look": {
      if (s.kind === "read" && s.files.length > 0) return { verb, what: s.files.length === 1 ? baseName(s.files[0]!) : plural(s.files.length, "file"), code: false };
      // A title that is a sentence of its own ("Read the design note") needs no other verb.
      if (s.about === s.title && s.title.startsWith(DONE[s.kind]!) && s.status !== "refused") return { verb: "", what: s.title, code: false };
      return { verb, what: s.about, code: s.kind === "search" };
    }
    default: {
      if (s.own) return { verb: s.own.verb, what: s.own.what, code: false };
      const name = ownName(s.title);
      return s.status === "refused" ? { verb, what: [name.verb.replace(/^Used /, ""), name.what].filter(Boolean).join(" "), code: false } : { ...name, code: false };
    }
  }
}

/** The step that goes on, as the first line of the prompt box says it: a command as it is, a file with what is done to it. */
export function runningWords(s: Step): string {
  if (s.group === "run") return s.command!.trim().split("\n")[0]!;
  const { verb, what } = oneStep(s, true);
  return s.files.length > 0 || s.about !== s.title || s.kind === "search" ? `${verb} ${what}` : s.title;
}

/**
 * The words of a row: about the one that runs, else about the only one, else how many there were of each. `working`: its
 * turn goes on, so a last step that has not said how it ended still runs (a terminal sends nothing before the end).
 */
export function stepWords(steps: readonly Step[], working = false): StepWords {
  const failed = steps.filter((s) => s.status === "failed").length;
  const last = steps[steps.length - 1]!;
  const now = steps.findLast((s) => s.status === "running") ?? (working && last.status === "open" ? last : undefined);
  if (now) return { ...oneStep(now, true), failed, running: true };
  if (steps.length === 1) return { ...oneStep(steps[0]!, false), failed, running: false };
  const group = steps[0]!.group;
  const files = unique(steps.flatMap((s) => (s.kind === "read" || s.group === "edit" ? s.files : [])));
  let words: string;
  if (group === "run") words = `Ran ${plural(steps.length, "command")}`;
  else if (group === "edit") {
    if (files.length === 1) return { verb: "Edited", what: baseName(files[0]!), code: false, failed, running: false };
    words = `Edited ${plural(files.length || steps.length, "file")}`;
  } else if (group === "other") words = `Used ${plural(steps.length, "tool")}`;
  else {
    const reads = files.length || steps.filter((s) => s.kind === "read").length;
    const [searches, pages] = [steps.filter((s) => s.kind === "search" || s.kind === "web").length, steps.filter((s) => s.kind === "fetch").length];
    if (reads === 1 && searches + pages === 0 && files.length === 1) return { verb: "Read", what: baseName(files[0]!), code: false, failed, running: false };
    const parts = [reads > 0 ? `read ${plural(reads, "file")}` : "", searches > 0 ? `searched ${searches === 1 ? "once" : `${searches} times`}` : "", pages > 0 ? `opened ${plural(pages, "page")}` : ""].filter(Boolean);
    words = parts.join(", ");
    words = words.charAt(0).toUpperCase() + words.slice(1);
  }
  return { verb: words, what: null, code: false, failed, running: false };
}
