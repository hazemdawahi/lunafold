// What both storms share: chance by the seed, the lists of faults, and how a fault falls on a computer, a server and a
// network. One seed gives the same lists however fast the computer is: each part draws from a stream of its own.
import { createHash } from "node:crypto";
import { groupsOf, signalGroups } from "../../chaos/lib/power-faults.ts";
import type { FaultProxy } from "../../chaos/lib/proxy.ts";
import { sleep } from "../../src/wait.ts";

export const ROUNDS = Number(process.env.LUNAFOLD_STORM_ROUNDS ?? 1);
export const ROUND_S = Number(process.env.LUNAFOLD_STORM_ROUND_S ?? 60);
/** Everything healed: leases run out, machines start, waiting messages run. Then the last files travel. */
export const REST_MS = 240_000;
export const EQUAL_MS = 120_000;
/** The seed of this run, or the fixed one of the storm that asks. */
export const seedOr = (fixed: number): number => Number(process.env.LUNAFOLD_STORM_SEED ?? fixed);
/** The command that runs this storm again. */
export const again = (seed: number, file: string): string => `cd e2e && LUNAFOLD_STORM_SEED=${seed} LUNAFOLD_STORM_ROUNDS=${ROUNDS} LUNAFOLD_STORM_ROUND_S=${ROUND_S} npm run test:chaos -- ${file}`;

// ---- Chance, by the seed ----

export type Stream = () => number;

