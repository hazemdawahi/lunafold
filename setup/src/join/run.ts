// A computer that comes into a workspace that is there (contracts/trust.md §15, config.md §7): what this computer has already,
// which hub, the owner's yes, and then this computer's own part with init's steps. The number and the yes are between the
// installed program and the person. `npx lunafold` gets here by itself, and `npx lunafold join` is its other name.
import { awakeOn, type Ctx, persist, sessionsOn } from "../context.ts";
import { DEFAULTS } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { deviceNameFromHostname } from "../lib/names.ts";
import { archiveUrl } from "../lib/release.ts";
import { withRetry } from "../lib/retry.ts";
import { tilde, typed } from "../lib/shell-path.ts";
import { platformOf } from "../platform/index.ts";
import { agentLines, agentSignIn, toolLines, withKeys } from "../run/agents.ts";
import { type Background, background } from "../run/background.ts";
import { countFolders, sayICloud, sayMacAsks } from "../run/folder.ts";
import { stopOf } from "../run/trust.ts";
import { inWords, keepNamed, roomFor } from "../run/room.ts";
import { hasHub, type SetupState } from "../state.ts";
import { copyOf, hubGone, keyLocked, privateAgain } from "../steps/again.ts";
import { installBinary } from "../steps/binary.ts";
import { cloudflareSignIn, endLeftSignIns, endSignIn, guarded } from "../steps/cloudflare.ts";
import { loadTool, toolIsHere } from "../steps/cloudflare-tool.ts";
import { laptopArch, need, wranglerFor } from "../steps/common.ts";
import { commandOnPath, folderThere, helloOf, newWindow, noRight, type Online, onlineIn, sayTools, unseen } from "../steps/finish.ts";
import { acpAdapter, agentsWithTools, hooks, launchAgent, takesCommands, writeConfig } from "../steps/laptop.ts";
import { acquireLock, checkPlatform, clearLeft } from "../steps/preflight.ts";
import { described, forgetHub, type Hub } from "../steps/router-host.ts";
import { oneLine } from "../ui/look.ts";
import { joinedBy, meet, newProof } from "./approve.ts";
import type { JoinArgs } from "./args.ts";
import { findHub, folded, hostOf } from "./lookup.ts";
import { checkNamed, roomBytes, takePlace } from "./place.ts";

const PROGRAM = "Lunafold's program";
/** After Ctrl-C. */
export const SAME_AGAIN = "Run the same command again";

/** true: this run brought the computer in, and its hub sees it. */
export async function joinRun(given: Ctx, args: JoinArgs): Promise<boolean> {
  const ctx = aheadOf(given);
  const { io, paths } = ctx;
  await checkPlatform(ctx);
  await io.fs.mkdir(paths.dir, 0o700);
  const unlock = await acquireLock(ctx);
  try {
    await clearLeft(ctx);
    await endLeftSignIns(ctx);
    return await goOnJoining(ctx, args.word);
  } finally {
    await clearLeft(ctx);
    await unlock();
  }
}

/** The same inside a run that holds the lock: a join that was cut, or a computer that its workspace does not know any more. */
export async function goOnJoining(given: Ctx, word?: string): Promise<boolean> {
  const ctx = await apart(given);
  const work = background(ctx);
  const here = await standing(ctx, word);
  if (here === "in") return false;
  const size = here === "new" ? await (ctx === given ? letThisIn(ctx, work, { word }) : letBackIn(ctx, work, word)) : undefined;
  return ownPart(ctx, work, size);
}

/**
 * This computer has a hub in its record, and comes in anew: that is done on a copy of the record, which takes its place once the
 * computer is in. A hub that says once that it does not know it, a wrong account or a run that is cut leave it the computer of
 * that hub, and no run after it makes a second one. After an uninstall the person is done with the hub, and the record forgets.
 * `comesIn` stands in the record from right before the program asks: with it a run that was cut after the yes is gone on with.
 */
