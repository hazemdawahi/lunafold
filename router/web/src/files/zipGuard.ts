import { D } from "../contract.ts";
import { formatBytes } from "../lib/format.ts";

// Pre-check of a spreadsheet's ZIP container before SheetJS opens it (auth.md §9 "decompressed-size cap"):
// sums the uncompressed sizes in the central directory without inflating anything.

export interface ZipSummary {
  entries: number;
  uncompressedBytes: number;
}

export class SheetRefused extends Error {
  constructor(
    message: string,
    readonly reason: "too_large" | "too_many_entries" | "decompressed_too_large" | "not_zip",
  ) {
    super(message);
    this.name = "SheetRefused";
  }
}

const EOCD = 0x06054b50;
const CEN = 0x02014b50;

export function isZip(bytes: Uint8Array): boolean {
  return bytes.length >= 4 && bytes[0] === 0x50 && bytes[1] === 0x4b && bytes[2] === 0x03 && bytes[3] === 0x04;
}

export function summarizeZip(bytes: Uint8Array): ZipSummary {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  let eocd = -1;
  for (let i = bytes.length - 22; i >= Math.max(0, bytes.length - 22 - 65535); i--) {
    if (view.getUint32(i, true) === EOCD) {
      eocd = i;
      break;
    }
  }
  if (eocd < 0) throw new SheetRefused("Not a valid spreadsheet file", "not_zip");
  let entries = view.getUint16(eocd + 10, true);
  let offset = view.getUint32(eocd + 16, true);
  // ZIP64 end-of-central-directory locator just before the EOCD.
  if ((entries === 0xffff || offset === 0xffffffff) && eocd >= 20 && view.getUint32(eocd - 20, true) === 0x07064b50) {
    const z64 = Number(view.getBigUint64(eocd - 12, true));
    if (z64 + 56 <= bytes.length && view.getUint32(z64, true) === 0x06064b50) {
      entries = Number(view.getBigUint64(z64 + 32, true));
      offset = Number(view.getBigUint64(z64 + 48, true));
    }
  }
  if (entries > D.sheetZipEntriesMax) throw new SheetRefused("The spreadsheet has too many parts to open here", "too_many_entries");
  let total = 0;
  let p = offset;
  for (let i = 0; i < entries; i++) {
    if (p + 46 > bytes.length || view.getUint32(p, true) !== CEN) throw new SheetRefused("Not a valid spreadsheet file", "not_zip");
    let size = view.getUint32(p + 24, true);
    const nameLen = view.getUint16(p + 28, true);
    const extraLen = view.getUint16(p + 30, true);
    const commentLen = view.getUint16(p + 32, true);
    if (size === 0xffffffff) {
      // ZIP64 extended information extra field (id 0x0001): the uncompressed size comes first.
      let q = p + 46 + nameLen;
      const end = q + extraLen;
      while (q + 4 <= end) {
        const id = view.getUint16(q, true);
        const len = view.getUint16(q + 2, true);
        if (id === 0x0001 && len >= 8) {
          size = Number(view.getBigUint64(q + 4, true));
          break;
        }
        q += 4 + len;
      }
    }
    total += size;
    if (total > D.sheetDecompressedMaxBytes) throw new SheetRefused("The spreadsheet is too large to open here", "decompressed_too_large");
    p += 46 + nameLen + extraLen + commentLen;
  }
  return { entries, uncompressedBytes: total };
}

/** Throws SheetRefused when the input breaks a cap; ZIP-based formats are checked part by part. */
export function checkSheetInput(bytes: Uint8Array): void {
  if (bytes.length > D.sheetInputMaxBytes) throw new SheetRefused(`The spreadsheet is larger than ${formatBytes(D.sheetInputMaxBytes)}; download it instead`, "too_large");
  if (isZip(bytes)) summarizeZip(bytes);
}
