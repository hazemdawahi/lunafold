import { useEffect, useRef, useState } from "react";

export interface Store<T> {
  get(): T;
  set(patch: Partial<T> | ((s: T) => Partial<T>)): void;
  subscribe(fn: (s: T) => void): () => void;
}

export function createStore<T extends object>(initial: T): Store<T> {
  let state = initial;
  const subs = new Set<(s: T) => void>();
  return {
    get: () => state,
    set(patch) {
      const p = typeof patch === "function" ? patch(state) : patch;
      state = { ...state, ...p };
      for (const fn of [...subs]) fn(state);
    },
    subscribe(fn) {
      subs.add(fn);
      return () => subs.delete(fn);
    },
  };
}

/**
 * Re-renders when the selected value changes (Object.is). The selector is asked when the store changes and not when a
 * prop does: what belongs to an id is read from the selected map while rendering, `useStore(s, (x) => x.byId)[id]`.
 */
export function useStore<T, S>(store: Store<T>, selector: (s: T) => S): S {
  const [value, setValue] = useState(() => selector(store.get()));
  const selectorRef = useRef(selector);
  selectorRef.current = selector;
  useEffect(() => {
    const check = (s: T) => {
      const next = selectorRef.current(s);
      setValue((prev) => (Object.is(prev, next) ? prev : next));
    };
    check(store.get());
    return store.subscribe(check);
  }, [store]);
  return value;
}

/** Simple event bus for notifications that are not state (files.changed, toasts). */
export class Emitter<E> {
  private subs = new Set<(e: E) => void>();
  on(fn: (e: E) => void): () => void {
    this.subs.add(fn);
    return () => this.subs.delete(fn);
  }
  emit(e: E): void {
    for (const fn of [...this.subs]) fn(e);
  }
}
