// The whole of `npx lunafold join` (auth.md §4.7, config.md §7): what this computer has already, which hub, the owner's yes,
// and then this computer's own part with init's steps. It asks no question. Before the yes nothing is written here but the
// record of the run and Cloudflare's tool.
import { type Ctx, persist } from "../context.ts";
import { DEFAULTS, type LookAgent } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { deviceNameFromHostname } from "../lib/names.ts";
import { archiveUrl } from "../lib/release.ts";
import { withRetry } from "../lib/retry.ts";
import { tilde, typed } from "../lib/shell-path.ts";
import { platformOf } from "../platform/index.ts";
import { agentLines, agentSignIn, agentStart, withKeys } from "../run/agents.ts";
import { type Background, background } from "../run/background.ts";
import { sayICloud } from "../run/folder.ts";
import { hasHub } from "../state.ts";
import { keyGone } from "../steps/again.ts";
import { installBinary } from "../steps/binary.ts";
import { cloudflareSignIn, endLeftSignIns, endSignIn, guarded } from "../steps/cloudflare.ts";
import { loadTool, toolIsHere } from "../steps/cloudflare-tool.ts";
import { laptopArch, need, wranglerFor } from "../steps/common.ts";
import { commandOnPath } from "../steps/finish.ts";
import { acpAdapter, hooks, keychain, launchAgent, writeConfig } from "../steps/laptop.ts";
import { acquireLock, checkPlatform, clearLeft } from "../steps/preflight.ts";
import { day, described, forgetHub, told } from "../steps/router-host.ts";
import { oneLine } from "../ui/look.ts";
import { type Approval, approval, meet, newProof } from "./approve.ts";
import type { JoinArgs } from "./args.ts";
import { findHub, folded, hostOf } from "./lookup.ts";
import { checkNamed, roomBytes, takePlace } from "./place.ts";

const PROGRAM = "Lunafold's program";
/** After Ctrl-C, but while a line that works once is used up (approve.ts). */
export const SAME_AGAIN = "Run the same command again";

