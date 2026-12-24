// The store of a deployment that has a bucket beside the router's own storage (state.md §2.4, D-506). New files go to the
// bucket. The own storage has what did not get there yet, and the newest work a second time: when the bucket refuses,
// that work goes on.
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { now } from "../lib/clock.ts";
import { digestMismatch, type BlobStore, type StoredObject } from "../lib/store.ts";
import { pooled } from "../worker/blobs.ts";
import type { OwnStore } from "./own.ts";
import type { Written } from "./shard.ts";

/** Marks a cursor into the own storage; the keys of a bucket's cursor never start with it. */
const OWN = "own:";
/**
 * A bucket that does not answer a call for doBucketAnswerMs has refused it, and for as long again nobody asks it anything:
 * until this time, in this isolate. Else each piece of a large file would wait for a silent bucket anew.
 */
export const silence = { until: 0 };

/** The same bucket, but nobody waits longer for it. A deletion may take its time: only the cleanup waits for it. */
function impatient(bucket: BlobStore, ms: number): BlobStore {
  const silent = () => new FilesError("unavailable", "the bucket does not answer");
  const limited = <A extends unknown[], T>(call: (...args: A) => Promise<T>) => {
    return (...args: A): Promise<T> => {
      if (now() < silence.until) return Promise.reject(silent());
      let timer: ReturnType<typeof setTimeout>;
      const late = new Promise<never>((_, reject) => {
        timer = setTimeout(() => {
          silence.until = now() + ms;
          reject(silent());
        }, ms);
      });
      return Promise.race([call.apply(bucket, args), late]).finally(() => clearTimeout(timer));
    };
  };
  const { head, get, getText, putBlob, put, list } = bucket;
  return { head: limited(head), get: limited(get), getText: limited(getText), putBlob: limited(putBlob), put: limited(put), list: limited(list), delete: (keys) => bucket.delete(keys) };
}

export class MovingStore implements BlobStore {
  readonly bucket: BlobStore;

  constructor(
    bucket: BlobStore,
    readonly own: OwnStore,
    /** Tells `Control` that the bucket refused something: the own storage may have what the bucket lacks. */
    private readonly refused: () => Promise<unknown>,
    answerMs: number = DEFAULTS.doBucketAnswerMs,
  ) {
    this.bucket = impatient(bucket, answerMs);
  }

  get took(): number[] {
    return this.own.took;
  }

  /** The bucket first: a read there takes nothing of the free day. */
  private async find<T>(look: (store: BlobStore) => Promise<T | null>): Promise<T | null> {
    let error: unknown;
    const there = await look(this.bucket).catch((err: unknown) => {
      error = err ?? "";
      return null;
    });
    const found = there ?? (await look(this.own));
    if (found !== null) return found;
    // Things leave the own storage for the bucket only, so one that went between the two looks is there now.
    if (error === undefined) return look(this.bucket);
    await this.refused().catch(() => undefined); // the bucket's error says more
    throw error;
  }

  head(key: string) {
    return this.find((s) => s.head(key));
  }

  get(key: string, range?: { offset: number; length: number }) {
    return this.find((s) => s.get(key, range));
  }

  getText(key: string) {
    return this.find((s) => s.getText(key));
  }

  /** For a writer's check, so nothing here is an error: what neither store shows, the writer sends again. */
  async heads(keys: string[]): Promise<(StoredObject | null)[]> {
    const here = await this.own.heads(keys).catch(() => keys.map(() => null));
    let error: unknown;
    const out = await pooled([...keys.entries()], 8, async ([i, key]) => {
      if (here[i] !== null || error !== undefined) return here[i]!;
      return this.bucket.head(key).catch((err: unknown) => {
        error = err ?? "";
        return null;
      });
    });
    if (error !== undefined) await this.refused().catch(() => undefined);
    return out;
  }

  async putBlob(sha256: string, bytes: Uint8Array, keep?: boolean) {
    const [written] = await this.putBlobs([{ sha256, bytes }], keep);
    if (written === "digest_mismatch") throw digestMismatch(sha256);
    return { existed: written === "existed" };
  }

  /** `keep`: the free day has room to keep these in the own storage too. Then a bucket that refuses them stops nobody. */
  async putBlobs(blobs: { sha256: string; bytes: Uint8Array }[], keep = false): Promise<Written[]> {
    let error: unknown;
    const there = await pooled(blobs, 6, async (b): Promise<Written | null> => {
      if (error !== undefined) return null;
      try {
        return (await this.bucket.putBlob(b.sha256, b.bytes)).existed ? "existed" : "stored";
      } catch (err) {
        if (err instanceof FilesError && err.code === "digest_mismatch") return "digest_mismatch";
        error = err ?? "";
        return null;
      }
    });
    if (error === undefined) {
      // After the bucket, not beside it: a request that breaks off leaves nothing here that the bucket lacks.
      if (keep) await this.own.putBlobs(blobs).catch(() => undefined);
      return there as Written[];
    }
    if (!keep) {
      await this.refused().catch(() => undefined);
      throw error;
    }
    const here = await this.alone(() => this.own.putBlobs(blobs));
    return there.map((w, i) => w ?? here[i]!);
  }

  async put(key: string, body: string | Uint8Array): Promise<void> {
    await this.bucket.put(key, body).catch(() => this.alone(() => this.own.put(key, body)));
  }

  /**
   * Stores in the own storage what the bucket refused. `Control` hears of it before, so it knows also when the request
   * breaks off here, and once more after, because the copy to the bucket can have gone by meanwhile.
   */
  private async alone<T>(store: () => Promise<T>): Promise<T> {
    await this.refused();
    const stored = await store();
    await this.refused();
    return stored;
  }

  /** The bucket's keys, then those of the own storage; a key that both have comes twice. */
  async list(prefix: string, cursor: string | null, limit: number) {
    const inOwn = cursor?.startsWith(OWN) === true;
    const first = inOwn ? { objects: [], cursor: null } : await this.bucket.list(prefix, cursor, limit);
    if (first.cursor !== null || first.objects.length === limit) return { objects: first.objects, cursor: first.cursor ?? OWN };
    const rest = await this.own.list(prefix, inOwn && cursor !== OWN ? cursor.slice(OWN.length) : null, limit - first.objects.length);
    return { objects: [...first.objects, ...rest.objects], cursor: rest.cursor === null ? null : OWN + rest.cursor };
  }

  async delete(keys: string[]) {
    await this.own.delete(keys);
    await this.bucket.delete(keys);
  }
}
