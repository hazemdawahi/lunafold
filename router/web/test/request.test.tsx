// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import { askedOf, type AskedCall } from "../src/state/asked.ts";
import { PlanText } from "../src/ui/shared/PlanText.tsx";
import { RequestWords, useRequest } from "../src/ui/shared/RequestWords.tsx";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// A request as its card shows it (src/state/asked.ts, src/ui/shared/RequestWords.tsx), with the shapes that Claude's
// adapter really sends: a command, a change to a file, a new file, the plan at the end of Plan mode, a web page, a tool
// of an MCP server. Nothing of any of them may be left out (contracts/DECISIONS.md D-413).

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
});
function show(node: React.ReactNode): HTMLElement {
  if (!root) {
    root = document.createElement("div");
    document.body.appendChild(root);
  }
  render(node, root);
  return root;
}

const PATH = "/data/spaces/dev/shop/src/total.js";
const edit = (was: string, now: string, more: Record<string, unknown> = {}): AskedCall => ({ title: "Edit src/total.js", kind: "edit", rawInput: { replace_all: false, file_path: PATH, old_string: was, new_string: now, ...more } });
const rowsOf = (call: AskedCall) => askedOf(call).change!.rows.map((r) => [{ same: " ", gap: "?", added: "+", removed: "-" }[r.kind], r.text].join(""));

