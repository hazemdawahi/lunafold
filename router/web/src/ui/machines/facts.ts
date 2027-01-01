import type { Device } from "../../contract.ts";
import { formatBytes } from "../../lib/format.ts";
import { knownOf } from "../../state/machineFacts.ts";
import type { Machine } from "../../state/machines.ts";

// All that is known of a machine, for its own page. What it reports is read in state/machineFacts.ts, and a new report
// gets its words here, and nowhere else.

const SYSTEMS: Record<string, string> = { darwin: "macOS", linux: "Linux", windows: "Windows" };
function systemText(d: Device | null): string | null {
  if (!d?.os) return null;
  const chip = d.arch === "arm64" ? (d.os === "darwin" ? "Apple chip" : "ARM") : d.arch === "amd64" ? (d.os === "darwin" ? "Intel" : "x86") : null;
  return [SYSTEMS[d.os] ?? d.os, chip].filter(Boolean).join(", ");
}

/** Each different card with its number and its memory, in their order. Two of one name with another memory are different ones. */
function cardsOf(gpus: ReturnType<typeof knownOf>["gpus"]): string[] {
  const all = new Map<string, number>();
  for (const { model, memory } of gpus) {
    const card = memory ? `${model}, ${memory}` : model;
    all.set(card, (all.get(card) ?? 0) + 1);
  }
  return [...all].map(([card, n]) => (n > 1 ? `${n} × ${card}` : card));
}

export interface Fact {
  label: string;
  /** Null while the hub's answer is on its way: its place is kept. */
  value: string | null;
  /** A long one, such as an address or two graphics cards: it has the room of two. */
  wide?: boolean;
}

/**
 * All that is known of a machine, each with a small word over it. `coming`: the page still shows its copy of last time,
 * which does not have the system, so its place waits for it.
 */
export function factsOf(m: Pick<Machine, "kind" | "device" | "server">, coming = false, agents = true): Fact[] {
  const { device: d, server: s } = m;
  const k = knownOf(d);
  const { free, size } = k.disk;
  const cards = cardsOf(k.gpus);
  const all: Array<[label: string, value: string | null, waits?: boolean, wide?: boolean]> = [
    ["System", systemText(d), d !== null],
    ["Processor", k.cpus === null ? null : `${k.cpus} ${k.cpus === 1 ? "CPU" : "CPUs"}`],
    // A wide one stands before the memory: so no place stays empty, in rows of two and of four.
    ["Graphics", cards.length > 1 ? cards.join(" and ") : null, false, true],
    ["Memory", k.memory],
    ["Graphics", cards.length === 1 ? cards[0]! : null],
    ["Xcode", k.xcode ? "Installed" : null],
    ["Free disk", free === null ? null : size === null ? formatBytes(free) : `${formatBytes(free)} of ${formatBytes(size)}`],
    ["Claude Code", agents ? (d?.claudeCodeVersion ?? s?.claudeCodeVersion ?? null) : null],
    ["Lunafold", d?.appVersion ?? null],
  ];
  return all.flatMap(([label, value, waits, wide]) => (value !== null || (coming && waits) ? [{ label, value, wide }] : []));
}
