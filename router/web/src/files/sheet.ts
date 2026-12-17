import { D } from "../contract.ts";
import type { SheetData, SheetResult } from "./sheetTypes.ts";
import { checkSheetInput, SheetRefused } from "./zipGuard.ts";

// Spreadsheet preview (auth.md §9, SEC-19): caps checked in the page, parsing in a worker that is killed on timeout.

export type { SheetData };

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
