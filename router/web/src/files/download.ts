import { D, type Caps } from "../contract.ts";
import { ApiError } from "../api/errors.ts";
import { send } from "../api/http.ts";
import { filesApi } from "../api/routes.ts";
import { app } from "../state/app.ts";
import { chunkCount } from "./fileTypes.ts";

// Downloads (files-api.md §9): one file through `GET file` (attachment), a folder through `GET zip`.

/** The router refuses files above `downloadMaxChunkReads` chunks before sending a byte (§9.1); say so up front. */
export function downloadRefusal(size: number, caps: Pick<Caps, "downloadMaxChunkReads"> | null): string | null {
  const max = caps?.downloadMaxChunkReads ?? D.downloadMaxChunkReads;
  return chunkCount(size) > max ? `This file is too large to download here. Open it on your computer${app.get().status?.awake?.includes("file_apps") ? " or in a file app" : ""}.` : null;
}

export function triggerDownload(href: string, name: string): void {
  const a = document.createElement("a");
  a.href = href;
  a.download = name;
  a.rel = "noopener";
  document.body.appendChild(a);
  a.click();
  a.remove();
}

export function downloadFile(ns: string, path: string, name: string, size: number, caps: Caps | null): void {
  const refusal = downloadRefusal(size, caps);
  if (refusal) throw new ApiError(413, { code: "too_large", message: refusal, details: { limitName: "downloadMaxChunkReads" } });
  triggerDownload(filesApi.fileUrl(ns, path), name);
}

/**
 * Zip of a folder. The router checks `zipMaxEntries` and `zipMaxChunkReads` before the first byte (§9.2), so the page
 * asks once, stops reading at the headers, and turns a `413 zip_too_large` into a message instead of a broken file.
 */
export async function downloadZip(ns: string, dir: string, name: string): Promise<void> {
  const href = filesApi.zipUrl(ns, dir, name);
  const ctrl = new AbortController();
  const res = await send("GET", href, { signal: ctrl.signal });
  ctrl.abort();
  void res.body?.cancel().catch(() => undefined);
  triggerDownload(href, `${name}.zip`);
}
