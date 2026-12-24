import { useEffect, useRef, useState } from "react";
import type { UploadItem } from "../../files/uploadFlow.ts";
import { joinPath } from "../../files/paths.ts";

// Files that are dropped on the page, or pasted into it, while a folder shows: with a mouse nobody looks for a button.

/** While something is dragged over the page the browser says so all the time; this long after the last word it has left. */
const LEFT_AFTER_MS = 180;

const hasFiles = (e: DragEvent) => e.dataTransfer?.types.includes("Files") ?? false;
/** A sheet or a question is open: what is dropped then is for nobody. */
const asked = () => document.querySelector('[role="dialog"]:not([data-slot="doc-panel"]), [role="alertdialog"]') !== null;

const fileOf = (e: FileSystemFileEntry) => new Promise<File>((resolve, reject) => e.file(resolve, reject));
const batchOf = (r: FileSystemDirectoryReader) => new Promise<FileSystemEntry[]>((resolve, reject) => r.readEntries(resolve, reject));

/** Every file of a dropped folder, by its path in it. A browser gives a folder in batches, and an empty one at the end. */
async function walk(entry: FileSystemEntry, dir: string): Promise<UploadItem[]> {
  const path = joinPath(dir, entry.name.normalize("NFC"));
  if (entry.isFile) return [{ blob: await fileOf(entry as FileSystemFileEntry), path }];
  const reader = (entry as FileSystemDirectoryEntry).createReader();
  const out: UploadItem[] = [];
  for (let batch = await batchOf(reader); batch.length > 0; batch = await batchOf(reader)) {
    for (const child of batch) out.push(...(await walk(child, path)));
  }
  return out;
}

/** What was dropped, as an upload into `dir`. Reads the event at once: after it the browser takes its data back. */
export function itemsFromDrop(data: DataTransfer, dir: string): Promise<UploadItem[]> {
  const entries = [...data.items].flatMap((it) => it.webkitGetAsEntry?.() ?? []);
  const files = [...data.files];
  if (!entries.some((e) => e.isDirectory)) return Promise.resolve(files.map((f) => ({ blob: f, path: joinPath(dir, f.name.normalize("NFC")) })));
  return Promise.all(entries.map((e) => walk(e, dir))).then((lists) => lists.flat());
}

/** Hands on what is dropped on the page or pasted into it. True while files are held over it. */
export function useFileDrop(dir: string, onItems: (items: Promise<UploadItem[]>) => void): boolean {
  const [over, setOver] = useState(false);
  const take = useRef(onItems);
  take.current = onItems;
  useEffect(() => {
    let left: number | undefined;
    const onOver = (e: DragEvent) => {
      if (!hasFiles(e)) return;
      // Without this the browser would open the file in the place of the page.
      e.preventDefault();
      if (e.dataTransfer) e.dataTransfer.dropEffect = asked() ? "none" : "copy";
      window.clearTimeout(left);
      left = window.setTimeout(() => setOver(false), LEFT_AFTER_MS);
      setOver(!asked());
    };
    const onDrop = (e: DragEvent) => {
      if (!hasFiles(e)) return;
      e.preventDefault();
      window.clearTimeout(left);
      setOver(false);
      if (!asked() && e.dataTransfer) take.current(itemsFromDrop(e.dataTransfer, dir));
    };
    const onPaste = (e: ClipboardEvent) => {
      const at = e.target instanceof Element ? e.target.closest("input, textarea, [contenteditable='true']") : null;
      const data = e.clipboardData;
      if (at || !data || data.files.length === 0 || asked()) return;
      e.preventDefault();
      take.current(itemsFromDrop(data, dir));
    };
    window.addEventListener("dragover", onOver);
    window.addEventListener("drop", onDrop);
    window.addEventListener("paste", onPaste);
    return () => {
      window.clearTimeout(left);
      window.removeEventListener("dragover", onOver);
      window.removeEventListener("drop", onDrop);
      window.removeEventListener("paste", onPaste);
    };
  }, [dir]);
  return over;
}
