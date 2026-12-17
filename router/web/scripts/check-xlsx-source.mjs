// SEC-19: `xlsx` must come from the SheetJS CDN tarball, pinned with its integrity in the lockfile, never from the npm
// registry (whose 0.18.5 is affected by CVE-2023-30533 and CVE-2024-22363). Exits 1 otherwise.
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const pkg = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
const lock = JSON.parse(readFileSync(join(root, "package-lock.json"), "utf8"));

const CDN = /^https:\/\/cdn\.sheetjs\.com\/xlsx-(\d+\.\d+\.\d+)\/xlsx-\1\.tgz$/;
const problems = [];

const spec = pkg.dependencies?.xlsx;
if (!spec || !CDN.test(spec)) problems.push(`package.json dependency xlsx is ${JSON.stringify(spec)}, not a cdn.sheetjs.com tarball`);

const entry = lock.packages?.["node_modules/xlsx"];
if (!entry) problems.push("package-lock.json has no node_modules/xlsx entry");
else {
  const m = CDN.exec(entry.resolved ?? "");
  if (!m) problems.push(`xlsx resolves from ${JSON.stringify(entry.resolved)}, not the SheetJS CDN`);
  if (!/^sha512-/.test(entry.integrity ?? "")) problems.push("xlsx has no sha512 integrity in package-lock.json");
  const [maj, min] = (entry.version ?? "0.0.0").split(".").map(Number);
  if (!(maj > 0 || min >= 20)) problems.push(`xlsx version ${entry.version} is older than 0.20`);
}
for (const [path, p] of Object.entries(lock.packages ?? {})) {
  if (path.endsWith("/xlsx") && path !== "node_modules/xlsx" && !CDN.test(p.resolved ?? "")) problems.push(`nested ${path} resolves from ${p.resolved}`);
}

if (problems.length) {
  for (const p of problems) console.error(`check-xlsx-source: ${p}`);
  process.exit(1);
}
console.log(`check-xlsx-source: ok (${entry.version} from ${entry.resolved})`);
