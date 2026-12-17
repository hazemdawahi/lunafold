// Messages between the page and the SheetJS worker.

export interface SheetRequest {
  bytes: ArrayBuffer;
  maxRows: number;
  maxCols: number;
}

export interface SheetData {
  name: string;
  rows: string[][];
  truncatedRows: boolean;
  truncatedCols: boolean;
}

export type SheetResult = { ok: true; sheets: SheetData[] } | { ok: false; error: string };
