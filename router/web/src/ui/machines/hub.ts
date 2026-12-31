import { D, type DeploymentStatus, type StorageStatus } from "../../contract.ts";
import { formatStored, freeDayWords } from "../../lib/format.ts";
import { roomLimit, type HubRoom } from "../../state/hubRoom.ts";
import type { Fact } from "./facts.ts";

// What the hub holds and what it is, in words. An older hub counts its folders; a newer one says what its storage really
// holds, earlier versions included (`storage`), and that number then counts.

type Holding = Pick<DeploymentStatus, "spaces" | "settings"> & { storage?: { kind?: StorageStatus["kind"]; usedBytes?: unknown } };

export interface Stored {
  used: number;
  /** What it may hold: the owner's limit, or the hub's own storage where that is less. 0 when there is none to say. */
  limit: number;
  /** 0 to 100. */
  share: number;
}

export function storedOf(status: Holding): Stored {
  const said = status.storage?.usedBytes;
  const used = typeof said === "number" && Number.isFinite(said) && said >= 0 ? said : status.spaces.reduce((n, s) => n + s.totalBytes, 0);
  const limit = roomLimit(status);
  return { used, limit, share: limit > 0 ? Math.min(100, Math.round((used / limit) * 100)) : 0 };
}

/** So much of the bar is filled once anything is stored: a round end that one sees. */
const SEEN_PERCENT = 2;
/** How far the bar goes, 0 to 100. */
export const barOf = ({ used, limit, share }: Stored): number => (used > 0 && limit > 0 ? Math.max(SEEN_PERCENT, share) : 0);

/** "700 MB of 3.5 GB". */
export function storedWords(status: Holding): string {
  const { used, limit } = storedOf(status);
  return limit > 0 ? `${formatStored(used)} of ${formatStored(limit)}` : formatStored(used);
}

/** "1.2 of 3.4 GB"; "700 MB of 3.4 GB" where the two have other units. */
function part(some: number, all: number): string {
  const [a, b] = [formatStored(some), formatStored(all)];
  const [n, unit] = a.split(" ");
  return `${b.endsWith(` ${unit}`) ? n : a} of ${b}`;
}

/**
 * What the hub's page says of its room, in one line; null when there is nothing to say. A hub that refuses is a warning.
 * `away`: the machine that has what waits, while it is not there. A new day alone does not bring that up.
 */
export function roomLine(room: HubRoom, now: number, locale?: string, away?: string): string | null {
  switch (room.show) {
    case "move":
      return room.total > 0 ? `Moving to your new storage: ${part(room.copied, room.total)}.` : "Moving to your new storage.";
    case "day":
      return room.until > now ? `${room.bytes ? `${formatStored(room.bytes)} more` : "The rest"} goes up ${freeDayWords(room.until, now, locale)}, ${away ? `once ${away} is online` : "when Cloudflare's free day starts again"}.` : null;
    case "kept":
      return `What has no room here stays on your machines.${room.more === "raise" ? " A higher storage limit brings it in." : ""}`;
    case "ask": {
      const says = { waits: workWaits(room.bytes), almost: "Your hub is almost full.", full: "Your hub is full. New work stays on your machines." }[room.why];
      return `${says}${room.more === "raise" ? " A higher storage limit brings it in." : ""}`;
    }
    default:
      return null;
  }
}

/** From when on earlier versions are there, once some of them made room before their time (state.md §7.2). */
export function historyLine(status: DeploymentStatus, locale?: string): string | null {
  const from = status.storage?.historyFrom;
  if (typeof from !== "number" || from <= status.serverTime - status.settings.historyRetentionDays * 86_400_000) return null;
  return `Earlier versions of files are kept from ${new Date(from).toLocaleDateString(locale, { month: "short", day: "numeric" })} on. Older ones made room.`;
}

/** "4.7 GB of your work needs a place." */
export const workWaits = (bytes: number | null): string => `${bytes ? formatStored(bytes) : "Some"} of your work needs a place.`;

/** "Waiting: video, demo and 3 more. Your hub holds 3 GB of 3.5 GB.": what has no room, in a few names. `""` is the linked folder itself. */
export function waitersLine(status: DeploymentStatus): string {
  const { names = [], more = 0 } = status.storage?.waiting ?? {};
  const shown = names.slice(0, D.setupNamesShown).map((name) => name || "loose files");
  const rest = more + names.length - shown.length;
  return `${shown[0] ? `Waiting: ${shown.join(", ")}${rest > 0 ? ` and ${rest} more` : ""}. ` : ""}Your hub holds ${storedWords(status)}.`;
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
