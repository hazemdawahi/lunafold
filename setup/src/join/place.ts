// Where the workspace goes on a computer that joins (config.md §7, "On a computer that joins"): at the same place below the
// home folder as on the computer that made the hub. A folder that holds anything is never touched: the workspace goes
// beside it.
import { dirname, join } from "node:path";
import { NEW_FOLDER } from "../constants.ts";
import { type Ctx, persist } from "../context.ts";
import { DEFAULTS, type FirstLook, type FolderRefusal } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { underAgent } from "../io/agents.ts";
import type { Fs } from "../io/types.ts";
import { tilde } from "../lib/shell-path.ts";
import { onWindows } from "../lib/windows.ts";
import { absolute, cloudMoves, inICloud, isCaseInsensitive, neverLinked, refusal } from "../run/folder.ts";
import type { SetupState } from "../state.ts";
import { need } from "../steps/common.ts";

/** The Finder and Windows leave these files in a folder that a person only looked at. */
const holdsNothing = (names: string[]): boolean => names.every((name) => name === ".DS_Store" || (onWindows() && name.toLowerCase() === "desktop.ini"));

/** What is in the way at `path`; null: nothing is there, or an empty folder. */
async function inTheWay(fs: Fs, path: string): Promise<"has files already" | "is not a folder" | "cannot be read" | null> {
  try {
    const it = await fs.stat(path);
    if (it === null && (await fs.lstat(path)) === null) return null;
    if (it?.isDirectory !== true) return "is not a folder";
    return holdsNothing(await fs.readdir(path)) ? null : "has files already";
  } catch {
    return "cannot be read";
  }
}