async function apart(given: Ctx): Promise<Ctx> {
  const { io, paths, state } = given;
  if (state.bootstrap === undefined || (state.done.launchd === undefined && (await io.fs.stat(paths.bin)) === null)) return given;
  const copy = structuredClone(state);
  delete copy.comesIn;
  const save = async () => {
    const isIn = copy.bootstrap !== undefined && copy.done.trust !== undefined;
    // What was put on the disk is noted either way.
    const { binary, tool }: Pick<SetupState, "binary" | "tool"> = copy;
    if (isIn) for (const key of Object.keys(state) as (keyof Partial<SetupState>)[]) delete (state as Partial<SetupState>)[key];
    else {
      delete state.binary;
      delete state.tool;
    }
    Object.assign(state, isIn ? copy : { ...(binary && { binary }), ...(tool && { tool }) });
    await persist(given);
  };
  const trust: typeof io.lunafold.trust = async (...asks) => {
    state.comesIn = true;
    await persist(given);
    return io.lunafold.trust(...asks);
  };
  return { ...given, io: { ...io, lunafold: { ...io.lunafold, trust } }, state: copy, save };
}

/** The same for a computer whose hub is known: an account without it is the wrong one, and no place for a new one. */
async function letBackIn(ctx: Ctx, work: Background, word: string | undefined): Promise<number> {
  try {
    return await letThisIn(ctx, work, { word });
  } catch (e) {
    if (!(e instanceof SetupError) || e.code !== "hub_not_found") throw e;
    const { accountName } = ctx.state.cloudflare ?? {};
    throw new SetupError(
      e.code,
      `Your hub is not in ${accountName === undefined ? "this Cloudflare account" : `the Cloudflare account ${oneLine(accountName)}`}${word === undefined ? "" : `: ${word}`}`,
      "run the same command again, and sign in with the account that your hub is in.\nDid you delete your hub? `npx lunafold uninstall`, then `npx lunafold init --new`. Your files stay.",
      { changedNothing: true },
    );
  }
}

/**
 * This computer was in the workspace and has to come in anew (`comesAgain`): with a yes or the code, as any other. That holds
 * for the one that made the hub too. Its folder stays its own.
 */
export async function joinAgain(given: Ctx, { code }: SetupError): Promise<boolean> {
  const ctx = await apart(given);
  const work = background(ctx);
  const word = ctx.state.router?.host;
  await leave(ctx, code === "computer_copied" ? "copied" : "refused");
  return ownPart(ctx, work, await letBackIn(ctx, work, word));
}

/** `npx lunafold` in an account that has a hub: `hub` is the one it met, with this run's sign-in; without it the one of the record. */
export async function joinHere(ctx: Ctx, hub?: Hub): Promise<boolean> {
  const work = background(ctx);
  const word = ctx.state.router?.host;
  const { bootstrap, folder } = ctx.state;
  forgetHub(ctx);
  // Found for a hub of its own. The folder of a workspace that is there is an empty one, or the one that was linked here before
  // (place.ts): its number was noted when the settings named it.
  if (folder?.id !== undefined) ctx.state.hadFolder ??= { path: folder.path, id: folder.id, deploymentId: bootstrap?.deploymentId ?? "" };
  delete ctx.state.folder;
  return ownPart(ctx, work, await letThisIn(ctx, work, { word, hub }));
}

/** The program is loaded once: early and into memory, while the person signs in and types, or when it is needed. */
function aheadOf(ctx: Ctx): Ctx {
  const { downloader } = ctx.io;
  const loads = new Map<string, Promise<Uint8Array>>();
  const download = (url: string, maxBytes: number): Promise<Uint8Array> => {
    const load = loads.get(url) ?? downloader.download(url, maxBytes);
    loads.set(url, load);
    load.catch(() => loads.delete(url));
    return load;
  };
  return { ...ctx, io: { ...ctx.io, downloader: { download } } };
}

function loadProgram(ctx: Ctx): void {
  const { io, opts, pkg } = ctx;
  if (opts.dev !== undefined) return;
  const url = archiveUrl(pkg.version, platformOf(io).archive(pkg.version, laptopArch(ctx)));
  // What goes wrong is said when the program is needed: it is asked for again then.
  withRetry(io.clock, () => io.downloader.download(url, DEFAULTS.setupArchiveMaxBytes)).catch(() => undefined);
}

/** One of init's steps: its lines are for `--verbose`, and join says in its own words what came of it. */
const quietly = <T>(work: Background, name: string, failed: string, step: (ctx: Ctx) => Promise<T>): Promise<T> => work.start(name, failed, step).result();

// ---- what this computer has already -----------------------------------------------------------------------------------

