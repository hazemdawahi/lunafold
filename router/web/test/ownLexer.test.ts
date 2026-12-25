// The page's build loads the Markdown library without the part that writes HTML (scripts/own-lexer.ts). What is left has to
// read every text as the whole library does.
import { readdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join } from "node:path";
import { lexer } from "marked";
import { describe, expect, it } from "vitest";
import { lexerAlone } from "../scripts/own-lexer.ts";

const ROOT = join(import.meta.dirname, "../../..");
const code = readFileSync(createRequire(import.meta.url).resolve("marked"), "utf8");
const pages = (folder: string) => readdirSync(join(ROOT, folder)).filter((f) => f.endsWith(".md")).map((f) => readFileSync(join(ROOT, folder, f), "utf8"));

describe("the Markdown reader of the page's build", () => {
  it("reads each text as the whole library does", async () => {
    const own = (await import(/* @vite-ignore */ `data:text/javascript,${encodeURIComponent(lexerAlone(code))}`)) as { lexer: typeof lexer };
    expect(Object.keys(own)).toEqual(["lexer"]);
    const texts = [...pages("contracts"), ...pages("docs/guide"), "# a\n\n- [ ] b\n\n| c | d |\n| - | -: |\n| `e` | **f** |\n\n<b>g</b> [h](i \"j\") ![k](l) ~~m~~\n\n[n]: https://o.example\n\n[n] &amp; p<br>\n\n```q\nr\n```\n"];
    expect(texts.length).toBeGreaterThan(30);
    for (const text of texts) expect(own.lexer(text, { gfm: true, breaks: false })).toEqual(lexer(text, { gfm: true, breaks: false }));
  });

  it("says when the library has a new form", () => {
    expect(() => lexerAlone(code.replace(" as Marked", " as Other"))).toThrow(/new form/);
    expect(lexerAlone(code).length).toBeLessThan(code.length);
  });
});
