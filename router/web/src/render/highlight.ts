import type { Parser } from "@lezer/common";
import { highlightTree, tagHighlighter, tags as t } from "@lezer/highlight";
import type { Colour, Tone } from "./colours.tsx";

// The colours of code in a message, a diff or a document, found by the parsers the editor has too. It is loaded when the
// first code shows (colours.tsx), and each language with its first use. A language without a parser gets a plain reading
// of its strings, comments, numbers and the words that most languages share.

const look = tagHighlighter([
  { tag: [t.keyword, t.controlKeyword, t.definitionKeyword, t.moduleKeyword, t.operatorKeyword, t.modifier, t.self, t.null, t.bool, t.atom], class: "k" },
  { tag: [t.string, t.special(t.string), t.regexp, t.character, t.attributeValue, t.escape], class: "s" },
  { tag: [t.number, t.integer, t.float, t.unit, t.color], class: "m" },
  { tag: [t.function(t.variableName), t.function(t.definition(t.variableName)), t.function(t.propertyName), t.function(t.definition(t.propertyName)), t.macroName, t.labelName, t.heading], class: "n" },
  { tag: [t.typeName, t.className, t.namespace, t.tagName, t.annotation, t.standard(t.typeName), t.attributeName], class: "t" },
  { tag: [t.comment, t.lineComment, t.blockComment, t.docComment, t.processingInstruction, t.meta], class: "c" },
]);

/** In data and styles the names are what one looks for; in a program a property is one word of many. */
const names = tagHighlighter([{ tag: [t.propertyName, t.definition(t.propertyName)], class: "n" }]);
const NAMED = new Set(["json", "yaml", "css"]);

const js = (dialect: string) => async (): Promise<Parser> => (await import("@lezer/javascript")).parser.configure({ dialect });

const PARSERS: Record<string, () => Promise<Parser>> = {
  js: js("jsx"),
  ts: js("ts"),
  tsx: js("ts jsx"),
  json: async () => (await import("@lezer/json")).parser,
  go: async () => (await import("@lezer/go")).parser,
  python: async () => (await import("@lezer/python")).parser,
  rust: async () => (await import("@lezer/rust")).parser,
  css: async () => (await import("@lezer/css")).parser,
  html: async () => (await import("@lezer/html")).parser,
  yaml: async () => (await import("@lezer/yaml")).parser.configure({ dialect: "coreSchema" }), // numbers, true and null too
};

const SAME: Record<string, string> = {
  javascript: "js",
  jsx: "js",
  mjs: "js",
  cjs: "js",
  node: "js",
  typescript: "ts",
  mts: "ts",
  cts: "ts",
  jsonc: "json",
  json5: "json",
  webmanifest: "json",
  golang: "go",
  py: "python",
  python3: "python",
  pyi: "python",
  rs: "rust",
  scss: "css",
  less: "css",
  htm: "html",
  vue: "html",
  svelte: "html",
  xml: "html",
  svg: "html",
  yml: "yaml",
  bash: "shell",
  sh: "shell",
  zsh: "shell",
  console: "shell",
  terminal: "shell",
  shellscript: "shell",
  patch: "diff",
};

/** Text that has no colours at all. */
const PLAIN = new Set(["", "text", "txt", "plain", "plaintext", "log", "csv", "md", "markdown", "output"]);

const parsers = new Map<string, Parser>();

export function languageOf(name: string): string {
  const id = name.toLowerCase();
  return SAME[id] ?? id;
}

/** Loads what a language needs; true when it can be read now. */
export async function ready(name: string): Promise<boolean> {
  const id = languageOf(name);
  const load = PARSERS[id];
  if (load && !parsers.has(id)) parsers.set(id, await load());
  return true;
}

export const isReady = (name: string): boolean => {
  const id = languageOf(name);
  return !PARSERS[id] || parsers.has(id);
};

const WORDS =
  /\b(?:abstract|and|as|async|await|begin|boolean|break|case|catch|class|const|continue|create|def|default|defer|delete|do|done|elif|else|elsif|end|enum|esac|export|extends|extern|false|fi|final|finally|fn|for|foreach|from|func|function|go|goto|if|implements|import|in|include|insert|int|interface|into|is|join|let|local|loop|match|module|mut|namespace|new|nil|not|null|on|or|order|override|package|pass|private|protected|protocol|public|raise|require|rescue|return|select|self|set|static|string|struct|super|switch|table|then|this|throw|trait|true|try|type|typedef|union|unless|until|update|use|using|val|values|var|void|when|where|while|with|yield)\b/i;

