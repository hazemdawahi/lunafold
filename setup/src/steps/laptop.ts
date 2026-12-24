// The laptop side (config.md §1, §2, §7): Claude's ACP adapter, the device token through `lunafold keychain set`
// (stdin), config.json, Claude Code hooks, the background program.
import { join } from "node:path";
import { type Ctx, type Made, persist, routerUrl } from "../context.ts";
import { DEFAULTS } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { tail } from "../io/tools.ts";
import {
  ACP_SIZE,
  ACP_VERSION,
  INSTALL_HINTS,
  INSTALL_MARKER,
  InstallError,
  adapterProblem,
  failedRequests,
  installCause,
  isVersionName,
  lockfileKey,
  npmCiArgs,
  npmEnv,
  npmFailureCause,
  removeLeftovers,
  treeKey,
} from "../lib/adapter.ts";
import { realPath } from "../lib/clean-path.ts";
import { daemonPath } from "../lib/launchd-plist.ts";
import { mergeLaptopConfig } from "../lib/laptop-config.ts";
import { tilde } from "../lib/shell-path.ts";
import { TEMP_PREFIXES, withTempDir } from "../lib/temp.ts";
import { platformOf } from "../platform/index.ts";
import { FIRST_AGENT } from "../run/agents.ts";
import { inPassing, need } from "./common.ts";

/**
 * `work` makes `what`. It is noted (Ctx.made) before the call, so that a cut in the middle hides nothing, and not any
 * more when nothing was made: the call failed, or answered `false`.
 */
export async function making<T>(ctx: Ctx, what: Made, work: () => Promise<T>): Promise<T> {
  const known = ctx.made?.has(what) === true;
  ctx.made?.add(what);
  let made = false;
  try {
    const answer = await work();
    made = answer !== false;
    return answer;
  } finally {
    if (!made && !known) ctx.made?.delete(what);
  }
}

/** The ACP adapter in the words of a person. */
const PART = `${FIRST_AGENT.name}'s part`;
/** After a hint. */
const AGAIN = "then run `npx lunafold init --adapter`.";

/** The adapter's lockfile (the repository's machine/acp/): packed as assets/acp/, the checkout's in dev mode. */
export const acpManifestDir = (ctx: Ctx): string =>
  ctx.opts.dev !== undefined ? join(ctx.opts.dev, "machine", "acp") : join(ctx.pkg.root, "assets", "acp");

/**
 * Claude's ACP adapter (agents.md §2.1, D-111), which runs the sessions started from the phone and those that come back
 * from the cloud machine: npm ci of the machine's lockfile into `.<version>.partial`, checked, marked last, fsynced
 * (every file and folder) and renamed into the folder the daemon starts it from. A tree whose marker holds this
 * lockfile's key is kept; any other is replaced once the new one is complete. Versions no daemon may run any more go,
 * and so do leftovers. Without the lockfile, npm or the registry, or when a file cannot be read or written, setup warns
 * and goes on. `binaryBefore`: the SHA-256 of the binary this run found, before it installed one. True when this
 * version's tree is in place (or a dry run would put it there).
 */
export async function acpAdapter(ctx: Ctx, binaryBefore: string | undefined): Promise<boolean> {
  const { io, paths, state } = ctx;
  const root = join(paths.agentsDir, "claude-agent-acp");
  const staging = join(root, `.${ACP_VERSION}.partial`);
  const without = `Without it, sessions that you start from your phone do not run on ${platformOf(io).thisComputer}.`;
  io.out.step(PART);
  // The record holds while the binary this run found is the one it was kept with: a setup that keeps none may have
  // installed another and restarted the daemon with it. From now on launchd may start the binary installed above,
  // which runs this version.
  const kept = state.adapterVersionsInUse;
  const inUse =
    kept !== undefined && binaryBefore !== undefined && kept.binary === binaryBefore ? [...new Set([...kept.versions, ACP_VERSION])] : undefined;
  if (!ctx.dryRun && kept !== undefined) {
    if (inUse === undefined || state.binary === undefined) delete state.adapterVersionsInUse;
    else state.adapterVersionsInUse = { binary: state.binary.sha256, versions: inUse };
    await persist(ctx);
  }
  await removeUnusedAdapters(ctx, root, inUse);
  try {
    return await making(ctx, "part", () => installAdapter(ctx, root, staging, without));
  } catch (e) {
    await io.fs.remove(staging).catch(() => undefined);
    io.out.warn(`${PART} was not installed: ${(e as Error).message}\n${without}\n${hint(e)}, ${AGAIN}`);
    return false;
  }
}

