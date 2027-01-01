import { readFileSync } from "node:fs";
import { expect, it } from "vitest";
import { UNDER_AGENTS } from "../../src/io/agents.ts";

it("setup and the program know the same agents by the same variables", () => {
  const go = readFileSync(new URL("../../../app/internal/runtime/yes/claude.go", import.meta.url), "utf8");
  const list = /underAgents = \[\]string\{\n([^}]*)\}/.exec(go)?.[1] ?? "";
  expect([...list.matchAll(/^\t"(\w+)"/gm)].map((m) => m[1])).toEqual([...UNDER_AGENTS]);
});
