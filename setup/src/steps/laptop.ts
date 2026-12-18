// The laptop side (config.md §1, §2, §7): Claude's ACP adapter, device token into the Keychain through `lunafold
// keychain set` (stdin), config.json, Claude Code hooks, the launchd agent.
import { dirname, join } from "node:path";
import { type Ctx, persist, routerUrl } from "../context.ts";
import { DEFAULTS } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { tail } from "../io/tools.ts";
import { ACP_SIZE, ACP_VERSION, INSTALL_MARKER, adapterProblem, lockfileKey, npmCiArgs, removeLeftovers, treeKey } from "../lib/adapter.ts";
import { buildPlist, daemonPath } from "../lib/launchd-plist.ts";
import { mergeLaptopConfig } from "../lib/laptop-config.ts";
import { tilde } from "../lib/shell-path.ts";
import { TEMP_PREFIXES, withTempDir } from "../lib/temp.ts";
import { LAUNCHD_LABEL } from "../constants.ts";
import { need } from "./common.ts";

/** The adapter's lockfile (the repository's machine/acp/): packed as assets/acp/, the checkout's in dev mode. */
export const acpManifestDir = (ctx: Ctx): string =>
  ctx.opts.dev !== undefined ? join(ctx.opts.dev, "machine", "acp") : join(ctx.pkg.root, "assets", "acp");

/**
 * Claude's ACP adapter (agents.md §2.1, D-111), which runs the sessions started from the phone and those that come back
 * from the cloud machine: npm ci of the machine's lockfile into `.<version>.partial`, checked, marked last and renamed
 * into the folder the daemon starts it from. A tree whose marker holds this lockfile's key is kept; any other is
 * replaced once the new one is complete. Without the lockfile, npm or the registry, setup warns and goes on.
 */
export async function acpAdapter(ctx: Ctx): Promise<void> {
  const { io, paths } = ctx;
  const root = join(paths.agentsDir, "claude-agent-acp");
  const dir = join(root, ACP_VERSION);
  const shown = tilde(io.sys.home, dir);
  const without = "Sessions you start from your phone, and sessions that come back from the cloud machine, cannot run on this Mac without it.";
  io.out.step("Claude's ACP adapter");
  const src = acpManifestDir(ctx);
  const manifest = await io.fs.readBytes(join(src, "package.json"));
  const lock = await io.fs.readBytes(join(src, "package-lock.json"));
  if (manifest === null || lock === null) {
    const fix = ctx.opts.dev !== undefined ? "Pass the root of a Lunafold checkout to --dev" : "Published packages include it; in a checkout run `npm run package-assets`";
    io.out.warn(`${src} has no lockfile of Claude's ACP adapter, so setup does not install it. ${without}\n${fix}, then re-run setup.`);
    return;
  }
  const key = lockfileKey(lock);
  if ((await treeKey(io.fs, dir)) === key && (await adapterProblem(io.fs, dir)) === null) {
    io.out.info(`Claude's ACP adapter ${ACP_VERSION} is installed in ${shown}.`);
    return;
  }
  io.out.info(
    `Installing Claude's ACP adapter ${ACP_VERSION} with npm into ${shown} (${ACP_SIZE}). It runs the sessions you start from your phone, and those that come back from the cloud machine, on this Mac with your own Claude Code.`,
  );
  if ((await io.npm.which()) === null) {
    io.out.warn(`npm is not on your PATH, so Claude's ACP adapter is not installed. ${without}\nInstall Node.js 22.19 or later (it comes with npm), then re-run setup.`);
    return;
  }
  const staging = join(root, `.${ACP_VERSION}.partial`);
  if (ctx.dryRun) {
    io.out.info(
      `[dry run] would run \`npm ${npmCiArgs(staging, "<empty file>").join(" ")}\` with the lockfile in ${src}, check the adapter, write ${INSTALL_MARKER} and rename ${staging} to ${dir}`,
    );
    return;
  }
  try {
    await io.fs.mkdir(root, 0o755);
    await removeLeftovers(io.fs, root);
    await io.fs.mkdir(staging, 0o755);
    await io.fs.writeFileAtomic(join(staging, "package.json"), manifest, 0o644);
    await io.fs.writeFileAtomic(join(staging, "package-lock.json"), lock, 0o644);
    const r = await withTempDir(io.fs, io.sys.tmpdir, TEMP_PREFIXES.npm, async (tmp) => {
      const empty = join(tmp, "empty.npmrc");
      await io.fs.writeFileAtomic(empty, "", 0o444);
      // As on the machine: no variable of the owner's steers npm, and its cache goes once the install is done.
      const env = { PATH: io.sys.env.PATH ?? "/usr/bin:/bin", HOME: io.sys.home, npm_config_cache: join(tmp, "cache") };
      return io.npm.run(npmCiArgs(staging, empty), { env, cwd: staging, timeoutMs: DEFAULTS.claudeInstallTimeoutMs });
    });
    // npm's log goes with its temporary cache: the line naming it is left out.
    const output = { ...r, stderr: r.stderr.replace(/^.*A complete log of this run can be found in.*$/gm, "") };
    if (r.code !== 0) throw new Error(`npm ci failed (exit ${r.code}).\n${tail(output)}`);
    const problem = await adapterProblem(io.fs, staging);
    if (problem !== null) throw new Error(`npm ci finished, but ${problem}.`);
    await io.fs.writeFileAtomic(join(staging, INSTALL_MARKER), `${key}\n`, 0o644);
    const old = join(root, `.${ACP_VERSION}.old.partial`);
    if ((await io.fs.stat(dir)) !== null) await io.fs.rename(dir, old);
    await io.fs.rename(staging, dir);
    await io.fs.remove(old);
  } catch (e) {
    await io.fs.remove(staging).catch(() => undefined);
    io.out.warn(
      `Claude's ACP adapter was not installed: ${(e as Error).message}\n${without} Check that npm can reach registry.npmjs.org, then re-run setup: finished steps are skipped.`,
    );
    return;
  }
  io.out.success(`Installed Claude's ACP adapter ${ACP_VERSION} in ${shown} (npm ci from the pinned lockfile).`);
}

