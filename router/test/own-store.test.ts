// The router's own storage behind the BlobStore seam (state.md §2.4), with real sizes: what goes in comes out, in ranges
// too; an upload that broke off is never visible; two writers, a deletion and an object that is replaced in the middle do
// no harm; every limit of the platform is an error the router knows; and the store of a deployment whose files move to a
// bucket.
import { abortAllDurableObjects, evictDurableObject, reset, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { MovingStore } from "../src/blobs/moving.ts";
import { OwnStore, shardOf } from "../src/blobs/own.ts";
import { placeOf, type Blobs, type Piece } from "../src/blobs/shard.ts";
import { DAY_MS, nextUtcMidnight, setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { blobKey, blobStore, type BlobStore, type StoredObject } from "../src/lib/store.ts";
import { bootstrap, call, fails, ok, sleep, type Deployment } from "./helpers/client.ts";

const MIB = 1048576;
const own = new OwnStore(env.BLOBS!);
const stubOf = (key: string) => env.BLOBS!.getByName(String(shardOf(key)));

interface Content {
  sha: string;
  key: string;
  bytes: Uint8Array<ArrayBuffer>;
}

async function blob(size: number): Promise<Content> {
  const bytes = new Uint8Array(size);
  for (let i = 0; i < size; i += 65_536) crypto.getRandomValues(bytes.subarray(i, i + 65_536));
  const sha = await sha256Hex(bytes);
  return { sha, key: blobKey(sha), bytes };
}
const pieces = (b: Content, from: number, to: number) => [{ key: b.key, offset: from, size: b.bytes.byteLength, data: b.bytes.slice(from, to) }];

/** `reset` passes over an object that does not run and keeps what it holds, so all of them run first. */
async function empty(): Promise<void> {
  for (let shard = 0; shard < DEFAULTS.doShards; shard++) await runInDurableObject(env.BLOBS!.getByName(String(shard)), () => {});
  await reset();
}

/** The value of an object's answer. */
async function value<T>(answer: Promise<{ ok: true; value: T } | { ok: false; error: { code: string; message: string } }>): Promise<T> {
  const r = await answer;
  if (!r.ok) throw new Error(`${r.error.code}: ${r.error.message}`);
  return r.value;
}

/** What a reader gets, as a hash; null for an object that is not there. */
async function read(store: BlobStore, key: string, range?: { offset: number; length: number }): Promise<string | null> {
  const got = await store.get(key, range);
  return got === null ? null : sha256Hex(new Uint8Array(await new Response(got.body).arrayBuffer()));
}

async function keysOf(store: BlobStore, prefix: string, limit = 1000): Promise<string[]> {
  const out: string[] = [];
  let cursor: string | null = null;
  do {
    const page: { objects: StoredObject[]; cursor: string | null } = await store.list(prefix, cursor, limit);
    expect(page.objects.length).toBeLessThanOrEqual(limit);
    out.push(...page.objects.map((o) => o.key));
    cursor = page.cursor;
  } while (cursor !== null);
  return out;
}

type Cursor = SqlStorageCursor<Record<string, SqlStorageValue>>;
/** From now on every statement of the object that holds a key goes through `on`. */
function intercept(key: string, on: (run: () => Cursor, sql: string) => Cursor): Promise<void> {
  return runInDurableObject(stubOf(key), (object: Blobs, state) => {
    const exec = (sql: string, ...args: SqlStorageValue[]) => on(() => state.storage.sql.exec(sql, ...args), sql);
    (object as unknown as { sql: object }).sql = new Proxy(state.storage.sql, { get: (t, k) => (k === "exec" ? exec : Reflect.get(t, k)) });
  });
}
const rowsIn = (key: string, table: string) => runInDurableObject(stubOf(key), (_o: Blobs, state) => state.storage.sql.exec(`SELECT * FROM ${table} WHERE key = ?`, key).toArray().length);

/** A namespace whose calls go through `on`. */
function calling(on: (method: string, args: unknown[], send: () => Promise<unknown>) => Promise<unknown>): DurableObjectNamespace<Blobs> {
  const stub = (name: string) => new Proxy({}, { get: (_t, method: string) => (...args: unknown[]) => on(method, args, () => (env.BLOBS!.getByName(name) as unknown as Record<string, (...a: unknown[]) => Promise<unknown>>)[method]!(...args)) });
  return { getByName: stub } as unknown as DurableObjectNamespace<Blobs>;
}

describe("the router's own storage", () => {
  beforeEach(empty);
  afterEach(() => setClock(null));

  it("runs in a router whose bucket stays unused", () => {
    expect([env.LUNAFOLD_STORAGE, blobStore(env) instanceof OwnStore]).toEqual(["do", true]);
  });

  it("answers from an object that holds nothing, and makes nothing in it", async () => {
    const { key } = await blob(1);
    expect(await own.heads([key])).toEqual([null]);
    expect(await own.get(key)).toBeNull();
    expect(await own.getText(key)).toBeNull();
    expect(await own.getAll([{ key, size: 1, uploaded: 0 }])).toEqual([null]);
    expect(await own.list("", null, 10)).toEqual({ objects: [], cursor: null });
    await own.delete([key]);
    await own.used();
    const tables = await runInDurableObject(stubOf(key), (_o: Blobs, state) => state.storage.sql.exec("SELECT name FROM sqlite_master").toArray());
    expect(tables).toEqual([]);
  });

  it("gives back every byte, whole and in ranges across its rows, and stores a blob once", async () => {
    for (const size of [1, 5000, MIB, MIB + 1, 3 * MIB + 17, 4 * MIB]) {
      const b = await blob(size);
      expect(await own.putBlob(b.sha, b.bytes)).toEqual({ existed: false });
      expect(await own.putBlob(b.sha, b.bytes)).toEqual({ existed: true });
      expect(await own.head(b.key)).toEqual({ key: b.key, size, uploaded: expect.any(Number) });
      expect((await own.get(b.key))!.size).toBe(size);
      expect(await read(own, b.key)).toBe(b.sha);
      const third = Math.floor(size / 3);
      for (const [offset, length] of [[0, 1], [size - 1, 1], [third, size - 2 * third], [0, size], [Math.min(MIB, size) - 1, 2], [size - 1, 1000]] as const) {
        expect([size, offset, length, await read(own, b.key, { offset, length })]).toEqual([size, offset, length, await sha256Hex(b.bytes.slice(offset, offset + length))]);
      }
      expect([await rowsIn(b.key, "obj"), await rowsIn(b.key, "rest")]).toEqual([1, Math.ceil(size / MIB) - 1]);
    }
  });

  it("keeps texts, an empty one too, and the last one put under a key", async () => {
    const [empty, key] = ["checkpoints/spc_1/1/index-0.jsonl", "guards/cnf_1.json"];
    await own.put(empty, "");
    expect(await own.getText(empty)).toBe("");
    expect(await own.head(empty)).toMatchObject({ size: 0 });
    const long = "a line with é and 漢字\n".repeat(80_000);
    for (const text of [long, "short", long]) {
      await own.put(key, text);
      expect(await own.getText(key)).toBe(text);
    }
  });

  it("refuses wrong bytes, for one row and for four, and stores nothing", async () => {
    for (const size of [3000, 4 * MIB]) {
      const b = await blob(size);
      const other = await blob(size);
      await expect(own.putBlob(b.sha, other.bytes)).rejects.toMatchObject({ code: "digest_mismatch", details: { sha256: b.sha } });
      expect(await keysOf(own, "")).toEqual([]);
      expect(await own.get(b.key)).toBeNull();
    }
  });

  it("never shows an upload that broke off; it goes on, also with rows of another length", async () => {
    const b = await blob(4 * MIB);
    const stub = stubOf(b.key);
    await value(stub.write(pieces(b, 2 * MIB, 3 * MIB)));
    await value(stub.write(pieces(b, 3 * MIB, 4 * MIB)));
    expect(await own.head(b.key)).toBeNull();
    expect(await own.get(b.key, { offset: 2 * MIB, length: 10 })).toBeNull();
    expect(await own.getAll([{ key: b.key, size: 4 * MIB, uploaded: 0 }])).toEqual([null]);
    expect(await keysOf(own, "blobs/")).toEqual([]);
    // The first piece alone does not make it whole.
    expect(await stub.write(pieces(b, 0, MIB))).toMatchObject({ ok: false, error: { code: "unavailable" } });
    expect(await own.head(b.key)).toBeNull();
    // Another version of the router cuts in another way: half of one old row, and all of the other.
    await value(stub.write(pieces(b, 1.5 * MIB, 2.5 * MIB)));
    expect(await stub.write(pieces(b, 0, 1.5 * MIB))).toMatchObject({ ok: false, error: { code: "unavailable" } });
    await value(stub.write(pieces(b, 2.5 * MIB, 3 * MIB)));
    await value(stub.write(pieces(b, 0, 1.5 * MIB)));
    expect(await read(own, b.key)).toBe(b.sha);
    for (const offset of [0, MIB - 1, 1.5 * MIB - 1, 2.5 * MIB, 3 * MIB - 1]) expect(await read(own, b.key, { offset, length: MIB })).toBe(await sha256Hex(b.bytes.slice(offset, offset + MIB)));
    // One row for all of it, over rows that an earlier try left.
    const c = await blob(2 * MIB);
    await value(stubOf(c.key).write(pieces(c, MIB, 2 * MIB)));
    await value(stubOf(c.key).write(pieces(c, 0, 2 * MIB)));
    expect([await rowsIn(c.key, "obj"), await rowsIn(c.key, "rest"), await read(own, c.key)]).toEqual([1, 0, c.sha]);
  });

  it("clears what an upload left a day ago, and nothing of a whole object", async () => {
    let t = Date.now();
    setClock(() => t);
    const [broken, whole] = [await blob(3 * MIB), await blob(3 * MIB)];
    await value(stubOf(broken.key).write(pieces(broken, MIB, 2 * MIB)));
    await own.putBlob(whole.sha, whole.bytes);
    t += DAY_MS - 1;
    await own.used();
    expect(await rowsIn(broken.key, "rest")).toBe(1);
    t += 2;
    const used = await own.used();
    expect([await rowsIn(broken.key, "rest"), await rowsIn(whole.key, "rest")]).toEqual([0, 2]);
    expect(used).toBeGreaterThan(3 * MIB);
    expect(used).toBeLessThan(3 * MIB + 200_000);
    expect(await read(own, whole.key)).toBe(whole.sha);
  });

  it("counts the bytes in use, without what a deletion gave back", async () => {
    const before = await own.used();
    const b = await blob(4 * MIB);
    await own.putBlob(b.sha, b.bytes);
    expect((await own.used()) - before).toBeGreaterThanOrEqual(4 * MIB);
    await own.delete([b.key]);
    expect((await own.used()) - before).toBeLessThan(100_000);
    expect(await own.get(b.key)).toBeNull();
    expect(await rowsIn(b.key, "rest")).toBe(0);
  });

  it("costs one written row for a small blob, and one for its deletion", async () => {
    const b = await blob(3000);
    await value(stubOf(b.key).write([])); // makes the tables
    let written = 0;
    await intercept(b.key, (run) => {
      const cursor = run();
      written += cursor.rowsWritten;
      return cursor;
    });
    await own.putBlob(b.sha, b.bytes);
    expect(written).toBe(1);
    await own.putBlob(b.sha, b.bytes);
    await own.heads([b.key]);
    expect(written).toBe(1);
    await own.delete([b.key]);
    expect(written).toBe(2);
  });

  it("lists every key once, page by page, only below its prefix, and goes on from a key that is gone", async () => {
    const blobs = await Promise.all(Array.from({ length: 40 }, () => blob(100)));
    await own.putBlobs(blobs.map((b) => ({ sha256: b.sha, bytes: b.bytes })));
    const others = ["checkpoints/spc_1/7/index-0.jsonl", "checkpoints/spc_1/7/manifest.json", "checkpoints/spc_12/7/manifest.json", "guards/cnf_1.json"];
    for (const key of others) await own.put(key, key);
    const sorted = (keys: string[]) => [...keys].sort();
    for (const limit of [1, 7, 1000]) {
      expect(sorted(await keysOf(own, "blobs/", limit))).toEqual(sorted(blobs.map((b) => b.key)));
      expect(sorted(await keysOf(own, "checkpoints/spc_1/", limit))).toEqual(others.slice(0, 2));
      expect(sorted(await keysOf(own, "", limit))).toEqual(sorted([...blobs.map((b) => b.key), ...others]));
    }
    // GC deletes some of the page it got, the last key too, keeps the rest, and asks for the next page.
    const [seen, gone]: [string[], string[]] = [[], []];
    let cursor: string | null = null;
    do {
      const page: { objects: StoredObject[]; cursor: string | null } = await own.list("blobs/", cursor, 7);
      const keys = page.objects.map((o) => o.key);
      const doomed = keys.filter((_, i) => i % 3 === 0);
      await own.delete(doomed);
      seen.push(...keys);
      gone.push(...doomed);
      cursor = page.cursor;
    } while (cursor !== null && seen.length < 200);
    expect(sorted(seen)).toEqual(sorted(blobs.map((b) => b.key)));
    expect(sorted(await keysOf(own, "blobs/"))).toEqual(sorted(seen.filter((key) => !gone.includes(key))));
  });

  it("keeps two keys apart that have the same number", async () => {
    const [a, b] = ["guards/AaBB.json", "guards/BBAa.json"];
    expect([placeOf(a), shardOf(a)]).toEqual([placeOf(b), shardOf(b)]);
    const text = { [a]: "a".repeat(2.5 * MIB), [b]: "b".repeat(1.5 * MIB) };
    await own.put(a, text[a]!);
    expect(await own.head(b)).toBeNull();
    expect(await own.get(b, { offset: MIB, length: 5 })).toBeNull();
    await own.put(b, text[b]!);
    for (const key of [a, b]) expect(await own.getText(key)).toBe(text[key]);
    for (const limit of [1, 10]) expect((await keysOf(own, "guards/", limit)).sort()).toEqual([a, b]);
    // The place of a deleted one is taken again, and a listing that stood on it misses nobody.
    await own.delete([a]);
    expect((await own.list("guards/", a, 10)).objects.map((o) => o.key)).toEqual([b]);
    expect(await own.getText(b)).toBe(text[b]);
    await own.put(a, "again");
    expect([await own.getText(a), await own.getText(b)]).toEqual(["again", text[b]]);
  });

  it("finds an object by its key alone: neither rule may ever change (D-501, D-502)", () => {
    const keys = [blobKey("0".repeat(64)), blobKey("0123456789abcdef".repeat(4)), "checkpoints/spc_01hz/42/manifest.json", "guards/cnf_01hz.json", "hub.json"];
    expect(keys.map((key) => [shardOf(key), placeOf(key)])).toEqual([[1, 3459941001109056], [1, 1034217591883328], [5, -300278941283008], [6, -2878505421318272], [7, -4313647550001088]]);
  });

  it("answers a batch in its order, in calls of at most doPieceMaxBytes that carry no foreign bytes", async () => {
    const all = await Promise.all(Array.from({ length: 200 }, (_, i) => blob(i % 9 === 0 ? 300_000 : 1 + i * 37)));
    // As the route hands them over: views into one body. One has another blob's name, and one comes twice.
    const body = new Uint8Array(await new Blob(all.map((b) => b.bytes)).arrayBuffer());
    let at = 0;
    const items = all.map((b) => ({ sha256: b.sha, bytes: body.subarray(at, (at += b.bytes.byteLength)) }));
    const batch = [...items, { sha256: "0".repeat(64), bytes: items[3]!.bytes }, items[5]!];
    let [underWay, most] = [0, 0];
    const watched = new OwnStore(
      calling(async (method, args, send) => {
        const written = method === "write" ? (args[0] as Piece[]).map((p) => p.data) : [];
        most = Math.max(most, ++underWay);
        const answer = (await send()) as { value: ({ data: Uint8Array } | null)[] };
        underWay--;
        const carried = method === "read" ? answer.value.flatMap((r) => (r === null ? [] : [r.data])) : written;
        for (const data of carried) expect(data.buffer.byteLength).toBe(data.byteLength);
        expect(carried.reduce((n, data) => n + data.byteLength, 0)).toBeLessThanOrEqual(DEFAULTS.doPieceMaxBytes);
        return answer;
      }),
    );
    const written = await watched.putBlobs(batch);
    expect(written[200]).toBe("digest_mismatch");
    expect([written[5], written[201]].sort()).toEqual(["existed", "stored"]);
    expect(written.filter((w) => w === "stored")).toHaveLength(200);
    expect(most).toBeLessThanOrEqual(DEFAULTS.doShards);
    expect(await own.putBlobs(items)).toEqual(items.map(() => "existed"));
    const heads = (await watched.heads(items.map((i) => blobKey(i.sha256)))) as StoredObject[];
    const got = await watched.getAll([{ key: blobKey("0".repeat(64)), size: 10, uploaded: 0 }, ...heads]);
    expect(got[0]).toBeNull();
    expect(await Promise.all(got.slice(1).map((bytes) => sha256Hex(bytes!)))).toEqual(all.map((b) => b.sha));
  });

  it("reads at most one row ahead of a slow reader, and none for one that left", async () => {
    const b = await blob(4 * MIB);
    await own.putBlob(b.sha, b.bytes);
    let reads = 0;
    const counted = new OwnStore(calling((method, _args, send) => ((reads += method === "read" ? 1 : 0), send())));
    const reader = (await counted.get(b.key))!.body.getReader();
    for (const taken of [0, 1, 2]) {
      if (taken > 0) expect((await reader.read()).value!.byteLength).toBe(MIB);
      await sleep(20);
      expect(reads).toBeLessThanOrEqual(taken + 1);
    }
    const before = reads;
    await reader.cancel();
    await sleep(20);
    expect(reads).toBe(before);
  });
});

describe("two at once", () => {
  beforeEach(empty);

  it("lets every writer of one blob succeed, and one of them stores it", async () => {
    for (const size of [2000, MIB, 4 * MIB]) {
      const b = await blob(size);
      const answers = await Promise.all([1, 2, 3].map(() => own.putBlob(b.sha, b.bytes)));
      expect(answers.filter((a) => !a.existed)).toHaveLength(1);
      expect(await read(own, b.key)).toBe(b.sha);
      expect([await rowsIn(b.key, "obj"), await rowsIn(b.key, "rest")]).toEqual([1, Math.ceil(size / MIB) - 1]);
    }
  });

  it("refuses the last piece of a blob that GC deleted meanwhile, and the next try stores all of it", async () => {
    const b = await blob(4 * MIB);
    await own.putBlob(b.sha, b.bytes);
    let deleted = false;
    const store = new OwnStore(
      calling(async (method, args, send) => {
        // The other pieces met the blob, so none of them was stored.
        if (method === "write" && (args[0] as Piece[])[0]!.offset === 0 && !deleted) {
          deleted = true;
          await own.delete([b.key]);
        }
        return send();
      }),
    );
    await expect(store.putBlob(b.sha, b.bytes)).rejects.toMatchObject({ code: "unavailable" });
    expect(await own.get(b.key)).toBeNull();
    expect(await store.putBlob(b.sha, b.bytes)).toEqual({ existed: false });
    expect(await read(own, b.key)).toBe(b.sha);
  });

  it("shows a blob whole or not at all, whoever writes and deletes it", async () => {
    const b = await blob(3 * MIB + 5);
    const seen = new Set<string | null>();
    const code = (err: { code: string }) => err.code;
    for (let round = 0; round < 25; round++) {
      const put = () => own.putBlob(b.sha, b.bytes).then(() => "put", code);
      const other = value(stubOf(b.key).write(pieces(b, 1.5 * MIB, 3 * MIB))).then(() => "put", () => "unavailable");
      const wait = async (ms: number, fn: () => Promise<unknown>) => (await sleep(ms), fn());
      const work = [put(), wait(round % 7, put), other, wait(round % 5, () => own.delete([b.key])), wait(round % 11, () => own.delete([b.key]))];
      const reads = Array.from({ length: 6 }, (_, i) => wait(i * 2, () => read(own, b.key).catch(code)) as Promise<string | null>);
      for (const r of await Promise.all(reads)) seen.add(r);
      for (const w of await Promise.all(work)) expect([undefined, "put", "unavailable"]).toContain(w);
      expect([null, b.sha]).toContain(await read(own, b.key));
    }
    // A reader whose blob is deleted under it gets an error, never other bytes or fewer.
    for (const r of seen) expect([null, b.sha, "blob_missing"]).toContain(r);
    await own.putBlob(b.sha, b.bytes);
    expect(await read(own, b.key)).toBe(b.sha);
  });
});

describe("an object that is replaced", () => {
  beforeEach(empty);

  it("between two calls of an upload or a download: both go on", async () => {
    const b = await blob(4 * MIB);
    let evicted = 0;
    const store = new OwnStore(
      calling(async (_method, _args, send) => {
        const answer = await send();
        await evictDurableObject(stubOf(b.key)).then(() => evicted++, () => undefined);
        return answer;
      }),
    );
    await store.putBlob(b.sha, b.bytes);
    expect(await read(store, b.key)).toBe(b.sha);
    expect(evicted).toBeGreaterThanOrEqual(5);
  });

  it("under the calls of an upload or a download: they are sent once more", async () => {
    for (let round = 0; round < 12; round++) {
      const b = await blob(4 * MIB);
      const during = async <T>(work: Promise<T>): Promise<T> => {
        await sleep(round);
        await abortAllDurableObjects();
        return work;
      };
      expect(await during(own.putBlob(b.sha, b.bytes))).toMatchObject({ existed: expect.any(Boolean) });
      expect(await during(read(own, b.key))).toBe(b.sha);
    }
  });

  it("after it did the work of a call: the second time does no harm, and a deletion has none", async () => {
    const b = await blob(4 * MIB);
    const failed = new Set<string>();
    const store = new OwnStore(
      calling(async (method, args, send) => {
        const which = JSON.stringify([method, method === "write" || method === "read" ? (args[0] as { offset: number }[])[0]!.offset : args]);
        if (failed.has(which)) return send();
        failed.add(which);
        await send();
        throw new Error("Network connection lost.");
      }),
    );
    // The answer that said "stored" got lost, so the blob counts as met: the writer's touch is recorded.
    expect(await store.putBlob(b.sha, b.bytes)).toEqual({ existed: true });
    expect(await read(store, b.key)).toBe(b.sha);
    expect((await store.list("blobs/", null, 10)).objects.map((o) => o.key)).toEqual([b.key]);
    // Its answer got lost, and a second one could take what a writer stores from now on: the caller hears of the error.
    await expect(store.delete([b.key])).rejects.toMatchObject({ code: "unavailable" });
    expect(await store.head(b.key)).toBeNull();
    expect(failed.size).toBeGreaterThan(10);
  });

  it("while a deletion runs: it is sent once, so what is stored after its failure stays", async () => {
    const b = await blob(1000);
    await own.putBlob(b.sha, b.bytes);
    let deletions = 0;
    let land = async () => {};
    const store = new OwnStore(
      calling(async (method, _args, send) => {
        if (method !== "remove") return send();
        deletions++;
        land = async () => void (await send());
        throw new Error("Network connection lost.");
      }),
    );
    await expect(store.delete([b.key])).rejects.toMatchObject({ code: "unavailable" });
    expect(deletions).toBe(1);
    await land();
    expect(await own.putBlob(b.sha, b.bytes)).toEqual({ existed: false });
    expect(await read(own, b.key)).toBe(b.sha);
  });

  it("again under the second try, or one that has too much to do: 503, and nothing more is sent", async () => {
    const b = await blob(1000);
    for (const [flags, calls] of [[{}, 2], [{ retryable: true }, 2], [{ retryable: true, overloaded: true }, 1]] as const) {
      let sent = 0;
      const store = new OwnStore(calling(async () => (sent++, Promise.reject(Object.assign(new Error("Durable Object reset because its code was updated."), flags)))));
      await expect(store.putBlob(b.sha, b.bytes)).rejects.toMatchObject({ code: "unavailable", details: { retryAfterMs: 1000 } });
      expect(sent).toBe(calls);
    }
  });

  it("stores all pieces of a call or none", async () => {
    const some: Content[] = [];
    while (some.length < 5) {
      const b = await blob(5000);
      if (shardOf(b.key) === 0) some.push(b);
    }
    let inserts = 0;
    await intercept(some[0]!.key, (run, sql) => {
      if (sql.startsWith("INSERT") && ++inserts === 3) throw new Error("the disk failed");
      return run();
    });
    const batch = some.map((b) => ({ sha256: b.sha, bytes: b.bytes }));
    await expect(own.putBlobs(batch)).rejects.toMatchObject({ code: "internal" });
    expect([inserts, await own.heads(some.map((b) => b.key))]).toEqual([3, some.map(() => null)]);
    expect(await own.putBlobs(batch)).toEqual(some.map(() => "stored"));
    for (const b of some) expect(await read(own, b.key)).toBe(b.sha);
  });
});

/** What the platform says, and the error of files-api.md §3.2 for it. */
const at = Date.UTC(2026, 5, 1, 20, 30);
const LIMITS = [
  ["database or disk is full: SQLITE_FULL", 507, "insufficient_storage", { limitName: "doStorage" }],
  ...(
    [["rows read or written", "doRowsWrittenPerDay"], ["rows written", "doRowsWrittenPerDay"], ["rows read", "doRowsWrittenPerDay"], ["duration", "doRowsWrittenPerDay"], ["volume of requests", "doRequestsPerDay"]] as const
  ).map(([what, quota]) => [`Exceeded allowed ${what} in Durable Objects free tier.`, 503, "platform_quota_exceeded", { quota, resetAt: nextUtcMidnight(at), retryAfterMs: 3.5 * 3_600_000 }] as const),
] as const;

describe("a limit of the platform", () => {
  beforeEach(async () => {
    await empty();
    setClock(() => at);
  });
  afterEach(() => setClock(null));

  it.each(LIMITS)("%s", async (says, _status, code, details) => {
    const b = await blob(4 * MIB);
    const kept = await blob(20);
    await own.putBlob(kept.sha, kept.bytes);
    // Every statement that may write is refused in the object of this blob; reads go on.
    await intercept(b.key, (run, sql) => {
      if (!sql.startsWith("SELECT")) throw new Error(says);
      return run();
    });
    await expect(own.putBlob(b.sha, b.bytes)).rejects.toMatchObject({ code, details });
    expect([await own.get(b.key), await read(own, kept.key)]).toEqual([null, kept.sha]);
    // The call itself is refused.
    const refused = new OwnStore(calling(() => Promise.reject(new Error(says))));
    for (const op of [refused.putBlob(b.sha, b.bytes), refused.heads([b.key]), refused.get(b.key), refused.list("", null, 1), refused.delete([b.key]), refused.used()]) {
      await expect(op).rejects.toMatchObject({ code, details });
    }
  });
});

describe("the routes", () => {
  let dep: Deployment;
  const laptop = () => ({ token: dep.laptop.token });
  beforeAll(async () => {
    await empty();
    dep = await bootstrap("none");
  });
  const put = (b: Content) => call("PUT", `/v1/blobs/${b.sha}`, laptop(), b.bytes);

  it("call a blob missing until all of it is there", async () => {
    const [b, c] = [await blob(2 * MIB), await blob(10)];
    await value(stubOf(b.key).write(pieces(b, MIB, 2 * MIB)));
    await ok(put(c), 201);
    const missing = async () => (await ok(call("POST", "/v1/blobs/missing", laptop(), { sha256s: [c.sha, b.sha] }))).missing;
    expect(await missing()).toEqual([b.sha]);
    await fails(call("GET", `/v1/blobs/${b.sha}`, laptop()), 404, "not_found");
    expect(await ok(put(b), 201)).toEqual({ sha256: b.sha, size: 2 * MIB, existed: false });
    expect(await ok(put(b), 200)).toEqual({ sha256: b.sha, size: 2 * MIB, existed: true });
    expect(await missing()).toEqual([]);
  });

  it("send a large blob whole and in ranges, with its length", async () => {
    const b = await blob(4 * MIB);
    await ok(put(b), 201);
    const get = async (headers = {}) => {
      const res = await call("GET", `/v1/blobs/${b.sha}`, laptop(), undefined, headers);
      return [res.status, res.headers.get("Content-Length"), res.headers.get("Content-Range"), await sha256Hex(new Uint8Array(await res.arrayBuffer()))];
    };
    expect(await get()).toEqual([200, String(4 * MIB), null, b.sha]);
    const [from, to] = [MIB - 3, 3 * MIB + 2];
    expect(await get({ Range: `bytes=${from}-${to}` })).toEqual([206, String(to - from + 1), `bytes ${from}-${to}/${4 * MIB}`, await sha256Hex(b.bytes.slice(from, to + 1))]);
  });

  it("frame a batch-get in the order of the request, up to the largest answer", async () => {
    // Eight blobs of 1 MiB and their frame are more than one answer holds: it ends before the eighth, at 14.
    const all = await Promise.all(Array.from({ length: 18 }, (_, i) => blob(i % 2 === 0 ? MIB : 10 + i)));
    for (const b of all) await ok(put(b), 201);
    const res = await call("POST", "/v1/blobs/batch-get", laptop(), { sha256s: ["e".repeat(64), ...all.map((b) => b.sha)] });
    expect(res.status).toBe(200);
    const body = new Uint8Array(await res.arrayBuffer());
    const n = new DataView(body.buffer).getUint32(0, false);
    const { items } = JSON.parse(new TextDecoder().decode(body.subarray(4, 4 + n))) as { items: { sha256: string; size: number }[] };
    expect(items).toEqual(all.slice(0, 14).map((b) => ({ sha256: b.sha, size: b.bytes.byteLength })));
    let pos = 4 + n;
    for (const it of items) expect(await sha256Hex(body.slice(pos, (pos += it.size)))).toBe(it.sha256);
    expect(pos).toBe(body.byteLength);
    expect(body.byteLength).toBeLessThanOrEqual(DEFAULTS.blobBatchMaxBytes);
  });

  it("answer a limit with its status and the time to come again", async () => {
    setClock(() => at);
    try {
      for (const [says, status, code] of LIMITS) {
        const b = await blob(100);
        await intercept(b.key, () => {
          throw new Error(says);
        });
        const res = await put(b);
        expect(res.headers.get("Retry-After")).toBe(status === 503 ? String(3.5 * 3600) : null);
        await fails(res, status, code);
        await evictDurableObject(stubOf(b.key));
      }
    } finally {
      setClock(null);
    }
  });
});

describe("while the files move to a bucket", () => {
  const deploy = (kind: string) => ((env as { LUNAFOLD_STORAGE: string }).LUNAFOLD_STORAGE = kind);
  /** The store of the deploy that names a bucket and still binds BLOBS. */
  let moving: MovingStore;
  let inOwn: Content[];
  beforeEach(async () => {
    await empty();
    inOwn = await Promise.all([blob(100), blob(2 * MIB + 1), blob(300)]);
    for (const b of inOwn) await own.putBlob(b.sha, b.bytes);
    deploy("r2");
    moving = blobStore(env) as MovingStore;
  });
  afterEach(() => deploy("do"));
  const inBucket = async (b: Content) => (await env.BUCKET!.head(b.key)) !== null;

  it("reads both, writes to the bucket and deletes in both", async () => {
    const [a, big, c] = inOwn as [Content, Content, Content];
    const fresh = await blob(MIB + 5);
    expect(await moving.putBlob(fresh.sha, fresh.bytes)).toEqual({ existed: false });
    await moving.put("guards/cnf_1.json", "held");
    expect([await own.head(fresh.key), await inBucket(fresh)]).toEqual([null, true]);
    await moving.bucket.putBlob(c.sha, c.bytes);
    const nowhere = await blob(5);
    let asked = 0;
    const counted = Object.assign(Object.create(moving) as MovingStore, { bucket: { ...moving.bucket, head: (key: string) => (asked++, moving.bucket.head(key)) } });
    expect((await counted.heads([nowhere.key, fresh.key, a.key, big.key, c.key])).map((h) => h?.size ?? null)).toEqual([null, MIB + 5, 100, 2 * MIB + 1, 300]);
    expect(asked).toBe(2);
    for (const b of [a, big, c, fresh]) {
      expect(await read(moving, b.key)).toBe(b.sha);
      expect(await read(moving, b.key, { offset: 7, length: b.bytes.byteLength - 9 })).toBe(await sha256Hex(b.bytes.slice(7, -2)));
    }
    expect([await moving.getText("guards/cnf_1.json"), await moving.get(nowhere.key), await moving.getText("guards/none.json")]).toEqual(["held", null, null]);
    await moving.delete([a.key, c.key, fresh.key, nowhere.key]);
    expect([await own.heads([a.key, c.key]), await inBucket(c), await inBucket(fresh)]).toEqual([[null, null], false, false]);
    expect(await read(moving, big.key)).toBe(big.sha);
  });

  it("lists both, page by page; what both have comes twice", async () => {
    const more = await Promise.all([blob(1), blob(2), blob(3)]);
    for (const b of [...more, inOwn[0]!]) await moving.bucket.putBlob(b.sha, b.bytes);
    const want = [...more, ...inOwn, inOwn[0]!].map((b) => b.key).sort();
    for (const limit of [1, 2, 4, 1000]) expect((await keysOf(moving, "blobs/", limit)).sort()).toEqual(want);
    expect(await keysOf(moving, "checkpoints/", 2)).toEqual([]);
  });

  it("takes no piece from a router that does not know of the bucket", async () => {
    const b = await blob(50);
    await expect(own.putBlob(b.sha, b.bytes)).rejects.toMatchObject({ code: "unavailable" });
    expect(await own.head(b.key)).toBeNull();
  });

  it("closes each object before the move lists it, also one that still runs the version from before the deploy", async () => {
    // Such an object has the old variables, for up to five minutes after the deploy.
    deploy("do");
    const inObject = async (shard: number) => {
      for (;;) {
        const b = await blob(60);
        if (shardOf(b.key) === shard) return b;
      }
    };
    const late = await inObject(7);
    // GC goes through both stores and closes nothing.
    await moving.list("blobs/", null, 1000);
    await own.putBlob(late.sha, late.bytes);
    const seen: string[] = [];
    let cursor: string | null = null;
    do {
      const page: { objects: StoredObject[]; cursor: string | null } = await moving.own.list("", cursor, 1);
      const reached = page.objects.length === 0 ? 7 : shardOf(page.objects[0]!.key);
      // What this object holds is listed or was; nothing gets behind the listing.
      const b = await inObject(reached);
      await expect(own.putBlob(b.sha, b.bytes)).rejects.toMatchObject({ code: "unavailable" });
      if (reached < 7) {
        const ahead = await inObject(7);
        await own.putBlob(ahead.sha, ahead.bytes);
        inOwn.push(ahead);
      }
      seen.push(...page.objects.map((o) => o.key));
      cursor = page.cursor;
    } while (cursor !== null);
    expect(seen.sort()).toEqual([...inOwn, late].map((b) => b.key).sort());
    // It stays closed in the next instance, and deletions and reads go on.
    await evictDurableObject(env.BLOBS!.getByName("7"));
    const after = await inObject(7);
    await expect(own.putBlob(after.sha, after.bytes)).rejects.toMatchObject({ code: "unavailable" });
    expect(await read(moving, late.key)).toBe(late.sha);
    await moving.delete([late.key]);
    expect(await own.head(late.key)).toBeNull();
  });
});
