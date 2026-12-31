// The folder that becomes the workspace (config.md §7, "The linked folder"). The first look finds it and setup takes it
// without a question: one line says which and why, and `f` names another one.
import { basename, dirname, join, relative, resolve, sep } from "node:path";
import { NEW_FOLDER } from "../constants.ts";
import { type Ctx, persist } from "../context.ts";
import { AGENT_PROFILES, DEFAULTS, type FirstLook, type FolderRefusal, type FolderWhy, type LookFolder } from "../contract.ts";
import { SetupError } from "../errors.ts";
import type { Fs, Problem } from "../io/types.ts";
import { deviceNameFromHostname, validateDeviceName, validateDisplayName } from "../lib/names.ts";
import { withRetry } from "../lib/retry.ts";
import { tilde, typed } from "../lib/shell-path.ts";
import { onWindows, wrongDisk } from "../lib/windows.ts";
import { platformOf } from "../platform/index.ts";
import { routerFor } from "../steps/common.ts";
import { oneLine } from "../ui/look.ts";
import type { Background } from "./background.ts";
import { projectsOf } from "./projects.ts";

export interface Chosen {
  path: string;
  /** `named`: the person said it. `new`: `makeFolder` makes it. */
  why: FolderWhy;
}

/** Windows tells no letter's case apart. */
const folded = (path: string): string => (onWindows() ? path.toLowerCase() : path);
/** `dir` itself or in it. */
export const within = (dir: string, path: string): boolean => folded(path) === folded(dir) || folded(path).startsWith(folded(dir.endsWith(sep) ? dir : `${dir}${sep}`));

/** The folders that a Mac opens to a program only after its person allowed that. */
const ASKED_BY_MACOS = ["Documents", "Desktop", "Downloads"];

/** Right before the background program starts: whoever does not know this question says no, and then nothing syncs. */
export function sayMacAsks({ io }: Ctx, path: string): void {
  const its = platformOf(io).os === "darwin" ? ASKED_BY_MACOS.find((name) => within(join(io.sys.home, name), path)) : undefined;
  if (its !== undefined) io.out.info(`macOS asks now if Lunafold may open your ${its} folder. Choose Allow, or nothing syncs.`);
}

/** A path as a person writes it: `~` is home, and one that is not absolute starts where he is. */
export const absolute = ({ io: { sys } }: Ctx, path: string): string => resolve(sys.cwd, (onWindows() ? /^~(?=[\\/]|$)/ : /^~(?=\/|$)/).test(path) ? join(sys.home, path.slice(1)) : path);

const ask = (ctx: Ctx, folder?: string): Promise<FirstLook | null> =>
  ctx.io.look.first(ctx.paths.bin, { cwd: ctx.io.sys.cwd, ...(folder === undefined ? {} : { folder }) });

/** The first look of a run: at the folder that was named, else at the one that a run before wrote down. It says nothing. */
export const firstLook = (ctx: Ctx): Promise<FirstLook | null> =>
  ask(ctx, ctx.opts.folder === undefined ? ctx.state.folder?.path : absolute(ctx, ctx.opts.folder));

const newFolder = (ctx: Ctx): LookFolder => ({ path: join(ctx.io.sys.home, NEW_FOLDER), why: "new", projects: 0, lastProject: null });

/** The folders of a home folder with a person's things of all kinds: what the system makes, and what a cloud's program syncs. */
const PERSONAL =
  /^(?:documents|desktop|downloads|pictures|music|movies|videos|public|(?:dropbox|onedrive|google drive|my drive|nextcloud|owncloud|sync|mega|pclouddrive|insync|proton drive|box)(?: .*)?)$/i;

/** What setup can say of a folder by itself: not where its links lead, what its disk can or how a desktop calls its folders. */
async function refusalOf(ctx: Ctx, path: string): Promise<FolderRefusal | null> {
  const it = await ctx.io.fs.stat(path);
  if (it === null) return "missing";
  return it.isDirectory ? neverLinked(ctx, path) : "not_a_folder";
}

/** The part of it that the path alone says, also of a folder that is not there yet. */
export function neverLinked({ io }: Ctx, path: string): FolderRefusal | null {
  const { home, env, platform } = io.sys;
  if (within(path, home)) return "home";
  const settings = AGENT_PROFILES.flatMap(({ home: { dirEnv } }) => (dirEnv && env[dirEnv]) || []);
  if (settings.some((dir) => within(dir, path) || within(path, dir))) return "agent_settings";
  if (!within(home, path)) return null;
  const [first = "", ...rest] = relative(home, path).split(sep);
  if (first.startsWith(".")) return "hidden";
  if (first === "Library" && platform === "darwin") return "library";
  if (first.toLowerCase() === "appdata" && platform === "win32") return "library";
  return rest.length === 0 && PERSONAL.test(first) ? "whole" : null;
}

