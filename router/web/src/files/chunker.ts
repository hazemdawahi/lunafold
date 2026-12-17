import { D, type Chunk } from "../contract.ts";
import { Crc32 } from "../lib/crc32.ts";
import { sha256Hex, toHex } from "../lib/format.ts";

// One chunking profile for every writer (state.md §2.3, D-76): ≤ singleChunkMaxBytes → one chunk (empty: none),
// else fixed workerChunkBytes chunks, the last one shorter.

export interface HashedFile {
  size: number;
  chunks: Chunk[];
  crc32: string;
  contentId: string;
}

export function chunkRanges(size: number): Array<[number, number]> {
  if (size <= 0) return [];
  if (size <= D.singleChunkMaxBytes) return [[0, size]];
  const out: Array<[number, number]> = [];
  for (let start = 0; start < size; start += D.workerChunkBytes) out.push([start, Math.min(size, start + D.workerChunkBytes)]);
  return out;
}

/** SHA-256 of `"lf1\n"` + `"<sha256> <size>\n"` per chunk. */
export function contentIdOf(chunks: Chunk[]): Promise<string> {
  return sha256Hex(`lf1\n${chunks.map((c) => `${c.sha256} ${c.size}\n`).join("")}`);
}

/** Symlink content id: SHA-256 of `"lf1-link\n"` + the UTF-8 target. */
export function symlinkContentId(target: string): Promise<string> {
  return sha256Hex(`lf1-link\n${target}`);
}

export interface HashOptions {
  onProgress?: (doneBytes: number, totalBytes: number) => void;
  signal?: AbortSignal;
}

/** Reads a Blob slice by slice; hashes each chunk with WebCrypto and the whole file with CRC-32. */
export async function hashBlob(blob: Blob, opts: HashOptions = {}): Promise<HashedFile> {
  const crc = new Crc32();
  const chunks: Chunk[] = [];
  let done = 0;
  for (const [start, end] of chunkRanges(blob.size)) {
    if (opts.signal?.aborted) throw new DOMException("Aborted", "AbortError");
    const buf = await blob.slice(start, end).arrayBuffer();
    crc.update(new Uint8Array(buf));
    chunks.push({ sha256: toHex(await crypto.subtle.digest("SHA-256", buf)), size: end - start });
    done += end - start;
    opts.onProgress?.(done, blob.size);
  }
  return { size: blob.size, chunks, crc32: crc.hex(), contentId: await contentIdOf(chunks) };
}

export function hashBytes(bytes: Uint8Array): Promise<HashedFile> {
  return hashBlob(new Blob([bytes as BlobPart]));
}

/** The ETag the router gives content (state.md §2.3). */
export function etagOf(contentId: string): string {
  return `"${contentId}"`;
}
