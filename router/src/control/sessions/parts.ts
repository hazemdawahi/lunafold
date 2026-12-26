import type { SessionState, SessionSummary } from "../../../../contracts/ts/src/index.ts";
import type { StoredDevice } from "../devices.ts";
import { copies } from "./copies.ts";
import { jobs } from "./jobs.ts";
import { limits } from "./limits.ts";
import type { SessionRec } from "./model.ts";
import type { Lacks, Sessions } from "./sessions.ts";
import { silent } from "./silent.ts";
import { stays } from "./stays.ts";

/** May a device run the session now, may a person pick it, or does a page offer it by itself? */
export type Why = "run" | "pick" | "offer";

/**
 * What one file of this folder adds at the moments of a session (contracts/handoff.md §2.4). All of it runs inside the
 * router's one step: nothing awaits, and nothing throws, since a route takes nothing back of what it changed before. One
 * that changes the session at `tick` saves it (`touch`): at the other moments it is saved after them.
 */
export interface Part {
  /**
   * Why `d`, which could have the session, may not: with `pick` the tap is refused before anything changes. It changes
   * nothing, and asks neither `desired` nor `refuses`.
   */
  bars?(ss: Sessions, s: SessionRec, d: StoredDevice, at: number, why: Why): Lacks | null;
  /** Optional fields of the summary. Called at each look: it changes nothing. */
  adds?(ss: Sessions, s: SessionRec, at: number, state: SessionState): Partial<SessionSummary>;
  /** A person asked for the session to run. A reply can be cut for it already. */
  asked?(ss: Sessions, s: SessionRec, at: number): void;
  /** Optional fields of the `session.create` or `lease.granted` that goes to `d`. It changes nothing. */
  gives?(ss: Sessions, s: SessionRec, d: StoredDevice): Record<string, unknown>;
  /** `session` is the device's own words: a field that cannot be read is left out. */
  registers?(ss: Sessions, s: SessionRec, d: StoredDevice, session: Record<string, unknown>, at: number): void;
  /** `s.lease` is still there. */
  releases?(ss: Sessions, s: SessionRec, d: StoredDevice, msg: Record<string, unknown>, at: number): void;
  tick?(ss: Sessions, s: SessionRec, at: number): void;
  /** When this part has to look again; null: never by itself. `tick` at that time ends it, or the alarm rings on. */
  next?(ss: Sessions, s: SessionRec, at: number): number | null;
}

/** In this order they are called: the first one that bars a device names the reason. */
export const PARTS: readonly Part[] = [stays, limits, silent, copies, jobs];
