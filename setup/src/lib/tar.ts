// Reads the one file out of a release archive (`.tar.gz` holding `lunafold`, architecture.md §4.2). Only what the
// release job produces is accepted: ustar entries, one regular file, optional `./` directory entries.
import { gunzipSync } from "node:zlib";
import { SetupError } from "../errors.ts";

const BLOCK = 512;

function field(h: Uint8Array, start: number, len: number): string {
  const bytes = h.subarray(start, start + len);
  const end = bytes.indexOf(0);
  return new TextDecoder().decode(end >= 0 ? bytes.subarray(0, end) : bytes);
}

function octal(h: Uint8Array, start: number, len: number): number {
  const s = field(h, start, len).trim();
  if (!/^[0-7]*$/.test(s)) throw new SetupError("archive_invalid", "Archive header has a bad number.");
  return s === "" ? 0 : parseInt(s, 8);
}

function checksumOk(h: Uint8Array): boolean {
  let sum = 0;
  for (let i = 0; i < BLOCK; i++) sum += i >= 148 && i < 156 ? 32 : (h[i] ?? 0);
  return sum === octal(h, 148, 8);
}

export function extractSingleFile(gz: Uint8Array, wanted: string, maxBytes: number): Uint8Array {
  let tar: Uint8Array;
  try {
    tar = new Uint8Array(gunzipSync(gz, { maxOutputLength: maxBytes + 64 * BLOCK }));
  } catch {
    throw new SetupError("archive_invalid", "The release archive is not a valid gzip file.");
  }
  let found: Uint8Array | null = null;
  for (let off = 0; off + BLOCK <= tar.length; ) {
    const h = tar.subarray(off, off + BLOCK);
    if (h.every((b) => b === 0)) break;
    if (!checksumOk(h)) throw new SetupError("archive_invalid", "Archive header checksum mismatch.");
    const prefix = field(h, 345, 155);
    const name = (prefix ? `${prefix}/` : "") + field(h, 0, 100);
    const type = String.fromCharCode(h[156] ?? 0);
    const size = octal(h, 124, 12);
    const dataStart = off + BLOCK;
    const clean = name.replace(/^\.\//, "").replace(/\/$/, "");
    if (type === "5") {
      if (clean !== "" && clean !== ".") throw new SetupError("archive_invalid", `Unexpected directory ${name} in archive.`);
    } else if (type === "0" || type === "\0") {
      if (clean !== wanted || found !== null) throw new SetupError("archive_invalid", `Unexpected file ${name} in archive.`);
      if (size > maxBytes || dataStart + size > tar.length) throw new SetupError("archive_invalid", "Archive entry too large.");
      found = tar.slice(dataStart, dataStart + size);
    } else {
      throw new SetupError("archive_invalid", `Unexpected entry type "${type}" in archive.`);
    }
    off = dataStart + Math.ceil(size / BLOCK) * BLOCK;
  }
  if (found === null) throw new SetupError("archive_invalid", `The archive does not contain ${wanted}.`);
  return found;
}
