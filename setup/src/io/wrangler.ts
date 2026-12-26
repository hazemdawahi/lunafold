// The pinned wrangler CLI (cloudflare.md §5; config.md §4). It runs with an allowlisted environment, so stray variables
// (a CLOUDFLARE_* of another project, or a variable that overrides a secrets-file value) cannot leak in, and with the
// folder of this run's own sign-in as its home, so it never sees the login of the person's own wrangler.
import { dirname, join } from "node:path";
import { DEFAULTS } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { INSTALL_MARKER, networkEnv } from "../lib/adapter.ts";
import { TEMP_PREFIXES, withTempDir } from "../lib/temp.ts";
import { onWindows, windowsEnv } from "../lib/windows.ts";
import { cleaned, oneLine } from "../ui/look.ts";
import { asObject, asString } from "./http.ts";
import type { Exec, ExecOptions, ExecResult, Fs, SignInEnd, Wrangler, WranglerDeployArgs, WranglerWhoami } from "./types.ts";

const PASSTHROUGH = [
  "PATH",
  "USER",
  "LOGNAME",
  "SHELL",
  "TMPDIR",
  "LANG",
  "LC_ALL",
  "LC_CTYPE",
  "TERM",
];

export interface WranglerRunnerConfig {
  exec: Exec;
  fs: Fs;
  /** node executable and wrangler's `bin/wrangler.js`. */
  node: string;
  wranglerJs: string;
  baseEnv: Readonly<Record<string, string | undefined>>;
  tmpdir: string;
  /** A scoped API token (held in memory) instead of a sign-in. */
  apiToken: string | null;
  accountId: string | null;
  /** The folder of this run's own sign-in (`WranglerMode.home`). */
  home: string | null;
  /** Gets what wrangler printed, for `--verbose`; never the answer of `auth token`. */
  show?: (text: string) => void;
}

/** `dir`: the folder it runs in. With an API token that is its home too: what wrangler writes down goes with it. */
export function wranglerEnv(cfg: Pick<WranglerRunnerConfig, "baseEnv" | "apiToken" | "accountId" | "home">, dir: string): Record<string, string> {
  const env = networkEnv(cfg.baseEnv);
  for (const k of PASSTHROUGH) {
    const v = cfg.baseEnv[k];
    if (v !== undefined) env[k] = v;
  }
  env.WRANGLER_SEND_METRICS = "false";
  env.WRANGLER_SEND_ERROR_REPORTS = "false";
  if (cfg.apiToken !== null) env.CLOUDFLARE_API_TOKEN = cfg.apiToken;
  else if (cfg.home === null) throw new Error("internal: wrangler has no sign-in");
  const home = cfg.home ?? dir;
  if (onWindows()) Object.assign(env, windowsEnv(cfg.baseEnv, home));
  // wrangler 4.175.0 accepts only "true" and "false" for its keyring.
  Object.assign(env, { HOME: home, XDG_CONFIG_HOME: home, CLOUDFLARE_AUTH_USE_KEYRING: "false" });
  if (cfg.accountId !== null) env.CLOUDFLARE_ACCOUNT_ID = cfg.accountId;
  return env;
}

/**
 * Loaded into wrangler while it waits for the person: it ends when setup does (`ExecOptions.tied`). Without it a setup that
 * was killed would leave it waiting, and a late Allow would write a login that nobody ends.
 */
const ENDS_WITH_SETUP = 'data:text/javascript,process.stdin.on("end",()=>process.exit(1)).resume().unref()';

/** Lines around an error that say nothing about it. */
const NOISE = /Logs were written to|If you think this is a bug|^Enable debug logging|^To learn more/;

/** Cloudflare refused it with a code, or wrangler says in many words that the network failed: the tool itself is not broken. */
const NOT_THE_TOOL = /\[code: \d+\]|connectivity/;

/**
 * What wrangler says went wrong: the line with Cloudflare's code, else the first line of its last error, else the error
 * that ended it, else its last line.
 */
export function whyOf(r: Pick<ExecResult, "stdout" | "stderr">): string | null {
  const text = cleaned(`${r.stdout}\n${r.stderr}`);
  const error = text.lastIndexOf("[ERROR]");
  const lines = text
    .slice(error < 0 ? 0 : error + "[ERROR]".length)
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l !== "" && !NOISE.test(l));
  const ended = lines.find((l) => /^\w*Error\b[^:]*: /.test(l)) ?? lines.at(-1);
  return lines.find((l) => /\[code: \d+\]$/.test(l)) ?? (error < 0 ? ended : lines[0]) ?? null;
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

