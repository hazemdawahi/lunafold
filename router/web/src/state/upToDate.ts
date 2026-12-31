import type { DeviceSync, GuardConfirmation, WarningCode } from "../contract.ts";
import { href } from "../ui/addresses.ts";
import type { Machine } from "./machines.ts";
import { countWords, momentWords } from "./syncAlert.ts";
import { files, heldBack, loneFiles, reasonOf } from "./syncWords.ts";
import { notUsed, str, type PlacedWarning } from "./warnings.ts";
import { sinceWords } from "./words.ts";

// The one sentence under "My workspace" about the files of all machines (files-api.md §12, D-1063). This is the only place
// that makes it. A person closes his laptop on "Everything is up to date.", so it may be missing and is never false.

export interface WorkspaceSeen {
  machines: readonly Machine[];
  warnings: readonly PlacedWarning[];
  spaces: ReadonlyArray<{ spaceId: string; name: string }>;
  /** What the hub holds until he has answered. */
  guards: readonly GuardConfirmation[];
  /** The machines with a job that has no end, by their ids. */
  atWork: ReadonlySet<string>;
  /** What there is to say of big files (ui/dashboard/bigLine.ts); null when nobody knows, undefined while the answer is on its way. */
  big: BigNews | null | undefined;
  /** The page has the hub's own answer and its live connection now: not the copy of last time, not offline. */
  live: boolean;
  now: number;
}

/** A sentence about big files, empty when there is nothing to say. `moves`: some are on their way. */
export interface BigNews {
  text: string;
  moves: boolean;
}

export interface WorkspaceLine {
  /** One whole sentence, with names from outside: draw it as remote text. */
  text: string;
  /** `fine`: all is level. `moves`: it goes on by itself. `person`: somebody has to do something. */
  tone: "fine" | "moves" | "person";
  /** Where a tap leads: the page of the machine that needs a person. Null: the line is only read. */
  href: string | null;
}

/** Of all that the sentence does not name. */
export const REST_LEVEL = "Everything else is up to date.";

/** A machine with what is known of its files. */
interface Seen {
  m: Machine;
  sync: DeviceSync | undefined;
  /** Its own warnings. */
  own: readonly PlacedWarning[];
  /** It is connected now. A server's power says less: it can run and have no connection. */
  on: boolean;
  /** So many files are only there, since they cannot sync or the hub refused them. */
  lone: number;
  /** So many wait for room on its own disk. */
  noRoom: number;
  /** What it has that the hub lacks, without the ones of `lone`: they are not on their way. */
  up: number;
}

/** A file or a whole folder that Lunafold may not read: as it was before, it may be everywhere. */
const unread = (w: PlacedWarning) => w.seen.d.rule === "unreadable";

function look(m: Machine, { warnings, now }: WorkspaceSeen): Seen {
  const sync = m.device?.fileSync;
  const own = warnings.filter((w) => w.seen.at?.id === m.id);
  const lone = loneFiles(m, own.filter((w) => !unread(w)), now);
  // Of a machine that is away the hub may say `unknown`, and what it refused before still has not arrived.
  const refused = Math.max(sync?.problemCount ?? 0, sync?.problems?.length ?? 0);
  const on = m.device?.presence === "online";
  return {
    m,
    sync,
    own,
    on,
    lone: Math.max(lone.files.length + lone.more, refused),
    noRoom: heldBack(m, own).noRoom,
    // A server that was stopped has counted once more what is left on it.
    up: Math.max(0, (sync?.up ?? 0) - refused, on ? 0 : (m.power?.left?.files ?? 0)),
  };
}

const total = (list: readonly Seen[], of: (s: Seen) => number) => list.reduce((n, s) => n + of(s), 0);
const wait = (n: number, locale?: string) => `${files(n, locale)} ${n === 1 ? "waits" : "wait"}`;
const are = (n: number, where: string, locale?: string) => `${files(n, locale)} ${n === 1 ? "is" : "are"} ${where}.`;
const has = (s: Seen, ...codes: WarningCode[]) => s.own.some((w) => codes.includes(w.warning.code));
/** Changes of the others that it could not write, for another reason than a full disk: that one has its own rule, further up. */
const unwritten = (s: Seen) => s.own.filter((w) => w.warning.code === "unsafe_path");