/** The hint for a failed install or removal: the fix or the cause an InstallError names, or by the errno code. */
const hint = (e: unknown): string =>
  e instanceof InstallError
    ? (e.fix ?? INSTALL_HINTS[e.needs])
    : INSTALL_HINTS[installCause(`${(e as NodeJS.ErrnoException).code ?? ""} ${(e as Error).message}`)];

/**
 * Removes what no daemon runs (agents.md §2.1): the leftovers (`.<name>.partial`) of interrupted runs and failed
 * removals, then, when the versions a running daemon may use are known (`inUse`), the other versions. The running daemon
 * starts the version it was started with, and node loads the adapter's modules as it needs them, so a version goes only
 * at a run after the one that restarted the daemon with another, and never while setup does not know what the daemon
 * may run (adapterVersionsInUse). Each is renamed to its leftover name first, so a kill while it is deleted leaves no
 * tree under its name.
 */
async function removeUnusedAdapters(ctx: Ctx, root: string, inUse: string[] | undefined): Promise<void> {
  const { io } = ctx;
  const shown = tilde(io.sys.home, root);
  try {
    await removeLeftovers(io.fs, root);
    if (inUse === undefined) return;
    const unused = (await io.fs.readdir(root)).filter((n) => isVersionName(n) && n !== ACP_VERSION && !inUse.includes(n)).sort();
    for (const name of unused) {
      if (ctx.dryRun) {
        io.out.info(`[dry run] would remove ${PART} ${name} from ${shown}`);
        continue;
      }
      const gone = join(root, `.${name}.partial`);
      await io.fs.rename(join(root, name), gone);
      await io.fs.remove(gone);
      io.out.info(`Removed ${PART} ${name} from ${shown}: nothing here runs it any more.`);
    }
  } catch (e) {
    io.out.warn(`An old copy of ${PART} in ${shown} was not removed: ${(e as Error).message}\n${hint(e)}, ${AGAIN}`);
  }
}

