import type { ElicitationAnswer, SessionDetail, SessionSummary } from "../contract.ts";
import { createStore, useStore } from "./store.ts";

// The answers that the hub may not have yet (state/answers.ts sends them). A quick one shows nothing: its card is gone, or
// its button turns. One that takes longer says so, "Allow, sending": in the session's row, on its button where the card
// stayed, and in the conversation where the card has gone. A card that has gone does not come back for it.

export interface OnWay {
  sessionId: string;
  /** The words of the answer: "Allow". Remote text; null for one that an earlier page has left. */
  name: string | null;
  answer: { optionId: string } | { response: ElicitationAnswer };
  /** Its card has gone with the tap. */
  went: boolean;
  /** By the hub's own count since then: it "has" this answer, or it is "unsure" whether what waits there is another request. */
  hub?: "has" | "unsure";
  /** It takes so long that the page says it. */
  shown: boolean;
}

export const onWay = createStore<{ byId: Readonly<Record<string, OnWay>> }>({ byId: {} });

/** An answer on its way, by its request. */
export const useOnWay = (requestId: string): OnWay | undefined => useStore(onWay, (s) => s.byId)[requestId];

/** The answer that takes long while its card stays: only that one stands on the card then. Null when there is none. */
export function lateOption(a: OnWay | undefined): string | null {
  return a?.shown && !a.went && "optionId" in a.answer ? a.answer.optionId : null;
}
/** The same for the answer to a question. */
export function lateAnswer(a: OnWay | undefined): ElicitationAnswer | null {
  return a?.shown && !a.went && "response" in a.answer ? a.answer.response : null;
}

/** What the row of a session says while its answer is still on its way; null when it asks for another one too. */
export function useAnswerSending(sessionId: string, pendingInputs = 0): string | null {
  const late = Object.values(useStore(onWay, (s) => s.byId)).filter((a) => a.sessionId === sessionId && a.shown);
  // The hub counts the ones whose card is still there among what waits for the owner.
  const asks = pendingInputs > late.filter((a) => !a.went).length;
  return late.length === 0 || asks ? null : sendingWords(late[0]!.name ?? "Your answer");
}

/** "Allow, sending". */
export const sendingWords = (name: string): string => `${name}, sending`;

const answered = (sessionId: string): Array<[id: string, a: OnWay]> => Object.entries(onWay.get().byId).filter(([, a]) => a.sessionId === sessionId && a.went);

/** A session as the hub tells it, without the requests that are answered here: the hub may not know that yet. */
export function withoutAnswered<S extends SessionSummary>(s: S): S {
  const open = answered(s.sessionId).filter(([, a]) => a.hub !== "has");
  if (open.length === 0) return s;
  // Nothing waits there: the hub has them all, and what waits after this is another request.
  const hub = s.pendingInputs === 0 ? "has" : "unsure";
  onWay.set(({ byId }) => ({ byId: { ...byId, ...Object.fromEntries(open.map(([id, a]) => [id, { ...a, hub }])) } }));
  const pendingInputs = Math.max(0, s.pendingInputs - open.length);
  return { ...s, pendingInputs, ...(pendingInputs === 0 && s.state === "awaiting_permission" ? { state: "running" as const } : {}) };
}

/** The same for the words of its requests. */
export function withoutAnsweredIn(d: SessionDetail): SessionDetail {
  const ids = answered(d.sessionId).map(([id]) => id);
  return ids.length === 0 ? d : { ...d, permissions: d.permissions.filter((p) => !ids.includes(p.requestId)), elicitations: d.elicitations.filter((e) => !ids.includes(e.requestId)) };
}
