import { describe, expect, it } from "vitest";
import { diffOf, wordsGone } from "../src/state/diff.ts";

// The rows of a change (src/state/diff.ts).

const rows = (oldText: string | null, newText: string, line: number | null = null) => diffOf(oldText, newText, line).rows.map((r) => `${r.line ?? "."}${{ same: " ", added: "+", removed: "-", gap: "~" }[r.kind]}${r.kind === "gap" ? r.hidden : r.text}`);

describe("diffOf", () => {
  it("shows what went, what came in its place and the lines around them, with numbers only where they are known", () => {
    const was = "a\nb\nc\n";
    const now = "a\nB\nc\n";
    expect(rows(was, now)).toEqual([". a", ".-b", ".+B", ". c"]);
    expect(rows(was, now, 17)).toEqual(["17 a", "18-b", "18+B", "19 c"]);
    expect(rows(null, "x\ny\n")).toEqual(["1+x", "2+y"]);
    expect(diffOf(was, now)).toMatchObject({ added: 1, removed: 1 });
  });

  it("leaves equal lines out that are far from a change", () => {
    const lines = Array.from({ length: 30 }, (_, i) => `line ${i + 1}`);
    const now = lines.map((l, i) => (i === 14 ? "changed" : l));
    expect(rows(lines.join("\n"), now.join("\n"), 1)).toEqual(["~11".replace("~", ".~"), "12 line 12", "13 line 13", "14 line 14", "15-line 15", "15+changed", "16 line 16", "17 line 17", "18 line 18", ".~12"]);
    // One line between two changes stays, and the place of each row in its text is right.
    const two = diffOf("a\nb\nc\nd\ne\nf\ng\nh\ni", "A\nb\nc\nd\ne\nf\ng\nh\nI");
    expect(two.rows.map((r) => r.kind)).toEqual(["removed", "added", "same", "same", "same", "same", "same", "same", "same", "removed", "added"]);
    for (const r of two.rows) expect((r.kind === "removed" ? "a\nb\nc\nd\ne\nf\ng\nh\ni" : "A\nb\nc\nd\ne\nf\ng\nh\nI").split("\n")[r.at]).toBe(r.text);
  });

  it("finds lines that moved apart, takes an emptied text as lines that went, and does not hang on a big one", () => {
    expect(rows("one\ntwo\nthree", "zero\none\nthree\nfour")).toEqual([".+zero", ". one", ".-two", ". three", ".+four"]);
    expect(rows("a\nb", "")).toEqual([".-a", ".-b"]);
    const big = (mark: string) => Array.from({ length: 3000 }, (_, i) => `${mark}${i}`).join("\n");
    const started = performance.now();
    expect(diffOf(big("a"), big("b"))).toMatchObject({ added: 3000, removed: 3000 });
    expect(performance.now() - started).toBeLessThan(1000);
  });
});

describe("wordsGone", () => {
  const marked = (was: string, now: string) => wordsGone(was, now).map(([from, to]) => was.slice(from, to));

  it("marks the words that the new line no longer has, and nothing where the line is another one", () => {
    expect(marked("  return cart.total - cart.discount;", "  return cart.total;")).toEqual([" - cart.discount"]);
    expect(marked("const a = 1;", "const b = 1;")).toEqual(["a"]);
    expect(marked("import x from 'y'", "while (true) go()")).toEqual([]);
    // Only something new: nothing went.
    expect(marked("call(a)", "call(a, b)")).toEqual([]);
  });
});
