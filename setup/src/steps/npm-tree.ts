// A program from npm that setup installs from a lockfile in its own package: Claude's ACP adapter (agents.md §2.1) and
// Cloudflare's tool (config.md §7). A tree exists under its version's name only complete: built in `.<version>.partial`,
// marked last, then renamed into place.
import { dirname, join } from "node:path";
import type { Ctx } from "../context.ts";
import { tail } from "../io/tools.ts";
import { failedRequests, INSTALL_MARKER, InstallError, npmCiArgs, npmEnv, npmFailureCause } from "../lib/adapter.ts";
import { realPath } from "../lib/clean-path.ts";
import type { NpmSettings } from "../lib/npm-settings.ts";
import { TEMP_PREFIXES, withTempDir } from "../lib/temp.ts";
import { platformOf } from "../platform/index.ts";

export interface NpmTree {
  /** It lies in `<root>/<version>`. */
  root: string;
  version: string;
  /** What npm installs from, by its path in the tree: package.json and package-lock.json among them. */
  files: Readonly<Record<string, Uint8Array>>;
  /** The marker's text: another one installs again. */
  key: string;
  /** Its optional packages too. */
  optional?: true;
  /** The owner's way to the registry; without it npm gets no setting of his. */
  settings?: NpmSettings;
  timeoutMs: number;
  /** Hears whether the registry is silent, and then one that stays so ends the install (`Npm.run`). */
  silent?: (is: boolean) => void;
  /** All that npm wrote is on disk before the tree takes its name. */
  flush: boolean;
  /** What is wrong with the tree in `dir`, or null. */
  problem: (dir: string) => Promise<string | null>;
}

/** Where the tree is built, and where the one that it replaces waits for its end. */
export const partOf = (root: string, version: string) => ({ staging: join(root, `.${version}.partial`), old: join(root, `.${version}.old.partial`) });

/** Installs the tree, or fails with what npm or a file operation said. Answers why the tree that it replaced could not go, or null. */
export async function installTree({ io }: Ctx, tree: NpmTree): Promise<Error | null> {
  const { root, version, settings, timeoutMs } = tree;
  const dir = join(root, version);
  const { staging, old } = partOf(root, version);
  await io.fs.mkdir(root, 0o755);
  // This version's leftovers (the others' cannot block the install).
  await io.fs.remove(staging);
  await io.fs.remove(old);
  await io.fs.mkdir(staging, 0o755);
  for (const [name, data] of Object.entries(tree.files)) {
    if (name.includes("/")) await io.fs.mkdir(dirname(join(staging, name)), 0o755);
    await io.fs.writeFileAtomic(join(staging, name), data, 0o644);
  }
  const started = io.clock.now();
  const r = await withTempDir(io.fs, io.sys.tmpdir, TEMP_PREFIXES.npm, async (tmp) => {
    const empty = join(tmp, "empty.npmrc");
    await io.fs.writeFileAtomic(empty, "", 0o444);
    // On Windows npm would take the usual `/dev/null` for a file on the disk, which anybody can put there.
    let userconfig = platformOf(io).os === "windows" ? empty : undefined;
    if (settings !== undefined) await io.fs.writeFileAtomic((userconfig = join(tmp, "npmrc")), settings.npmrc, 0o600);
    // As on the machine: npm's cache goes once the install is done.
    const cache = join(tmp, "cache");
    const env = { ...settings?.env, ...npmEnv(io.sys.env, io.sys.home, cache) };
    // The real folder: from 11.14 on npm takes one behind a link, such as a home folder that lies elsewhere, for another package.
    const args = npmCiArgs(realPath(staging), empty, { userconfig, optional: tree.optional });
    const run = await io.npm.run(args, { env, cwd: staging, timeoutMs, silent: tree.silent });
    // npm's log goes with the cache, and it may be all that says why npm failed.
    return { ...run, failed: run.code === 0 ? [] : await failedRequests(io.fs, cache) };
  });
  if (r.code !== 0) {
    if (r.stopped === true) throw new InstallError("npm waited for the registry, and nothing came.", "network");
    if (io.clock.now() - started >= timeoutMs) {
      throw new InstallError(`npm ci did not finish within ${timeoutMs / 60_000} minutes.`, "network");
    }
    // npm's log goes with its temporary cache: the line naming it is left out, the last request it says failed is shown.
    const output = { ...r, stderr: r.stderr.replace(/^.*A complete log of this run can be found in.*$/gm, "") };
    const logged = r.failed.at(-1);
    throw new InstallError(
      `npm ci failed (exit ${r.code}).\n${tail(output)}${logged === undefined ? "" : `\nnpm's log: ${logged}`}`,
      npmFailureCause(`${r.stderr}\n${r.stdout}`),
    );
  }
  const problem = await tree.problem(staging);
  if (problem !== null) throw new Error(`npm ci finished, but ${problem}.`);
  await io.fs.writeFileAtomic(join(staging, INSTALL_MARKER), `${tree.key}\n`, 0o644);
  // A crash or a power loss after the renames cannot leave a tree of empty or partial files.
  if (tree.flush) await io.fs.syncTree(staging);
  if ((await io.fs.stat(dir)) !== null) await io.fs.rename(dir, old);
  await io.fs.rename(staging, dir);
  // Installed: the tree it replaced stays a leftover when this fails, and the next run removes it.
  try {
    await io.fs.syncDir(root); // the new tree is in place on disk before the old one goes
    await io.fs.remove(old);
    return null;
  } catch (e) {
    return e as Error;
  }
}
