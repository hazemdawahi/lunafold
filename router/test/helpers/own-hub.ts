// A hub with storage of its own (state.md §2.4) for own-move and own-gc: the real Worker, `Control` and objects under a
// test clock. A test switches the storage as a deploy does. The bucket is the real local one behind a door: it can refuse
// a call as R2 does, with an error from the call, and it goes by the test clock.
import { evictDurableObject, reset, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterEach, beforeEach, expect } from "vitest";
import { DEFAULTS, FREE_PLAN_DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex } from "../../../contracts/ts/src/files-service.ts";
import { silence } from "../../src/blobs/moving.ts";
import { OwnStore, shardOf } from "../../src/blobs/own.ts";
import { App } from "../../src/control/app.ts";
import type { Control } from "../../src/control/control.ts";
import { ownDay } from "../../src/control/db.ts";
import type { Env } from "../../src/env.ts";
import { setClock } from "../../src/lib/clock.ts";
import { sha256Hex } from "../../src/lib/crypto.ts";
import { blobKey, blobStore, setBlobStoreForTests, type BlobStore } from "../../src/lib/store.ts";
import { bootstrap, call, key, ok, type Deployment, type Json } from "./client.ts";

export const MIB = 1024 * 1024;
const REAL = env.BUCKET!;
export const vars = env as unknown as { LUNAFOLD_STORAGE: string; LUNAFOLD_PLAN: string; BUCKET: R2Bucket; BLOBS: typeof env.BLOBS };
const { BLOBS } = vars;

export interface Piece {
  sha: string;
  bytes: Uint8Array;
}

/** The state of one test; made anew for each. */
export const hub = {
  t: 0,
  dep: undefined as unknown as Deployment,
  files: new Map<string, Piece[]>(),
  /** Whether the bucket refuses this call; it may wait first. */
  refuse: (_op: string, _key: string): boolean | Promise<boolean> => false,
};

const uploads = new Map<string, number>();
const clocked = <T extends { key: string; size: number }>(o: T) => ({ key: o.key, size: o.size, uploaded: new Date(uploads.get(o.key)!) });
const door = new Proxy(REAL, {
  get: (t, op) => {
    const real: unknown = Reflect.get(t, op);
    if (typeof real !== "function") return real;
    return async (...args: unknown[]) => {
      if (await hub.refuse(String(op), String(args[0]))) throw new Error(`${String(op)}: the bucket refuses (10004)`);
      const out = (await real.apply(t, args)) as Json;
      if (op === "put" && out !== null) uploads.set(String(args[0]), hub.t);
      if (op === "head" && out !== null) return clocked(out);
      return op === "list" ? { ...out, objects: out.objects.map(clocked), truncated: out.truncated, cursor: out.cursor } : out;
    };
  },
});

/** Gives every test around here a new hub: one that keeps its files itself, or one with a bucket beside that storage. */
export function useOwnHub(storage: "do" | "r2" = "do"): void {
  beforeEach(async () => {
    hub.t = Date.UTC(2027, 0, 5, 9);
    setClock(() => hub.t);
    deploy(storage);
    vars.BUCKET = door;
    hub.dep = await bootstrap("none");
    await advance(1500); // the maintenance sets its times
  });
  afterEach(async () => {
    hub.refuse = () => false;
    silence.until = 0;
    hub.files.clear();
    uploads.clear();
    vars.BLOBS = BLOBS;
    vars.LUNAFOLD_PLAN = "paid";
    deploy("do");
    setBlobStoreForTests(null);
    setClock(null);
    await reset();
  });
}

export const deploy = (storage: "do" | "r2" | "s3") => void (vars.LUNAFOLD_STORAGE = storage);
export const refuseAll = () => void (hub.refuse = () => true);
export const accept = () => void (hub.refuse = () => false);

export const own = new OwnStore(BLOBS!, true);
/** The bucket as the Worker of a hub without own storage has it: a caller waits for it as long as it takes. */
export function plainBucket(): BlobStore {
  vars.BLOBS = undefined;
  try {
    return blobStore(env);
  } finally {
    vars.BLOBS = BLOBS;
  }
}
/** The same store, but for these calls. */
export const but = <T extends object>(store: T, calls: Partial<T>): T => Object.assign(Object.create(store) as T, calls);
export const inOwn = async (p: Piece) => (await own.head(blobKey(p.sha))) !== null;
export const inBucket = async (p: Piece) => (await REAL.head(blobKey(p.sha))) !== null;
export const bucketKeys = async (prefix = "") => (await REAL.list({ prefix })).objects.map((o) => o.key);
export const dropFromBucket = (p: Piece) => REAL.delete(blobKey(p.sha));

