// After a signal the run stands still: what it asks of a program, the network or a file is not answered any more, so it
// goes no further and prints no error of its own. The work that ends it (`ExitWork`) still gets its answers.
import { AsyncLocalStorage } from "node:async_hooks";
import { DEFAULTS } from "../contract.ts";

const scope = new AsyncLocalStorage<true>();
let told = false;

/** Runs the work that ends a run. */
export const ending = <T>(work: () => Promise<T>): Promise<T> => scope.run(true, work);

/** Whoever asks is part of that work. */
export const isEnding = (): boolean => scope.getStore() !== undefined;

/** The signal came. */
export const standStill = (): void => {
  told = true;
};

export const never = <T>(): Promise<T> => new Promise<T>(() => undefined);

/** For one call: true as soon as nobody waits for its answer any more. */
export function overFor(): () => boolean {
  const ends = isEnding();
  return () => told && !ends;
}

/** `call`, answered only while somebody waits for it. */
export async function answered<T>(call: () => Promise<T>): Promise<T> {
  const over = overFor();
  if (over()) return never();
  const answer = await call();
  return over() ? never() : answer;
}

const free = new WeakMap<object, object>();

/** The files as the run gets them: after a signal it hears no more of them either, so it writes nothing under "Stopped.". */
export function heldFs<F extends object>(fs: F, call: typeof answered = answered): F {
  const held = new Proxy(fs, {
    get(target, name) {
      const member: unknown = Reflect.get(target, name);
      return typeof member === "function" ? (...args: unknown[]) => call(() => member.apply(target, args) as Promise<unknown>) : member;
    },
  });
  free.set(held, fs);
  return held;
}
/** The same files for work that a signal stops in another way, and that then takes its folders away (run/background.ts). */
export const freeFs = <F extends object>(fs: F): F => (free.get(fs) as F | undefined) ?? fs;

let programs = 0;
let theirs = Number.NEGATIVE_INFINITY;

/** Runs `work`, another program that has the terminal. */
export async function withTerminal<T>(work: () => Promise<T>): Promise<T> {
  programs++;
  try {
    return await work();
  } finally {
    // The Ctrl-C that ended it is told after its end when both came in one turn of Node's loop.
    await new Promise((r) => setImmediate(r));
    programs--;
  }
}

/**
 * Asked at each Ctrl-C: it was meant for a program that has the terminal, or is npm's copy of the one that ended it. npm
 * hands a signal on to the program that it started, so one Ctrl-C under `npx` comes twice, within a moment.
 */
export function meantForAnother(): boolean {
  const now = performance.now();
  if (programs > 0) theirs = now;
  return now - theirs < DEFAULTS.setupSameSignalMs;
}
