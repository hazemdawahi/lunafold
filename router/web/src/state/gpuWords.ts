import { withSessions } from "./side.ts";
import type { GpuReport } from "../contract.ts";
import type { Machine } from "./machines.ts";

// The words for a server's graphics card on its page (files-api.md §12, contracts/machine.md §7.11). A card that is ready
// has one line. In every other state a short line of ours stands over the server's own, which says why and what helps:
// that one is text from outside.

export interface GpuCard {
  title: string;
  /** What the owner can do meanwhile. */
  note?: string;
  /** The server's own words. */
  line?: string;
  /** Restart now is offered. */
  restart?: true;
  /** It is off: the command that sets it up is shown. */
  off?: true;
}

const INCOMPLETE = "next_kernel_incomplete";

/** "RTX 4090", "NVIDIA L4", "2 × NVIDIA L4". */
const cardOf = (g: GpuReport): string => `${g.count > 1 ? `${g.count} × ` : ""}${g.card.replace(/^NVIDIA GeForce\s+/i, "")}`;

/** Null where nothing is known of a card, or its server is not there: what it said last says nothing about now. */
export function gpuCard(m: Pick<Machine, "name" | "state" | "device" | "power">): GpuCard | null {
  const g = m.device?.gpu;
  if (!g || !(m.state === "online" || m.state === "starting" || m.state === "stopping")) return null;
  const { line } = g;
  switch (g.state) {
    case "ready":
      return { title: `${cardOf(g)}, ready`, ...(g.reason === "in_use" && { note: "Other programs use it now." }) };
    case "setting_up":
      if (g.reason === "waits_for_quiet") return { title: "The GPU waits for a quiet moment", line };
      return { title: "Setting up the GPU, about 5 minutes", note: withSessions() ? "Sessions can start meanwhile." : "The server works all the same.", line };
    case "restarting":
      return { title: `${m.name} restarts to use its GPU`, line };
    case "restart":
      if (m.power?.restarting) return { title: `${m.name} restarts to use its GPU` };
      return { title: `Restart ${m.name} to use its GPU`, line, ...(m.power?.can.restart && { restart: true }) };
    case "off":
      return { title: `${cardOf(g)}, not set up`, line, off: true };
    default:
      return { title: g.reason === INCOMPLETE ? `Do not restart ${m.name} yet` : `${cardOf(g)}, not ready`, line };
  }
}

/** What stands before a Stop of its server: the next start would boot a kernel that is not whole (contracts/power.md §12.3). */
export const stopWarning = (g: GpuReport | undefined): string | undefined => (g?.reason === INCOMPLETE ? g.line : undefined);
