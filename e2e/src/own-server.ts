// What the tests of a server's Stop and Start wait for (test/power.test.ts, chaos/server-power.test.ts): its power as
// the phone sees it, the sessions there and the files.
import type { MachinePower } from "../../contracts/ts/src/index.ts";
import type { CanonicalEvent, SessionSummary } from "./phone.ts";
import { isAwake } from "./position.ts";
import { agentText, eventsOf, waitForSameFiles } from "./scenario.ts";
import { serverIsUp } from "./server-holds.ts";
import type { Stack } from "./stack.ts";
import { waitFor } from "./wait.ts";

/** A stop by the provider ends with a read of the state, every powerReadEveryMs. */
export const OFF_MS = 120_000;

export function ownServer(stack: () => Stack) {
  const parts = () => {
    const s = stack();
    return { s, phone: s.phone, server: s.server!, laptop: s.laptop!, machineId: s.machine.device.deviceId, root: s.runner!.spaceRoot(s.space.davName) };
  };
  const power = async (what: string, ok: (p: MachinePower) => boolean, timeoutMs = OFF_MS): Promise<MachinePower> =>
    waitFor(what, async (seen) => {
      const p = (await parts().phone.machine()).power;
      seen.value = p;
      return p !== undefined && ok(p) ? p : undefined;
    }, { timeoutMs });
  const session = async (id: string, what: string, ok: (x: SessionSummary) => boolean, timeoutMs = 90_000): Promise<SessionSummary> =>
    waitFor(what, async (seen) => {
      const x = await parts().phone.session(id);
      seen.value = { state: x.state, paused: x.pausedReason, last: x.lastHolderDeviceId, queue: x.queueLength };
      return ok(x) ? x : undefined;
    }, { timeoutMs });
  /** The reply to a prompt, once it began or once it ended. */
  const turn = async (id: string, promptId: string, type: "turn.started" | "turn.ended", timeoutMs = 90_000): Promise<CanonicalEvent> =>
    waitFor(`${type} of ${promptId}`, async () => {
      const events = await parts().phone.allEvents(id);
      const started = events.find((e) => e.type === "turn.started" && e.data.promptId === promptId);
      if (started === undefined || type === "turn.started") return started;
      return events.find((e) => e.type === "turn.ended" && e.data.turnId === started.data.turnId);
    }, { timeoutMs });
  /** The words of a session's replies; they can reach the hub a moment after the end of their reply. */
  const says = (id: string, ok: (all: string) => boolean): Promise<true> =>
    waitFor("the agent's words", async (seen) => {
      const all = agentText(await parts().phone.allEvents(id));
      seen.value = all.slice(-300);
      return ok(all) ? true : undefined;
    }, { timeoutMs: 30_000 });
  return {
    parts,
    says,
    power,
    session,
    turn,
    /** The server is connected, says what it is, and a computer has adopted it. */
    async ready(): Promise<MachinePower> {
      if (isAwake("power")) return power("the server can be stopped and started", (p) => p.state === "on" && p.can.stop && !p.asleep);
      await serverIsUp(stack()); // online at the hub: while it stops and starts no server it says nothing of its power
      return (await parts().phone.machine()).power!;
    },
    /** A new session that the owner starts on the server; its first reply has ended. */
    async sessionThere(prompt: string): Promise<string> {
      const { s, phone, machineId } = parts();
      const { requestId } = await phone.createSession(s.space.spaceId, prompt, "", undefined, machineId);
      const id = await waitFor("the session is there", async (seen) => {
        const r = await phone.sessionRequest(requestId);
        seen.value = r;
        if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
        return r.sessionId ?? undefined;
      }, { timeoutMs: 90_000 });
      await session(id, "its first reply ended on the server", (x) => x.state === "idle" && x.lastHolderDeviceId === machineId && x.queueLength === 0);
      await waitFor("its first reply is in the log", async () => (eventsOf(await phone.allEvents(id), "turn.ended").length > 0 ? true : undefined), { timeoutMs: 30_000 });
      return id;
    },
    async allFilesTheSame(): Promise<Map<string, string>> {
      const { s, phone, laptop, root } = parts();
      return waitForSameFiles({ laptop: laptop.spacePath, machine: root }, phone, s.spaceNs, 90_000);
    },
  };
}
