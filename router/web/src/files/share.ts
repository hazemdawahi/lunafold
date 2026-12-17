import { D } from "../contract.ts";
import { idb } from "../lib/idb.ts";

// Web Share Target (files-api.md §11.4): the service worker receives the POST, refuses payloads above
// shareMaxFiles / shareMaxBytes, holds the files in IndexedDB for shareHoldMs and redirects (303) to the page,
// which always asks for an explicit confirmation before committing (SEC-20).

export interface SharedFile {
  name: string;
  type: string;
  size: number;
  blob: Blob;
}

export interface ShareDrop {
  id: string;
  createdAt: number;
  title: string;
  text: string;
  url: string;
  files: SharedFile[];
}

export type ShareError = "too_many_files" | "too_large" | "no_files" | "bad_request";

export function checkShare(files: Array<{ size: number }>): ShareError | null {
  if (files.length === 0) return "no_files";
  if (files.length > D.shareMaxFiles) return "too_many_files";
  if (files.reduce((n, f) => n + f.size, 0) > D.shareMaxBytes) return "too_large";
  return null;
}

export function shareId(): string {
  const b = new Uint8Array(16);
  crypto.getRandomValues(b);
  return Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
}

const redirect = (origin: string, hash: string) =>
  new Response(null, { status: 303, headers: { Location: `${origin}/#/share?${hash}` } });

export async function dropExpiredShares(now: number = Date.now()): Promise<void> {
  for (const [id, drop] of await idb.entries<ShareDrop>("shares")) {
    if (!drop || now - drop.createdAt > D.shareHoldMs) await idb.delete("shares", id);
  }
}

/** Service-worker side of the share target. */
export async function handleShareRequest(req: Request, origin: string, now: number = Date.now()): Promise<Response> {
  const declared = Number(req.headers.get("Content-Length"));
  // Multipart framing adds some bytes; refuse early only when clearly above the cap.
  if (Number.isFinite(declared) && declared > D.shareMaxBytes + 1024 * 1024) return redirect(origin, "error=too_large");
  let form: FormData;
  try {
    form = await req.formData();
  } catch {
    return redirect(origin, "error=bad_request");
  }
  const files = form.getAll("file").filter((f): f is File => typeof f === "object" && f !== null && "arrayBuffer" in f);
  const problem = checkShare(files);
  if (problem) return redirect(origin, `error=${problem}`);
  await dropExpiredShares(now);
  const id = shareId();
  const drop: ShareDrop = {
    id,
    createdAt: now,
    title: String(form.get("title") ?? ""),
    text: String(form.get("text") ?? ""),
    url: String(form.get("url") ?? ""),
    files: files.map((f) => ({ name: f.name.normalize("NFC"), type: f.type, size: f.size, blob: f })),
  };
  await idb.put("shares", id, drop);
  return redirect(origin, `id=${encodeURIComponent(id)}`);
}

/** Page side: a held drop, or null when unknown or older than shareHoldMs (then it is dropped). */
export async function loadShare(id: string, now: number = Date.now()): Promise<ShareDrop | null> {
  const drop = await idb.get<ShareDrop>("shares", id);
  if (!drop) return null;
  if (now - drop.createdAt > D.shareHoldMs) {
    await idb.delete("shares", id);
    return null;
  }
  return drop;
}

export function discardShare(id: string): Promise<undefined> {
  return idb.delete("shares", id);
}
