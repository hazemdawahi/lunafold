import { send } from "../api/http.ts";
import { filesApi } from "../api/routes.ts";
import { blobUrlFor } from "../files/blobPolicy.ts";
import { whenSignedOut } from "./app.ts";

// The pictures of sessions (stream.md §8.7), each loaded once and kept while the page is open: one that you scroll back
// to is there at once, and a photo you have just sent keeps the very picture you chose.

export interface PictureSource {
  sessionId: string;
  /** `lunafold-blob:<sha256>`, for one that the hub holds. */
  uri?: string | null;
  /** The bytes themselves, for one that came in the record. */
  data?: string;
  mimeType: string;
}

const BLOB_URI = /^lunafold-blob:([0-9a-f]{64})$/;
const MAX = 80;
const urls = new Map<string, string>();
const loading = new Map<string, Promise<string>>();

whenSignedOut(() => {
  for (const url of urls.values()) URL.revokeObjectURL(url);
  urls.clear();
  loading.clear();
});

const keyOf = (p: PictureSource): string | null => BLOB_URI.exec(p.uri ?? "")?.[1] ?? (p.data ? `data:${p.data.length}:${p.data.slice(0, 64)}${p.data.slice(-64)}` : null);

/** The address of a picture that is in the page already. */
export function pictureHere(p: PictureSource): string | null {
  const key = keyOf(p);
  const url = key === null ? undefined : urls.get(key);
  if (key === null || url === undefined) return null;
  urls.delete(key);
  urls.set(key, url);
  return url;
}

/** Keeps an address for a blob, and lets go of the one that was looked at longest ago. */
export function rememberPicture(sha256: string, url: string): void {
  if (urls.has(sha256)) return;
  urls.set(sha256, url);
  while (urls.size > MAX) {
    const [oldest, gone] = urls.entries().next().value!;
    urls.delete(oldest);
    URL.revokeObjectURL(gone);
  }
}

/** Whether an address is kept here, so that nobody else lets go of it. */
export const isRemembered = (url: string): boolean => [...urls.values()].includes(url);

export function loadPicture(p: PictureSource): Promise<string> {
  const key = keyOf(p);
  if (key === null) return Promise.reject(new Error("The record has no picture."));
  const here = pictureHere(p);
  if (here) return Promise.resolve(here);
  let job = loading.get(key);
  if (!job) {
    job = (async () => {
      const sha = BLOB_URI.exec(p.uri ?? "")?.[1];
      const bytes = sha ? await (await send("GET", filesApi.blobUrl(sha, p.sessionId), { retries: 2 })).arrayBuffer() : Uint8Array.from(atob(p.data!), (c) => c.charCodeAt(0));
      const url = blobUrlFor(bytes, p.mimeType);
      rememberPicture(key, url);
      return url;
    })().finally(() => loading.delete(key));
    loading.set(key, job);
  }
  return job;
}
