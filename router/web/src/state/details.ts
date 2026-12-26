import { useEffect } from "react";
import type { SessionDetail } from "../contract.ts";
import { sessionsApi } from "../api/routes.ts";
import { app, whenSignedOut } from "./app.ts";
import { noteModel } from "./models.ts";
import { withoutAnsweredIn } from "./onWay.ts";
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
        const detail = withoutAnsweredIn(await sessionsApi.get(id));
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
