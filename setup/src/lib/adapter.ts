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
 * the adapter the owner's Claude Code in `CLAUDE_CODE_EXECUTABLE`); no install scripts; no npmrc but an empty global one.
 */
export const npmCiArgs = (prefix: string, globalconfig: string): string[] => [
  "ci",
  "--omit=dev",
  "--no-audit",
  "--no-fund",
  "--userconfig",
  "/dev/null",
  "--globalconfig",
  globalconfig,
  "--ignore-scripts",
  "--omit=optional",
  "--prefix",
  prefix,
];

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

/** Removes `.<name>.partial` folders that interrupted runs left in `root`. */
export async function removeLeftovers(fs: Fs, root: string): Promise<void> {
  for (const name of await fs.readdir(root)) {
    if (name.startsWith(".") && name.endsWith(".partial")) await fs.remove(join(root, name));
  }
}
