// Checks the build output before it becomes the Worker's static assets (config.md §4):
// - index.html has no inline script or inline event handler (CSP script-src 'self');
// - _headers carries the exact CSP and security headers of auth.md §9;
// - the service worker and the manifest (with the share target of files-api.md §11.4) are there;
// - no bundle uses eval or new Function (no 'unsafe-eval');
// - the code loaded at start stays within the size budget.
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const dist = join(root, "dist");
const problems = [];

export const CSP =
  "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; media-src 'self' blob:; connect-src 'self'; frame-src 'self'; worker-src 'self'; manifest-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'";
const HEADERS = [
  `Content-Security-Policy: ${CSP}`,
  "Strict-Transport-Security: max-age=31536000",
  "X-Content-Type-Options: nosniff",
  "Referrer-Policy: no-referrer",
  "X-Frame-Options: DENY",
  "Cross-Origin-Opener-Policy: same-origin",
  "Cross-Origin-Resource-Policy: same-origin",
  "Permissions-Policy: camera=(), microphone=(), geolocation=()",
];
/**
 * Gzipped bytes of the JS and CSS loaded before the first screen. No contract and no Cloudflare limit sets this number
 * (a Worker asset may be 25 MiB): it keeps the heavy parts (CodeMirror, SheetJS) out of the start. D-142: with React
 * and Tailwind CSS the page measured 158.5 KB (87.9 KB with Preact, under a 110 KB budget), and D-142 allows 250 KB
 * once the new screens load the shadcn/ui components. They do since the app shell and the chat: 224 KB, all of it
 * loaded at start. Since the one layout the start-up holds the shell, sign-in and the list of sessions (130 KB), and
 * the chat, the sidebar, an open document and every other screen load when they first show.
 *
 * D-1060: the page has two sides, and each has its budget. The start-up is the first screen of a page without sessions of
 * our own, and everything that this screen shows is in it. The other side loads the rest on top of it: its shell with
 * Home ("ours"), and the chat and the sidebar, its heaviest ordinary first screen. That came to 246.3 KB as one start-up,
 * and to 263.7 KB as two: more and smaller files compress less, and the start-up holds the
 * first screen that this side does not show. Nobody gets this side now, so its number follows the words that the first
 * one gains: 267.1 KB with the projects that stay on one computer, and a little over 268 KB with the results that wait
 * and the two reasons for a file that another program has open or whose name is taken.
 */
const START_BUDGET_GZ = 170 * 1024;
const OURS_BUDGET_GZ = 270 * 1024;
/** The download of the side with sessions (src/ui/shell/parts/ours.ts), and what its first screen loads beside it. */
const OURS = "ours";
const FIRST_SCREEN_PARTS = [OURS, "chat", "sidebar"];
/** Words that only the sheet for a new server shows (contracts/ts/src/server-add.ts): they load with that sheet. */
const SHEET_WORDS = "Lunafold never creates, resizes or deletes a server.";

const read = (p) => readFileSync(join(dist, p), "utf8");

const html = read("index.html");
for (const m of html.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script>/gi)) {
  if (!/\bsrc=/.test(m[1]) || m[2].trim()) problems.push("index.html has an inline script");
}
if (/\son[a-z]+\s*=/i.test(html)) problems.push("index.html has an inline event handler");

const headers = read("_headers");
for (const h of HEADERS) if (!headers.includes(`  ${h}\n`)) problems.push(`_headers lacks "${h}"`);

if (!existsSync(join(dist, "sw.js"))) problems.push("dist/sw.js is missing");
const manifest = JSON.parse(read("manifest.webmanifest"));
// The page takes no file in this version (contracts/launch.md, `page_files`): an installed app is in no share sheet. Awake, it is
// the `share_target` of files-api.md §11.4.
if (manifest.share_target) problems.push("the manifest offers a share target, and what it leads to sleeps");

