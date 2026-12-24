import { useEffect, useReducer, useRef } from "react";
import { app } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { steady } from "../home/tree.ts";

/** Puts a list, the newest first, in the order it was last seen in. A key is different for each row of the screen. */
export type Keep = <T>(list: readonly T[], keyOf: (item: T) => string) => T[];

/**
 * The order of a screen's lists. Two sessions that work take turns in being the newest, every few seconds: while the page
 * is looked at each row keeps its place, and none goes away under a finger (as on Home, ui/home/tree.ts). A new look
 * finds what was used last on top again.
 */
export function useSteady(): Keep {
  const stale = useStore(app, (s) => s.stale);
  const seen = useRef<ReadonlyMap<string, number>>(new Map());
  const [, lookAnew] = useReducer((n: number) => n + 1, 0);
  useEffect(() => {
    const turn = () => {
      if (!document.hidden) return;
      seen.current = new Map();
      lookAnew();
    };
    document.addEventListener("visibilitychange", turn);
    return () => document.removeEventListener("visibilitychange", turn);
  }, []);
  const shown: string[] = [];
  useEffect(() => {
    // How it was last time is no order to keep: the hub's answer has its own.
    if (!stale) seen.current = new Map(shown.map((key, i) => [key, i]));
  });
  return (list, keyOf) => {
    const out = steady(list, keyOf, seen.current);
    for (const item of out) shown.push(keyOf(item));
    return out;
  };
}
