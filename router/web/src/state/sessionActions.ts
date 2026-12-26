import { D, type AgentKind, type SessionSummary } from "../contract.ts";
import { ApiError } from "../api/errors.ts";
import { sessionsApi } from "../api/routes.ts";
import { withStepUp } from "../auth/stepUp.ts";
import { app, dismissToast, toast, whenSignedOut } from "./app.ts";
import { optimistic, patchSession, toastWithUndo } from "./optimistic.ts";
import { sendTap, TapOver } from "./sending.ts";
import { applySessionsChanged, movesAtTurnEnd } from "./sessions.ts";
import { createStore, useStore } from "./store.ts";

// What the owner does with a session, from any screen that shows it (files-api.md §10.2, §10.5, §10.7). Rename and
// archive show at once and are put back when the hub refuses; deleting for good waits for the hub.

/** Also while a move waits for the reply to end: the hub calls the session's state a move already (stream.md §7.1). */
export function isTurnRunning(s: Pick<SessionSummary, "state" | "moveAtTurnEnd" | "switchAtTurnEnd">): boolean {
  return s.state === "running" || s.state === "awaiting_permission" || movesAtTurnEnd(s);
}

function keep(s: SessionSummary): void {
  app.set((st) => ({ sessions: applySessionsChanged(st.sessions, [s], []) }));
}

/** The replies this page has asked to end, by their session: which turn it was, where the page knows it. */
const stopping = createStore<{ byId: Readonly<Record<string, string | null>> }>({ byId: {} });
whenSignedOut(() => stopping.set({ byId: {} }));

/** From the tap on Stop until that reply has ended. `turn` is the one that runs now. */
export function useStopping(sessionId: string, turn: string | null): boolean {
  const byId = useStore(stopping, (s) => s.byId);
  return sessionId in byId && byId[sessionId] === turn;
}

/**
 * Ends the reply that runs. The page says so at once; the line goes when the reply has ended. A Stop that may have been
 * lost is sent again while that reply still runs, and names it: it never stops the next one.
 */
export async function cancelTurn(id: string, turn: string | null): Promise<void> {
  const others = () => Object.fromEntries(Object.entries(stopping.get().byId).filter(([other]) => other !== id));
  const goesOn = () => stopping.set({ byId: others() });
  await optimistic(
    () => {
      stopping.set({ byId: { ...others(), [id]: turn } });
      return goesOn;
    },
    async () => {
      const runs = () => [app.get().sessions[id]].some((s) => s && isTurnRunning(s));
      const { sent, again } = (await sendTap(
        { id: `stop:${id}`, sessionId: id, at: Date.now() },
        {
          life: D.idempotencyTtlMs,
          kept: false,
          call: async (again) => {
            if (again && !runs()) throw new TapOver();
            // Nobody knows which one was meant: the one that runs now may be another.
            if (again && turn === null) throw new ApiError(0, { code: "unavailable", retryable: false });
            return { ...(await sessionsApi.cancel(id, turn ?? undefined)), again };
          },
        },
      ))!;
      if (sent) return;
      goesOn();
      // While one runs it is the next one, and his tap was for the one before.
      if (!again && !runs()) toast("No reply is running.");
    },
    "Not stopped.",
  );
}

export async function retrySession(id: string): Promise<void> {
  const { request } = await sessionsApi.retry(id);
  // Its agent never had a message, so another session starts with them (files-api.md §10.7): that one opens once it is there.
  if (request) app.set({ openRequest: request });
  toast("Trying again…", "success");
}

/** An empty title gives the session the agent's title again. */
export function renameSession(s: SessionSummary, title: string): Promise<boolean> {
  const next = title.trim().slice(0, 200) || null;
  return optimistic(
    () => patchSession(s.sessionId, { title: next }),
    async () => keep(await sessionsApi.patch(s.sessionId, { title: next })),
    "Not renamed.",
  );
}

/** Archives a session, with Undo in the toast, or brings it back. The line is there at once, as the change is. */
export async function archiveSession(s: SessionSummary, archived: boolean): Promise<boolean> {
  const asked = optimistic(
    () => patchSession(s.sessionId, { archived }),
    async () => keep(await sessionsApi.patch(s.sessionId, { archived })),
    archived ? "Not archived." : "Not brought back.",
  );
  // Undo waits for the first answer: the hub does the two in their order.
  const said = archived ? toastWithUndo("Archived.", async () => (await asked) && archiveSession({ ...s, archived: true }, false)) : toast("Back in the list of sessions.", "success");
  const done = await asked;
  if (!done) dismissToast(said);
  return done;
}

/** Deletes a session for good, after the unlock. The caller has asked the owner. */
export async function purgeSession(s: SessionSummary): Promise<void> {
  await withStepUp(() => sessionsApi.purge(s.sessionId), { reason: "Delete a session for good" });
  app.set((st) => ({ sessions: applySessionsChanged(st.sessions, [], [s.sessionId]) }));
}

/** The agent that the owner has just tapped in the list of an open session. Its page asks how it should go on, before anything changes. */
const asked = createStore<{ bySession: Readonly<Record<string, AgentKind>> }>({ bySession: {} });
whenSignedOut(() => asked.set({ bySession: {} }));

/** Null: he is done with it. */
export function askAgent(sessionId: string, agent: AgentKind | null): void {
  const { [sessionId]: _, ...others } = asked.get().bySession;
  asked.set({ bySession: agent === null ? others : { ...others, [sessionId]: agent } });
}

export const useAskedAgent = (sessionId: string): AgentKind | null => useStore(asked, (s) => s.bySession)[sessionId] ?? null;