/** false: this computer was in the workspace already. */
export async function joinRun(given: Ctx, args: JoinArgs): Promise<boolean> {
  const ctx = aheadOf(given);
  const { io, paths } = ctx;
  await checkPlatform(ctx);
  await io.fs.mkdir(paths.dir, 0o700);
  const unlock = await acquireLock(ctx);
  try {
    await clearLeft(ctx);
    // With a line wrangler never starts, not even for what a run before this one left.
    if (args.door === undefined) await endLeftSignIns(ctx);
    const work = background(ctx);
    const here = await standing(ctx, args);
    if (here === "in") return false;
    const size = here === "new" ? await letThisIn(ctx, args, work) : undefined;
    await ownPart(ctx, work, size);
    return true;
  } finally {
    await clearLeft(ctx);
    await unlock();
  }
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

/** What the hub says to the key that this computer has. A network that hangs holds it up for half a minute. */
async function askHub({ io, paths }: Ctx): ReturnType<Ctx["io"]["look"]["hub"]> {
  const wait = io.out.wait("Asking your hub");
  try {
    return await io.look.hub(paths.bin);
  } finally {
    wait.clear();
  }
}

/** "MacBook-Air is in my-workspace already", a run to go on with, or a computer that joins anew. */
async function standing(ctx: Ctx, { word, door }: JoinArgs): Promise<"in" | "goes on" | "new"> {
  const { io, paths, state } = ctx;
  const { bootstrap, done, folder, joined, router } = state;
  const { home } = io.sys;
  const anew = (): "new" => {
    if (folder !== undefined && bootstrap !== undefined) state.hadFolder = { path: folder.path, id: folder.id, deploymentId: bootstrap.deploymentId };
    forgetHub(ctx);
    delete state.cloudflare;
    delete state.folder;
    return "new";
  };
  if (!hasHub(state) || (await io.fs.stat(paths.bin)) === null) return anew();
  if (joined === undefined && (bootstrap === undefined || done.launchd === undefined)) {
    throw new SetupError("init_unfinished", "This computer is setting up a hub of its own.", "go on with it: `npx lunafold init`");
  }
  // The key was lost on its way: nobody can get it back, so the hub is asked for another.
  if (joined !== undefined && done.keychain === undefined) return anew();

  const { spaceId, spaceName } = need(bootstrap, "workspace");
  const status = done.config === undefined ? null : await askHub(ctx);
  // A locked Keychain gives no key, and a computer that asked for another would be in the workspace twice.
  if (status === "no_key") throw keyGone(ctx, true);
  if (status === "refused") {
    io.out.info(`This computer was signed out of ${oneLine(spaceName)}. It joins again.`);
    return anew();
  }
  const name = oneLine(status?.spaces.find((s) => s.spaceId === spaceId)?.name ?? spaceName);
  const asked = door?.host ?? word;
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
  io.out.success(`This computer is in ${name} already. ${status === null ? "Its hub does not answer right now." : "Nothing to do."}`);
  return "in";
}

// ---- the hub and the yes -----------------------------------------------------------------------------------------------

/** Finds the hub, asks for the yes, and keeps this computer's key. Answers how much there is to download. */
async function letThisIn(ctx: Ctx, { word, door }: JoinArgs, work: Background): Promise<number> {
  const { io, opts, paths, session, state } = ctx;
  await checkNamed(ctx);
  const programHere = (await io.fs.stat(paths.bin)) !== null;
  const toolHere = await toolIsHere(ctx);
  // With a line nothing here needs Cloudflare. It takes longer than the program, so it starts first.
  if (door === undefined) loadTool(work);
  loadProgram(ctx);

  let signedOut: Promise<void> | undefined;
  const place: Pick<Approval, "pass" | "madeOn"> & { host: string } = await (async () => {
    if (door !== undefined) return { host: door.host, pass: { door: door.code }, madeOn: null };
    await cloudflareSignIn(ctx, work);
    const hub = await findHub(ctx, word);
    io.out.success(`Found ${described(ctx, hub)}.`);
    const prove = async () => {
      const { proof, sha256 } = newProof(io.random.bytes, Math.round(met.now()));
      const secrets = { LUNAFOLD_JOIN_SHA256: sha256 };
      await guarded(ctx, () => wranglerFor(ctx).putSecrets({ workerName: hub.name, accountId: hub.account.id, secrets }), "Asking your hub");
      return proof;
    };
    return { host: hostOf(hub), pass: { prove }, madeOn: told(hub, "LUNAFOLD_MADE_ON") };
  })();
  const met = await meet(ctx, place.host);

  try {
    const { got, trustAgain } = await approval(ctx, {
      ...place,
      ...met,
      // No spaces: in the owner's card a name with some could read like a sentence of the page.
      name: deviceNameFromHostname(io.sys.hostname, platformOf(io).os === "darwin" ? "Mac" : "Computer").replace(/\s+/g, "-"),
      roomBytes: await roomBytes(ctx),
      // Nothing after the request needs the account. It ends beside the wait, because Cloudflare can take its time.
      onAsked: () => void (signedOut = endSignIn(ctx)),
      program: () => quietly(work, PROGRAM, `${PROGRAM} did not download.`, installBinary),
      ready: () => checkNamed(ctx),
    });
    const { deploymentId, device, space } = got;
    state.deviceName = device.name;
    state.joined = { plan: got.plan, place: got.place };
    state.router = { workerName: "", host: place.host, customDomain: false };
    state.bootstrap = { deploymentId, laptopDeviceId: device.deviceId, machineDeviceId: null, spaceId: space.spaceId, spaceName: space.name, at: io.clock.now() };
    state.done = {};
    delete state.cloudflare;
    session.laptopToken = got.token;
    // Its own save is the first with all of the above.
    const keep = (own: Ctx) => keychain(own, () => trustAgain().catch(() => undefined));
    await quietly(work, "This computer's key", "This computer's key could not be kept.", keep);
    session.goOn = SAME_AGAIN;

    const made = door === undefined ? "" : `, made on ${oneLine(got.madeOn)} on ${day(got.madeAt, io.clock.now())}`;
    io.out.success(`This computer is ${device.name} in ${oneLine(space.name)}${made}.`);
    await signedOut;
    return space.totalBytes;
  } catch (e) {
    // "Nothing was changed on this computer" is true: the program came only to check the yes.
    if (state.joined === undefined && !programHere && opts.dev === undefined && state.binary !== undefined) {
      await io.fs.remove(paths.binDir);
      delete state.binary;
      ctx.made?.delete("program");
      await persist(ctx);
    }
    // Without a yes the tool goes too, after the sign-in that needs it has ended. A stop before the hub had the request keeps
    // it, for the next try.
    await signedOut;
    if (signedOut !== undefined && state.joined === undefined && !toolHere && state.tool !== undefined) {
      await io.fs.remove(paths.toolsDir);
      delete state.tool;
      ctx.made?.delete("tool");
      await persist(ctx);
    }
    throw e;
  }
}

// ---- this computer's own part ---------------------------------------------------------------------------------------------

const GB = 1e9;
const MB = 1e6;
const inWords = (bytes: number): string => (bytes >= GB ? `${(bytes / GB).toFixed(1)} GB` : `${Math.max(1, Math.round(bytes / MB))} MB`);

async function ownPart(ctx: Ctx, work: Background, size: number | undefined): Promise<void> {
  const { io, paths, state } = ctx;
  await quietly(work, PROGRAM, `${PROGRAM} did not download.`, installBinary);
  const name = oneLine(need(state.bootstrap, "workspace").spaceName);
  const { path, empty, look: seen } = await takePlace(ctx);
  const look = withKeys(seen, io.sys.env);
  const shown = tilde(io.sys.home, path);
  await quietly(work, "This computer's settings", "This computer's settings could not be written.", writeConfig);
  io.out.success(`Your folder is ${shown}. Your files and conversations download in the background.`);
  if (ctx.opts.folder !== undefined) await sayICloud(ctx, path);

  // It takes its time and nothing here waits for it: the background program looks for it when a session starts.
  work.start("Your agent's part", "Your agent's part was not installed.", async (own) => {
    if (await acpAdapter(own, state.binary?.sha256)) return;
    throw new SetupError("adapter_not_installed", "Your agent's part was not installed, so sessions from your phone cannot run here yet.", "install it: `npx lunafold init --adapter`");
  });
  await quietly(work, "Your agent's hooks", "Your agent's hooks were not installed.", hooks);
  if (state.done.hooks === undefined) io.out.warn("Your agent's hooks were not installed. Install them: `npx lunafold init`");
  const opens = agentLines(look, io);
  await quietly(work, "Lunafold in the background", "Lunafold did not start in the background.", (own) => launchAgent(own, { binaryChanged: true }));
  const byItself = await (await platformOf(io).service(ctx)).startsAtLogin();
  io.out.success(`Lunafold runs on this computer now${byItself ? ", and starts by itself" : ""}.`);
  // Whoever adds the line himself has to read it.
  if (state.noModifyPath === true || !ctx.opts.modifyPath) await commandOnPath(ctx);
  else await quietly(work, "The lunafold command", "The lunafold command was not added.", commandOnPath);
  const all = await work.finish();

  const signedIn = opens !== null && (await agentSignIn(ctx, opens));
  io.out.finish(all, `this computer is in ${name}.`);
  if (empty && size !== undefined && size > 0) io.out.info(`${shown} is still downloading (${inWords(size)}). It goes on by itself.`);
  const agent = signedIn ? opens : look?.agents.find((a: LookAgent) => a.state === "signed_in" || a.state === "unknown");
  const start = agent && (await agentStart(ctx, agent.command));
  io.out.info(`Next: ${start?.newWindow ? "in a new window, " : ""}\`cd ${typed(io.sys.home, path)}\`${start ? `, then type \`${start.type}\`` : ""}.`);
}
