import type { AcpPermissionOption, PendingElicitation } from "../../contract.ts";
import { isObject } from "../../lib/isObject.ts";
import { URL_IN_TEXT } from "../../render/links.ts";
import { askedOf, type AskedCall } from "../../state/asked.ts";
import { parseSchema, PREVIEW, type FormField } from "../../state/elicitation.ts";

// What of a request can be answered on its card, with one tap and with nothing of it out of sight. Everything else has
// its form in the session.

export interface QuickChoice {
  label: string;
  value: string | boolean;
  /** What it means, in the agent's words. */
  note?: string;
}

export interface QuickQuestion {
  /** The one field of the answer. */
  field: string;
  /** What the field says beyond the question itself: its title, its description. */
  notes: string[];
  choices: QuickChoice[];
  /** It can be answered in one's own words too: the session has the field for them. */
  own?: boolean;
}

/** So many choices stand beside each other; more are a list, which the session has. */
const CHOICES_MAX = 3;
/** Claude asks with four at most. */
const LINKED_CHOICES_MAX = 4;
/** A longer choice is no button. */
const LABEL_MAX = 60;
/** A longer question is read in the session. */
const MESSAGE_MAX = 400;

/**
 * The field that Claude puts beside each choice of its own questions, for an answer in the owner's words: free text, by
 * the name of the choice, and nobody has to fill it.
 */
const isOwnWords = (field: FormField, of: FormField): boolean => field.kind === "string" && !field.required && field.name === `${of.name}_custom`;

/**
 * A question that a few buttons answer whole: one choice of at most three, or yes and no. Not one with another field, a
 * field this page cannot draw, a word that asks for a password, or an address, whose host the session marks.
 *
 * `linked` is for a card that shows what each choice means and has a link to the whole form: then a question may also
 * have the field for one's own words (`own`), and one choice more.
 */
export function quickQuestion(request: Pick<PendingElicitation, "message" | "requestedSchema">, { linked = false }: { linked?: boolean } = {}): QuickQuestion | null {
  const message = typeof request.message === "string" ? request.message : "";
  const form = parseSchema(request.requestedSchema);
  const [field, ...others] = form.fields;
  if (!field || form.unsupported.length > 0 || form.asksForSecret) return null;
  const own = linked && others.length === 1 && isOwnWords(others[0]!, field);
  if (others.length > 0 && !own) return null;
  if (message.length > MESSAGE_MAX || message.search(URL_IN_TEXT) >= 0) return null;
  const told = linked ? meanings(request.requestedSchema?.properties?.[field.name]) : new Map<string, string>();
  if (told === null) return null;
  const choices: QuickChoice[] =
    field.kind === "boolean"
      ? [{ label: "Yes", value: true }, { label: "No", value: false }]
      : field.kind === "select"
        ? field.options.map((o) => ({ label: o.label, value: o.value, ...(told.has(o.value) ? { note: told.get(o.value)! } : {}) }))
        : [];
  if (choices.length === 0 || choices.length > (linked ? LINKED_CHOICES_MAX : CHOICES_MAX) || choices.some((c) => !c.label.trim() || c.label.length > LABEL_MAX)) return null;
  const known = message.toLowerCase();
  // The title of a question of Claude's is one word for the question itself.
  const notes = [own ? "" : field.title, field.description].filter((text) => text.trim() !== "" && !known.includes(text.trim().toLowerCase()));
  return { field: field.name, notes, choices, ...(own ? { own } : {}) };
}

/** What a form asks that has no answers on its card: its questions, or the names of its fields, before the session opens. */
export function questionsOf(request: Pick<PendingElicitation, "message" | "requestedSchema">): string[] {
  const { fields } = parseSchema(request.requestedSchema);
  const asked = fields.filter((f) => !fields.some((of) => isOwnWords(f, of))).map((f) => (f.description || f.title).trim());
  const known = typeof request.message === "string" ? request.message.toLowerCase() : "";
  return asked.filter((text) => text && !known.includes(text.toLowerCase()));
}

/** What each choice means (ACP EnumOption `description`), by its value; null when one has a drawing, for which a card has no place. */
function meanings(schema: unknown): Map<string, string> | null {
  const list = !isObject(schema) ? [] : Array.isArray(schema.oneOf) ? schema.oneOf : Array.isArray(schema.anyOf) ? schema.anyOf : [];
  const told = new Map<string, string>();
  for (const o of list) {
    if (!isObject(o)) continue;
    if (isObject(o._meta) && o._meta[PREVIEW] !== undefined) return null;
    if (typeof o.const === "string" && typeof o.description === "string" && o.description.trim()) told.set(o.const, o.description.trim());
  }
  return told;
}

/** The answer to press: the one that allows this once, where there is one. More than that is a choice, not the usual. */
export function mainAnswer(options: readonly AcpPermissionOption[]): AcpPermissionOption | undefined {
  return options.find((o) => o.kind === "allow_once") ?? options.find((o) => o.kind.startsWith("allow"));
}

/**
 * The answers as they stand on a card: yes and no beside each other, and after them what allows more than this once, so
 * that nobody meets it on the way to the no. An agent that puts its no first means it: then its order stays.
 */
export function answersOf(options: readonly AcpPermissionOption[]): AcpPermissionOption[] {
  const main = mainAnswer(options);
  const isNo = (o: AcpPermissionOption | undefined) => o?.kind.startsWith("reject") ?? false;
  if (!main || isNo(options[0])) return [...options];
  return [main, ...options.filter(isNo), ...options.filter((o) => o !== main && !isNo(o))];
}

/** "Edit src/a.ts", 'Search "charts"': the name of a tool of Claude's, and what it is about. */
const NAMED = /^(?:Read|Write|Edit|Fetch|Search) "?(.+?)"?$/s;

/** The agent's own title of a call, where it says more than what stands under it. */
export function ownTitle(call: AskedCall): string | null {
  const title = typeof call.title === "string" ? call.title.trim() : "";
  const { box, change, plan } = askedOf(call);
  if (!title || plan !== null) return null;
  const thing = (change?.path ?? box)?.trim();
  const about = NAMED.exec(title)?.[1];
  // A command's title is the command, or its first line.
  if (thing && (thing.startsWith(title) || (about && thing.endsWith(about)))) return null;
  // A tool of an MCP server is named "mcp__github__create_issue".
  return title.replace(/^mcp__(.+?)__(.+)$/, "$1: $2");
}
