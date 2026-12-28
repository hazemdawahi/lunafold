// A download of the page is a file that imports others. When one of those gets lost on the way, Safari never asks for it
// again: every later import() of the download fails at once, until the page is loaded anew. Vite's helper puts a link
// beside each import() for every file it needs, and imports without waiting for them. In the page's build it waits, as it
// does for a stylesheet: the import comes once all files are there, and the next try puts a new link in the place of one
// that failed (src/ui/shell/part.tsx tries again).
import type { Plugin } from "vite";

const CHANGES = [
  // A browser that does not know these links (Safari before 17) never says that one has loaded.
  ["if (isCss) return new Promise(", 'if (isCss || scriptRel === "modulepreload") return new Promise('],
  ["isCss ? failedCssLinks[dep.href] : void 0", "failedCssLinks[dep.href]"],
] as const;

/** `code` (Vite's preload helper) that waits for the files of an import() before it imports. */
export function filesFirst(code: string): string {
  return CHANGES.reduce((now, [from, to]) => {
    if (now.split(from).length !== 2) throw new Error("Vite's preload helper has a new form: scripts/files-first.ts does not know it any more");
    return now.replace(from, to);
  }, code);
}

let done = false;
export const importWhenAllIsThere: Plugin = {
  name: "import-when-all-is-there",
  apply: "build",
  transform(code, id) {
    if (id !== "\0vite/preload-helper.js") return null;
    done = true;
    return { code: filesFirst(code), map: null };
  },
  buildEnd(error) {
    if (!error && !done) this.error("Vite's preload helper has a new name: scripts/files-first.ts did not find it");
  },
};
