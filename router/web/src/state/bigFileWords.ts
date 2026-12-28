import { D, DATA_FOLDERS, type DataComing, type DataLine, type DataOnly, type DataView, type DeviceId } from "../contract.ts";
import { baseName } from "../files/paths.ts";
import { formatStored } from "../lib/format.ts";
import { escapeRemote } from "../render/remoteText.tsx";
import type { Machine } from "./machines.ts";
import { projectAt, type ProjectView } from "./projects.ts";

// Every sentence of the page about big files (contracts/data-moves.md §7), and when it is said. No percentage, no speed
// and no warning: where a file is, that it comes, and about how long that takes. The first screen without sessions of our
// own has one of its own (ui/dashboard/bigLine.ts).

/** A sentence. The names in it come from a repository or a machine and are drawn as such (ui/shared/BigWords.tsx). */
export type Said = ReadonlyArray<string | { name: string }>;

const named = (name: string) => ({ name });
const sum = (list: readonly number[]): number => list.reduce((n, x) => n + x, 0);
export const plain = (s: Said): string => s.map((p) => (typeof p === "string" ? p : escapeRemote(p.name))).join("");

/** An input folder is one line under the folder's path; every other line is a file. */
export const isFolder = (line: Pick<DataLine, "path">): boolean => (DATA_FOLDERS.inputs as readonly string[]).includes(baseName(line.path).toLowerCase());

/** "data/" or "runs/last.pt", as seen from the folder `root`. */
const nameIn = (root: string, line: DataLine): string => (root !== "" && line.path.startsWith(`${root}/`) ? line.path.slice(root.length + 1) : line.path) + (isFolder(line) ? "/" : "");

/** "about 25 min", "about 2 h". */
export function about(seconds: number): string {
  const min = seconds / 60;
  if (min < 9.5) return `about ${Math.max(1, Math.round(min))} min`;
  if (min < 57.5) return `about ${Math.round(min / 5) * 5} min`;
  const h = Math.max(1, Math.round(min / 60));
  return h < 36 ? `about ${h} h` : `about ${Math.round(h / 24)} days`;
}
const inTime = (seconds: number | null | undefined): string => (seconds == null ? "" : `, ${about(seconds)}`);

/** The names of machines in a sentence: two at most, then how many others. A machine that was removed has none. */
function machinesSaid(ids: readonly DeviceId[], machines: readonly Machine[]): Said | null {
  const all = machines.filter((m) => ids.includes(m.id)).map((m) => named(m.name));
  if (all.length === 0) return null;
  if (all.length === 1) return all;
  return all.length === 2 ? [all[0]!, " and ", all[1]!] : [all[0]!, ` and ${all.length - 1} others`];
}

/** What has to happen to a machine that is away. */
const backWords = (m: Machine): string => (m.kind === "computer" ? " wakes" : " is on again");

const machineSaid = (id: DeviceId | undefined, machines: readonly Machine[]): Machine | null => machines.find((m) => m.id === id) ?? null;

// -- in Files ---------------------------------------------------------------------------------------------------------

/** "on build-box", where a computer has not got it; null where every computer has. "was on build-box" when that was removed. */
export function whereWords(line: DataLine, machines: readonly Machine[]): Said | null {
  if (line.wasOn) return ["was on ", named(line.wasOn)];
  if (!machines.some((m) => m.kind === "computer" && !line.on.includes(m.id))) return null;
  const on = machinesSaid(line.on, machines);
  return on && ["on ", ...on];
}

/** The first line of its page: "On build-box and MacBook". */
export function placeWords(line: DataLine, machines: readonly Machine[]): Said | null {
  if (line.wasOn) return ["It was only on ", named(line.wasOn), ", which was removed."];
  const on = machinesSaid(line.on, machines);
  return on && ["On ", ...on];
}

/** For a file inside a folder that is one line: "In data/ (40 GB)". */
export const insideWords = (line: DataLine): Said => ["It is in ", named(`${baseName(line.path)}/`), ` (${formatStored(line.size)}).`];

/** What is coming to a machine, or what it waits for. Null for a machine that is gone. */
export function comingWords(c: DataComing, machines: readonly Machine[]): Said | null {
  const to = machineSaid(c.to, machines);
  if (!to) return null;
  const name = named(to.name);
  if (c.state === "moving") return ["Coming to ", name, inTime(c.secondsLeft)];
  const from = machineSaid(c.device, machines);
  switch (c.why) {
    case "asleep":
      return from ? ["Comes to ", name, " when ", ...(from === to ? ["it"] : [named(from.name)]), backWords(from)] : ["Comes to ", name, " later"];
    case "no_path":
      return ["It does not go to ", name];
    case "no_room":
      return ["Not enough room on ", name];
    case "in_use":
      return ["Comes to ", name, " when nothing uses it there"];
    case "costly": {
      const laptop = [from, to].find((m) => m?.kind === "computer");
      return ["Comes to ", name, " when ", laptop ? named(laptop.name) : "your computer", " is on another network"];
    }
    case "paused":
      return ["Comes to ", name, " when you resume syncing", ...(from ? [" on ", named(from.name)] : [])];
    case "paced":
      return ["Comes to ", name, " when the work is done"];
    case "month_limit":
      return ["Comes to ", name, " next month"];
    default:
      // It waits for its turn, or for something that this page does not know yet.
      return c.why === undefined ? ["Coming to ", name] : ["Comes to ", name, " later"];
  }
}

