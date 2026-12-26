import type { AcpElicitationSchema, ElicitationAnswer, JsonObject } from "../contract.ts";

// Form elicitation (stream.md §10 step 2): fields from `requestedSchema` — string, number, integer, boolean,
// single-select (`enum`/`oneOf`) and multi-select (`array`). The router validates again (files-api.md §10.8).

export type FieldKind = "string" | "number" | "integer" | "boolean" | "select" | "multiselect";

export interface FieldOption {
  value: string;
  label: string;
}

export interface FormField {
  name: string;
  kind: FieldKind;
  title: string;
  description: string;
  required: boolean;
  options: FieldOption[];
  format: string | null;
  minLength: number | null;
  maxLength: number | null;
  minimum: number | null;
  maximum: number | null;
  minItems: number | null;
  maxItems: number | null;
  defaultValue: unknown;
  /** The field looks like it asks for a password, token or key (auth.md §9: warn). */
  secret: boolean;
}

export interface ParsedForm {
  fields: FormField[];
  /** Property names with a schema the page cannot render (the form can then only be declined). */
  unsupported: string[];
  asksForSecret: boolean;
}

export type FieldValue = string | boolean | string[];
export type FormValues = Record<string, FieldValue>;

/** Where Claude puts a drawing or a piece of code that goes with a choice of its own questions: in the `_meta` of the choice. */
export const PREVIEW = "_claude/askUserQuestionOption";

const SECRET_WORDS =/(pass(word|wd|phrase|code)?|secret|token|api[\s_-]?key|credential|private[\s_-]?key|\bpin\b|\botp\b|2fa|mfa)/i;

function num(v: unknown): number | null {
  return typeof v === "number" && Number.isFinite(v) ? v : null;
}

function str(v: unknown): string {
  return typeof v === "string" ? v : "";
}

function optionsOf(s: JsonObject): FieldOption[] | null {
  if (Array.isArray(s.enum)) {
    const names = Array.isArray(s.enumNames) ? s.enumNames : [];
    return s.enum.filter((v): v is string => typeof v === "string").map((v, i) => ({ value: v, label: typeof names[i] === "string" ? (names[i] as string) : v }));
  }
  const alts = Array.isArray(s.oneOf) ? s.oneOf : Array.isArray(s.anyOf) ? s.anyOf : null;
  if (alts) {
    const out: FieldOption[] = [];
    for (const a of alts) {
      if (a && typeof a === "object" && typeof (a as JsonObject).const === "string") {
        const o = a as JsonObject;
        out.push({ value: o.const as string, label: typeof o.title === "string" ? o.title : (o.const as string) });
      }
    }
    return out;
  }
  return null;
}

export function parseSchema(schema: AcpElicitationSchema | null | undefined): ParsedForm {
  const props = schema && typeof schema.properties === "object" && schema.properties ? schema.properties : {};
  const required = new Set(Array.isArray(schema?.required) ? schema!.required : []);
  const fields: FormField[] = [];
  const unsupported: string[] = [];
  for (const [name, raw] of Object.entries(props)) {
    if (!raw || typeof raw !== "object") {
      unsupported.push(name);
      continue;
    }
    const s = raw as JsonObject;
    const type = s.type;
    let kind: FieldKind | null = null;
    let options: FieldOption[] = [];
    if (type === "string") {
      const opts = optionsOf(s);
      if (opts) {
        kind = "select";
        options = opts;
      } else kind = "string";
    } else if (type === "number" || type === "integer" || type === "boolean") {
      kind = type;
    } else if (type === "array" && s.items && typeof s.items === "object") {
      const opts = optionsOf(s.items as JsonObject);
      if (opts) {
        kind = "multiselect";
        options = opts;
      }
    } else if (type === undefined) {
      const opts = optionsOf(s);
      if (opts) {
        kind = "select";
        options = opts;
      }
    }
    if (!kind) {
      unsupported.push(name);
      continue;
    }
    const title = str(s.title) || name;
    const description = str(s.description);
    const format = typeof s.format === "string" ? s.format : null;
    const secret = format === "password" || s.writeOnly === true || SECRET_WORDS.test(`${name} ${title} ${description}`);
    fields.push({
      name,
      kind,
      title,
      description,
      required: required.has(name),
      options,
      format,
      minLength: num(s.minLength),
      maxLength: num(s.maxLength),
      minimum: num(s.minimum),
      maximum: num(s.maximum),
      minItems: num(s.minItems),
      maxItems: num(s.maxItems),
      defaultValue: s.default,
      secret,
    });
  }
  return { fields, unsupported, asksForSecret: fields.some((f) => f.secret) };
}