export const stub = () => env.CONTROL.getByName("control");
export const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), async (c: Control) => fn((c as unknown as { app: App }).app));
export const meta = (k: string) => withApp((app) => app.db.getMeta<Json>(k));
export const laptop = () => ({ token: hub.dep.laptop.token });
export const status = async () => ok(call("GET", "/v1/status", laptop()));
export const cleanupWarnings = async () => ((await status()).warnings as Json[]).filter((w) => w.code === "cleanup_failing");

export async function advance(ms: number): Promise<void> {
  hub.t += ms;
  await runDurableObjectAlarm(stub());
}

/** Steps of the maintenance until `done`. */
export async function until(done: () => Promise<boolean>, steps = 60): Promise<void> {
  for (let i = 0; !(await done()); i++) {
    if (i === steps) throw new Error(`not done after ${steps} steps: ${JSON.stringify([await meta("home"), await meta("move"), await meta("maint")])}`);
    await advance(1500);
  }
}
/** The record says that the bucket has everything. */
export const moved = async () => (await meta("home")) === "bucket";

/** Another version of the Worker, or an object that slept: `Control` starts again. */
export const restart = () => evictDurableObject(stub());
/** `Control` runs the deploy with this storage from now on, whatever the Workers run: a busy one keeps the old version for minutes. */
export const controlRuns = (storage: "do" | "r2") =>
  runInDurableObject(stub(), async (c: Control, state) => {
    const app = new App(state, Object.assign({}, ...Object.keys(env).map((k) => ({ [k]: (env as Json)[k] })), { LUNAFOLD_STORAGE: storage }) as Env);
    await app.init();
    (c as unknown as { app: App }).app = app;
  });

/** Calls to the objects of the own storage about this piece go through `around`, until the function it returns is called. */
export function between(p: Piece, method: "read" | "write" | "keep" | "remove", around: (send: () => Promise<unknown>) => Promise<unknown>): () => void {
  const objects = vars.BLOBS!;
  const about = (keys: unknown) => (keys as (string | { key: string })[]).some((k) => (typeof k === "string" ? k : k.key) === blobKey(p.sha));
  const getByName = (n: string) =>
    new Proxy(objects.getByName(n), {
      get: (_s, m: string) => (...args: unknown[]) => {
        const send = () => (objects.getByName(n) as unknown as Record<string, (...a: unknown[]) => Promise<unknown>>)[m]!(...args);
        return m === method && about(args[0]) ? around(send) : send();
      },
    });
  (vars as { BLOBS: unknown }).BLOBS = { getByName };
  return () => void (vars.BLOBS = objects);
}

/**
 * Puts the hub on the Free plan, with this share of its own day's rows used, or of its requests (D-1126). From here on it counts exactly,
 * until it sleeps: it is like one that has saved its count since it woke up.
 */
export async function spend(percent: number, what: "used" | "requests" = "used"): Promise<void> {
  if (vars.LUNAFOLD_PLAN !== "free") {
    vars.LUNAFOLD_PLAN = "free";
    await restart();
  }
  const day = ownDay(what === "used" ? FREE_PLAN_DEFAULTS.doRowsWrittenPerDay : FREE_PLAN_DEFAULTS.doRequestsPerDay);
  // Its first save comes at a random point (RowQuota.load). From here on a test can count each row.
  await withApp((app) => (app.quota.percent(hub.t), void Object.assign(app.quota, { [what]: (percent * day) / 100, woken: null, unsaved: 0 })));
}
/** What the hub counted today. */
export const used = () => withApp((app) => ({ ...(app.quota as unknown as { used: number; requests: number }) })).then((q) => ({ rows: q.used, requests: Math.round(q.requests) }));

let seed = 1;
/** Bytes that no other piece has; with `shard`, a piece that lies in this object of the own storage. */
export async function piece(size: number, shard?: number): Promise<Piece> {
  const bytes = new Uint8Array(size);
  let x = (seed += 7919);
  for (let i = 0; i < size; i++) bytes[i] = (x = (x * 1103515245 + 12345) & 0x7fffffff) >> 16;
  const sha = await sha256Hex(bytes);
  return shard === undefined || shardOf(blobKey(sha)) === shard ? { sha, bytes } : piece(size, shard);
}

