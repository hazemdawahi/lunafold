import { useCallback, useEffect, useRef, useState } from "react";
import { whenSignedOut } from "./app.ts";
import { Emitter } from "./store.ts";

// What this page has already loaded, kept in memory until the page goes: a list, a folder or a session you come back to
// shows at once as it was, and is asked for again behind it. Signing out empties all of it (forgetAll).

export interface Kept<T> {
  get(key: string): T | undefined;
  set(key: string, value: T): void;
  delete(key: string): void;
}

const all = new Set<Map<string, unknown>>();
const emptied = new Emitter<null>();

/** A shelf for the last `max` things by key: the one used longest ago goes first. */
export function kept<T>(max: number): Kept<T> {
  const map = new Map<string, T>();
  all.add(map);
  return {
    get(key) {
      const value = map.get(key);
      if (value !== undefined) {
        // Used again: it is the newest now.
        map.delete(key);
        map.set(key, value);
      }
      return value;
    },
    set(key, value) {
      map.delete(key);
      map.set(key, value);
      while (map.size > max) map.delete(map.keys().next().value!);
    },
    delete: (key) => void map.delete(key),
  };
}

/** Called when the web session ends: nothing of it stays in the page. */
export function forgetAll(): void {
  for (const map of all) map.clear();
  emptied.emit(null);
}
whenSignedOut(forgetAll);

export interface KeptState<T> {
  data: T | null;
  error: unknown;
  /** The hub has been asked and has not answered yet; `data` is what it said before, if anything. */
  refreshing: boolean;
  reload(): void;
  /** Puts an answer in place without asking again (a change that this page made). */
  setData(data: T): void;
}

/** The last answers of lists: folders, passkeys, browsers, app passwords. */
const lists = kept<unknown>(40);

/**
 * Loads a list and keeps its last answer by `key`: a second visit shows that at once and asks again. `load` is called
 * when the key changes and on reload(). Each answer shows when it comes, also while a later question is on its way: only
 * one that is older than what shows is dropped, and one for another key. `on`: false asks for nothing yet.
 */
export function useKept<T>(key: string, load: () => Promise<T>, on = true): KeptState<T> {
  const [state, setState] = useState<{ key: string; data: T | null; error: unknown; refreshing: boolean }>(() => ({ key, data: (lists.get(key) as T | undefined) ?? null, error: null, refreshing: on }));
  const [tick, setTick] = useState(0);
  const loadRef = useRef(load);
  loadRef.current = load;
  // Another key in the same place: its own last answer shows in this very render, never the old key's.
  const shown = state.key === key ? state : { key, data: (lists.get(key) as T | undefined) ?? null, error: null, refreshing: on };
  /** The questions about this key: how many there were, whose answer shows, and how many are on their way. */
  const asking = useRef<{ asked: number; shown: number; open: number } | null>(null);
  useEffect(() => {
    asking.current = { asked: 0, shown: 0, open: 0 };
    return () => void (asking.current = null);
  }, [key]);
  useEffect(() => {
    if (!on) return;
    const a = asking.current!;
    const mine = ++a.asked;
    a.open++;
    setState((s) => ({ key, data: s.key === key ? s.data : ((lists.get(key) as T | undefined) ?? null), error: null, refreshing: true }));
    loadRef.current().then(
      (data) => {
        a.open--;
        const older = mine < a.shown;
        if (!older) {
          a.shown = mine;
          lists.set(key, data);
        }
        // An older one says nothing new, but the wait may be over with it.
        if (asking.current === a) setState((s) => ({ ...(older ? s : { key, data, error: null }), refreshing: a.open > 0 }));
      },
      (error: unknown) => {
        a.open--;
        if (asking.current === a) setState((s) => ({ ...s, ...(mine === a.asked ? { error } : {}), refreshing: a.open > 0 }));
      },
    );
  }, [key, tick, on]);
  useEffect(() => emptied.on(() => setState((s) => ({ ...s, data: null }))), []);
  const reload = useCallback(() => setTick((t) => t + 1), []);
  const setData = useCallback(
    (data: T) => {
      lists.set(key, data);
      setState({ key, data, error: null, refreshing: false });
    },
    [key],
  );
  return { data: shown.data, error: shown.error, refreshing: shown.refreshing, reload, setData };
}
