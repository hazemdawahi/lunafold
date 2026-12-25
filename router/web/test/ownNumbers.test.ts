// The build leaves out the numbers of config.md §9 that the page has no use for, and what it never asks of an error
// (scripts/own-numbers.ts).
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { DEFAULTS, ERROR_CODES } from "../../../contracts/ts/src/index.ts";
import { ownErrors, ownNumbers, texts } from "../scripts/own-numbers.ts";

const folder = (path: string) => fileURLToPath(new URL(path, import.meta.url));
const names = (text: string) => [...text.matchAll(/^ {2}(\w+): /gm)].map((m) => m[1]!);

describe("the page's own numbers", () => {
  it("keeps a number that is read, one that stands in a list, and one that the contracts use themselves", () => {
    const numbers = "  read: 1,\n  listed: [1, 2],\n  /** Why. */\n  theirs: null,\n  too: 3,\n  hubs: 4,\n  told: 5,\n";
    const rest = "} as const;\nexport const max = () => DEFAULTS.theirs;\nexport interface Settings { hubs: number }\n";
    const page = ['f(D.read); g("image/*"); // told', 'const FIELDS = ["listed"];\n  /** Not `D.told`. */'];
    const out = ownNumbers(`export const DEFAULTS = {\n${numbers}${rest}`, ["min(DEFAULTS.too)"], page);
    expect(out).toBe(`export const DEFAULTS = {\n${numbers.replace("  hubs: 4,\n  told: 5,\n", "")}${rest}`);
  });

  it("keeps every number that the page reads, and few of the others", () => {
    const [src, contracts] = [folder("../src"), folder("../../../contracts/ts/src")];
    const [sources, theirs] = [texts(src), texts(contracts, "index.ts")];
    const text = readFileSync(`${contracts}/index.ts`, "utf8");
    const at = text.indexOf("export const DEFAULTS = {");
    const out = ownNumbers(text, theirs, sources);
    const kept = new Set(names(out.slice(at, out.indexOf("} as const;", at))));
    const all = (of: string[], how: RegExp) => of.flatMap((s) => [...s.matchAll(how)].map((m) => m[1]!)).filter((n) => n in DEFAULTS);
    const read = new Set([...all(sources, /\bD\.(\w+)/g), ...all(sources, /"(\w+)"/g), ...all([text, ...theirs], /\bDEFAULTS\.(\w+)/g)]);
    expect(read.size).toBeGreaterThan(80);
    expect([...read].filter((n) => !kept.has(n))).toEqual([]);
    expect(kept.size).toBeLessThan(Object.keys(DEFAULTS).length / 4);
  });

  it("keeps of the errors which ones can go away by themselves", () => {
    const text = readFileSync(folder("../../../contracts/ts/src/index.ts"), "utf8");
    const kept = [...ownErrors(text).matchAll(/^ {2}(\w+): \{ retryable: true \},$/gm)].map((m) => m[1]!);
    expect(kept.sort()).toEqual(Object.keys(ERROR_CODES).filter((c) => ERROR_CODES[c as keyof typeof ERROR_CODES].retryable).sort());
    expect(ownErrors(text)).not.toContain("retryable: false");
    // The page asks for nothing else of the list, and at one place.
    expect(texts(folder("../src")).filter((s) => s.includes("ERROR_CODES")).map((s) => s.match(/ERROR_CODES as .*$/m)?.[0])).toEqual(["ERROR_CODES as Record<string, { retryable: boolean }>)[body.code];"]);
  });
});
