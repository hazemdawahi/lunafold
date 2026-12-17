// Process faults for the chaos-power scenarios (docs/chaos/chaos-power.md):
// - a laptop frozen with its lid closed: SIGSTOP, later SIGCONT;
// - a power loss: SIGKILL, then `lunafold daemon` again on the same HOME.
// The daemon starts the ACP agent in a process group of its own (Setpgid), so a fault that should hit "the laptop"
// signals the daemon's group and the group of every descendant: freezing the daemon alone would leave the agent
// writing files, which a closed lid never does. Processes are found by PID from `ps` (the daemon's PID and its
// descendants), never by name, so the stacks of other agents on this machine are never touched.
import { execFileSync } from "node:child_process";
import type { Laptop } from "../../src/instances.ts";
import type { ManagedProcess } from "../../src/proc.ts";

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
  for (const p of table) {
    const list = byParent.get(p.ppid) ?? [];
    list.push(p);
    byParent.set(p.ppid, list);
  }
  const self = table.find((p) => p.pid === root);
  if (self === undefined) return [];
  const out: Proc[] = [self];
  for (let i = 0; i < out.length; i++) {
    const cur = out[i];
    if (cur !== undefined) out.push(...(byParent.get(cur.pid) ?? []));
  }
  return out;
}

/** The process groups of `root`'s tree, each once, root's own group first. */
export function groupsOf(root: number): number[] {
  const groups: number[] = [];
  for (const p of processTree(root)) if (!groups.includes(p.pgid)) groups.push(p.pgid);
  return groups;
}

export function signalGroups(groups: number[], signal: NodeJS.Signals): void {
  for (const g of groups) {
    try {
      process.kill(-g, signal);
    } catch {
      // the group is gone already
    }
  }
}

/** A laptop process tree that was frozen, with what it looked like at the freeze. */
export interface Frozen {
  daemonPid: number;
  groups: number[];
  /** The ACP agent processes (every descendant outside the daemon's own group). */
  agents: Proc[];
  at: number;
}

function daemonOf(laptop: Laptop): ManagedProcess {
  const d = laptop.daemon;
  if (d === null || !d.running || d.pid === undefined) throw new Error("the laptop daemon is not running");
  return d;
}

/** The lid closes without a will-sleep: every process of the laptop stops at once. */
export function freezeLaptop(laptop: Laptop): Frozen {
  const d = daemonOf(laptop);
  const pid = d.pid as number;
  const tree = processTree(pid);
  const groups: number[] = [];
  for (const p of tree) if (!groups.includes(p.pgid)) groups.push(p.pgid);
  // The agent's group first: it must not write one more file while the daemon is being stopped.
  signalGroups([...groups].reverse(), "SIGSTOP");
  d.note(`chaos: SIGSTOP to process groups ${groups.join(", ")}`);
  return { daemonPid: pid, groups, agents: tree.filter((p) => p.pgid !== pid), at: Date.now() };
}

/** The lid opens: every frozen process continues at once (the daemon finds its leases and timers stale). */
export function thawLaptop(laptop: Laptop, f: Frozen): void {
  signalGroups(f.groups, "SIGCONT");
  laptop.daemon?.note(`chaos: SIGCONT to process groups ${f.groups.join(", ")} after ${Date.now() - f.at} ms`);
}

/** Power loss: SIGKILL to every process of the laptop; resolves once the daemon is gone. */
export async function killLaptop(laptop: Laptop): Promise<{ groups: number[]; agents: Proc[] }> {
  const d = daemonOf(laptop);
  const pid = d.pid as number;
  const tree = processTree(pid);
  const groups: number[] = [];
  for (const p of tree) if (!groups.includes(p.pgid)) groups.push(p.pgid);
  d.note(`chaos: SIGKILL to process groups ${groups.join(", ")}`);
  signalGroups(groups, "SIGKILL");
  await d.wait();
  await d.closeLog();
  return { groups, agents: tree.filter((p) => p.pgid !== pid) };
}

/** Processes of `groups` still alive (a frozen or killed laptop must leave none behind at the end). */
export function aliveIn(groups: number[]): Proc[] {
  return processTable().filter((p) => groups.includes(p.pgid));
}
