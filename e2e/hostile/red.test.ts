// The list of what still gets through (red.ts) names tests that are there, each once, so a line that nobody needs any more is
// found. It starts nothing.
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, it } from "vitest";
import { E2E_ROOT } from "../src/paths.ts";
import { asleepTests } from "./asleep.ts";
import { marked } from "./red.ts";

it("names only tests that are there, each once", () => {
  const dir = join(E2E_ROOT, "hostile");
  const names = readdirSync(dir)
    .filter((f) => f.endsWith(".test.ts"))
    .flatMap((f) => [...readFileSync(join(dir, f), "utf8").matchAll(/^ *attack\("([^"]+)"/gm)].map((m) => m[1]!))
    .concat(asleepTests().map((a) => a.name));
  expect(names.filter((n, i) => names.indexOf(n) !== i), "two tests with one name").toEqual([]);
  expect(marked().filter((n) => !names.includes(n)), "no test has this name").toEqual([]);
  console.info(`${names.length - marked().length} of ${names.length} attacks on the hub are held off, and ${marked().length} still get through while the start and stop of servers is awake, which people do not get (hostile/red.ts).`);
});
