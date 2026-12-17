// Validators from contracts/schema (JSON Schema 2020-12), set up like contracts/ts/test/conformance.test.ts.
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import Ajv2020, { type ValidateFunction } from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import { ACP_SCHEMA_FILE, SCHEMA_BASE } from "../../../contracts/ts/src/index.ts";

const schemaDir = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "..", "contracts", "schema");
const readJson = (p: string): Record<string, unknown> => JSON.parse(readFileSync(p, "utf8")) as Record<string, unknown>;
const ACP_ANNOTATION_KEYWORDS = [
  "discriminator",
  "x-method",
  "x-side",
  "x-deserialize-default-on-error",
  "x-deserialize-default-on-null",
  "x-deserialize-skip-invalid-items",
  "x-docs-ignore",
];
const UNSIGNED_MAX: Record<string, number> = { uint16: 0xffff, uint32: 0xffffffff, uint64: Number.MAX_VALUE };

let ajv: Ajv2020 | null = null;
function contractsAjv(): Ajv2020 {
  if (ajv) return ajv;
  const a = new Ajv2020({ strict: true, strictTypes: false, strictTuples: false, strictRequired: false, allowUnionTypes: true, allErrors: true });
  addFormats.default(a);
  for (const [name, max] of Object.entries(UNSIGNED_MAX)) {
    a.addFormat(name, { type: "number", validate: (n: number) => Number.isInteger(n) && n >= 0 && n <= max });
  }
  for (const keyword of ACP_ANNOTATION_KEYWORDS) a.addKeyword({ keyword });
  a.addSchema(readJson(join(schemaDir, ACP_SCHEMA_FILE)), SCHEMA_BASE + ACP_SCHEMA_FILE);
  for (const f of readdirSync(schemaDir).filter((n) => n.endsWith(".json"))) a.addSchema(readJson(join(schemaDir, f)));
  ajv = a;
  return a;
}

export function contractValidator(stem: string, def: string): ValidateFunction {
  const v = contractsAjv().getSchema(`${SCHEMA_BASE}${stem}.json#/$defs/${def}`);
  if (v === undefined) throw new Error(`no schema ${stem}#${def}`);
  return v;
}

export const laptopConfigValidator = () => contractValidator("config", "LaptopConfig");
