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
/** Gzipped bytes of the JS and CSS loaded before the first screen. */
const START_BUDGET_GZ = 110 * 1024;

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
const st = manifest.share_target;
if (!st || st.action !== "/share-target" || st.method !== "POST" || st.enctype !== "multipart/form-data" || st.params?.files?.[0]?.name !== "file") {
  problems.push("manifest share_target differs from files-api.md §11.4");
}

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
let startGz = 0;
for (const f of startFiles) startGz += gzipSync(readFileSync(join(dist, f))).length;
const kb = (n) => `${(n / 1024).toFixed(1)} KB`;
console.log(`check-build: start-up ${kb(startGz)} gzip over ${startFiles.length} files (budget ${kb(START_BUDGET_GZ)})`);
for (const f of files.filter((f) => /\.(js|css)$/.test(f)).sort()) {
  const bytes = readFileSync(f);
  console.log(`  ${f.slice(dist.length + 1).padEnd(48)} ${kb(bytes.length).padStart(10)} ${kb(gzipSync(bytes).length).padStart(10)} gz`);
}
if (startGz > START_BUDGET_GZ) problems.push(`start-up bundle ${kb(startGz)} gzip is over the ${kb(START_BUDGET_GZ)} budget`);

if (problems.length) {
  for (const p of problems) console.error(`check-build: ${p}`);
  process.exit(1);
}
console.log("check-build: ok");