/** Whether an answer holds words or numbers that the owner typed, and not only choices of the form: no browser keeps those (contracts/auth.md §9). */
export function typedIn(form: ParsedForm, answer: ElicitationAnswer): boolean {
  if (answer.action !== "accept") return false;
  const typed = (name: string) => !["select", "multiselect", "boolean"].includes(form.fields.find((f) => f.name === name)?.kind ?? "");
  return form.asksForSecret || Object.keys(answer.content ?? {}).some(typed);
}

export function initialValues(form: ParsedForm): FormValues {
  const v: FormValues = {};
  for (const f of form.fields) {
    const d = f.defaultValue;
    switch (f.kind) {
      case "boolean":
        v[f.name] = d === true;
        break;
      case "multiselect":
        v[f.name] = Array.isArray(d) ? d.filter((x): x is string => typeof x === "string") : [];
        break;
      case "number":
      case "integer":
        v[f.name] = typeof d === "number" ? String(d) : "";
        break;
      default:
        v[f.name] = typeof d === "string" ? d : "";
    }
  }
  return v;
}

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

function checkString(f: FormField, s: string): string | null {
  const len = [...s].length;
  if (f.minLength !== null && len < f.minLength) return `At least ${f.minLength} characters`;
  if (f.maxLength !== null && len > f.maxLength) return `At most ${f.maxLength} characters`;
  if (f.format === "email" && !EMAIL.test(s)) return "Not an email address";
  if (f.format === "uri") {
    try {
      new URL(s);
    } catch {
      return "Not a URL";
    }
  }
  if (f.format === "date" && !/^\d{4}-\d{2}-\d{2}$/.test(s)) return "Use YYYY-MM-DD";
  return null;
}

/** Validates the values and builds the `accept` content; empty optional fields are left out. */
export function buildContent(form: ParsedForm, values: FormValues): { content: JsonObject; errors: null } | { content: null; errors: Record<string, string> } {
  const content: JsonObject = {};
  const errors: Record<string, string> = {};
  for (const f of form.fields) {
    const v = values[f.name];
    switch (f.kind) {
      case "boolean":
        content[f.name] = v === true;
        break;
      case "multiselect": {
        const list = Array.isArray(v) ? v.filter((x) => f.options.some((o) => o.value === x)) : [];
        if (f.required && list.length === 0) errors[f.name] = "Choose at least one";
        else if (f.minItems !== null && list.length < f.minItems) errors[f.name] = `Choose at least ${f.minItems}`;
        else if (f.maxItems !== null && list.length > f.maxItems) errors[f.name] = `Choose at most ${f.maxItems}`;
        else if (list.length > 0 || f.required) content[f.name] = list;
        break;
      }
      case "number":
      case "integer": {
        const s = typeof v === "string" ? v.trim() : "";
        if (!s) {
          if (f.required) errors[f.name] = "Required";
          break;
        }
        const n = Number(s);
        if (!Number.isFinite(n)) errors[f.name] = "Not a number";
        else if (f.kind === "integer" && !Number.isInteger(n)) errors[f.name] = "Whole number only";
        else if (f.minimum !== null && n < f.minimum) errors[f.name] = `At least ${f.minimum}`;
        else if (f.maximum !== null && n > f.maximum) errors[f.name] = `At most ${f.maximum}`;
        else content[f.name] = n;
        break;
      }
      case "select": {
        const s = typeof v === "string" ? v : "";
        if (!s) {
          if (f.required) errors[f.name] = "Required";
        } else if (!f.options.some((o) => o.value === s)) errors[f.name] = "Not one of the choices";
        else content[f.name] = s;
        break;
      }
      default: {
        const s = typeof v === "string" ? v : "";
        if (!s) {
          if (f.required) errors[f.name] = "Required";
          break;
        }
        const problem = checkString(f, s);
        if (problem) errors[f.name] = problem;
        else content[f.name] = s;
      }
    }
  }
  return Object.keys(errors).length ? { content: null, errors } : { content, errors: null };
}
