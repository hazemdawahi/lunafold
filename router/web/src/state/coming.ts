import type { Machine } from "./machines.ts";

/**
 * A computer that joined still gets its sessions (contracts/state.md §13.8), and the owner has sent a message in one that
 * is not there yet: it starts once it is. Null where nothing says so.
 */
export function comingWords(on: Pick<Machine, "name" | "state" | "device"> | null, sessionId: string): string | null {
  const r = on?.device?.restore;
  if (!on || !r || on.state !== "online" || r.state === "everything") return null;
  const here = (r.last?.sessionId === sessionId && r.last.here === true) || (r.sessions !== undefined && r.sessions.here >= r.sessions.all);
  return here ? null : `Still coming to ${on.name}. It goes on by itself.`;
}