/** Installs the adapter into `<root>/<version>` unless a complete tree of this lockfile is there; false when it warned. */
async function installAdapter(ctx: Ctx, root: string, staging: string, without: string): Promise<boolean> {
  const { io } = ctx;
  const dir = join(root, ACP_VERSION);
  const old = join(root, `.${ACP_VERSION}.old.partial`);
  const shown = tilde(io.sys.home, dir);
  const src = acpManifestDir(ctx);
  // In setup's own package (npx's cache) or the checkout, not in ~/.lunafold/agents.
  const read = (name: string) =>
    io.fs.readBytes(join(src, name)).catch((e: unknown) => {
      throw new InstallError((e as Error).message, "other", `Check that you can read ${src}`);
    });
  const manifest = await read("package.json");
  const lock = await read("package-lock.json");
  if (manifest === null || lock === null) {
    const fix = ctx.opts.dev !== undefined ? "Pass the root of a Lunafold checkout to --dev" : "Published packages include it; in a checkout run `npm run package-assets`";
    io.out.warn(`${src} has no lockfile of ${PART}, so setup does not install it. ${without}\n${fix}, ${AGAIN}`);
    return false;
  }
  const key = lockfileKey(lock);
  if ((await treeKey(io.fs, dir)) === key && (await adapterProblem(io.fs, dir)) === null) {
    io.out.info(`${PART} ${ACP_VERSION} is installed in ${shown}.`);
    return true;
  }
  io.out.info(
    `Installing ${PART} ${ACP_VERSION} with npm into ${shown} (${ACP_SIZE}). It runs the sessions that you start from your phone, with your own ${FIRST_AGENT.name}.`,
  );
  if ((await io.npm.which()) === null) {
    io.out.warn(`npm is not on your PATH, so ${PART} is not installed. ${without}\nInstall Node from nodejs.org, it comes with npm, ${AGAIN}`);
    return false;
  }
  if (ctx.dryRun) {
    io.out.info(
      `[dry run] would run \`npm ${npmCiArgs(staging, "<empty file>").join(" ")}\` with the lockfile in ${src}, check the adapter, write ${INSTALL_MARKER}, fsync the tree and rename ${staging} to ${dir}`,
    );
    return true;
  }
  await io.fs.mkdir(root, 0o755);
  // This version's leftovers (the others' cannot block the install).
  await io.fs.remove(staging);
  await io.fs.remove(old);
  await io.fs.mkdir(staging, 0o755);
  await io.fs.writeFileAtomic(join(staging, "package.json"), manifest, 0o644);
  await io.fs.writeFileAtomic(join(staging, "package-lock.json"), lock, 0o644);
  const started = io.clock.now();
  const r = await withTempDir(io.fs, io.sys.tmpdir, TEMP_PREFIXES.npm, async (tmp) => {
    const empty = join(tmp, "empty.npmrc");
    await io.fs.writeFileAtomic(empty, "", 0o444);
    // As on the machine: no npm setting of the owner's steers npm, and its cache goes once the install is done.
    const cache = join(tmp, "cache");
    const env = npmEnv(io.sys.env, io.sys.home, cache);
    // The real folder: from 11.14 on npm takes one behind a link, such as a home folder that lies elsewhere, for another package.
    const run = await io.npm.run(npmCiArgs(realPath(staging), empty), { env, cwd: staging, timeoutMs: DEFAULTS.claudeInstallTimeoutMs });
    // npm's log goes with the cache, and it may be all that says why npm failed.
    return { ...run, failed: run.code === 0 ? [] : await failedRequests(io.fs, cache) };
  });
  if (r.code !== 0) {
    if (io.clock.now() - started >= DEFAULTS.claudeInstallTimeoutMs) {
      throw new InstallError(`npm ci did not finish within ${DEFAULTS.claudeInstallTimeoutMs / 60_000} minutes.`, "network");
    }
    // npm's log goes with its temporary cache: the line naming it is left out, the last request it says failed is shown.
    const output = { ...r, stderr: r.stderr.replace(/^.*A complete log of this run can be found in.*$/gm, "") };
    const logged = r.failed.at(-1);
    throw new InstallError(
      `npm ci failed (exit ${r.code}).\n${tail(output)}${logged === undefined ? "" : `\nnpm's log: ${logged}`}`,
      npmFailureCause(`${r.stderr}\n${r.stdout}`),
    );
  }
  const problem = await adapterProblem(io.fs, staging);
  if (problem !== null) throw new Error(`npm ci finished, but ${problem}.`);
  await io.fs.writeFileAtomic(join(staging, INSTALL_MARKER), `${key}\n`, 0o644);
  // What npm wrote is on disk before the tree takes the version's name: a crash or a power loss after the renames
  // cannot leave the daemon a tree of empty or partial files.
  await io.fs.syncTree(staging);
  if ((await io.fs.stat(dir)) !== null) await io.fs.rename(dir, old);
  await io.fs.rename(staging, dir);
  io.out.success(`Installed ${PART} ${ACP_VERSION} in ${shown}.`);
  // Installed: the tree it replaced stays a leftover when this fails, and the next run removes it.
  try {
    await io.fs.syncDir(root); // the new tree is in place on disk before the old one goes
    await io.fs.remove(old);
  } catch (e) {
    io.out.warn(
      `The old copy of ${PART}, ${tilde(io.sys.home, old)}, was not removed: ${(e as Error).message}\n${hint(e)}, ${AGAIN}`,
    );
  }
  return true;
}

