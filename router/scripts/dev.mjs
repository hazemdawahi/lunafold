// `npm run dev -- <wrangler dev flags>`: wrangler dev with wrangler.json. Wrangler refuses a missing assets directory,
// so until B2's build output (web/dist) exists an empty directory under .wrangler/ stands in for it; the config's
// assets settings (binding, run_worker_first, not_found_handling) still apply.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const args = ["dev", "--config", join(root, "wrangler.json"), ...process.argv.slice(2)];

if (!existsSync(join(root, "web", "dist"))) {
  const placeholder = join(root, ".wrangler", "empty-assets");
  mkdirSync(placeholder, { recursive: true });
  args.push("--assets", placeholder);
  console.error(`router: web/dist is not built yet, serving no static assets (${placeholder})`);
}

const child = spawn(join(root, "node_modules", ".bin", "wrangler"), args, { cwd: root, stdio: "inherit" });
for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"]) process.on(signal, () => child.kill(signal));
child.on("exit", (code, signal) => process.exit(code ?? (signal === null ? 0 : 1)));
