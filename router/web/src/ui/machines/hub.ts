import type { DeploymentStatus } from "../../contract.ts";
import { formatBytes } from "../../lib/format.ts";
import type { Fact } from "./facts.ts";

// What the hub holds and what it is, in words. Today's hub counts its folders; a newer one says what its storage really
// holds, earlier versions included (`storage`), and that number then counts.

type Holding = Pick<DeploymentStatus, "spaces" | "settings"> & { storage?: { usedBytes?: unknown } };

export interface Stored {
  used: number;
  /** The owner's limit; 0 when there is none to say. */
  limit: number;
  /** 0 to 100. */
  share: number;
}

export function storedOf(status: Holding): Stored {
  const said = status.storage?.usedBytes;
  const used = typeof said === "number" && Number.isFinite(said) && said >= 0 ? said : status.spaces.reduce((n, s) => n + s.totalBytes, 0);
  const limit = status.settings.storageBudgetBytes;
  return { used, limit, share: limit > 0 ? Math.min(100, Math.round((used / limit) * 100)) : 0 };
}

/** So much of the bar is filled once anything is stored: a round end that one sees. */
const SEEN_PERCENT = 2;
/** How far the bar goes, 0 to 100. */
export const barOf = ({ used, limit, share }: Stored): number => (used > 0 && limit > 0 ? Math.max(SEEN_PERCENT, share) : 0);

/** "700 MB of 100 GB". */
export function storedWords(status: Holding): string {
  const { used, limit } = storedOf(status);
  return limit > 0 ? `${formatBytes(used)} of ${formatBytes(limit)}` : formatBytes(used);
}

/** "1,200 files". */
export const filesWords = (n: number): string => `${n.toLocaleString()} ${n === 1 ? "file" : "files"}`;

/**
 * What the hub is; how many files it has stands with each folder. `coming`: the page still shows its copy of last time,
 * which has no plan in it.
 */
export function hubFacts(status: DeploymentStatus, coming: boolean, host: string = location.host): Fact[] {
  return [
    { label: "Address", value: host, wide: true },
    { label: "Runs at", value: coming ? null : `Cloudflare, ${status.caps.plan} plan` },
    { label: "Version", value: status.routerVersion },
  ];
}
