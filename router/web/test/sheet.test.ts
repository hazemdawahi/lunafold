import { describe, expect, it } from "vitest";
import { utils, write } from "xlsx";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { columnName, isNumber, parseSheet, type WorkerLike } from "../src/files/sheet.ts";
import type { SheetRequest, SheetResult } from "../src/files/sheetTypes.ts";
import { checkSheetInput, SheetRefused, summarizeZip } from "../src/files/zipGuard.ts";

// Spreadsheet preview caps (auth.md §9, SEC-19): ZIP pre-check, worker timeout, text-only cells.

interface ZipEntry {
  name: string;
  size: number;
  zip64?: boolean;
}

/** A ZIP container with a central directory that declares the given uncompressed sizes (no data needed). */
function makeZip(entries: ZipEntry[], declaredCount = entries.length): Uint8Array {
  const enc = new TextEncoder();
  const parts: number[] = [0x50, 0x4b, 0x03, 0x04, ...new Array<number>(26).fill(0)];
  const cdStart = parts.length;
  for (const e of entries) {
    const name = enc.encode(e.name);
    const extra = e.zip64 ? 12 : 0;
    const h = new DataView(new ArrayBuffer(46));
    h.setUint32(0, 0x02014b50, true);
    h.setUint32(24, e.zip64 ? 0xffffffff : e.size, true);
    h.setUint16(28, name.length, true);
    h.setUint16(30, extra, true);
    parts.push(...new Uint8Array(h.buffer), ...name);
    if (e.zip64) {
      const x = new DataView(new ArrayBuffer(12));
      x.setUint16(0, 0x0001, true);
      x.setUint16(2, 8, true);
      x.setBigUint64(4, BigInt(e.size), true);
      parts.push(...new Uint8Array(x.buffer));
    }
  }
  const eocd = new DataView(new ArrayBuffer(22));
  eocd.setUint32(0, 0x06054b50, true);
  eocd.setUint16(8, declaredCount, true);
  eocd.setUint16(10, declaredCount, true);
  eocd.setUint32(12, parts.length - cdStart, true);
  eocd.setUint32(16, cdStart, true);
  parts.push(...new Uint8Array(eocd.buffer));
  return new Uint8Array(parts);
}

describe("ZIP pre-check", () => {
  it("sums the declared uncompressed sizes", () => {
    expect(summarizeZip(makeZip([{ name: "a.xml", size: 10 }, { name: "b.xml", size: 20 }]))).toEqual({ entries: 2, uncompressedBytes: 30 });
  });

  it("refuses zip bombs, too many parts, ZIP64 giants and junk", () => {
    const refused = (bytes: Uint8Array) => {
      try {
        checkSheetInput(bytes);
        return null;
      } catch (e) {
        return e instanceof SheetRefused ? e.reason : "other";
      }
    };
    expect(refused(makeZip([{ name: "x", size: DEFAULTS.sheetDecompressedMaxBytes }, { name: "y", size: 1 }]))).toBe("decompressed_too_large");
    expect(refused(makeZip([{ name: "x", size: DEFAULTS.sheetDecompressedMaxBytes }]))).toBeNull();
    expect(refused(makeZip([{ name: "x", size: 300 * 1024 * 1024, zip64: true }]))).toBe("decompressed_too_large");
    expect(refused(makeZip([], DEFAULTS.sheetZipEntriesMax + 1))).toBe("too_many_entries");
    expect(refused(new Uint8Array([0x50, 0x4b, 0x03, 0x04, 1, 2, 3]))).toBe("not_zip");
    expect(refused(makeZip([{ name: "x", size: 1 }], 3))).toBe("not_zip");
    expect(refused(new TextEncoder().encode("a,b\n1,2\n"))).toBeNull(); // CSV-like input: no ZIP to check
  });

  it("takes its caps from the config.md §9 sheet* names", () => {
    const reason = (bytes: Uint8Array) => {
      try {
        checkSheetInput(bytes);
        return null;
      } catch (e) {
        return e instanceof SheetRefused ? e.reason : "other";
      }
    };
    expect(reason(new Uint8Array(DEFAULTS.sheetInputMaxBytes))).toBeNull();
    expect(reason(new Uint8Array(DEFAULTS.sheetInputMaxBytes + 1))).toBe("too_large");
    // The caps are read from DEFAULTS when a file is checked, not copied into numbers of the page's own.
    const d = DEFAULTS as { -readonly [K in keyof typeof DEFAULTS]: (typeof DEFAULTS)[K] };
    const saved = { ...d };
    try {
      Object.assign(d, { sheetInputMaxBytes: 4096, sheetZipEntriesMax: 1, sheetDecompressedMaxBytes: 10 });
      expect(reason(new Uint8Array(4097))).toBe("too_large");
      expect(reason(makeZip([{ name: "a", size: 1 }, { name: "b", size: 1 }]))).toBe("too_many_entries");
      expect(reason(makeZip([{ name: "a", size: 11 }]))).toBe("decompressed_too_large");
      expect(reason(makeZip([{ name: "a", size: 10 }]))).toBeNull();
    } finally {
      Object.assign(d, saved);
    }
  });
});

