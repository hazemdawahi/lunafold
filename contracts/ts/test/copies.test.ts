// The lists of contracts/ts/src/copies.ts are the enums of contracts/schema/copies.json, in its order.
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { expect, it } from "vitest";
import { COPY_REASONS, COPY_REFUSALS, COPY_STATES } from "../src/index.ts";

const schema = JSON.parse(
  readFileSync(join(dirname(fileURLToPath(import.meta.url)), "..", "..", "schema", "copies.json"), "utf8"),
) as { $defs: Record<string, { enum?: string[] }> };

it.each([
  ["CopyState", COPY_STATES],
  ["CopyRefusal", COPY_REFUSALS],
  ["CopyReason", COPY_REASONS],
] as const)("%s", (def, list) => expect([...list]).toEqual(schema.$defs[def]!.enum));