/** Windows makes no folder of that name, or one of another name. */
const wrongHere = (name: string): boolean => onWindows() && (/[<>:"|?*]|[. ]$/.test(name) || /^(?:con|prn|aux|nul|com\d|lpt\d)(?:\.|$)/i.test(name));

/** The hub says it, so it is read as a stranger's: a way down from the home folder, or nothing. */
export function safePlace(place: string | null): string | null {
  if (place === null || /[\p{Cc}\\]/u.test(place)) return null;
  const parts = place.split("/");
  return parts.every((part) => part !== "" && part !== "." && part !== ".." && !wrongHere(part)) ? place : null;
}

/** The workspace's name as a folder; one that is no name of a folder becomes setup's usual one. */
const folderName = (name: string): string =>
  /^[.\s]|[/\\\p{Cc}]|\s$/u.test(name) || name === "" || wrongHere(name) || Buffer.byteLength(name) > DEFAULTS.segmentMaxBytes ? NEW_FOLDER : name;

/** The folder that this computer had is still that one: another can stand at its path by now, with another's work in it. */
async function isStill(fs: Fs, had: SetupState["hadFolder"] | SetupState["folder"], path = had?.path): Promise<boolean> {
  if (had?.id === undefined || had.path !== path) return false;
  return (await fs.stat(had.path).catch(() => null))?.id === had.id;
}

const inTheWayOf = (ctx: Ctx, path: string, what: string): SetupError =>
  new SetupError("folder_not_empty", `${tilde(ctx.io.sys.home, path)} ${what}.`, "name an empty folder, or leave `--folder` out.");
const refused = (ctx: Ctx, path: string, why: FolderRefusal): SetupError => {
  const { what, why: because } = refusal(ctx, { refused: { path, why } });
  return new SetupError("folder_invalid", what, "name another folder: run the same command with `--folder <path>`", because === undefined ? {} : { why: because });
};

/** Looks at the folder that was named, before anybody is asked for a yes. What the disk can do is known only later. */
export async function checkNamed(ctx: Ctx): Promise<void> {
  if (ctx.opts.folder === undefined) return;
  const { fs } = ctx.io;
  const path = absolute(ctx, ctx.opts.folder);
  const why = neverLinked(ctx, path);
  if (why !== null) throw refused(ctx, path, why);
  const what = await inTheWay(fs, path);
  if (what !== null && !(await isStill(fs, ctx.state.folder ?? ctx.state.hadFolder, path))) throw inTheWayOf(ctx, path, what);
}

/** `path`, or what is there of the way to it. */
async function nearest(fs: Fs, path: string): Promise<string> {
  let there = path;
  while ((await fs.stat(there).catch(() => null)) === null && there !== dirname(there)) there = dirname(there);
  return there;
}

/** What stays free of a disk (auth.md §4.7): a share, but no more than `diskReserveMaxBytes` of a big one. */
const reserve = (total: number): number => Math.min((total * DEFAULTS.joinDiskFreePercent) / 100, DEFAULTS.diskReserveMaxBytes);

/** What the disk of the folder can take, less what stays free on it; undefined: it does not say. */
export async function roomBytes(ctx: Ctx): Promise<number | undefined> {
  const { io, opts } = ctx;
  const disk = await io.fs.space(await nearest(io.fs, opts.folder === undefined ? io.sys.home : absolute(ctx, opts.folder)));
  return disk === null ? undefined : Math.max(0, Math.floor(disk.free - reserve(disk.total)));
}

export interface Taken {
  path: string;
  /** It held nothing when it was taken, so everything is still to come. */
  empty: boolean;
  /** What the program said of it, with the agents of this computer; null: no answer. */
  look: FirstLook | null;
}

/**
 * Makes the folder, notes it as this computer's, and asks the program whether it may be linked: of a folder that is not
 * there nobody can say. One that may not is taken away again, when this run made it.
 */
async function take(ctx: Ctx, path: string): Promise<Taken | FolderRefusal> {
  const { io, state } = ctx;
  const { spaceName } = need(state.bootstrap, "workspace");
  // Not even made: the folders around it would be made with it.
  const never = neverLinked(ctx, path);
  if (never !== null) return never;
  const there = await io.fs.stat(path);
  const make = there === null;
  state.folder = { path, name: spaceName, caseInsensitive: true, ...(make || state.folder?.made ? { made: true } : {}), ...(make ? {} : { id: there.id }) };
  // Before it is made: a run that is cut finds it again.
  await persist(ctx);
  if (make) {
    ctx.made?.add("folder");
    try {
      await io.fs.mkdir(path, 0o755);
    } catch (e) {
      ctx.made?.delete("folder");
      delete state.folder;
      await persist(ctx);
      throw new SetupError("folder_not_made", `The folder ${tilde(io.sys.home, path)} could not be made.`, "name another one: run the same command with `--folder <path>`", { cause: e });
    }
  }
  const look = await io.look.first(ctx.paths.bin, { cwd: io.sys.cwd, folder: path });
  const why = look === null || look.folders.length > 0 ? null : (look.refused?.why ?? "disk");
  const empty = (await inTheWay(io.fs, path)) === null;
  if (why === null) {
    state.folder.caseInsensitive = await isCaseInsensitive(io.fs, path);
    delete state.hadFolder;
    return { path, empty, look };
  }
  if (make && empty) await io.fs.remove(path);
  ctx.made?.delete("folder");
  delete state.folder;
  await persist(ctx);
  return why;
}

/** The workspace's folder on this computer, there and noted. A run that was cut, and an install before, keep theirs. */
export async function takePlace(ctx: Ctx): Promise<Taken> {
  const { io, opts, state } = ctx;
  const { home } = io.sys;
  const { deploymentId, spaceName } = need(state.bootstrap, "workspace");
  const only = async (path: string): Promise<Taken> => {
    const taken = await take(ctx, path);
    if (typeof taken === "string") throw refused(ctx, path, taken);
    return taken;
  };

  const before = state.folder ?? state.hadFolder;
  const ofThis = state.folder !== undefined || before === undefined || state.hadFolder?.deploymentId === deploymentId;
  const still = await isStill(io.fs, before);
  if (opts.folder !== undefined) {
    const named = absolute(ctx, opts.folder);
    if (state.folder !== undefined && named !== state.folder.path) {
      throw new SetupError("folder_change_unsupported", `This computer's workspace is ${tilde(home, state.folder.path)}, and it stays there.`, "leave `--folder` out.");
    }
    const what = still && before?.path === named ? null : await inTheWay(io.fs, named);
    if (what !== null) throw inTheWayOf(ctx, named, what);
    return only(named);
  }
  // The folder of a run that was cut may be still to come.
  if (before !== undefined && ofThis && (still || (state.folder !== undefined && (await inTheWay(io.fs, before.path)) === null))) return only(before.path);
  delete state.folder;
  if (before !== undefined && !ofThis && still) {
    // Of another hub, which may be deleted: only the person knows whether its files belong into this one.
    const it = tilde(home, before.path);
    const person = io.prompt.interactive && underAgent(io.sys.env) === undefined;
    if (person && (await io.prompt.confirm(`Use ${it} again, the folder that was linked here before? Nothing in it is deleted, and files that differ are kept twice.`, true))) return only(before.path);
    io.out.info(`${it} is not linked any more. It stays as it is.`);
  }

  const place = safePlace(state.joined?.place ?? null);
  const byName = join(home, folderName(spaceName));
  /** Why it is not the first place. */
  let because: string | undefined;
  for (const wanted of place === null ? [byName] : [join(home, place), byName]) {
    if (wanted !== byName && (await inICloud(ctx, await nearest(io.fs, wanted)))) {
      because = cloudMoves(ctx, wanted);
      continue;
    }
    // Beside what is there: `~/dev-2`, `~/dev-3`.
    let path = wanted;
    for (let n = 2; ; n++) {
      const what = await inTheWay(io.fs, path);
      if (what === null) break;
      because ??= `${tilde(home, path)} ${what}${what === "has files already" ? ", and they stay as they are" : ""}.`;
      path = `${wanted}-${n}`;
    }
    const taken = await take(ctx, path);
    if (typeof taken === "string") {
      if (wanted === byName) throw refused(ctx, path, taken);
      because ??= refusal(ctx, { refused: { path, why: taken } }).what;
      continue;
    }
    if (because !== undefined) io.out.info(`${because} Your workspace goes to ${tilde(home, path)}.`);
    return taken;
  }
  throw new Error("internal: no place was looked at");
}
