// What a test got, against the schemas of contracts/schema. Ajv makes code, which the Workers runtime does not run, so
// this knows the words of JSON Schema that the checked parts use, and any other word fails.
import { expect } from "vitest";
import agents from "../../../contracts/schema/agents.json";
import auth from "../../../contracts/schema/auth.json";
import common from "../../../contracts/schema/common.json";
import config from "../../../contracts/schema/config.json";
import dataMoves from "../../../contracts/schema/data-moves.json";
import data from "../../../contracts/schema/data.json";
import filesApi from "../../../contracts/schema/files-api.json";
import jobSigned from "../../../contracts/schema/job-signed.json";
import jobs from "../../../contracts/schema/jobs.json";
import machine from "../../../contracts/schema/machine.json";
import power from "../../../contracts/schema/power.json";
import push from "../../../contracts/schema/push.json";
import state from "../../../contracts/schema/state.json";
import stream from "../../../contracts/schema/stream.json";
import trust from "../../../contracts/schema/trust.json";
import values from "../../../contracts/schema/values.json";
import type { Json } from "./client.ts";

const FILES: Record<string, Json> = { "agents.json": agents.$defs, "auth.json": auth.$defs, "common.json": common.$defs, "config.json": config.$defs, "data.json": data.$defs, "data-moves.json": dataMoves.$defs, "files-api.json": filesApi.$defs, "job-signed.json": jobSigned.$defs, "jobs.json": jobs.$defs, "machine.json": machine.$defs, "power.json": power.$defs, "push.json": push.$defs, "state.json": state.$defs, "stream.json": stream.$defs, "trust.json": trust.$defs, "values.json": values.$defs };
const KNOWN = new Set([
  "$ref", "description", "const", "enum", "anyOf", "oneOf", "allOf", "dependentRequired", "dependentSchemas", "not", "if", "then", "else", "type", "pattern", "minLength", "maxLength", "minimum", "maximum", "items", "minItems", "maxItems",
  "uniqueItems", "required", "properties", "propertyNames", "minProperties", "additionalProperties", "unevaluatedProperties",
]);

const resolve = (ref: string, file: string): { def: Json; file: string } => {
  const [other, name] = ref.split("#/$defs/") as [string, string];
  return { def: name.split("/").reduce((o: Json, step: string) => o[step], FILES[other || file]), file: other || file };
};

/** The names of the properties that the schema which `s` refers to knows: `unevaluatedProperties` leaves those alone. */
function referred(s: Json, file: string): string[] {
  if (s.$ref === undefined) return [];
  const to = resolve(s.$ref, file);
  return [...Object.keys(to.def.properties ?? {}), ...referred(to.def, to.file)];
}

/** What of `v` does not fit; a `$ref` without a file is in `file`. */
function problems(v: Json, s: Json, at: string, file: string): string[] {
  const out: string[] = [];
  const bad = (what: string) => out.push(`${at}: ${what} (${JSON.stringify(v)})`);
  if (s === false) bad("must not be there");
  if (typeof s === "boolean") return out;
  for (const word of Object.keys(s)) if (!KNOWN.has(word)) throw new Error(`the test does not know the schema word ${word}`);
  if (s.$ref !== undefined) {
    const to = resolve(s.$ref, file);
    out.push(...problems(v, to.def, at, to.file));
  }
  const type = v === null ? "null" : Array.isArray(v) ? "array" : Number.isInteger(v) ? "integer" : typeof v;
  if (s.type !== undefined && ![s.type].flat().some((t) => t === type || (t === "number" && type === "integer"))) bad(`is ${type}`);
  if (s.const !== undefined && v !== s.const) bad(`is not ${s.const}`);
  if (s.enum !== undefined && !s.enum.includes(v)) bad("is not in the list");
  if (s.oneOf !== undefined && s.oneOf.filter((one: Json) => problems(v, one, at, file).length === 0).length !== 1) bad("fits not one of the forms");
  if (s.not !== undefined && problems(v, s.not, at, file).length === 0) bad("is what it must not be");
  if (s.anyOf !== undefined && !s.anyOf.some((one: Json) => problems(v, one, at, file).length === 0)) bad("fits none of the forms");
  for (const one of s.allOf ?? []) out.push(...problems(v, one, at, file));
  if (s.if !== undefined) out.push(...problems(v, (problems(v, s.if, at, file).length === 0 ? s.then : s.else) ?? true, at, file));
  if (typeof v === "string") {
    if (s.pattern !== undefined && !new RegExp(s.pattern, "u").test(v)) bad("does not match");
    if (Array.from(v).length < (s.minLength ?? 0) || Array.from(v).length > (s.maxLength ?? Infinity)) bad("has a wrong length");
  }
  if (typeof v === "number" && (v < (s.minimum ?? -Infinity) || v > (s.maximum ?? Infinity))) bad("is out of range");
  if (type === "array") {
    if (v.length < (s.minItems ?? 0) || v.length > (s.maxItems ?? Infinity)) bad("has a wrong length");
    if (s.uniqueItems === true && new Set(v.map((x: Json) => JSON.stringify(x))).size < v.length) bad("has something twice");
    if (s.items !== undefined) v.forEach((x: Json, i: number) => out.push(...problems(x, s.items, `${at}[${i}]`, file)));
  }
  if (type === "object") {
    for (const k of s.required ?? []) if (!(k in v)) bad(`has no ${k}`);
    for (const [has, needs] of Object.entries<string[]>(s.dependentRequired ?? {})) for (const k of needs) if (has in v && !(k in v)) bad(`has ${has} and no ${k}`);
    for (const [has, then] of Object.entries<Json>(s.dependentSchemas ?? {})) if (has in v) out.push(...problems(v, then, at, file));
    if (Object.keys(v).length < (s.minProperties ?? 0)) bad("is empty");
    for (const [k, x] of Object.entries(v)) {
      if (s.propertyNames !== undefined) out.push(...problems(k as unknown as Json, s.propertyNames, `${at} "${k}"`, file));
      if (s.properties?.[k] !== undefined) out.push(...problems(x, s.properties[k], `${at}.${k}`, file));
      else if ((s.unevaluatedProperties === false && !referred(s, file).includes(k)) || s.additionalProperties === false) bad(`has ${k}`);
      else if (typeof s.additionalProperties === "object") out.push(...problems(x, s.additionalProperties, `${at}.${k}`, file));
    }
  }
  return out;
}

/** `v` is a `def` of contracts/schema/`file`. */
export function expectFits(v: Json, def: string, file = "push.json"): void {
  expect(problems(v, FILES[file]![def], def, file)).toEqual([]);
}
