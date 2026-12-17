import { FLY_SIZES, flySizeOptions, type Plan, type SizeId, type SizeOption } from "../contracts.ts";
import type { FlyGuest } from "./types.ts";

/**
 * Price multiplier of a region against `iad` (CPU and RAM, so the whole machine price): machine.md §3.5 for the
 * non-deprecated regions, docs/research/fly.md §4 for the others. Unknown regions count as 1.
 */
export const REGION_MULTIPLIERS: Readonly<Record<string, number>> = {
  iad: 1.0,
  ewr: 1.0,
  ams: 1.038,
  arn: 1.038,
  yyz: 1.115,
  cdg: 1.135,
  lhr: 1.135,
  fra: 1.154,
  sjc: 1.192,
  lax: 1.2,
  dfw: 1.25,
  ord: 1.25,
  sin: 1.269,
  syd: 1.269,
  jnb: 1.303,
  nrt: 1.308,
  gru: 1.615,
};

export function regionMultiplier(region: string | null | undefined): number {
  return region && Object.hasOwn(REGION_MULTIPLIERS, region) ? (REGION_MULTIPLIERS[region] as number) : 1;
}

export function sizeById(id: SizeId): (typeof FLY_SIZES)[number] {
  const size = FLY_SIZES.find((s) => s.id === id);
  if (size === undefined) throw new RangeError(`unknown machine size ${JSON.stringify(id)}`);
  return size;
}

/** The Fly guest of a size (machine.md §3.5). */
export function guestFor(id: SizeId): { cpu_kind: string; cpus: number; memory_mb: number } {
  const s = sizeById(id);
  return { cpu_kind: s.cpuKind, cpus: s.cpus, memory_mb: s.memoryMb };
}

export function guestIs(guest: FlyGuest | undefined, id: SizeId): boolean {
  const want = guestFor(id);
  return guest?.cpu_kind === want.cpu_kind && guest.cpus === want.cpus && guest.memory_mb === want.memory_mb;
}

/** The SizeOption a machine's guest matches, priced for its region; null for a guest outside the table. */
export function sizeOfGuest(guest: FlyGuest | undefined, region: string | null | undefined, plan: Plan): SizeOption | null {
  const id = FLY_SIZES.find((s) => guestIs(guest, s.id))?.id;
  if (id === undefined) return null;
  return flySizeOptions(regionMultiplier(region), plan).find((s) => s.id === id) ?? null;
}
