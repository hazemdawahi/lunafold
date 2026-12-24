import type { Entry } from "../contract.ts";
import { seg, send } from "../api/http.ts";
import { kept } from "../state/kept.ts";

// The contents of a file, now or as they were in an earlier version. An ETag names contents, whatever file and version
// has them (state.md §2.3), so what was read stays on a shelf by its ETag for this page load: a file, a version or a tab
// one comes back to shows at once.

const shelf = kept<Uint8Array>(16);
/** Larger files are read again. */
const KEEP_MAX_BYTES = 1024 * 1024;

export interface Contents {
  ns: string;
  /** The entry as it is, or as it was in that version. */
  entry: Pick<Entry, "path" | "etag">;
  /** The commit of an earlier version; unset, the file as it is now. */
  seq?: number;
}

/** What is on the shelf already. */
export function keptContents({ entry }: Contents): Uint8Array | undefined {
  return entry.etag ? shelf.get(entry.etag) : undefined;
}

/** What is being read right now: asked for twice, it is read once. */
const going = new Map<string, Promise<Uint8Array>>();

export function readContents(c: Contents): Promise<Uint8Array> {
  const here = keptContents(c);
  if (here) return Promise.resolve(here);
  const key = `${c.ns}\n${c.entry.path}\n${c.seq ?? ""}\n${c.entry.etag ?? ""}`;
  const asked = going.get(key) ?? read(c).finally(() => going.delete(key));
  going.set(key, asked);
  return asked;
}

async function read(c: Contents): Promise<Uint8Array> {
  const res = await send("GET", `/v1/ns/${seg(c.ns)}/file`, { query: { path: c.entry.path, atSeq: c.seq, disposition: "attachment" }, retries: 2 });
  const bytes = new Uint8Array(await res.arrayBuffer());
  // By the answer's own ETag: the file may have changed since its entry was read.
  const etag = res.headers.get("ETag");
  if (etag && bytes.length <= KEEP_MAX_BYTES) shelf.set(etag, bytes);
  return bytes;
}

/** Starts to read a small file before the page needs it. A failure says so when it does. */
export function warmContents(c: Contents & { entry: Pick<Entry, "size"> }): void {
  if (c.entry.size <= KEEP_MAX_BYTES) void readContents(c).catch(() => undefined);
}
