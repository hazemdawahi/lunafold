// The laptop side (config.md §1, §2, §7): device token into the Keychain through `lunafold keychain set` (stdin),
// config.json, Claude Code hooks, the launchd agent.
import { dirname } from "node:path";
import { type Ctx, persist, routerUrl } from "../context.ts";
import { SetupError } from "../errors.ts";
import { buildPlist, daemonPath } from "../lib/launchd-plist.ts";
import { mergeLaptopConfig } from "../lib/laptop-config.ts";
import { LAUNCHD_LABEL } from "../constants.ts";
import { need } from "./common.ts";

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
