import { D, type AcpContentBlock, type PromptContentBlock } from "../contract.ts";

// Prompt content (files-api.md §10.6): `text` blocks and pictures; the serialized `content` is at most `promptMaxBytes`.
// A file that comes with a prompt is in the session's folder: the last lines of the text name it, as "@" does.

export function textPrompt(text: string): PromptContentBlock[] {
  return [{ type: "text", text }];
}

export function promptBytes(content: PromptContentBlock[]): number {
  return new TextEncoder().encode(JSON.stringify(content)).length;
}

/** From here on a field says how much room is left. */
const NEAR = D.promptMaxBytes * 0.8;
/** The most that one letter weighs: a control character, which JSON writes as \u001b. */
const HEAVIEST = 6;

/** What the words weigh as the hub counts them, once that is near its limit. Null before, so that typing stays quick. */
export function nearLimit(text: string): { bytes: number; over: boolean } | null {
  if (text.length * HEAVIEST <= NEAR) return null;
  const bytes = promptBytes(textPrompt(text));
  return bytes > NEAR ? { bytes, over: bytes > D.promptMaxBytes } : null;
}

/** First line of a queued prompt, for the queue list. */
export function promptPreview(content: PromptContentBlock[]): string {
  const text = content.map((b) => (b.type === "text" ? b.text : "[image]")).join(" ");
  const line = text.trim().split("\n")[0] ?? "";
  return line.length > 140 ? `${line.slice(0, 140)}…` : line;
}

/** "@src/app.ts", or "@"notes of May.pdf"" where the path has a space. */
export function mention(path: string): string {
  return /\s/.test(path) ? `@"${path}"` : `@${path}`;
}

const MENTION = /^@(?:"([^"\n]+)"|(\S+))$/;

/** The blocks of a prompt: its pictures, then its text with the files that come with it named at its end. */
export function promptContent(text: string, pictures: ReadonlyArray<{ sha256: string; mimeType: string }>, files: readonly string[]): PromptContentBlock[] {
  const named = [text.trimEnd(), files.map(mention).join("\n")].filter(Boolean).join("\n\n");
  return [
    ...pictures.map(({ sha256, mimeType }): PromptContentBlock => ({ type: "image", mimeType, data: "", uri: `lunafold-blob:${sha256}` })),
    ...(named ? textPrompt(named) : []),
  ];
}

export interface ShownPrompt {
  text: string;
  /** The files its last lines name. */
  files: string[];
  pictures: Array<Extract<AcpContentBlock, { type: "image" }>>;
  others: AcpContentBlock[];
}

/** A prompt as its bubble shows it: the words, and beside them the pictures and the files that came with them. */
export function shownPrompt(blocks: readonly AcpContentBlock[]): ShownPrompt {
  const texts: string[] = [];
  const out: ShownPrompt = { text: "", files: [], pictures: [], others: [] };
  for (const b of blocks) {
    if (b.type === "text") texts.push(b.text);
    else if (b.type === "image") out.pictures.push(b);
    else out.others.push(b);
  }
  const lines = texts.join("\n\n").split("\n");
  let end = lines.length;
  while (end > 0 && MENTION.test(lines[end - 1]!)) end--;
  // The names stand after an empty line, or they are all there is: a mention inside a sentence stays in it.
  if (end < lines.length && (end === 0 || lines[end - 1]!.trim() === "")) {
    out.files = lines.slice(end).map((l) => {
      const m = MENTION.exec(l)!;
      return m[1] ?? m[2]!;
    });
    lines.length = end;
  }
  out.text = lines.join("\n").trimEnd();
  return out;
}
