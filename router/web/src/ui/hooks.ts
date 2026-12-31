import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type RefObject } from "react";
import { D, type DeploymentStatus, type Space } from "../contract.ts";
import { app, connectionCut, whenSignedOut } from "../state/app.ts";
import { useStore } from "../state/store.ts";

const NO_SPACES: Space[] = [];

export function useSpaces(): Space[] {
  return useStore(app, (s) => s.status?.spaces ?? NO_SPACES);
}

/**
 * Whether what sleeps in this version is awake at this hub (contracts/launch.md); null before the hub has said it. The copy of
 * the last look says nothing of it.
 */
export const useAwake = (feature: NonNullable<DeploymentStatus["awake"]>[number]): boolean | null =>
  useStore(app, (s) => s.status?.awake?.includes(feature) || (s.status && !s.stale ? false : null));

/** Re-renders every `ms` for relative times and countdowns. */
export function useNow(ms = 30_000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = window.setInterval(() => setNow(Date.now()), ms);
    return () => window.clearInterval(t);
  }, [ms]);
  return now;
}

/** True once `active` has lasted `ms`: a wait that long says what the page waits for (state/words.ts WAIT). */
export function useSlow(active: boolean, ms: number = D.webSlowAfterMs): boolean {
  const [slow, setSlow] = useState(false);
  useEffect(() => {
    if (!active) return setSlow(false);
    const t = window.setTimeout(() => setSlow(true), ms);
    return () => window.clearTimeout(t);
  }, [active, ms]);
  return active && slow;
}

const SETTLES_MS = 700;
/** On a page that has just opened: only the second of a double tap comes so soon, nobody who has seen the button does. */
const OPENS_MS = 300;

/**
 * False for a moment after something else stands at a place (`what` names it), and true from then on. Its buttons take no
 * tap until then (`pointer-events-none`): one that comes so soon was meant for what stood there before, as the second of
 * two quick ones is. `opens` is for what a page opens with: there the first moment is shorter.
 */
export function useSettled(what = "", opens = false): boolean {
  const [settled, setSettled] = useState<string | null>(null);
  const first = useRef(opens);
  useEffect(() => {
    const t = window.setTimeout(() => setSettled(what), first.current ? OPENS_MS : SETTLES_MS);
    first.current = false;
    return () => window.clearTimeout(t);
  }, [what]);
  return settled === what;
}

function watchOnline(onChange: () => void): () => void {
  window.addEventListener("online", onChange);
  window.addEventListener("offline", onChange);
  return () => {
    window.removeEventListener("online", onChange);
    window.removeEventListener("offline", onChange);
  };
}

/**
 * What the page says of its hub. "slow": it still shows how things were last time, and the hub has not answered for 2 s.
 * "away": it cannot be reached. The live connection alone does not say that, as it takes seconds on a slow net and breaks
 * for a moment on any: a request has failed too, or nothing has come for `webOfflineAfterMs`.
 */
export type HubWay = "there" | "slow" | "away";

/** A line that says so stands for a second at least: one that flashes only moves the page. */
const LINE_STAYS_MS = 1000;

/** One clock for all that ask: a screen that opens meanwhile does not count anew. */
let way: HubWay = "there";
let saidAt = 0;
let cutAt: number | null = null;
let wayTimer: number | undefined;
let stopWay: (() => void) | null = null;
const wayWatchers = new Set<() => void>();

function noteWay(): void {
  window.clearTimeout(wayTimer);
  const s = app.get();
  const now = Date.now();
  // Waiting for the hub's first word of all is neither: the screen says what it waits for by itself (SlowLine).
  cutAt = connectionCut(s) && s.heardAt !== null ? (cutAt ?? now) : null;
  const lasted = cutAt === null ? -1 : now - cutAt;
  const long = lasted >= D.webSlowAfterMs;
  const next: HubWay = lasted >= D.webOfflineAfterMs || (long && s.unreached) ? "away" : long && s.stale ? "slow" : "there";
  const stays = way !== "there" && next !== "away" ? saidAt + LINE_STAYS_MS - now : 0;
  if (next !== way && stays <= 0) {
    way = next;
    saidAt = now;
    for (const fn of [...wayWatchers]) fn();
  }
  const again = stays > 0 ? stays : lasted < 0 ? 0 : (long ? D.webOfflineAfterMs : D.webSlowAfterMs) - lasted;
  if (again > 0) wayTimer = window.setTimeout(noteWay, again);
}

