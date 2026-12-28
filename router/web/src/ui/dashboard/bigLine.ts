import type { DataLine, DataView } from "../../contract.ts";
import { baseName } from "../../files/paths.ts";
import { bigNow, type BigViews } from "../../state/bigFiles.ts";
import { comingTo, isFolder, timeFor } from "../../state/bigFileWords.ts";
import type { Machine } from "../../state/machines.ts";
import { countWords } from "../../state/syncAlert.ts";
import { REST_LEVEL, type BigNews } from "../../state/upToDate.ts";

// What the one sentence of the first screen says of big files (D-1063): the question for each linked folder, and the words.
// With it comes all that makes the sentence, as one download that line.ts begins with the page.

export { keepBigFiles, views } from "../../state/bigFiles.ts";
export { upToDate } from "../../state/upToDate.ts";

/** Null when the hub's answer for a folder did not come, undefined while one is on its way. */
export function bigLine(seen: BigViews, spaces: ReadonlyArray<{ spaceId: string }>, machines: readonly Machine[]): BigNews | null | undefined {
  const said = spaces.map(({ spaceId }) => bigNow(seen, spaceId));
  if (said.includes(undefined)) return undefined;
  if (said.includes("failed")) return null;
  // A hub without big files has none.
  const all = said.filter((v) => v !== null) as DataView[];
  return bigNews(all.flatMap((v) => v.lines), all.some((v) => v.more), machines);
}

const last = (line: DataLine): string => baseName(line.path) + (isFolder(line) ? "/" : "");

/**
 * What there is to say once everything else is level: what is on its way to a machine, else what one machine has at most,
 * else what a machine that is on lacks. That everything else is level is said only while it holds for the other big files
 * too. Null when nobody knows: `more`, the hub did not name them all.
 */
export function bigNews(all: readonly DataLine[], more: boolean, machines: readonly Machine[], locale?: string): BigNews | null {
  const on = (l: DataLine) => machines.filter((m) => l.on.includes(m.id));
  // A machine that is away gets it when it is back, as with every other file.
  const without = (l: DataLine) => machines.filter((m) => l.coming.some((c) => c.to === m.id && (c.state === "moving" || m.device?.presence === "online")));
  const lone = all.filter((l) => on(l).length < 2);
  const short = all.filter((l) => on(l).length > 1 && without(l).length > 0);
  const rest = more ? "" : `${REST_LEVEL} `;

  const to = all.flatMap((l) => l.coming.map((c) => (c.state === "moving" ? machines.find((m) => m.id === c.to) : undefined))).find((m) => m);
  if (to) {
    // What waits for its turn goes over the same line.
    const its = comingTo(all, to.id).filter(({ c }) => c.state === "moving" || c.why === undefined);
    const going = new Set(its.map((x) => x.line));
    const first = its.reduce((a, b) => (b.line.size > a.line.size ? b : a)).line;
    const what = its.length > 1 ? `${last(first)} and ${its.length - 1} more are` : `${last(first)} is`;
    return { text: `${[...lone, ...short].every((l) => going.has(l)) ? rest : ""}${what} coming to ${to.name}${timeFor(its)}.`, moves: true };
  }

  const what = (ls: readonly DataLine[]) =>
    ls.length === 1 ? `${last(ls[0]!)} is` : `${countWords(ls.length, locale)}${more ? "+" : ""} big files${ls.some(isFolder) ? " and folders" : ""} are`;
  /** The machine that is the only one of each of them. */
  const same = (ls: readonly DataLine[], of: (l: DataLine) => readonly Machine[]) => (ls.every((l) => of(l).length === 1 && of(l)[0] === of(ls[0]!)[0]) ? of(ls[0]!)[0] : undefined);
  if (lone.length > 0) {
    let text = `${what(lone)} only on ${same(lone, on)?.name ?? "one machine each"}`;
    // The only machine that had it was removed. A folder can be in parts, on several.
    if (!lone.every((l) => on(l).length === 1)) text = lone.length > 1 ? `${what(lone)} on one machine at most` : `No machine has ${isFolder(lone[0]!) ? "all of " : ""}${last(lone[0]!)}`;
    return { text: `${short.length > 0 ? "" : rest}${text}.`, moves: false };
  }
  if (short.length > 0) return { text: `${rest}${what(short)} not on ${same(short, without)?.name ?? "every machine"}.`, moves: false };
  return more ? null : { text: "", moves: false };
}
