// The router's own storage behind the BlobStore seam (state.md §2.4): the objects of class `Blobs`, found by the key.
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import type { Result } from "../control/types.ts";
import { sha256Hex } from "../lib/crypto.ts";
import { platformLimit } from "../lib/platform.ts";
import { blobKey, digestMismatch, type BlobStore, type StoredObject } from "../lib/store.ts";
import { pooled } from "../worker/blobs.ts";
import { unwrap } from "../worker/rpc.ts";
import { callMade } from "./calls.ts";
import type { Blobs, Piece, Written } from "./shard.ts";

const PIECE = DEFAULTS.doPieceMaxBytes;
/** Calls with contents that one request has under way, one for each object: each holds a copy of its pieces in memory. */
const CALLS = DEFAULTS.doShards;

/** The object that holds a key. This never changes while a deployment holds files (D-502). */
export function shardOf(key: string): number {
  let n = 0;
  for (let i = 0; i < key.length; i++) n += key.charCodeAt(i);
  return n % DEFAULTS.doShards;
}

/** A copy of the bytes: a call sends the whole buffer under a view, here the body of a whole batch. */
const pieceOf = (key: string, bytes: Uint8Array, offset: number): Piece => ({ key, offset, size: bytes.byteLength, data: bytes.slice(offset, offset + PIECE) });

/** Sorts items into calls, by their index: one object each, with at most doPieceMaxBytes, or one larger item alone. */
function calls<T>(items: readonly T[], keyOf: (item: T) => string, bytesOf: (item: T) => number): { shard: number; at: number[] }[] {
  const out: { shard: number; at: number[]; bytes: number }[] = [];
  const open = new Map<number, (typeof out)[number]>();
  items.forEach((item, i) => {
    const shard = shardOf(keyOf(item));
    let c = open.get(shard);
    if (c === undefined || c.bytes + bytesOf(item) > PIECE) {
      c = { shard, at: [], bytes: 0 };
      out.push(c);
      open.set(shard, c);
    }
    c.at.push(i);
    c.bytes += bytesOf(item);
  });
  return out;
}

export class OwnStore implements BlobStore {
  readonly took: number[] = [];

  constructor(
    private readonly ns: DurableObjectNamespace<Blobs>,
    /** This deploy has a bucket beside this storage (D-506, D-509). */
    private readonly moving = false,
  ) {}

  /**
   * An object answers its own errors as values, so what a call throws comes from the platform: the object was replaced
   * under it (a deploy, an update of the runtime), or the connection broke. It is sent once more, unless a limit is used
   * up, the object has too much to do, or the call may not come twice (`once`).
   */
  private call<T>(shard: number, fn: (s: DurableObjectStub<Blobs>) => Promise<Result<T>>, once = false): Promise<T> {
    const send = async () => {
      callMade();
      return fn(this.ns.getByName(String(shard)));
    };
    return unwrap(send().catch((err: { overloaded?: boolean }) => (once || err.overloaded === true || platformLimit(err) !== null ? Promise.reject(err) : send())));
  }

  private all<T>(fn: (s: DurableObjectStub<Blobs>) => Promise<Result<T>>): Promise<T[]> {
    return Promise.all(Array.from({ length: DEFAULTS.doShards }, (_, shard) => this.call(shard, fn)));
  }

  /** One call for each object that holds some of the keys. */
  private byKeys<T>(keys: string[], fn: (s: DurableObjectStub<Blobs>, keys: string[]) => Promise<Result<T>>, once = false): Promise<T[]> {
    return Promise.all(calls(keys, (key) => key, () => 0).map((c) => this.call(c.shard, (s) => fn(s, c.at.map((i) => keys[i]!)), once)));
  }

  async head(key: string): Promise<StoredObject | null> {
    return (await this.heads([key]))[0]!;
  }

  async heads(keys: string[]): Promise<(StoredObject | null)[]> {
    const found = new Map((await this.byKeys(keys, (s, some) => s.heads(some))).flat().map((o) => [o.key, o]));
    return keys.map((key) => found.get(key) ?? null);
  }

  /**
   * Reads row by row, each when the reader took the one before: a stream over RPC would keep the object awake, and billed,
   * as long as a slow client reads.
   */
  async get(key: string, range?: { offset: number; length: number }) {
    let at = range?.offset ?? 0;
    // A call ends where a row does, so that no row is read twice.
    const next = async (end: number) => {
      const [part = null] = await this.call(shardOf(key), (s) => s.read([{ key, offset: at, length: Math.min(end - at, PIECE - (at % PIECE)) }]));
      return part;
    };
    let part = await next(at + (range?.length ?? PIECE));
    if (part === null) return null;
    const { size } = part;
    const end = Math.min(at + (range?.length ?? size), size);
    const body = new ReadableStream<Uint8Array>({
      // A bucket's body has a length, and the runtime sends it to the client as Content-Length. So does this one.
      expectedLength: Math.max(0, end - at),
      async pull(c) {
        part ??= await next(end);
        if (part === null || (part.data.byteLength === 0 && at < end)) throw new FilesError("blob_missing", "a stored object is gone", { key });
        if (part.data.byteLength > 0) c.enqueue(part.data);
        at += part.data.byteLength;
        part = null;
        if (at >= end) c.close();
      },
    });
    return { body, size };
  }