/** What the hub holds: the card with the answers stands right under the sentence. */
function heldLine({ guards, machines }: WorkspaceSeen, locale?: string): string | null {
  const [g, ...more] = guards.filter((x) => x.state === "pending");
  if (!g) return null;
  if (more.length > 0) return `${countWords(more.length + 1, locale)} big changes wait for your answer.`;
  const what = g.reason === "server_threshold" || g.reason === "client_batch_threshold" ? "delete" : "change";
  // By its name of today: it may have another one since.
  const name = machines.find((m) => m.id === g.principal.id)?.name ?? g.principal.name;
  return `A big ${what} ${g.principal.kind === "device" ? "on" : "by"} ${name} waits for your answer.`;
}

/**
 * The worst of what the machines say, as one sentence; null when nobody knows, and then the page says nothing. Undefined:
 * the same, while the answer is on its way. The first rule that fits wins, and inside a rule the machine with most files,
 * then the first by name.
 */
export function upToDate(seen: WorkspaceSeen, locale?: string): WorkspaceLine | null | undefined {
  if (!seen.live) return undefined;
  const { spaces, now, big } = seen;
  // A machine that never connected has no files yet.
  const all = seen.machines
    .filter((m) => m.device && (m.device.lastSeenAt !== null || m.device.presence === "online"))
    .map((m) => look(m, seen))
    .sort((a, b) => a.m.name.localeCompare(b.m.name) || (a.m.id < b.m.id ? -1 : 1));
  if (!all.some((s) => s.sync)) return null;
  const on = all.filter((s) => s.on);

  /** The machine of a rule: the one with most of `of`. */
  const first = (list: readonly Seen[], fits: (s: Seen) => boolean, of: (s: Seen) => number = () => 0): Seen | undefined => list.filter(fits).sort((a, b) => of(b) - of(a))[0];
  const person = (s: Seen | null, text: string): WorkspaceLine => ({ text, tone: "person", href: s && href(["machines", s.m.id]) });
  const moves = (text: string): WorkspaceLine => ({ text, tone: "moves", href: null });
  const folder = (id: unknown) => {
    const name = spaces.find((x) => x.spaceId === id)?.name;
    return name ? `The folder ${name}` : "A folder";
  };

  // Somebody has to do something.
  const missing = first(on, (s) => s.sync?.state === "folder_missing");
  if (missing) return person(missing, `${folder(missing.sync?.spaceId)} is missing on ${missing.m.name}.`);
  const tooBig = first(on, (s) => s.sync?.state === "paused" && s.sync.pausedReason === "space_too_large");
  if (tooBig) return person(tooBig, `${folder(tooBig.sync?.spaceId)} is too big for ${tooBig.m.name}.`);
  const full = first(on, (s) => s.noRoom > 0, (s) => s.noRoom);
  if (full) return person(full, `The disk of ${full.m.name} is full. ${wait(full.noRoom, locale)} for room there.`);
  const held = heldLine(seen, locale);
  if (held) return person(null, held);
  const lone = first(all, (s) => s.lone > 0, (s) => s.lone);
  if (lone) return person(lone, are(lone.lone, `only on ${lone.m.name}`, locale));
  const shut = first(all, (s) => s.own.some(unread));
  if (shut) return person(shut, `Lunafold may not read something on ${shut.m.name}, so it does not sync.`);
  // Of the linked folder itself it has no path.
  const whole = (s: Seen) => unwritten(s).find((w) => str(w.seen.d.path) === null);
  const without = first(on, (s) => whole(s) !== undefined);
  if (without) return person(without, `${folder(whole(without)!.seen.d.spaceId)} does not sync on ${without.m.name}.`);
  const lacks = first(on, (s) => unwritten(s).length > 0, (s) => unwritten(s).length);
  if (lacks) return person(lacks, are(unwritten(lacks).length, `not on ${lacks.m.name}`, locale));
  const something = (s: Seen) => `Something on ${s.m.name} waits for you before it syncs.`;
  // Its card stands on this screen.
  const asks = first(all, (s) => has(s, "settings_contains_secret", "protected_change_pending"));
  if (asks) return person(null, something(asks));
  const waits = first(all, (s) => has(s, "setup_held", "invalid_name"));
  if (waits) return person(waits, something(waits));
  const stopped = first(on, (s) => s.sync?.state === "error");
  if (stopped) {
    const code = stopped.sync?.errorCode ?? stopped.sync?.agentFiles?.find((a) => a.state === "error")?.errorCode;
    return person(stopped, `Syncing stopped on ${stopped.m.name}: ${reasonOf(code)}. It tries again.`);
  }

  // It goes on by itself.
  const away = first(all, (s) => !s.on && s.up > 0, (s) => s.up);
  if (away) {
    // One that he paused, or whose files wait for the hub, sends nothing when it is back.
    const comes = !away.sync?.pausedReason && !away.sync?.waiting;
    return moves(`${are(away.up, `only on ${away.m.name}`, locale)}${comes ? ` ${away.up === 1 ? "It comes" : "They come"} when it is on.` : ""}`);
  }
  const waiting = (what: string) => on.flatMap(({ sync }) => (sync?.state === "waiting" && sync.waiting?.for === what && sync.waiting.files > 0 ? [sync.waiting] : []));
  const room = waiting("room");
  if (room.length > 0) return moves(`${wait(room.reduce((n, w) => n + w.files, 0), locale)} for room in your hub.`);
  const day = waiting("day");
  if (day.length > 0) {
    const until = Math.max(...day.map((w) => w.until ?? 0));
    return moves(`${wait(day.reduce((n, w) => n + w.files, 0), locale)}${until > 0 ? ` until ${momentWords(until, now, locale)}` : ""}: today's free limit is used up.`);
  }
  const moving = on.filter((s) => s.sync?.state === "moving");
  if (moving.length > 0) {
    const [up, down] = [total(moving, (s) => s.up), total(moving, (s) => s.sync?.down ?? 0)];
    if (up > 0) return moves(`Sending ${files(up, locale)}${down > 0 ? `, getting ${countWords(down, locale)}` : ""}.`);
    return moves(down > 0 ? `Getting ${files(down, locale)}.` : "Looking for changes.");
  }
  const paused = first(on, (s) => s.sync?.state === "paused");
  if (paused) {
    const until = paused.sync?.pausedUntil;
    return moves(`Sync is paused on ${paused.m.name}${until ? ` until ${momentWords(until, now, locale)}` : ""}.`);
  }

  // A machine that is on and has not said that it is level: nobody knows.
  if (!on.every((s) => s.sync?.state === "in_sync" && !has(s, "git_locked") && !s.own.some((w) => notUsed(w.seen)))) return null;
  // What follows says that all else is level, and that is said of big files too.
  if (big === undefined) return undefined;
  // A job goes on without the hub, and what it writes is only there.
  const gone = all.filter((s) => s.m.device?.presence === "offline" && seen.atWork.has(s.m.id));
  if (gone.length > 0) {
    const [one, more] = gone;
    const since = sinceWords(Math.min(...gone.map((s) => s.m.since ?? now)), now, locale);
    const text = more ? `${countWords(gone.length, locale)} machines have not been heard of ${since}.` : `${one!.m.name} has not been heard of ${since}.`;
    return { text: big?.text === "" ? `${text} ${REST_LEVEL}` : text, tone: "person", href: more ? href(["machines"]) : href(["machines", one!.m.id]) };
  }
  if (!big) return null;
  return { text: big.text || "Everything is up to date.", tone: big.moves ? "moves" : "fine", href: null };
}
