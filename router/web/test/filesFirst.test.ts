// The page's build changes two lines of Vite's own helper (scripts/files-first.ts). What they do shows in a browser
// (e2e/ways.spec.ts); here only that a helper with other lines is not taken for the one we know.
import { describe, expect, it } from "vitest";
import { filesFirst } from "../scripts/files-first.ts";

const KNOWN = "const failed = isCss ? failedCssLinks[dep.href] : void 0;\nif (isCss) return new Promise((res, rej) => {});";

describe("the helper beside each import() of the page's build", () => {
  it("waits for scripts too, and asks again for one that was lost", () => {
    expect(filesFirst(KNOWN)).toBe('const failed = failedCssLinks[dep.href];\nif (isCss || scriptRel === "modulepreload") return new Promise((res, rej) => {});');
  });

  it("says when it has a new form", () => {
    expect(() => filesFirst(KNOWN.replace("isCss)", "css)"))).toThrow(/new form/);
    expect(() => filesFirst(`${KNOWN}\n${KNOWN}`)).toThrow(/new form/);
  });
});
