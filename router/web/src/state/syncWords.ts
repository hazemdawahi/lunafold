import { D, type DeviceSync, type DeviceSyncProblem, type JsonObject, type WarningCode } from "../contract.ts";
import { formatBytes, formatStored } from "../lib/format.ts";
import { agentName } from "./agents.ts";
import type { Machine } from "./machines.ts";
import { onFirstScreen, withSessions } from "./side.ts";
import { countWords, DAY_MS, momentWords } from "./syncAlert.ts";
import { diskFull, notUsed, str, type PlacedWarning } from "./warnings.ts";

// How far a machine's files are, in one sentence, and one line for each file that is only there (files-api.md §12). It
// stands on the machine's own page, the lines on the project's too. "In sync." is said only when the hub says so, and
// never over a line that names a file. Names of files, folders and machines are remote text: draw them with Sentence.
// `locale` is for the tests; the page uses the browser's.

export const files = (n: number, locale?: string): string => `${countWords(n, locale)} ${n === 1 ? "file" : "files"}`;

const SILENT = "your hub does not answer";
const WRONG = "something went wrong";
const FULL = "your hub is full";

/** Why the hub did not take something; `internal` is the hub's or the machine's own. */
export function reasonOf(code = ""): string {
  if (code === "insufficient_storage" || code === "upload_budget_exceeded") return FULL;
  if (code === "platform_quota_exceeded") return "today's free limit is used up";
  if (code === "internal") return WRONG;
  return code === "unavailable" || code === "rate_limited" || code.startsWith("provider_") ? SILENT : "your hub refused it";
}

/** What moves on a machine that is there. */
function moving(up: number, down: number, locale?: string): string {
  if (up > 0) return `Sending ${files(up, locale)}${down > 0 ? `, getting ${countWords(down, locale)}` : ""}.`;
  return down > 0 ? `Getting ${files(down, locale)}.` : "Looking through its files.";
}

/** What a machine that is away lacks, and what is only there. */
function behind({ behindSince }: DeviceSync, up: number, down: number, now: number, locale?: string): string {
  const only = `${files(up, locale)} ${up === 1 ? "is" : "are"} only there`;
  if (down === 0) return up === 0 ? "" : `${only}. ${up === 1 ? "It comes" : "They come"} when it is back.`;
  const lacks = `${countWords(down, locale)} ${down === 1 ? "change" : "changes"} behind${behindSince ? ` since ${momentWords(behindSince, now, locale)}` : ""}`;
  return `${lacks}${up > 0 ? `, and ${only}` : ""}. It catches up when it is back.`;
}

/** The warnings of something that is not the same everywhere. */
const HOLDS: ReadonlySet<string> = new Set<WarningCode>([
  "invalid_name",
  "settings_contains_secret",
  "unsafe_path",
  "protected_change_pending",
  "git_locked",
  "gitdir_outside_space",
  "setup_held",
]);

export interface SyncSeen {
  spaces: ReadonlyArray<{ spaceId: string; name: string }>;
  /** Something of it is not in sync and has a line of its own. */
  named: boolean;
  /** So many files find no room on its own disk. */
  noRoom: number;
  now: number;
}

/** What the warnings of a machine say of its files. */
export function heldBack(m: Pick<Machine, "id">, warnings: readonly PlacedWarning[]): Pick<SyncSeen, "named" | "noRoom"> {
  const own = warnings.filter((w) => (HOLDS.has(w.warning.code) || notUsed(w.seen)) && w.seen.at?.id === m.id);
  const count = ({ seen: { d } }: PlacedWarning) => (typeof d.count === "number" ? d.count : 1);
  return { named: own.length > 0, noRoom: own.filter((w) => diskFull(w.seen)).reduce((n, w) => n + count(w), 0) };
}