export const put = (p: Piece, headers: Record<string, string> = {}) => call("PUT", `/v1/blobs/${p.sha}`, laptop(), p.bytes as Uint8Array<ArrayBuffer>, headers);

export async function upload(size: number, shard?: number): Promise<Piece> {
  const p = await piece(size, shard);
  await ok(put(p), 201);
  return p;
}

export async function change(path: string, parts: Piece[]): Promise<Json> {
  const chunks = parts.map((p) => ({ sha256: p.sha, size: p.bytes.byteLength }));
  const crc = parts.reduce((c, p) => crc32(p.bytes, c), 0);
  return { op: "put", path, base: { any: true }, kind: "file", mtimeMs: hub.t, size: chunks.reduce((n, c) => n + c.size, 0), chunks, crc32: crc32Hex(crc), exec: false, contentId: await contentIdOf(chunks) };
}

let k = 90_000;
export const nextKey = () => key(++k);
export const commit = (changes: Json[]) => call("POST", `/v1/ns/${hub.dep.space.spaceId}/commit`, laptop(), { idempotencyKey: nextKey(), changes, options: { autoParents: true } });

/** A file of new pieces with these sizes, uploaded one by one. */
export async function save(path: string, ...sizes: number[]): Promise<Piece[]> {
  const parts: Piece[] = [];
  for (const size of sizes) parts.push(await upload(size));
  await name(path, parts);
  return parts;
}

/** Commits a file of pieces that are stored. */
export async function name(path: string, parts: Piece[]): Promise<void> {
  await ok(commit([await change(path, parts)]));
  hub.files.set(path, parts);
}

/** Many small files, in batches, as a device sends them. */
export async function saveMany(count: number, nameOf: (i: number) => string): Promise<void> {
  for (let from = 0; from < count; from += DEFAULTS.blobBatchMaxCount) {
    const some = Array.from({ length: Math.min(count - from, DEFAULTS.blobBatchMaxCount) }, (_, i) => from + i);
    const parts = await Promise.all(some.map((i) => piece(200 + i)));
    const manifest = new TextEncoder().encode(JSON.stringify({ items: parts.map((p) => ({ sha256: p.sha, size: p.bytes.byteLength })) }));
    const head = new Uint8Array(4);
    new DataView(head.buffer).setUint32(0, manifest.byteLength, false);
    const { results } = await ok(call("POST", "/v1/blobs/batch", laptop(), await joined([head, manifest, ...parts.map((p) => p.bytes)]), { "Content-Type": "application/vnd.lunafold.blob-batch" }));
    expect((results as Json[]).every((r) => r.status === "stored")).toBe(true);
    await ok(commit(await Promise.all(some.map((i, n) => change(nameOf(i), [parts[n]!])))));
    some.forEach((i, n) => hub.files.set(nameOf(i), [parts[n]!]));
  }
}

const joined = async (parts: Uint8Array[]) => new Uint8Array(await new Blob(parts as Uint8Array<ArrayBuffer>[]).arrayBuffer());

async function read(path: string, range?: string): Promise<string> {
  const res = await call("GET", `/v1/ns/${hub.dep.space.spaceId}/file?path=${encodeURIComponent(path)}`, laptop(), undefined, range === undefined ? {} : { Range: range });
  expect(res.status, path).toBe(range === undefined ? 200 : 206);
  return sha256Hex(new Uint8Array(await res.arrayBuffer()));
}

let round = 0;
/**
 * Reads every file whole, or in turns one of `turns`, and the large ones each time, by a range too. A check of all their
 * pieces finds none missing.
 */
export async function readAll(turns = 1): Promise<void> {
  round += 1;
  for (const [i, [path, parts]] of [...hub.files].entries()) {
    if (i % turns !== round % turns && parts.length === 1) continue;
    const want = await joined(parts.map((p) => p.bytes));
    expect(await read(path), path).toBe(await sha256Hex(want));
    if (want.byteLength > 3 * MIB) expect(await read(path, `bytes=${MIB - 5}-${3 * MIB}`), path).toBe(await sha256Hex(want.slice(MIB - 5, 3 * MIB + 1)));
  }
  const shas = [...hub.files.values()].flat().map((p) => p.sha);
  const absent = "f".repeat(64);
  for (let i = 0; i < shas.length; i += 500) {
    const { missing } = await ok(call("POST", "/v1/blobs/missing", laptop(), { sha256s: [...shas.slice(i, i + 500), absent] }));
    expect(missing).toEqual([absent]);
  }
}