/** What the hub says to the key that this computer has, and of this computer. A network that hangs holds it up for a minute and a half. */
async function askHub(ctx: Ctx) {
  const { io, paths } = ctx;
  await privateAgain(ctx);
  const wait = io.out.wait("Asking your hub");
  try {
    const status = await io.look.hub(paths.bin);
    return { status, online: await onlineIn(ctx, status) };
  } finally {
    wait.clear();
  }
}

/** The record forgets the hub, and keeps which folder this computer had in it. */
function forgets({ state }: Ctx): void {
  const { bootstrap, folder } = state;
  if (folder !== undefined && bootstrap !== undefined) state.hadFolder = { path: folder.path, id: folder.id, deploymentId: bootstrap.deploymentId };
  forgetHub({ state });
  delete state.cloudflare;
  delete state.folder;
}

/** Says why this computer comes in anew. */
async function leave(ctx: Ctx, why: "refused" | "copied"): Promise<void> {
  const { io, state } = ctx;
  const { bootstrap, folder } = state;
  if (why === "refused") io.out.info(`This computer was signed out of ${oneLine(bootstrap?.spaceName ?? "your workspace")}. It joins again.`);
  else {
    const T = platformOf(io).thisComputer.replace(/^t/, "T");
    io.out.info(`${copyOf(ctx)}. ${T} joins as a computer of its own, and the other one stays as it is.${state.deviceName === undefined ? "" : ` Not yours? Type on another computer: \`lunafold remove "${oneLine(state.deviceName)}"\``}`);
    // A copied folder has another number on the new disk, and it came here with the record.
    const id = folder === undefined ? undefined : (await io.fs.stat(folder.path))?.id;
    if (folder !== undefined && id !== undefined) folder.id = id;
  }
  forgets(ctx);
}

/** "MacBook-Air is in my-workspace already", a run to go on with, or a computer that joins anew. */
async function standing(ctx: Ctx, asked: string | undefined): Promise<"in" | "goes on" | "new"> {
  const { io, opts, paths, state } = ctx;
  const { bootstrap, done, folder, joined, router } = state;
  const { home } = io.sys;
  const anew = (): "new" => (forgets(ctx), "new");
  if (!hasHub(state) || (await io.fs.stat(paths.bin)) === null) return anew();
  if (joined === undefined && (bootstrap === undefined || done.launchd === undefined)) {
    throw new SetupError("init_unfinished", "This computer is setting up a hub of its own.", "go on with it: `npx lunafold init`");
  }
  // The key was lost on its way: nobody can get it back, so the hub is asked for another.
  if (joined !== undefined && (done.keychain === undefined || done.trust === undefined)) return anew();

  const { spaceId, spaceName } = need(bootstrap, "workspace");
  const { status, online: seen } = done.config === undefined ? { status: null, online: null } : await askHub(ctx);
  // A locked Keychain gives no key, and a computer that asked for another would be in the workspace twice.
  if (status === "no_key") throw keyLocked(ctx, true);
  if (status === "refused" || status === "copied" || (status !== null && status !== "gone" && state.comesIn)) {
    await leave(ctx, status === "copied" ? "copied" : "refused");
    return "new";
  }
  if (status === "gone") throw hubGone(ctx, true);
  const name = oneLine(status?.spaces.find((s) => s.spaceId === spaceId)?.name ?? spaceName);
  if (asked !== undefined && asked.toLowerCase() !== router?.host.toLowerCase() && folded(asked) !== folded(name)) {
    throw new SetupError("workspace_here", `This computer is in ${name} already, and a computer has one workspace.`, "take it off first: `npx lunafold uninstall`");
  }
  if (done.launchd === undefined) {
    io.out.info("Going on where the last run stopped.");
    return "goes on";
  }
  // Nothing syncs then, and where it went only the person knows. What cannot be asked counts as there.
  if (folder !== undefined && (await io.fs.stat(folder.path).then((it) => it?.isDirectory !== true, () => false))) {
    throw new SetupError(
      "folder_gone",
      `This computer is in ${name}, but its folder ${tilde(home, folder.path)} is gone.`,
      `put it back, or make a new one and your files come again: \`mkdir ${typed(home, folder.path)}\``,
    );
  }
  // A program that only lost its connection is back before anybody reads that something is wrong.
  const online = seen === false ? await helloOf(ctx) : seen;
  const closed = online === true && (await folderThere(ctx)) === "no right";
  io.out.success(`This computer is in ${name} already.${online === null ? " Its hub does not answer right now." : online === true && !closed && opts.dev === undefined ? " Nothing to do." : ""}`);
  // `join` builds nothing on a computer that is in (D-1768).
  if (opts.dev !== undefined) io.out.info("To put the program of this folder in: `node setup/dist/cli.js init --dev \"$PWD\"`");
  if (online !== null) await almost(ctx, online);
  return "in";
}

