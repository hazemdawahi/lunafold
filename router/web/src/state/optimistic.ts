import { D, type SessionSummary } from "../contract.ts";
import { describeError } from "../api/errors.ts";
import { isCancelled } from "../auth/stepUp.ts";
import { app, toast, type Toast } from "./app.ts";

// An action shows its result under the finger and asks the hub after that. When the hub does not do it, the page is as
// it was before, and one line says so. What deletes, erases, revokes, signs out or needs the unlock never goes through
// `optimistic`: there the button waits for the answer. What can be taken back afterwards says so with `toastWithUndo`.

/**
 * `apply` changes the page and gives back what puts it back; `run` asks the hub; `failed` is what did not happen ("Not
 * archived."). True when the hub did it.
 */
export async function optimistic(apply: () => () => void, run: () => Promise<unknown>, failed: string): Promise<boolean> {
  const putBack = apply();
  try {
    await run();
    return true;
  } catch (e) {
    putBack();
    if (!isCancelled(e)) toast(`${failed} ${describeError(e)}`, "error");
    return false;
  }
}

/** Says what was done, with the way back as its one button. When the way back fails, one line says so. Gives back its number. */
export function toastWithUndo(text: string, undo: () => unknown, kind: Toast["kind"] = "success"): number {
  const back = async () => {
    try {
      await undo();
    } catch (e) {
      if (!isCancelled(e)) toast(`Not undone. ${describeError(e)}`, "error");
    }
  };
  return toast(text, kind, D.webUndoMs, { label: "Undo", run: () => void back() });
}

/** Changes fields of a session on the page. What puts them back leaves a field alone that the hub has changed since. */
export function patchSession(sessionId: string, patch: Partial<SessionSummary>): () => void {
  const before = app.get().sessions[sessionId];
  if (!before) return () => undefined;
  app.set((s) => ({ sessions: { ...s.sessions, [sessionId]: { ...before, ...patch } } }));
  return () => {
    const now = app.get().sessions[sessionId];
    if (!now) return;
    const back = Object.fromEntries(Object.entries(patch).flatMap(([k, v]) => (now[k as keyof SessionSummary] === v ? [[k, before[k as keyof SessionSummary]]] : [])));
    app.set((s) => ({ sessions: { ...s.sessions, [sessionId]: { ...now, ...back } } }));
  };
}
