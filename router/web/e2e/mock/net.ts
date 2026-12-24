import type { State } from "./state.ts";

// The way to the mock hub: slow, or not there. Kept beside the state, so that a reset makes it fast again. The server
// asks here before it answers anything; the controls under /__mock/ always answer. No Node here.

export interface Delay {
  /** Without a method or a path it holds for every answer of the API and for the page's socket. */
  method?: string;
  /** A path, or the start of one with `*` at its end. Only a path makes a file of the page itself slow. */
  path?: string;
  ms: number;
}

const delays = new WeakMap<State, Delay[]>();
const offline = new WeakSet<State>();

/** Adds a delay; one of 0 ms without a method and a path takes them all away. */
export function setDelay(st: State, d: Delay): void {
  if (d.ms <= 0 && !d.method && !d.path) delays.delete(st);
  else delays.set(st, [...(delays.get(st) ?? []), d]);
}

const fits = (want: string, path: string) => (want.endsWith("*") ? path.startsWith(want.slice(0, -1)) : want === path);

/** How long this answer waits: the last delay that fits it. */
export function delayOf(st: State, method: string, path: string): number {
  const all = delays.get(st) ?? [];
  const hit = [...all].reverse().find((d) => (!d.method || d.method === method) && (d.path ? fits(d.path, path) : path.startsWith("/v1/")));
  return hit?.ms ?? 0;
}

export function setOffline(st: State, on: boolean): void {
  if (on) offline.add(st);
  else offline.delete(st);
}

export const isOffline = (st: State): boolean => offline.has(st);
