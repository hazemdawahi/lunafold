import { useEffect, useState } from "react";
import { sessionsApi } from "../api/routes.ts";
import { whenSignedOut } from "./app.ts";
import { models, noteModel } from "./models.ts";
import { useStore } from "./store.ts";

// The model of a session that this browser has never opened. Only New session asks for it, so it is no part of details.ts.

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
