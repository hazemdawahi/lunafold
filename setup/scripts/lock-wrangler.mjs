#!/usr/bin/env node
// Writes setup/wrangler/: Cloudflare's tool as setup installs it (config.md §7, "Cloudflare's tool"), in the version that
// router/ deploys with. npm makes the lockfile. `workerd` and `sharp`, which only `wrangler dev` needs, are small folders
// in their place (D-918): the one for workerd has its version and date and no program.
//
//   npm run lock-wrangler     after a new wrangler in router/package.json; it asks npm's registry
//
// `wranglerVersion` in config.md §9, contracts/ts/src/index.ts and app/internal/contract/defaults.go changes with it.
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const out = join(root, "setup/wrangler");
const router = JSON.parse(readFileSync(join(root, "router/package-lock.json"), "utf8")).packages;
const wrangler = router["node_modules/wrangler"].version;
const workerd = router["node_modules/workerd"].version;
const [, year, month, day] = /^\d+\.(\d{4})(\d\d)(\d\d)\.\d+$/.exec(workerd) ?? [];
if (day === undefined) throw new Error(`workerd ${workerd} names no date`);

const json = (value) => `${JSON.stringify(value, null, 2)}\n`;
const files = {
  "package.json": json({
    name: "lunafold-wrangler",
    version: "0.0.0",
    private: true,
    dependencies: { sharp: "file:./sharp", workerd: "file:./workerd", wrangler },
    overrides: { sharp: "$sharp", workerd: "$workerd" },
  }),
  "workerd/package.json": json({ name: "workerd", version: "0.0.0", private: true, main: "index.js" }),
  "workerd/index.js": `// In the place of the runtime of \`wrangler dev\`, which setup never starts (scripts/lock-wrangler.mjs).\nmodule.exports = { default: "", compatibilityDate: "${year}-${month}-${day}", version: "${workerd}" };\n`,
  "sharp/package.json": json({ name: "sharp", version: "0.0.0", private: true }),
};
for (const [name, text] of Object.entries(files)) {
  mkdirSync(dirname(join(out, name)), { recursive: true });
  writeFileSync(join(out, name), text);
}

// No npm setting of whoever runs it reaches the lockfile.
const none = mkdtempSync(join(tmpdir(), "lunafold-lock-"));
try {
  const args = ["install", "--package-lock-only", "--ignore-scripts", "--no-audit", "--no-fund", "--no-update-notifier"];
  const { status, error } = spawnSync("npm", [...args, "--userconfig", join(none, "user"), "--globalconfig", join(none, "global")], {
    cwd: out,
    stdio: "inherit",
    env: { PATH: process.env.PATH, HOME: none },
  });
  if (error !== undefined) throw error;
  if (status !== 0) process.exit(status ?? 1);
} finally {
  rmSync(none, { recursive: true, force: true });
}
process.stdout.write(`lock-wrangler: wrangler ${wrangler} in ${out}\n`);
