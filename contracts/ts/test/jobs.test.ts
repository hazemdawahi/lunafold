// The lists of contracts/ts/src/jobs.ts are the enums of contracts/schema/jobs.json, in its order.
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { expect, it } from "vitest";
import { JOB_STOPPERS, JOB_WORDS } from "../src/index.ts";

const schema = JSON.parse(
  readFileSync(join(dirname(fileURLToPath(import.meta.url)), "..", "..", "schema", "jobs.json"), "utf8"),
) as { $defs: Record<string, { enum?: string[] }> };

it.each([
  ["JobWord", JOB_WORDS],
  ["JobStopper", JOB_STOPPERS],
] as const)("%s", (def, list) => expect([...list]).toEqual(schema.$defs[def]!.enum));
