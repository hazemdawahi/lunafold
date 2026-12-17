// GET /v1/ns/{ns}/zip (files-api.md §9.2): a stored (method 0) PKZIP whose exact length is known before the first
// byte: CRC-32 from Entry.crc32, UTF-8 names, DOS time plus the 0x5455 extended timestamp, Unix modes, ZIP64 on demand.
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { crc32 } from "../../../contracts/ts/src/files-service.ts";
import type { ZipItem } from "../control/types.ts";
import { now } from "../lib/clock.ts";
import { applySecurityHeaders, contentDisposition } from "../lib/http.ts";
import type { BlobStore } from "../lib/store.ts";
import { partsLength, streamParts, type Part } from "./bytes.ts";

const MAX32 = 0xffffffff;
const MAX16 = 0xffff;
const UT_EXTRA = 9; // 0x5455: id, size, flags, mtime
export const SYMLINK_LIST_NAME = "LUNAFOLD-SYMLINKS.txt";

const MODE = { exec: 0o100755, file: 0o100644, dir: 0o40755, symlink: 0o120777 } as const;

interface ZipEntry {
  name: Uint8Array;
  size: number;
  crc: number;
  mode: number;
  mtimeMs: number;
  data: Part[];
  offset: number;
  zip64Size: boolean;
}

const enc = new TextEncoder();

export function dosDateTime(ms: number): { time: number; date: number } {
  const d = new Date(ms);
  const y = d.getUTCFullYear();
  if (!Number.isFinite(ms) || y < 1980) return { time: 0, date: (1 << 5) | 1 };
  if (y > 2107) return { time: (23 << 11) | (59 << 5) | 29, date: (127 << 9) | (12 << 5) | 31 };
  return {
    time: (d.getUTCHours() << 11) | (d.getUTCMinutes() << 5) | Math.floor(d.getUTCSeconds() / 2),
    date: ((y - 1980) << 9) | ((d.getUTCMonth() + 1) << 5) | d.getUTCDate(),
  };
}

const unixSeconds = (ms: number) => Math.max(-0x80000000, Math.min(0x7fffffff, Math.floor(ms / 1000)));

class Writer {
  readonly bytes: Uint8Array;
  private readonly view: DataView;
  private pos = 0;
  constructor(size: number) {
    this.bytes = new Uint8Array(size);
    this.view = new DataView(this.bytes.buffer);
  }
  u16(v: number): this {
    this.view.setUint16(this.pos, v, true);
    this.pos += 2;
    return this;
  }
  u32(v: number): this {
    this.view.setUint32(this.pos, v >>> 0, true);
    this.pos += 4;
    return this;
  }
  i32(v: number): this {
    this.view.setInt32(this.pos, v, true);
    this.pos += 4;
    return this;
  }
  u64(v: number): this {
    this.view.setBigUint64(this.pos, BigInt(v), true);
    this.pos += 8;
    return this;
  }
  raw(b: Uint8Array): this {
    this.bytes.set(b, this.pos);
    this.pos += b.byteLength;
    return this;
  }
}

function entriesOf(items: ZipItem[], symlinksListed: { path: string; target: string }[]): ZipEntry[] {
  const out: ZipEntry[] = [];
  const literal = (name: string, content: Uint8Array, mode: number, mtimeMs: number) =>
    out.push({ name: enc.encode(name), size: content.byteLength, crc: crc32(content), mode, mtimeMs, data: [{ bytes: content }], offset: 0, zip64Size: false });
  if (symlinksListed.length > 0) {
    const text = enc.encode(symlinksListed.map((s) => `${s.path} -> ${s.target}\n`).join(""));
    literal(SYMLINK_LIST_NAME, text, MODE.file, now());
  }
  for (const it of items) {
    if (it.kind === "symlink") {
      literal(it.name, enc.encode(it.target ?? ""), MODE.symlink, it.mtimeMs);
      continue;
    }
    const dir = it.kind === "dir";
    out.push({
      name: enc.encode(it.name),
      size: dir ? 0 : it.size,
      crc: dir ? 0 : parseInt(it.crc32 || "0", 16) >>> 0,
      mode: dir ? MODE.dir : it.exec ? MODE.exec : MODE.file,
      mtimeMs: it.mtimeMs,
      data: dir ? [] : it.chunks.map((c) => ({ sha256: c.sha256, offset: 0, length: c.size, whole: true })),
      offset: 0,
      zip64Size: false,
    });
  }
  return out;
}

function localHeader(e: ZipEntry): Uint8Array {
  const extra = UT_EXTRA + (e.zip64Size ? 20 : 0);
  const { time, date } = dosDateTime(e.mtimeMs);
  const w = new Writer(30 + e.name.byteLength + extra)
    .u32(0x04034b50)
    .u16(e.zip64Size ? 45 : 10)
    .u16(0x0800)
    .u16(0)
    .u16(time)
    .u16(date)
    .u32(e.crc)
    .u32(e.zip64Size ? MAX32 : e.size)
    .u32(e.zip64Size ? MAX32 : e.size)
    .u16(e.name.byteLength)
    .u16(extra)
    .raw(e.name);
  if (e.zip64Size) w.u16(0x0001).u16(16).u64(e.size).u64(e.size);
  w.u16(0x5455).u16(5).raw(Uint8Array.of(1)).i32(unixSeconds(e.mtimeMs));
  return w.bytes;
}

