import type { MachinePower, SessionSummary } from "../contract.ts";

// What the rest of the app asks about a server's `power` (power.md §14). It is loaded at start-up, so the words of the
// server's card stand in serverPower.ts, which comes with the card.

/** Whether a start turns the server on, which needs the owner's unlock; else it only takes a stop back (power.md §14). */
export const turnsOn = (p: MachinePower): boolean => p.state !== "stopping" && p.state !== "starting";

/** Off, or it did not start: the server does nothing until the owner starts it. */
export const isOff = (p: MachinePower): boolean => p.state === "off" || p.state === "not_started";

export const WAKE_ONE = (verb: "stop" | "start"): string => `Wake one of your computers to ${verb} it.`;

/** What helps a session whose server is off, where nothing can start that now; null where a tap can. */
export function startHelp(p: MachinePower): string | null {
  if (!isOff(p) || p.can.start) return null;
  if (p.noPlan) return p.provider === "home" ? "Start it by hand." : "Start it at your provider.";
  return p.asleep ? WAKE_ONE("start") : "Run lunafold start on a computer. It asks you once.";
}

/** Whether the box of a session starts its server and then sends; else the message goes as always (modes.md §8.1). */
export function startsAndSends(session: Pick<SessionSummary, "runnerDeviceId" | "state">, p: MachinePower | null | undefined): boolean {
  // A session that a machine holds runs there already. One whose server goes on or off waits for that, and one that moves
  // to it has his Start already.
  return !!p && session.runnerDeviceId === null && session.state !== "handoff" && p.can.start && turnsOn(p);
}