/** How far its files are; null when nobody knows. */
export function syncSentence(sync: DeviceSync | undefined, { spaces, named, noRoom, now }: SyncSeen, locale?: string): string | null {
  if (!sync) return null;
  const { state, waiting, pausedUntil, lastSyncAt } = sync;
  // The files with a line of their own are not on their way.
  const up = Math.max(0, sync.up - (sync.problemCount ?? 0));
  const folder = spaces.find((s) => s.spaceId === sync.spaceId)?.name;
  const the = folder ? `The folder ${folder}` : "Its folder";
  const wait = (n: number) => `${files(n, locale)} ${n === 1 ? "waits" : "wait"}`;
  const last = lastSyncAt === undefined ? "" : ` Last in sync: ${momentWords(lastSyncAt, now, locale)}.`;
  // Its own disk, and not the hub.
  if (noRoom > 0 && (state === "error" || state === "moving")) return `Its disk is full: ${wait(noRoom)} for room.`;
  switch (state) {
    case "in_sync":
      return named ? "Everything else is in sync." : "In sync.";
    case "moving":
      // What moves is there in a moment, most of the time.
      return moving(up, sync.down, locale) + (now - (lastSyncAt ?? now) >= D.webRefusedShowAfterMs ? last : "");
    case "paused":
      if (sync.pausedReason === "space_too_large") return `${the} is too big for its disk.`;
      return `Sync is paused there${pausedUntil ? ` until ${momentWords(pausedUntil, now, locale)}` : ""}.${last}`;
    case "folder_missing":
      // His first screen leads here, so it says what to do.
      return `${the} is missing there.${withSessions() ? "" : " Put it back there, and syncing goes on."}${last}`;
    case "waiting":
      if (!waiting) return `Its files wait for your answer ${onFirstScreen()}.${last}`;
      if (waiting.for === "room") return `${wait(waiting.files)} for room in your hub.`;
      return `${wait(waiting.files)}${waiting.until ? ` until ${momentWords(waiting.until, now, locale)}` : ""}: today's free limit is used up.`;
    case "error": {
      const agent = sync.spaceId === undefined ? sync.agentFiles?.find((a) => a.state === "error") : undefined;
      if (agent) return `Syncing ${agentName(agent.agent)}'s files stopped there: ${reasonOf(agent.errorCode)}. It tries again.${last}`;
      const why = reasonOf(sync.errorCode);
      // Only what has no room waits, and all else goes on.
      if (why === FULL && waiting?.for === "room") return `${wait(waiting.files)} for room in your hub.`;
      // A refused file has its own line, and only the rest is said here, unless nothing goes on at all.
      if (!sync.problemCount || why === SILENT || why === WRONG) return `Syncing stopped there: ${why}. It tries again.${last}`;
      if (up + sync.down === 0) return "Everything else is in sync.";
      return [sync.down > 0 && moving(0, sync.down, locale), up > 0 && `${countWords(up, locale)} more ${up === 1 ? "file waits" : "files wait"}.`].filter(Boolean).join(" ");
    }
    case "behind": {
      const says = behind(sync, up, sync.down, now, locale);
      return says ? says + (sync.behindSince ? "" : last) : null;
    }
    default:
      return null;
  }
}

/** A file that is only on one machine. */
export interface LoneFile {
  key: string;
  spaceId: string | null;
  path: string;
  line: string;
}

/** When it is tried again: a machine that is away tries nothing. */
function again({ retryAt }: Pick<DeviceSyncProblem, "retryAt">, away: boolean, now: number, locale?: string): string {
  if (away) return "";
  if (!retryAt || retryAt <= now) return " It tries again.";
  return ` It tries again ${retryAt - now < DAY_MS ? "at" : "on"} ${momentWords(retryAt, now, locale)}.`;
}

/** Whether it is more than the hub ever holds: then no room that he makes is enough. */
export const tooFull = ({ bytes, limit }: JsonObject): boolean => typeof bytes === "number" && typeof limit === "number" && limit > 0 && bytes > limit;
const tooBig = (bytes: unknown) => `too big to sync${typeof bytes === "number" && bytes > 0 ? ` (${formatBytes(bytes)})` : ""}.`;
const BAD_NAME = "its name cannot sync. Give it another name.";

/** A branch or a tag as git calls it, with its project; any other path as it is. */
export const gitName = (path: string | null) => (path ?? "a file").replace(/^(.*?)\/?\.git\/refs\/(heads|tags)\/(.+)$/, (_, project, kind, name) => `the ${kind === "heads" ? "branch" : "tag"} ${name}${project && ` of ${project}`}`);

