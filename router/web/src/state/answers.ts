import { D, type AcpPermissionOption, type ElicitationAnswer, type ElicitationResolvedData, type PermissionResolvedData, type SessionSummary } from "../contract.ts";
import { describeError, isApiError } from "../api/errors.ts";
import { sessionsApi } from "../api/routes.ts";
import { isCancelled, withStepUp } from "../auth/stepUp.ts";
import { yesStands } from "./agentMode.ts";
import { app, hubAway, toast, whenSignedOut } from "./app.ts";
import { openRequests } from "./details.ts";
import { onWay, type OnWay } from "./onWay.ts";
import { optimistic, patchSession } from "./optimistic.ts";
import { outlives, sendTap, TapOver, type Tap } from "./sending.ts";
import { applySessionsChanged } from "./sessions.ts";
import { createStore, useStore } from "./store.ts";

// The answers to what an agent asks (stream.md §10), given on Home and in the session with the same calls.

/**
 * Allowing an action of a session on a computer needs a recent unlock (auth.md §4.4), or the owner's yes to the modes in
 * which nothing asks: who allowed that has allowed this (D-378). Any other answer needs neither.
 */
export function needsApproveStepUp(option: AcpPermissionOption, session: Pick<SessionSummary, "where"> | null): boolean {
  return option.kind.startsWith("allow") && session?.where === "laptop" && !yesStands(app.get().status);
}

/** The same for a card on the screen, which hears when the owner gives his yes or takes it back. */
export function useApproveStepUp(session: Pick<SessionSummary, "where"> | null): (option: AcpPermissionOption) => boolean {
  useStore(app, (s) => yesStands(s.status));
  return (option) => needsApproveStepUp(option, session);
}

/** Takes an answered request off the page at once; what comes back puts it there again (state/optimistic.ts). */
export function takeRequest(sessionId: string, requestId: string): () => void {
  const detail = openRequests.get().byId[sessionId];
  const waiting = app.get().sessions[sessionId]?.pendingInputs ?? 0;
  // The hub said first that nothing waits there any more.
  if (waiting === 0 && !detail) return () => undefined;
  const left = Math.max(0, waiting - 1);
  const putBack = patchSession(sessionId, left > 0 ? { pendingInputs: left } : { pendingInputs: 0, state: "running" });
  if (detail) {
    const without = { ...detail, permissions: detail.permissions.filter((p) => p.requestId !== requestId), elicitations: detail.elicitations.filter((e) => e.requestId !== requestId) };
    openRequests.set((s) => ({ byId: { ...s.byId, [sessionId]: without } }));
  }
  return () => {
    putBack();
    if (detail) openRequests.set((s) => ({ byId: { ...s.byId, [sessionId]: detail } }));
  };
}

/** What a card does with its answer: `went` when the card has gone with the tap. */
type Went = { went?: boolean; name?: string };

/** Sends an answer until the hub has it (state/sending.ts), and says on the page that it is on its way when that takes long. */
async function send(sessionId: string, requestId: string, answer: OnWay["answer"], { went = false, name }: Went, { again = false, kept = true, at = Date.now() } = {}): Promise<void> {
  // The second of two taps, here or on another card of the same request.
  if (onWay.get().byId[requestId]) throw new TapOver();
  const note = (patch: Partial<OnWay>) => onWay.set((s) => (s.byId[requestId] ? { byId: { ...s.byId, [requestId]: { ...s.byId[requestId], ...patch } } } : {}));
  onWay.set((s) => ({ byId: { ...s.byId, [requestId]: { sessionId, name: name ?? null, answer, went, shown: again || hubAway() } } }));
  const slow = setTimeout(() => note({ shown: true }), D.webSlowAfterMs);
  let repeated = again;
  try {
    await sendTap(
      { id: requestId, sessionId, at, answer },
      {
        life: D.stepUpApproveMaxAgeMs,
        kept,
        again,
        call: async (once) => {
          repeated = once;
          try {
            if ("optionId" in answer) await sessionsApi.answerPermission(sessionId, requestId, answer.optionId, true);
            else await sessionsApi.answerElicitation(sessionId, requestId, answer.response, outlives(answer));
          } catch (e) {
            // The one that was lost on its way counted, or nobody waits for it any more. Another one that counted is told. A
            // browser sends a request again by itself too, when its connection died: then the first word is of the second one.
            if (isApiError(e, ...OVER) && (once ? e.details.same !== false : e.details.same === true)) return;
            // Nothing asks the owner to unlock by itself: the card asks again.
            if (once && isApiError(e, "step_up_required")) throw new TapOver();
            throw e;
          }
        },
      },
    );
  } finally {
    clearTimeout(slow);
    const unsure = onWay.get().byId[requestId]?.hub === "unsure";
    onWay.set((s) => ({ byId: Object.fromEntries(Object.entries(s.byId).filter(([id]) => id !== requestId)) }));
    // The hub's news may have been from before the answer: how it is now.
    if (repeated || unsure) void lookAt(sessionId);
  }
}