export async function keychain(ctx: Ctx): Promise<void> {
  const { io, session, state, paths } = ctx;
  const token = session.laptopToken;
  if (token === undefined) return;
  await io.lunafold.keychainSetDeviceToken(paths.bin, token);
  delete session.laptopToken;
  state.done.keychain = io.clock.now();
  await persist(ctx);
  io.out.success("Device token stored in the macOS Keychain.");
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
    plan: need(state.cloudflare, "Cloudflare plan").plan,
    claudeConfigDir: configDir !== undefined && configDir !== "" ? configDir : null,
  });
  const text = `${JSON.stringify(next, null, 2)}\n`;
  if (text !== raw) {
    await io.fs.writeFileAtomic(paths.config, text, 0o600);
    io.out.success(`Wrote ${paths.config}.`);
  }
  state.done.config = io.clock.now();
  await persist(ctx);
}

export async function hooks(ctx: Ctx): Promise<void> {
  const { io, state, paths } = ctx;
  try {
    await io.lunafold.hooksInstall(paths.bin);
  } catch (e) {
    delete state.done.hooks;
    await persist(ctx);
    io.out.warn(`${(e as Error).message}\nSetup continues; re-run it (or \`lunafold hooks install\`) to install the hooks.`);
    return;
  }
  state.done.hooks = io.clock.now();
  await persist(ctx);
  io.out.success("Claude Code hooks installed.");
}

/** (Re)starts the daemon when the plist, the binary or the token changed, or it is not loaded. */
export async function launchAgent(ctx: Ctx, opts: { binaryChanged: boolean }): Promise<void> {
  const { io, state, paths } = ctx;
  const configDir = io.sys.env.CLAUDE_CONFIG_DIR;
  const plist = buildPlist({
    binary: paths.bin,
    logsDir: paths.logsDir,
    home: io.sys.home,
    path: daemonPath(paths.binDir, io.sys.env.PATH),
    claudeConfigDir: configDir !== undefined && configDir !== "" ? configDir : null,
  });
  await io.fs.mkdir(paths.logsDir, 0o700);
  await io.fs.mkdir(dirname(paths.plist), 0o755);
  const current = await io.fs.readText(paths.plist);
  const loaded = await io.launchd.isLoaded(LAUNCHD_LABEL);
  if (current === plist && loaded && !opts.binaryChanged && state.done.launchd !== undefined) {
    io.out.info("The Lunafold daemon is running.");
    return;
  }
  if (current !== plist) await io.fs.writeFileAtomic(paths.plist, plist, 0o644);
  await io.launchd.bootout(LAUNCHD_LABEL);
  await io.launchd.bootstrap(paths.plist);
  state.done.launchd = io.clock.now();
  await persist(ctx);
  io.out.success(`The Lunafold daemon runs at login (launchd agent ${LAUNCHD_LABEL}).`);
}
