// Claude's ACP adapter on the Mac (agents.md §2.1, D-111): the runner's lockfile install (machine.md §1.7) with the same
// npm flags, into ~/.lunafold/agents/claude-agent-acp/<claudeAgentAcpVersion>/, where the daemon starts it. A tree
// exists under that name only complete: built in `.<version>.partial`, marked last, then renamed into place.
import { join } from "node:path";
import { DEFAULTS } from "../contract.ts";
import type { Fs } from "../io/types.ts";
import { sha256Hex } from "./tokens.ts";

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
 * no check for a newer npm (a registry request, and a notice at the end of the output a failure shows).
 */
export const npmCiArgs = (prefix: string, globalconfig: string): string[] => [
  "ci",
  "--omit=dev",
  "--no-audit",
  "--no-fund",
  "--no-update-notifier",
  "--userconfig",
  "/dev/null",
  "--globalconfig",
  globalconfig,
  "--ignore-scripts",
  "--omit=optional",
  "--prefix",
  prefix,
];

/** The owner's variables npm gets besides `PATH`: a proxy and its certificate authority, none of npm's own settings. */
export const NPM_PASSTHROUGH = ["HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "NODE_EXTRA_CA_CERTS"];

/** npm's whole environment: `PATH`, `HOME`, its temporary cache and those of `NPM_PASSTHROUGH` the owner set. */
export function npmEnv(owner: Readonly<Record<string, string | undefined>>, home: string, cache: string): Record<string, string> {
  const env: Record<string, string> = { PATH: owner.PATH ?? "/usr/bin:/bin", HOME: home, npm_config_cache: cache };
  for (const name of NPM_PASSTHROUGH) {
    const value = owner[name];
    if (value !== undefined && value !== "") env[name] = value;
  }
  return env;
}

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

/** The hint for each cause; "then re-run setup" follows. */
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

/**
 * The requests npm's debug logs in `cache` (`_logs/<time>-debug-<n>.log`) say failed, oldest first, as `GET <url>
 * attempt <n> failed with <code>`; none when there is no log or it cannot be read.
 */
export async function failedRequests(fs: Fs, cache: string): Promise<string[]> {
  const logs = join(cache, "_logs");
  try {
    const failed: string[] = [];
    for (const name of (await fs.readdir(logs)).filter((n) => /-debug-\d+\.log$/.test(n)).sort()) {
      const text = (await fs.readText(join(logs, name))) ?? "";
      for (const m of text.matchAll(/ fetch (\S+ \S+ attempt \d+ failed with \S+)/g)) failed.push(m[1] ?? "");
    }
    return failed;
  } catch {
    return [];
  }
}

/** A folder named like an adapter version (`<root>/<version>`); leftovers start with a dot. */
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
