// Claude's ACP adapter on the Mac (agents.md §2.1, D-111): the runner's lockfile install (machine.md §1.7) with the same
// npm flags, into ~/.lunafold/agents/claude-agent-acp/<claudeAgentAcpVersion>/, where the daemon starts it. What it
// shares with Cloudflare's tool (steps/npm-tree.ts) stands here too.
import { join } from "node:path";
import { DEFAULTS } from "../contract.ts";
import type { Fs } from "../io/types.ts";
import { pathOf } from "./clean-path.ts";
import { sha256Hex } from "./tokens.ts";
import { onWindows, windowsEnv } from "./windows.ts";

export const ACP_VERSION = DEFAULTS.claudeAgentAcpVersion;
/** The adapter's package in a tree; the daemon runs its `dist/index.js` (agents.md §2.2). */
export const ACP_PACKAGE_DIR = "node_modules/@agentclientprotocol/claude-agent-acp";
/** Written last into a complete tree: the key of the lockfile it came from (the runner's marker). */
export const INSTALL_MARKER = ".lunafold-install";
/** What a tree takes on disk (0.118.1 without optional packages: 80 MB). */
export const ACP_SIZE = "about 80 MB";

/** The marker's key, as the runner's `lockfileKey`: another lockfile installs again. */
export const lockfileKey = (lock: Uint8Array): string => `lockfile sha256:${sha256Hex(lock)}`;

/**
 * The runner's `npm ci` for the adapter (machine.md §1.7): only what the lockfile pins, checked against its integrity
 * hashes; no dev or optional packages (the optional ones are the Agent SDK's own `claude` binaries: the daemon gives
 * the adapter the owner's Claude Code in `CLAUDE_CODE_EXECUTABLE`); no install scripts; no npmrc but an empty global one;
 * no check for a newer npm (a registry request, and a notice at the end of the output a failure shows). Cloudflare's
 * tool takes its optional packages, and a user's npmrc that setup wrote (config.md §7).
 */
export const npmCiArgs = (
  prefix: string,
  globalconfig: string,
  { userconfig = "/dev/null", optional = false }: { userconfig?: string | undefined; optional?: boolean | undefined } = {},
): string[] => [
  "ci",
  "--omit=dev",
  "--no-audit",
  "--no-fund",
  "--no-update-notifier",
  "--userconfig",
  userconfig,
  "--globalconfig",
  globalconfig,
  "--ignore-scripts",
  ...(optional ? [] : ["--omit=optional"]),
  "--prefix",
  prefix,
];

