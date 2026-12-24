import { D, type Entry } from "../contract.ts";
import { isMarkdownPath } from "../state/docLinks.ts";
import { baseName, extOf } from "./paths.ts";

// The extension table of files-api.md §9.1, plus how the page previews each kind.

export type PreviewKind = "text" | "image" | "svg" | "pdf" | "sheet" | "audio" | "video" | "none";

export interface FileKind {
  preview: PreviewKind;
  /** Explicit type for blob URLs and shares (auth.md §9: never an unknown type). */
  mime: string;
  /** The router serves it with `disposition=inline` (files-api.md §9.1). */
  inline: boolean;
  /** Offer "Open in app" (Office files, PDFs, images, media). */
  openInApp: boolean;
}

const TEXT = "txt md csv tsv log json yaml yml toml ini xml html htm css js mjs ts tsx jsx py go rs java c h cpp sh rb php sql".split(" ");
const IMAGE: Record<string, string> = { png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp", avif: "image/avif" };
const AUDIO: Record<string, string> = { mp3: "audio/mpeg", m4a: "audio/mp4", wav: "audio/wav" };
const VIDEO: Record<string, string> = { mp4: "video/mp4", mov: "video/quicktime", webm: "video/webm" };
const OFFICE: Record<string, string> = {
  xlsx: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
  docx: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
  pptx: "application/vnd.openxmlformats-officedocument.presentationml.presentation",
};
/** Spreadsheets SheetJS renders as tables (xlsx from the table; xls, xlsm, ods by content). */
const SHEETS = new Set(["xlsx", "xlsm", "xls", "ods"]);

export function fileKind(name: string): FileKind {
  const ext = extOf(name);
  if (TEXT.includes(ext)) return { preview: "text", mime: "text/plain", inline: true, openInApp: false };
  if (ext === "svg") return { preview: "svg", mime: "image/svg+xml", inline: true, openInApp: false };
  if (IMAGE[ext]) return { preview: "image", mime: IMAGE[ext]!, inline: true, openInApp: true };
  if (ext === "heic") return { preview: "none", mime: "image/heic", inline: false, openInApp: true };
  if (ext === "pdf") return { preview: "pdf", mime: "application/pdf", inline: true, openInApp: true };
  if (AUDIO[ext]) return { preview: "audio", mime: AUDIO[ext]!, inline: true, openInApp: true };
  if (VIDEO[ext]) return { preview: "video", mime: VIDEO[ext]!, inline: true, openInApp: true };
  if (SHEETS.has(ext)) return { preview: "sheet", mime: OFFICE.xlsx!, inline: false, openInApp: true };
  if (OFFICE[ext]) return { preview: "none", mime: OFFICE[ext]!, inline: false, openInApp: true };
  if (ext === "zip") return { preview: "none", mime: "application/zip", inline: false, openInApp: true };
  return { preview: "none", mime: "application/octet-stream", inline: false, openInApp: false };
}

const CODE = new Set("json yaml yml toml ini xml html htm css js mjs ts tsx jsx py go rs java c h cpp sh rb php sql".split(" "));

/** Whether a file is code: it is read with its line numbers and does not wrap. */
export function isCode(path: string): boolean {
  return CODE.has(extOf(baseName(path)));
}

export type ContentKind = "code" | "text" | "document" | "picture" | "sheet";

/** What stands in for a file's contents while they are on their way, by what its name says they are. */
export function contentKind(path: string): ContentKind {
  if (isMarkdownPath(path)) return "document";
  switch (fileKind(baseName(path)).preview) {
    case "image":
    case "svg":
    case "pdf":
    case "video":
      return "picture";
    case "sheet":
      return "sheet";
    default:
      return isCode(path) ? "code" : "text";
  }
}

/** Unknown types small enough for the editor are sniffed as text (valid UTF-8, no NUL). */
export function maybeText(name: string, size: number): boolean {
  const k = fileKind(name);
  return k.preview === "text" || (k.preview === "none" && k.mime === "application/octet-stream" && size <= D.editorMaxBytes);
}

/** Whether the editor opens a file: text, and not too much of it (files-api.md §11.2). */
export function isEditable(e: Pick<Entry, "kind" | "path" | "size"> | null): boolean {
  if (!e || e.kind !== "file" || e.size > D.editorMaxBytes) return false;
  const name = baseName(e.path);
  return fileKind(name).preview === "text" || maybeText(name, e.size);
}

/** Chunk count of a file under the one chunking profile (state.md §2.3). */
export function chunkCount(size: number): number {
  if (size <= 0) return 0;
  if (size <= D.singleChunkMaxBytes) return 1;
  return Math.ceil(size / D.workerChunkBytes);
}
