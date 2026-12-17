// Process faults for the chaos-sessions scenarios (docs/chaos/chaos-sessions.md): a device frozen as a whole (laptop lid
// closed, machine VM paused) and thawed later with stale leases and timers, and a second runner process for the
// machine device. The daemon and the runner start each ACP agent in a process group of its own (Setpgid), so a freeze
// signals the group of the device process and the group of every descendant. Processes are found by PID from `ps`
// (the harness's own process and its descendants), never by name: other agents' stacks run on this machine.
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import type { Runner } from "../../src/instances.ts";
import { ManagedProcess } from "../../src/proc.ts";
import { waitFor } from "../../src/wait.ts";

export interface Proc {
  pid: number;
  ppid: number;
  pgid: number;
  command: string;
}

export function processTable(): Proc[] {
  const out = execFileSync("/bin/ps", ["-A", "-o", "pid=,ppid=,pgid=,command="], { encoding: "utf8", maxBuffer: 32 * 1024 * 1024 });
  const procs: Proc[] = [];
  for (const line of out.split("\n")) {
    const m = /^\s*(\d+)\s+(\d+)\s+(\d+)\s+(.*)$/.exec(line);
    if (m === null) continue;
    procs.push({ pid: Number(m[1]), ppid: Number(m[2]), pgid: Number(m[3]), command: m[4] ?? "" });
  }
  return procs;
}

/** `root` and every descendant (by parent PID), root first. */
export function processTree(root: number, table: Proc[] = processTable()): Proc[] {
  const byParent = new Map<number, Proc[]>();
  for (const p of table) byParent.set(p.ppid, [...(byParent.get(p.ppid) ?? []), p]);
  const self = table.find((p) => p.pid === root);
  if (self === undefined) return [];
  const out: Proc[] = [self];
  for (let i = 0; i < out.length; i++) out.push(...(byParent.get((out[i] as Proc).pid) ?? []));
  return out;
}

/** The device's ACP agents: its descendants outside its own process group (agents run in their own groups). */
export function agentsOf(proc: ManagedProcess | null): Proc[] {
  if (proc === null || !proc.running || proc.pid === undefined) return [];
  const pid = proc.pid;
  return processTree(pid).filter((p) => p.pgid !== pid);
}

/** Whether a process with this PID still exists (a stopped agent is reaped by its device). */
export function alive(pid: number): boolean {
  return processTable().some((p) => p.pid === pid);
}

function signalGroups(groups: number[], signal: NodeJS.Signals): void {
  for (const g of groups) {
    try {
      process.kill(-g, signal);
    } catch {
      // the group is gone already
    }
  }
}

/** A device frozen as a whole, with what it looked like at the freeze. */
export interface Frozen {
  proc: ManagedProcess;
  groups: number[];
  /** Descendants outside the device process's own group (the ACP agents). */
  agents: Proc[];
  at: number;
  thawedAt: number | null;
}

/** Every process of the device stops at once: the agents' groups first, so no agent writes once the device is stopped. */
export function freeze(proc: ManagedProcess | null): Frozen {
  if (proc === null || !proc.running || proc.pid === undefined) throw new Error("the process to freeze is not running");
  const pid = proc.pid;
  const tree = processTree(pid);
  const groups: number[] = [];
  for (const p of tree) if (!groups.includes(p.pgid)) groups.push(p.pgid);
  signalGroups([...groups].reverse(), "SIGSTOP");
  proc.note(`chaos-sessions: SIGSTOP to process groups ${groups.join(", ")}`);
  return { proc, groups, agents: tree.filter((p) => p.pgid !== pid), at: Date.now(), thawedAt: null };
}

/** Every frozen process continues at once (the device finds its leases and timers stale). */
export function thaw(f: Frozen): void {
  if (f.thawedAt !== null) return;
  signalGroups(f.groups, "SIGCONT");
  f.thawedAt = Date.now();
  f.proc.note(`chaos-sessions: SIGCONT to process groups ${f.groups.join(", ")} after ${f.thawedAt - f.at} ms`);
}

/**
 * The agents continue first and the device only once `edited()` holds: after a wake the agent ran a moment longer
 * than its device, so the device finds edits made after its lease ended already on its disk (state.md §8.2). Without
 * this the device and the agent race at SIGCONT and the agent may be cancelled before its late writes, and a scenario
 * would pass without the device ever handling them. Throws if the agents never made the edits; the device is thawed
 * in any case.
 */
export async function thawAgentsFirst(f: Frozen, what: string, edited: () => boolean, timeoutMs = 15_000): Promise<void> {
  if (f.thawedAt !== null) throw new Error("already thawed");
  const own = f.proc.pid;
  const agentGroups = f.groups.filter((g) => g !== own);
  signalGroups(agentGroups, "SIGCONT");
  f.proc.note(`chaos-sessions: SIGCONT to the agents' process groups ${agentGroups.join(", ")} first`);
  try {
    await waitFor(what, () => (edited() ? true : undefined), { timeoutMs, intervalMs: 20 });
  } finally {
    thaw(f);
  }
}

/**
 * A second runner process for the machine device: a clone of the machine's volume identity (its own LUNAFOLD_DATA
 * holding a copy of the first runner's rotated `state/device-token`), started with the first runner's environment.
 * The caller stops it.
 */
export function startCloneRunner(runner: Runner, dir: string, logFile: string): ManagedProcess {
  const data = join(dir, "d");
  const home = join(dir, "h");
  const tmp = join(dir, "t");
  for (const d of [join(data, "state"), home, tmp]) mkdirSync(d, { recursive: true, mode: 0o700 });
  copyFileSync(join(runner.data, "state", "device-token"), join(data, "state", "device-token"));
  const spec = runner.spec(99);
  const env = { ...spec.env, HOME: home, TMPDIR: tmp, CLAUDE_CODE_TMPDIR: tmp, LUNAFOLD_DATA: data };
  return new ManagedProcess("runner-clone", { ...spec, env, cwd: home, logFile });
}
