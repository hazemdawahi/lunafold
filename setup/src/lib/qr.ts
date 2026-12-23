import { renderUnicodeCompact } from "uqr";

/** A QR code drawn with half blocks, with a quiet zone so phone cameras find it on dark terminals too. */
export const renderQr = (text: string): string => renderUnicodeCompact(text, { ecc: "M", border: 2 });

export interface WindowSize {
  columns: number;
  rows: number;
}
/** `lines`: the code as it is drawn; null when no code fits, and then `need` is the window the smallest one needs. */
export interface FittedCode {
  lines: string[] | null;
  need: WindowSize;
}
export type FitCode = (link: string, window: WindowSize) => FittedCode;

/**
 * The code to scan for a window: whole on the screen with one waiting line under it and a margin of two columns. Level M
 * first, which still reads when a part is covered; level L is smaller.
 */
export const fitCode: FitCode = (link, window) => {
  let need: WindowSize = { columns: 0, rows: 0 };
  for (const ecc of ["M", "L"] as const) {
    const lines = renderUnicodeCompact(link, { ecc, border: 2 }).split("\n");
    need = { columns: (lines[0] ?? "").length + 2, rows: lines.length + 1 };
    if (need.columns <= window.columns && need.rows <= window.rows) return { lines, need };
  }
  return { lines: null, need };
};
