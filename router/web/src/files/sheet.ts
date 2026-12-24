import { D } from "../contract.ts";
import type { SheetData, SheetResult } from "./sheetTypes.ts";
import { checkSheetInput, SheetRefused } from "./zipGuard.ts";

// Spreadsheet preview (auth.md §9, SEC-19): caps checked in the page, parsing in a worker that is killed on timeout.

export type { SheetData };

/** A spreadsheet's name for its column `i`, counted from 0: A to Z, then AA, AB and so on. */
export function columnName(i: number): string {
  let name = "";
  for (let n = i + 1; n > 0; n = Math.floor((n - 1) / 26)) name = String.fromCharCode(65 + ((n - 1) % 26)) + name;
  return name;
}

/** A number as a spreadsheet writes one: "1,200.50", "-3 %", "$12", "(40)". A date, a version or a phone number is none. */
export function isNumber(cell: string): boolean {
  return /^[-+(]?\s?[$€£¥]?\s?(?:\d{1,3}(?:[.,'\s]\d{3})+|\d+)(?:[.,]\d+)?\s?[%$€£¥]?\)?$/.test(cell);
}

export interface WorkerLike {
  postMessage(msg: unknown, transfer: Transferable[]): void;
  terminate(): void;
  onmessage: ((e: MessageEvent<SheetResult>) => void) | null;
  onerror: ((e: unknown) => void) | null;
}

export function createSheetWorker(): WorkerLike {
  return new Worker(new URL("../workers/xlsx.worker.ts", import.meta.url), { type: "module", name: "xlsx" }) as unknown as WorkerLike;
}

export function parseSheet(bytes: Uint8Array, make: () => WorkerLike = createSheetWorker, timeoutMs: number = D.sheetParseTimeoutMs): Promise<SheetData[]> {
  checkSheetInput(bytes);
  return new Promise<SheetData[]>((resolve, reject) => {
    const worker = make();
    const done = (fn: () => void) => {
      clearTimeout(timer);
      worker.terminate();
      fn();
    };
    const timer = setTimeout(() => done(() => reject(new SheetRefused("The spreadsheet took too long to open; download it instead", "too_large"))), timeoutMs);
    worker.onmessage = (e) => {
      const r = e.data;
      done(() => (r.ok ? resolve(r.sheets) : reject(new Error(`The spreadsheet could not be read: ${r.error}`))));
    };
    worker.onerror = () => done(() => reject(new Error("The spreadsheet viewer failed")));
    const copy = bytes.slice().buffer;
    worker.postMessage({ bytes: copy, maxRows: D.sheetRowsMax, maxCols: D.sheetColumnsMax }, [copy]);
  });
}