function watchWay(onChange: () => void): () => void {
  wayWatchers.add(onChange);
  stopWay ??= app.subscribe(noteWay);
  noteWay();
  return () => {
    wayWatchers.delete(onChange);
    if (wayWatchers.size > 0) return;
    stopWay?.();
    stopWay = null;
    window.clearTimeout(wayTimer);
    cutAt = null;
    way = "there";
  };
}

/** Whether the hub is there, slow, or cannot be reached: at once when the browser says so. */
export function useHubWay(): HubWay {
  const online = useSyncExternalStore(watchOnline, () => navigator.onLine !== false);
  const failed = useStore(app, (s) => s.auth === "offline");
  const now = useSyncExternalStore(watchWay, () => way);
  return !online || failed ? "away" : now;
}

export const useOffline = (): boolean => useHubWay() === "away";

/** Where each list was left, by its address: for this page load only. */
const places = new Map<string, number>();
whenSignedOut(() => places.clear());

/** Something is under the head of a page from here on. */
const UNDER_PX = 2;
/** A page ends with more room than this over the tabs (shared/Page.tsx COLUMN): more below it, and something is behind them. */
const MORE_PX = 36;

/** Says on a scrolling element when it goes on over its top (`data-under`), and when one is at its end (`data-end`): index.css. */
export function watchEdges(el: HTMLElement): () => void {
  const note = () => {
    el.toggleAttribute("data-under", el.scrollTop > UNDER_PX);
    el.toggleAttribute("data-end", el.scrollHeight - el.scrollTop - el.clientHeight <= MORE_PX);
  };
  note();
  el.addEventListener("scroll", note, { passive: true });
  const sizes = typeof ResizeObserver === "function" ? new ResizeObserver(note) : null;
  for (const part of [el, ...el.children]) sizes?.observe(part);
  return () => {
    el.removeEventListener("scroll", note);
    sizes?.disconnect();
  };
}

/**
 * The ref of a scrolling element that opens where it was left. The place is put back before the first paint, or as soon
 * as the list is long enough for it, unless the reader has scrolled by then.
 */
export function useKeptScroll<T extends HTMLElement = HTMLDivElement>(key: string): RefObject<T | null> {
  const ref = useRef<T>(null);
  const wanted = useRef<{ key: string; top: number } | null>(null);
  useLayoutEffect(() => {
    wanted.current = { key, top: places.get(key) ?? 0 };
    const el = ref.current;
    if (!el) return;
    const note = () => {
      // A scroll while the list is still too short is not the reader's.
      if (wanted.current && el.scrollTop < wanted.current.top) return;
      wanted.current = null;
      places.set(key, el.scrollTop);
    };
    const mine = () => void (wanted.current = null);
    el.addEventListener("scroll", note, { passive: true });
    for (const type of ["wheel", "touchmove"]) el.addEventListener(type, mine, { passive: true });
    const unwatch = watchEdges(el);
    return () => {
      unwatch();
      el.removeEventListener("scroll", note);
      for (const type of ["wheel", "touchmove"]) el.removeEventListener(type, mine);
    };
  }, [key]);
  // After every render until it fits: the list may still be on its way.
  useLayoutEffect(() => {
    const el = ref.current;
    const w = wanted.current;
    if (!el || !w || w.key !== key) return;
    if (el.scrollHeight - el.clientHeight < w.top) return;
    wanted.current = null;
    if (w.top > 0) el.scrollTop = w.top;
  });
  return ref;
}

/** Object URL for a blob, revoked when the component unmounts or the blob changes. */
export function useObjectUrl(make: (() => string) | null, deps: unknown[]): string | null {
  const [url, setUrl] = useState<string | null>(null);
  useEffect(() => {
    if (!make) return setUrl(null);
    let u: string | null = null;
    try {
      u = make();
    } catch {
      u = null;
    }
    setUrl(u);
    return () => {
      if (u) URL.revokeObjectURL(u);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);
  return url;
}
