// The build leaves out the numbers of config.md §9 that the page has no use for (scripts/own-numbers.ts).
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { ownNumbers, texts } from "../scripts/own-numbers.ts";

const folder = (path: string) => fileURLToPath(new URL(path, import.meta.url));
const names = (text: string) => [...text.matchAll(/^ {2}(\w+): /gm)].map((m) => m[1]!);

describe("the page's own numbers", () => {
  it("keeps a number that is read, one that stands in a list, and one that the contracts use themselves", () => {
    const numbers = "  read: 1,\n  listed: [1, 2],\n  /** Why. */\n  theirs: null,\n  hubs: 4,\n";
    const rest = "} as const;\nexport const max = () => DEFAULTS.theirs;\n";
    const out = ownNumbers(`export const DEFAULTS = {\n${numbers}${rest}`, ["f(D.read)", 'const FIELDS = ["listed"];']);
    expect(out).toBe(`export const DEFAULTS = {\n${numbers.replace("  hubs: 4,\n", "")}${rest}`);
  });

  it("keeps every number that the page reads, and few of the others", () => {
    const [src, contracts] = [folder("../src"), folder("../../../contracts/ts/src")];
    const sources = texts(src);
    const text = readFileSync(`${contracts}/index.ts`, "utf8");
    const at = text.indexOf("export const DEFAULTS = {");
    const out = ownNumbers(text, [...sources, ...texts(contracts, "index.ts")]);
    const kept = new Set(names(out.slice(at, out.indexOf("} as const;", at))));
    const read = new Set(sources.flatMap((s) => [...s.matchAll(/\bD\.(\w+)/g)].map((m) => m[1]!)).filter((n) => n in DEFAULTS));
    expect(read.size).toBeGreaterThan(40);
    expect([...read].filter((n) => !kept.has(n))).toEqual([]);
    expect(kept.size).toBeLessThan(Object.keys(DEFAULTS).length / 2);
  });
});
