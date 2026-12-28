import { useMemo, useState } from "react";
import type { MachinePower, MachineStatus, SessionSummary } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { powerApi } from "../../api/power.ts";
import { statusApi } from "../../api/routes.ts";
import { isCancelled, withStepUp } from "../../auth/stepUp.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { withSessions } from "../../state/side.ts";
import { noRoomFor } from "../../state/hubRoom.ts";
import type { Machine } from "../../state/machines.ts";
import { turnsOn } from "../../state/powerState.ts";
import { stopWarning } from "../../state/gpuWords.ts";
import { afterTap, powerCard, restartSheet, type PowerButton, type PowerCard, type PowerSheet } from "../../state/serverPower.ts";
import { sessionTitle } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { confirm } from "../dialogs.tsx";
import { useUnlock } from "../shared/useUnlock.ts";
import { waitsForOwner } from "./now.ts";

// Starting and stopping a server (files-api.md §13, modes.md §8). Its row says Starting or Stopping at once; when the
// hub refuses, the server is as it was and one line says why. A server of the owner's own has a card for it (power.md
// §14, state/serverPower.ts): its Stop waits for the replies, and asks only where something would be lost. A server
// whose hub is older has only on and off: there the one question is about work that would be cut.

function show(patch: Partial<MachineStatus>): void {
  app.set((s) => (s.status ? { status: { ...s.status, machine: { ...s.status.machine, ...patch } } } : {}));
}

/**
 * Asks before work is cut: `who` is the session, or how many there are. A command that runs there is lost, however long it
 * has run; the session itself goes on once the server is back (modes.md §8).
 */
const askToCut = (name: string, who: string, one: boolean): Promise<boolean> =>
  confirm(
    `Stop ${name}?`,
    !withSessions() ? "Something still runs there. It ends now." : one ? `${who} still works there. What it runs there ends now. The session goes on when ${name} is on again.` : `${who} still work there. What they run there ends now. The sessions go on when ${name} is on again.`,
    "Stop now",
    true,
  );

const asWords = (n: number) => (n === 1 ? "A session" : `${n || "Some"} sessions`);

/** Stops it, and asks first where the hub knows of work that the page did not (`machine_busy`). Null when the owner said no. */
async function stopUnlessBusy(name: string): Promise<MachineStatus | null> {
  try {
    return await statusApi.stopMachine(false);
  } catch (e) {
    if (!isApiError(e, "machine_busy")) throw e;
    const n = Array.isArray(e.details.sessions) ? e.details.sessions.length : 0;
    return (await askToCut(name, asWords(n), n === 1)) ? statusApi.stopMachine(true) : null;
  }
}

async function change(as: MachineStatus["state"], run: () => Promise<MachineStatus | null>, failed: string): Promise<void> {
  const before = app.get().status?.machine;
  if (!before) return;
  show({ state: as });
  // What the hub has said in the meantime stays.
  const putBack = () => {
    if (app.get().status?.machine.state === as) show({ state: before.state });
  };
  try {
    const m = await run();
    if (m) show(m);
    else putBack();
  } catch (e) {
    putBack();
    toast(`${failed} ${describeError(e)}`, "error");
  }
}

export const startServer = (): Promise<void> => change("starting", () => withStepUp(() => statusApi.startMachine(), { reason: "Start your server", precheck: false }), "Not started.");

/** `work` is what the page sees working there now: it asks about that first. */
export async function stopServer(m: Machine, work: readonly SessionSummary[]): Promise<void> {
  const name = escapeRemote(m.name);
  if (work.length > 0) {
    const who = work.length === 1 ? `“${escapeRemote(sessionTitle(work[0]!))}”` : asWords(work.length);
    if (!(await askToCut(name, who, work.length === 1))) return;
  }
  await change("stopping", () => (work.length > 0 ? statusApi.stopMachine(true) : stopUnlessBusy(name)), "Not stopped.");
}

// A server of the owner's own

/** Shows what a tap does until the hub has answered, and puts it back when that says no. */
async function tapped(tap: PowerButton, ask: () => Promise<MachineStatus>): Promise<void> {
  // As it is now: an unlock takes its time.
  const p = app.get().status?.machine.power;
  const guess = p && afterTap(p, tap, Date.now());
  // What the hub has said in the meantime is newer than its answer.
  const still = () => app.get().status?.machine.power === guess;
  show({ power: guess });
  try {
    const m = await ask();
    if (still()) show(m);
  } catch (e) {
    if (still()) show({ power: p });
    throw e;
  }
}

