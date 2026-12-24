// The router's own storage beside a bucket (state.md §2.4, D-506). A small step per alarm copies to the bucket what only
// the own storage has, and later makes room there for the newest work. Nothing leaves the own storage before the bucket
// took it, so a step that breaks off, wherever it does, is only done again.
import { DEFAULTS, type StorageMove } from "../../../contracts/ts/src/index.ts";
import type { MovingStore } from "../blobs/moving.ts";
import { nextUtcMidnight } from "../lib/clock.ts";
import type { BlobStore, StoredObject } from "../lib/store.ts";
import { pooled } from "../worker/blobs.ts";
import type { App } from "./app.ts";

interface MoveState extends StorageMove {
  /** The last key that this pass is done with; null before the first. */
  cursor: string | null;
  /** The pass copies what was stored from this time on: 0 in the first one, which copies everything. */
  since: number;
  /** When the bucket first refused something during the pass: another one follows. */
  again?: number;
}

export const bytesOf = (objects: StoredObject[]) => objects.reduce((n, o) => n + o.size, 0);

export class Move {
  /** What the own storage gives up next, the oldest first. Lost with the instance: the next look finds it again. */
  private old: StoredObject[] = [];
  /** A step is under way: it may have read past what the own storage takes now. */
  private busy = false;

  constructor(private readonly app: App) {}

  private state(): MoveState {
    return this.app.db.getMeta<MoveState>("move") ?? { cursor: null, since: 0, copiedBytes: 0, totalBytes: this.app.storageBytes() };
  }

  private save(m: MoveState): void {
    this.app.db.setMeta("move", m);
    this.app.statusChanged();
  }

  /**
   * When the next step is due; on the next free day, when this one is used up to here. A drop costs a row for each file, so
   * it leaves more of the day to the rest of the hub than the copy does.
   */
  due(at: number): number {
    const { app } = this;
    if (!app.moving && this.old.length === 0) return Infinity;
    return app.quota.percent(at) < (app.moving ? 100 - DEFAULTS.doRowsReservePercent : DEFAULTS.doDropRowsPercent) ? at : nextUtcMidnight(at);
  }

  /** The way of the files to the bucket, for the status. Going over them again after a refusal is not worth a word. */
  view(): StorageMove | undefined {
    if (!this.app.moving) return undefined;
    const { since, copiedBytes, totalBytes } = this.state();
    return since === 0 ? { copiedBytes, totalBytes } : undefined;
  }

  /** The bucket refused something, and the own storage takes it alone: the bucket gets it once it answers again. */
  refused(at: number): void {
    const { settled } = this.app;
    this.app.filesApart();
    const m = this.state();
    if (settled) this.save({ cursor: null, since: at - DEFAULTS.doMoveOverlapMs, copiedBytes: 0, totalBytes: 0 });
    // A pass that has not begun finds it.
    else if (m.again === undefined && (this.busy || m.cursor !== null)) this.save({ ...m, again: at });
  }

  /** Once an hour: whether the own storage needs room for the newest work. */
  async look(at: number): Promise<void> {
    const { app } = this;
    if (!app.besideBucket || app.moving || app.quota.percent(at) >= DEFAULTS.doDropRowsPercent) return;
    this.old = await (app.store() as MovingStore).own.surplus();
  }

  /** `shared`: whether another hub used this bucket lately (D-353). Its GC would delete files that it does not know. */
  async step(shared: (bucket: BlobStore) => Promise<boolean>): Promise<void> {
    const store = this.app.store() as MovingStore;
    if (await shared(store.bucket)) throw new Error("another hub used this bucket until a short while ago; the files stay here for now");
    this.busy = true;
    await (this.app.moving ? this.pass(store) : this.drop(store)).finally(() => void (this.busy = false));
  }

  private async pass(store: MovingStore): Promise<void> {
    const { app } = this;
    // The listing closes the objects to a Worker without the bucket, so a deploy from before the move does not fit any more.
    app.filesApart();
    const { cursor, since } = this.state();
    const page = await store.own.list("", cursor, DEFAULTS.doMoveListMaxCount);
    const due = page.objects.filter((o) => o.uploaded >= since);
    const done = due.slice(0, await this.copy(due, store));
    // Nothing to copy proves nothing: ask the bucket for something.
    if (done.length === 0) await store.bucket.head("blobs/");
    const m = this.state(); // a refusal may have come meanwhile
    m.copiedBytes += bytesOf(done);
    m.cursor = done.length < due.length ? done.at(-1)!.key : page.cursor;
    if (m.cursor !== null) return this.save(m);
    if (m.again === undefined) return app.filesMoved();
    const { again, ...rest } = m;
    this.save({ ...rest, since: again - DEFAULTS.doMoveOverlapMs });
  }

  private async drop(store: MovingStore): Promise<void> {
    // Only what the bucket took: what was gone from here can have come back since, for the own storage alone.
    const taken: StoredObject[] = [];
    this.old = this.old.slice(await this.copy(this.old, store, taken));
    await store.own.delete(taken.map((o) => o.key));
    this.app.countRows(taken.map((o) => o.size));
  }

  /**
   * Copies the first of these objects to the bucket, up to doMoveStepMaxBytes and blobBatchMaxCount, and returns how many
   * are done. What it took before a failure counts, so that a bucket that fails now and then gets everything too. `taken`
   * gets those that the bucket has now: the others were not here any more.
   */
  private async copy(objects: StoredObject[], { own, bucket }: MovingStore, taken: StoredObject[] = []): Promise<number> {
    const max = Math.min(objects.length, DEFAULTS.blobBatchMaxCount);
    let n = 0;
    let error: unknown;
    for (let bytes = 0; error === undefined && n < max && bytes < DEFAULTS.doMoveStepMaxBytes; ) {
      // As many as one call carries, or one larger object.
      let end = n + 1;
      for (let sum = objects[n]!.size; end < max && (sum += objects[end]!.size) <= DEFAULTS.doPieceMaxBytes; ) end++;
      const group = objects.slice(n, end);
      const contents = await own.getAll(group);
      const ok = await pooled([...group.entries()], 6, async ([i, { key }]) => {
        const body = contents[i]!;
        try {
          if (error !== undefined) return false;
          if (body === null) return true; // deleted meanwhile
          if (key.startsWith("blobs/")) await bucket.putBlob(key.slice("blobs/".length), body);
          else await bucket.put(key, body);
          taken.push(group[i]!);
          return true;
        } catch (err) {
          error = err;
          return false;
        }
      });
      const done = group.slice(0, ok.includes(false) ? ok.indexOf(false) : group.length);
      n += done.length;
      bytes += bytesOf(done);
    }
    if (n === 0 && error !== undefined) throw error;
    return n;
  }
}