function centralHeader(e: ZipEntry): Uint8Array {
  const bigOffset = e.offset >= MAX32;
  const z64 = (e.zip64Size ? 2 : 0) + (bigOffset ? 1 : 0);
  const extra = UT_EXTRA + (z64 > 0 ? 4 + 8 * z64 : 0);
  const { time, date } = dosDateTime(e.mtimeMs);
  const w = new Writer(46 + e.name.byteLength + extra)
    .u32(0x02014b50)
    .u16((3 << 8) | 45)
    .u16(z64 > 0 ? 45 : 10)
    .u16(0x0800)
    .u16(0)
    .u16(time)
    .u16(date)
    .u32(e.crc)
    .u32(e.zip64Size ? MAX32 : e.size)
    .u32(e.zip64Size ? MAX32 : e.size)
    .u16(e.name.byteLength)
    .u16(extra)
    .u16(0)
    .u16(0)
    .u16(0)
    .u32((e.mode << 16) >>> 0)
    .u32(bigOffset ? MAX32 : e.offset)
    .raw(e.name);
  if (z64 > 0) {
    w.u16(0x0001).u16(8 * z64);
    if (e.zip64Size) w.u64(e.size).u64(e.size);
    if (bigOffset) w.u64(e.offset);
  }
  w.u16(0x5455).u16(5).raw(Uint8Array.of(1)).i32(unixSeconds(e.mtimeMs));
  return w.bytes;
}

function endRecords(count: number, cdOffset: number, cdSize: number, zip64: boolean): Uint8Array {
  const parts: Uint8Array[] = [];
  if (zip64) {
    const eocd64At = cdOffset + cdSize;
    parts.push(
      new Writer(56).u32(0x06064b50).u64(44).u16((3 << 8) | 45).u16(45).u32(0).u32(0).u64(count).u64(count).u64(cdSize).u64(cdOffset).bytes,
      new Writer(20).u32(0x07064b50).u32(0).u64(eocd64At).u32(1).bytes,
    );
  }
  parts.push(
    new Writer(22)
      .u32(0x06054b50)
      .u16(0)
      .u16(0)
      .u16(Math.min(count, MAX16))
      .u16(Math.min(count, MAX16))
      .u32(Math.min(cdSize, MAX32))
      .u32(Math.min(cdOffset, MAX32))
      .u16(0).bytes,
  );
  const out = new Uint8Array(parts.reduce((n, p) => n + p.byteLength, 0));
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.byteLength;
  }
  return out;
}

/** The whole archive as parts (headers as bytes, file data as blob reads) in order. */
export function zipParts(items: ZipItem[], symlinksListed: { path: string; target: string }[]): Part[] {
  const entries = entriesOf(items, symlinksListed);
  const parts: Part[] = [];
  let offset = 0;
  for (const e of entries) {
    e.offset = offset;
    e.zip64Size = e.size >= MAX32;
    const header = localHeader(e);
    parts.push({ bytes: header }, ...e.data);
    offset += header.byteLength + e.size;
  }
  const cdOffset = offset;
  const central = entries.map(centralHeader);
  const cdSize = central.reduce((n, c) => n + c.byteLength, 0);
  for (const c of central) parts.push({ bytes: c });
  const zip64 = entries.length >= MAX16 || cdOffset >= MAX32 || cdSize >= MAX32 || entries.some((e) => e.zip64Size);
  parts.push({ bytes: endRecords(entries.length, cdOffset, cdSize, zip64) });
  return parts;
}

/** Names come from the query string: no separators or control characters in the download name. */
export function zipFileName(name: string): string {
  const clean = Array.from(name.replace(/[\u0000-\u001f\u007f/\\]/g, "_")).slice(0, 200).join("").trim();
  return `${clean || "files"}.zip`;
}

export function zipResponse(
  request: Request,
  plan: { name: string; items: ZipItem[]; symlinksListed: { path: string; target: string }[] },
  store: BlobStore,
  waitUntil: (p: Promise<unknown>) => void,
): Response {
  const parts = zipParts(plan.items, plan.symlinksListed);
  const headers = new Headers({
    "Content-Type": "application/zip",
    "Content-Disposition": contentDisposition("attachment", zipFileName(plan.name)),
    "Accept-Ranges": "none",
  });
  applySecurityHeaders(headers, { userContent: true });
  if (request.method === "HEAD") {
    headers.set("Content-Length", String(partsLength(parts)));
    return new Response(null, { status: 200, headers });
  }
  return new Response(streamParts(parts, store, DEFAULTS.downloadPrefetchChunks, waitUntil), { status: 200, headers });
}
