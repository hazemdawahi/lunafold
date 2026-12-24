import { useState } from "react";
import type { MachinePowerState } from "../../contract.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import type { Machine } from "../../state/machines.ts";

const SAID: Record<MachinePowerState, string> = { on: "is on", stopping: "stops", off: "is off", starting: "starts", not_started: "did not start", not_stopped: "did not stop" };

/**
 * For a screen reader: each change of a server's power, once. What stands on the screen changes more often while a server
 * stops (a count of files), and nobody wants to hear all of that. It says nothing about how it was when the page opened.
 */
export function PowerChange({ m }: { m: Pick<Machine, "name" | "power"> }) {
  const state = m.power?.state ?? null;
  const [seen, setSeen] = useState({ state, changed: false });
  // The hub's first word on it is no change: the copy of last time does not have it.
  if (seen.state !== state) setSeen({ state, changed: seen.state !== null && state !== null });
  if (state === null) return null;
  return (
    <span role="status" data-slot="power-change" className="sr-only">
      {seen.changed ? `${escapeRemote(m.name)} ${SAID[state] ?? ""}` : ""}
    </span>
  );
}
