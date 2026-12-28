// The devices, the workspace and the answers that the hub's part of big files needs (DataHost), as a table, on the real
// database of an object of its own.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { sha256HexSync } from "../../src/lib/sha256.ts";
import type { DataChange, DataReport, DeviceId } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { migrateData } from "../../src/control/data/tables.ts";
import type { DataDevice, DataHost, DataProjectUse, DataStart } from "../../src/control/data-seams.ts";
import { Db } from "../../src/control/db.ts";
import type { OutMsg } from "../../src/control/hub.ts";

export const id = (prefix: string, n: number) => `${prefix}01m9zkxhfgt1v2w3x4y5z6${String(n).padStart(4, "0")}`;
export const SPACE = id("spc_", 1);
export const DEVICES = { mac: id("dev_", 1), air: id("dev_", 2), gpu: id("dev_", 3), box: id("dev_", 4) } as const;
export type Name = keyof typeof DEVICES;
export const nameOf = (d: DeviceId): Name => (Object.keys(DEVICES) as Name[]).find((n) => DEVICES[n] === d)!;
export const manifest = (word: string) => sha256HexSync(word);
export const GB = 1e9;
/** The last commit of the workspace. */
export const HEAD = 41;

export class World implements DataHost {
  readonly db: Db;
  t = Date.UTC(2027, 0, 10);
  readonly list: DataDevice[] = (["mac", "air", "gpu", "box"] as const).map((n) => ({ deviceId: DEVICES[n], name: n, laptop: n === "mac" || n === "air", online: true, capable: true, spaces: [SPACE] }));
  /** Both servers are picked for the whole workspace, which has no project. */
  use: DataProjectUse[] = [{ spaceId: SPACE, root: "", on: [DEVICES.gpu, DEVICES.box].map((deviceId) => ({ deviceId, running: false })) }];
  rows: DataStart[] = [];
  paused: number | null = null;
  ordinary = 0;
  /** What was sent, in order; `asked` waits for an answer. */
  readonly sent: { to: Name; asked: boolean; msg: OutMsg }[] = [];
  /** What a device answers to a question. A promise that never ends is a device that says nothing. */
  answer: (to: Name, msg: OutMsg) => Promise<Record<string, unknown>> = async () => ({});
  readonly views: string[] = [];
  wake: number | null = null;
  wakes = 0;

  constructor(storage: DurableObjectStorage) {
    this.db = new Db(storage);
    migrateData(this.db);
    this.db.takeRowsWritten();
  }

  device(n: Name): DataDevice {
    return this.list.find((d) => d.deviceId === DEVICES[n])!;
  }
  now = () => this.t;
  devices = () => this.list;
  projects = (spaceId: string) => this.use.filter((p) => p.spaceId === spaceId);
  pick(deviceId: DeviceId, spaceId: string, root: string): void {
    let p = this.use.find((x) => x.spaceId === spaceId && x.root === root);
    if (p === undefined) this.use.push((p = { spaceId, root, on: [] }));
    if (!p.on.some((o) => o.deviceId === deviceId)) p.on.push({ deviceId, running: false });
  }
  /** A device that a test takes out of `list` was removed by the owner. */
  removed = (deviceId: DeviceId): string | null => (this.list.some((d) => d.deviceId === deviceId) ? null : nameOf(deviceId));
  starts = (spaceId: string) => this.rows.filter((r) => r.spaceId === spaceId);
  pausedUntil = () => this.paused;
  head = () => HEAD;
  ordinaryFiles = () => this.ordinary;
  /** Folders that are kept on one computer. */
  kept: string[] = [];
  closed = (_spaceId: string, path: string): boolean => this.kept.some((k) => path === k || path.startsWith(`${k}/`));
  mayTouch = (spaceId: string, path: string): void => {
    if (this.closed(spaceId, path)) throw new FilesError("locked");
  };
  /** Throws on a day of which only the reserve is left. */
  checkReserve: () => void = () => {};
  ask(to: DeviceId, msg: OutMsg): Promise<Record<string, unknown>> {
    this.sent.push({ to: nameOf(to), asked: true, msg });
    if (!this.list.find((d) => d.deviceId === to)?.online) return Promise.reject(new FilesError("unavailable", "the device does not answer"));
    return this.answer(nameOf(to), msg);
  }
  tell(to: DeviceId, msg: OutMsg): boolean {
    const there = this.list.some((d) => d.deviceId === to && d.online);
    if (there) this.sent.push({ to: nameOf(to), asked: false, msg });
    return there;
  }
  /** The index by its paths: the version of each entry, and those that are no files. */
  readonly entries = new Map<string, number>();
  readonly others = new Map<string, "dir" | "symlink">();
  entryAt = (_spaceId: string, path: string) => {
    const version = this.entries.get(path);
    return version === undefined ? null : { version, kind: this.others.get(path) ?? ("file" as const) };
  };
  /** The ordinary files that a device deleted in the window, and the id under which its deletes wait. */
  deletes: { count: number; held: string | null } = { count: 0, held: null };
  ordinaryDeletes = () => this.deletes;
  planSoon = (plan: () => void) => plan();
  viewChanged = (spaceId: string) => this.views.push(spaceId) > 0;
  wakeAt(at: number | null): void {
    this.wake = at;
    this.wakes += 1;
  }

  /** The messages of a type since the last call, and no longer. */
  take(type: string): { to: Name; msg: Record<string, any> }[] {
    const found = this.sent.filter((s) => s.msg.type === type);
    for (const s of found) this.sent.splice(this.sent.indexOf(s), 1);
    return found;
  }
}

let worlds = 0;
export const inWorld = <T>(test: (w: World, storage: DurableObjectStorage) => T | Promise<T>): Promise<T> =>
  runInDurableObject(env.CONTROL.getByName(`big files ${++worlds}`), async (_c, state) => test(new World(state.storage), state.storage));

export const put = (path: string, base: number, word: string, over: Record<string, unknown> = {}): DataChange =>
  ({ spaceId: SPACE, op: "put", path, kind: "file", base, manifestId: manifest(word), size: 10, files: 1, ...over }) as DataChange;
export const gone = (op: "delete" | "drop", path: string, base: number, over: Record<string, unknown> = {}): DataChange => ({ spaceId: SPACE, op, path, kind: "file", base, ...over }) as DataChange;
export const move = (from: string, path: string, base: number, word: string, over: Record<string, unknown> = {}): DataChange => ({ ...put(path, base, word, over), op: "move", from }) as DataChange;

export const report = (over: Partial<DataReport> = {}): DataReport => ({
  disks: [{ spaceIds: [SPACE], free: 900 * GB, total: 1000 * GB, reserve: 50 * GB, promised: 0, trash: 0, yields: 0 }],
  reach: [],
  busy: [],
  costly: false,
  transfers: [],
  ...over,
});

/** The free plan's day has `rows` left: then each statement that would write is refused, as Cloudflare does it. */
export function spendRows(w: World, rows: number): () => void {
  const run = w.db.run.bind(w.db);
  let left = rows;
  w.db.run = (query, ...args) => {
    if (left <= 0) throw new FilesError("platform_quota_exceeded", "a Cloudflare daily quota is used up", { resetAt: w.t + 3_600_000 });
    const n = run(query, ...args);
    left -= n;
    return n;
  };
  return () => {
    w.db.run = run;
  };
}