/** Asks for the unlock where the server turns on, then sends the owner's tap. Throws what the hub refused. */
export function sendPower(m: Machine, tap: PowerButton, confirm?: () => Promise<void>): Promise<void> {
  const reason = tap.action === "start_key" ? `Let ${escapeRemote(m.name)} start with your computers off` : `Start ${escapeRemote(m.name)}`;
  const unlock = (ask: () => Promise<MachineStatus>) => withStepUp(() => tapped(tap, ask), { reason, confirm, precheck: tap.action === "start_key" || (m.power !== null && turnsOn(m.power)) });
  switch (tap.action) {
    case "start":
      return unlock(() => powerApi.start(m.id));
    case "start_key":
      return unlock(() => powerApi.offerKey(m.id));
    case "drop_key":
      // The hub tells the page once the key is gone.
      return withStepUp(() => powerApi.dropKey(m.id), { reason: `Let only your computers start ${escapeRemote(m.name)}`, confirm });
    case "stop":
      return tapped(tap, () => powerApi.stop(m.id, tap.body));
    case "restart":
      return tapped(tap, () => powerApi.restart(m.id, tap.body));
  }
}

const FAILED: Record<PowerButton["action"], string> = { start: "Not started.", stop: "Not stopped.", restart: "Not restarted.", start_key: "Not allowed.", drop_key: "Still allowed." };

/** What the hub knows and the page does not yet, from its refusal: programs that would end, disks that would be erased. */
function told(e: unknown): Partial<MachinePower> | null {
  if (isApiError(e, "machine_busy") && Array.isArray(e.details.programs)) return { programs: e.details.programs as unknown as MachinePower["programs"] };
  if (isApiError(e, "would_erase")) return { erases: e.details.erases === "yes" ? "yes" : "unknown" };
  return null;
}

export interface PowerControl {
  card: PowerCard;
  /** A tap is on its way to the hub. */
  busy: boolean;
  /** The one question before a stop or a restart, while it is open. */
  sheet: PowerSheet | null;
  press: (tap: PowerButton) => void;
  close: () => void;
}

/** The card of a server's Stop and Start, and what its buttons do; null for any other machine. */
export function usePower(m: Machine, now: number): PowerControl | null {
  const sessions = useStore(app, (s) => s.sessions);
  const [busy, setBusy] = useState(false);
  const [asked, setAsked] = useState<PowerSheet | null>(null);
  const [more, setMore] = useState<Partial<MachinePower> | null>(null);
  const titles = useMemo(() => Object.values(sessions).map((s) => ({ id: s.sessionId, title: sessionTitle(s), asks: waitsForOwner(s) })), [sessions]);
  const p = m.power;
  const noRoom = useStore(app, (s) => !!p?.left && noRoomFor(p.left, s.status));
  const warn = stopWarning(m.device?.gpu);
  const card = p && powerCard({ name: m.name, online: m.state !== "offline", noRoom, warn, power: { ...p, ...more } }, titles, now);
  const { confirm } = useUnlock(`Start ${escapeRemote(m.name)}`, p !== null && turnsOn(p) && (p.can.start || p.keyOffer === true));
  // It says what a stop ends now, and stays when there is less of it. It goes when the server stops already, or is off.
  const stops = card !== null && [card.button, card.second].some((b) => b?.action === "stop" && !b.body);
  const restarts = asked?.yes.action === "restart";
  const holds = restarts ? p?.can.restart === true : stops;
  const ends = restarts ? restartSheet(m.name, { ...p!, ...more }) : card?.sheet;
  const sheet = asked && holds ? (ends ?? asked) : null;
  if (asked && !holds) setAsked(null);
  if (!card) return null;
  const send = async (tap: PowerButton) => {
    setAsked(null);
    setBusy(true);
    try {
      await sendPower(m, tap, confirm);
      setMore(null);
    } catch (e) {
      const news = tap.action === "stop" || tap.action === "restart" ? told(e) : null;
      const all = { ...more, ...news };
      const question = !news ? undefined : tap.action === "restart" ? restartSheet(m.name, all) : powerCard({ name: m.name, warn, power: { ...p!, ...all } }, titles, now)?.sheet;
      if (question) {
        setMore(all);
        setAsked(question);
      } else if (!isCancelled(e)) toast(`${FAILED[tap.action]} ${describeError(e)}`, "error");
    } finally {
      setBusy(false);
    }
  };
  return {
    card,
    busy,
    sheet,
    press: (tap) => {
      const question = tap.body ? undefined : tap.action === "stop" ? card.sheet : tap.action === "restart" ? restartSheet(m.name, p!) : undefined;
      if (question) setAsked(question);
      else void send(tap);
    },
    close: () => {
      setAsked(null);
      setMore(null);
    },
  };
}