/** Cloudflare's codes for an API token that it does not know, or that is none. */
const TOKEN_REFUSED = /\[code: (?:1000|6003|6111|9109|10000)\]/;
const CANNOT_LIST_ACCOUNTS = /Failed to automatically retrieve account IDs/;

/** How a sign-in ends, by the words of wrangler 4.175.0; the exit status is 1 for all of them. */
const ENDS = [
  // 120 s for the browser, 300 s for a code.
  ["timed_out", /Timed out waiting for authorization code|Device code expired|Device authorization timed out|Gave up waiting for device authorization/],
  ["refused", /Consent denied/],
  ["port_in_use", /because the port is already in use/],
] as const;

/** Each one whole, with what follows it: output comes in pieces. */
const BROWSER_LINK = /Visit this link to authenticate: (https:\/\/\S+)\s/;
const DEVICE_LINK = /please visit:\s+(https:\/\/\S+)\s+and enter the code:\s+(\S+)\s/;

function linkIn(printed: string, way: "browser" | "device"): { link: string; code: string | null } | null {
  const [, link, code] = (way === "browser" ? BROWSER_LINK : DEVICE_LINK).exec(printed) ?? [];
  if (link === undefined) return null;
  if (code === undefined) return { link, code: null };
  const withCode = new URL(link);
  withCode.searchParams.set("user_code", code);
  return { link: withCode.href, code };
}