class FakeWorker implements WorkerLike {
  posted: Array<{ msg: SheetRequest; transfer: Transferable[] }> = [];
  terminated = false;
  onmessage: ((e: MessageEvent<SheetResult>) => void) | null = null;
  onerror: ((e: unknown) => void) | null = null;
  postMessage(msg: unknown, transfer: Transferable[]): void {
    this.posted.push({ msg: msg as SheetRequest, transfer });
  }
  terminate(): void {
    this.terminated = true;
  }
  reply(r: SheetResult): void {
    this.onmessage?.({ data: r } as MessageEvent<SheetResult>);
  }
}

describe("what a cell and a column are called", () => {
  it("names the columns as a spreadsheet does", () => {
    expect([0, 25, 26, 51, 52, 701, 702].map(columnName)).toEqual(["A", "Z", "AA", "AZ", "BA", "ZZ", "AAA"]);
  });

  it("tells a number, which stands at the right of its cell, from text with digits in it", () => {
    const numbers = ["0", "25.39", "-3 %", "+7", "1,200.50", "1.200,50", "1 200 000", "1'200", "$12", "12 €", "(40)", "0041791234567"];
    expect(numbers.filter((n) => !isNumber(n))).toEqual([]);
    const text = ["", " ", "Q1", "12 B", "2026-01-05", "10:30", "1.2.3", "+41 79 123 45 67", "1,2,3", "-", "%", "<b>1</b>", "1\u202e2"];
    expect(text.filter(isNumber)).toEqual([]);
  });
});

describe("parseSheet", () => {
  const bytes = makeZip([{ name: "a", size: 1 }]);

  it("sends a copy with the row and column caps and ends the worker after the answer", async () => {
    const w = new FakeWorker();
    const p = parseSheet(bytes, () => w);
    expect(w.posted[0]!.msg).toMatchObject({ maxRows: DEFAULTS.sheetRowsMax, maxCols: DEFAULTS.sheetColumnsMax });
    expect(w.posted[0]!.transfer[0]).not.toBe(bytes.buffer);
    w.reply({ ok: true, sheets: [{ name: "S", rows: [["1"]], truncatedRows: false, truncatedCols: false }] });
    expect(await p).toHaveLength(1);
    expect(w.terminated).toBe(true);
  });

  it("kills the worker on timeout", async () => {
    const w = new FakeWorker();
    const err = await parseSheet(bytes, () => w, 5).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(SheetRefused);
    expect(w.terminated).toBe(true);
  });

  it("reports parse errors and worker crashes", async () => {
    const a = new FakeWorker();
    const pa = parseSheet(bytes, () => a);
    a.reply({ ok: false, error: "Unsupported file" });
    await expect(pa).rejects.toThrow("The spreadsheet could not be read: Unsupported file");
    const b = new FakeWorker();
    const pb = parseSheet(bytes, () => b);
    b.onerror?.(new Error("boom"));
    await expect(pb).rejects.toThrow("The spreadsheet viewer failed");
    expect(b.terminated).toBe(true);
  });

  it("refuses over-cap input before starting a worker", () => {
    let made = 0;
    expect(() =>
      parseSheet(new Uint8Array(DEFAULTS.sheetInputMaxBytes + 1), () => {
        made++;
        return new FakeWorker();
      }),
    ).toThrow(SheetRefused);
    expect(made).toBe(0);
  });
});

describe("the SheetJS worker", () => {
  it("returns cells as plain text, cached values instead of formulas, and marks truncation", async () => {
    const ws = utils.aoa_to_sheet([
      ["Name", "Value", "Extra"],
      ["<img src=x onerror=alert(1)>", 3, "c"],
      ["formula", { t: "n", v: 6, f: "B2*2" }, "d"],
    ]);
    const wb = utils.book_new();
    utils.book_append_sheet(wb, ws, "Data");
    const buf = write(wb, { type: "array", bookType: "xlsx" }) as ArrayBuffer;

    const results: SheetResult[] = [];
    const g = globalThis as unknown as { self?: { postMessage(r: SheetResult): void; onmessage?: (e: { data: SheetRequest }) => void } };
    g.self = { postMessage: (r) => results.push(r) };
    const workerPath = "../src/workers/xlsx.worker.ts";
    await import(/* @vite-ignore */ workerPath);
    g.self.onmessage!({ data: { bytes: buf, maxRows: 2, maxCols: 2 } });
    const r = results[0]!;
    expect(r.ok).toBe(true);
    if (!r.ok) return;
    expect(r.sheets).toEqual([
      {
        name: "Data",
        rows: [
          ["Name", "Value"],
          ["<img src=x onerror=alert(1)>", "3"],
        ],
        truncatedRows: true,
        truncatedCols: true,
      },
    ]);
    g.self.onmessage!({ data: { bytes: buf, maxRows: 10, maxCols: 10 } });
    const full = results[1]!;
    expect(full.ok && full.sheets[0]!.rows[2]).toEqual(["formula", "6", "d"]);
    // Junk input never throws out of the worker: it always answers once.
    g.self.onmessage!({ data: { bytes: new Uint8Array([0x50, 0x4b, 0x03, 0x04, 0xff, 0xff]).buffer, maxRows: 10, maxCols: 10 } });
    expect(results).toHaveLength(3);
    expect(results[2]!.ok).toBe(false);
    delete g.self;
  });
});
