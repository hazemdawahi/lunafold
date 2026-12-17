// The pinned wrangler CLI (cloudflare.md §5; config.md §4). Runs with an allowlisted environment so stray variables
// (a CLOUDFLARE_* of another project, or a variable that overrides a secrets-file value) cannot leak in.
import { join } from "node:path";
import { SetupError } from "../errors.ts";
import { asObject, asString } from "./http.ts";
import type { Exec, Fs, Wrangler, WranglerDeployArgs, WranglerWhoami } from "./types.ts";

const PASSTHROUGH = [
  "PATH",
  "HOME",
  "USER",
  "LOGNAME",
  "SHELL",
  "TMPDIR",
  "LANG",
  "LC_ALL",
  "LC_CTYPE",
  "TERM",
  "XDG_CONFIG_HOME",
  "HTTPS_PROXY",
  "HTTP_PROXY",
  "NO_PROXY",
  "https_proxy",
  "http_proxy",
  "no_proxy",
  "NODE_EXTRA_CA_CERTS",
];

export interface WranglerRunnerConfig {
  exec: Exec;
  fs: Fs;
  /** node executable and wrangler's `bin/wrangler.js`. */
  node: string;
  wranglerJs: string;
  baseEnv: Readonly<Record<string, string | undefined>>;
  tmpdir: string;
  /** A scoped API token (held in memory) instead of the OAuth login. */
  apiToken: string | null;
  accountId: string | null;
}

export function wranglerEnv(cfg: Pick<WranglerRunnerConfig, "baseEnv" | "apiToken" | "accountId">): Record<string, string> {
  const env: Record<string, string> = {};
  for (const k of PASSTHROUGH) {
    const v = cfg.baseEnv[k];
    if (v !== undefined) env[k] = v;
  }
  env.WRANGLER_SEND_METRICS = "false";
  // wrangler 4.175.0 accepts only "true"/"false" here (config.md §4 says `=1`; see docs/build/C2.md).
  if (cfg.apiToken !== null) env.CLOUDFLARE_API_TOKEN = cfg.apiToken;
  else env.CLOUDFLARE_AUTH_USE_KEYRING = "true";
  if (cfg.accountId !== null) env.CLOUDFLARE_ACCOUNT_ID = cfg.accountId;
  return env;
}

function failure(what: string, r: { code: number; stdout: string; stderr: string }): SetupError {
  const tail = `${r.stderr}\n${r.stdout}`.trim().split("\n").slice(-12).join("\n");
  return new SetupError("wrangler_failed", `wrangler ${what} failed (exit ${r.code}).\n${tail}`);
}

function parseJsonOutput(stdout: string): unknown {
  // wrangler may print banners before the JSON; take the first line that starts a JSON value.
  const start = stdout.search(/^[{[]/m);
  if (start < 0) return null;
  try {
    return JSON.parse(stdout.slice(start));
  } catch {
    return null;
  }
}

export function wranglerCli(cfg: WranglerRunnerConfig): Wrangler {
  const env = wranglerEnv(cfg);
  // A clean working directory: wrangler reads a wrangler config from the cwd and its parents.
  let workDir: Promise<string> | null = null;
  const cwd = () => (workDir ??= cfg.fs.mkdtemp(join(cfg.tmpdir, "lunafold-wrangler-")));
  const run = async (args: string[], opts: { stdin?: string; inherit?: boolean; cwd?: string; env?: Record<string, string> } = {}) =>
    cfg.exec.run(cfg.node, [cfg.wranglerJs, ...args], {
      env: opts.env ?? env,
      cwd: opts.cwd ?? (await cwd()),
      ...(opts.stdin !== undefined ? { stdin: opts.stdin } : {}),
      ...(opts.inherit ? { inherit: true } : {}),
    });

  return {
    async whoami(): Promise<WranglerWhoami> {
      const r = await run(["whoami", "--json"]);
      // With CLOUDFLARE_AUTH_USE_KEYRING=true, wrangler 4.175.0 moves a plaintext login into its keyring store and warns
      // "Migrated credentials from <file> into <file> (key in …). The plaintext file has been deleted."
      const migrated = /Migrated credentials from .+The plaintext file has been deleted\./.test(`${r.stderr}\n${r.stdout}`);
      const o = asObject(parseJsonOutput(r.stdout));
      if (o.loggedIn === false) return { loggedIn: false, email: null, accounts: [] };
      if (r.code !== 0 || o.loggedIn !== true) throw failure("whoami", r);
      const accounts = (Array.isArray(o.accounts) ? o.accounts : []).map(asObject).flatMap((a) => {
        const id = asString(a.id);
        return id === null ? [] : [{ id, name: asString(a.name) ?? id }];
      });
      return { loggedIn: true, email: asString(o.email), accounts, ...(migrated ? { migratedPlaintextLogin: true } : {}) };
    },
    async login() {
      const r = await run(["login"], { inherit: true });
      if (r.code !== 0) throw failure("login", r);
    },
    async logout() {
      const r = await run(["logout"]);
      if (r.code !== 0) throw failure("logout", r);
    },
    async authToken() {
      const r = await run(["auth", "token", "--json"]);
      const o = asObject(parseJsonOutput(r.stdout));
      const token = asString(o.token);
      if (r.code !== 0 || token === null) {
        if (o.type === "api_key") {
          throw new SetupError(
            "cloudflare_global_key",
            "wrangler is using a Global API Key, which setup does not use.",
            "Run `npx wrangler logout`, or set CLOUDFLARE_API_TOKEN to a scoped API token.",
          );
        }
        throw failure("auth token", r);
      }
      return token;
    },
    async deploy(args: WranglerDeployArgs) {
      const outDir = await cfg.fs.mkdtemp(join(cfg.tmpdir, "lunafold-wrangler-out-"));
      const outFile = join(outDir, "output.jsonl");
      try {
        const argv = ["deploy", "--config", args.configPath];
        if (args.secretsFile !== null) argv.push("--secrets-file", args.secretsFile);
        if (args.upgrade) argv.push("--durable-objects-code-update-mode", "immediate");
        const r = await run(argv, {
          inherit: true,
          cwd: args.dir,
          env: { ...env, CLOUDFLARE_ACCOUNT_ID: args.accountId, WRANGLER_OUTPUT_FILE_PATH: outFile },
        });
        if (r.code !== 0) throw failure("deploy", r);
        const lines = ((await cfg.fs.readText(outFile)) ?? "").split("\n").filter((l) => l.trim() !== "");
        for (const line of lines.reverse()) {
          let entry: Record<string, unknown>;
          try {
            entry = asObject(JSON.parse(line));
          } catch {
            continue;
          }
          if (entry.type === "deploy") {
            const targets = Array.isArray(entry.targets) ? entry.targets.filter((t): t is string => typeof t === "string") : [];
            return { targets, versionId: asString(entry.version_id) };
          }
        }
        return { targets: [], versionId: null };
      } finally {
        await cfg.fs.remove(outDir);
      }
    },
    async putSecrets({ workerName, accountId, secrets }) {
      const r = await run(["secret", "bulk", "--name", workerName], {
        stdin: JSON.stringify(secrets),
        env: { ...env, CLOUDFLARE_ACCOUNT_ID: accountId },
      });
      if (r.code !== 0) throw failure("secret bulk", r);
    },
  };
}