export function wranglerCli(cfg: WranglerRunnerConfig): Wrangler {
  /** Where setup installed it (steps/npm-tree.ts). */
  const tree = join(dirname(cfg.wranglerJs), "../../..");
  /** A call failed. When the tool may be damaged, its mark goes, and "run the same command again" installs it anew (D-921). */
  const distrust = async (r: ExecResult): Promise<void> => {
    if (!NOT_THE_TOOL.test(`${r.stdout}\n${r.stderr}`)) await cfg.fs.remove(join(tree, INSTALL_MARKER)).catch(() => undefined);
  };
  const failure = async (command: string, r: ExecResult): Promise<SetupError> => {
    await distrust(r);
    const why = whyOf(r);
    return new SetupError(
      "wrangler_failed",
      `Cloudflare's tool failed: \`wrangler ${command}\` ended with ${r.code}.`,
      "run the same command again. It goes on from here.",
      why === null ? {} : { why },
    );
  };
  /** `env`: what this call gets beside the variables of every one. */
  const quietly = (args: string[], { cwd, env, ...opts }: ExecOptions = {}): Promise<ExecResult> => {
    const at = async (dir: string) => {
      // wrangler reads a config from the folder it runs in, else from the nearest one above it.
      if (cwd === undefined) await cfg.fs.writeFileAtomic(join(dir, "wrangler.json"), "{}\n", 0o600);
      const node = opts.tied === true ? ["--import", ENDS_WITH_SETUP] : [];
      return cfg.exec.run(cfg.node, [...node, cfg.wranglerJs, ...args], { env: { ...wranglerEnv(cfg, dir), ...env }, cwd: dir, ...opts });
    };
    const dir = cwd ?? cfg.home;
    return dir === null ? withTempDir(cfg.fs, cfg.tmpdir, TEMP_PREFIXES.wrangler, at) : at(dir);
  };
  const run = async (args: string[], opts?: ExecOptions): Promise<ExecResult> => {
    const r = await quietly(args, opts);
    const text = `${r.stdout}\n${r.stderr}`.trim();
    if (text !== "") cfg.show?.(text);
    return r;
  };

  return {
    version() {
      return withTempDir(cfg.fs, cfg.tmpdir, TEMP_PREFIXES.wrangler, async (home) => {
        const says = async (js: string): Promise<string | null> => {
          const env = wranglerEnv({ ...cfg, apiToken: null, accountId: null, home }, home);
          const r = await cfg.exec.run(cfg.node, [js, "--version"], { env, cwd: home, timeoutMs: DEFAULTS.setupToolTimeoutMs });
          return r.code === 0 ? r.stdout.trim() || null : null;
        };
        // `deploy` starts esbuild's program, and wrangler answers without it.
        return (await says(join(tree, "node_modules/esbuild/bin/esbuild"))) === null ? null : says(cfg.wranglerJs);
      });
    },
    async whoami(): Promise<WranglerWhoami> {
      const r = await run(["whoami", "--json"]);
      const o = asObject(parseJsonOutput(r.stdout));
      const signedOut: WranglerWhoami = { loggedIn: false, email: null, accounts: [] };
      if (o.loggedIn === false) return signedOut;
      if (r.code !== 0 || o.loggedIn !== true) {
        const said = `${r.stdout}\n${r.stderr}`;
        // It is signed in, but the right to list accounts is missing.
        if (CANNOT_LIST_ACCOUNTS.test(said)) {
          return { loggedIn: true, email: null, accounts: [], ...(cfg.apiToken === null ? { permissions: [] } : {}) };
        }
        if (cfg.apiToken !== null && TOKEN_REFUSED.test(said)) return signedOut;
        throw await failure("whoami", r);
      }
      const accounts = (Array.isArray(o.accounts) ? o.accounts : []).map(asObject).flatMap((a) => {
        const id = asString(a.id);
        return id === null ? [] : [{ id, name: oneLine(asString(a.name) ?? "") || id }];
      });
      const permissions = Array.isArray(o.tokenPermissions) ? o.tokenPermissions.filter((p): p is string => typeof p === "string") : null;
      return { loggedIn: true, email: asString(o.email), accounts, ...(permissions === null ? {} : { permissions }) };
    },
    async login({ permissions, way, onLink, signal }): Promise<SignInEnd> {
      let printed = "";
      let hold: NodeJS.Timeout | undefined;
      const onOutput = (text: string, stream: "stdout" | "stderr") => {
        if (stream === "stderr" || hold !== undefined) return;
        printed += text;
        const found = linkIn(printed, way);
        if (found === null) return;
        // wrangler prints the browser's link before it knows that its port is in use, and ends 12 to 22 ms after it.
        hold = setTimeout(() => onLink(found.link, found.code), way === "browser" ? DEFAULTS.setupLinkHoldMs : 0);
      };
      // --scopes takes all that follows it.
      const args = ["login", ...(way === "device" ? ["--device"] : []), "--browser=false", "--scopes", ...permissions];
      let r: ExecResult;
      try {
        r = await run(args, { onOutput, signal, tied: true });
      } finally {
        clearTimeout(hold);
      }
      if (r.stopped === true) return { end: "stopped" };
      if (r.code === 0) return { end: "signed_in" };
      const end = ENDS.find(([, words]) => words.test(`${r.stdout}\n${r.stderr}`))?.[0];
      if (end !== undefined) return { end };
      await distrust(r);
      return { end: "failed", status: r.code, why: whyOf(r) };
    },
    async logout() {
      const r = await run(["logout"], { timeoutMs: DEFAULTS.setupSignOutTimeoutMs });
      if (r.code !== 0) throw new SetupError("wrangler_failed", "The sign-out did not work.");
    },
    async authToken() {
      const r = await quietly(["auth", "token", "--json"]);
      const o = asObject(parseJsonOutput(r.stdout));
      if (o.type === "api_key") {
        throw new SetupError(
          "cloudflare_global_key",
          "wrangler is using a Global API Key, which setup does not use.",
          "set CLOUDFLARE_API_TOKEN to a scoped API token.",
        );
      }
      const token = asString(o.token);
      // What it printed may hold the token: only its status is told.
      if (r.code !== 0 || token === null) {
        await distrust(r);
        throw new SetupError("wrangler_failed", `Cloudflare's tool failed: \`wrangler auth token\` ended with ${r.code}.`);
      }
      return token;
    },
    deploy(args: WranglerDeployArgs) {
      return withTempDir(cfg.fs, cfg.tmpdir, TEMP_PREFIXES.wrangler, async (outDir) => {
        const outFile = join(outDir, "output.jsonl");
        const argv = ["deploy", "--config", args.configPath];
        if (args.secretsFile !== null) argv.push("--secrets-file", args.secretsFile);
        if (args.upgrade) argv.push("--durable-objects-code-update-mode", "immediate");
        const r = await run(argv, {
          cwd: args.dir,
          env: { CLOUDFLARE_ACCOUNT_ID: args.accountId, WRANGLER_OUTPUT_FILE_PATH: outFile },
        });
        if (r.code !== 0) throw await failure("deploy", r);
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
      });
    },
    async putSecrets({ workerName, accountId, secrets }) {
      const r = await run(["secret", "bulk", "--name", workerName], {
        stdin: JSON.stringify(secrets),
        env: { CLOUDFLARE_ACCOUNT_ID: accountId },
      });
      if (r.code !== 0) throw await failure("secret bulk", r);
    },
  };
}
