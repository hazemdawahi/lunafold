// Byte plumbing for Worker responses: bounded body reads, one-range parsing (RFC 9110 §14), entity-tag checks and
// chunk streaming with bounded prefetch (files-api.md §9.1 `downloadPrefetchChunks`).
import type { Chunk } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { blobKey, type BlobStore } from "../lib/store.ts";

export async function readLimited(body: ReadableStream<Uint8Array> | null, max: number, limitName: string): Promise<Uint8Array<ArrayBuffer>> {
  if (body === null) return new Uint8Array(0);
  const reader = body.getReader();
  const parts: Uint8Array[] = [];
  let total = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    total += value.byteLength;
    if (total > max) {
      await reader.cancel().catch(() => undefined);
      throw new FilesError("too_large", "the request body is too large", { limitName, limit: max });
    }
    parts.push(value);
  }
  const out = new Uint8Array(total);
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.byteLength;
  }
  return out;
}

export interface ByteRange {
  offset: number;
  length: number;
}

/** One `bytes=` range; null when absent, malformed or several ranges (→ full body); "unsatisfiable" → 416. */
export function parseRange(header: string | null, size: number): ByteRange | null | "unsatisfiable" {
  if (header === null) return null;
  const m = /^bytes=(\d*)-(\d*)$/.exec(header.trim());
  if (m === null) return null;
  const a = m[1]!;
  const b = m[2]!;
  if (a === "" && b === "") return null;
  if (a === "") {
    const n = Number(b);
    if (n === 0 || size === 0) return "unsatisfiable";
    const length = Math.min(n, size);
    return { offset: size - length, length };
  }
  const start = Number(a);
  const end = b === "" ? size - 1 : Math.min(Number(b), size - 1);
  if (b !== "" && Number(b) < start) return null;
  if (start >= size) return "unsatisfiable";
  return { offset: start, length: end - start + 1 };
}

const tagsOf = (header: string) => header.split(",").map((t) => t.trim());
const weak = (t: string) => (t.startsWith("W/") ? t.slice(2) : t);

/** `If-None-Match` (weak comparison). */
export function noneMatch(header: string | null, etag: string): boolean {
  if (header === null) return false;
  return tagsOf(header).some((t) => t === "*" || weak(t) === weak(etag));
}

/** `If-Match` fails (strong comparison) → 412. */
export function matchFails(header: string | null, etag: string): boolean {
  if (header === null) return false;
  return !tagsOf(header).some((t) => t === "*" || (!t.startsWith("W/") && t === etag));
}

/** `If-Range`: an entity tag must match strongly; a date must equal Last-Modified. */
export function rangeStillValid(header: string | null, etag: string, lastModified: string): boolean {
  if (header === null) return true;
  const v = header.trim();
  if (v.startsWith('"') || v.startsWith("W/")) return v === etag;
  return v === lastModified;
}

/** A piece of a response body: literal bytes or (part of) a stored blob. */
export type Part = { bytes: Uint8Array } | { sha256: string; offset: number; length: number; whole: boolean };

/** The chunk pieces covering [offset, offset + length) of a file. */
export function chunkParts(chunks: readonly Chunk[], offset: number, length: number): Part[] {
  const parts: Part[] = [];
  let pos = 0;
  for (const c of chunks) {
    const from = Math.max(offset, pos);
    const to = Math.min(offset + length, pos + c.size);
    if (from < to) parts.push({ sha256: c.sha256, offset: from - pos, length: to - from, whole: from === pos && to === pos + c.size });
    pos += c.size;
  }
  return parts;
}

export const partsLength = (parts: readonly Part[]) => parts.reduce((n, p) => n + ("bytes" in p ? p.bytes.byteLength : p.length), 0);

/**
 * Streams the parts with an exact length; at most `prefetch` blob reads are in flight. A missing or short blob aborts
 * the stream (connection reset after headers) and is logged as `blob_missing`.
 */
export function streamParts(parts: Part[], store: BlobStore, prefetch: number, waitUntil: (p: Promise<unknown>) => void): ReadableStream<Uint8Array> {
  const { readable, writable } = new FixedLengthStream(partsLength(parts));
  const writer = writable.getWriter();
  waitUntil(
    writeParts(parts, store, prefetch, writer).catch(async (err: unknown) => {
      console.error(JSON.stringify({ level: "error", msg: "blob_missing", error: String((err as Error)?.message ?? err) }));
      await writer.abort(err).catch(() => undefined);
    }),
  );
  return readable;
}

async function writeParts(parts: Part[], store: BlobStore, prefetch: number, writer: WritableStreamDefaultWriter<Uint8Array>): Promise<void> {
  const blobAt = parts.flatMap((p, i) => ("sha256" in p ? [i] : []));
  const started = new Map<number, Promise<{ body: ReadableStream<Uint8Array>; size: number } | null>>();
  let next = 0;
  const startMore = () => {
    while (next < blobAt.length && started.size < Math.max(1, prefetch)) {
      const i = blobAt[next++]!;
      const p = parts[i] as Extract<Part, { sha256: string }>;
      started.set(i, store.get(blobKey(p.sha256), p.whole ? undefined : { offset: p.offset, length: p.length }));
    }
  };
  try {
    startMore();
    for (const [i, p] of parts.entries()) {
      if ("bytes" in p) {
        if (p.bytes.byteLength > 0) await writer.write(p.bytes);
        continue;
      }
      const got = await started.get(i)!;
      started.delete(i);
      startMore();
      if (got === null) throw new FilesError("blob_missing", "a chunk is not stored", { sha256: p.sha256 });
      let n = 0;
      const reader = got.body.getReader();
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        n += value.byteLength;
        if (n > p.length) throw new FilesError("blob_missing", "a chunk is longer than recorded", { sha256: p.sha256 });
        await writer.write(value);
      }
      if (n !== p.length) throw new FilesError("blob_missing", "a chunk is shorter than recorded", { sha256: p.sha256 });
    }
    await writer.close();
  } finally {
    for (const pending of started.values()) void pending.then((g) => g?.body.cancel()).catch(() => undefined);
  }
}
