/// <reference lib="webworker" />
import { read, utils } from "xlsx";
import type { SheetData, SheetRequest, SheetResult } from "../files/sheetTypes.ts";

// SheetJS 0.20.3 from the CDN tarball (SEC-19), in its own worker: parse failures and slow files cannot touch the page.
// Cells go back as plain strings; the page renders them as text.

const scope = self as unknown as DedicatedWorkerGlobalScope;

scope.onmessage = (e: MessageEvent<SheetRequest>) => {
  const { bytes, maxRows, maxCols } = e.data;
  let result: SheetResult;
  try {
    const wb = read(new Uint8Array(bytes), {
      type: "array",
      dense: true,
      cellFormula: false,
      cellHTML: false,
      cellStyles: false,
      bookVBA: false,
      sheetRows: maxRows + 1,
    });
    const sheets: SheetData[] = wb.SheetNames.slice(0, 50).map((name) => {
      const ws = wb.Sheets[name];
      const rows = ws ? (utils.sheet_to_json<unknown[]>(ws, { header: 1, raw: false, defval: "", blankrows: false }) as unknown[][]) : [];
      const truncatedRows = rows.length > maxRows;
      let truncatedCols = false;
      const out = rows.slice(0, maxRows).map((r) => {
        if (r.length > maxCols) truncatedCols = true;
        return r.slice(0, maxCols).map((c) => (c === null || c === undefined ? "" : String(c)));
      });
      return { name, rows: out, truncatedRows, truncatedCols };
    });
    result = { ok: true, sheets };
  } catch (err) {
    result = { ok: false, error: err instanceof Error ? err.message : String(err) };
  }
  scope.postMessage(result);
};
