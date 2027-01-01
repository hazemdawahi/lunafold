import { D, type JsonObject, type UnsafePathRule, type Warning, type WarningCode } from "../contract.ts";
import { formatDateTime, formatStored, freeDayWords, relativeTime } from "../lib/format.ts";
import { displayTokens } from "../render/tokens.ts";
import { href } from "../ui/addresses.ts";
import { app } from "./app.ts";
import { agentName, FIRST_AGENT } from "./agents.ts";
import { bucketRefuses } from "./hubRoom.ts";
import { removeCommand } from "./listCommands.ts";
import { withSessions } from "./side.ts";
import { gitName, ONLY_HERE, tooBigHelp, tooFull } from "./syncWords.ts";
import { diskFull, gitFolder, imageMismatch, spaceOf, str, type PlacedWarning, type SeenWarning } from "./warnings.ts";
import { plural, refusedWords, signInWords } from "./words.ts";

// What each warning of the hub says, in the words of the app, from its details (contracts/files-api.md §3.2); where it
// says it is in warnings.ts. A code is never on the screen: a code of a newer hub shows the hub's own message.

export interface WarningWords {
  /** What happened, without a full stop. Remote text in part. */
  title: string;
  /** What it means, or what to do. */
  text?: string;
  /** The reason as the hub or the machine gave it: remote text. */
  detail?: string;
  links?: Array<{ label: string; href: string }>;
}

type Say = (s: SeenWarning) => WarningWords;

const num = (v: unknown): number | null => (typeof v === "number" && Number.isFinite(v) ? v : null);
const list = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : []);
const percent = (d: JsonObject) => num(d.percent);
/** The agent that a warning is about: one that names none is about the first agent there was. */
const agentIn = (d: JsonObject) => str(d.agent) ?? FIRST_AGENT;
/** The first of many paths. */
const some = (v: unknown) => list(v).slice(0, 3).join(", ") || undefined;

/** The files of a project hold what must not be there: open the file, and erase what its versions still have. */
function secretLinks(s: SeenWarning, open: boolean): WarningWords["links"] {
  const ns = spaceOf(s) ?? s.ctx.spaces[0]?.spaceId;
  const path = str(s.d.path);
  if (!ns) return [];
  return [...(open && path ? [{ label: "Open the file", href: href(["file", ns], { path }) }] : []), ...(app.get().status?.awake?.includes("page_files") ? [{ label: "Erase old versions", href: href(["deleted", ns]) }] : [])];
}

const NO_NAME = "Windows cannot hold this name";
/** Why a file is not on a machine, for every rule of the contract that has no sentence of its own in `unsafe_path` below. */
const NOT_WRITTEN: Record<Exclude<UnsafePathRule, "disk_full" | "refused_folder" | "half" | "not_syncable">, string> = {
  name_collision: "another file there has the same name",
  kept_local: "that machine has its own version of it",
  link: "a link there is in its way. Rename the link, and it comes",
  file_in_the_way: "a file there has the name of its folder. Rename that file, and it comes",
  disk_refused: "the disk there cannot hold this name",
  no_permission: "Lunafold may not write there",
  blob_missing: "its contents have not arrived",
  git_locked: "Git is busy there",
  write_failed: "the disk refused it",
  big_files_closed: "big files do not work there now",
  computers_only: "a file with such a name goes only to your computers",
  only_git: "git tracks it, and Lunafold leaves it to git there. Run git restore there to get it",
  newer_elsewhere: "the newest one is only on another machine, where Lunafold needs an update",
  in_use: "another program has it open there. Close it, and it comes",
  symlink_unsupported: "Windows does not let Lunafold make this link. Turn on Developer Mode there",
  windows_char: NO_NAME,
  windows_reserved: NO_NAME,
  windows_trailing: NO_NAME,
  windows_short_name: "Windows opens another file by this name",
};

