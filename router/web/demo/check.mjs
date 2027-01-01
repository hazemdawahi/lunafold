// Checks the built folder of the demo (DECISIONS.md D-882 to D-885). `node demo/check.mjs [--check]`: the folder that build.mjs wrote.
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { extname, join } from "node:path";
import { gzipSync } from "node:zlib";
import { firstFiles, folder, headersFor } from "./folder.mjs";
import { POLICY } from "./policy.mjs";

const FIRST_SCREEN_GZ = 345 * 1024; // D-885
const problems = [];
const read = (path) => readFileSync(join(folder, path), "utf8");
const files = readdirSync(folder, { recursive: true, withFileTypes: true }).filter((f) => f.isFile()).map((f) => join(f.parentPath, f.name).slice(folder.length + 1));

// Nothing leaves the page: one policy in both pages and in the header, and only one rule sets each header.
for (const page of ["index.html", "app/index.html"]) {
  const html = read(page);
  if (!html.includes(`<meta http-equiv="Content-Security-Policy" content="${POLICY}"`)) problems.push(`${page} lacks the policy of policy.mjs`);
  if (/<script\b(?![^>]*\bsrc=)/i.test(html) || /\son[a-z]+\s*=/i.test(html)) problems.push(`${page} has a script inside it`);
  for (const [, address] of html.matchAll(/(?:src|href)="([^"]*)"/g)) {
    const link = page === "index.html" && ["/", "/docs/setup"].includes(address);
    if (!link && !address.startsWith("/demo/")) problems.push(`${page} leads to ${address}`);
    if (address.startsWith("/demo/") && !existsSync(join(folder, address.slice("/demo/".length)))) problems.push(`${page} asks for ${address}, which is not there`);
  }
}
for (const path of ["/", "/docs/setup", "/fonts/x.woff2", "/demo", "/demo/", "/demo/page.js", "/demo/app/", "/demo/app/assets/x.js"]) {
  const sent = headersFor(path);
  const names = sent.map(([name]) => name);
  const { "X-Frame-Options": frame, "Content-Security-Policy": policy } = Object.fromEntries(sent);
  const ofDemo = path.startsWith("/demo/");
  if (new Set(names).size !== names.length) problems.push(`site/vercel.json sends one header twice for ${path}`);
  if (frame !== (ofDemo ? "SAMEORIGIN" : "DENY")) problems.push(`site/vercel.json lets the wrong pages frame ${path}`);
  if (policy !== (ofDemo ? `${POLICY}; frame-ancestors 'self'` : undefined)) problems.push(`site/vercel.json does not send the policy of policy.mjs for ${path}`);
}

// Only what a visitor needs: nothing that installs the app or stays, no source, no address that is loaded from elsewhere.
for (const file of files) {
  if (/(^|\/)(_headers|sw\.js|theme\.js|manifest\.webmanifest)$|\.(map|ts|tsx|png)$/.test(file)) problems.push(`${file} does not belong in the demo`);
  if (![".js", ".css", ".html"].includes(extname(file))) continue;
  const text = read(file);
  if (/\bnew Function\s*\(/.test(text) || /(^|[^.\w$])eval\s*\(/.test(text)) problems.push(`${file} uses eval or new Function`);
  if (/(?:url\(|@import|\bfrom|\bimport\()\s*["'`]?https?:/.test(text)) problems.push(`${file} loads something from another address`);
  // The words and the secrets that no public page has. The worker for tables is a library with a dash in its own texts, and the rule
  // for the names of copies knows one (contracts/examples/state/PathRules.json).
  const words = text.replaceAll("[-\u2013\u2014]", "");
  for (const [what, pattern] of [
    ["an em dash", /\u2014|\\u2014/],
    ["the word beta", /\bbeta\b/i],
    ["Fly.io", /fly\.io/i],
    ["a source map", /sourceMappingURL/],
    ["a database that stays", /\bindexedDB\b/],
    ["a path of a computer", /\/(?:Users|home)\/[a-z][\w-]*\/(?:dev|Library|work)\b/],
    ["a secret", /BEGIN [A-Z ]*PRIVATE KEY|\bsk-ant-\w|\bAKIA[A-Z0-9]{16}\b|\bgh[pousr]_\w{20}/],
  ])
    if (pattern.test(words) && !(what === "an em dash" && /xlsx\.worker/.test(file))) problems.push(`${file} has ${what}`);
}

const first = firstFiles(folder).reduce((sum, file) => sum + gzipSync(readFileSync(join(folder, file))).length, 0);
const kb = (n) => `${(n / 1024).toFixed(1)} KB`;
const whole = files.reduce((sum, file) => sum + readFileSync(join(folder, file)).length, 0);
console.log(`demo: the first screen takes ${kb(first)} gzip (at most ${kb(FIRST_SCREEN_GZ)}); the folder has ${files.length} files, ${kb(whole)}`);
if (first > FIRST_SCREEN_GZ) problems.push(`the first screen takes ${kb(first)}, over ${kb(FIRST_SCREEN_GZ)}`);

if (problems.length) {
  console.error(`demo: ${problems.length} problem(s)\n${problems.map((p) => `- ${p}`).join("\n")}`);
  process.exit(1);
}
