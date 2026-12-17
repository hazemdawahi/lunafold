// HTTP preconditions and ranges (RFC 9110 §13, §14) as webdav.md §5, §9 use them: strong comparison against
// `Entry.etag`, directories have no ETag.
import type { ReadRange } from "../../../contracts/ts/src/files-service.ts";

/** Entity tags of an `If-Match`/`If-None-Match` value, or `*`. Malformed members are skipped. */
export function parseEtagList(value: string): string[] | "*" {
  if (value.trim() === "*") return "*";
  const tags: string[] = [];
  const re = /\s*(W\/)?"([^"]*)"\s*(?:,|$)/gy;
  let m: RegExpExecArray | null;
  while ((m = re.exec(value)) !== null) {
    tags.push(`${m[1] ?? ""}"${m[2]}"`);
    if (re.lastIndex >= value.length) break;
  }
  return tags;
}

/** Strong comparison: weak tags never match. */
export function strongMatch(list: readonly string[], etag: string | null): boolean {
  return etag !== null && !etag.startsWith("W/") && list.some((t) => !t.startsWith("W/") && t === etag);
}

/** Weak comparison (`If-None-Match`). */
export function weakMatch(list: readonly string[], etag: string | null): boolean {
  if (etag === null) return false;
  const bare = (t: string) => (t.startsWith("W/") ? t.slice(2) : t);
  return list.some((t) => bare(t) === bare(etag));
}

/** One `bytes=` range of a `Range` header; null when absent, malformed or multi-range (→ full `200`). */
export function parseRange(value: string | null): ReadRange | null {
  if (value === null) return null;
  const m = /^\s*bytes\s*=\s*(\d*)\s*-\s*(\d*)\s*$/i.exec(value);
  if (!m) return null;
  const [, first, last] = m;
  if (first === "" && last === "") return null;
  if (first === "") return { suffix: Number(last) };
  const offset = Number(first);
  if (last === "") return { offset };
  const end = Number(last);
  if (end < offset) return null;
  return { offset, length: end - offset + 1 };
}