  private async whole(key: string): Promise<Uint8Array | null> {
    const g = await this.get(key);
    return g === null ? null : new Uint8Array(await new Response(g.body).arrayBuffer());
  }

  async getText(key: string): Promise<string | null> {
    const bytes = await this.whole(key);
    return bytes === null ? null : new TextDecoder().decode(bytes);
  }

  async getAll(objects: StoredObject[]): Promise<(Uint8Array | null)[]> {
    const out = new Array<Uint8Array | null>(objects.length);
    await pooled(calls(objects, (o) => o.key, (o) => o.size), CALLS, async (c) => {
      const some = c.at.map((i) => objects[i]!);
      const got =
        some[0]!.size > PIECE
          ? [await this.whole(some[0]!.key)]
          : (await this.call(c.shard, (s) => s.read(some.map((o) => ({ key: o.key, offset: 0, length: o.size }))))).map((r) => r?.data ?? null);
      c.at.forEach((i, n) => (out[i] = got[n]!));
    });
    return out;
  }

  async putBlob(sha256: string, bytes: Uint8Array): Promise<{ existed: boolean }> {
    const [written] = await this.putBlobs([{ sha256, bytes }]);
    if (written === "digest_mismatch") throw digestMismatch(sha256);
    return { existed: written === "existed" };
  }

  /**
   * A blob of one row is hashed by its object: the Worker has 10 ms of CPU for a request on the Free plan, and the hashes
   * of a full batch alone would take a third of it. The pieces of a longer one meet only here, so the Worker checks it.
   */
  async putBlobs(blobs: { sha256: string; bytes: Uint8Array }[]): Promise<Written[]> {
    const out = new Array<Written>(blobs.length);
    await pooled(calls(blobs, (b) => blobKey(b.sha256), (b) => b.bytes.byteLength), CALLS, async (c) => {
      const some = c.at.map((i) => blobs[i]!);
      const { sha256, bytes } = some[0]!;
      const written =
        bytes.byteLength > PIECE
          ? [(await sha256Hex(bytes)) === sha256 ? await this.write(blobKey(sha256), bytes) : ("digest_mismatch" as const)]
          : await this.store(c.shard, some.map((b) => pieceOf(blobKey(b.sha256), b.bytes, 0)));
      c.at.forEach((i, n) => {
        out[i] = written[n]!;
        if (written[n] === "stored") this.took.push(blobs[i]!.bytes.byteLength);
      });
    });
    return out;
  }

  private store(shard: number, pieces: Piece[]): Promise<Written[]> {
    return this.call(shard, (s) => (this.moving ? s.keep(pieces) : s.write(pieces)));
  }

  /** The first piece goes last, and only its answer counts: the object may have been deleted between two calls. */
  private async write(key: string, bytes: Uint8Array): Promise<Written> {
    const send = (offset: number) => this.store(shardOf(key), [pieceOf(key, bytes, offset)]);
    const rest: number[] = [];
    for (let offset = PIECE; offset < bytes.byteLength; offset += PIECE) rest.push(offset);
    await pooled(rest, CALLS, send);
    return (await send(0))[0]!;
  }

  /** The keys that are not blobs are written once under a new name, so nobody reads one between its deletion and its write. */
  async put(key: string, body: string | Uint8Array): Promise<void> {
    await this.delete([key]);
    await this.write(key, typeof body === "string" ? new TextEncoder().encode(body) : body);
  }

  /** Object by object; the cursor is the last key, which names its object too. */
  async list(prefix: string, cursor: string | null, limit: number) {
    const objects: StoredObject[] = [];
    let after = cursor ?? "";
    for (let shard = cursor === null ? 0 : shardOf(cursor); shard < DEFAULTS.doShards && objects.length < limit; shard++) {
      // The move is what lists everything. A piece that a Worker from before the deploy stored behind it would be lost.
      if (this.moving && prefix === "" && after === "") await this.call(shard, (s) => s.seal());
      objects.push(...(await this.call(shard, (s) => s.list(prefix, after, limit - objects.length))));
      after = "";
    }
    return { objects, cursor: objects.length === limit ? objects.at(-1)!.key : null };
  }

  /**
   * Beside a bucket: what each object has beyond doKeepPercent of its part of the room, the oldest first, once that is
   * doDropStepPercent of the part.
   */
  async surplus(): Promise<StoredObject[]> {
    const percent = DEFAULTS.doRoomBytes / DEFAULTS.doShards / 100;
    const old = Array.from({ length: DEFAULTS.doShards }, async (_, shard) => {
      const over = (await this.call(shard, (s) => s.tidy())) - percent * DEFAULTS.doKeepPercent;
      return over < percent * DEFAULTS.doDropStepPercent ? [] : this.call(shard, (s) => s.oldest(over));
    });
    return (await Promise.all(old)).flat().sort((a, b) => a.uploaded - b.uploaded);
  }

  /** Sent once: the first of two could land after the second was answered, and take what a writer stored again since. */
  async delete(keys: string[]): Promise<void> {
    await this.byKeys(keys, (s, some) => s.remove(some), true);
  }

  async used(): Promise<number> {
    return (await this.all((s) => s.tidy())).reduce((a, b) => a + b, 0);
  }
}