describe("what a request is about", () => {
  it("is a command, with what the agent says about it and every other field by its name", () => {
    const asked = askedOf({ title: "npm test", kind: "execute", rawInput: { command: "npm test", description: "Run the tests", timeout: 60000, run_in_background: false, dangerouslyDisableSandbox: false } });
    expect(asked).toMatchObject({ kind: "execute", box: "npm test", command: true, change: null, plan: null });
    // Off is what a command does without the word; nothing else that is off is taken for ordinary.
    expect(asked.rest).toEqual([
      { name: "description", value: "Run the tests" },
      { name: "timeout", value: "60000" },
      { name: "dangerouslyDisableSandbox", value: "false" },
    ]);
    expect(askedOf({ title: "npm test", rawInput: { command: "npm test", run_in_background: true, file_path: "a.ts" } })).toMatchObject({ files: "a.ts", rest: [{ name: "run_in_background", value: "true" }] });
  });

  it("is a change to a file: every line that goes, comes or stays, and the words of a line that are new", () => {
    const same = Array.from({ length: 12 }, (_, i) => `line ${i}`);
    const call = edit(["a(1);", ...same, "sum(items)"].join("\n"), ["a(2);", ...same, "sum(items) * 2", "more"].join("\n"));
    expect(askedOf(call)).toMatchObject({ kind: "edit", box: null, rest: [], change: { path: PATH, plain: false } });
    // A diff leaves out lines that stay the same; a request does not.
    expect(rowsOf(call)).toEqual(["-a(1);", "+a(2);", ...same.map((l) => ` ${l}`), "-sum(items)", "+sum(items) * 2", "+more"]);
    const marked = askedOf(call).change!.rows.filter((r) => r.marks).map((r) => [r.kind, ...r.marks!.map(([from, to]) => r.text.slice(from, to))]);
    expect(marked).toEqual([["removed", "1"], ["added", "2"], ["added", "* 2"]]);
  });

  it("says that a change is made in every place of a file, and keeps the fields it does not know", () => {
    expect(askedOf(edit("a", "b", { replace_all: true, reason: "tidy" })).rest).toEqual([{ name: "replace_all", value: "true" }, { name: "reason", value: "tidy" }]);
  });

  it("is a file written anew: plain where nobody says what was there, else what changes in it", () => {
    const write = (content: unknown): AskedCall => ({ title: "Write src/total.js", kind: "edit", rawInput: { file_path: PATH, content: "one\ntwo\n" }, content: content as never });
    expect(askedOf(write([]))).toMatchObject({ kind: "write", rest: [], change: { plain: true } });
    expect(askedOf(write([{ type: "diff", path: PATH, oldText: null, newText: "one\ntwo\n" }])).change!.plain).toBe(true);
    const over = write([{ type: "diff", path: PATH, oldText: "one\nthree\n", newText: "one\ntwo\n" }]);
    expect([askedOf(over).change!.plain, rowsOf(over)]).toEqual([false, [" one", "-three", "+two"]]);
    // What was read for another text or another file is not this one's.
    for (const other of [{ path: PATH, newText: "x" }, { path: "/etc/hosts", newText: "one\ntwo\n" }]) expect(askedOf(write([{ type: "diff", oldText: "three", ...other }])).change!.plain).toBe(true);
  });

  it("shows the names and the values where lines would show no difference, or where the file is not one", () => {
    // Only the end of the last line goes.
    expect(askedOf(edit("a\n", "a"))).toMatchObject({ box: PATH, change: null, rest: [{ name: "old_string", value: "a\n" }, { name: "new_string", value: "a" }] });
    expect(askedOf({ title: "Move", rawInput: { paths: ["a", "b"], old_string: "x", new_string: "y" } })).toMatchObject({ box: "a\nb", change: null });
    expect(askedOf({ title: "Edit", rawInput: { file_path: "a", edits: [{ x: 1 }] } })).toMatchObject({ box: "a", change: null, rest: [{ name: "edits" }] });
  });

  it("is a plan, a page of the web, or a tool with its own fields", () => {
    expect(askedOf({ title: "Approve Plan", kind: "switch_mode", rawInput: { plan: "# Go", planFilePath: "/p.md" } })).toMatchObject({ kind: "plan", plan: "# Go", box: null, rest: [{ name: "planFilePath", value: "/p.md" }] });
    expect(askedOf({ title: "EnterPlanMode", kind: "switch_mode", rawInput: {} })).toMatchObject({ kind: "enter_plan", plan: null, box: null, rest: [] });
    expect(askedOf({ title: "Go on", kind: "switch_mode", rawInput: { mode: "code" } })).toMatchObject({ kind: "switch_mode", rest: [{ name: "mode", value: "code" }] });
    expect(askedOf({ title: "Fetch https://a.example/x", kind: "fetch", rawInput: { url: "https://a.example/x", prompt: "What is it?" } })).toMatchObject({ box: "https://a.example/x", command: false, rest: [{ name: "prompt", value: "What is it?" }] });
    expect(askedOf({ title: "mcp__github__create_issue", kind: "other", rawInput: { title: "Slow", labels: ["bug"], dry_run: false } })).toMatchObject({
      box: null,
      rest: [{ name: "title", value: "Slow" }, { name: "labels", value: '[\n  "bug"\n]' }, { name: "dry_run", value: "false" }],
    });
  });

  it("leaves nothing out of any shape", () => {
    for (const rawInput of ["text", 3, null, ["a"], { command: 5 }, { plan: "" }, { url: 7, query: "" }]) {
      const { box, files, plan, rest } = askedOf({ title: "?", kind: "other", rawInput });
      const said = [box, files, plan, ...rest.flatMap((f) => [f.name, f.value])].filter((t) => t !== null).join("\n");
      for (const word of JSON.stringify(rawInput).match(/[\w.]+/g) ?? []) expect(said, JSON.stringify(rawInput)).toContain(word);
    }
    expect(askedOf({ title: "?" })).toMatchObject({ box: null, rest: [] });
    expect(askedOf(null)).toMatchObject({ kind: null, box: null, rest: [] });
  });
});

