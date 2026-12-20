// Mass-delete helpers (state.md §9, files-api.md §8.4, §8.5, §8.8): a pool of files around the threshold, guards
// waited for, confirmed (with the step-up the web needs) and rejected, and restores from history.
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { idempotencyKey } from "../../src/http.ts";
import { waitFor } from "../../src/wait.ts";
import { chunksOfBytes, contentIdOfChunks, guardList, writeAt, type Guard, type World } from "./files-world.ts";

/** threshold = max(massDeleteMinFiles, ceil(massDeletePercent % of trackedFiles)) (state.md §9). */
export function deleteThreshold(tracked: number): number {
  return Math.max(DEFAULTS.massDeleteMinFiles, Math.ceil((DEFAULTS.massDeletePercent * tracked) / 100));
}

export interface Pool {
  /** path → contentId of every pool file. */
  files: Map<string, string>;
  dirs: Record<string, string[]>;
}

/** Writes `counts[dir]` files into each `m/<dir>/` on the laptop. */
export function writePool(w: World, counts: Record<string, number>): Pool {
  const files = new Map<string, string>();
  const dirs: Record<string, string[]> = {};
  for (const [dir, n] of Object.entries(counts)) {
    const list: string[] = [];
    for (let i = 0; i < n; i++) {
      const path = `m/${dir}/${dir}${String(i).padStart(3, "0")}.txt`;
      const text = `${path} ${idempotencyKey()}\n`;
      writeAt(w.laptopRoot, path, text);
      files.set(path, contentIdOfChunks(chunksOfBytes(Buffer.from(text))));
      list.push(path);
    }
    dirs[dir] = list;
  }
  return { files, dirs };
}

export function poolUnder(pool: Pool, prefix: string): Map<string, string> {
  return new Map([...pool.files].filter(([p]) => p === prefix || p.startsWith(`${prefix}/`)));
}

/** True when the tree holds exactly `want` below `prefix`. */
export function holdsExactly(t: Map<string, string>, prefix: string, want: Map<string, string>): boolean {
  const got = [...t].filter(([p]) => p === prefix || p.startsWith(`${prefix}/`));
  return got.length === want.size && got.every(([p, id]) => want.get(p) === id);
}

/** Waits for one new pending guard (not in `known`) and returns it. */
export async function newPendingGuard(w: World, known: Set<string>, timeoutMs = 60_000): Promise<Guard> {
  return waitFor(
    "a pending mass-delete guard",
    async (seen) => {
      const gs = (await guardList(w, "pending")).filter((g) => !known.has(g.confirmationId));
      seen.value = gs;
      if (gs.length > 1) throw new Error(`more than one new pending guard: ${JSON.stringify(gs)}`);
      return gs[0];
    },
    { timeoutMs, intervalMs: 250 },
  );
}

export async function allGuardIds(w: World): Promise<Set<string>> {
  return new Set((await guardList(w, "all")).map((g) => g.confirmationId));
}

/** POST /v1/guards/{id}/confirm as the owner's web session (step-up first, files-api.md §2). */
export async function confirmGuard(w: World, id: string): Promise<{ guard: Guard; result: { seq: number } }> {
  await w.phone.stepUp();
  return (await w.phone.web<{ guard: Guard; result: { seq: number } }>("POST", `/v1/guards/${id}/confirm`, {})).body;
}

export async function rejectGuard(w: World, id: string): Promise<Guard> {
  return (await w.phone.web<{ guard: Guard }>("POST", `/v1/guards/${id}/reject`, {})).body.guard;
}

export interface DeletedItem {
  path: string;
  deletedSeq: number;
  deletedAt: number;
  deviceName: string;
  /** The entry the delete removed; `version` is the commit that wrote it. */
  lastEntry: { kind: "file" | "dir" | "symlink"; version: number };
}

/** The rows of Recently deleted for `dir` and everything below it (files-api.md §8.5: `prefix` is a path; its subtree is listed). */
export async function deletedRows(w: World, dir: string): Promise<DeletedItem[]> {
  const out: DeletedItem[] = [];
  let cursor: string | null = null;
  do {
    const q: string = `prefix=${encodeURIComponent(dir)}&limit=1000${cursor === null ? "" : `&cursor=${encodeURIComponent(cursor)}`}`;
    const page: { items: DeletedItem[]; nextCursor: string | null } = (await w.phone.web<{ items: DeletedItem[]; nextCursor: string | null }>("GET", `/v1/ns/${w.ns}/deleted?${q}`)).body;
    out.push(...page.items);
    cursor = page.nextCursor ?? null;
  } while (cursor !== null);
  return out;
}

/** Recently deleted paths strictly below the folder `dir`. */
export async function deletedUnder(w: World, dir: string): Promise<DeletedItem[]> {
  return (await deletedRows(w, dir)).filter((i) => i.path.startsWith(`${dir}/`));
}

/**
 * Restore on one row of Recently deleted, with the request the web page sends (restoreDeleted in
 * router/web/src/ui/files/DeletedScreen.tsx): the seq of the row's last entry, only while the path is free, and
 * recursively for a folder. The answer lists what came back (state.md §7.3).
 */
export async function restoreDeletedRow(w: World, row: DeletedItem): Promise<{ seq: number; results: { op: string; path: string }[] }> {
  const body = { idempotencyKey: idempotencyKey(), path: row.path, seq: row.lastEntry.version, base: { absent: true }, recursive: row.lastEntry.kind === "dir" };
  return (await w.phone.web<{ seq: number; results: { op: string; path: string }[] }>("POST", `/v1/ns/${w.ns}/restore`, body)).body;
}

/** Restores `path` (recursively) as it was right before commit `deletedSeq` (state.md §7.3). */
export async function restoreBefore(w: World, path: string, deletedSeq: number, recursive: boolean): Promise<{ seq: number }> {
  return (
    await w.phone.web<{ seq: number }>("POST", `/v1/ns/${w.ns}/restore`, { idempotencyKey: idempotencyKey(), path, seq: deletedSeq - 1, recursive })
  ).body;
}
