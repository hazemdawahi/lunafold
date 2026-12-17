import { D, type PromptContentBlock } from "../contract.ts";

// Prompt content (files-api.md §10.6): `text` blocks; the serialized `content` is at most `promptMaxBytes`.

export function textPrompt(text: string): PromptContentBlock[] {
  return [{ type: "text", text }];
}

export function promptBytes(content: PromptContentBlock[]): number {
  return new TextEncoder().encode(JSON.stringify(content)).length;
}

/** Why the text cannot be sent, or null. */
export function promptProblem(text: string): string | null {
  if (!text.trim()) return "Type a message first.";
  const bytes = promptBytes(textPrompt(text));
  if (bytes > D.promptMaxBytes) return `The message is too long (${Math.ceil(bytes / 1024)} KB; at most ${D.promptMaxBytes / 1024} KB).`;
  return null;
}

/** First line of a queued prompt, for the queue list. */
export function promptPreview(content: PromptContentBlock[]): string {
  const text = content.map((b) => (b.type === "text" ? b.text : "[image]")).join(" ");
  const line = text.trim().split("\n")[0] ?? "";
  return line.length > 140 ? `${line.slice(0, 140)}…` : line;
}
