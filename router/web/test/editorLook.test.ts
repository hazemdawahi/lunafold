import { describe, expect, it } from "vitest";
import { ensureSyntaxTree, highlightingFor, syntaxHighlighting } from "@codemirror/language";
import { EditorState } from "@codemirror/state";
import { highlightTree } from "@lezer/highlight";
import { codeLook, languageFor, nameLook } from "../src/editor/codemirror.ts";
import type { Tone } from "../src/render/colours.tsx";
import { coloursOf, ready } from "../src/render/highlight.ts";

// The editor (src/editor/codemirror.ts) and the file's own page (src/render/highlight.ts) colour a file alike: with a tap
// on Edit no word changes its colour. Both read it with the same parsers, each with a list of its own.

/** The theme's colour of each tone (src/render/code.css). */
const TONES: Record<Exclude<Tone, "gone">, string> = { k: "keyword", s: "string", m: "number", n: "name", t: "tag", c: "comment" };

const FILES: Record<string, string> = {
  "search.ts": `// Finds products.\nimport { readFileSync } from "node:fs";\n\nconst index: Array<{ id: number; text: string }> = JSON.parse(readFileSync("index.json", "utf8"));\n\nexport function search(words: string[], limit = 20) {\n  return index.filter((p) => words.every((w) => /a+/.test(p.text) && p.id !== null)).slice(0, limit);\n}\n\nexport class Cache {\n  #kept = new Map<string, number>();\n  get(key: string) {\n    return this.#kept.get(key) ?? undefined;\n  }\n}\n`,
  "Row.tsx": `export const Row = ({ name }: { name: string }) => (\n  <li className="row" data-on={true}>\n    {name}\n  </li>\n);\n`,
  "limit.go": `package middleware\n\nimport "time"\n\n// One bucket for each key.\ntype bucket struct {\n\ttokens float64\n\tseen   time.Time\n}\n\nfunc (b *bucket) take(now time.Time) bool {\n\tb.refill(now)\n\tif b.tokens < 1.5 {\n\t\treturn false\n\t}\n\treturn true\n}\n`,
  "tools.py": `import os\n\nclass Tool:\n    """What it is for."""\n    def run(self, n=3, *args):\n        # A comment.\n        return os.path.join("a", f"b{n}") if n is not None else True\n`,
  "main.rs": `use std::fs;\n\n/// Reads it.\npub fn read(path: &str) -> Option<String> {\n    let n: u32 = 12;\n    println!("{}", n);\n    fs::read_to_string(path).ok()\n}\n`,
  "package.json": `{\n  "name": "shop",\n  "private": true,\n  "port": 8080,\n  "scripts": { "test": "vitest run", "none": null }\n}\n`,
  "compose.yaml": `# The hub.\nservices:\n  hub:\n    image: "hub:1"\n    ports: ["8080:80"]\n    replicas: 2\n    init: true\n    command: null\n    restart: always\n`,
  "app.css": `/* A row. */\n.row > a:hover {\n  color: #6b4bd8;\n  margin: 4px auto;\n}\n@media (width >= 48rem) {\n  .row {\n    display: none;\n  }\n}\n`,
  "index.html": `<!doctype html>\n<html lang="en">\n  <!-- One link. -->\n  <body><a href="/shop" class="big">Shop &amp; more</a></body>\n</html>\n`,
};

/** The colour of each character, by the name of the theme's variable; "" for the colour of all text. */
function painted(text: string, spans: ReadonlyArray<{ from: number; to: number; colour: string }>): string[] {
  const out = new Array<string>(text.length).fill("");
  for (const s of spans) out.fill(s.colour, s.from, s.to);
  return out;
}

/** What each piece of a text in one colour is, as it reads: "keyword import". */
function pieces(text: string, colours: readonly string[]): string[] {
  const out: string[] = [];
  for (let i = 0; i < text.length; ) {
    let end = i + 1;
    while (end < text.length && colours[end] === colours[i]) end++;
    if (colours[i]) out.push(`${colours[i]} ${text.slice(i, end)}`);
    i = end;
  }
  return out;
}

async function inTheEditor(name: string, text: string): Promise<string[]> {
  const state = EditorState.create({ doc: text, extensions: [syntaxHighlighting(codeLook), await languageFor(name)] });
  const colourOf = new Map([codeLook, nameLook].flatMap((look) => [...look.module!.getRules().matchAll(/\.(\S+)\s*\{color: var\(--code-([a-z]+)\)/g)].map((m) => [m[1]!, m[2]!] as const)));
  const spans: Array<{ from: number; to: number; colour: string }> = [];
  highlightTree(ensureSyntaxTree(state, text.length, 10_000)!, { style: (tags) => highlightingFor(state, tags) }, (from, to, classes) => spans.push({ from, to, colour: colourOf.get(classes.split(" ")[0]!) ?? "?" }));
  return pieces(text, painted(text, spans));
}

async function onThePage(name: string, text: string): Promise<string[]> {
  const language = name.split(".").pop()!;
  await ready(language);
  return pieces(text, painted(text, coloursOf(text, language).map((c) => ({ from: c.from, to: c.to, colour: TONES[c.tone as Exclude<Tone, "gone">] }))));
}

describe("the colours of a file in the editor", () => {
  it.each(Object.keys(FILES))("%s has the colours of its own page, word by word", async (name) => {
    const page = await onThePage(name, FILES[name]!);
    expect(page.length).toBeGreaterThan(6);
    expect(await inTheEditor(name, FILES[name]!)).toEqual(page);
  });

  it("slants no comment and writes no code bold", () => {
    expect(codeLook.module!.getRules()).not.toMatch(/font-(?:style|weight)/);
  });
});
