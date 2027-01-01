// The laptop side (config.md §1, §2, §7): Claude's ACP adapter, the device token through `lunafold keychain set`
// (stdin), config.json, Claude Code hooks, the background program.
import { join } from "node:path";
import { awakeOn, type Ctx, type Made, persist, routerUrl, sessionsOn } from "../context.ts";
import { AGENT_PROFILES, DEFAULTS } from "../contract.ts";
import { SetupError } from "../errors.ts";
import {
  ACP_SIZE,
  ACP_VERSION,
  INSTALL_HINTS,
  INSTALL_MARKER,
  InstallError,
  adapterProblem,
  installCause,
  isVersionName,
  lockfileKey,
  npmCiArgs,
  removeLeftovers,
  treeKey,
} from "../lib/adapter.ts";
import { daemonPath } from "../lib/launchd-plist.ts";
import { mergeLaptopConfig } from "../lib/laptop-config.ts";
import { tilde } from "../lib/shell-path.ts";
import { platformOf } from "../platform/index.ts";
import { FIRST_AGENT } from "../run/agents.ts";
import { inPassing, need } from "./common.ts";
import { installTree, partOf } from "./npm-tree.ts";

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
 * Claude's ACP adapter (agents.md §2.1, D-111), which runs the sessions started from the dashboard and those that come back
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
  const { staging } = partOf(root, ACP_VERSION);
  const without = `Without it, sessions that you start from your dashboard do not run on ${platformOf(io).thisComputer}.`;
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
    `Installing ${PART} ${ACP_VERSION} with npm into ${shown} (${ACP_SIZE}). It runs the sessions that you start from your dashboard, with your own ${FIRST_AGENT.name}.`,
  );
  if ((await io.npm.which()) === null) {
    io.out.warn(`npm is not on your PATH, so ${PART} is not installed. ${without}\nInstall Node from nodejs.org, it comes with npm, ${AGAIN}`);
    return false;
  }
  if (ctx.dryRun) {
    const empty = "<empty file>";
    const args = npmCiArgs(staging, empty, { userconfig: platformOf(io).os === "windows" ? empty : undefined });
    io.out.info(
      `[dry run] would run \`npm ${args.join(" ")}\` with the lockfile in ${src}, check the adapter, write ${INSTALL_MARKER}, fsync the tree and rename ${staging} to ${dir}`,
    );
    return true;
  }
  const stays = await installTree(ctx, {
    root,
    version: ACP_VERSION,
    files: { "package.json": manifest, "package-lock.json": lock },
    key,
    timeoutMs: DEFAULTS.claudeInstallTimeoutMs,
    // The daemon starts it, long after this run.
    flush: true,
    problem: (at) => adapterProblem(io.fs, at),
  });
  io.out.success(`Installed ${PART} ${ACP_VERSION} in ${shown}.`);
  if (stays !== null) {
    io.out.warn(
      `The old copy of ${PART}, ${tilde(io.sys.home, partOf(root, ACP_VERSION).old)}, was not removed: ${stays.message}\n${hint(stays)}, ${AGAIN}`,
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

/** Whether an earlier version put hooks here: setup's record, or the program's own word where a run was cut before that. */
export async function hooksHere({ io, paths, state }: Ctx): Promise<boolean> {
  if (state.done.hooks !== undefined) return true;
  try {
    return (JSON.parse((await io.fs.readText(paths.config)) ?? "") as { hooks?: { installed?: boolean } }).hooks?.installed === true;
  } catch {
    return false;
  }
}

/**
 * The hooks in the agent's settings. They need config.json, and do nothing until the background program runs. While
 * `agent_state` sleeps (launch.md §1) none are put there, and those of an earlier version go.
 */
export async function hooks(ctx: Ctx): Promise<boolean> {
  const { io, state, paths } = ctx;
  if (!awakeOn(ctx)("agent_state")) {
    if (await hooksHere(ctx)) {
      ctx.session.toolNotes = await io.lunafold.hooksUninstall(paths.bin);
      delete state.done.hooks;
      await persist(ctx);
    }
    return true;
  }
  try {
    // An agent's own settings file that is broken, or that another program holds, is no failure of setup.
    ctx.session.toolNotes = await making(ctx, "hooks", () => io.lunafold.hooksInstall(paths.bin));
  } catch (e) {
    delete state.done.hooks;
    await persist(ctx);
    throw e;
  }
  state.done.hooks = io.clock.now();
  await persist(ctx);
  return true;
}

/** The agents that have Lunafold's tools in their settings, as `lunafold hooks install` wrote it down (config.md §2). */
export async function agentsWithTools({ io, paths }: Ctx): Promise<string[]> {
  try {
    const book = JSON.parse((await io.fs.readText(join(paths.dir, "state", "agent-tools.json"))) ?? "{}") as { entries?: { agent: string; deleted?: boolean }[] };
    return [...new Set((book.entries ?? []).filter((e) => e.deleted !== true).map((e) => AGENT_PROFILES.find((p) => p.kind === e.agent)?.name ?? e.agent))];
  } catch {
    return []; // the program itself says what is wrong with it
  }
}

/** Whether this computer takes commands of the others (`runJobs`, config.md §1); null: its config.json does not say. */
export async function takesCommands({ io, paths }: Ctx): Promise<boolean | null> {
  try {
    return (JSON.parse((await io.fs.readText(paths.config)) ?? "") as { runJobs?: boolean }).runJobs !== false;
  } catch {
    return null;
  }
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
  if (sessionsOn(ctx) && state.binary !== undefined) state.adapterVersionsInUse = { binary: state.binary.sha256, versions: [ACP_VERSION] };
  await persist(ctx);
  inPassing(ctx, `Lunafold runs in the background${(await service.startsAtLogin()) ? ", and starts when you log in" : ""}.`);
}
