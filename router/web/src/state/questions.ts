import type { ElicitationAnswer, PendingElicitation } from "../contract.ts";
import { isObject } from "../lib/isObject.ts";
import { parseSchema, PREVIEW, type FormField } from "./elicitation.ts";

// The questions Claude asks its owner. They reach the page as a form (stream.md §10): for each question a field with its
// choices, and after it a field for an answer in one's own words. The page shows them as questions with their choices,
// not as fields. Every other form stays a form (state/elicitation.ts).

export interface AskedChoice {
  value: string;
  label: string;
  /** What it means. */
  note: string | null;
  /** A drawing or a piece of code that goes with it. */
  preview: string | null;
}

export interface AskedQuestion {
  field: string;
  /** The field for one's own words. */
  own: string;
  /** One word for it: "Library". */
  header: string | null;
  /** The question itself, where several come at once. A single one is the message of the request. */
  text: string | null;
  /** More than one choice may be taken. */
  several: boolean;
  choices: AskedChoice[];
}

const text =(v: unknown): string | null => (typeof v === "string" && v.trim() ? v.trim() : null);

function choicesOf(schema: unknown, field: FormField): AskedChoice[] {
  const of = isObject(schema) && isObject(schema.items) ? schema.items : schema;
  const list = isObject(of) ? [of.oneOf, of.anyOf].find(Array.isArray) : undefined;
  const more = new Map((list ?? []).filter(isObject).map((o) => [o.const, o]));
  return field.options.map(({ value, label }) => {
    const o = more.get(value);
    const extra = isObject(o?._meta) ? o._meta[PREVIEW] : undefined;
    return { value, label, note: text(o?.description), preview: isObject(extra) ? text(extra.preview) : null };
  });
}

/** The questions of a request; null for a form that is something else, or that asks for a secret. */
export function questionsOf(request: Pick<PendingElicitation, "requestedSchema">): AskedQuestion[] | null {
  const form = parseSchema(request.requestedSchema);
  if (form.unsupported.length > 0 || form.asksForSecret || form.fields.length === 0 || form.fields.length % 2 === 1) return null;
  const out: AskedQuestion[] = [];
  for (let i = 0; i < form.fields.length; i += 2) {
    const [field, own] = [form.fields[i]!, form.fields[i + 1]!];
    if ((field.kind !== "select" && field.kind !== "multiselect") || field.options.length === 0) return null;
    if (own.kind !== "string" || own.required || own.name !== `${field.name}_custom`) return null;
    const choices = choicesOf(request.requestedSchema?.properties?.[field.name], field);
    out.push({ field: field.name, own: own.name, header: field.title === field.name ? null : field.title, text: text(field.description), several: field.kind === "multiselect", choices });
  }
  return out;
}

export interface Picked {
  choices: string[];
  words: string;
}

export const answeredOne = (p: Picked | undefined): boolean => p !== undefined && (p.choices.length > 0 || p.words.trim() !== "");

/** What is sent: the choices by their fields, and one's own words. What was left out is not named. */
export function questionAnswer(questions: readonly AskedQuestion[], picked: Record<string, Picked | undefined>): ElicitationAnswer {
  const content: Record<string, string | string[]> = {};
  for (const q of questions) {
    const p = picked[q.field];
    if (!p) continue;
    if (p.choices.length > 0) content[q.field] = q.several ? p.choices : p.choices[0]!;
    if (p.words.trim()) content[q.own] = p.words.trim();
  }
  return { action: "accept", content };
}
