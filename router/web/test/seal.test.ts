import { describe, it } from "vitest";
import { sealCases } from "./helpers/sealCases.ts";

describe("the seal (contracts/values.md §2)", () => {
  it.each(Object.entries(sealCases))("%s", (_name, run) => run());
});
