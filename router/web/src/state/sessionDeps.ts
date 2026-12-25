import { sessionsApi } from "../api/routes.ts";
import { getViewer, sessionMessages, whenSignedOut } from "./app.ts";
import { SessionController, type SessionDeps } from "./sessionController.ts";

/** Browser wiring of a session controller: the app's viewer socket, HTTP routes and animation-frame renders. */
export function browserSessionDeps(): SessionDeps {
  return {
    getDetail: (id) => sessionsApi.get(id),
    getEvents: (id, q) => sessionsApi.events(id, q),
    subscribe: (sub) => getViewer()?.subscribeSession(sub) ?? (() => undefined),
    resubscribe: (id) => getViewer()?.resubscribe(id),
    onMessage: (fn) => sessionMessages.on(fn),
    setTimeout: (fn, ms) => window.setTimeout(fn, ms),
    clearTimeout: (h) => window.clearTimeout(h as number),
    schedule: (fn) => void requestAnimationFrame(() => fn()),
  };
}

// The sessions opened last stay in memory: one you come back to shows at once as it was, and the socket sends what came
// meanwhile. The one used longest ago goes first, and one that has grown very long is not kept.
const KEPT = 5;
const KEPT_EVENTS = 2000;
/** A session that was opened ahead (warmSession) and that nobody came to look at. */
const LOOK_WITHIN_MS = 30_000;

const open = new Map<string, SessionController>();
whenSignedOut(() => {
  for (const c of open.values()) c.stop();
  open.clear();
});

function take(sessionId: string): SessionController {
  const c = open.get(sessionId) ?? new SessionController(sessionId, browserSessionDeps());
  open.delete(sessionId);
  open.set(sessionId, c);
  for (const [id, old] of open) {
    if (open.size <= KEPT) break;
    if (!old.running) open.delete(id);
  }
  return c;
}

/** One that is still in memory with its messages. */
export function heldSession(sessionId: string): SessionController | null {
  const c = open.get(sessionId);
  return c?.store.get().phase === "ready" ? c : null;
}

/** The session on the screen. `closeSession` is called when the screen goes; one that could not be drawn is not kept. */
export function openSession(sessionId: string): SessionController {
  const c = take(sessionId);
  void c.start();
  return c;
}

export function closeSession(c: SessionController, broken = false): void {
  c.stop();
  if (broken || c.timeline.size > KEPT_EVENTS || c.store.get().phase !== "ready") open.delete(c.sessionId);
}

/** Loads a session before its screen shows: a new one is there with its first message when the page goes to it. */
export async function warmSession(id: string): Promise<void> {
  const c = take(id);
  const shown = c.running;
  await c.start();
  if (shown) return;
  // The screen that opens it takes it over; without one it is closed again.
  window.setTimeout(() => {
    if (c.running && !document.querySelector(`[data-session="${CSS.escape(id)}"]`)) closeSession(c);
  }, LOOK_WITHIN_MS);
}