/** Strings, comments, numbers and common words, for a language that no parser here knows. */
function plainReading(code: string, comment: RegExp): Colour[] {
  const token = new RegExp(`(${comment.source})|("(?:[^"\\\\\\n]|\\\\.)*"|'(?:[^'\\\\\\n]|\\\\.)*'|\`[^\`]*\`)|(\\b\\d[\\d_.a-fx]*\\b)|(${WORDS.source})`, "gim");
  const out: Colour[] = [];
  for (const m of code.matchAll(token)) {
    const tone: Tone = m[1] !== undefined ? "c" : m[2] !== undefined ? "s" : m[3] !== undefined ? "m" : "k";
    out.push({ from: m.index, to: m.index + m[0].length, tone });
  }
  return out;
}

/** A shell line: the command, its options, strings, variables and comments. */
function shell(code: string): Colour[] {
  const out: Colour[] = [];
  const token = /(#[^\n]*)|("(?:[^"\\]|\\.)*"|'[^']*')|(\$\{?[\w@#?*!-]+\}?)|((?<=\s)-{1,2}\w[\w-]*)|([^\s"'$|&;<>(){}#]+)/g;
  // The next word is a command at the start of a line and after a pipe or a sign that ends one.
  let fresh = true;
  let last = 0;
  for (const m of code.matchAll(token)) {
    const between = code.slice(last, m.index);
    if (/[\n|&;({]/.test(between) && !/\\\n\s*$/.test(between)) fresh = true;
    last = m.index + m[0].length;
    const put = (tone: Tone) => out.push({ from: m.index, to: last, tone });
    if (m[1] !== undefined) {
      if (m.index === 0 || /\s/.test(code[m.index - 1]!)) put("c");
    } else if (m[2] !== undefined) put("s");
    else if (m[3] !== undefined) put("t");
    else if (m[4] !== undefined) put("m");
    else if (fresh && m[5] === "$") continue;
    else if (fresh) {
      if (/^\w+=/.test(m[5]!)) continue;
      put(/^(?:if|then|else|elif|fi|for|in|do|done|while|case|esac|function|export|local|return|sudo)$/.test(m[5]!) ? "k" : "n");
      fresh = /^(?:if|then|else|elif|do|while|sudo)$/.test(m[5]!);
    }
  }
  return out;
}

function diff(code: string): Colour[] {
  const out: Colour[] = [];
  let at = 0;
  for (const line of code.split("\n")) {
    const tone: Tone | null = /^(?:diff |index |---|\+\+\+)/.test(line) ? "c" : line.startsWith("@@") ? "n" : line.startsWith("+") ? "s" : line.startsWith("-") ? "gone" : null;
    if (tone && line) out.push({ from: at, to: at + line.length, tone });
    at += line.length + 1;
  }
  return out;
}

const HASH_COMMENTS = new Set(["ruby", "rb", "toml", "ini", "conf", "dockerfile", "docker", "makefile", "make", "mk", "r", "perl", "pl", "elixir", "ex", "exs", "nix", "env", "properties", "powershell", "ps1", "gitignore"]);
const DASH_COMMENTS = new Set(["sql", "lua", "haskell", "hs", "elm", "ada"]);

/** The colours of a piece of code. Call it once the language is ready(). */
export function coloursOf(code: string, name: string): Colour[] {
  const id = languageOf(name);
  if (PLAIN.has(id)) return [];
  if (id === "shell") return shell(code);
  if (id === "diff") return diff(code);
  const parser = parsers.get(id);
  if (!parser) return plainReading(code, HASH_COMMENTS.has(id) ? /#[^\n]*/ : DASH_COMMENTS.has(id) ? /--[^\n]*/ : /\/\/[^\n]*|\/\*[\s\S]*?\*\//);
  const out: Colour[] = [];
  highlightTree(parser.parse(code), NAMED.has(id) ? [look, names] : look, (from, to, classes) => {
    out.push({ from, to, tone: classes.split(" ")[0] as Tone });
  });
  return out;
}
