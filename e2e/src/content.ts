// What a commit says of a file's bytes, for whoever sends one by hand: its chunks, its content id and its CRC. It imports nothing of the
// harness, so a script that node runs as it is can use it too (machine/test/router/fixture.ts).
import { createHash } from "node:crypto";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";

const sha256 = (b: Buffer | string): string => createHash("sha256").update(b).digest("hex");

// ---- Content ids (state.md §2.3: one chunk up to singleChunkMaxBytes, else fixed workerChunkBytes chunks) ----

export interface Chunk {
  sha256: string;
  size: number;
}

export function chunkSize(size: number): number {
  return size <= DEFAULTS.singleChunkMaxBytes ? Math.max(size, 1) : DEFAULTS.workerChunkBytes;
}

export function chunksOfBytes(b: Buffer): Chunk[] {
  const out: Chunk[] = [];
  const n = chunkSize(b.length);
  for (let off = 0; off < b.length; off += n) {
    const part = b.subarray(off, Math.min(off + n, b.length));
    out.push({ sha256: sha256(part), size: part.length });
  }
  return out;
}

export function contentIdOfChunks(chunks: Chunk[]): string {
  return sha256(`lf1\n${chunks.map((c) => `${c.sha256} ${c.size}\n`).join("")}`);
}

const CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();

export function crc32Hex(b: Buffer): string {
  let c = 0xffffffff;
  for (const x of b) c = (CRC_TABLE[(c ^ x) & 0xff] as number) ^ (c >>> 8);
  return ((c ^ 0xffffffff) >>> 0).toString(16).padStart(8, "0");
}
