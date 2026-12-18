// What a failed chaos test may leave in place is undone before the next test of its file: a frozen daemon, runner or
// agent (SIGSTOP), a laptop asleep or without network (A3 test hooks), a laptop daemon killed and not started again,
// faulted proxy links, provider refusals. Left in place, one failure fails every later test of the file for a reason
// that is not its own: in CI run 50180244913 B6 failed with the runner frozen, and B7 and B8 then timed out waiting for
// the machine. A test that passed has undone its own faults, so nothing runs after it.
import { afterEach } from "vitest";
import { liveProcesses } from "../../src/proc.ts";
import type { Stack } from "../../src/stack.ts";
import { groupsOf, signalGroups } from "./power-faults.ts";
import type { FaultProxy } from "./proxy.ts";

export interface RecoverOptions {
  /** The proxies the file's tests fault (the network rig's). */
  proxies?: () => FaultProxy[];
  /** What the file's tests take for granted at their start, restored last (e.g. every side converged). */
  then?: (s: Stack) => Promise<void>;
}

/** Registers an afterEach that undoes the faults a failed test left (see above). `stack` throws until it started. */
export function recoverAfterFailure(stack: () => Stack, o: RecoverOptions = {}): void {
  afterEach(async (ctx) => {
    if (ctx.task.result?.state !== "fail") return;
    let s: Stack;
    try {
      s = stack();
    } catch {
      return; // the stack never started: nothing was faulted
    }
    await undoFaults(s, o);
  });
}

export async function undoFaults(s: Stack, o: RecoverOptions = {}): Promise<void> {
  // Every process of the run and its agents' groups continue first (SIGCONT does nothing to a running process): a
  // frozen device answers nothing that follows.
  for (const p of liveProcesses()) if (p.pid !== undefined) signalGroups(groupsOf(p.pid), "SIGCONT");
  for (const proxy of o.proxies?.() ?? []) proxy.heal();
  if (s.provider !== null) {
    s.provider.refuseStart = null;
    s.provider.crashNextStarts = 0;
  }
  const laptop = s.laptop;
  if (laptop !== null) {
    if (laptop.daemon === null || !laptop.daemon.running) {
      await laptop.start(); // the power comes back after a power loss
    } else {
      await laptop.control.network(true);
      if (!(await laptop.control.status()).awake) await laptop.control.power("did_wake");
      await laptop.waitConnected();
    }
  }
  await o.then?.(s);
}
