// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import { Coloured, languageOfPath } from "../src/render/colours.tsx";
import { coloursOf, ready } from "../src/render/highlight.ts";
import { mend } from "../src/render/live.ts";
import { Markdown } from "../src/render/Markdown.tsx";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// A Markdown text while it is written (src/render/live.ts, Markdown.tsx), and the colours of code.

let root: HTMLElement;
afterEach(() => {
  render(null, root);
  root.remove();
});
const mount = (source: string, live = true) => {
  root ??= document.createElement("div");
  if (!root.isConnected) root = document.body.appendChild(document.createElement("div"));
  render(<Markdown source={source} live={live} />, root);
  return root;
};

const REPLY = `Found it. The **discount** was taken off twice:

1. once in the \`cart\`
2. once at [checkout](https://example.com/checkout)

- [ ] a test for it

\`\`\`ts
// The cart has it already.
return cart.total;
\`\`\`

| Case | Result |
|---|---|
| one item | *right* |

That is ~~all~~ done.`;

describe("a text that is being written", () => {
  it("shows no mark that is not closed yet, whatever its last letter is", () => {
    for (let n = 1; n <= REPLY.length; n++) {
      const el = mount(REPLY.slice(0, n));
      const words = [...el.querySelectorAll("p, li, td, h3, h4")].map((x) => x.textContent).join("\n");
      expect(words, `after ${JSON.stringify(REPLY.slice(Math.max(0, n - 12), n))}`).not.toMatch(/\*|`|\[|\]\(|https:|\||~~/);
      // A paragraph over a list that has only its dash is no heading.
      expect(el.querySelector("h3, h4, hr")).toBeNull();
    }
  });

  it("ends as the very same text that is read whole, and keeps the blocks that are done as they are", () => {
    mount(REPLY.slice(0, 120));
    const first = root.querySelector("p");
    for (let n = 120; n <= REPLY.length; n += 7) mount(REPLY.slice(0, n));
    mount(REPLY, false);
    expect(root.querySelector("p")).toBe(first);
    const written = root.innerHTML;
    render(null, root);
    root.remove();
    mount(REPLY, false);
    expect(root.innerHTML).toBe(written);
  });

  it("leaves code as it is typed, and closes words outside of it", () => {
    expect(mend("```sh\necho **a")).toBe("```sh\necho **a");
    expect(mend("a **b")).toBe("a **b**");
    expect(mend("a **")).toBe("a ");
    expect(mend("see `code")).toBe("see `code`");
    expect(mend("[words](http://x")).toBe("words");
    expect(mend("2 * 3 = 6")).toBe("2 * 3 = 6");
    expect(mend("snake_case_name")).toBe("snake_case_name");
    expect(mend("one\n\n**two** three")).toBe("one\n\n**two** three");
  });
});

describe("the colours of code", () => {
  const read = async (lang: string, code: string) => {
    await ready(lang);
    return coloursOf(code, lang).map((c) => [code.slice(c.from, c.to), c.tone]);
  };

  it("come from the parser of the language, by any of its names or the name of a file", async () => {
    expect(await read("ts", "export function toPay(cart: Cart) { return 1; } // x")).toEqual([
      ["export", "k"],
      ["function", "k"],
      ["toPay", "n"],
      ["Cart", "t"],
      ["return", "k"],
      ["1", "m"],
      ["// x", "c"],
    ]);
    const samples = { go: "func a() {}", py: "def a(): pass", rs: "fn a() {}", scss: "a { color: red }", html: "<b>x</b>", yml: "a: 1", json: '{"a": 1}', jsx: "<A b={1} />" };
    for (const [lang, code] of Object.entries(samples)) expect((await read(lang, code)).length, lang).toBeGreaterThan(0);
    expect(languageOfPath("shop/src/Cart.TSX")).toBe("tsx");
    expect(languageOfPath("Dockerfile")).toBe("dockerfile");
  });

  it("are a plain reading for a shell, a diff and a language without a parser, and none for text", async () => {
    expect(await read("bash", 'npm test -- --watch "a b" | grep $NAME # all')).toEqual([
      ["npm", "n"],
      ["--watch", "m"],
      ['"a b"', "s"],
      ["grep", "n"],
      ["$NAME", "t"],
      ["# all", "c"],
    ]);
    expect(await read("diff", "+a\n-b\n c")).toEqual([
      ["+a", "s"],
      ["-b", "gone"],
    ]);
    expect(await read("sql", "select 1 -- one")).toEqual([
      ["select", "k"],
      ["1", "m"],
      ["-- one", "c"],
    ]);
    expect(await read("text", "return 1")).toEqual([]);
  });

  it("change no letter of the code, also in a line taken out of it, and hidden characters stay visible", async () => {
    const code = 'const a = "b";\nlet c\u202e = 2;';
    await ready("ts");
    const colours = coloursOf(code, "ts");
    root = document.body.appendChild(document.createElement("div"));
    render(<Coloured text={code} colours={colours} />, root);
    expect(root.textContent).toBe(code.replace("\u202e", "U+202E"));
    expect(root.querySelector(".esc")!.textContent).toBe("U+202E");
    const from = code.indexOf("let");
    render(<Coloured text={code.slice(from)} colours={colours} from={from} />, root);
    expect(root.textContent).toBe("let cU+202E = 2;");
    expect([...root.querySelectorAll("[class^=hl-]")].map((s) => [s.className, s.textContent])).toContainEqual(["hl-k", "let"]);
  });

  it("come to a block without changing anything else in it", async () => {
    root = document.body.appendChild(document.createElement("div"));
    render(<Markdown source={"```go\nfunc main() {}\n```"} />, root);
    const pre = root.querySelector("pre.md-code")!;
    for (let i = 0; i < 40 && !pre.querySelector(".hl-k"); i++) await new Promise((r) => setTimeout(r, 25));
    expect(pre.querySelector(".hl-k")!.textContent).toBe("func");
    expect(root.querySelector("pre.md-code")).toBe(pre);
    expect(pre.textContent).toBe("func main() {}");
    expect(root.querySelector(".code-word")!.textContent).toBe("go");
    await flush();
  });
});