/** In place of a first look that gave no answer: the folder that was named or the one the person is in, else a new one. */
async function ownLook(ctx: Ctx, named?: string): Promise<FirstLook> {
  const path = named ?? ctx.io.sys.cwd;
  const why = await refusalOf(ctx, path);
  const found: LookFolder = { path, why: named === undefined ? "here" : "named", projects: 0, lastProject: null };
  const folders = why === null && (named !== undefined || within(ctx.io.sys.home, path)) ? [found] : [];
  if (named === undefined) folders.push(newFolder(ctx));
  return { complete: false, agents: [], folders, ...(why === null ? {} : { refused: { path, why } }) };
}

const NAME_IT = "name the folder you want: `npx lunafold init --folder <path>`";

/** Why a folder that was named is not linked. */
export function refusal({ io: { sys } }: Ctx, look: { refused?: FirstLook["refused"] }): Problem {
  const { path, why } = look.refused ?? { path: "", why: "missing" };
  const it = tilde(sys.home, path);
  switch (why) {
    case "missing":
      return { what: `There is no folder ${it}.` };
    case "not_a_folder":
      return { what: `${it} is a file, not a folder.` };
    case "home":
      if (path !== sys.home && within(path, sys.home)) return { what: `${it} holds your home folder, so it cannot be a workspace.` };
      return {
        what: "Your home folder cannot be a workspace.",
        why: "it holds your keys and sign-ins, and a workspace goes to every device.",
        fix: "name a folder in it, such as ~/dev.",
      };
    case "agent_settings":
      return {
        what: `${it} holds an agent's settings, so it cannot be a workspace.`,
        why: "Lunafold syncs what belongs to your sessions by itself.",
      };
    case "hidden":
      return {
        what: `${it} is a hidden folder of your home folder, so it cannot be a workspace.`,
        why: "such folders hold keys and the settings of programs.",
      };
    case "library":
      return { what: `${it} belongs to ${sys.platform === "win32" ? "Windows" : "macOS"} and your apps, so it cannot be a workspace.` };
    case "whole":
      return { what: `${it} as a whole cannot be a workspace. A folder in it can.` };
    case "temporary":
      return { what: `${it} is a temporary folder: this computer deletes it by itself.` };
    case "disk":
      if (sys.platform === "win32") return wrongDisk(it);
      return {
        what: `${it} is on a disk that cannot hold a workspace.`,
        why: "it does not report changes, or does not keep permissions.",
      };
    case "not_yours":
      return { what: `You may not write in ${it}.` };
  }
}

const stop = (code: string, { what, why, fix }: Problem): SetupError =>
  new SetupError(code, what, fix ?? NAME_IT, why === undefined ? {} : { why });

/** iCloud Drive syncs the same files and can take them off the disk. A check that fails counts as no. */
export async function inICloud({ io }: Ctx, path: string): Promise<boolean> {
  if (io.sys.platform !== "darwin") return false;
  return within(join(io.sys.home, "Library", "Mobile Documents"), path) || io.icloud.holds(path).catch(() => false);
}

/** `f` is heard: somebody can press it, and the hub is not one that already has a workspace (`--recover`). */
const canChange = ({ io, opts }: Ctx): boolean => io.prompt.interactive && !opts.recover;

/** Why setup itself does not take a folder there. */
export const cloudMoves = ({ io }: Ctx, path: string): string => `${tilde(io.sys.home, path)} is in iCloud Drive, which moves files off this Mac.`;

/** One more line about a folder that the person named. */
export async function sayICloud(ctx: Ctx, path: string): Promise<void> {
  if (!(await inICloud(ctx, path))) return;
  ctx.io.out.info(`${tilde(ctx.io.sys.home, path)} is in iCloud Drive too. To save space, iCloud can take its files off this Mac until you open them.`);
}

/** Stands behind a line while another folder can still be named. */
const another = (ctx: Ctx): string => (canChange(ctx) ? " Another\u00a0folder?\u00a0Press\u00a0f" : "");

/**
 * "Your folder: ~/dev, 12 projects, this one too.": which one, and why when the person is not in it. A number that is not
 * whole is not said. `inCloud`: the better one that was left out, because it is in iCloud Drive.
 */
