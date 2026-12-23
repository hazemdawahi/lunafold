// After a signal the run stands still: what it asks of a program or of the network is not answered any more, so it goes
// no further and prints no error of its own. The work that ends it (`ExitWork`) still gets its answers.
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
