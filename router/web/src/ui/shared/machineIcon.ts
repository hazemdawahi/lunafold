import { Cpu, createLucideIcon, Laptop, Monitor, Server, type LucideIcon } from "lucide-react";
import { hasGpu } from "../../state/machineFacts.ts";
import type { Machine } from "../../state/machines.ts";

/** A small flat computer without a screen. Lucide has none. */
const MiniComputer = createLucideIcon("mini-computer", [
  ["rect", { width: "20", height: "9", x: "2", y: "8", rx: "2.4", key: "case" }],
  ["path", { d: "M18 12.5h.01M6 20h12", key: "light" }],
]);

/**
 * What a machine looks like, the same wherever it stands: on Home, on Machines, in every list, in a line of a session. A
 * server with a graphics card is a chip. The hub does not say what kind of computer one is, and its name often does.
 */
export function machineIcon({ kind, name, device = null }: Pick<Machine, "kind" | "name"> & Partial<Pick<Machine, "device">>): LucideIcon {
  if (kind === "server") return hasGpu({ device }) ? Cpu : Server;
  if (/book|laptop|think|xps|surface/i.test(name)) return Laptop;
  return /\bmini\b/i.test(name) ? MiniComputer : Monitor;
}