async function lineOf(ctx: Ctx, look: FirstLook | null, folder: LookFolder, inCloud?: string): Promise<string> {
  const { io } = ctx;
  const { path, why, projects, lastProject } = folder;
  const it = `Your folder: ${tilde(io.sys.home, path)}`;
  const known = look?.complete === true && projects > 0;
  const all = known ? `${it}, ${projects} project${projects === 1 ? "" : "s"}` : it;
  // Before the sign-in nobody knows of a workspace that is there, and that one has its own place.
  const unless = ctx.state.bootstrap !== undefined || ctx.opts.newHub ? "" : ", unless you have a workspace already";
  const made = why === "new" && (await io.fs.stat(path)) === null ? `${it}, a new folder${unless}` : it;
  if (inCloud !== undefined) return `${why === "new" ? made : all}. ${cloudMoves(ctx, inCloud)}`;
  switch (why) {
    case "named":
    case "here":
    case "usual_name":
      return `${all}.`;
    case "around":
      return known && projects > 1 ? `${all}, this one too.` : `${it}, with the project you are in.`;
    case "repository":
      return `${it}, the project you are in.`;
    case "most_used":
      return lastProject === path && projects <= 1 ? `${it}, the project you used last.` : `${all}. You work there most.`;
    case "new":
      return `${made}. Put your projects in it.`;
  }
}

const chosen = ({ path, why }: LookFolder): Chosen => ({ path, why });

/** Links a folder that the person named, with one more line when it is in iCloud Drive. */
async function linkNamed(ctx: Ctx, look: FirstLook, folder: LookFolder): Promise<Chosen> {
  ctx.io.out.success(`${await lineOf(ctx, look, folder)}${another(ctx)}`);
  await sayICloud(ctx, folder.path);
  return chosen(folder);
}

/** Links a folder that setup found. */
async function linkFound(ctx: Ctx, look: FirstLook, folder: LookFolder, inCloud?: string): Promise<Chosen> {
  ctx.io.out.success(`${await lineOf(ctx, look, folder, inCloud)}${another(ctx)}`);
  return chosen(folder);
}

/** Files of the folder can be at the hub: the program that sends them has run here, or this computer was in the list, and nothing kept it from starting. */
export const wasSent = ({ joined, done, adapterVersionsInUse }: Ctx["state"]): boolean =>
  joined !== undefined || done.launchd !== undefined || done.trust !== undefined || adapterVersionsInUse !== undefined;

/** A workspace stays in its folder: one in another folder is a second one, with a hub of its own. */
const anotherHub = (path: string): string =>
  `Another folder gets a hub of its own: \`npx lunafold uninstall\`, then \`npx lunafold init --new --folder ${path}\``;

/**
 * The folder to link, with its line. `look` is what `firstLook` answered. A folder that was named and may not be linked is
 * a stop. `stays`: the one that is written down is the workspace for good; else it is taken again as long as it can be.
 */
export async function chooseFolder(ctx: Ctx, look: FirstLook | null, stays = wasSent(ctx.state)): Promise<Chosen> {
  const { io, opts, state } = ctx;
  const named = opts.folder === undefined ? undefined : absolute(ctx, opts.folder);
  const before = state.folder;
  if (stays && before !== undefined) {
    if (named !== undefined && named !== before.path) {
      const what = `This computer's workspace is ${tilde(io.sys.home, before.path)}, and it stays there.`;
      throw new SetupError("folder_change_unsupported", what, `leave \`--folder\` out.\n${anotherHub(typed(io.sys.home, named))}`);
    }
    // Nothing is synced before the settings are there: until then a folder that is not there is one that is still to come.
    const toCome = state.done.config === undefined && (await io.fs.stat(before.path)) === null;
    const seen = look?.folders.find((f) => f.path === before.path);
    const folder: LookFolder = { projects: 0, lastProject: null, ...seen, path: before.path, why: toCome ? "new" : "named" };
    io.out.success(await lineOf(ctx, look, folder));
    return chosen(folder);
  }

  let seen = look ?? (await ownLook(ctx, named ?? before?.path));
  const first = seen.folders[0];
  if (named !== undefined || before !== undefined) {
    if (first !== undefined) {
      if (named !== undefined || before?.named === true) return linkNamed(ctx, seen, first);
      return linkFound(ctx, seen, { ...first, why: "here" });
    }
    if (named !== undefined) {
      // One that setup makes can be named before it is there, also as a run that was cut has said it.
      const own = [newFolder(ctx).path, ...(before === undefined || before.named ? [] : [before.path])];
      if (seen.refused?.why === "missing" && own.includes(named)) return linkFound(ctx, seen, { ...newFolder(ctx), path: named });
      throw stop("folder_invalid", refusal(ctx, seen));
    }
    // It is gone, or may not be linked any more: as if there had been no run before.
    seen = (await ask(ctx)) ?? (await ownLook(ctx));
  }
  let inCloud: string | undefined;
  for (const folder of seen.folders) {
    if (folder.why === "new" || !(await inICloud(ctx, folder.path))) return linkFound(ctx, seen, folder, inCloud);
    inCloud ??= folder.path;
  }
  return linkFound(ctx, seen, newFolder(ctx), inCloud);
}

