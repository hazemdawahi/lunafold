#!/usr/bin/env node
// Is this folder one whole release, with one version everywhere? It reads what build.mjs made, what a dry run at GitHub left
// (its artifacts release-files and npm-package in one folder), or what `gh release download` brought. It changes nothing.
//
//   node tools/release/check.mjs <folder>
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { globSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";

const dir = resolve(process.argv[2] ?? ".");
const bad = [];
const must = (what, ok) => void (ok || bad.push(what));
const run = (command, ...args) => execFileSync(command, args, { maxBuffer: 1 << 28, stdio: ["ignore", "pipe", "pipe"] });

const packages = globSync("lunafold-*.tgz", { cwd: dir });
if (packages.length !== 1) {
  console.error(`${dir} has ${packages.length} packages lunafold-<version>.tgz, not one`);
  process.exit(1);
}
const tgz = join(dir, packages[0]);
const version = basename(tgz, ".tgz").replace("lunafold-", "");

/** Which system and processor a program is for, by its first bytes, and whether it carries a signature for Windows. */
function kindOf(b) {
  if (b.readUInt32LE(0) === 0xfeedfacf) return { target: { 0x0100000c: "darwin-arm64", 0x01000007: "darwin-amd64" }[b.readUInt32LE(4)] };
  if (b.readUInt32BE(0) === 0x7f454c46) return { target: { 0xb7: "linux-arm64", 0x3e: "linux-amd64" }[b.readUInt16LE(18)] };
  if (b.toString("latin1", 0, 2) !== "MZ") return {};
  const pe = b.readUInt32LE(0x3c);
  // The fifth entry of the data directories, behind the 24 and 112 bytes of the headers of a 64-bit program.
  return { target: { 0xaa64: "windows-arm64", 0x8664: "windows-amd64" }[b.readUInt16LE(pe + 4)], signed: b.readUInt32LE(pe + 24 + 112 + 4 * 8 + 4) > 0 };
}

// The archives, each with the programs of its system alone, and their sums.
const archives = globSync("lunafold-*.tar.gz", { cwd: dir }).sort();
const wanted = ["darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64"];
const windows = archives.some((name) => name.includes("windows"));
if (windows) wanted.push("windows-amd64", "windows-arm64");
must(`the archives are ${archives.join(", ")}`, archives.join() === wanted.map((target) => `lunafold-${version}-${target}.tar.gz`).join());
const sums = Object.fromEntries(archives.map((name) => [name, createHash("sha256").update(readFileSync(join(dir, name))).digest("hex")]));
must("SHA256SUMS does not name these archives with these sums", readFileSync(join(dir, "SHA256SUMS"), "utf8") === archives.map((name) => `${sums[name]}  ${name}\n`).join(""));

const scratch = mkdtempSync(join(tmpdir(), "lunafold-check-"));
process.on("exit", () => rmSync(scratch, { recursive: true, force: true }));
const here = `${process.platform}-${process.arch === "x64" ? "amd64" : process.arch}`;
let ran = "";
for (const name of archives) {
  const target = name.slice(`lunafold-${version}-`.length, -".tar.gz".length);
  const programs = target.startsWith("windows") ? ["lunafold.exe", "lunafoldw.exe"] : ["lunafold"];
  const inside = run("tar", "-tzf", join(dir, name)).toString().trim().split("\n");
  must(`${name} holds ${inside.join(", ")}`, inside.join() === programs.join());
  for (const program of inside) {
    const bytes = run("tar", "-xOzf", join(dir, name), program);
    const kind = kindOf(bytes);
    must(`${program} in ${name} is for ${kind.target ?? "no system that we know"}`, kind.target === target);
    must(`${program} in ${name} does not carry version ${version}`, bytes.includes(version));
    must(`${program} in ${name} is not signed`, kind.signed !== false);
  }
  if (target !== here) continue;
  run("tar", "-xzf", join(dir, name), "-C", scratch);
  ran = run(join(scratch, "lunafold"), "version").toString().trim();
  must(`the program for this computer says "${ran}"`, ran === `lunafold ${version}`);
}

// The package.
const files = run("tar", "-tzf", tgz).toString().trim().split("\n");
const text = (path) => (files.includes(`package/${path}`) ? run("tar", "-xOzf", tgz, `package/${path}`).toString() : "null");
for (const path of [
  "package.json", "README.md", "LICENSE", "dist/cli.js", "dist/main.js", "release-digests.json", "assets/router/worker.js", "assets/router/web/index.html",
  "assets/router/web/_headers", "assets/deploy/install.sh", "assets/deploy/gpu.sh", "assets/deploy/data-key.sh", "assets/wrangler/package.json", "assets/wrangler/package-lock.json",
  "assets/licenses/uqr.txt",
]) must(`the package has no ${path}`, files.includes(`package/${path}`));
const said = JSON.parse(text("package.json"))?.version;
must(`package.json in the package says version ${said}`, said === version);
must(`the hub in the package does not carry version ${version}`, text("assets/router/worker.js").includes(`"${version}"`));
const digests = JSON.parse(text("release-digests.json"));
must(`release-digests.json in the package is for version ${digests?.version}`, digests?.version === version);
must("release-digests.json in the package has other sums than the archives here", JSON.stringify(Object.entries(digests?.archives ?? {}).sort()) === JSON.stringify(Object.entries(sums)));
must("release-digests.json beside the package is another one", text("release-digests.json") === readFileSync(join(dir, "release-digests.json"), "utf8"));
must(`release-digests.json in the package names the server image ${digests?.image?.reference}`, digests?.image?.tag === version);

for (const what of bad) console.error(`not right: ${what}`);
if (bad.length > 0) process.exit(1);
console.log(`One release, version ${version} everywhere: ${archives.length} archives, the package, their sums${ran === "" ? "" : ", and the program for this computer runs"}.`);
if (!windows) console.log("No programs for Windows: nobody signed them (docs/RELEASING.md).");
if (/:0+$/.test(digests.image.digest)) console.log("No server image: from this folder `npx lunafold add` does not work.");