const OVER = ["already_resolved", "input_closed", "expired", "not_found", "session_not_found"];

async function lookAt(sessionId: string): Promise<void> {
  try {
    const now = await sessionsApi.get(sessionId);
    app.set((s) => (now.updatedAt >= (s.sessions[sessionId]?.updatedAt ?? Infinity) ? { sessions: applySessionsChanged(s.sessions, [now], []) } : {}));
    openRequests.set((s) => (s.byId[sessionId] ? { byId: { ...s.byId, [sessionId]: now } } : {}));
  } catch {
    // the hub's next word of it says the same
  }
}

export async function answerPermission(sessionId: string, requestId: string, option: AcpPermissionOption, session: Pick<SessionSummary, "where"> | null, went = false): Promise<void> {
  const run = () => send(sessionId, requestId, { optionId: option.optionId }, { went, name: option.name });
  try {
    // An allow on a computer asks for the unlock first, and is kept only after it. Any other answer asks only when the hub
    // says so: the session may have moved to the computer since this page last heard of it.
    await withStepUp(run, {
      reason: "Allow this action on your computer",
      maxAgeMs: D.stepUpApproveMaxAgeMs,
      precheck: needsApproveStepUp(option, session),
    });
  } catch (e) {
    if (isApiError(e, "already_resolved")) {
      toast("This request was already answered.");
      return;
    }
    throw e;
  }
}

/** `typed`: it has words of the owner's own, which can be a password, so the answer stays in the page (state/elicitation.ts `typedIn`). */
export async function answerQuestion(sessionId: string, requestId: string, response: ElicitationAnswer, { typed = false, ...card }: Went & { typed?: boolean } = {}): Promise<void> {
  try {
    await send(sessionId, requestId, { response }, card, { kept: !typed });
  } catch (e) {
    if (isApiError(e, "already_resolved")) toast("This question was already answered.");
    else throw e;
  }
}

/** An answer of an earlier page of this browser, or of another tab: its card says that it is on its way. */
export async function takeUpAnswer(tap: Tap): Promise<void> {
  const { id, sessionId, at, answer } = tap;
  if (!answer || onWay.get().byId[id]) return;
  try {
    await send(sessionId, id, answer, {}, { again: true, at });
  } catch (e) {
    if (isApiError(e, "already_resolved")) toast(`This ${"optionId" in answer ? "request" : "question"} was already answered.`);
    else if (!isCancelled(e)) toast(`Not answered. ${describeError(e)}`, "error");
  }
}

/**
 * The card goes at once, and comes back when the hub does not take the answer. While the hub cannot be reached it stays,
 * and its button says that the answer is on its way. `take` takes the card off the page.
 */
export function answerWith(take: () => () => void, run: (went: boolean) => Promise<unknown>): Promise<boolean> {
  const stays = hubAway();
  const none = () => undefined;
  return optimistic(
    stays ? () => none : take,
    async () => {
      await run(!stays);
      if (stays) take();
    },
    "Not answered.",
  );
}

type Resolved = PermissionResolvedData | ElicitationResolvedData;

/** What this page has answered, by the request: the conversation shows it as answered before the hub's own word of it is there. */
const given = createStore<{ byId: Readonly<Record<string, Resolved>> }>({ byId: {} });
whenSignedOut(() => {
  given.set({ byId: {} });
  onWay.set({ byId: {} });
});

/** The answer this page has given to a request; null for one that is open here. */
export function useGiven<R extends Resolved>(requestId: string): R | null {
  return (useStore(given, (s) => s.byId)[requestId] as R | undefined) ?? null;
}

/** The request reads as answered from now on. What comes back opens it again. */
export function noteGiven(sessionId: string, answer: Pick<PermissionResolvedData, "requestId" | "outcome"> | Pick<ElicitationResolvedData, "requestId" | "response">): () => void {
  const { requestId } = answer;
  const putBack = takeRequest(sessionId, requestId);
  given.set((s) => ({ byId: { ...s.byId, [requestId]: { ...answer, by: "viewer", principal: null } } }));
  return () => {
    given.set((s) => ({ byId: Object.fromEntries(Object.entries(s.byId).filter(([id]) => id !== requestId)) }));
    putBack();
  };
}

/** Answers a request in its session: at once under the finger, as on Home, and open again when the hub does not take it. */
export const answerHere = (sessionId: string, answer: Parameters<typeof noteGiven>[1], run: (went: boolean) => Promise<unknown>): Promise<boolean> => answerWith(() => noteGiven(sessionId, answer), run);
