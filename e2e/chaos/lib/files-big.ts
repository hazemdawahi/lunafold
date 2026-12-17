// Big-file helpers for chaos/files.test.ts: proven points inside an upload or a download, the cuts (SIGSTOP, SIGKILL)
// and the restarts on the same HOME / LUNAFOLD_DATA.
import { closeSync, ftruncateSync, mkdirSync, openSync } from "node:fs";
import { dirname } from "node:path";
import { waitFor } from "../../src/wait.ts";
import { type Chunk, entryAt, local, machineOnline, missingBlobs, tempFiles, type World } from "./files-world.ts";

export const MiB = 1024 * 1024;

/**
 * Waits until some but not all chunks of `path`'s new content are stored on the router while nothing is committed at
 * the path: the upload is in flight. Fails when the commit lands first (the window was missed, not a pass).
 */
export async function uploadInFlight(w: World, path: string, chunks: Chunk[], timeoutMs = 90_000): Promise<number> {
  const hashes = chunks.map((c) => c.sha256);
  return waitFor(
    `${path}: some chunks stored, nothing committed`,
    async (seen) => {
      const missing = await missingBlobs(w, hashes);
      const e = await entryAt(w, path);
      seen.value = { stored: hashes.length - missing.length, of: hashes.length, entry: e?.contentId ?? null };
      if (e !== null) throw new Error(`${path} was committed before its upload was seen in flight`);
      return missing.length < hashes.length ? hashes.length - missing.length : undefined;
    },
    { timeoutMs, intervalMs: 20 },
  );
}

/** Waits until the machine writes a download into a temp file (state.md §5.4) while `path` is not there yet. */
export async function downloadInFlight(w: World, path: string, timeoutMs = 90_000): Promise<{ path: string; size: number }> {
  return waitFor(
    `the machine writes ${path} into a temp file`,
    async (seen) => {
      const t = tempFiles(w.machineRoot).filter((x) => x.size > 0);
      seen.value = t;
      if (t.length === 0 && localExists(w.machineRoot, path)) throw new Error(`${path} was downloaded before it was seen in flight`);
      return t[0];
    },
    { timeoutMs, intervalMs: 10 },
  );
}

function localExists(root: string, rel: string): boolean {
  try {
    closeSync(openSync(local(root, rel), "r"));
    return true;
  } catch {
    return false;
  }
}

/** A sparse file of `size` bytes (no disk space used): for sizes over the caps that must never be read. */
export function sparseFile(root: string, rel: string, size: number): void {
  const p = local(root, rel);
  mkdirSync(dirname(p), { recursive: true });
  const fd = openSync(p, "w");
  try {
    ftruncateSync(fd, size);
  } finally {
    closeSync(fd);
  }
}

/** After the runner died: waits for the router to see the machine stopped, then starts it again and waits for it. */
export async function machineAgain(w: World): Promise<void> {
  await waitFor(
    "the router sees the machine stopped",
    async (seen) => {
      const m = await w.phone.machine();
      seen.value = m.state;
      return m.state === "stopped" || m.state === "failed" ? true : undefined;
    },
    { timeoutMs: 90_000, intervalMs: 250 },
  );
  await machineOnline(w);
}

/** A body that sends `head` and then stops until `cut` is called, which makes the request fail mid-body. */
export function stalledBody(head: Buffer): { body: ReadableStream<Uint8Array>; sent: () => number; cut: () => void } {
  let sent = 0;
  let ctl: ReadableStreamDefaultController<Uint8Array> | null = null;
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      ctl = c;
      for (let off = 0; off < head.length; off += 64 * 1024) {
        const part = head.subarray(off, Math.min(off + 64 * 1024, head.length));
        c.enqueue(new Uint8Array(part));
        sent += part.length;
      }
    },
  });
  return { body, sent: () => sent, cut: () => ctl?.error(new Error("chaos: the client went away mid-body")) };
}
