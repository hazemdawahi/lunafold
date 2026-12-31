// The room at Cloudflare, looked at before the first upload (state.md §2.6): one line when everything fits. Else what is there,
// what fits, the largest projects, and by name what waits or cannot go, and the person chooses. Nothing goes up in part without
// that word: `go`, or `--send-what-fits` where nobody can be asked.
import { type Ctx, persist } from "../context.ts";
import { DEFAULTS, type RoomCheck } from "../contract.ts";
import { SetupError } from "../errors.ts";
import type { Problem } from "../io/types.ts";
import { tilde } from "../lib/shell-path.ts";
import { need, ours } from "../steps/common.ts";
import { oneLine, plain } from "../ui/look.ts";
import { type Background, listed } from "./background.ts";
import { keepChosen, projectsOf } from "./projects.ts";

const GB = 1e9;
const MB = 1e6;
export const inWords = (bytes: number): string => (bytes >= GB ? `${(bytes / GB).toFixed(1)} GB` : `${Math.max(1, Math.round(bytes / MB))} MB`);

const onScreen = (text: string): string => oneLine(plain(text)) || "?";
const some = (n: number, one: string): string => `${n.toLocaleString("en-US")} ${one}${n === 1 ? "" : "s"}`;

const DAYS = "The first upload can take more than a day: Cloudflare's free plan has a limit for each day. It goes on by itself.";

/** Without a name or a number: nobody walked through those folders. An agent's own files go although git ignores them (state.md §10.1). */
const IGNORED = "What Git ignores, such as node_modules, stays on this computer. An agent's files in a project, such as .mcp.json, sync all the same.";

/** `--keep-here` on a computer that joins, into the program's list. `init` has read it with the folder. */
export async function keepNamed(ctx: Ctx, behind: Background, folder: string): Promise<void> {
  if (ctx.opts.keepHere === undefined) return;
  await projectsOf(ctx, behind, { offers: false, key: false, idle: async () => undefined }).folder(folder);
  await keepChosen(ctx);
}

/** Together the files take more than there is, or nobody knows. Else only single files are too large. */
const short = ({ bytes, roomBytes }: RoomCheck): boolean => roomBytes === undefined || bytes > roomBytes;

/** The projects that stand on the screen with a number: the largest ones, and as many as have to stay here for the rest to fit. */
function numbered(room: RoomCheck): RoomCheck["projects"] {
  const { bytes, projects, roomBytes = bytes } = room;
  if (!short(room)) return [];
  // Files directly in the folder are no project that can stay here alone.
  const all = projects.filter((p) => p.path !== "");
  let left = bytes;
  let n = 0;
  while (n < all.length && (n < DEFAULTS.setupNamesShown || left > roomBytes)) left -= all[n++]?.bytes ?? 0;
  return all.slice(0, n);
}