/**
 * The computer on which one command of its owner opens the way that a file lacks; null where none does. The way is
 * between a computer and a server (data-moves.md §10), and an older hub does not say which servers have one.
 */
export function wayFrom(line: DataLine, ways: readonly DeviceId[] | undefined, machines: readonly Machine[]): Machine | null {
  if (!ways) return null;
  for (const c of line.coming) {
    const to = c.state === "waits" && c.why === "no_path" ? machineSaid(c.to, machines) : null;
    const others = machines.filter((m) => line.on.includes(m.id));
    const lacks = (m: Machine | undefined): boolean => m?.kind === "server" && !ways.includes(m.id);
    if (to?.kind === "server" && lacks(to)) {
      const has = others.find((m) => m.kind === "computer");
      if (has) return has;
    }
    if (to?.kind === "computer" && lacks(others.find((m) => m.kind === "server"))) return to;
  }
  return null;
}
export const wayWords = (m: Machine): Said => ["To open the way, on ", named(m.name)];

/** What only a machine has that is about to be removed: "best.pt (100 MB) is only on it." Null when there is nothing. */
export function onlyThere(only: DataOnly): Said | null {
  const [first] = only.files;
  if (!first) return null;
  const more = only.files.length - 1;
  const size = formatStored(sum(only.files.map((f) => f.size)));
  const others = only.more ? " and many more" : more > 0 ? ` and ${more} more` : "";
  return [named(baseName(first.path)), `${others}${only.more ? "" : ` (${size})`} ${others ? "are" : "is"} only on it.`];
}

/** What waits only until the owner asks for it (data-moves.md §5.4 to §5.7). */
const ENDS_WITH_A_TAP = new Set<string | undefined>(["costly", "paced", "month_limit", "no_room"]);

/** The computer that the one button brings it to: the first that has not got it, and does not get it by itself. */
export function bringsTo(line: DataLine, machines: readonly Machine[], asked: (deviceId: DeviceId) => boolean): Machine | null {
  const can = (m: Machine): boolean => {
    if (m.kind !== "computer" || line.on.includes(m.id) || asked(m.id) || !m.device?.capabilities?.includes("data")) return false;
    const c = line.coming.find((x) => x.to === m.id);
    return !c || (c.state === "waits" && ENDS_WITH_A_TAP.has(c.why));
  };
  return line.wasOn ? null : (machines.find(can) ?? null); // nobody has it any more
}

export const bringWords = (m: Machine): Said => ["Bring to ", named(m.name)];

/** The hub says that this machine does not have the linked folder. */
export const notThereWords = (m: Machine): string => `${m.name} does not have this folder.`;

/** A file sent from this page has the name of a big one, which only a machine that has it can change (data-moves.md §4.5). */
export const BIG_STAYS = "It is a big file on your machines, and this page cannot replace it.";

// -- for a session ----------------------------------------------------------------------------------------------------

/** Where a session works: its folder and the project around it. */
export interface WorkPlace {
  spaceId: string;
  /** The root of its project; without one its own folder. */
  root: string;
  /** Whether a path belongs to it, and not to a project further inside. */
  has(path: string): boolean;
}

export function workPlace(spaceId: string, cwd: string, project: ProjectView | null, projects: readonly ProjectView[]): WorkPlace {
  const root = project && (project.root !== "" || project.kind !== "workspace") ? project.root : cwd;
  const own = project?.root ?? "";
  return { spaceId, root, has: (path) => (root === "" || path === root || path.startsWith(`${root}/`)) && (projectAt(spaceId, path, projects)?.root ?? "") === own };
}

const linesAt = (view: DataView, at: WorkPlace): DataLine[] => view.lines.filter((l) => !l.conflictOf && at.has(l.path));

/** The largest by its name, and how many more there are: "data/", "data/ and 2 more". */
function namesOf(lines: readonly DataLine[], root: string): Said {
  const first = lines.reduce((a, b) => (b.size > a.size ? b : a));
  return [named(nameIn(root, first)), ...(lines.length > 1 ? [` and ${lines.length - 1} more`] : [])];
}

