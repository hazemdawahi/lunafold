import { useEffect, useMemo, useReducer, useState } from "react";
import { app } from "../../state/app.ts";
import type { BigViews } from "../../state/bigFiles.ts";
import { jobsOf, runs } from "../../state/jobs.ts";
import type { Machine } from "../../state/machines.ts";
import { createStore, useStore } from "../../state/store.ts";
import type { WorkspaceLine } from "../../state/upToDate.ts";
import { usePlacedWarnings } from "../../state/warnings.ts";
import { useHubWay, useNow, useSpaces } from "../hooks.ts";

/** What makes the sentence is a download of its own, so that the start stays small. It begins with the page, as the way to the hub does. */
let made: typeof import("./bigLine.ts") | undefined;
/** A download that failed is tried again after so long. */
const AGAIN_AFTER_MS = 2000;
const NO_VIEWS = createStore<BigViews>({ by: {}, late: {} });

/** Undefined while it is on its way, null after it was lost. */
function useMaker(): typeof made | null {
  const [part, setPart] = useState<typeof made | null>(made);
  const [tries, again] = useReducer((n: number) => n + 1, 0);
  useEffect(() => {
    let timer = 0;
    if (!made) {
      import("./bigLine.ts").then(
        (m) => setPart((made = m)),
        () => {
          setPart(null);
          timer = window.setTimeout(again, AGAIN_AFTER_MS);
        },
      );
    }
    return () => window.clearTimeout(timer);
  }, [tries]);
  return part;
}

/** What the one sentence of the first screen says now (state/upToDate.ts). `known` is false while an answer is on its way. */
export function useWorkspaceLine(machines: readonly Machine[]): { line: WorkspaceLine | null; known: boolean } {
  // A status from before this connection says nothing: what changed while it was gone comes with the next one.
  const open = useStore(app, ({ conn, stale, status }) => conn.kind === "open" && !stale && status !== null && status.serverTime >= (conn.welcome?.serverTime ?? 0));
  const live = useHubWay() === "there" && open;
  const status = useStore(app, (s) => s.status);
  const spaces = useSpaces();
  const now = useNow();
  const warnings = usePlacedWarnings(now);
  const part = useMaker();
  useEffect(() => part?.keepBigFiles(spaces.map((s) => s.spaceId)), [part, spaces]);
  const views = useStore(part?.views ?? NO_VIEWS, (s) => s);
  const line = useMemo(() => {
    if (!part) return live ? part : undefined;
    const atWork = new Set(jobsOf(status).filter(runs).map((j) => j.deviceId));
    return part.upToDate({ machines, warnings, spaces, guards: status?.guards ?? [], atWork, big: part.bigLine(views, spaces, machines), live, now });
  }, [part, machines, warnings, spaces, status, views, live, now]);
  return { line: line ?? null, known: line !== undefined };
}
