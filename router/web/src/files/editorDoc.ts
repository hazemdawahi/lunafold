import { D } from "../contract.ts";

// Text documents for the editor (files-api.md §11.2): editable only when ≤ editorMaxBytes and valid UTF-8; saves
// keep the original line endings and BOM.

export type Eol = "\n" | "\r\n" | "\r";

export interface TextMeta {
  bom: boolean;
  eol: Eol;
  /** The file mixed line endings; saves write the dominant one. */
  mixedEol: boolean;
}

export interface DecodedText extends TextMeta {
  /** Text with `\n` line breaks (what the editor shows). */
  text: string;
}

const BOM = [0xef, 0xbb, 0xbf];

export function hasBom(bytes: Uint8Array): boolean {
  return bytes.length >= 3 && bytes[0] === BOM[0] && bytes[1] === BOM[1] && bytes[2] === BOM[2];
}

/** Null when the bytes are not valid UTF-8 or look binary (NUL bytes). */
export function decodeText(bytes: Uint8Array): DecodedText | null {
  const bom = hasBom(bytes);
  const body = bom ? bytes.subarray(3) : bytes;
  if (body.includes(0)) return null;
  let raw: string;
  try {
    raw = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(body);
  } catch {
    return null;
  }
  const crlf = (raw.match(/\r\n/g) ?? []).length;
  const cr = (raw.match(/\r(?!\n)/g) ?? []).length;
  const lf = (raw.match(/(?<!\r)\n/g) ?? []).length;
  const kinds = [crlf, cr, lf].filter((n) => n > 0).length;
  let eol: Eol = "\n";
  if (crlf >= lf && crlf >= cr && crlf > 0) eol = "\r\n";
  else if (cr > lf && cr > crlf) eol = "\r";
  return { text: raw.replace(/\r\n?/g, "\n"), bom, eol, mixedEol: kinds > 1 };
}

export function encodeText(text: string, meta: TextMeta): Uint8Array {
  const normalized = text.replace(/\r\n?/g, "\n");
  const body = new TextEncoder().encode(meta.eol === "\n" ? normalized : normalized.replace(/\n/g, meta.eol));
  if (!meta.bom) return body;
  const out = new Uint8Array(body.length + 3);
  out.set(BOM, 0);
  out.set(body, 3);
  return out;
}

/** The one stretch in which `to` differs from `from`: what comes before and after it is the same in both. */
export function difference(from: string, to: string): { from: number; to: number; insert: string } {
  const most = Math.min(from.length, to.length);
  let before = 0;
  while (before < most && from.charCodeAt(before) === to.charCodeAt(before)) before++;
  let after = 0;
  while (after < most - before && from.charCodeAt(from.length - 1 - after) === to.charCodeAt(to.length - 1 - after)) after++;
  return { from: before, to: from.length - after, insert: to.slice(before, to.length - after) };
}

export type Editability = { editable: true } | { editable: false; reason: "too_large" | "not_utf8" };

export function editability(size: number, decoded: DecodedText | null): Editability {
  if (size > D.editorMaxBytes) return { editable: false, reason: "too_large" };
  if (!decoded) return { editable: false, reason: "not_utf8" };
  return { editable: true };
}
