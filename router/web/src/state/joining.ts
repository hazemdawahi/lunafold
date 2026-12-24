import type { DeploymentStatus, JoinRequest } from "../contract.ts";
import { serverClock } from "../lib/clock.ts";
import { escapeRemote } from "../render/remoteText.tsx";
import { app, toast, whenSignedOut } from "./app.ts";
import { joins } from "./joins.ts";

// What becomes of the computers that ask to join: the page has it from the first one that asks (joins.ts). Nothing of a
// number is kept here: it stays in the field, and goes from there to the hub.

/** Whose field has digits in it here: when such a request goes, the page says why. */
const typed = new Set<string>();

const having = (set: ReadonlySet<string>, id: string, is: boolean): ReadonlySet<string> => new Set(is ? [...set, id] : [...set].filter((x) => x !== id));

export function noteTyped(id: string, is: boolean): void {
  if (is) typed.add(id);
  else typed.delete(id);
}

export const closeJoin = (id: string): void => joins.set((s) => ({ closed: having(s.closed, id, true) }));
/** A number goes to the hub from this page, or did not get there. */
export const noteMine = (id: string, is: boolean): void => joins.set((s) => ({ mine: having(s.mine, id, is), closed: having(s.closed, id, false) }));

/** Those whose time is not over, the oldest number first. */
export const liveJoins = (status: DeploymentStatus | null, now: number): JoinRequest[] =>
  (status?.joins ?? []).filter((j) => j.expiresAt > now).sort((a, b) => a.expiresAt - b.expiresAt);

/** How a request ended: the computer is in, no number is left, its time is over, or another page has answered. */
export interface Ending {
  how: "in" | "wrong_number" | "stopped" | "elsewhere";
  name: string;
  deviceId: string | null;
}

/** The hub may take a request off its list a moment before this page's clock says so. */
const CLOCK_MS = 5000;

/** What there is to say after the list has changed from `before` to `after`. `follows` are those that this page has to do with. */
export function endingsOf(before: readonly JoinRequest[], after: readonly JoinRequest[], { status, now, mine, follows }: { status: DeploymentStatus | null; now: number; mine: (id: string) => boolean; follows: (id: string) => boolean }): Ending[] {
  return before.flatMap((was): Ending[] => {
    const id = was.requestId;
    const is = after.find((j) => j.requestId === id);
    if (was.state === "joined" || was.state === "wrong_number") return [];
    // A computer can be in before this page hears of it: then its request is gone and it is in the list.
    const device = (status?.devices ?? []).find((d) => (is ? is.deviceId === d.deviceId : d.kind === "laptop" && d.createdAt >= was.createdAt && (d.name === was.name || d.name.startsWith(`${was.name} `))));
    if (is?.state === "joined" || (!is && device)) return [{ how: "in", name: device?.name ?? was.name, deviceId: device?.deviceId ?? is?.deviceId ?? null }];
    const end = (how: Ending["how"]): Ending[] => [{ how, name: was.name, deviceId: null }];
    if (!follows(id)) return [];
    if (!is) return end(was.expiresAt - now < CLOCK_MS ? "stopped" : "elsewhere");
    if (is.state === "wrong_number" && mine(id)) return end("wrong_number");
    return is.state !== "asks" && was.state === "asks" && !mine(id) ? end("elsewhere") : [];
  });
}

/** Follows the hub's list, and says how each request ended (joins.ts, watchJoins). */
export function follow(): () => void {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let seen: DeploymentStatus | null | undefined;
  const look = () => {
    clearTimeout(timer);
    const { status } = app.get();
    seen = status;
    const now = serverClock.now();
    const { list: before, mine, closed } = joins.get();
    const list = liveJoins(status, now);
    if (before.length === 0 && list.length === 0) return;
    const endings = status ? endingsOf(before, list, { status, now, mine: (id) => mine.has(id), follows: (id) => mine.has(id) || typed.has(id) }) : [];
    const there = new Set(list.map((j) => j.requestId));
    for (const id of typed) if (list.find((j) => j.requestId === id)?.state !== "asks") typed.delete(id);
    // A new number is a new question: any page may answer it.
    const asksAgain = new Set(list.filter((j) => j.state === "asks" && before.some((b) => b.requestId === j.requestId && b.state === "approved")).map((j) => j.requestId));
    joins.set({ list, mine: new Set([...mine].filter((id) => there.has(id) && !asksAgain.has(id))), closed: new Set([...closed].filter((id) => there.has(id))) });
    if (list.length > 0) timer = setTimeout(look, Math.min(...list.map((j) => j.expiresAt)) - now + 1);
    endings.forEach(sayEnding);
  };
  look();
  const off = app.subscribe((s) => s.status !== seen && look());
  return () => {
    clearTimeout(timer);
    off();
  };
}

/** The hub's answer counts here before its next status says it too; null for a request that the owner turned away. */
export function noteJoin(id: string, now: JoinRequest | null): void {
  app.set(({ status }) => ({ status: status && { ...status, joins: (status.joins ?? []).flatMap((j) => (j.requestId !== id ? [j] : now ? [now] : [])) } }));
}

whenSignedOut(() => typed.clear());

const SYSTEMS: Record<string, string> = { darwin: "A Mac", linux: "A Linux PC", windows: "A Windows PC" };
/** "A Mac": what the computer says that it is. */
export const systemWords = (j: JoinRequest): string => SYSTEMS[j.os] ?? "A computer";

/** The digits of what was typed or pasted, as many as there are boxes; a keyboard may have the Arabic ones. */
export const digitsOf = (text: string, max: number): string =>
  text
    .replace(/[٠-٩۰-۹]/g, (c) => String(c.charCodeAt(0) & 15))
    .replace(/[^0-9]/g, "")
    .slice(0, max);

/** So long the line stays that has the way to the new computer. */
const IN_MS = 12_000;

/** One line for how a request ended, with the way to a computer that is in. */
export function sayEnding({ how, name, deviceId }: Ending): void {
  const it = escapeRemote(name);
  switch (how) {
    case "in":
      // The sheet with its line is open and says it by itself (ui/machines/ConnectSheet.tsx).
      if (document.querySelector('[data-slot="connect-sheet"]')) return;
      return void toast(`${it} is in. Your folder is on its way.`, "success", IN_MS, deviceId ? { label: "Open", run: () => location.assign(`/#/machines/${deviceId}`) } : undefined);
    case "wrong_number":
      return void toast(`That was not the number on ${it}. Run the command there again.`, "error");
    case "stopped":
      return void toast(`${it} stopped waiting.`);
    case "elsewhere":
      return void toast(`${it} was answered on another page.`);
  }
}
