// The folder that becomes the workspace (config.md §7, "The linked folder"). The first look finds it and setup takes it
// without a question: one line says which and why, and `f` names another one.
import { join, relative, resolve, sep } from "node:path";
import { NEW_FOLDER } from "../constants.ts";
import { type Ctx, persist } from "../context.ts";
import { AGENT_PROFILES, DEFAULTS, type FirstLook, type FolderRefusal, type FolderWhy, type LookFolder } from "../contract.ts";
import { SetupError } from "../errors.ts";
import type { Problem } from "../io/types.ts";
import { tilde } from "../lib/shell-path.ts";

export interface Chosen {
  path: string;
  /** `named`: the person said it, so it is linked at any size. `new`: `makeFolder` makes it. */
  why: FolderWhy;
  lastProject: string | null;
  /** The project that is linked in its place when it is too big: the one the person is in, or else used last. */
  smaller: Chosen | null;
}

/** `dir` itself or in it. */
const within = (dir: string, path: string): boolean => path === dir || path.startsWith(dir.endsWith(sep) ? dir : `${dir}${sep}`);

/** A path as a person writes it: `~` is home, and one that is not absolute starts where he is. */
const absolute = ({ io: { sys } }: Ctx, path: string): string => resolve(sys.cwd, /^~(?=\/|$)/.test(path) ? join(sys.home, path.slice(1)) : path);

const ask = (ctx: Ctx, folder?: string): Promise<FirstLook | null> =>
  ctx.io.look.first(ctx.paths.bin, { cwd: ctx.io.sys.cwd, ...(folder === undefined ? {} : { folder }) });

/** The first look of a run: at the folder that was named, else at the one that a run before wrote down. It says nothing. */
export const firstLook = (ctx: Ctx): Promise<FirstLook | null> =>
  ask(ctx, ctx.opts.folder === undefined ? ctx.state.folder?.path : absolute(ctx, ctx.opts.folder));

const newFolder = (ctx: Ctx): LookFolder => ({ path: join(ctx.io.sys.home, NEW_FOLDER), why: "new", projects: 0, lastProject: null });

