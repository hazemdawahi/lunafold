import type { CommitResult } from "../../contract.ts";

// What a restore brought back, said from the router's answer: its `results` hold one item for each entry the restore
// put back (files-api.md §8.4, state.md §7.3), so the page says what came back, not what it asked for.

const count = (n: number, one: string, many: string) => (n === 0 ? "" : `${n} ${n === 1 ? one : many}`);

/** While the page changes no file (contracts/launch.md): a computer brings one back, and this stands before the command for it. */
export const BRING_BACK = "To bring one back, type in your synced folder on a computer: ";

/** "Restored notes.md.", "Restored src with 2 files.", "Restored the empty folder src." */
export function restoredText(path: string, result: Pick<CommitResult, "results">): string {
  const back = result.results.filter((r) => r.entry !== null);
  const own = back.find((r) => r.path === path);
  const below = back.filter((r) => r.path.startsWith(`${path}/`));
  if (!own && below.length === 0) return `Nothing to restore: ${path} is already as it was.`;
  if (own && own.entry?.kind !== "dir") return `Restored ${path}.`;
  if (below.length === 0) return `Restored the empty folder ${path}.`;
  const files = below.filter((r) => r.entry?.kind !== "dir").length;
  const what = [count(files, "file", "files"), count(below.length - files, "folder", "folders")].filter(Boolean).join(" and ");
  return `Restored ${path} with ${what}.`;
}

/**
 * Rows of Recently deleted below a folder that was restored: entries deleted from the folder before the folder itself
 * are rows of their own, which the folder's restore does not bring back (files-api.md §8.5).
 */
export function stillListedText(path: string, rows: number): string {
  return rows === 1
    ? `1 item in ${path} was deleted before the folder and is still listed: restore it by itself.`
    : `${rows} items in ${path} were deleted before the folder and are still listed: restore them by themselves.`;
}
