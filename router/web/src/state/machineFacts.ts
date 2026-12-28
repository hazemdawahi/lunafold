import type { Device } from "../contract.ts";
import type { Machine } from "./machines.ts";

// What a machine says about itself: one short fact beside its name in a list ("32 CPUs"). All that is known of it stands
// on its own page (ui/machines/facts.ts). The hub passes on its system, its hardware and its free disk (files-api.md §12).
// How far its files are is in syncWords.ts. A machine that has said nothing, or an older hub, leaves the state alone. What a hub says of a server's size and price is not shown: a machine is what it reports.
// All of it is text from outside: draw it as remote text.

const GIB = 1024 ** 3;
/** From here on it is the CPUs that a machine is good for, not its memory. */
const MANY_CPUS = 16;

/** A number that says something; null for all else that came from outside. */
export const count = (v: unknown): number | null => (typeof v === "number" && Number.isFinite(v) && v > 0 ? v : null);

/** A system keeps a part of the memory to itself, so 62.7 of 64 GB are there: the size it was sold with is the name for it. */
const SIZES = [1, 2, 4, 8, 16, 24, 32, 48, 64, 96, 128, 192, 256, 384, 512, 768, 1024];
function memoryText(bytes: unknown): string | null {
  const gb = (count(bytes) ?? 0) / GIB;
  if (gb < 0.5) return null;
  return `${SIZES.find((s) => gb <= s && gb > s * 0.94) ?? Math.max(1, Math.round(gb))} GB`;
}

interface Known {
  cpus: number | null;
  memory: string | null;
  /** The one with the most memory first: a small one beside it often only shows the screen. */
  gpus: Array<{ model: string; memory: string | null }>;
  xcode: boolean;
  /** `free` 0: it is full. */
  disk: { free: number | null; size: number | null };
}

/** A card's short name (stream.md §7.6), without its maker where the rest names it: "RTX 4090", "Arc B580". Its twin is contract.CardName in Go. */
export const cardName = (model: string): string =>
  model.replace(/\((R|TM)\)|[®™]/gi, " ").replace(/\s+/g, " ").trim()
    .replace(/(\d.*) Graphics$/i, "$1")
    .replace(/^((NVIDIA|AMD|Intel) )?GeForce (?=.)/i, "$1")
    .replace(/^(NVIDIA|AMD|Intel) (?!(Graphics|GPU)( |$))/i, "");

export function knownOf(device: Device | null): Known {
  const h = device?.hardware ?? null;
  const gpus = [...(Array.isArray(h?.gpus) ? h.gpus : [])]
    .sort((a, b) => (count(b?.vramBytes) ?? 0) - (count(a?.vramBytes) ?? 0))
    .flatMap((g) => {
      const model = typeof g?.model === "string" ? cardName(g.model) : "";
      return model ? [{ model, memory: memoryText(g.vramBytes) }] : [];
    });
  return {
    cpus: count(h?.cpus),
    memory: memoryText(h?.memoryBytes),
    gpus,
    xcode: h?.xcode === true,
    disk: { free: device?.diskFreeBytes === 0 ? 0 : count(device?.diskFreeBytes), size: count(h?.diskBytes) },
  };
}

/** The first card, with the number of its like, which have the same name and memory, as `lunafold machines` says it. */
function gpuText([first, ...others]: Known["gpus"]): string | null {
  if (!first) return null;
  const like = others.filter((g) => g.model === first.model && g.memory === first.memory).length;
  return like ? `${like + 1} × ${first.model}` : first.model;
}

/** What it is good at, a few words long: its graphics card, else Xcode, else many CPUs, else its memory; null when it has said nothing. */
export function factOf(device: Device | null): string | null {
  const k = knownOf(device);
  // A server's card that is not set up yet is no part of its hardware: programs cannot reach it (files-api.md §12).
  const gpu = device?.gpu;
  const card = gpuText(k.gpus) ?? (gpu ? `${gpu.count > 1 ? `${gpu.count} × ` : ""}${cardName(gpu.card)}` : null);
  if (card) return gpu && gpu.state !== "ready" ? `${card}, not ready` : card;
  if (k.xcode) return "Xcode";
  if (k.cpus !== null && k.cpus >= MANY_CPUS) return `${k.cpus} CPUs`;
  return k.memory ? `${k.memory} RAM` : null;
}

/** Whether it has a graphics card to work with. */
export const hasGpu = (m: Pick<Machine, "device">): boolean => knownOf(m.device).gpus.length > 0;
