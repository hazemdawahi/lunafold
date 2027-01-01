// The test hub's wrangler config, and the test hub on this computer: `--local` runs the whole test under `wrangler dev`,
// with no account, so that a person can try it first.
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { REPO_ROOT } from "../../src/paths.ts";
import { ManagedProcess } from "../../src/proc.ts";
import { deriveWranglerConfig } from "../../src/router.ts";
import { makeCertificates, trustCa } from "../../src/tls.ts";

export const WRANGLER = join(REPO_ROOT, "router", "node_modules", "wrangler", "bin", "wrangler.js");

export interface HubConfig {
  /** The Worker's name, also the bucket's. */
  name: string;
  /** `https://<host>`: the only address that the hub's sign-in accepts. */
  origin: string;
  /** Whether contents go to an R2 bucket. Without one the hub keeps them itself. */
  bucket: boolean;
  accountId?: string;
  vars?: Record<string, string>;
}

/** The variables of wrangler's own process: nothing of the person's other sign-ins or settings gets in. */
export function wranglerEnv(home: string): Record<string, string> {
  mkdirSync(home, { recursive: true, mode: 0o700 });
  const keep = ["PATH", "TMPDIR", "TEMP", "TMP", "SystemRoot", "LANG", "DISPLAY", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "NODE_EXTRA_CA_CERTS"];
  const env = Object.fromEntries(keep.flatMap((k) => (process.env[k] === undefined ? [] : [[k, process.env[k]]])));
  return {
    ...env,
    HOME: home,
    USERPROFILE: home,
    XDG_CONFIG_HOME: join(home, ".config"),
    // The sign-in goes into a file in `home` and never into the person's Keychain.
    CLOUDFLARE_AUTH_USE_KEYRING: "false",
    WRANGLER_SEND_METRICS: "false",
    WRANGLER_HIDE_BANNER: "true",
    CLOUDFLARE_CF_FETCH_ENABLED: "false",
    MINIFLARE_CACHE_DIR: join(home, "cache"),
    // As in src/router.ts: a busy Mac tells of new files late, and `wrangler dev` would start the hub anew for them.
    ...(process.platform === "darwin" ? { CHOKIDAR_USEPOLLING: "1", CHOKIDAR_INTERVAL: "500" } : {}),
  };
}

/** Writes wrangler.json for the test hub into `dir`: the repository's own config, with the free plan and this run's names. */
export function writeConfig(dir: string, o: HubConfig): string {
  const web = join(dir, "web");
  mkdirSync(web, { recursive: true, mode: 0o700 });
  writeFileSync(join(web, "index.html"), "<!doctype html><title>A test</title><p>A test of Lunafold. It is gone in a few hours.</p>\n");
  // The hour of work is sessions that Lunafold runs itself, which nobody else's hub does (contracts/config.md §3, launch.md).
  const vars = { LUNAFOLD_SESSIONS: "on", LUNAFOLD_AWAKE: "all", LUNAFOLD_PLAN: "free", LUNAFOLD_MACHINE_PROVIDER: "own", LUNAFOLD_STORAGE: o.bucket ? "r2" : "do", ...o.vars };
  const config = deriveWranglerConfig(o.origin, new URL(o.origin).hostname, vars, join(REPO_ROOT, "router"), web);
  Object.assign(config, { name: o.name, main: join(REPO_ROOT, "e2e", "real", "lib", "test-hub.js"), secrets: { required: ["LUNAFOLD_BOOTSTRAP_SHA256", "LUNAFOLD_TEST_KEY"] } });
  if (o.accountId !== undefined) config.account_id = o.accountId;
  // Cloudflare takes `limits` on the paid plan only.
  delete config.limits;
  if (o.bucket) config.r2_buckets = [{ binding: "BUCKET", bucket_name: o.name }];
  const path = join(dir, "wrangler.json");
  writeFileSync(path, `${JSON.stringify(config, null, 2)}\n`, { mode: 0o600 });
  return path;
}

/**
 * Starts the test hub on this computer, with its data in `dir`, so that a later start goes on with it. It runs the bundle
 * that a deploy would upload (or the one in `bundle`), so no edit in the repository touches it while it runs.
 */
export function startHere(dir: string, o: HubConfig, port: number, secrets: Record<string, string>, bundle?: Uint8Array): { process: ManagedProcess; caFile: string } {
  const env = { ...wranglerEnv(join(dir, "home")), NO_COLOR: "1", FORCE_COLOR: "0" };
  const config = writeConfig(join(dir, "worker"), o);
  const main = join(dirname(config), "bundle", "test-hub.js");
  mkdirSync(dirname(main), { recursive: true });
  if (bundle === undefined) execFileSync(process.execPath, [WRANGLER, "deploy", "--dry-run", "--config", config, "--outdir", dirname(main)], { env, stdio: ["ignore", "ignore", "pipe"] });
  else writeFileSync(main, bundle);
  writeFileSync(config, JSON.stringify({ ...(JSON.parse(readFileSync(config, "utf8")) as object), main, no_bundle: true, find_additional_modules: false }));
  writeFileSync(join(dirname(config), ".dev.vars"), Object.entries(secrets).map(([k, v]) => `${k}=${v}\n`).join(""), { mode: 0o600 });

  const certs = makeCertificates(join(dir, "tls"));
  trustCa(certs.caPem);
  const args = [
    WRANGLER, "dev", "--config", config, "--ip", "127.0.0.1", "--port", String(port), "--inspector-ip", "127.0.0.1", "--inspector-port", String(port + 1),
    "--local-protocol", "https", "--https-key-path", certs.keyPath, "--https-cert-path", certs.certPath,
    "--persist-to", join(dir, "data"), "--show-interactive-dev-session=false",
  ];
  return { process: new ManagedProcess("the test hub", { command: process.execPath, args, env, cwd: dir, logFile: join(dir, "hub.log") }), caFile: certs.caCertPath };
}
