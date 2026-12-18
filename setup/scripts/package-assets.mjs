#!/usr/bin/env node
// Copies the prebuilt router bundle, the web build, the own-machine installer and the ACP adapter's lockfile into
// assets/ (architecture.md §4.2):
//   assets/router/worker.js    the single Worker module (wrangler.json has `no_bundle: true`, `main: "worker.js"`)
//   assets/router/web/         the web page build (Worker static assets)
//   assets/deploy/install.sh   deploy/install.sh, streamed over SSH and hashed into the one-liner (machine.md §6)
//   assets/acp/                machine/acp/package.json and package-lock.json, which setup installs the adapter from
//                              on the Mac as the machine does (agents.md §2.1)
// The release job runs it after `wrangler deploy --dry-run --outdir dist` in router/ and the web build in router/web/.
import { cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, statSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";

const here = dirname(fileURLToPath(import.meta.url));
const setupRoot = resolve(here, "..");
const repoRoot = resolve(setupRoot, "..");

function fail(message) {
  process.stderr.write(`package-assets: ${message}\n`);
  process.exit(1);
}

const { values } = parseArgs({
  options: {
    "router-dist": { type: "string", default: resolve(repoRoot, "router", "dist") },
    "web-dist": { type: "string", default: resolve(repoRoot, "router", "web", "dist") },
    entry: { type: "string", default: "index.js" },
    "install-sh": { type: "string", default: resolve(repoRoot, "deploy", "install.sh") },
    acp: { type: "string", default: resolve(repoRoot, "machine", "acp") },
    out: { type: "string", default: resolve(setupRoot, "assets") },
  },
});

const routerDist = resolve(values["router-dist"]);
const webDist = resolve(values["web-dist"]);
const installSh = resolve(values["install-sh"]);
const acp = resolve(values.acp);
const out = resolve(values.out);
const entry = values.entry;

if (!existsSync(join(routerDist, entry))) fail(`${join(routerDist, entry)} not found (build the router first)`);
// The Worker is uploaded as one module: anything else next to the entry would be lost. Source maps and the
// README.md that `wrangler deploy --outdir` writes are not modules.
const extra = readdirSync(routerDist).filter((n) => n !== entry && !n.endsWith(".map") && n !== "README.md");
if (extra.length > 0) fail(`unexpected files next to ${entry} in ${routerDist}: ${extra.join(", ")}`);
for (const required of ["index.html", "_headers"]) {
  const p = join(webDist, required);
  if (!existsSync(p) || !statSync(p).isFile()) fail(`${p} not found (build router/web first)`);
}
if (!existsSync(installSh) || !readFileSync(installSh, "utf8").startsWith("#!/bin/sh")) fail(`${installSh} is not install.sh`);
const acpJson = (f) => {
  try {
    return JSON.parse(readFileSync(join(acp, f), "utf8"));
  } catch {
    return null;
  }
};
if (acpJson("package.json")?.dependencies?.["@agentclientprotocol/claude-agent-acp"] === undefined) {
  fail(`${join(acp, "package.json")} is not the ACP adapter's package.json`);
}
if (acpJson("package-lock.json")?.packages?.["node_modules/@agentclientprotocol/claude-agent-acp"] === undefined) {
  fail(`${join(acp, "package-lock.json")} is not the ACP adapter's lockfile`);
}

rmSync(out, { recursive: true, force: true });
mkdirSync(join(out, "router"), { recursive: true });
mkdirSync(join(out, "deploy"), { recursive: true });
mkdirSync(join(out, "acp"), { recursive: true });
cpSync(join(routerDist, entry), join(out, "router", "worker.js"));
cpSync(webDist, join(out, "router", "web"), { recursive: true });
cpSync(installSh, join(out, "deploy", "install.sh"));
for (const f of ["package.json", "package-lock.json"]) cpSync(join(acp, f), join(out, "acp", f));

const count = (dir) =>
  readdirSync(dir, { withFileTypes: true }).reduce((n, e) => n + (e.isDirectory() ? count(join(dir, e.name)) : 1), 0);
process.stdout.write(
  `package-assets: router/worker.js, ${count(join(out, "router", "web"))} web files, deploy/install.sh and acp/ in ${out}\n`,
);