/** The branch that a ref names, by its full name or its path: `shop/.git/refs/heads/fix/login` is fix/login. */
const branchOf = (ref: string | null) => ref?.match(/(?:^|\/)refs\/heads\/(.+)$/)?.[1] ?? null;

/** Why a server does not write an environment file (values.md §6.2), and what helps. */
const VALUES_STAY_OUT: Record<string, string> = {
  tracked: "Git tracks this file there. Take it out of git, and its values come.",
  link: "This file is a link there, or has a second name. Delete it there, and its values come.",
  too_large: "This file is too large there. Delete it there, and its values come.",
};

const KEPT: Record<string, string> = {
  newer: "Another machine had added or changed files in it.",
  not_synced: "Some files in it do not sync, so they were kept.",
  changed: "It was changed on another machine at the same time.",
};

const REST = "You need not do anything.";
/**
 * `change_not_used` by its reason (state.md §18.13), and what comes next, if anything. The machine's own line stands below, with the
 * numbers and names; that of `deletes` says itself what to type.
 */
const NOT_USED: Record<string, (on: string, other: string) => [title: string, next?: string]> = {
  format: (on) => [`Update Lunafold on ${on}`, "Type `npx lunafold` there, or for a server `npx lunafold add user@server` on a computer."],
  unknown_writer: () => ["Some changes are from a machine that is not on your list", `They were not used. ${REST}`],
  not_allowed: (_, other) => [`${other} changed files that it may not change`, `They were not used. ${REST}`],
  list: () => ["Your hub holds back the list of your machines", "Turn your other computers on: one that has it sends it again."],
  older: () => ["Your hub showed an older state of your files", `Yours stay as they are. ${REST}`],
  opened: (on) => ["Your hub says that a private folder syncs again", `Its files on ${on} stay there. ${REST}`],
  behind: (on, other) => [`${other} has newer files than your hub gave to ${on}`, `Nothing was changed. Compare the two before you go on with them on ${on}.`],
  replaced: (on) => [`Files on ${on} made room for newer ones`],
  not_compared: (on) => [`Nobody could check that the files on ${on} are the newest`, "It is done by itself once another computer is on."],
  deletes: (on) => [`A big delete waits on ${on}`],
};

/** What changed on the account; "Recent changes" under Signed-in browsers lists them. */
const EVENTS: Record<string, string> = {
  guard_confirmed: "A large delete was confirmed",
  purge: "Files were erased with their versions",
  session_purged: "A session was deleted for good",
  bootstrap: "Lunafold was set up",
  recovery: "Lunafold was set up again",
  setup_code_created: "A setup link was made",
  admin_token_rotated: "A computer renewed its setup key",
  passkey_registered: "A passkey was added",
  passkey_deleted: "A passkey was deleted",
  web_session_revoked: "A browser was signed out",
  app_password_created: "An app password was made",
  app_password_exposed: "An app password was signed out",
  admin_token_issued: "The command line got the access you allowed",
  admin_token_approved: "You allowed a request from the command line",
  device_created: "A machine was added",
  device_revoked: "A machine was removed",
  device_token_rotated: "A machine renewed its key",
  enrollment_code_created: "A code for a new server was made",
  machine_enrolled: "A server was added",
  whole_folder_yes: "A server gets all your projects now",
  settings_changed: "Settings were changed",
  push_address_added: "A browser gets notifications now",
  start_key_added: "A key that starts a server was added",
  start_key_removed: "A key that starts a server was removed",
  seal_key_changed: "A server has a new key for your .env files",
  values_allowed: "A computer gets your .env files",
  join_door_created: "A line for a new computer was made",
  join_wrong_number: "A wrong number was typed for a new computer",
  join_device_created: "A computer joined",
  list_changed: "The list of your machines changed",
};
/** The same with the name in the sentence. */
const NAMED: Record<string, (name: string) => string> = {
  join_wrong_number: (name) => `A wrong number was typed for ${name}`,
  join_device_created: (name) => `${name} joined`,
  values_allowed: (name) => `You let ${name} have your .env files`,
};

