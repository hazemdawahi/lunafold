// The lines of big files for the page (contracts/data-moves.md §7), from the records, the copies, what moves and what the
// plan says of the rest. One function of its input.
import type { Bytes, DataComing, DataLine, DataSet, DataTransferId, DataView, DataWhy, DeviceId, RelPath, SpaceId, TimestampMs } from "../../../contracts/ts/src/index.ts";
import { DEFAULTS, dataFolderIn } from "../../../contracts/ts/src/index.ts";
import type { DataPlace, DataProjectUse, PlanCopy, PlanLeft, PlanTransfer, PlanWait } from "./data-seams.ts";
import { projectRoot } from "./data-seams.ts";

export interface LinesInput {
  now: TimestampMs;
  spaceId: SpaceId;
  devices: { deviceId: DeviceId; online: boolean; since?: TimestampMs }[];
  projects: DataProjectUse[];
  /** The records that are not deleted; those of other workspaces count for nothing, as everywhere below. */
  sets: DataSet[];
  copies: PlanCopy[];
  /** Those that have not ended, with what `plan` started. */
  transfers: PlanTransfer[];
  /** `plan`'s last ones. */
  waits: PlanWait[];
  left: PlanLeft[];
  /** What the receivers said came over the line, one entry for each `data.moved`: `bytes` is the sum of the transfer. */
  came: { transferId: DataTransferId; at: TimestampMs; bytes: Bytes }[];
  /** By path, those of which no device has a copy any more: the name of the last one, which was removed. */
  wasOn?: ReadonlyMap<RelPath, string>;
}

/** The first of these that a member of a folder waits for is the word for the folder. */
export const WHY: readonly DataWhy[] = ["no_room", "paused", "asleep", "costly", "month_limit", "day", "paced", "in_use", "refused", "no_path"];

const keyOf = (at: DataPlace): string => at.path;
const cmp = (a: string, b: string): number => (a < b ? -1 : a > b ? 1 : 0);

export function dataLines(input: LinesInput, max: number = DEFAULTS.dataViewMax): DataView {
  const here = <T extends DataPlace>(list: T[]): T[] => list.filter((x) => x.spaceId === input.spaceId);
  const by = <T extends DataPlace>(list: T[]): Map<string, T[]> => Map.groupBy(here(list), keyOf);
  const copies = by(input.copies);
  const transfers = by(input.transfers.filter((t) => t.state !== "later"));
  const waits = by(input.waits);
  const lefts = new Map(here(input.left).map((l) => [`${l.path}\n${l.version}\n${l.to}`, l.left]));
  const speeds = speedsOf(input);
  const off = new Set(input.devices.filter((d) => !d.online).map((d) => d.deviceId));

  const lines = new Map<string, DataSet[]>();
  for (const set of here(input.sets)) {
    const folder = set.conflictOf ? null : dataFolderIn(projectRoot(input.projects, set), set);
    const path = folder?.is === "inputs" ? folder.path : set.path;
    const list = lines.get(path);
    if (list) list.push(set);
    else lines.set(path, [set]);
  }

  const all = [...lines].map(([path, sets]): DataLine => {
    const holders = new Map<DeviceId, number>();
    const coming = new Map<DeviceId, { left: Bytes; speed: number; moving: boolean; turn: boolean; from?: DeviceId; waits: PlanWait[] }>();
    const to = (id: DeviceId) => {
      let c = coming.get(id);
      if (!c) coming.set(id, (c = { left: 0, speed: 0, moving: false, turn: false, waits: [] }));
      return c;
    };
    for (const set of sets) {
      for (const c of copies.get(set.path) ?? []) {
        if (!c.gone && (c.moves || c.version === set.version)) holders.set(c.deviceId, (holders.get(c.deviceId) ?? 0) + 1);
      }
      for (const t of transfers.get(set.path) ?? []) {
        const c = to(t.to);
        c.left += t.state === "whole" ? 0 : (lefts.get(`${set.path}\n${t.version}\n${t.to}`) ?? set.size);
        // It goes on when the device is back, and until then nothing moves. Who has given all of it is needed no more.
        const device = off.has(t.to) ? t.to : t.state !== "whole" && off.has(t.from) ? t.from : undefined;
        if (device !== undefined) {
          c.waits.push({ spaceId: set.spaceId, path: set.path, to: t.to, why: "asleep", device });
          continue;
        }
        c.moving = true;
        c.speed += speeds.get(t.transferId) ?? 0;
        if (c.from === undefined || t.from < c.from) c.from = t.from;
      }
      for (const w of waits.get(set.path) ?? []) {
        const c = to(w.to);
        c.left += lefts.get(`${set.path}\n${set.version}\n${w.to}`) ?? (w.why === "in_use" ? 0 : set.size);
        if (w.why === undefined) c.turn = true;
        c.waits.push(w);
      }
    }
    const conflictOf = sets[0]!.conflictOf;
    const wasOn = sets.every((s) => input.wasOn?.has(s.path)) ? input.wasOn!.get(sets[0]!.path) : undefined;
    return {
      path,
      size: sets.reduce((n, s) => n + s.size, 0),
      on: [...holders].filter(([, n]) => n === sets.length).map(([id]) => id).sort(cmp),
      // What nobody has comes from nowhere.
      coming: (wasOn !== undefined ? [] : [...coming]).sort(([a], [b]) => cmp(a, b)).map(([id, c]): DataComing => {
        if (c.moving) {
          return { to: id, state: "moving", left: c.left, ...(c.speed > 0 && { secondsLeft: Math.ceil(c.left / c.speed / 1000) }), ...(c.from && { device: c.from }) };
        }
        // One that only waits for its turn says that the folder comes, whatever keeps the others.
        const word = c.turn ? undefined : WHY.find((why) => c.waits.some((w) => w.why === why));
        const device = c.waits.filter((w) => w.why === word && w.device !== undefined).map((w) => w.device!).sort(cmp)[0];
        return { to: id, state: "waits", left: c.left, ...(word && { why: word }), ...(device && { device }) };
      }),
      ...(conflictOf && { conflictOf }),
      ...(wasOn !== undefined && { wasOn }),
    };
  });
  const moving = (l: DataLine): number => Number(l.coming.some((c) => c.state === "moving"));
  all.sort((a, b) => moving(b) - moving(a) || b.size - a.size || cmp(a.path, b.path));
  return { spaceId: input.spaceId, lines: all.slice(0, max), ...(all.length > max && { more: true }) };
}

/** Bytes for each millisecond of the last `dataSpeedWindowMs`, up to now: a line that stands still gets slower. The time that a device slept does not count. */
function speedsOf(input: LinesInput): Map<DataTransferId, number> {
  const speeds = new Map<DataTransferId, number>();
  const back = new Map(input.devices.map((d) => [d.deviceId, d.since ?? 0]));
  const awake = new Map(input.transfers.map((t) => [t.transferId, Math.max(back.get(t.from) ?? 0, back.get(t.to) ?? 0)]));
  for (const [id, said] of Map.groupBy(input.came, (c) => c.transferId)) {
    const since = input.now - DEFAULTS.dataSpeedWindowMs;
    const inOrder = said.filter((s) => s.at <= input.now && s.at >= (awake.get(id) ?? 0)).sort((a, b) => a.at - b.at);
    // The last word before the window is where it begins.
    const first = inOrder.findLast((s) => s.at <= since) ?? inOrder[0];
    const last = inOrder.at(-1);
    if (first && last && last.bytes > first.bytes && last.at > since && input.now > first.at) speeds.set(id, (last.bytes - first.bytes) / (input.now - first.at));
  }
  return speeds;
}
