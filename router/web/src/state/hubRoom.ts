import { useMemo } from "react";
import { statusApi } from "../api/routes.ts";
import { D, type DeploymentStatus, type Settings, type StorageStatus, type Warning } from "../contract.ts";
import { nextFreeDay } from "../lib/format.ts";
import { app } from "./app.ts";
import { optimistic } from "./optimistic.ts";
import { createStore, useStore } from "./store.ts";

// What the owner sees of the hub's room for files (files-api.md §14.1, state.md §2.5): Home's card, the lines of the hub's
// page and the place of a warning all come from the one function here. An older hub, or the page's copy of last time, says
// nothing of its storage: then there is nothing to show.

export type HubRoom =
  | { show: "nothing" }
  /** The bucket refuses, and the hub goes on with its own storage. */
  | { show: "refuses" }
  /** The files go to the bucket he added; `total` is 0 until the hub has counted them. */
  | { show: "move"; copied: number; total: number }
  /**
   * Home asks: some work waits for a place (`waits`), or soon will (`almost`), or the hub takes nothing more, also not
   * what he works on now (`full`). `more` is what helps besides his machines.
   */
  | { show: "ask"; why: "waits" | "almost" | "full"; bytes: number | null; deviceId: string | null; more: "add" | "raise" }
  /** He chose to keep it on his machines. */
  | { show: "kept"; more: "add" | "raise" }
  /** The free day is used up, and what waits goes on when the next one begins. */
  | { show: "day"; bytes: number | null; until: number };

/** What of the status it is made from. */
export type RoomStatus = Pick<DeploymentStatus, "warnings" | "serverTime"> & { settings: Pick<Settings, "storageBudgetBytes" | "olderWork">; storage?: Partial<StorageStatus> };

const size = (v: unknown): number | null => (typeof v === "number" && Number.isFinite(v) && v >= 0 ? v : null);

const DAY_MS = 86_400_000;

/** The hub keeps files itself, without a bucket or beside one that has nothing yet. */
export const keepsAll = (storage: Pick<Partial<StorageStatus>, "kind"> | undefined): boolean => storage?.kind === "do";

/** What stored files may take: the owner's number, and never more than the hub's own storage has. */
export function roomLimit(status: { settings: Pick<Settings, "storageBudgetBytes">; storage?: Pick<Partial<StorageStatus>, "kind"> }): number {
  const number = status.settings.storageBudgetBytes;
  return keepsAll(status.storage) ? Math.min(number, D.doRoomBytes) : number;
}

/** The hub raises `cleanup_failing` after its third try in a row. With a storage of its own beside the bucket, work goes on. */
export const bucketRefuses = (w: Pick<Warning, "code" | "details">, storage: Partial<StorageStatus> | undefined): boolean =>
  w.code === "cleanup_failing" && storage?.own === true && (w.details?.part === "gc" || w.details?.part === "move");

/** History has given all it may: it went as far as it can, and goes there a day at a time (state.md §7.2). */
const historyGave = (from: number | null, now: number): boolean => from !== null && from >= now - (D.historyGiveMinDays + 2) * DAY_MS;

export function hubRoom(status: RoomStatus | null): HubRoom {
  const storage = status?.storage;
  if (!status || !storage) return { show: "nothing" };
  if (status.warnings.some((w) => bucketRefuses(w, storage))) return { show: "refuses" };
  if (storage.move) {
    const total = size(storage.move.totalBytes) ?? 0;
    return { show: "move", copied: Math.min(size(storage.move.copiedBytes) ?? 0, total), total };
  }
  const own = keepsAll(storage);
  // He has added it already, and the first files go in a moment.
  if (own && storage.own === true) return { show: "move", copied: 0, total: 0 };

  const { waiting } = storage;
  const more = own ? "add" : "raise";
  const limit = roomLimit(status);
  const used = size(storage.usedBytes);
  const bytes = size(waiting?.bytes);
  // He kept what has no room on his machines, and not today's work: so it is asked again.
  if (storage.full === true) return { show: "ask", why: "full", bytes, deviceId: null, more };
  if (waiting?.for === "day") {
    const until = size(waiting.until) ?? nextFreeDay(status.serverTime);
    return until > status.serverTime ? { show: "day", bytes, until } : { show: "nothing" };
  }
  const kept = status.settings.olderWork === "machines";
  if (waiting?.for === "room") {
    const free = used === null ? 0 : limit - (own ? D.doRoomReserveBytes : 0) - used;
    // The room has just grown, and the computer sends it at its next try.
    if (bytes !== null && bytes + (size(waiting.files) ?? 0) * D.blobOverheadBytes <= free) return { show: "nothing" };
    if (!kept) return { show: "ask", why: "waits", bytes, deviceId: typeof waiting.deviceId === "string" ? waiting.deviceId : null, more };
    return { show: "kept", more };
  }
  if (own && kept) return { show: "kept", more };
  const tight = used !== null && used * 100 >= limit * D.storageWarnPercent;
  if (own && tight && historyGave(size(storage.historyFrom), status.serverTime)) return { show: "ask", why: "almost", bytes: null, deviceId: null, more };
  return { show: "nothing" };
}

/** Whether the hub has no room now for what a server kept when it went off: another start alone does not bring that up. */
export function noRoomFor(left: { files: number; bytes: number }, status: RoomStatus | null): boolean {
  const storage = status?.storage;
  const used = size(storage?.usedBytes);
  if (!status || !storage || used === null) return false;
  const free = roomLimit(status) - (keepsAll(storage) ? D.doRoomReserveBytes : 0) - used;
  return storage.full === true || left.bytes + left.files * D.blobOverheadBytes > free;
}

/** He has tapped "Keep it on my machines", and the hub has not answered yet: whatever it says meanwhile, he is not asked again. */
const keeping = createStore({ on: false });

export function useHubRoom(): HubRoom {
  const status = useStore(app, (s) => s.status);
  const on = useStore(keeping, (s) => s.on);
  return useMemo(() => hubRoom(on && status ? { ...status, settings: { ...status.settings, olderWork: "machines" } } : status), [status, on]);
}

/** One tap: what the hub has no room for stays on his machines (config.md §6 `olderWork`). It costs and deletes nothing, so it asks for no unlock. */
export function keepOnMachines(): Promise<boolean> {
  return optimistic(
    () => {
      keeping.set({ on: true });
      return () => keeping.set({ on: false });
    },
    async () => {
      const settings = await statusApi.patchSettings({ olderWork: "machines" });
      app.set((s) => (s.status ? { status: { ...s.status, settings } } : {}));
      keeping.set({ on: false });
    },
    "Not saved.",
  );
}
