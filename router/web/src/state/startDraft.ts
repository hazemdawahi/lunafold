import { whenSignedOut } from "./app.ts";
import type { Attachments } from "./attach.ts";
import { forgetFirstWords } from "./firstWords.ts";
import type { Place } from "./start.ts";

// What is written on New session and has not become a session, for this page load only. Closing New session loses
// nothing: the next form has it again. So has it the words of a start that the owner took back ("Not now"), or that
// failed when he had left the page already.

export interface StartDraft {
  /** Only a place the owner picked himself: else the next form opens where he is then. */
  place: Place | null;
  text: string;
  mode?: string;
  /** What he picked for the other agents, by agent. */
  otherModes?: Readonly<Record<string, string>>;
  files: Attachments;
}

let draft: StartDraft | null = null;
/** By request: what a start that goes on was made of. */
const started = new Map<string, StartDraft>();

whenSignedOut(() => {
  for (const d of [draft, ...started.values()]) d?.files.clear();
  draft = null;
  started.clear();
  forgetFirstWords();
});

export const lastDraft = (): StartDraft | null => draft;

export function keepDraft(d: StartDraft | null): void {
  draft = d;
}

export function keepFor(requestId: string, d: StartDraft): void {
  started.set(requestId, d);
}

/** Puts the words of a start that was taken back into the next form. False when this page never had them. */
export function draftAgain(requestId: string): boolean {
  const was = started.get(requestId);
  if (!was) return false;
  started.delete(requestId);
  draft = was;
  return true;
}

/** The session is there with its words: nothing of its start is kept. */
export function forgetDraft(files: Attachments): void {
  for (const [id, d] of started) if (d.files === files) started.delete(id);
  if (draft?.files === files) draft = null;
  files.clear();
}