const more = (n: number): string => `${n.toLocaleString("en-US")} more`;
/** Whose commits are in the `.git` of a path; undefined: it is in none. */
const commitsOf = (path: string, it: string): string | undefined => {
  const at = /^(?:(.*?)\/)?\.git(?:\/|$)/.exec(path);
  return at === null ? undefined : at[1] === undefined ? it : onScreen(at[1]);
};
const WHY: Record<RoomCheck["left"][number]["why"], string> = {
  name: "its name cannot sync. Give it another name",
  unreadable: "Lunafold may not read it",
  database: "the folder of a database server",
  elsewhere: "it leads to another place, or its contents are in a cloud",
};
/** What is there, what fits, and by name what waits or cannot go. */
function sayShort({ io }: Ctx, it: string, room: RoomCheck, shown: RoomCheck["projects"]): void {
  const { bytes, left, leftMore, projects, roomBytes, tooLarge, tooLargeMore, waiting, waitingMore } = room;
  if (short(room)) {
    if (roomBytes === undefined) io.out.warn(`${inWords(bytes)} in ${it} would sync. Your hub did not say how much fits.`);
    else if (inWords(bytes) === inWords(roomBytes)) io.out.warn(`${inWords(bytes)} in ${it} would sync, ${inWords(bytes - roomBytes)} more than fits at Cloudflare.`);
    else io.out.warn(`${inWords(bytes)} in ${it} would sync, and ${roomBytes > 0 ? inWords(roomBytes) : "nothing more"} fits at Cloudflare.`);
    const digits = String(shown.length).length;
    const lines = shown.map((p, i) => `${String(i + 1).padStart(digits)} ${onScreen(p.path)}, ${inWords(p.bytes)}${p.inside === undefined ? "" : `, and ${some(p.inside, "project")} in it`}`);
    const loose = projects.filter((p) => p.path === "");
    lines.push(...loose.map((p) => `Files in ${it} itself, ${inWords(p.bytes)}`));
    const others = projects.length + room.more - lines.length;
    if (others > 0) lines.push(`And ${more(others)}, ${inWords(bytes - [...shown, ...loose].reduce((n, p) => n + p.bytes, 0))} together.`);
    if (lines.length > 0) io.out.info(lines.join("\n"));
    const names = waiting.map(({ path, bytes }) => {
      const whose = commitsOf(path, it);
      return `${path === "" ? `files in ${it} itself` : whose === undefined ? onScreen(path) : `the commits of ${whose}`} (${inWords(bytes)})`;
    });
    if (waitingMore > 0) names.push(more(waitingMore));
    if (names.length > 0) io.out.info(`What has no room waits on this computer: ${listed(names)}.`);
  }
  const large = tooLarge.length + tooLargeMore;
  if (large > 0) {
    const names = tooLarge.map((f) => {
      const whose = commitsOf(f.path, it);
      return `${onScreen(f.path)}, ${inWords(f.bytes)}${whose === undefined ? "" : `. The commits of ${whose} stay here with it.`}`;
    });
    if (tooLargeMore > 0) names.push(`And ${more(tooLargeMore)}.`);
    const [are, stay] = large === 1 ? ["is", "It stays on this computer and does"] : ["are", "They stay on this computer and do"];
    io.out.warn(`${some(large, "file")} in ${it} ${are} too large for your hub: ${Math.floor(DEFAULTS.maxFileBytes / GB)} GB is the most for one. ${stay} not go to your other machines.`);
    io.out.info(names.join("\n"));
  }
  const other = left.length + leftMore;
  if (other > 0) {
    const names = left.map((l) => `${onScreen(l.path)}: ${WHY[l.why] ?? "it cannot sync"}`);
    if (leftMore > 0) names.push(`And ${more(leftMore)}.`);
    io.out.warn(`${some(other, "thing")} in ${it} cannot sync. ${other === 1 ? "It stays" : "They stay"} on this computer.`);
    io.out.info(names.join("\n"));
  }
}

/** What a person can do besides keeping a project here: the prices are those of docs/guide/costs.md. */
function sayWays({ io, state }: Ctx, it: string, room: RoomCheck): void {
  io.out.info(`To leave a file or a folder out, write its name into ${it}/.lunafoldignore.`);
  if (!short(room)) return;
  if (room.storage !== "do") return io.out.info("Or raise the storage limit on your hub's page, which `lunafold open` opens. It says what more costs.");
  io.out.info(
    "Or add Cloudflare's R2 with a card or PayPal: nothing up to 10 GB, then $0.0185 per GB a month. Stop here and run `npx lunafold init --storage r2`",
  );
  if (room.bytes > DEFAULTS.storageBudgetBytes) io.out.info(`With R2 ${inWords(DEFAULTS.storageBudgetBytes)} fit, and more once you raise the limit on your hub's page.`);
}

