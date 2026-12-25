import { useEffect, useMemo, useState, type ReactElement } from "react";
import type { SessionDetail } from "../../contract.ts";
import { app } from "../../state/app.ts";
import type { EarlierView } from "../../state/earlier.ts";
import type { Machine } from "../../state/machines.ts";
import { carryBox } from "../../state/outbox.ts";
import { warmSession } from "../../state/sessionDeps.ts";
import { createStore, useStore } from "../../state/store.ts";
import { currentRoute, href, navigate } from "../router.ts";
import { Passage, speaksIn } from "./ChatBlock.tsx";
import { Here } from "./context.ts";

// A conversation that another agent went on with is one page (state/earlier.ts): what the agents before had stands over
// the messages of the one on the screen, and a page that shows an earlier part goes to the one that is current.

/** What loads them, as most conversations have one agent: null until the first one with two. */
let code: typeof import("../../state/earlier.ts") | null = null;
const fetchCode = () => import("../../state/earlier.ts").then((m) => void (code = m));

/** While nothing of them is here. */
const NONE = createStore<EarlierView>({ parts: [], older: "start", error: null });

/** The parts before a session, the oldest first, as passages of its conversation. `before` is the session it goes on from. */
export function useEarlier(before: string | null, machines: readonly Machine[]) {
  const [, came] = useState(0);
  const has = code;
  const earlier = useMemo(() => (before && has ? new has.Earlier(before) : null), [before, has]);
  useEffect(() => {
    if (before && !code) void fetchCode().then(() => came((n) => n + 1), () => undefined);
  }, [before]);
  useEffect(() => {
    earlier?.start();
    return () => earlier?.close();
  }, [earlier]);
  const view = useStore(earlier?.store ?? NONE, (s) => s);
  const passages = useMemo(
    () =>
      view.parts.flatMap((part): ReactElement[] => {
        const own = has!.passagesIn(part);
        const here = { sessionId: part.id, session: part.session, machines };
        return own.map((p, i) => (
          <Here.Provider key={p.key} value={here}>
            <Passage p={p} who={speaksIn(own, i, part.session?.agent)} working={false} comes={false} />
          </Here.Provider>
        ));
      }),
    [has, view.parts, machines],
  );
  return {
    passages,
    older: before && !earlier ? ("more" as const) : view.older,
    error: view.error,
    /** What did not come waits for a tap. */
    fills: earlier !== null && view.error === null,
    /** A download that did not come is asked for again. */
    load: (calm?: () => Promise<void>) => (earlier ? earlier.load(calm) : fetchCode().then(() => came((n) => n + 1), () => undefined)),
    clearError: () => earlier?.clearError(),
  };
}

/** The session that goes on with this one; null while this one is current. */
function useNext(sessionId: string, detail: SessionDetail | null): string | null {
  const listed = useStore(app, (s) => Object.values(s.sessions).find((x) => x.continues === sessionId)?.sessionId ?? null);
  return detail?.continuedBy ?? listed;
}

/** Goes on to the current session once it can show what it has, with what is typed here. */
export function useFollow(sessionId: string, detail: SessionDetail | null): void {
  const next = useNext(sessionId, detail);
  useEffect(() => {
    if (!next) return;
    let left = false;
    void Promise.all([warmSession(next), fetchCode()])
      .catch(() => undefined)
      .then(() => {
        if (left) return;
        carryBox(sessionId, next);
        navigate(href(["s", next], Object.fromEntries(currentRoute().query)), true);
      });
    return () => void (left = true);
  }, [sessionId, next]);
}