// ---- the hub and the yes -----------------------------------------------------------------------------------------------

/** Finds the hub and has the program bring this computer in, which keeps its keys itself. Answers how much there is to download. */
async function letThisIn(ctx: Ctx, work: Background, { word, hub }: { word?: string | undefined; hub?: Hub | undefined }): Promise<number> {
  const { io, opts, paths, pkg, session, state } = ctx;
  await checkNamed(ctx);
  const programHere = (await io.fs.stat(paths.bin)) !== null;
  const toolHere = await toolIsHere(ctx);
  // It takes longer than the program, so it starts first.
  loadTool(work);
  loadProgram(ctx);
  try {
    if (session.cloudflareToken === undefined || state.cloudflare === undefined) await cloudflareSignIn(ctx, work);
    const there = hub ?? (await findHub(ctx, word));
    io.out.success(`Found ${described(ctx, there)}. ${platformOf(io).thisComputer.replace(/^t/, "T")} joins it.`);
    const host = hostOf(there);
    const met = await meet(ctx, host);
    await quietly(work, PROGRAM, `${PROGRAM} did not download.`, installBinary);
    const room = await roomBytes(ctx);
    const asks = {
      host,
      // No spaces: on the other computer a name with some could read like a sentence of the page.
      name: deviceNameFromHostname(io.sys.hostname, platformOf(io).os === "darwin" ? "Mac" : "Computer").replace(/\s+/g, "-"),
      os: platformOf(io).os,
      arch: laptopArch(ctx),
      appVersion: pkg.version,
      ...(room === undefined ? {} : { roomBytes: room }),
    };
    /** The Cloudflare account lets this computer ask, and gives it nothing: the yes comes from another computer or the code. */
    const ask = async () => {
      const { proof, sha256 } = newProof(io.random.bytes, Math.round(met.now()));
      const secrets = { LUNAFOLD_JOIN_SHA256: sha256 };
      await guarded(ctx, () => wranglerFor(ctx).putSecrets({ workerName: there.name, accountId: there.account.id, secrets }), "Asking your hub");
      return io.lunafold.trust(paths.bin, "join", { ...asks, accountProof: proof });
    };
    let answer = await ask();
    // Another computer that asks in the same minute puts its own proof in the place of this one.
    if (!answer.ok && answer.code === "proof") answer = await ask();
    if (!answer.ok) throw stopOf(answer);
    const got = joinedBy(answer);

    const now = io.clock.now();
    state.deviceName = got.device.name;
    state.joined = { plan: got.plan, place: got.place };
    state.router = { workerName: "", host, customDomain: false };
    state.bootstrap = { deploymentId: got.deploymentId, laptopDeviceId: got.device.deviceId, machineDeviceId: null, spaceId: got.space.spaceId, spaceName: got.space.name, at: now };
    state.done = { keychain: now, trust: now };
    delete state.listAnew;
    ctx.made?.add("token");
    await persist(ctx);
    // One of an earlier time would send its folder with the new key, before anybody has looked at the room (ownPart).
    await (await platformOf(io).service(ctx)).remove();
    await endSignIn(ctx);
    delete state.cloudflare;
    await persist(ctx);
    session.goOn = SAME_AGAIN;
    io.out.success(`This computer is ${got.device.name} in ${oneLine(got.space.name)}.`);
    return got.space.totalBytes;
  } catch (e) {
    await endSignIn(ctx);
    // "Nothing was changed on this computer" is true: the program came only to ask.
    if (state.joined === undefined && !programHere && opts.dev === undefined && state.binary !== undefined) {
      await io.fs.remove(paths.binDir);
      delete state.binary;
      ctx.made?.delete("program");
      await persist(ctx);
    }
    // The tool goes after a no of the person. A stop before that keeps it, for the next try.
    if (e instanceof SetupError && (e.code === "no" || e.code === "nobody") && !toolHere && state.tool !== undefined) {
      await io.fs.remove(paths.toolsDir);
      delete state.tool;
      ctx.made?.delete("tool");
      await persist(ctx);
    }
    throw e;
  }
}