export const WARNING_WORDS: Record<WarningCode, Say> = {
  // What needs the owner.
  settings_contains_secret: (s) => ({
    title: `A password is in ${str(s.d.path) ?? "a Claude Code settings file"}`,
    text: `The file does not sync while it is there. Take it out of the file on ${s.on}. If the file synced with it before, change the password too.`,
    links: secretLinks(s, false),
  }),
  project_file_contains_secret: (s) => ({
    title: `A password is in ${str(s.d.path) ?? "a project file"}`,
    text: "It syncs with the file to your hub and every machine, and it stays in the file's versions. Change the password: what you erase can stay at Cloudflare for 30 more days.",
    links: secretLinks(s, true),
  }),
  free_plan_quota: ({ d, ctx }) => {
    const used = percent(d);
    const next = `The next one starts ${freeDayWords(null, ctx.now)}.`;
    // From 100 on the hub has ended its own day (files-api.md §3.3).
    if (used !== null && used >= 100) return { title: "Cloudflare's free day is used up", text: `${next} Until then your hub takes nothing new. Changes wait on your machines and go up by themselves.` };
    return {
      title: used === null ? "Cloudflare's free day is almost used up" : `${used}% of Cloudflare's free day is used`,
      text: `${next} If this one is used up before that, your hub rests until then, and new work waits on your machines.`,
    };
  },
  multiple_credentials: ({ on, d }) => ({ title: `${agentName(agentIn(d))} has two sign-ins on ${on}`, text: "A subscription and an API key are both set. Lunafold uses the subscription. Take one of them away." }),
  lease_lost_edits: (s) => {
    const n = list(s.d.paths).length;
    const ns = spaceOf(s);
    return {
      title: n > 0 ? `${plural(n, "file")} changed on ${s.on} after the session had moved` : `Files changed on ${s.on} after the session had moved`,
      text: "Nothing is lost: each is kept as a copy beside the original.",
      links: ns ? [{ label: "Show the folder", href: href(["files", ns], { path: str(s.d.cwd) }) }] : [],
    };
  },
  agent_auth_failed: ({ on, at, d }) => ({ title: refusedWords(at, agentIn(d), on), text: `${signInWords(at, agentIn(d))}.` }),
  protected_change_pending: (s) => {
    const n = list(s.d.paths).length;
    return { title: `${n > 0 ? plural(n, "protected file") : "Protected files"} ${n === 1 ? "waits" : "wait"} for your OK on ${s.on}`, text: `On ${s.on}, run \`lunafold review\`.`, detail: some(s.d.paths) };
  },
  change_not_used: ({ d, on, w }) => {
    const [title, text] = NOT_USED[str(d.reason) ?? ""]?.(on, str(d.deviceName) ?? "Another machine") ?? [
      "Your hub sent changes that no machine of yours signed",
      "They were not used. If this comes again, change the password of your Cloudflare account.",
    ];
    return { title, text, detail: displayTokens(w.message) };
  },
  auth_failures_high: ({ d }) => ({
    title: "Many sign-ins at your hub failed",
    text: `${num(d.failures) === null ? "" : `${num(d.failures)} tries failed in ${Math.round((num(d.windowMs) ?? 900_000) / 60_000)} minutes. `}If it was not you, look at who is signed in.`,
    links: [{ label: "Signed-in browsers", href: href(["settings", "browsers"]) }],
  }),
  app_password_exposed: ({ d }) => ({
    title: `The app password ${str(d.name) ?? "of a file app"} was sent without encryption`,
    text: "It is signed out. Make a new one, and use an address that starts with https.",
    links: [{ label: "File apps", href: href(["settings", "file-apps"]) }],
  }),
  storage_over_budget: ({ d }) => ({
    title: d.limitName === "doStorage" ? "Your hub's database is filling up" : percent(d) === null ? "Your storage limit is almost used" : `${percent(d)}% of your storage limit is used`,
    text: d.limitName === "doStorage" ? (percent(d) === null ? undefined : `${percent(d)}% of what Cloudflare allows is used.`) : "Earlier versions of files make room first.",
    links: [{ label: "Storage and history", href: href(["machines", "hub"]) }],
  }),
  unsafe_path: (s) => {
    const path = str(s.d.path);
    if (diskFull(s)) {
      const n = num(s.d.count);
      return { title: `The disk of ${s.on} is full`, text: n === null ? "Files wait for room there." : `${plural(n, "file")} ${n === 1 ? "waits" : "wait"} for room there.`, detail: path ?? undefined };
    }
    if (path === null) {
      // The linked folder itself.
      const name = s.ctx.spaces.find((x) => x.spaceId === s.d.spaceId)?.name;
      const text = s.d.rule === "refused_folder" ? "Run `lunafold doctor` there: it says why." : "It, or a folder above it, is a link there.";
      return { title: `${name ? `The folder ${name}` : "A linked folder"} does not sync on ${s.on}`, text };
    }
    // A database that a program has open waits whole, on whichever side it changed (state.md §8.3).
    if (s.d.rule === "in_use" && s.d.database === true) return { title: `${path} is in use on ${s.on}`, text: "It syncs when the program closes it." };
    // The hub has only one of its two files, or files of two versions (state.md §18.11).
    if (s.d.rule === "half") return { title: `${path} waits on ${s.on}`, text: "Your hub does not have both files of this database in one version. It goes on by itself when it has. If it does not, change something in the database on the computer that used it last." };
    // It is there, and has no version at the hub.
    if (s.d.rule === "not_syncable") return { title: `${path} on ${s.on} does not sync`, text: "It is no ordinary file there, or a cloud such as OneDrive keeps it." };
    const why = NOT_WRITTEN[s.d.rule as keyof typeof NOT_WRITTEN] ?? "its name or a link above it cannot be used there";
    return { title: `${path} is not on ${s.on}: ${why}`, ...(s.d.rule === "newer_elsewhere" && { text: `If that machine is gone, save the file again on ${s.on}.` }) };
  },
  security_event: (s) => {
    if (imageMismatch(s)) return { title: "Your server runs other software than setup put there", text: "If you did not change it yourself, set the server up again." };
    const name = str(s.d.name) ?? s.at?.name;
    const event = str(s.d.event) ?? "";
    // The computer that let a new server in: the owner sees where one comes from that he did not add himself.
    const by = event === "machine_enrolled" && s.ctx.machines.find((m) => m.device?.deviceId === s.d.by)?.name;
    const what = event === "add_answered" ? `A new server was ${s.d.yes === true ? "" : "not "}let in` : `${EVENTS[event] ?? "Something on your account changed"}${by ? ` by ${by}` : ""}`;
    return { title: name ? (NAMED[event]?.(name) ?? `${what}: ${name}`) : what };
  },

  // A line on the machine.
  git_locked: ({ d }) => ({ title: `Git is busy in ${gitFolder(str(d.path)) ?? "a project"}, so its changes wait` }),
  // The hub says it of a computer whose key another one has too. `lunafold status` there has the same words (statustext.Copied).
  duplicate_instance: ({ on, at }) => ({
    title: `Another computer had the same key as ${on}`,
    text: `It was stopped. Is it yours? Type there: \`npx lunafold\`. Not yours? Type on another computer: \`${removeCommand({ id: at?.id ?? "", name: on })}\`, then on ${on}: \`npx lunafold\`.`,
  }),
  hooks_disabled: () => ({ title: "Claude Code's hooks are off here", text: "Sessions in its terminal do not show in Lunafold until they are on again." }),
  machine_setup_failed: ({ w }) => ({ title: "Your setup script failed here", detail: w.message }),
  machine_setup_slow: () => ({ title: "The server is still setting up", text: "Sessions start on it all the same." }),
  // Some of its rules are not about the name, and for them another one would not help.
  invalid_name: ({ d, on }) => {
    const path = str(d.path);
    const project = str(d.project);
    if (d.rule === "no_room")
      return {
        title: `Your hub has no room for ${project !== null ? `the newest commits of ${project || "the folder"}` : path || "a folder"} from ${on}`,
        text: `${num(d.bytes) === null ? "" : `It has ${formatStored(num(d.bytes)!)}. `}${num(d.limit) ? `The hub holds up to ${formatStored(num(d.limit)!)}. ` : ""}${tooFull(d) ? "Add a card" : "Make room, or add a card"} at Cloudflare for more. To leave it out, add a line to .lunafoldignore.`,
      };
    if (d.rule === "maxFileBytes") return { title: `${path ?? "A file"} is too big to sync`, text: `A file can have up to ${D.maxFileBytes / 1024 ** 3} GB. ${tooBigHelp(d)}`.trimEnd() };
    const only = ONLY_HERE[str(d.rule) ?? ""];
    if (only) return { title: `${gitName(path).replace(/^the/, "The")} is only on ${on}`, text: only[0]!.toUpperCase() + only.slice(1) };
    if (d.rule === "unreadable") return { title: `Lunafold may not read ${path ?? "a file"} on ${on}, so it does not sync` };
    if (d.rule === "in_use") return { title: `${path ?? "A file"} is only on ${on}`, text: "Another program has it open there, so nobody can read it. Close it, then it goes." };
    if (d.rule === "name_collision") return { title: `${path ?? "A file"} is only on ${on}`, text: `Your other machines take its name for that of ${str(d.existing) ?? "another file"}, and Lunafold may not rename it there. Rename one of them.` };
    if (d.rule === "case_conflict") return { title: `${gitName(path).replace(/^the/, "The")} is only on ${on}`, text: `Your hub has ${gitName(str(d.existing))}, and only capital letters tell the two apart. Rename one of them.` };
    if (d.rule === "commit_missing") return { title: `${gitName(path).replace(/^the/, "The")} is only on ${on}`, text: "The commit that it names is gone. Delete it, or bring the commit back." };
    if (d.rule === "invalid_json") return { title: `${path ?? "A Claude Code settings file"} is not valid JSON`, text: `The file does not sync until you repair it on ${on}.` };
    // Big files (contracts/data.md §3): what stays on this machine, and why.
    if (d.rule === "database") return { title: `The database in ${path ?? "a folder"} stays on ${on}`, text: "Copy a dump of it to have it on your other machines." };
    if (d.rule === "database_open") return { title: `${path ?? "A database"} waits on ${on}`, text: "It syncs once the program that wrote it has closed it." };
    return { title: path ? `The name ${path} cannot sync` : "A file has a name that cannot sync", text: "Give it another name, and it syncs." };
  },
  trees_not_persistent: () => ({ title: "The server could not keep its files on its own disk", text: "Its next start copies them again." }),
  start_key_failed: ({ on }) => ({ title: `Your phone cannot start ${on} by itself any more`, text: "The key for that does not work. It still starts while one of your computers is on." }),
  values_not_written: ({ d, on }) => ({ title: `The values of ${str(d.path) ?? "an .env file"} are not on ${on}`, text: VALUES_STAY_OUT[str(d.reason) ?? ""] ?? "The disk there may be full. It tries again by itself." }),
  stays_on_server: ({ d, on }) => {
    if (d.reason === "no_room") return { title: `${on} has no room for more files beside its projects, so new ones stay there`, text: "Put them into one folder, or into a project." };
    const until = str(d.from) ? ` Until then, ${str(d.from)} stays as it is in your folder.` : "";
    return { title: `${on} has its own ${str(d.path) ?? "folder"}`, text: `That name is taken in your folder, so this one stays on ${on}. Give it another name there.${until}` };
  },

  // The machine's page, "Agents and tools".
  config_files_skipped: ({ d }) => ({
    title: `${num(d.count) === null ? "Some files" : plural(num(d.count)!, "file")} of your Claude Code setup ${num(d.count) === 1 ? "does" : "do"} not sync`,
    text: "Caches, git folders, Mac programs and very large files stay where they are.",
    detail: some(d.paths),
  }),
  setup_held: ({ d }) => ({ title: `Update Lunafold on ${str(d.deviceName) ?? "your other computer"}`, text: "Then your computers share one setup again." }),
  setup_conflict: ({ d }) => ({
    title: `${str(d.path)?.split("/").pop() ?? "Your setup"} was different on ${str(d.deviceName) ?? "another computer"}`,
    text: `That version is used here now. The one from here is kept for ${D.setupKeptDays} days.`,
    detail: [some(d.places), displayTokens(str(d.keptAt) ?? "")].filter(Boolean).join(" · ") || undefined,
  }),
  claude_version_skew: () => ({ title: "Claude Code has another version here than on your other machines" }),
  agent_token_expiring: ({ at, d }) => ({ title: `${agentName(agentIn(d))}'s sign-in here ends soon`, text: `${signInWords(at, agentIn(d))}.` }),
  agent_login_expiring: ({ at, d, ctx }) => {
    const ends = num(d.loginExpiresAt);
    const when = ends === null ? "ends soon" : ends <= ctx.now ? "has ended" : `ends ${relativeTime(ends, ctx.now)}`;
    return { title: `${agentName(agentIn(d))}'s sign-in here ${when}`, text: `${signInWords(at, agentIn(d))}.` };
  },
  api_key_billing: ({ d }) => ({ title: `${agentName(agentIn(d))} uses an API key here`, text: "Its sessions are billed to that key, not to a subscription." }),
  mirror_unavailable: ({ d }) => ({ title: str(d.path) ? `${str(d.path)} cannot have the same path here` : "One of your paths cannot be the same here", text: "Its files are in another folder on this machine." }),
  tool_install_failed: ({ d, w }) => ({ title: `${str(d.name) ?? "A tool"} could not be installed here`, detail: w.message }),

  // The hub's card.
  cleanup_failing: ({ w, d, ctx }) =>
    bucketRefuses(w, ctx.storage)
      ? {
          title: "Cloudflare's storage does not answer",
          text: "Your newest work goes on. If this stays, look at your payment method at Cloudflare.",
          links: [{ label: "Open Cloudflare's billing page", href: "https://dash.cloudflare.com/?to=/:account/billing" }],
        }
      : { title: "Your hub's cleanup keeps failing", text: cleanupFacts(w, ctx.now)?.when ?? undefined, detail: str(d.error)?.trim() || w.message },

  // Where it belongs: a folder, a project, a session, Settings.
  delete_kept: ({ d, w }) => ({ title: `${str(d.path) ?? "A deleted folder"} is back`, text: KEPT[str(d.reason) ?? ""], detail: d.reason ? undefined : w.message }),
  conflict_branch: ({ d, on }) =>
    str(d.sessionId)
      ? { title: "This session went on in two places at once", text: `What ${on} wrote is kept beside it.` }
      : str(d.worktree)
        ? { title: `Another machine took over the branch ${branchOf(str(d.path)) ?? "of a worktree"}`, text: `The worktree ${str(d.worktree)} on ${on} goes on as ${branchOf(str(d.conflictRef)) ?? "a new branch"}.` }
        : { title: "Two machines moved a git branch at once", text: "Both are kept.", detail: str(d.conflictRef) ?? undefined },
  projects_too_many: () => ({ title: "Lunafold cannot list more projects", text: "New ones work all the same: their sessions are in the project around them." }),
  gitdir_outside_space: ({ d }) => ({ title: `Git does not work in ${gitFolder(str(d.path)) ?? "a project"} on your other machines`, text: "Its repository is outside your linked folder." }),
  session_large: () => ({ title: "A large session: this move takes longer" }),
  bic_blocked: () => ({ title: "Cloudflare blocks file apps", text: "Turn Browser Integrity Check off for your hub's address in the Cloudflare dashboard." }),
};