/** Writes the projects into the program's list. One that cannot stay here alone is told, and the others stay. */
async function keep(ctx: Ctx, folder: string, picked: RoomCheck["projects"]): Promise<void> {
  // Whoever keeps a plain folder here keeps the projects in it too: one that is in another one of them stays with that one.
  const paths = picked.map((p) => p.path).filter((path) => !picked.some((p) => path.startsWith(`${p.path}/`)));
  const called = (path: string): string => {
    const inside = picked.find((p) => p.path === path)?.inside;
    return `${onScreen(path)}${inside === undefined ? "" : ` with the ${some(inside, "project")} in it`}`;
  };
  ctx.state.keepHere = { folder, paths };
  await persist(ctx);
  for (let left = paths; left.length > 0; left = ctx.state.keepHere?.paths ?? []) {
    try {
      await keepChosen(ctx);
      return ctx.io.out.success(`${listed(left.map(called))} ${left.length === 1 ? "stays" : "stay"} on this computer only.`);
    } catch (e) {
      // It has taken that one out of the choice. Any other trouble ends setup: nothing goes up that the person keeps here.
      if (!(e instanceof SetupError) || e.code !== "project_not_whole") throw e;
      const problem: Problem = { what: e.message };
      if (e.hint !== undefined) problem.fix = e.hint;
      ctx.io.out.fail(problem);
    }
  }
}

/** Once, right before the program that sends files starts. It comes back when everything fits, or with the person's word. */
export async function roomFor(ctx: Ctx): Promise<void> {
  const { dryRun, io, opts, paths, state } = ctx;
  if (dryRun) return;
  const folder = need(state.folder, "folder").path;
  const it = tilde(io.sys.home, folder);
  for (;;) {
    const wait = io.out.wait(`Looking at what ${it} needs`);
    const room = await io.look.room(paths.bin, folder).finally(() => wait.clear());
    if (room?.fits) {
      const n = room.projects.filter((p) => p.path !== "").length + room.more;
      if (room.files > 0) io.out.success(`Your files fit: ${n > 0 ? `${some(n, "project")}, ` : ""}${inWords(room.bytes)} of ${inWords(room.roomBytes ?? 0)}.`);
      if (room.git) io.out.info(IGNORED);
      // It is a forecast: other files come until all is up, here and on other computers.
      if (room.bytes * 100 >= DEFAULTS.storageWarnPercent * (room.roomBytes ?? 0) && room.files > 0) io.out.info(`That is most of the room. What has none later waits here: ${ours(ctx, "status")}`);
      if (room.days) io.out.info(DAYS);
      return;
    }

    const shown = room === null ? [] : numbered(room);
    if (room === null) io.out.warn(`Setup could not find out whether the files in ${it} fit at Cloudflare.`);
    else {
      sayShort(ctx, it, room, shown);
      if (room.git) io.out.info(IGNORED);
      if (room.days) io.out.info(DAYS);
    }
    const goes = () => io.out.info(`What waits, at any time: ${ours(ctx, "status")}`);
    if (opts.sendWhatFits) return goes();
    if (room !== null) sayWays(ctx, it, room);
    if (!io.prompt.interactive) {
      // `--recover` takes no `--keep-here`.
      const stays = opts.recover ? "" : "with `--keep-here <name>` for each project that stays on this computer only, or ";
      const again = `run the same command again ${stays}with \`--send-what-fits\`.`;
      const sure = room !== null && room.waiting.length + room.tooLarge.length + room.left.length > 0;
      const what = sure ? `Not everything in ${it} can go up, so setup stopped` : `Setup could not find out whether everything in ${it} fits, so it stopped`;
      throw new SetupError("room_short", `${what} before the first upload.`, again);
    }
    const such = shown.length > 1 ? "numbers such as 1 2" : "1";
    const answer = await io.prompt.text(`${shown.length > 0 ? `Keep some on this computer only: ${such}. ` : ""}Send what fits: go. Look again: Enter`, {
      default: "",
      validate: (typed) => (typed === "" || /^go$/i.test(typed) || picks(typed, shown.length) !== null ? null : `enter ${shown.length > 0 ? `numbers from 1 to ${shown.length}, ` : ""}go, or nothing`),
    });
    if (/^go$/i.test(answer)) return goes();
    const picked = picks(answer, shown.length) ?? [];
    if (picked.length > 0) await keep(ctx, folder, picked.flatMap((n) => shown[n - 1] ?? []));
  }
}

/** The numbers of an answer; null: there is something else in it. */
function picks(typed: string, most: number): number[] | null {
  const numbers = [...new Set(typed.split(/[\s,]+/).filter((n) => n !== "").map(Number))];
  return numbers.every((n) => Number.isInteger(n) && n >= 1 && n <= most) ? numbers : null;
}
