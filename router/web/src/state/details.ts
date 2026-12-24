import { useEffect, useState } from "react";
import type { SessionDetail } from "../contract.ts";
import { sessionsApi } from "../api/routes.ts";
import { app, whenSignedOut } from "./app.ts";
import { models, noteModel } from "./models.ts";
import { patchSession } from "./optimistic.ts";
import { createStore, useStore } from "./store.ts";

// What a session that is not open asks for: its requests are only in its detail, so Home asks for the details of the
// sessions that wait, a few at most, once the page shows, and again when one of them changes. Never on a timer.

/** At most this many details for Home: a free hub answers them all the same day. */
export const DETAILS_MAX = 6;

interface OpenRequests {
  byId: Readonly<Record<string, SessionDetail>>;
  /** Sessions whose words do not come: more wait than Home asks for, or the hub did not answer. */
  without: Readonly<Record<string, true>>;
}

export const openRequests = createStore<OpenRequests>({ byId: {}, without: {} });

/** Sessions whose detail is on its way, with the `updatedAt` it was asked for. */
const asked = new Map<string, number>();

function goWithout(ids: readonly string[]): void {
  const { without } = openRequests.get();
  if (ids.some((id) => !without[id])) openRequests.set({ without: { ...without, ...Object.fromEntries(ids.map((id) => [id, true as const])) } });
}

/** Loads the details that are missing or older than what the list says about their session. */
export async function loadOpenRequests(ids: readonly string[]): Promise<void> {
  goWithout(ids.slice(DETAILS_MAX));
  await Promise.all(
    ids.slice(0, DETAILS_MAX).map(async (id) => {
      const wanted = app.get().sessions[id]?.updatedAt ?? 0;
      const have = openRequests.get().byId[id];
      if ((have && have.updatedAt >= wanted) || asked.get(id) === wanted) return;
      asked.set(id, wanted);
      try {
        const detail = await sessionsApi.get(id);
        noteModel(detail);
        openRequests.set((s) => ({ byId: { ...s.byId, [id]: detail }, without: Object.fromEntries(Object.entries(s.without).filter(([x]) => x !== id)) }));
      } catch {
        // The card says that Claude waits and opens the session; the next change of the session asks again.
        goWithout([id]);
      } finally {
        if (asked.get(id) === wanted) asked.delete(id);
      }
    }),
  );
}

export function forgetOpenRequests(): void {
  asked.clear();
  openRequests.set({ byId: {}, without: {} });
}
whenSignedOut(forgetOpenRequests);

/** Whether the words of a waiting session are still on their way: its card keeps their place. */
export function useWordsComing(id: string | null): boolean {
  const { byId, without } = useStore(openRequests, (s) => s);
  return id !== null && !byId[id] && !without[id];
}

// Answered somewhere else: the request in the detail is not the one that waits next.
app.subscribe((s) => {
  const { byId } = openRequests.get();
  const over = Object.keys(byId).filter((id) => {
    const now = s.sessions[id];
    return !now || (now.pendingInputs === 0 && now.pausedReason !== "trust_needed");
  });
  if (over.length > 0) openRequests.set({ byId: Object.fromEntries(Object.entries(byId).filter(([id]) => !over.includes(id))) });
});

/** The details of the sessions that wait, as they come. Asks after the first paint. */
export function useOpenRequests(ids: readonly string[]): Readonly<Record<string, SessionDetail>> {
  const byId = useStore(openRequests, (s) => s.byId);
  const key = ids.join(" ");
  const changed = useStore(app, (s) => key.split(" ").map((id) => s.sessions[id]?.updatedAt ?? 0).join(" "));
  useEffect(() => {
    if (!key) return;
    const frame = requestAnimationFrame(() => void loadOpenRequests(key.split(" ")));
    return () => cancelAnimationFrame(frame);
  }, [key, changed]);
  return byId;
}

/** The sessions that were asked for their model alone, each once: the one used last in a project says it for the next. */
const modelAsked = new Map<string, Promise<void>>();
whenSignedOut(() => modelAsked.clear());

function askModel(id: string): Promise<void> {
  const before = modelAsked.get(id);
  if (before) return before;
  // One that did not come is asked for again the next time a page wants it.
  const now = sessionsApi.get(id).then(noteModel, () => void modelAsked.delete(id));
  modelAsked.set(id, now);
  return now;
}

/**
 * Asks for the model of a session that this browser has never seen, so that New session names the exact one. True while
 * the answer is on its way; without one the page says what it knows.
 */
export function useModelComing(id: string | undefined): boolean {
  const seen = useStore(models, (s) => s.seen);
  const [answered, setAnswered] = useState<string | null>(null);
  const wanted = id !== undefined && !seen[id] && answered !== id ? id : null;
  useEffect(() => {
    if (wanted === null) return;
    let here = true;
    void askModel(wanted).then(() => {
      if (here) setAnswered(wanted);
    });
    return () => {
      here = false;
    };
  }, [wanted]);
  return wanted !== null;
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