type OnItsWay = { line: DataLine; c: DataComing };
export const comingTo = (lines: readonly DataLine[], id: DeviceId): OnItsWay[] => lines.flatMap((line) => line.coming.filter((c) => c.to === id).map((c) => ({ line, c })));

/** How long `left` takes over the line on which something comes to a machine now; null while nobody knows. */
function secondsFor(left: number, coming: readonly OnItsWay[]): number | null {
  const now = coming.flatMap(({ c }) => (c.state === "moving" && c.secondsLeft ? [{ left: c.left, seconds: c.secondsLeft }] : []));
  const speed = sum(now.map((x) => x.left / x.seconds));
  return speed > 0 ? left / speed : null;
}
/** ", about 25 min" for all of it, or nothing. */
export const timeFor = (coming: readonly OnItsWay[]): string => inTime(secondsFor(sum(coming.map(({ c }) => c.left)), coming));

/** What comes in a moment needs no words. */
const short = (left: number, seconds: number | null): boolean => left < D.dataMinBytes && (seconds ?? 0) < 60;

/**
 * The one line under the head of a session, while the server it runs on waits for something of its project; null when
 * everything is there. What does not come has a line only where the server has not got it at all.
 */
export function sessionLine(view: DataView, at: WorkPlace, server: Machine, machines: readonly Machine[]): Said | null {
  const waits = comingTo(linesAt(view, at), server.id);
  const comes = waits.filter(({ c }) => c.state === "moving" || c.why === undefined);
  const left = sum(comes.map(({ c }) => c.left));
  const seconds = secondsFor(left, comes);
  if (comes.length > 0 && !short(left, seconds)) return ["Bringing ", ...namesOf(comes.map((x) => x.line), at.root), " to ", named(server.name), inTime(seconds)];
  const why = (...of: string[]) => waits.filter(({ c }) => c.state === "waits" && c.why !== undefined && of.includes(c.why));
  const asleep = why("asleep").filter(({ c }) => c.device !== server.id);
  const holder = machineSaid(asleep[0]?.c.device, machines);
  if (holder) {
    const its = asleep.filter(({ c }) => c.device === holder.id).map((x) => x.line);
    return [...namesOf(its, at.root), its.length > 1 ? " come when " : " comes when ", named(holder.name), backWords(holder)];
  }
  return onlyOn(why("no_path", "no_room", "costly", "month_limit").map((x) => x.line), at, machines);
}

/** "data/ is only on MacBook": those of the lines that are at the same place as the largest. */
function onlyOn(lines: readonly DataLine[], at: WorkPlace, machines: readonly Machine[]): Said | null {
  const largest = lines.toSorted((a, b) => b.size - a.size).find((l) => machinesSaid(l.on, machines) !== null);
  if (!largest) return null;
  const same = lines.filter((l) => l.on.join() === largest.on.join());
  return [...namesOf(same, at.root), same.length > 1 ? " are only on " : " is only on ", ...machinesSaid(largest.on, machines)!];
}

/** What a server's disk takes: what is free, less the room that stays free (data.md §5.5) and what is on its way there. */
function roomOn(m: Machine, taken: number): number | null {
  const free = m.device?.diskFreeBytes;
  if (free === undefined) return null;
  const total = m.device?.hardware?.diskBytes;
  const reserve = total === undefined ? D.diskReserveMaxBytes : Math.min(D.diskReserveMaxBytes, (total * D.diskReservePercent) / 100);
  return free - reserve - taken;
}

/** One hint beside a server in the list of machines, where picking it brings big files along; null where nothing changes. */
export function pickHint(view: DataView, at: WorkPlace, m: Machine, machines: readonly Machine[]): Said | null {
  if (m.kind !== "server" || !m.device?.capabilities?.includes("data")) return null;
  const missing = linesAt(view, at).filter((l) => !l.on.includes(m.id));
  const size = sum(missing.map((l) => l.size));
  if (size < D.dataMinBytes) return null;
  const all = comingTo(view.lines, m.id);
  const own = comingTo(missing, m.id);
  const left = sum(missing.map((l) => own.find((x) => x.line === l)?.c.left ?? l.size));
  if (short(left, null)) return null;
  const why = (what: string) => own.filter(({ c }) => c.state === "waits" && c.why === what).map((x) => x.line);
  if (why("no_path").length === missing.length) return onlyOn(missing, at, machines);
  const what: Said = [...namesOf(missing, at.root), ` (${formatStored(size)})`];
  const others = sum(all.filter((x) => !own.includes(x) && !missing.includes(x.line)).map(({ c }) => c.left));
  const room = roomOn(m, others);
  if (why("no_room").length > 0 || (room !== null && left > room)) return ["Not enough room for ", ...what];
  return [...what, missing.length > 1 ? " come with it" : " comes with it", inTime(secondsFor(left + others, all))];
}