/** `next`: what belongs to the key and has to be there before the record says that the key is. */
export async function keychain(ctx: Ctx, next?: () => Promise<unknown>): Promise<void> {
  const { io, session, state, paths } = ctx;
  const token = session.laptopToken;
  if (token === undefined) return;
  await making(ctx, "token", () => io.lunafold.keychainSetDeviceToken(paths.bin, token));
  await next?.();
  delete session.laptopToken;
  state.done.keychain = io.clock.now();
  await persist(ctx);
  inPassing(ctx, `This computer's key is in ${platformOf(io).tokenPlace}.`);
}

export async function writeConfig(ctx: Ctx): Promise<void> {
  const { io, state, paths } = ctx;
  const b = need(state.bootstrap, "bootstrap");
  const folder = need(state.folder, "folder");
  const raw = await io.fs.readText(paths.config);
  let existing: unknown = null;
  if (raw !== null) {
    try {
      existing = JSON.parse(raw);
    } catch {
      throw new SetupError("config_invalid", `${paths.config} is not valid JSON.`, "Fix or delete it, then re-run setup.");
    }
  }
  const configDir = io.sys.env.CLAUDE_CONFIG_DIR;
  const next = mergeLaptopConfig(existing, {
    routerUrl: routerUrl(ctx),
    deploymentId: b.deploymentId,
    deviceId: b.laptopDeviceId,
    deviceName: need(state.deviceName, "device name"),
    space: { spaceId: b.spaceId, path: folder.path, name: b.spaceName },
    plan: (state.joined ?? need(state.cloudflare, "Cloudflare plan")).plan,
    claudeConfigDir: configDir !== undefined && configDir !== "" ? configDir : null,
  });
  const text = `${JSON.stringify(next, null, 2)}\n`;
  if (text !== raw) {
    await making(ctx, "config", () => io.fs.writeFileAtomic(paths.config, text, 0o600));
    inPassing(ctx, `Wrote ${paths.config}.`);
  }
  state.done.config = io.clock.now();
  const which = (await io.fs.stat(folder.path))?.id;
  if (which !== undefined) folder.id = which;
  await persist(ctx);
}

/** The hooks in the agent's settings. They need config.json, and do nothing until the background program runs. */
export async function hooks(ctx: Ctx): Promise<boolean> {
  const { io, state, paths } = ctx;
  try {
    await making(ctx, "hooks", () => io.lunafold.hooksInstall(paths.bin));
  } catch (e) {
    delete state.done.hooks;
    await persist(ctx);
    throw e;
  }
  state.done.hooks = io.clock.now();
  await persist(ctx);
  return true;
}

/**
 * (Re)starts the background program when what starts it, the binary or the token changed, or it does not run.
 * `done.launchd` is its mark on every system.
 */
export async function launchAgent(ctx: Ctx, opts: { binaryChanged: boolean }): Promise<void> {
  const { io, state, paths } = ctx;
  const service = await platformOf(io).service(ctx);
  const changed = await making(ctx, "background", () => service.install(daemonPath(paths.binDir, io.sys.env.PATH, state.folder?.path)));
  const runs = await service.running();
  if (!changed && runs && !opts.binaryChanged && state.done.launchd !== undefined) {
    inPassing(ctx, "Lunafold runs in the background.");
    return;
  }
  await making(ctx, "background", () => service.restart());
  state.done.launchd = io.clock.now();
  // It runs the binary installed above: the other adapter versions go at the next run (acpAdapter).
  if (state.binary !== undefined) state.adapterVersionsInUse = { binary: state.binary.sha256, versions: [ACP_VERSION] };
  await persist(ctx);
  inPassing(ctx, `Lunafold runs in the background${(await service.startsAtLogin()) ? ", and starts when you log in" : ""}.`);
}
