// Blob routes' bytes (files-api.md §5). The DO authorized the call and checked budgets; this moves the bytes and
// reports what it stored or found so the DO can keep the storage estimate, daily upload bytes and touches.
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import type { BlobWrite, Uploader } from "../control/types.ts";
import type { Env } from "../env.ts";
import { isRecord } from "../lib/json.ts";
import { applySecurityHeaders, jsonResponse } from "../lib/http.ts";
import { blobKey, type BlobStore } from "../lib/store.ts";
import { readLimited } from "./bytes.ts";
import { control, unwrap } from "./rpc.ts";

export const BATCH_TYPE = "application/vnd.lunafold.blob-batch";
const SHA = /^[0-9a-f]{64}$/;

/**
 * Tells the DO which blobs the Worker stored or met, before the writer hears of it, and returns those that GC deleted
 * (state.md §2.2). Without the report nothing keeps GC off a blob that the writer met, and a deletion on its way can
 * still take one that it stored: so a report that fails fails the request, and the writer sends it again.
 */
export async function reportBlobs(env: Env, up: Uploader | null, writes: BlobWrite[]): Promise<string[]> {
  if (writes.length === 0) return [];
  // During a deploy the DO may still run the version before, which answers null.
  return (await unwrap(control(env).blobsReported(up, writes))) ?? [];
}

/** The report of an upload. A blob that GC took is not stored: the writer sends the request again. */
export async function reportStored(env: Env, up: Uploader, writes: BlobWrite[]): Promise<void> {
  const gone = await reportBlobs(env, up, writes);
  if (gone.length > 0) throw new FilesError("unavailable", "the router's cleanup removed a blob during the upload; try again");
}

const bad = (message: string, details?: Record<string, string | number>) => new FilesError("bad_request", message, details);

/** Runs `fn` over `items` with at most `limit` in flight, results in input order. */
export async function pooled<T, R>(items: readonly T[], limit: number, fn: (item: T) => Promise<R>): Promise<R[]> {
  const out = new Array<R>(items.length);
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const i = next++;
      out[i] = await fn(items[i]!);
    }
  };
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
  return out;
}

export async function blobPut(request: Request, sha256: string, length: number, up: Uploader, store: BlobStore, env: Env): Promise<Response> {
  const bytes = await readLimited(request.body, length, "chunkMaxBytes");
  if (bytes.byteLength !== length) throw bad("the body is shorter than Content-Length", { field: "Content-Length" });
  const put = await store.putBlob(sha256, bytes);
  await reportStored(env, up, [{ sha256, size: length, existed: put.existed }]);
  return jsonResponse({ sha256, size: length, existed: put.existed }, put.existed ? 200 : 201);
}

/** Splits the batch framing: 4-byte big-endian manifest length, manifest JSON, item bytes in manifest order. */
export function parseBatch(body: Uint8Array): { sha256: string; size: number; bytes: Uint8Array }[] {
  if (body.byteLength < 4) throw bad("the batch has no manifest length");
  const n = new DataView(body.buffer, body.byteOffset, body.byteLength).getUint32(0, false);
  if (4 + n > body.byteLength) throw bad("the manifest is longer than the body");
  let manifest: unknown;
  try {
    manifest = JSON.parse(new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(body.subarray(4, 4 + n)));
  } catch {
    throw bad("the manifest is not JSON", { field: "manifest" });
  }
  const items = isRecord(manifest) ? manifest["items"] : undefined;
  if (!Array.isArray(items) || items.length < 1) throw new FilesError("invalid_request", "items is required", { field: "items", reason: "required" });
  if (items.length > DEFAULTS.blobBatchMaxCount) {
    throw new FilesError("too_large", "too many items", { limitName: "blobBatchMaxCount", limit: DEFAULTS.blobBatchMaxCount, actual: items.length });
  }
  const out: { sha256: string; size: number; bytes: Uint8Array }[] = [];
  let pos = 4 + n;
  for (const it of items) {
    if (!isRecord(it) || typeof it["sha256"] !== "string" || !SHA.test(it["sha256"])) throw new FilesError("invalid_request", "bad sha256", { field: "items.sha256", reason: "format" });
    const size = it["size"];
    if (typeof size !== "number" || !Number.isSafeInteger(size) || size < 1) throw new FilesError("invalid_request", "bad size", { field: "items.size", reason: "range" });
    if (size > DEFAULTS.blobBatchItemMaxBytes) {
      throw new FilesError("too_large", "an item is too large", { limitName: "blobBatchItemMaxBytes", limit: DEFAULTS.blobBatchItemMaxBytes, actual: size });
    }
    if (pos + size > body.byteLength) throw bad("the body is shorter than the manifest says");
    out.push({ sha256: it["sha256"], size, bytes: body.subarray(pos, pos + size) });
    pos += size;
  }
  if (pos !== body.byteLength) throw bad("the body is longer than the manifest says");
  return out;
}

