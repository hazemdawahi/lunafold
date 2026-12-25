import type { ErrorBody, SessionSummary } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { withStepUp } from "../auth/stepUp.ts";
import { sessionsApi } from "../api/routes.ts";
import { app, toast, whenSignedOut } from "./app.ts";
import { machineOf, machinesOf, restOn, type Machine } from "./machines.ts";
import { optimistic, patchSession } from "./optimistic.ts";
import { isOff } from "./powerState.ts";
import { applySessionsChanged, movesAtTurnEnd, pauseNeedsOwner } from "./sessions.ts";
import { awayWords, pausedWords, restWords } from "./words.ts";
import { escapeRemote } from "../render/remoteText.tsx";

// Moving a session to a machine the owner picks (modes.md §4.1, D-450): what the machine list offers, and the one place
// that knows the hub's route for it. A session has one place, and nothing but his pick moves it: a machine that goes
// away keeps its sessions, and they wait for it there.

export type MoveWhen = "after_reply" | "now";

export interface MoveOffer {
  to: Machine;
  /** The session is here. */
  current: boolean;
  /** When it can move there; empty when it cannot. */
  when: MoveWhen[];
  /** Why it cannot; for the machine it is on, until when it is there. */
  why: string | null;
}

/** A reply runs. While one goes on in a session that moves after it, the hub calls the session's state a move already (stream.md §7.1). */
const busy = (s: SessionSummary) => s.state === "running" || s.state === "awaiting_permission" || movesAtTurnEnd(s);

/**
 * Whether a machine can take a session the owner gives it: it is there, or it is the server, which starts for it. One
 * that has never connected has no name the hub knows it by, and a second server runs no session (D-403).
 */
export function canTake(m: Pick<Machine, "kind" | "state" | "can" | "device" | "server"> & Partial<Pick<Machine, "power">>): boolean {
  if (m.device === null || (m.kind === "server" && m.server === null)) return false;
  // Of a server of the owner's own the pick is his Start; one on its way takes the session where that way ends with it on
  // (modes.md §8.1).
  if (m.state === "starting") return m.power?.next !== "stop";
  if (m.state === "stopping") return m.power?.next === "start";
  return m.state === "online" || (m.state === "off" && m.can.start) || startsFor(m);
}

/** Whether a pick of this machine starts a server of the owner's own, which costs money and needs his unlock (modes.md §8.1). */
export const startsFor = (m: Pick<Machine, "can"> & Partial<Pick<Machine, "power">>): boolean => !!m.power && isOff(m.power) && m.can.start;

function whyNot(m: Machine): string {
  if (m.power?.state === "starting") return "It goes off again.";
  if (m.state !== "online" && m.state !== "starting") return `It ${awayWords(m.state)}.`;
  return m.device ? "It runs no sessions." : "It has not connected yet.";
}

/** Every machine for one session: the one it is on, the ones it can move to, and why it cannot move to the others. */
export function offersFor(s: SessionSummary, machines: readonly Machine[]): MoveOffer[] {
  const here = machineOf(s, machines);
  const waits = movesAtTurnEnd(s);
  const next = waits ? movingTo(s, machines) : null;
  return machines.map((to) => {
    // A move that still waits is taken back with a tap on the machine it is on.
    if (to.id === here?.id) return { to, current: true, when: waits ? ["now"] : [], why: waits ? "Here until this reply ends." : null };
    // It goes there once the reply has ended, or at once when the owner says so.
    if (to.id === next?.id || to.id === s.continueOn) return { to, current: false, when: ["now"], why: null };
    if (canTake(to)) return { to, current: false, when: busy(s) ? ["after_reply", "now"] : ["now"], why: null };
    return { to, current: false, when: [], why: whyNot(to) };
  });
}

/**
 * Where the owner sent a session from this page, by its id: for a move that waits for nothing the hub names no target
 * before it has given the session to it. Each time it does that the session has a new epoch (modes.md §5.2), and this is
 * over.
 */
const picked = new Map<string, { to: string; epoch: number }>();
whenSignedOut(() => picked.clear());

const byId = (machines: readonly Machine[], id: string | null | undefined): Machine | null => (id ? (machines.find((m) => m.id === id) ?? null) : null);

function pickOf(s: SessionSummary, machines: readonly Machine[]): Machine | null {
  const pick = picked.get(s.sessionId);
  return pick?.epoch === s.epoch ? byId(machines, pick.to) : null;
}

/**
 * Who gets a session that its machine is asked to let go of: the one the owner picked here, else the only other one that
 * could have been picked. With more of them only the page of the pick knows it.
 */
function givenTo(s: SessionSummary, machines: readonly Machine[]): Machine | null {
  const others = machines.filter((m) => m.id !== s.lease?.holderDeviceId && m.state !== "not_set_up" && (m.kind === "computer" || m.server !== null));
  return pickOf(s, machines) ?? (others.length === 1 ? others[0]! : null);
}

/** Whether it leaves its machine right now: that one is asked to let go of it, or the hub has not answered to the tap yet. */
const leaves = (s: SessionSummary, machines: readonly Machine[]) => s.state === "handoff" && !movesAtTurnEnd(s) && (s.lease?.status === "revoking" || pickOf(s, machines) !== null);

