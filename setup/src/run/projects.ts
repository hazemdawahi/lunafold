// What stays on this computer (keep-here.md §9): the names of the projects that will sync, the key `k`, and `--keep-here`.
// The list is read behind the screen and holds the run up for a second at most. What the person picks is in setup-state.json
// until the program has written it down, which is before that program starts.
import { basename, join, posix } from "node:path";
import { type Ctx, persist } from "../context.ts";
import { DEFAULTS, type FolderProjects } from "../contract.ts";
import { GOES_ON, KEEP_WHOLE, SetupError } from "../errors.ts";
import { tilde } from "../lib/shell-path.ts";
import { onWindows } from "../lib/windows.ts";
import { ours } from "../steps/common.ts";
import { oneLine, plain, widthOf } from "../ui/look.ts";
import { type Background, listed } from "./background.ts";

/** A name takes no more columns than this, and two of them stand beside each other in a window of 50. */
const NAME_COLUMNS = 22;
const ROW_COLUMNS = 44;
const GAP = 4;

/** null: the program did not answer, or a dry run has not installed it. */
async function projectsIn({ io, paths }: Ctx, folder: string): Promise<FolderProjects | null> {
  if ((await io.fs.stat(folder)) === null) return { projects: [], more: 0, complete: true };
  if ((await io.fs.stat(paths.bin)) === null) return null;
  return io.look.projects(paths.bin, folder);
}

const onScreen = (text: string): string => oneLine(plain(text)) || "?";
function short(name: string): string {
  const shown = onScreen(name);
  if (widthOf(shown) <= NAME_COLUMNS) return shown;
  const kept = [...shown];
  while (widthOf(kept.join("")) > NAME_COLUMNS - 3) kept.pop();
  return `${kept.join("").trimEnd()}...`;
}
/** What each project is called on the screen: by its path where two names look the same. */
function labels(projects: FolderProjects["projects"]): string[] {
  const names = projects.map(({ name }) => short(name));
  return names.map((name, i) => (names.indexOf(name) === names.lastIndexOf(name) ? name : onScreen(projects[i]?.path ?? "")));
}
/** Every project of the folder is in it. */
const whole = (list: FolderProjects): boolean => list.more === 0 && list.complete === true;

/** The ones that the person picked in this folder, by their paths. */
const chosenIn = ({ state }: Ctx, folder: string): string[] => (state.keepHere?.folder === folder ? state.keepHere.paths : []);
async function choose(ctx: Ctx, folder: string, paths: string[]): Promise<void> {
  if (paths.length === 0) delete ctx.state.keepHere;
  else ctx.state.keepHere = { folder, paths };
  await persist(ctx);
}

/** `list`: null when nobody read it. A name that another project can have too is told by its path. */
function sayKept({ io }: Ctx, paths: string[], list: FolderProjects | null): void {
  if (paths.length === 0) return;
  const called = list === null ? [] : labels(list.projects);
  const names = paths.map((path) => {
    const at = list === null || !whole(list) ? -1 : list.projects.findIndex((p) => p.path === path);
    return called[at] ?? onScreen(path);
  });
  io.out.success(`${listed(names)} ${names.length === 1 ? "stays" : "stay"} on this computer only.`);
}

/** "backend, dashboard, ml-training, personal and 8 more will sync." `key`: `k` is heard. */
function sayNames({ io }: Ctx, list: FolderProjects, kept: string[], key: boolean): void {
  const called = labels(list.projects);
  const names = called.filter((_, i) => !kept.includes(list.projects[i]?.path ?? ""));
  if (names.length === 0) return;
  const first = names.slice(0, DEFAULTS.setupNamesShown);
  const elsewhere = kept.filter((path) => !list.projects.some((p) => p.path === path)).length;
  const more = names.length - first.length + Math.max(0, list.more - elsewhere);
  const rest = list.complete !== true ? "more" : more > 0 ? `${more} more` : undefined;
  io.out.info(`${rest === undefined ? listed(first) : `${first.join(", ")} and ${rest}`} will sync.`);
  if (key) io.out.info("Keep one on this computer only? Press\u00a0k");
}

/** The numbers and names, in two columns where they fit. */
function numbered(names: string[]): string {
  const digits = String(names.length).length;
  const cells = names.map((name, i) => `${String(i + 1).padStart(digits)} ${name}`);
  const wide = Math.max(...cells.map(widthOf)) + GAP;
  const rows = 2 * wide - GAP <= ROW_COLUMNS && cells.length > 1 ? Math.ceil(cells.length / 2) : cells.length;
  return cells
    .slice(0, rows)
    .map((cell, i) => (cells[i + rows] === undefined ? cell : `${cell}${" ".repeat(wide - widthOf(cell))}${cells[i + rows]}`))
    .join("\n");
}

