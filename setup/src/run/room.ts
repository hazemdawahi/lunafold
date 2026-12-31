// The room at Cloudflare, looked at before the first upload (state.md §2.6): one line when everything fits. Else what is there,
// what fits, the largest projects and files by name, and the person chooses. Nothing goes up in part without that word:
// `go`, or `--send-what-fits` where nobody can be asked.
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

/** What is there, what fits, and what does not, by name. */
function sayShort({ io }: Ctx, it: string, room: RoomCheck, shown: RoomCheck["projects"]): void {
  const { bytes, more, projects, roomBytes, tooLarge, tooLargeMore } = room;
  if (roomBytes === undefined) io.out.warn(`${inWords(bytes)} in ${it} would sync. Your hub did not say how much fits.`);
  else if (short(room)) io.out.warn(`${inWords(bytes)} in ${it} would sync, and ${roomBytes > 0 ? inWords(roomBytes) : "nothing more"} fits at Cloudflare.`);
  if (short(room)) {
    const digits = String(shown.length).length;
    const lines = shown.map((p, i) => `${String(i + 1).padStart(digits)} ${onScreen(p.path)}, ${inWords(p.bytes)}`);
    const others = projects.length + more - shown.length;
    if (others > 0) lines.push(`And ${others.toLocaleString("en-US")} more, ${inWords(bytes - shown.reduce((n, p) => n + p.bytes, 0))} together.`);
    if (lines.length > 0) io.out.info(lines.join("\n"));
  }
  const count = tooLarge.length + tooLargeMore;
  if (count === 0) return;
  const names = tooLarge.map((f) => `${onScreen(f.path)}, ${inWords(f.bytes)}`);
  if (tooLargeMore > 0) names.push(`And ${tooLargeMore.toLocaleString("en-US")} more.`);
  // data.md §2.1: a server that needs one gets it without the hub.
  const [are, stay, them] = count === 1 ? ["is", "It stays", "it"] : ["are", "They stay", "them"];
  io.out.warn(`${some(count, "file")} in ${it} ${are} too large for your hub: ${inWords(DEFAULTS.maxFileBytes)} is the most for one. ${stay} on this computer. A server that you add here gets ${them} straight from it.`);
  io.out.info(names.join("\n"));
}

/** What a person can do besides keeping a project here: the prices are those of docs/guide/costs.md. */
function sayWays({ io, state }: Ctx, it: string, room: RoomCheck): void {
  io.out.info(`To leave a folder out, write its name into ${it}/.lunafoldignore.`);
  if (!short(room)) return;
  if (room.storage !== "do") return io.out.info("Or raise the storage limit on your dashboard. It says what more costs.");
  io.out.info(
    `Or add Cloudflare's R2 with a card or PayPal: nothing up to 10 GB, then $0.0185 per GB a month. ${
      state.joined === undefined ? "Stop here and run" : "On the computer that made the hub, run"
    } \`npx lunafold init --storage r2\``,
  );
}

/** After the word to go on: what stays behind for now, by name. */
function sayWaits(ctx: Ctx, { projects }: RoomCheck): void {
  const waits = projects.filter((p) => p.waits);
  const names = waits.slice(0, DEFAULTS.setupNamesShown).map((p) => (p.path === "" ? "files in the folder itself" : onScreen(p.path)));
  if (waits.length > names.length) names.push(`${waits.length - names.length} more`);
  // The small files of such a project can still go (state.md §2.5: its big ones do not hold it).
  if (names.length > 0) ctx.io.out.warn(`Not all of ${listed(names)} goes up now. What has no room waits on this computer.`);
  ctx.io.out.info(`What waits, at any time: ${ours(ctx, "status")}`);
}

/** Writes the projects into the program's list. One that cannot stay here alone is told, and the others stay. */
async function keep(ctx: Ctx, folder: string, paths: string[]): Promise<void> {
  ctx.state.keepHere = { folder, paths };
  await persist(ctx);
  for (let left = paths; left.length > 0; left = ctx.state.keepHere?.paths ?? []) {
    try {
      await keepChosen(ctx);
      return ctx.io.out.success(`${listed(left.map(onScreen))} ${left.length === 1 ? "stays" : "stay"} on this computer only.`);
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
      if (room.days) io.out.info(DAYS);
      return;
    }

    const shown = room === null ? [] : numbered(room);
    if (room === null) io.out.warn(`Setup could not find out whether the files in ${it} fit at Cloudflare.`);
    else {
      sayShort(ctx, it, room, shown);
      if (room.days) io.out.info(DAYS);
    }
    const goes = () => (room === null ? ctx.io.out.info(`What waits, at any time: ${ours(ctx, "status")}`) : sayWaits(ctx, room));
    if (opts.sendWhatFits) return goes();
    if (!io.prompt.interactive) {
      // `--recover` takes no `--keep-here`.
      const stays = opts.recover ? "" : "with `--keep-here <name>` for each project that stays on this computer only, or ";
      const again = `run the same command again ${stays}with \`--send-what-fits\`.`;
      throw new SetupError("room_short", `Not everything in ${it} can go up, so setup stopped before the first upload.`, again);
    }
    if (room !== null) sayWays(ctx, it, room);
    const such = shown.length > 1 ? "numbers such as 1 2" : "1";
    const answer = await io.prompt.text(`${shown.length > 0 ? `Keep some on this computer only: ${such}. ` : ""}Send what fits: go. Look again: Enter`, {
      default: "",
      validate: (typed) => (typed === "" || /^go$/i.test(typed) || picks(typed, shown.length) !== null ? null : `enter ${shown.length > 0 ? `numbers from 1 to ${shown.length}, ` : ""}go, or nothing`),
    });
    if (/^go$/i.test(answer)) return goes();
    const picked = picks(answer, shown.length) ?? [];
    if (picked.length > 0) await keep(ctx, folder, picked.flatMap((n) => shown[n - 1]?.path ?? []));
  }
}

/** The numbers of an answer; null: there is something else in it. */
function picks(typed: string, most: number): number[] | null {
  const numbers = [...new Set(typed.split(/[\s,]+/).filter((n) => n !== "").map(Number))];
  return numbers.every((n) => Number.isInteger(n) && n >= 1 && n <= most) ? numbers : null;
}
