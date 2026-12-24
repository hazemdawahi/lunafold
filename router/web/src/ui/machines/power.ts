import type { MachineStatus, SessionSummary } from "../../contract.ts";
import { describeError, isApiError } from "../../api/errors.ts";
import { statusApi } from "../../api/routes.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import type { Machine } from "../../state/machines.ts";
import { sessionTitle } from "../../state/sessions.ts";
import { confirm } from "../dialogs.tsx";

// Starting and stopping a server (files-api.md §13, modes.md §8). Its row says Starting or Stopping at once; when the
// hub refuses, the server is as it was and one line says why. The only question is about work that would be cut.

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
    one ? `${who} still works there. What it runs there ends now. The session goes on when ${name} is on again.` : `${who} still work there. What they run there ends now. The sessions go on when ${name} is on again.`,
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

export const startServer = (): Promise<void> => change("starting", () => statusApi.startMachine(), "Not started.");

/** `work` is what the page sees working there now: it asks about that first. */
export async function stopServer(m: Machine, work: readonly SessionSummary[]): Promise<void> {
  const name = escapeRemote(m.name);
  if (work.length > 0) {
    const who = work.length === 1 ? `“${escapeRemote(sessionTitle(work[0]!))}”` : asWords(work.length);
    if (!(await askToCut(name, who, work.length === 1))) return;
  }
  await change("stopping", () => (work.length > 0 ? statusApi.stopMachine(true) : stopUnlessBusy(name)), "Not stopped.");
}