/** The same without sessions of our own: what a warning says must be true of files, jobs and an agent's own conversations. */
const WORKSPACE_WORDS: Partial<Record<WarningCode, Say>> = {
  lease_lost_edits: (s) => {
    const n = list(s.d.paths).length;
    return { ...WARNING_WORDS.lease_lost_edits(s), title: `${n > 0 ? plural(n, "file") : "Files"} changed on ${s.on} while the work went on somewhere else` };
  },
  hooks_disabled: (s) => ({ ...WARNING_WORDS.hooks_disabled(s), text: "Lunafold does not hear from it in the terminal here until they are on again." }),
  machine_setup_slow: () => ({ title: "The server is still setting up", text: "It can be used all the same." }),
  projects_too_many: () => ({ title: "Lunafold cannot list more projects", text: "New ones work all the same, as a part of the project around them." }),
  session_large: () => ({ title: "A long conversation takes a while to sync" }),
  conflict_branch: (s) => (str(s.d.sessionId) ? { title: "A conversation went on in two places at once", text: `What ${s.on} wrote is kept beside it.` } : WARNING_WORDS.conflict_branch(s)),
  api_key_billing: ({ d }) => ({ title: `${agentName(agentIn(d))} uses an API key here`, text: "What it does is billed to that key, not to a subscription." }),
};

