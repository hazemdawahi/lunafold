import { describe, expect, it } from "vitest";
import cases from "../../contracts/examples/state/WithinCases.json";
import { within } from "../src/control/files/within.ts";

describe("what belongs to a server's projects (server-projects.md §1)", () => {
  it.each(cases.cases.map((c) => [c.name, c] as const))("%s", (_name, c) => {
    expect(within(c.within, c.caseInsensitive)(c.path, c.kind === "dir" || c.kind === "delete")).toBe(c.in);
  });
  it("no list is the whole linked folder", () => expect(within(null, false)("work/a", false)).toBe(true));
});