describe("its card", () => {
  function Card({ call, max = 8 }: { call: AskedCall; max?: number }) {
    const request = useRequest(call, max);
    return (
      <>
        <RequestWords request={request} />
        <button type="button" onClick={request.showAll}>
          {request.folded ? request.showWords : "Allow"}
        </button>
      </>
    );
  }
  const part = (slot: string) => root!.querySelector(`[data-slot="${slot}"]`);
  const button = () => root!.querySelector("button")!;

  it("shows what the agent says about its command as a sentence; the name of the field is there for a screen reader", () => {
    show(<Card call={{ title: "npm test", kind: "execute", rawInput: { command: "npm test", description: "Run the tests", timeout: 5 } }} />);
    const [description, timeout] = [...part("request-rest")!.querySelectorAll("dt")];
    expect([description!.textContent, description!.className]).toEqual(["description", "sr-only"]);
    expect([timeout!.textContent, timeout!.className]).toEqual(["timeout", expect.not.stringContaining("sr-only")]);
    // The same word of another tool is one field among others.
    show(<Card key="other" call={{ title: "tool", kind: "other", rawInput: { url: "https://a.example", description: "A page" } }} />);
    expect(part("request-rest")!.querySelector("dt")!.className).not.toContain("sr-only");
  });

  it("shows a change as lines with their signs, and its path whole", () => {
    show(<Card call={edit("return sum;", "return Math.round(sum);")} />);
    expect(part("request-path")!.textContent).toBe(PATH);
    expect([...part("request-change")!.querySelectorAll("[data-kind]")].map((r) => [r.getAttribute("data-kind"), r.textContent])).toEqual([["removed", "−return sum;"], ["added", "+return Math.round(sum);"]]);
    expect([...part("request-change")!.querySelectorAll("ins mark")].map((m) => m.textContent)).toEqual(["Math.round(", ")"]);
    expect(button().textContent).toBe("Allow");
  });

  it("offers nothing that allows before every line of a long change is in sight", async () => {
    const now = Array.from({ length: 30 }, (_, i) => `line ${i}`).join("\n");
    show(<Card call={edit("line 0", now)} />);
    expect(button().textContent).toBe("Show all 30 lines");
    expect(part("request-words")!.hasAttribute("data-folded")).toBe(true);
    button().click();
    await flush();
    expect(button().textContent).toBe("Allow");
    expect(part("request-change")!.querySelectorAll("[data-kind]")).toHaveLength(30);
    expect(part("request-words")!.hasAttribute("data-folded")).toBe(false);
  });

  it("folds a plan until it is asked for, and shows an unknown tool's names and values in the box", async () => {
    const plan = Array.from({ length: 9 }, (_, i) => `${i + 1}. Step ${i + 1}`).join("\n");
    show(<Card call={{ title: "Approve Plan", kind: "switch_mode", rawInput: { plan } }} />);
    expect(button().textContent).toBe("Show the whole plan");
    button().click();
    await flush();
    expect(button().textContent).toBe("Allow");
    expect(part("request-plan")!.textContent).toContain("9.Step 9");
    show(<Card key="tool" call={{ title: "mcp__github__create_issue", kind: "other", rawInput: { title: "Slow", body: "Nine seconds" } }} />);
    expect(part("request-box")).toBeNull();
    expect(part("request-rest")!.textContent).toBe("titleSlowbodyNine seconds");
  });
});

describe("a plan", () => {
  const plan = (text: string) => show(<PlanText key={text} text={text} />).querySelector('[data-slot="request-plan"]')!;

  it("looks like what its signs say, and keeps every word", () => {
    const el = plan("# Make it fast\n\n1. **Measure** it with `npm run bench`.\n  - twice\n\n```sh\nnpm test\n```\nDone.");
    expect(el.textContent).toBe("Make it fast1.Measure it with npm run bench.•twice```shnpm test```Done.");
    expect([...el.querySelectorAll("b, code, pre")].map((x) => [x.tagName, x.textContent])).toEqual([["B", "Measure"], ["CODE", "npm run bench"], ["PRE", "```sh"], ["PRE", "npm test"], ["PRE", "```"]]);
  });

  it("is text: no address in it is a link, no tag is a tag, and hidden signs are spelled out", () => {
    const el = plan("Read [the guide](https://evil.example/x) <img src=x onerror=alert(1)> \u202eabc");
    expect(el.querySelectorAll("a, img")).toHaveLength(0);
    expect(el.textContent).toBe("Read [the guide](https://evil.example/x) <img src=x onerror=alert(1)> U+202Eabc");
  });
});