/** The server that the owner picked while it was off: it starts once another machine has sent the rest of the session (modes.md §8.1). */
function startsLater(s: SessionSummary, machines: readonly Machine[]): Machine | null {
  const at = s.state === "handoff" && s.lease === null ? machineOf(s, machines) : null;
  return at?.power && isOff(at.power) ? at : null;
}

/** The machine a session is on its way to; null when it stays, or when nobody can say which one. */
export function movingTo(s: SessionSummary, machines: readonly Machine[]): Machine | null {
  if (movesAtTurnEnd(s)) return byId(machines, s.moveAtTurnEnd);
  return leaves(s, machines) ? givenTo(s, machines) : startsLater(s, machines);
}

/**
 * The machine that starts its agent for a session: for a new one, and again for each prompt after a pause, since a machine
 * gives a session back while there is nothing to do (`leaseIdleReleaseMs`). The hub's state is the one of a move, and
 * nothing moves. Null when the session goes on, or goes somewhere else.
 */
export function startingOn(s: SessionSummary, machines: readonly Machine[]): Machine | null {
  if (s.state !== "handoff" || movesAtTurnEnd(s) || leaves(s, machines) || startsLater(s, machines)) return null;
  return byId(machines, s.lease?.holderDeviceId) ?? machineOf(s, machines);
}

/** The machine the owner chose for a session: the one it is on, or the one it is on its way to. */
export function chosenMachine(s: SessionSummary, machines: readonly Machine[]): Machine | null {
  return movingTo(s, machines) ?? machineOf(s, machines);
}

/** The server that is off and starts with the next message of a session that rests on it; null for any other session, and for a server that only the owner starts (state/powerState.ts). */
export function startsWith(s: SessionSummary, machines: readonly Machine[]): Machine | null {
  if (s.state !== "idle" || s.attached !== null) return null;
  const at = machineOf(s, machines);
  return at?.kind === "server" && !at.power && at.state === "off" && at.can.start ? at : null;
}

/** The machine that would take a waiting session now ("Continue on build-box"); null when the hub names none. */
export function continueOn(s: SessionSummary, machines: readonly Machine[]): Machine | null {
  return byId(machines, s.continueOn);
}

/** The machine that alone has the newest part of a conversation, by the hub's `state_unavailable`. Remote text. */
export const holderOf = (details: ErrorBody["details"]): string => app.get().status?.devices.find((d) => d.deviceId === details?.deviceId)?.name ?? "your other computer";

/** The hub took no pick, and nothing has changed: why, where the owner can do something about it. */
function refused(e: unknown, s: SessionSummary, to: Machine): unknown {
  if (isApiError(e, "insufficient_storage")) return new Error("Your hub is full, and a session moves through it. Your hub's page under Machines shows what helps.");
  if (!isApiError(e, "laptop_not_present", "machine_unavailable", "state_unavailable")) return e;
  const reason = typeof e.details.reason === "string" ? e.details.reason : null;
  if (e.code === "state_unavailable" || reason === "state_unavailable") {
    const { deviceId } = e.details;
    const machines = machinesOf(app.get().status);
    // For a computer the hub names the machine that has the rest, for a server only that server (files-api.md §3.2).
    return new Error(restWords(machines.find((m) => m.id === deviceId && m.id !== to.id) ?? restOn(s, machines)));
  }
  return new Error(pauseNeedsOwner(reason) ? pausedWords(reason, to, s.agent).line : `${to.name} cannot take the session now.`);
}

/**
 * Moves a session at once on the page, and puts it back when the hub refuses. It never cuts a reply unless the owner chose
 * `now`. `confirm` is his unlock right after the tap, for a server that this starts.
 */
export function moveTo(s: SessionSummary, to: Machine, when: MoveWhen, confirm?: () => Promise<void>): Promise<boolean> {
  const { sessionId } = s;
  // It is there: the move that waited for the reply's end is taken back, and nothing is cut.
  const stays = movesAtTurnEnd(s) && to.id === s.runnerDeviceId;
  const waits = !stays && when === "after_reply";
  if (stays) picked.delete(sessionId);
  else picked.set(sessionId, { to: to.id, epoch: s.epoch });
  return optimistic(
    () => {
      if (waits) return patchSession(sessionId, { moveAtTurnEnd: to.id, switchAtTurnEnd: undefined });
      return patchSession(sessionId, { state: !stays ? "handoff" : s.pendingInputs > 0 ? "awaiting_permission" : "running", moveAtTurnEnd: undefined, switchAtTurnEnd: undefined });
    },
    async () => {
      try {
        const run = () => sessionsApi.runOn(sessionId, to.id, !stays && when === "now" && busy(s) ? "now" : "turn_end");
        const res = await withStepUp(run, { reason: `Start ${escapeRemote(to.name)}`, confirm, precheck: startsFor(to) });
        if ("session" in res) {
          // One that rests is there with the answer: its next prompt starts it, and nothing is on its way.
          if (res.session.state !== "handoff") picked.delete(sessionId);
          return app.set((st) => ({ sessions: applySessionsChanged(st.sessions, [res.session], []) }));
        }
        picked.delete(sessionId);
        toast(`This session is on ${to.name} already.`);
      } catch (e) {
        picked.delete(sessionId);
        throw refused(e, s, to);
      }
    },
    "Not moved.",
  );
}
