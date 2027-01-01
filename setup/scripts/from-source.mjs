#!/usr/bin/env node
// Builds setup from this folder with all that it installs but the program: the web app, the hub and setup itself. It uploads
// nothing. One line that is the same on every system (docs/guide/early-version.md): a PC has no make, and its shells read
// quotes in their own way.
import { spawnSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { sourceVersion } from "./source-version.mjs";

const root = join(import.meta.dirname, "../..");
const version = sourceVersion(root);

function run(folder, command, args = [], options = {}) {
  const env = { ...process.env, WRANGLER_SEND_METRICS: "false" };
  const { status } = spawnSync(command, args, { cwd: join(root, folder), env, stdio: "inherit", ...options });
  if (status !== 0) process.exit(status ?? 1);
}
// On Windows npm is a script, which only a shell starts.
const npm = (folder, what) => run(folder, `npm ${what}`, [], { shell: true });

npm("router/web", "ci");
npm("router/web", "run build");
// Cloudflare's tool as setup installs it: the whole one does not install on a PC with an Arm processor.
npm("setup/wrangler", "ci --ignore-scripts");
npm("router", "ci --omit=dev");
const tool = join(root, "setup/wrangler/node_modules/wrangler/bin/wrangler.js");
run("router", process.execPath, [tool, "deploy", "--dry-run", "--outdir", "dist", "--define", `LUNAFOLD_ROUTER_VERSION:"${version}"`]);
npm("setup", "ci --ignore-scripts");
npm("setup", "run build");
npm("setup", "run package-assets");
// What setup calls itself (src/open-run.ts). It is not in git and not in the package, so neither a pull nor a release meets it.
writeFileSync(join(root, "setup/source-version"), `${version}\n`);