/** What helps with a file that is over the limit (`maxFileBytes`), by what it is. */
export function tooBigHelp({ path, project }: JsonObject): string {
  const [p, repo] = [str(path) ?? "", str(project)];
  // git's -k: also the commits that no branch has any more.
  if (repo !== null) return `${p.endsWith(".pack") ? `Run \`git repack -adk --max-pack-size=4g\` in ${repo || "the folder"}, then its commits go. ` : ""}To leave them out, add its .git folder to .lunafoldignore.`;
  return `/${p}`.includes("/.git/") ? "The commits go on without it." : "";
}

/** Why a file never goes up although there is room, by its rule, and what helps. */
export const ONLY_HERE: Record<string, string> = {
  not_whole: "it changes each time that it is about to go up. Close the program that writes it, then it goes.",
  commits_left_out: "a line in .lunafoldignore leaves its commits out. Take that line away, or leave out the whole .git folder.",
};

function refusedLine(p: DeviceSyncProblem, away: boolean, now: number, locale?: string): string {
  switch (p.code) {
    case "too_large":
      return tooBig(undefined);
    case "invalid_path":
    case "case_conflict":
      return BAD_NAME;
    case "locked":
      return "another program has it locked.";
    default:
      return `${reasonOf(p.code)}.${again(p, away, now, locale)}`;
  }
}

/** Whether the warning is about a file that has its line among a machine's files, and so none among the warnings. */
export const isFileWarning = (w: PlacedWarning): boolean => w.warning.code === "invalid_name" && str(w.seen.d.path) !== null;

/**
 * The files that are only on this machine, one line each, and never one twice: first the ones the hub refused, the oldest
 * first, then the ones that cannot sync at all (warnings `invalid_name`). `more`: so many are not in the list. On its own
 * page (`own`) the machine has its name in the title.
 */
export function loneFiles(m: Pick<Machine, "id" | "name" | "device" | "state">, warnings: readonly PlacedWarning[], now: number, own = false, locale?: string): { files: LoneFile[]; more: number } {
  const sync = m.device?.fileSync;
  const there = own ? "there" : `on ${m.name}`;
  const keyOf = (spaceId: string | null, path: string) => `${spaceId ?? ""}:${path}`;
  const cannot = warnings
    .filter((w) => isFileWarning(w) && w.seen.at?.id === m.id)
    .map(({ seen: { d } }): LoneFile => {
      const path = str(d.path)!;
      const spaceId = str(d.spaceId) ?? str(d.namespace);
      let line = `${path} is only ${there}: ${d.rule === "maxFileBytes" || d.rule === "too_large" ? tooBig(d.bytes) : BAD_NAME}`;
      if (d.rule === "no_room") {
        const project = str(d.project);
        const what = project !== null ? `The newest commits of ${project || "the folder"} are` : `${path || "The folder"} is`;
        const limit = typeof d.limit === "number" && d.limit > 0 ? ` It holds up to ${formatStored(d.limit)}.` : "";
        line = `${what} only ${there}: your hub has no room for ${typeof d.bytes === "number" ? formatStored(d.bytes) : "it"}.${limit} ${tooFull(d) ? "Add a card at Cloudflare for more" : "Make room"}, or leave it out with a line in .lunafoldignore.`;
      }
      if (d.rule === "maxFileBytes" && str(d.project) !== null) line = `The newest commits of ${str(d.project) || "the folder"} are only ${there}, since ${path} is ${tooBig(d.bytes)}`;
      if (d.rule === "maxFileBytes") line = `${line} ${tooBigHelp(d)}`.trimEnd();
      const only = ONLY_HERE[str(d.rule) ?? ""];
      if (only) line = `${gitName(path).replace(/^the/, "The")} is only ${there}: ${only}`;
      if (d.rule === "invalid_json") line = `${path} is not valid JSON. The file does not sync until you repair it ${there}.`;
      if (d.rule === "unreadable") line = `Lunafold may not read ${path} ${there}, so it does not sync.`;
      if (d.rule === "in_use") line = `${path} is only ${there}: another program has it open. Close it there, then it goes.`;
      if (d.rule === "name_collision") line = `${path} is only ${there}: your other machines take its name for that of ${str(d.existing) ?? "another file"}. Rename one of them.`;
      return { key: keyOf(spaceId, path), spaceId, path, line };
    });
  const problems = sync && sync.state !== "unknown" ? (sync.problems ?? []) : [];
  // The warnings name the first of what waits for room, and the hub knows how many there are.
  const noRoom = warnings.filter((w) => isFileWarning(w) && w.seen.d.rule === "no_room" && w.seen.at?.id === m.id).length;
  const wait = noRoom > 0 && sync?.waiting?.for === "room" ? Math.max(0, sync.waiting.files - noRoom) : 0;
  const refused = problems
    .filter((p) => !cannot.some((c) => c.path === p.path && (c.spaceId === null || c.spaceId === p.spaceId)))
    .map((p): LoneFile => ({ key: keyOf(p.spaceId, p.path), spaceId: p.spaceId, path: p.path, line: `${p.path} is only ${there}: ${refusedLine(p, m.state !== "online", now, locale)}` }));
  return { files: [...refused, ...cannot], more: wait + (problems.length > 0 ? Math.max(0, (sync?.problemCount ?? 0) - problems.length) : 0) };
}

/** Files that hold a password, and protected ones, wait for the owner's yes: the first screen names them, so here they are only counted. */
export function heldWords(m: Pick<Machine, "id">, warnings: readonly PlacedWarning[], locale?: string): string | null {
  const count = ({ warning: { code }, seen: { d } }: PlacedWarning) =>
    code === "settings_contains_secret" ? 1 : code !== "protected_change_pending" ? 0 : Array.isArray(d.paths) ? d.paths.length : 1;
  const n = warnings.reduce((sum, w) => (w.seen.at?.id === m.id ? sum + count(w) : sum), 0);
  return n === 0 ? null : `${files(n, locale)} ${n === 1 ? "waits" : "wait"} for your answer ${onFirstScreen()}.`;
}