const numbersOf = (typed: string): number[] => [...new Set(typed.split(/[\s,]+/).filter((n) => n !== "").map(Number))];

/** After `k`: one question, for numbers. Enter alone keeps none, or what was picked before. */
async function ask(ctx: Ctx, folder: string, list: FolderProjects): Promise<void> {
  const { io } = ctx;
  const { projects } = list;
  const kept = chosenIn(ctx, folder);
  io.out.info(numbered(labels(projects)));
  if (!whole(list)) io.out.info("Is it not here? Start setup again with `--keep-here <name>`.");
  const before = projects.flatMap(({ path }, i) => (kept.includes(path) ? [i + 1] : []));
  const such = projects.length === 1 ? "1" : projects.length < 7 ? "1 or 1 2" : "4 or 4 7";
  const typed = await io.prompt.text(`Which stay on this computer only? ${before.length > 0 ? "0 is none" : `Such as ${such}`}`, {
    default: before.join(" "),
    validate: (answer) => {
      const numbers = numbersOf(answer);
      const right = numbers.every((n) => Number.isInteger(n) && n >= 0 && n <= projects.length) && (!numbers.includes(0) || numbers.length === 1);
      return right ? null : `enter numbers from 1 to ${projects.length}`;
    },
  });
  const picked = numbersOf(typed).flatMap((n) => projects[n - 1]?.path ?? []);
  // One that `--keep-here` named need not be in the list.
  const others = kept.filter((path) => !projects.some((p) => p.path === path));
  await choose(ctx, folder, [...others, ...picked]);
  if (picked.length === 0) io.out.info("All of them will sync.");
  else sayKept(ctx, picked, list);
}

/** The repository that the folder at `path` is only a part of: its files are in that one's history too (keep-here.md §1). */
async function partOf({ io }: Ctx, folder: string, path: string): Promise<string | undefined> {
  for (let at = path; ; at = posix.dirname(at)) {
    // One with a `.git` of its own is no part; the program tells what a `.git` that is a file stands for.
    if ((await io.fs.stat(join(folder, ...at.split("/"), ".git"))) !== null) return at === path ? undefined : at === "." ? basename(folder) : at;
    if (at === ".") return undefined;
  }
}

/**
 * The project of the folder that a person calls so: by its path, or by its name when only one has it. A folder that is there
 * and in no list counts by its path, as `lunafold projects --keep-here` takes it.
 */
async function named(ctx: Ctx, folder: string, list: FolderProjects | null, name: string): Promise<string> {
  const { io } = ctx;
  const it = tilde(io.sys.home, folder);
  const slashes = (path: string) => (onWindows() ? path.replaceAll("\\", "/") : path);
  const root = `${slashes(folder).replace(/\/$/, "")}/`;
  let typed = slashes(name.trim());
  if (/^~(?=\/|$)/.test(typed)) typed = slashes(io.sys.home) + typed.slice(1);
  if (typed.startsWith(root)) typed = typed.slice(root.length);
  const path = posix.normalize(typed.normalize("NFC")).replace(/\/$/, "");

  const projects = list?.projects ?? [];
  const byPath = projects.find((p) => p.path === path) ?? projects.find((p) => p.path.toLowerCase() === path.toLowerCase());
  if (byPath !== undefined) return byPath.path;
  const same = projects.filter((p) => p.name === path);
  if (same.length > 1) {
    throw new SetupError(
      "project_unclear",
      `${same.length} projects are called ${onScreen(path)}. Name one by its path: ${same.map((p) => onScreen(p.path)).join(", ")}.`,
      "run the same command again with one of them behind `--keep-here`.",
    );
  }
  if (same[0] !== undefined) return same[0].path;
  const inside = path !== "" && path !== "." && path !== ".." && !path.startsWith("../") && !path.startsWith("/");
  if (inside && (await io.fs.stat(`${root}${path}`))?.isDirectory === true) {
    const repository = await partOf(ctx, folder, path);
    if (repository === undefined) return path;
    throw new SetupError("project_not_whole", `${onScreen(posix.basename(path))} belongs to the repository ${onScreen(repository)}, so it cannot stay on this computer alone.`, KEEP_WHOLE);
  }
  if (list === null) {
    if (ctx.dryRun) return path;
    throw new SetupError("projects_not_listed", `The projects in ${it} could not be listed.`, GOES_ON);
  }
  throw new SetupError("project_missing", `There is no project ${onScreen(name)} in ${it}.`, "run the same command again with a project of that folder behind `--keep-here`.");
}

