import type { Device, RestoreCount, SessionSummary } from "../../contract.ts";
import { DOT } from "../../lib/format.ts";
import { computerOf, type Machine } from "../../state/machines.ts";
import { withSessions } from "../../state/side.ts";

// A computer that joined gets everything back (contracts/state.md §13.8): how far it is, in one line. And the way out for
// one that is lost: which sessions go on from another computer once it is removed (contracts/modes.md §2).

const HOUR = 60;
/** Its own words stay together: the line breaks between them. */
const unbroken = (text: string) => text.replaceAll(" ", "\u00a0");

function counted(c: RestoreCount | undefined, one: string, more = ""): string[] {
  if (!c || c.all === 0) return [];
  return [`${Math.min(c.here, c.all).toLocaleString()} of ${c.all.toLocaleString()} ${c.all === 1 ? one : `${one}s`}${more}`];
}

function left(ms: number | undefined): string[] {
  if (ms === undefined) return [];
  const minutes = Math.max(1, Math.round(ms / 60_000));
  return [minutes < 1.5 * HOUR ? `about ${minutes} min` : `about ${Math.round(minutes / HOUR)} h`];
}

/** "4 of 6 projects · 12 of 18 sessions · about 9 min"; null where nothing comes back, and on an older hub. */
export function backWords(d: Pick<Device, "restore"> | null): string | null {
  const r = d?.restore;
  if (!r) return null;
  if (r.state === "everything") return r.cannot ? "Everything that can come is here" : "Everything is here";
  // Once all projects are there, those that got their tools and packages are counted in their place.
  const ready = r.projects && r.projects.here >= r.projects.all ? counted(r.ready, "project", " ready") : [];
  const counts = [...(ready.length > 0 ? ready : counted(r.projects, "project")), ...counted(r.sessions, withSessions() ? "session" : "conversation")];
  return counts.length === 0 ? "Getting everything back" : [...counts, ...left(r.leftMs)].map(unbroken).join(DOT);
}

/** Whether it still comes: more than a session that works there, this is what the owner looks for. */
export const comesBack = (d: Pick<Device, "restore"> | null): boolean => d?.restore != null && d.restore.state !== "everything";

/**
 * What becomes of the sessions of a computer that is removed. The hub gives them to the home computer, else to the one
 * that is there the longest. One that it never sent stays on it, so it is not counted.
 */
export function removedWords(m: Machine, machines: readonly Machine[], sessions: readonly SessionSummary[]): string {
  const n = sessions.filter((s) => !s.archived && s.where !== "cloud" && s.stateSync !== "metadata" && computerOf(s, machines)?.id === m.id).length;
  const [to] = machines
    .filter((x) => x.kind === "computer" && x.id !== m.id)
    .sort((a, b) => Number(b.device?.primary) - Number(a.device?.primary) || a.device!.createdAt - b.device!.createdAt);
  const rest = "What it had not sent stays on it.";
  if (n === 0) return rest;
  const [own, go] = n === 1 ? ["session", "goes"] : [`${n.toLocaleString()} sessions`, "go"];
  return `${m.name}'s ${own} ${go} on from ${to?.name ?? "the next computer that you add"}. ${rest}`;
}
