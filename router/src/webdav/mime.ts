// Content types from the files-api.md §9.1 extension table and the Content-Disposition rule of auth.md §9.

const TEXT = "text/plain; charset=utf-8";
const TEXT_EXTENSIONS = [
  "txt", "md", "csv", "tsv", "log", "json", "yaml", "yml", "toml", "ini", "xml", "html", "htm", "css", "js", "mjs",
  "ts", "tsx", "jsx", "py", "go", "rs", "java", "c", "h", "cpp", "sh", "rb", "php", "sql", "svg",
];

const TYPES = new Map<string, string>([
  ...TEXT_EXTENSIONS.map((ext) => [ext, TEXT] as [string, string]),
  ["png", "image/png"],
  ["jpg", "image/jpeg"],
  ["jpeg", "image/jpeg"],
  ["gif", "image/gif"],
  ["webp", "image/webp"],
  ["avif", "image/avif"],
  ["heic", "image/heic"],
  ["pdf", "application/pdf"],
  ["xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"],
  ["docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"],
  ["pptx", "application/vnd.openxmlformats-officedocument.presentationml.presentation"],
  ["zip", "application/zip"],
  ["mp3", "audio/mpeg"],
  ["m4a", "audio/mp4"],
  ["wav", "audio/wav"],
  ["mp4", "video/mp4"],
  ["mov", "video/quicktime"],
  ["webm", "video/webm"],
]);

export const COLLECTION_CONTENT_TYPE = "httpd/unix-directory";

/** Text types always go out as `text/plain; charset=utf-8` (auth.md §9); unknown → `application/octet-stream`. */
export function contentTypeFor(name: string): string {
  const dot = name.lastIndexOf(".");
  if (dot <= 0) return "application/octet-stream";
  return TYPES.get(name.slice(dot + 1).toLowerCase()) ?? "application/octet-stream";
}

const encoder = new TextEncoder();

/**
 * `attachment; filename="<ASCII fallback>"; filename*=UTF-8''<name>`: in the fallback every byte outside 0x20–0x7E
 * and `"`, `\`, `;`, `%` become `_` (auth.md §9).
 */
export function attachmentDisposition(name: string): string {
  let fallback = "";
  for (const byte of encoder.encode(name)) {
    const c = String.fromCharCode(byte);
    fallback += byte < 0x20 || byte > 0x7e || c === '"' || c === "\\" || c === ";" || c === "%" ? "_" : c;
  }
  return `attachment; filename="${fallback}"; filename*=UTF-8''${percentEncode(name)}`;
}

/** Percent-encodes the UTF-8 bytes of `value`, keeping only RFC 3986 unreserved characters. */
export function percentEncode(value: string): string {
  let out = "";
  for (const byte of encoder.encode(value)) {
    const unreserved =
      (byte >= 0x30 && byte <= 0x39) || (byte >= 0x41 && byte <= 0x5a) || (byte >= 0x61 && byte <= 0x7a) ||
      byte === 0x2d || byte === 0x2e || byte === 0x5f || byte === 0x7e;
    out += unreserved ? String.fromCharCode(byte) : "%" + byte.toString(16).toUpperCase().padStart(2, "0");
  }
  return out;
}