export async function blobBatch(request: Request, length: number, up: Uploader, store: BlobStore, env: Env): Promise<Response> {
  const type = (request.headers.get("Content-Type") ?? "").split(";")[0]!.trim().toLowerCase();
  if (type !== BATCH_TYPE) throw new FilesError("unsupported_media_type", `the batch needs Content-Type: ${BATCH_TYPE}`);
  const body = await readLimited(request.body, Math.min(length, DEFAULTS.blobBatchMaxBytes), "blobBatchMaxBytes");
  if (body.byteLength !== length) throw bad("the body is shorter than Content-Length", { field: "Content-Length" });
  const items = parseBatch(body);
  const writes: BlobWrite[] = [];
  const results = await pooled(items, 6, async (it) => {
    try {
      const put = await store.putBlob(it.sha256, it.bytes);
      writes.push({ sha256: it.sha256, size: it.size, existed: put.existed });
      return { sha256: it.sha256, status: put.existed ? "existed" : "stored" };
    } catch (err) {
      if (err instanceof FilesError && err.code === "digest_mismatch") return { sha256: it.sha256, status: "digest_mismatch" };
      throw err;
    }
  });
  await reportStored(env, up, writes);
  return jsonResponse({ results });
}

export async function blobsMissing(sha256s: string[], probe: boolean, store: BlobStore, env: Env): Promise<Response> {
  if (!probe) return jsonResponse({ missing: sha256s });
  const heads = await pooled(sha256s, 8, (s) => store.head(blobKey(s)));
  const present: BlobWrite[] = [];
  const missing = new Set<string>();
  for (const [i, h] of heads.entries()) {
    if (h === null) missing.add(sha256s[i]!);
    else present.push({ sha256: sha256s[i]!, size: h.size, existed: true });
  }
  for (const sha of await reportBlobs(env, null, present)) missing.add(sha);
  return jsonResponse({ missing: sha256s.filter((s) => missing.has(s)) });
}

/** POST /v1/blobs/batch-get: stored blobs in request order, absent ones left out, stopping before blobBatchMaxBytes. */
export async function blobBatchGet(sha256s: string[], store: BlobStore): Promise<Response> {
  const enc = new TextEncoder();
  const kept: { sha256: string; size: number; bytes: Uint8Array }[] = [];
  let used = 4 + enc.encode('{"items":[]}').byteLength;
  const window = 4;
  outer: for (let i = 0; i < sha256s.length; i += window) {
    const got = await pooled(sha256s.slice(i, i + window), window, async (s) => {
      const g = await store.get(blobKey(s));
      return g === null ? null : { sha256: s, bytes: new Uint8Array(await new Response(g.body).arrayBuffer()) };
    });
    for (const g of got) {
      if (g === null) continue;
      const item = enc.encode(JSON.stringify({ sha256: g.sha256, size: g.bytes.byteLength })).byteLength + (kept.length > 0 ? 1 : 0);
      if (used + item + g.bytes.byteLength > DEFAULTS.blobBatchMaxBytes) break outer;
      used += item + g.bytes.byteLength;
      kept.push({ sha256: g.sha256, size: g.bytes.byteLength, bytes: g.bytes });
    }
  }
  const manifest = enc.encode(JSON.stringify({ items: kept.map((k) => ({ sha256: k.sha256, size: k.size })) }));
  const out = new Uint8Array(4 + manifest.byteLength + kept.reduce((n, k) => n + k.size, 0));
  new DataView(out.buffer).setUint32(0, manifest.byteLength, false);
  out.set(manifest, 4);
  let off = 4 + manifest.byteLength;
  for (const k of kept) {
    out.set(k.bytes, off);
    off += k.size;
  }
  const headers = new Headers({ "Content-Type": BATCH_TYPE });
  applySecurityHeaders(headers, { userContent: true });
  return new Response(out, { status: 200, headers });
}