// ---- this computer's own part ---------------------------------------------------------------------------------------------

/** The last lines while the hub does not see this computer, or the program may not read its folder. false: all is well. */
async function almost(ctx: Ctx, online: Online): Promise<boolean> {
  const missing = unseen(ctx, online) ?? (ctx.state.folder !== undefined && (await folderThere(ctx)) === "no right" ? noRight(ctx) : null);
  if (missing === null) return false;
  ctx.io.out.finish(false, missing.what);
  ctx.io.out.info(`Next: ${missing.next}`);
  return true;
}

/** Linux watches each folder by itself, up to a limit. Of files that are still to come the hub says only how many there are. */
async function watchesOf(ctx: Ctx, path: string, empty: boolean): Promise<void> {
  const { io, paths, state } = ctx;
  const here = platformOf(io);
  if (here.os !== "linux") return;
  if (!empty) return here.watches(io, path, await countFolders(ctx, { path }));
  const status = await io.look.hub(paths.bin);
  const spaces = status === null || typeof status === "string" ? [] : status.spaces;
  await here.watches(io, path, spaces.find((s) => s.spaceId === state.bootstrap?.spaceId)?.trackedFiles ?? 0, "gets");
}

/** false: the hub does not see this computer yet. */
async function ownPart(ctx: Ctx, work: Background, size: number | undefined): Promise<boolean> {
  const { io, paths, state } = ctx;
  await quietly(work, PROGRAM, `${PROGRAM} did not download.`, installBinary);
  const name = oneLine(need(state.bootstrap, "workspace").spaceName);
  const { path, empty, look } = await takePlace(ctx);
  const sessions = sessionsOn(ctx);
  const shown = tilde(io.sys.home, path);
  await quietly(work, "This computer's settings", "This computer's settings could not be written.", writeConfig);
  const agents = awakeOn(ctx)("agent_state");
  io.out.success(`Your folder is ${shown}. Your files ${agents ? "and conversations " : ""}download in the background.`);
  if (ctx.opts.folder !== undefined) await sayICloud(ctx, path);

  // It takes its time and nothing here waits for it: the background program looks for it when a session starts.
  if (sessions) {
    work.start("Your agent's part", "Your agent's part was not installed.", async (own) => {
      if (await acpAdapter(own, state.binary?.sha256)) return;
      throw new SetupError("adapter_not_installed", "Your agent's part was not installed, so sessions from your dashboard cannot run here yet.", "install it: `npx lunafold init --adapter`");
    });
  }
  await quietly(work, "Your agent's hooks", `Your agent's hooks were not ${agents ? "installed" : "removed"}.`, hooks);
  if (agents && state.done.hooks === undefined) io.out.warn("Your agent's hooks were not installed. Install them: `npx lunafold init`");
  // An empty folder has nothing to send. One of an earlier time has, before the program starts.
  await keepNamed(ctx, work, path);
  if (!empty) await roomFor(ctx);
  await watchesOf(ctx, path, empty);
  const opens = sessions ? agentLines(withKeys(look, io.sys.env), io) : null;
  sayMacAsks(ctx, path);
  await quietly(work, "Lunafold in the background", "Lunafold did not start in the background.", (own) => launchAgent(own, { binaryChanged: true }));
  const byItself = await (await platformOf(io).service(ctx)).startsAtLogin();
  io.out.success(`Lunafold runs on this computer now${byItself ? ", and starts by itself" : ""}.`);
  // Whoever adds the line himself has to read it.
  if (state.noModifyPath === true || !ctx.opts.modifyPath) await commandOnPath(ctx);
  else await quietly(work, "The lunafold command", "The lunafold command was not added.", commandOnPath);
  const all = await work.finish();

  if (opens !== null) await agentSignIn(ctx, opens);
  if (await almost(ctx, await helloOf(ctx))) return false;
  io.out.finish(all, `this computer is in ${name}.`);
  if (empty && size !== undefined && size > 0) io.out.info(`${shown} is still downloading (${inWords(size)}). It goes on by itself.`);
  sayTools(ctx, await takesCommands(ctx));
  for (const line of await toolLines(ctx, "add", await agentsWithTools(ctx))) io.out.info(line);
  newWindow(ctx);
  io.out.info(`Next: \`cd ${typed(io.sys.home, path)}\` and go on where you stopped.`);
  return true;
}