/**
 * How many folders of it would sync, counted behind the screen, because it can take its time: Linux watches each by itself,
 * up to a limit. Its size does not matter (D-807). 0: nobody knows.
 */
export async function countFolders(ctx: Ctx, { path }: Partial<Chosen> & { path: string }): Promise<number> {
  const { fs, look } = ctx.io;
  if (platformOf(ctx.io).os !== "linux" || (await fs.stat(path)) === null) return 0;
  // A dry run has not installed what counts.
  if (ctx.dryRun && (await fs.stat(ctx.paths.bin)) === null) return 0;
  return (await look.size(ctx.paths.bin, path, Number.MAX_SAFE_INTEGER))?.folders ?? 0;
}

/**
 * After `f`: one question, for a path. Enter alone keeps the folder. A path that may not be linked says why, and setup asks
 * once more.
 */
export async function otherFolder(ctx: Ctx, now: Chosen): Promise<Chosen> {
  const { io } = ctx;
  const kept = tilde(io.sys.home, now.path);
  for (let n = 0; n < 2; n++) {
    const typed = (await io.prompt.text(`Folder (Enter keeps ${kept})`, { validate: () => null })).trim();
    if (typed === "") break;
    // A folder that is pulled into a terminal comes with quotes, or with a \ before each space.
    const bare = typed.replace(/^(['"])(.*)\1$/, "$2");
    const path = absolute(ctx, onWindows() ? bare : bare.replace(/\\(.)/g, "$1"));
    const look = (await ask(ctx, path)) ?? (await ownLook(ctx, path));
    const [folder] = look.folders;
    if (folder !== undefined) return linkNamed(ctx, look, folder);
    io.out.fail(refusal(ctx, look));
  }
  io.out.success(`Your folder: ${kept}, as before.`);
  return now;
}

/** Makes a new folder, late: right before the settings of this computer name it. */
export async function makeFolder(ctx: Ctx, { path, why }: Chosen): Promise<void> {
  const { io, state } = ctx;
  if (why !== "new" || (await io.fs.stat(path)) !== null) return;
  ctx.made?.add("folder");
  try {
    await io.fs.mkdir(path);
  } catch (e) {
    ctx.made?.delete("folder");
    throw new SetupError("folder_not_made", `The folder ${tilde(io.sys.home, path)} could not be made.`, NAME_IT, { cause: e });
  }
  if (state.folder !== undefined) state.folder.made = true;
  await persist(ctx);
}

/** The one that setup made, where the person took another: it goes again when nobody has put anything into it. */
async function unmakeFolder({ io, made, state }: Ctx): Promise<void> {
  if (state.folder?.made !== true) return;
  await io.fs.removeEmpty(state.folder.path);
  made?.delete("folder");
}

// ---- the folder of a run ----------------------------------------------------------------------------------------------

/** The same folder answers under a name in other letters (APFS does that unless told otherwise). */
export async function isCaseInsensitive(fs: Fs, path: string): Promise<boolean> {
  // A new folder will be like the one it is made in.
  let there = path;
  while (there !== dirname(there) && (await fs.stat(there)) === null) there = dirname(there);
  const flipped = [...there].map((c) => (c === c.toLowerCase() ? c.toUpperCase() : c.toLowerCase())).join("");
  return flipped === there || (await fs.stat(flipped))?.isDirectory === true;
}

/** Writes the folder down, with the workspace's name and this computer's. */
async function record(ctx: Ctx, { path, why }: Chosen): Promise<void> {
  const { io, opts, state } = ctx;
  const before = state.folder?.path === path ? state.folder : undefined;
  const name = opts.spaceName ?? before?.name ?? ([...oneLine(basename(path))].slice(0, DEFAULTS.displayNameMaxChars).join("").trim() || "workspace");
  const wrongName = validateDisplayName(name);
  if (wrongName !== null) throw new SetupError("usage", `--space-name: ${wrongName}.`);
  state.deviceName = opts.deviceName ?? state.deviceName ?? deviceNameFromHostname(io.sys.hostname, platformOf(io).os === "darwin" ? "Mac" : "Computer");
  const wrongDevice = validateDeviceName(state.deviceName);
  if (wrongDevice !== null) throw new SetupError("usage", `--device-name: ${wrongDevice}.`);
  state.folder = {
    path,
    name,
    caseInsensitive: await isCaseInsensitive(io.fs, path),
    ...(before?.made ? { made: true } : {}),
    ...(why === "named" || before?.named ? { named: true } : {}),
  };
  await persist(ctx);
}

export interface Pick {
  /** The folder of the record. */
  now(): Chosen;
  /** Once no question about it is open and its folders are counted, before anything is made in the account. */
  settled(): Promise<Chosen>;
  /** `f` and `k` are off: the folder is final, and what of it stays on this computer. */
  close(): Promise<Chosen>;
}

/**
 * The folder of this run: found or named, said in a line, written down, and counted behind the screen. `f` takes another
 * one from now on until `close`, and `k` keeps projects of it on this computer (run/projects.ts). A question that is open
 * then holds both others up, and what went wrong in it comes there.
 */
export async function pickFolder(ctx: Ctx, look: FirstLook | null, behind: Background, stays?: boolean): Promise<Pick> {
  const { io } = ctx;
  const fixed = (stays ?? wasSent(ctx.state)) && ctx.state.folder !== undefined;
  let chosen = await chooseFolder(ctx, look, fixed);
  /** The question after `f` or `k`. */
  let asking: Promise<void> | undefined;
  const projects = projectsOf(ctx, behind, {
    offers: !fixed && !ctx.opts.recover,
    key: canChange(ctx),
    idle: async () => {
      while (asking !== undefined) await asking;
    },
  });
  if (fixed) {
    await projects.folder(chosen.path);
    return { now: () => chosen, settled: async () => chosen, close: async () => chosen };
  }
  await record(ctx, chosen);
  await projects.folder(chosen.path);

  const count = () => {
    const folder = chosen;
    const it = tilde(io.sys.home, folder.path);
    return { folder, it, job: behind.start(`the folders in ${it}`, `${it} could not be counted.`, (own) => countFolders(own, folder)) };
  };
  let counting = count();
  let settled = false;
  let wrong: { error: unknown } | undefined;
  const change = async () => {
    const other = await otherFolder(ctx, chosen);
    if (other === chosen) return;
    if (other.path !== chosen.path) await unmakeFolder(ctx);
    chosen = other;
    await record(ctx, chosen);
    if (!settled) counting = count();
    await projects.folder(chosen.path, ({ message }) => io.out.fail({ what: message }));
  };
  const answered = async () => {
    await asking;
    if (wrong !== undefined) throw wrong.error;
  };
  const deaf = canChange(ctx)
    ? io.keys.listen((key) => {
        if (key !== "f" && key !== "k") return false;
        if (asking !== undefined) return;
        asking = (key === "f" ? change() : projects.pressed())
          ?.catch((error: unknown) => void (wrong = { error }))
          .finally(() => (asking = undefined));
      })
    : () => undefined;
  await projects.shown();

  return {
    now: () => chosen,
    async settled() {
      for (;;) {
        await answered();
        const { folder, it, job } = counting;
        const wait = job.state() === "runs" ? io.out.wait(`Looking at ${it}`) : undefined;
        const folders = await job.result().finally(() => wait?.clear());
        await answered();
        if (folder !== chosen) continue;
        settled = true;
        await platformOf(io).watches(io, chosen.path, folders);
        return chosen;
      }
    },
    async close() {
      deaf();
      await answered();
      if (canChange(ctx)) {
        const quiet = io.keys.listen((key) => {
          if (key === "k") return projects.late();
          if (key !== "f") return false;
          quiet();
          io.out.info(`${tilde(io.sys.home, chosen.path)} is your folder now, and it stays there. ${anotherHub("<path>")}`);
        });
      }
      return chosen;
    },
  };
}

/** After `f`, the hub's workspace gets the name of the folder that is linked now. Without this run's key it keeps its own. */
export async function nameWorkspace(ctx: Ctx): Promise<void> {
  const { io, session, state } = ctx;
  const { bootstrap, folder } = state;
  const admin = session.adminToken;
  if (bootstrap === undefined || folder === undefined || admin === undefined || bootstrap.spaceName === folder.name) return;
  const { name } = await withRetry(io.clock, () => routerFor(ctx).renameSpace(admin, bootstrap.spaceId, folder.name));
  bootstrap.spaceName = folder.name = name;
  await persist(ctx);
}