/**
 * What the details of `cleanup_failing` add to its message (files-api.md §3.2, D-336): the hub's reason, where the
 * message does not hold it already, and how long the cleanup has failed and when it tries again.
 */
export function cleanupFacts(w: Warning, now: number): { reason: string | null; when: string | null } | null {
  if (w.code !== "cleanup_failing" || !w.details) return null;
  const d = w.details;
  const [failures, since, retryAt] = [num(d.failures), num(d.since), num(d.retryAt)];
  const error = typeof d.error === "string" ? d.error.trim() : "";
  const parts: string[] = [];
  const first = since !== null ? relativeTime(since, now) : null;
  if (failures === 1) parts.push(first ? `1 failure ${first}` : "1 failure");
  else if (failures !== null) parts.push(first ? `${failures} failures in a row, the first ${first}` : `${failures} failures in a row`);
  else if (since !== null) parts.push(`failing since ${formatDateTime(since)}`);
  if (retryAt !== null) parts.push(retryAt > now ? `next try ${relativeTime(retryAt, now)}` : "next try now");
  // "2 h ago" with the number and its unit on one line: a no-break space between them.
  const unbroken = (text: string) => text.replace(/(\d) /g, `$1${String.fromCharCode(160)}`);
  return { reason: error && !w.message.includes(error) ? error : null, when: parts.length ? unbroken(parts.join(" · ")) : null };
}

/** The words of a placed warning. */
export function warningWords(p: Pick<PlacedWarning, "warning" | "seen">): WarningWords {
  const code = p.warning.code as WarningCode;
  const say = (withSessions() ? undefined : WORKSPACE_WORDS[code]) ?? (WARNING_WORDS as Partial<Record<WarningCode, Say>>)[code];
  return say ? say(p.seen) : { title: p.warning.message.replace(/\.$/, "") || "Your hub has something to say that this page does not know yet" };
}

/** A warning in one line: "Git is busy in shop, so its changes wait." */
export function warningLine(words: WarningWords): string {
  return `${words.title}.${words.text ? ` ${words.text}` : ""}`;
}