export interface Projects {
  /**
   * The folder of the run is this one now: what was picked in another one is over. What `--keep-here` names is looked for,
   * and a name that is not there is a stop, or goes to `wrong`, after `f`: there `k` is a way to pick it.
   */
  folder(path: string, wrong?: (e: SetupError) => void): Promise<void>;
  /** `k` was pressed; undefined: no list stands on the screen, so the key means nothing yet. */
  pressed(): Promise<void> | undefined;
  /** What `k` says once the folder is final. */
  late(): void;
  /** The names stand on the screen, or `setupNamesWaitMs` are over: what comes next opens a browser over them. */
  shown(): Promise<unknown>;
}

/**
 * The projects of this run's folder. `offers`: their names are shown, and `k` is heard when `key` says so. `idle` answers when
 * no question is open: names of a folder that the person is just changing are not shown.
 */
export function projectsOf(ctx: Ctx, behind: Background, { offers, key, idle }: { offers: boolean; key: boolean; idle: () => Promise<unknown> }): Projects {
  const { io, opts } = ctx;
  let now = "";
  let shown: FolderProjects | null = null;
  let showing: Promise<void> | undefined;
  let over = false;
  return {
    async folder(path, wrong) {
      now = path;
      shown = null;
      if (ctx.state.keepHere !== undefined && ctx.state.keepHere.folder !== path) await choose(ctx, path, []);
      if (!offers && opts.keepHere === undefined) return sayKept(ctx, chosenIn(ctx, path), null);
      const it = tilde(io.sys.home, path);
      const list = behind.start(`the projects in ${it}`, `The projects in ${it} could not be listed.`, (own) => projectsIn(own, path)).result();
      if (opts.keepHere !== undefined) {
        const wait = io.out.wait(`Looking at ${it}`);
        const found = await list.catch(() => null).finally(() => wait.clear());
        const paths = [...chosenIn(ctx, path)];
        for (const name of opts.keepHere) {
          try {
            paths.push(await named(ctx, path, found, name));
          } catch (e) {
            if (wrong === undefined || !(e instanceof SetupError)) throw e;
            wrong(e);
          }
        }
        await choose(ctx, path, [...new Set(paths)]);
        sayKept(ctx, chosenIn(ctx, path), found);
      } else sayKept(ctx, chosenIn(ctx, path), null);
      if (!offers) return;
      const show = async () => {
        const found = await list;
        await idle();
        if (found === null || found.projects.length === 0 || over || now !== path) return;
        sayNames(ctx, found, chosenIn(ctx, path), key);
        shown = found;
      };
      // Without the names setup goes on as it did before there were any.
      showing = show().catch(() => undefined);
    },
    pressed: () => (shown === null || over ? undefined : ask(ctx, now, shown)),
    late() {
      if (over || shown === null) return;
      over = true;
      io.out.info(`To keep a project on this computer only: ${ours(ctx, "projects --keep-here <name>")}`);
    },
    shown: async () => showing && Promise.race([showing, io.clock.sleep(DEFAULTS.setupNamesWaitMs)]),
  };
}

/**
 * Writes the choice into the program's list, before that program starts for the first time. One that cannot be written is a
 * stop: nothing goes up that the person chose to keep. The next run tries it again, but for one that the program refused for
 * good: the person was told, and says anew what stays.
 */
export async function keepChosen(ctx: Ctx): Promise<void> {
  const { io, paths, state } = ctx;
  const { keepHere } = state;
  if (keepHere === undefined) return;
  if (keepHere.folder === state.folder?.path) {
    for (const path of keepHere.paths) {
      try {
        // Whole, so that no other project of that name is meant.
        await io.lunafold.keepHere(paths.bin, join(keepHere.folder, ...path.split("/")));
      } catch (cause) {
        if (cause instanceof SetupError) {
          await choose(ctx, keepHere.folder, keepHere.paths.filter((p) => p !== path));
          throw cause;
        }
        const it = onScreen(path);
        throw new SetupError("keep_here_failed", `${it} could not be kept on this computer only, so setup stopped.`, GOES_ON, { why: (cause as Error).message, cause });
      }
    }
  }
  delete state.keepHere;
}
