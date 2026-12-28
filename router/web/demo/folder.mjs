// Where the demo is built to, and what its first screen needs.
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

/** The folder that `make demo-check` builds and tries. */
export const CHECKED = join(import.meta.dirname, "../dist-demo");
export const folder = process.argv.includes("--check") ? CHECKED : join(import.meta.dirname, "../../../site/demo");

// The part of Vercel's patterns that site/vercel.json uses: groups, and names before a group.
const rules = JSON.parse(readFileSync(join(import.meta.dirname, "../../../site/vercel.json"), "utf8")).headers.map(({ source, headers }) => ({
  match: new RegExp(`^${source.replace(/:\w+(?=\()/g, "")}$`),
  headers: headers.map(({ key, value }) => [key, value]),
}));
/** The headers that the website sends with a path: a pair of name and value for each. */
export const headersFor = (path) => rules.filter((rule) => rule.match.test(path)).flatMap((rule) => rule.headers);

/** The parts of the app that its first screen, with Claude's question on it, loads by itself. A new one is added here. */
const PARTS = ["unlock", "start", "ours", "NeedsPanel", "kitToasts", "kitDialogs"];

/**
 * The files that load before the app's first screen shows (DECISIONS.md D-885): the check adds up their size, and a browser
 * test shows the first screen with these scripts alone.
 */
export function firstFiles(folder) {
  const all = readdirSync(join(folder, "app/assets"));
  const page = readFileSync(join(folder, "app/index.html"), "utf8");
  const todo = [...page.matchAll(/assets\/([\w.-]+\.(?:js|css))/g)].map((m) => m[1]);
  for (const part of PARTS) {
    const file = all.find((name) => new RegExp(`^${part}-[\\w-]{8}\\.js$`).test(name));
    if (!file) throw new Error(`demo: the app has no part "${part}" any more: change demo/folder.mjs`);
    todo.push(file);
  }
  const files = new Set();
  for (const file of todo) {
    if (files.has(file)) continue;
    files.add(file);
    if (!file.endsWith(".js")) continue;
    // What it imports at once: `from"./x.js"` and `import"./x.js"`, not `import("./x.js")`.
    for (const m of readFileSync(join(folder, "app/assets", file), "utf8").matchAll(/(?:\bfrom|\bimport)\s*["'`]\.\/([\w.-]+\.js)["'`]/g)) todo.push(m[1]);
  }
  return ["index.html", "page.css", "page.js", "app/index.html", ...[...files].map((file) => `app/assets/${file}`)];
}
