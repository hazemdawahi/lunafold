import { D, type AcpPermissionOption, type ElicitationAnswer, type ElicitationResolvedData, type PermissionResolvedData, type SessionSummary } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { sessionsApi } from "../api/routes.ts";
import { withStepUp } from "../auth/stepUp.ts";
import { yesStands } from "./agentMode.ts";
import { app, toast, whenSignedOut } from "./app.ts";
import { openRequests } from "./details.ts";
import { optimistic, patchSession } from "./optimistic.ts";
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

export async function answerPermission(sessionId: string, requestId: string, option: AcpPermissionOption, session: Pick<SessionSummary, "where"> | null): Promise<void> {
  const answer = () => sessionsApi.answerPermission(sessionId, requestId, option.optionId);
  try {
    // An allow on a computer asks for the unlock first. Any other answer asks only when the hub says so: the session may
    // have moved to the computer since this page last heard of it.
    await withStepUp(answer, {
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

export async function answerQuestion(sessionId: string, requestId: string, response: ElicitationAnswer): Promise<void> {
  try {
    await sessionsApi.answerElicitation(sessionId, requestId, response);
  } catch (e) {
    if (isApiError(e, "already_resolved")) toast("This question was already answered.");
    else throw e;
  }
}

type Resolved = PermissionResolvedData | ElicitationResolvedData;

/** What this page has answered, by the request: the conversation shows it as answered before the hub's own word of it is there. */
const given = createStore<{ byId: Readonly<Record<string, Resolved>> }>({ byId: {} });
whenSignedOut(() => given.set({ byId: {} }));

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
export const answerHere = (sessionId: string, answer: Parameters<typeof noteGiven>[1], run: () => Promise<unknown>): Promise<boolean> => optimistic(() => noteGiven(sessionId, answer), run, "Not answered.");
