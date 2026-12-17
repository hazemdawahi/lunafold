import { sessionsApi } from "../api/routes.ts";
import { getViewer, sessionMessages } from "./app.ts";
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

export function openSession(sessionId: string): SessionController {
  const c = new SessionController(sessionId, browserSessionDeps());
  void c.start();
  return c;
}