/** What setup can say of a folder by itself: not where its links lead, and not what its disk can. */
async function refusalOf({ io }: Ctx, path: string): Promise<FolderRefusal | null> {
  const { home, env, platform } = io.sys;
  const it = await io.fs.stat(path);
  if (it === null) return "missing";
  if (!it.isDirectory) return "not_a_folder";
  if (within(path, home)) return "home";
  const settings = AGENT_PROFILES.flatMap(({ home: { dirEnv } }) => (dirEnv && env[dirEnv]) || []);
  if (settings.some((dir) => within(dir, path) || within(path, dir))) return "agent_settings";
  if (!within(home, path)) return null;
  const [first = "", ...rest] = relative(home, path).split(sep);
  if (first.startsWith(".")) return "hidden";
  if (first === "Library" && platform === "darwin") return "library";
  return rest.length === 0 && ["Documents", "Desktop", "Downloads"].includes(first) ? "whole" : null;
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
const BILLS = "Cloudflare's storage is free up to 10 GB, then it bills by the gigabyte.";

/** Why a folder that was named is not linked. */
function refusal({ io: { sys } }: Ctx, look: FirstLook): Problem {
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
      return { what: `${it} belongs to macOS and your apps, so it cannot be a workspace.` };
    case "whole":
      return { what: `${it} as a whole cannot be a workspace. A folder in it can.` };
    case "temporary":
      return { what: `${it} is a temporary folder: this computer deletes it by itself.` };
    case "disk":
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
async function inICloud({ io }: Ctx, path: string): Promise<boolean> {
  if (io.sys.platform !== "darwin") return false;
  return within(join(io.sys.home, "Library", "Mobile Documents"), path) || io.icloud.holds(path).catch(() => false);
}

/** Stands behind a line while another folder can still be named. */
const another = (ctx: Ctx): string => (ctx.io.prompt.interactive ? " Another\u00a0folder?\u00a0Press\u00a0f" : "");

/**
 * "Linked ~/dev, 12 projects, this one too.": which folder, and why when the person is not in it. A number that is not
 * whole is not said. `inCloud`: the better one that was left out, because it is in iCloud Drive.
 */
async function lineOf({ io }: Ctx, look: FirstLook | null, folder: LookFolder, inCloud?: string): Promise<string> {
  const { path, why, projects, lastProject } = folder;
  const it = `Linked ${tilde(io.sys.home, path)}`;
  const known = look?.complete === true && projects > 0;
  const all = known ? `${it}, ${projects} project${projects === 1 ? "" : "s"}` : it;
  const made = why === "new" && (await io.fs.stat(path)) === null ? `${it}, a new folder` : it;
  if (inCloud !== undefined) {
    return `${why === "new" ? made : all}. ${tilde(io.sys.home, inCloud)} is in iCloud Drive, which moves files off this Mac.`;
  }
  switch (why) {
    case "named":
    case "here":
      return `${all}.`;
    case "around":
      return known && projects > 1 ? `${all}, this one too.` : `${it}, with the project you are in.`;
    case "repository":
      return `${it}, the project you are in.`;
    case "most_used":
      return lastProject === path && projects <= 1 ? `${it}, the project you used last.` : `${all}. You work there most.`;
    case "usual_name":
      return `${all}. Most of yours are there.`;
    case "new":
      return `${made}. Put your projects in it.`;
  }
}

const chosen = ({ path, why, lastProject }: LookFolder, smaller: Chosen | null = null): Chosen => ({ path, why, lastProject, smaller });

/** Links a folder that the person named, with one more line when it is in iCloud Drive. */
async function linkNamed(ctx: Ctx, look: FirstLook, folder: LookFolder): Promise<Chosen> {
  const { io } = ctx;
  io.out.success(`${await lineOf(ctx, look, folder)}${another(ctx)}`);
  if (await inICloud(ctx, folder.path)) {
    const it = tilde(io.sys.home, folder.path);
    io.out.info(`${it} is in iCloud Drive too. To save space, iCloud can take its files off this Mac until you open them.`);
  }
  return chosen(folder);
}

/** Links a folder that setup found. One project of it may take its place (`settle`): the one the person is in, or used last. */
async function linkFound(ctx: Ctx, look: FirstLook, folder: LookFolder, inCloud?: string): Promise<Chosen> {
  ctx.io.out.success(`${await lineOf(ctx, look, folder, inCloud)}${another(ctx)}`);
  const { path, why, lastProject } = folder;
  const around = why === "around" ? look.folders.find((f) => f.why === "repository") : undefined;
  const last: LookFolder[] = lastProject === null ? [] : [{ path: lastProject, why: "most_used", projects: 1, lastProject }];
  const smaller = [...(around ? [around] : []), ...last].find((f) => f.path !== path);
  return chosen(folder, smaller && chosen(smaller));
}

/**
 * The folder to link, with its line. `look` is what `firstLook` answered. A folder that was named and may not be linked is
 * a stop. The folder of a hub that is there stays; that of a run that stopped before is taken again as long as it can be.
 */
export async function chooseFolder(ctx: Ctx, look: FirstLook | null): Promise<Chosen> {
  const { io, opts, state } = ctx;
  const named = opts.folder === undefined ? undefined : absolute(ctx, opts.folder);
  const before = state.folder;
  if (state.bootstrap !== undefined && before !== undefined) {
    if (named !== undefined && named !== before.path) {
      const what = `This computer's workspace is ${tilde(io.sys.home, before.path)}, and it stays there.`;
      throw new SetupError("folder_change_unsupported", what, "leave `--folder` out.");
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
    if (named !== undefined) throw stop("folder_invalid", refusal(ctx, seen));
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

// ---- the size (config.md §7) ----------------------------------------------------------------------------------------

/** What is too big about a folder; null: it fits. */
export interface Weighed {
  folder: string | null;
  smaller: string | null;
}

/** Counts what would sync, behind the screen, because it can take its time. `settle` says what comes of it. */
export async function weigh(ctx: Ctx, { path, why, smaller }: Chosen): Promise<Weighed> {
  const max = DEFAULTS.setupFolderMaxBytes;
  const tooBig = async (folder: string): Promise<string | null> => {
    const size = await ctx.io.look.size(ctx.paths.bin, folder, max);
    return size === null ? "is very big" : size.over ? `is over ${max / 1e9} GB` : null;
  };
  // The folder that setup would make can be there already, from an install before.
  const folder = why === "new" && (await ctx.io.fs.stat(path)) === null ? null : await tooBig(path);
  return { folder, smaller: folder !== null && smaller !== null ? await tooBig(smaller.path) : null };
}

/**
 * The size rule at its place, before anything is made in the account: a folder that was named is linked at any size, for
 * one that setup found a project of it is linked when it is too big, and when that is too big as well setup stops.
 */
export function settle(ctx: Ctx, folder: Chosen, weighed: Weighed): Chosen {
  const { out, sys } = ctx.io;
  const { smaller } = folder;
  if (weighed.folder === null) return folder;
  const big = `${tilde(sys.home, folder.path)} ${weighed.folder}`;
  if (folder.why === "named") {
    // A size that did not come says nothing about a folder.
    if (weighed.folder !== "is very big") out.info(`${big}. ${BILLS}`);
    return folder;
  }
  if (smaller === null) throw stop("folder_too_big", { what: `${big}.`, why: BILLS });
  const less = tilde(sys.home, smaller.path);
  if (weighed.smaller !== null) {
    const too = weighed.smaller === weighed.folder ? "is too" : weighed.smaller;
    throw stop("folder_too_big", { what: `${big}, and ${less} ${too}.`, why: BILLS });
  }
  const which = smaller.why === "repository" ? "the project you are in" : "the project you used last";
  out.warn(`${big}. Setup links ${less} instead, ${which}.${another(ctx)}`);
  return smaller;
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
    const path = absolute(ctx, typed.replace(/^(['"])(.*)\1$/, "$2").replace(/\\(.)/g, "$1"));
    const look = (await ask(ctx, path)) ?? (await ownLook(ctx, path));
    const [folder] = look.folders;
    if (folder !== undefined) return linkNamed(ctx, look, folder);
    io.out.fail(refusal(ctx, look));
  }
  io.out.success(`Linked ${kept}, as before.`);
  return now;
}

/** Makes a new folder, late: right before the settings of this computer name it. */
export async function makeFolder(ctx: Ctx, { path, why }: Chosen): Promise<void> {
  const { io, state } = ctx;
  if (why !== "new" || (await io.fs.stat(path)) !== null) return;
  ctx.made?.add("folder");
  try {
    await io.fs.mkdir(path, 0o755);
  } catch (e) {
    ctx.made?.delete("folder");
    throw new SetupError("folder_not_made", `The folder ${tilde(io.sys.home, path)} could not be made.`, NAME_IT, { cause: e });
  }
  if (state.folder !== undefined) state.folder.made = true;
  await persist(ctx);
}