const files = [];
const walk = (dir) => {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) walk(p);
    else files.push(p);
  }
};
walk(dist);
for (const f of files.filter((f) => f.endsWith(".js"))) {
  const src = readFileSync(f, "utf8");
  if (/\bnew Function\s*\(/.test(src) || /(^|[^.\w$])eval\s*\(/.test(src)) problems.push(`${f.slice(dist.length + 1)} uses eval or new Function`);
}

// Start-up cost: the entry script, its static imports (modulepreload links) and the stylesheet.
const startFiles = [...html.matchAll(/(?:src|href)="\/(assets\/[^"]+\.(?:js|css))"/g)].map((m) => m[1]);
const gz = (f) => gzipSync(readFileSync(join(dist, f))).length;
const sum = (list) => list.reduce((n, f) => n + gz(f), 0);
const startGz = sum(startFiles);
const kb = (n) => `${(n / 1024).toFixed(1)} KB`;
console.log(`check-build: first screen without sessions ${kb(startGz)} gzip over ${startFiles.length} files (budget ${kb(START_BUDGET_GZ)})`);
for (const f of files.filter((f) => /\.(js|css)$/.test(f)).sort()) {
  const bytes = readFileSync(f);
  console.log(`  ${f.slice(dist.length + 1).padEnd(48)} ${kb(bytes.length).padStart(10)} ${kb(gzipSync(bytes).length).padStart(10)} gz`);
}
if (startGz > START_BUDGET_GZ) problems.push(`first screen without sessions is ${kb(startGz)} gzip, over the ${kb(START_BUDGET_GZ)} budget`);

// The parts loaded when they first show (src/ui/shell/screenParts.tsx): each is the file the start-up, or the side with
// sessions, imports on demand plus what that file imports and the start-up does not hold. A part's name is its file's, without the hash.
const QUOTE = "[\"'`]";
const imports = (f, how) => [...readFileSync(join(dist, f), "utf8").matchAll(how)].map((m) => `assets/${m[1]}`);
const STATIC = new RegExp(`(?:\\bfrom|\\bimport)\\s*${QUOTE}\\./([^"'\`]+\\.js)${QUOTE}`, "g");
const ON_DEMAND = new RegExp(`\\bimport\\(\\s*${QUOTE}\\./([^"'\`]+\\.js)${QUOTE}\\s*\\)`, "g");
const start = new Set(startFiles);
/** A file and everything it imports at once, without what the start-up already has. */
const closure = (file, seen = new Set()) => {
  if (start.has(file) || seen.has(file)) return seen;
  seen.add(file);
  for (const dep of imports(file, STATIC)) closure(dep, seen);
  return seen;
};
const parts = new Map();
const partsOf = (list, side = "") => {
  for (const f of list.filter((f) => f.endsWith(".js"))) {
    for (const target of imports(f, ON_DEMAND)) {
      const name = target.replace(/^assets\/(.+)-[\w-]{8}\.js$/, "$1");
      const files = [...closure(target)];
      // Both sides have a part of this name (src/ui/shell/parts/ours/): each is listed.
      parts.set(parts.has(name) && parts.get(name)[0] !== files[0] ? `${side}${name}` : name, files);
    }
  }
};
partsOf(startFiles);
partsOf(parts.get(OURS) ?? [], "ours/");
if (parts.size > 0) {
  console.log("check-build: loaded when first shown, on top of the start-up (gzip; parts share files):");
  for (const [name, list] of [...parts].sort()) console.log(`  ${name.padEnd(12)} ${kb(sum(list)).padStart(10)} in ${list.length} ${list.length === 1 ? "file" : "files"}`);
}
// The other side's budget holds for its heaviest ordinary first screen: the chat opened first on a laptop. Without this the
// budget would say nothing about that side's main screen.
const first = new Set(FIRST_SCREEN_PARTS.flatMap((name) => parts.get(name) ?? []));
for (const name of FIRST_SCREEN_PARTS) {
  if (!parts.has(name)) problems.push(`the part "${name}" is not loaded on demand: it is imported at start-up again, or src/ui/shell/parts/${name}.ts was renamed (FIRST_SCREEN_PARTS)`);
}
const firstGz = startGz + sum([...first]);
console.log(`check-build: with ${FIRST_SCREEN_PARTS.join(", ")} ${kb(firstGz)} gzip over ${startFiles.length + first.size} files (budget ${kb(OURS_BUDGET_GZ)})`);
if (firstGz > OURS_BUDGET_GZ) problems.push(`the start-up with ${FIRST_SCREEN_PARTS.join(", ")} is ${kb(firstGz)} gzip, over the ${kb(OURS_BUDGET_GZ)} budget`);
const holds = files.map((f) => f.slice(dist.length + 1)).filter((f) => f.endsWith(".js") && read(f).includes(SHEET_WORDS));
if (holds.length === 0 || holds.some((f) => start.has(f) || first.has(f))) {
  problems.push(`"${SHEET_WORDS}" is in ${holds.join(", ") || "no file"}: it loads with the sheet that shows it, not with the first screen (SHEET_WORDS)`);
}

if (problems.length) {
  for (const p of problems) console.error(`check-build: ${p}`);
  process.exit(1);
}
console.log("check-build: ok");