/** Numbers from 0 to 1, the same ones for the same seed and name (mulberry32). */
export const streams = (seed: number) => (name: string): Stream => {
  let a = createHash("sha256").update(`${seed} ${name}`).digest().readUInt32LE();
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = Math.imul(a ^ (a >>> 15), a | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
};
export const between = (r: Stream, lo: number, hi: number): number => lo + r() * (hi - lo);
export const pick = <T>(r: Stream, xs: readonly T[]): T => xs[Math.floor(r() * xs.length)] as T;

// ---- The faults ----

/** One fault: when it falls and how long it holds, in seconds after the round began, and which session or half it is about. */
export interface Fault {
  at: number;
  lane: string;
  what: string;
  hold: number;
  session: number;
}

/** What can happen to one part, one thing at a time: the gaps between two, and how long each holds. */
export interface Lane {
  gap: [number, number];
  kinds: Record<string, [number, number]>;
}

/** A computer, a server, the hub, and the network of one side. */
export const COMPUTER: Lane = { gap: [6, 30], kinds: { kill: [0.2, 15], freeze: [1, 75], sleep: [2, 60] } };
export const SERVER: Lane = { gap: [6, 30], kinds: { kill: [0.2, 15], freeze: [1, 75] } };
export const HUB: Lane = { gap: [15, 45], kinds: { kill: [0, 12] } };
export const NETWORK: Lane = { gap: [5, 30], kinds: { reset: [0, 0], "half open": [0, 0], partition: [1, 70], slow: [1, 25], stall: [1, 25], lossy: [1, 25] } };

export function faultsOf(stream: (name: string) => Stream, lanes: Record<string, Lane>, round: number, sessions: number): Fault[] {
  return Object.entries(lanes).flatMap(([lane, { gap, kinds }]) => {
    const r = stream(`round ${round} ${lane}`);
    const list: Fault[] = [];
    for (let at = between(r, 2, gap[1]); at < ROUND_S; ) {
      const what = pick(r, Object.keys(kinds));
      const hold = between(r, ...(kinds[what] as [number, number]));
      list.push({ at, lane, what, hold, session: Math.floor(r() * sessions) });
      at += hold + between(r, ...gap);
    }
    return list;
  }).sort((a, b) => a.at - b.at);
}

export const planOf = (faults: Fault[]): string =>
  faults.map((f) => `${f.at.toFixed(0)}s ${f.lane} ${f.what}${f.lane === "move" ? ` (session ${f.session})` : f.hold > 0 ? ` for ${f.hold.toFixed(0)}s` : ""}`).join("; ");

export const holds = (f: Fault): Promise<void> => sleep(f.hold * 1000);

/** The whole trees of these processes stand still for as long as the fault holds. */
export async function frozen(f: Fault, ...pids: number[]): Promise<void> {
  const groups = pids.flatMap((pid) => groupsOf(pid));
  signalGroups([...groups].reverse(), "SIGSTOP"); // the agents first: none writes on while its daemon stops
  await holds(f);
  signalGroups(groups, "SIGCONT");
}

/** A fault of `NETWORK` on one side's line. `r` picks the connections that a lossy line loses. */
export async function network(f: Fault, p: FaultProxy, r: Stream): Promise<void> {
  if (f.what === "reset") p.reset();
  else if (f.what === "half open") p.halfOpen();
  else if (f.what === "lossy") {
    for (const end = Date.now() + f.hold * 1000; Date.now() < end; await sleep(between(r, 300, 3_000))) {
      const half = r() < 0.5 ? 0 : 1;
      p.reset((l) => l.id % 2 === half);
    }
  } else {
    if (f.what === "partition") p.partition();
    else if (f.what === "slow") p.slow(30_000);
    else p.stall();
    await holds(f);
    p.heal();
  }
}

/** Each fault of a lane at its time. One that is late falls when the one before it is over. */
export async function strikeAll(t0: number, faults: Fault[], strike: (f: Fault) => Promise<void>): Promise<void> {
  for (const f of faults) {
    await sleep(Math.max(0, t0 + f.at * 1000 - Date.now()));
    await strike(f);
  }
}

// ---- What a storm finds ----

/** What must not be (`broken`), and what is worth a line. */
export class Finds {
  readonly broken: string[] = [];
  readonly notes = new Map<string, string[]>();
  /** Calls that got no answer in this round, while the hub or a side was down. What must hold is asked at the end. */
  unanswered: string[] = [];
  round = 0;
  t0 = 0;
  /** How long this whole machine stood still, in ms: its own timers were late as well, so nothing here kept its time. */
  still = 0;
  private ticks: NodeJS.Timeout | undefined;

  begin(round: number): void {
    this.round = round;
    let last = Date.now();
    clearInterval(this.ticks);
    this.ticks = setInterval(() => {
      const late = Date.now() - last - 1_000;
      last = Date.now();
      if (late < 5_000) return;
      this.still += late;
      this.noted("the whole machine stood still", `${(late / 1000).toFixed(0)}s until ${this.at()}`);
    }, 1_000).unref();
    this.t0 = Date.now();
    this.unanswered = [];
  }

  /** A time, in seconds after the round began. */
  at(t = Date.now()): string {
    return `${((t - this.t0) / 1000).toFixed(0)}s`;
  }

  find(what: string): void {
    this.broken.push(`round ${this.round}: ${what}`);
  }

  noted(what: string, which: string): void {
    this.notes.set(what, [...(this.notes.get(what) ?? []), which]);
  }

  async attempt(what: string, f: () => Promise<unknown>): Promise<boolean> {
    try {
      await f();
      return true;
    } catch (e) {
      this.unanswered.push(`${this.at()} ${what}: ${String((e as Error).message).slice(0, 140)}`);
      return false;
    }
  }

  /** A part of the round that has to come to its end by itself. What still runs `ms` after the round began is named, and nobody waits for it. */
  async ends(what: string, work: Promise<unknown>, ms: number): Promise<void> {
    let timer: NodeJS.Timeout | undefined;
    const late = new Promise<void>((resolve) => {
      timer = setTimeout(() => resolve(this.find(`${what} has not come to its end ${this.at()} after the round began`)), this.t0 + ms - Date.now());
    });
    await Promise.race([work.catch((e: unknown) => this.find(`${what} came to an end: ${String((e as Error).stack).slice(0, 600)}`)), late]);
    clearTimeout(timer);
  }

  /** The notes, and what got no answer, as lines. */
  lines(): string[] {
    const out = [...this.notes].map(([what, list]) => `  ${what}: ${list.length}, such as ${list.slice(0, 5).join("; ")}`);
    if (this.unanswered.length > 0) out.push(`  no answer to ${this.unanswered.length}: ${this.unanswered.slice(0, 8).join("; ")}`);
    return out;
  }
}