/** The owner's variables npm gets besides `PATH`: a proxy and its certificate authority, none of npm's own settings. */
export const NPM_PASSTHROUGH = ["HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "NODE_EXTRA_CA_CERTS"];

/** With these, and with these two of `NODE_OPTIONS`, Node takes the certificates of the system. */
const SYSTEM_CA = ["NODE_USE_SYSTEM_CA", "SSL_CERT_FILE", "SSL_CERT_DIR"];
const SYSTEM_CA_FLAGS = ["--use-system-ca", "--use-openssl-ca"];

/** The owner's way to the network, those he set, for npm and for Cloudflare's tool: a proxy and the certificates he trusts. */
export function networkEnv(owner: Readonly<Record<string, string | undefined>>): Record<string, string> {
  const env: Record<string, string> = {};
  for (const name of [...NPM_PASSTHROUGH, ...SYSTEM_CA]) {
    const value = owner[name];
    if (value !== undefined && value !== "") env[name] = value;
  }
  const flags = (owner.NODE_OPTIONS ?? "").split(/\s+/).filter((flag) => SYSTEM_CA_FLAGS.includes(flag));
  if (flags.length > 0) env.NODE_OPTIONS = flags.join(" ");
  return env;
}

/** npm's whole environment: `PATH`, `HOME`, its temporary cache, more threads than Node's four, and the owner's way to the network. */
export const npmEnv = (owner: Readonly<Record<string, string | undefined>>, home: string, cache: string): Record<string, string> => ({
  ...(onWindows() ? windowsEnv(owner, home) : {}),
  PATH: pathOf(owner) ?? "/usr/bin:/bin",
  HOME: home,
  npm_config_cache: cache,
  UV_THREADPOOL_SIZE: String(DEFAULTS.setupNpmThreads),
  ...networkEnv(owner),
});

/** What a failed install needs: the registry, files the owner may write, disk space, or what the error says. */
export type InstallCause = "network" | "permission" | "space" | "other";

/** A failed install step whose cause is known. */
export class InstallError extends Error {
  constructor(
    message: string,
    readonly needs: InstallCause,
    /** What to do instead of the cause's hint (INSTALL_HINTS). */
    readonly fix?: string,
  ) {
    super(message);
  }
}

/** The hint for each cause; "then run ..." follows. */
export const INSTALL_HINTS: Record<InstallCause, string> = {
  network: "Check that npm can reach registry.npmjs.org (behind a proxy, set HTTPS_PROXY, and NODE_EXTRA_CA_CERTS for its certificate)",
  permission: "Check that you own ~/.lunafold/agents and everything in it (a run with sudo leaves files that belong to root)",
  space: `Free some disk space (the adapter takes ${ACP_SIZE})`,
  other: "Fix the error above",
};

/** The cause the error codes in `text` name: npm's output, or the code and message of setup's own file operation. */
export function installCause(text: string): InstallCause {
  if (/\b(ENOSPC|EDQUOT)\b/.test(text)) return "space";
  if (/\b(EACCES|EPERM|EROFS)\b/.test(text)) return "permission";
  const network =
    /\b(ENOTFOUND|EAI_AGAIN|ECONNREFUSED|ECONNRESET|ETIMEDOUT|ENETUNREACH|EHOSTUNREACH|SELF_SIGNED_CERT_IN_CHAIN|DEPTH_ZERO_SELF_SIGNED_CERT|UNABLE_TO_GET_ISSUER_CERT_LOCALLY|UNABLE_TO_VERIFY_LEAF_SIGNATURE|CERT_HAS_EXPIRED)\b|\bcode E(407|5\d\d)\b|^npm (error|ERR!) network /m;
  return network.test(text) ? "network" : "other";
}

/**
 * The cause of a failed `npm ci`, from its output. Output that names no error code counts as the registry's: npm 10.9
 * prints only "Exit handler never called!" when it cannot reach it (a refused or reset connection, DNS, a proxy, a
 * certificate it does not trust), and only its debug log says why (`failedRequests`).
 */
export function npmFailureCause(output: string): InstallCause {
  const cause = installCause(output);
  return cause === "other" && !/^npm (error|ERR!) code /m.test(output) ? "network" : cause;
}

/** npm's debug logs in `cache` (`_logs/<time>-debug-<n>.log`), oldest first; "" when there is none or it cannot be read. */
async function debugLog(fs: Fs, cache: string): Promise<string> {
  const logs = join(cache, "_logs");
  try {
    const names = (await fs.readdir(logs)).filter((n) => /-debug-\d+\.log$/.test(n)).sort();
    return (await Promise.all(names.map((name) => fs.readText(join(logs, name))))).join("\n");
  } catch {
    return "";
  }
}

/** The requests that npm's debug logs in `cache` say failed, oldest first, as `GET <url> attempt <n> failed with <code>`. */
export const failedRequests = async (fs: Fs, cache: string): Promise<string[]> =>
  [...(await debugLog(fs, cache)).matchAll(/ fetch (\S+ \S+ attempt \d+ failed with \S+)/g)].map((m) => m[1] ?? "");

/**
 * How much an npm that installs with `cache` has got of the registry by now: more with each answer and each byte. null: it
 * waits for nothing there. Its log names each package that it asks for and each answer; what still comes lies in `tmp`.
 */
export async function fromRegistry(fs: Fs, cache: string): Promise<number | null> {
  const log = await debugLog(fs, cache);
  const asked = log.match(/ no local data for /g)?.length ?? 0;
  const answered = log.match(/ fetch GET \d+ /g)?.length ?? 0;
  const tmp = join(cache, "_cacache", "tmp");
  const names = await fs.readdir(tmp).catch(() => []);
  const sizes = await Promise.all(names.map(async (name) => (await fs.stat(join(tmp, name)).catch(() => null))?.size ?? 0));
  // An answer counts more than all bytes: a file that is whole, or that npm gave up, is no longer in `tmp`.
  return names.length === 0 && answered >= asked ? null : answered * 2 ** 32 + sizes.reduce((sum, size) => sum + size, 0);
}

/** A folder named like a version (`<root>/<version>`); leftovers start with a dot. */
export const isVersionName = (name: string): boolean => /^\d+\.\d+\.\d+([-+][0-9A-Za-z.-]+)?$/.test(name);

/** The key in `dir`'s marker, "" while `dir` is no complete tree. */
export async function treeKey(fs: Fs, dir: string): Promise<string> {
  return ((await fs.readText(join(dir, INSTALL_MARKER))) ?? "").trim();
}

/** What is wrong with the adapter in `dir`, or null when its entry is there at the pinned version. */
export async function adapterProblem(fs: Fs, dir: string): Promise<string | null> {
  if ((await fs.stat(join(dir, ACP_PACKAGE_DIR, "dist", "index.js")))?.isFile !== true) {
    return `${ACP_PACKAGE_DIR}/dist/index.js is missing`;
  }
  let version: unknown;
  try {
    version = (JSON.parse((await fs.readText(join(dir, ACP_PACKAGE_DIR, "package.json"))) ?? "") as { version?: unknown }).version;
  } catch {
    version = undefined;
  }
  return version === ACP_VERSION ? null : `it holds claude-agent-acp ${String(version)}, not ${ACP_VERSION}`;
}

/** Removes the `.<name>.partial` folders that interrupted runs and failed removals left in `root`. */
export async function removeLeftovers(fs: Fs, root: string): Promise<void> {
  for (const name of await fs.readdir(root)) {
    if (name.startsWith(".") && name.endsWith(".partial")) await fs.remove(join(root, name));
  }
}
