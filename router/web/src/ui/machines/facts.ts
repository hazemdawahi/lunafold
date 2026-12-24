import type { Device } from "../../contract.ts";
import { formatBytes } from "../../lib/format.ts";
import { count, gpuText, knownOf, type Reported } from "../../state/machineFacts.ts";
import type { Machine } from "../../state/machines.ts";

// All that is known of a machine, for its own page. What it reports is read in state/machineFacts.ts, and a new report
// gets its words here, and nowhere else.

const SYSTEMS: Record<string, string> = { darwin: "macOS", linux: "Linux", windows: "Windows" };
function systemText(d: Device | null): string | null {
  if (!d?.os) return null;
  const chip = d.arch === "arm64" ? (d.os === "darwin" ? "Apple chip" : "ARM") : d.arch === "amd64" ? (d.os === "darwin" ? "Intel" : "x86") : null;
  return [SYSTEMS[d.os] ?? d.os, chip].filter(Boolean).join(", ");
}

export interface Fact {
  label: string;
  /** Null while the hub's answer is on its way: its place is kept. */
  value: string | null;
  /** A long one, such as an address: it has the room of two. */
  wide?: boolean;
}

/**
 * All that is known of a machine, each with a small word over it. `coming`: the page still shows its copy of last time,
 * which does not have the system, so its place waits for it.
 */
export function factsOf(m: Pick<Machine, "kind" | "device" | "server">, coming = false): Fact[] {
  const { device: d, server: s } = m;
  const k = knownOf(d);
  const { free, size } = k.disk;
  const all: Array<[label: string, value: string | null, waits?: boolean]> = [
    ["System", systemText(d), d !== null],
    ["Processor", k.cpus === null ? null : `${k.cpus} ${k.cpus === 1 ? "CPU" : "CPUs"}`],
    ["Memory", k.memory],
    ["Graphics", k.gpus.length === 0 ? null : [gpuText(k.gpus), k.gpus[0]!.memory].filter(Boolean).join(", ")],
    ["Xcode", k.xcode ? "Installed" : null],
    ["Free disk", free === null ? null : size === null ? formatBytes(free) : `${formatBytes(free)} of ${formatBytes(size)}`],
    ["Claude Code", d?.claudeCodeVersion ?? s?.claudeCodeVersion ?? null],
    ["Lunafold", d?.appVersion ?? null],
  ];
  return all.flatMap(([label, value, waits]) => (value !== null || (coming && waits) ? [{ label, value }] : []));
}

/**
 * How far its files are, in words; null when nothing says it. A hub that passes a machine's own report on has the exact
 * number. Without one, only this is certain: a machine that is away gets nothing new until it is back.
 */
export function syncWords(m: Pick<Machine, "device" | "state">): string | null {
  const sync = (m.device as Reported | null)?.sync;
  const away = m.state === "asleep" || m.state === "offline" || m.state === "off";
  if (sync) {
    const waiting = (sync.namespaces ?? []).reduce((n, x) => n + (count(x.pendingUploads) ?? 0) + (count(x.pendingDownloads) ?? 0), 0);
    if (waiting > 0) return `${waiting.toLocaleString()} ${waiting === 1 ? "change" : "changes"} ${away ? (waiting === 1 ? "waits" : "wait") : "on the way"}`;
    if (sync.state === "paused") return "Sync is paused there";
    if (sync.state === "paused_root_missing") return "Its folder is gone";
    if (sync.state === "guard_pending") return "Waits for your answer on Home";
    if (sync.state === "error") return "Sync does not work there";
    if (!away) return "Has everything";
  }
  return away && m.device?.lastSeenAt ? "Gets what changed once it is back" : null;
}
