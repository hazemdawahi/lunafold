// The library that joins class names (src/lib/utils.ts) knows every class of Tailwind. The page has a part of them, and
// the library makes its tables for that part alone (cn/build). The page's build loads those in place of the whole ones.
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { build } from "cn/build";
import type { Plugin } from "vite";

/**
 * The tables for the classes that stand in `src`, as a module. They mean what the whole ones mean (test/ownClasses.test.ts),
 * so our own names in `@theme` stay as unknown to them (`css`).
 */
export async function ownClasses(src: string): Promise<string> {
  const dir = mkdtempSync(join(tmpdir(), "own-classes-"));
  try {
    return (await build({ cwd: src, content: ["**/*.{ts,tsx}"], css: false, out: join(dir, "tables.mjs") })).source;
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

/** `src`: the page's sources. */
export const onlyOwnClasses = (src: string): Plugin => ({
  name: "only-own-classes",
  apply: "build",
  enforce: "pre",
  load: async (id) => (id.endsWith("/cn/dist/tables.js") ? { code: await ownClasses(src), map: null } : null),
});
