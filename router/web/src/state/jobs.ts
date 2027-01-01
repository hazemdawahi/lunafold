import { D, type JobDatabases, type JobNote, type JobNotStarted, type JobOutputResponse, type JobRef, type JobResultStays, type JobResultWhy, type JobStopper, type JobView, type JobWait } from "../contract.ts";
import { formatBytes } from "../lib/format.ts";
import { isObject } from "../lib/isObject.ts";
import { awayWords } from "./words.ts";
import type { Machine } from "./machines.ts";

// Jobs: commands that run on one of the owner's machines and go on without the page, the computer that asked, and
// Lunafold's own program there (contracts/jobs.md §10, §12). Which of them the dashboard shows, in which order, and what
// their lines say. The hub's list has all of it (`DeploymentStatus.jobs`): the page asks for nothing but an output.
//
// A job's name, a machine's name and an output are text from outside: draw them as remote text. The name of a line stands
// alone, because digits that follow right-to-left letters would change their place: give it a <bdi> of its own.
//
// Of jobs that belong to a session (`hasLine`, `jobsOfSession`, `askWords`, `countOnHome`) and of an output that grows while
// one looks (`mergeOutput`, `outputText`) are the rules below, and nothing calls them yet.

export type { JobRef, JobView };
/** A part of an output, masked: `text` stands for the bytes `from` to `to` of `size`. */
export type JobOutput = JobOutputResponse;

const JOB_ID = /^job_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const whole = (v: unknown): v is number => Number.isSafeInteger(v) && (v as number) >= 0;

function databasesOf(v: unknown): { databases?: JobDatabases } {
  if (!isObject(v) || !whole(v.count) || !Array.isArray(v.files)) return {};
  const files = v.files.filter((p) => typeof p === "string");
  const left = v.unfinished;
  const unfinished = Array.isArray(left) ? files.filter((p) => left.includes(p)) : [];
  return files.length === 0 || v.count < files.length ? {} : { databases: { count: v.count, files, ...(unfinished.length > 0 ? { unfinished } : {}), ...(v.others === true ? { others: true } : {}) } };
}

/** The jobs in a hub's answer. An entry that is none is left out, and so is a field that is not what it should be. */
export function jobsOf(answer: unknown): JobView[] {
  const list = isObject(answer) && Array.isArray(answer.jobs) ? (answer.jobs as unknown[]) : [];
  const jobs = new Map<string, JobView>();
  for (const j of list) {
    if (!isObject(j)) continue;
    const { jobId, sessionId, spaceId, cwd, deviceId, startedAt, endedAt, asOf, name, done, total, tests, quietSince, stoppedBy, silent, endHeardAt, endSeq, waits, notStarted, notes, from } = j;
    // The id goes into an address and into a message to the agent (askWords), so it is an id and nothing else.
    if (typeof jobId !== "string" || !JOB_ID.test(jobId)) continue;
    if (!(sessionId === undefined || typeof sessionId === "string") || typeof spaceId !== "string" || typeof cwd !== "string" || typeof deviceId !== "string") continue;
    if (!whole(startedAt) || !whole(asOf) || !(endedAt === null || whole(endedAt))) continue;
    jobs.set(jobId, {
      ...{ jobId, spaceId, cwd, deviceId, startedAt, endedAt, asOf },
      ...(sessionId === undefined ? {} : { sessionId }),
      ...(j.failed === true ? { failed: true } : {}),
      ...(j.lost === true ? { lost: true } : {}),
      ...(j.read === true ? { read: true } : {}),
      ...(typeof name === "string" && name.trim() ? { name: name.trim() } : {}),
      ...(whole(done) && whole(total) && total > 0 && done <= total ? { done, total, ...(tests === true ? { tests } : {}) } : {}),
      ...(whole(quietSince) ? { quietSince } : {}),
      ...(typeof stoppedBy === "string" && stoppedBy ? { stoppedBy: stoppedBy as JobStopper } : {}),
      ...(silent === true ? { silent } : {}),
      ...(whole(endHeardAt) ? { endHeardAt } : {}),
      ...(whole(endSeq) ? { endSeq } : {}),
      // A newer hub's word for a wait is one too: it reads as "getting ready".
      ...(typeof waits === "string" ? { waits: waits as JobWait } : {}),
      ...(typeof notStarted === "string" ? { notStarted: notStarted as JobNotStarted } : {}),
      ...(Array.isArray(notes) ? { notes: notes as JobNote[] } : {}),
      ...(isObject(from) && typeof from.deviceId === "string" ? { from: { deviceId: from.deviceId } } : {}),
      ...databasesOf(j.databases),
      // The hub let only files through that are right.
      ...(isObject(j.behind) && Array.isArray(j.behind.files) ? { behind: j.behind as unknown as JobResultStays } : {}),
      ...(isObject(j.results) && Array.isArray(j.results.named) ? { results: j.results as unknown as JobView["results"] } : {}),
    });
  }
  return [...jobs.values()];
}

/** Whether it runs, or waits to, as far as its machine has said. A job with an end has ended, whatever else is said of it. */
export const runs = (job: JobRef): boolean => job.endedAt === null && !job.lost;

/** Whether somebody asked for its end. A machine that stops cuts a job off, as a power cut does (jobs.md §9.1). */
const wasAsked = (job: JobRef): boolean => job.stoppedBy === "owner" || job.stoppedBy === "agent";

/** What a session's page knows of its reader and of the reply that runs. */
export interface Looking {
  /** When the owner last looked at the session, by the hub's clock; null for never. */
  lookedAt: number | null;
  /** When the reply that runs now began, 0 when that is not known; null while none runs. */
  replySince: number | null;
}

/**
 * Whether a job has a line above the box. While the reply that started it runs, the command has its row there. An end stays
 * until the owner has looked. One that somebody asked for is no news.
 */
export function hasLine(job: JobView, { lookedAt, replySince }: Looking): boolean {
  if (replySince !== null && job.startedAt >= replySince) return false;
  if (runs(job)) return true;
  return !wasAsked(job) && (lookedAt === null || endKnown(job) > lookedAt);
}

const endKnown = (job: JobView): number => job.endHeardAt ?? job.endedAt ?? job.asOf;

/** The jobs with a line in a session: what runs, then what ended since the owner last looked, the newest first in both. */
export function jobsOfSession(jobs: readonly JobView[], sessionId: string, looking: Looking): JobView[] {
  const mine = jobs.filter((j) => j.sessionId === sessionId && hasLine(j, looking));
  return [
    ...mine.filter(runs).sort((a, b) => b.startedAt - a.startedAt),
    ...mine.filter((j) => !runs(j)).sort((a, b) => endKnown(b) - endKnown(a)),
  ];
}

/** How far a job is, from 0 to 1; null when nobody can tell. A count that is full while the job still runs says nothing. */
export function share(job: JobRef): number | null {
  const { done, total } = job;
  return runs(job) && done !== undefined && total !== undefined && done < total ? done / total : null;
}

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

/** "14 min", "2 h 14 min", "3 d 4 h"; null under a minute, and for a time that has not come yet. */
function longWords(ms: number, locale?: string): string | null {
  const min = Math.floor(ms / MINUTE);
  if (!(min >= 1)) return null;
  const n = (v: number, unit: string) => (v > 0 ? [`${v.toLocaleString(locale)} ${unit}`] : []);
  const h = Math.floor(min / 60);
  const d = Math.floor(h / 24);
  return (d > 0 ? [...n(d, "d"), ...n(h % 24, "h")] : [...n(h, "h"), ...n(min % 60, "min")]).join(" ");
}

/** "14:02" today, "Dec 16, 14:02" before. */
function clockWords(at: number, now: number, locale?: string): string {
  const then = new Date(at);
  const day = then.toDateString() === new Date(now).toDateString() ? "" : `${then.toLocaleDateString(locale, { month: "short", day: "numeric" })}, `;
  return day + then.toLocaleTimeString(locale, { timeStyle: "short" });
}

// The dashboard

/** The start waits for the owner's yes to the project's `.env` values. */
export const needsYes = (job: JobRef): boolean => runs(job) && job.waits === "env";

/** It ended, and not as it should: it failed, was cut off or never began. What somebody stopped is none of these. */
export const wentWrong = (job: JobRef): boolean => !runs(job) && !wasAsked(job) && Boolean(job.failed || job.lost || job.notStarted || job.stoppedBy === "machine");

/** The jobs of the dashboard: what needs the owner, what went wrong, what runs or waits, then the rest of the last day; the newest first. */
export function jobsShown(jobs: readonly JobView[], now: number): JobView[] {
  const rank = (j: JobView) => (needsYes(j) ? 0 : wentWrong(j) ? 1 : runs(j) ? 2 : 3);
  const at = (j: JobView) => (runs(j) ? j.startedAt : endKnown(j));
  return jobs.filter((j) => runs(j) || now - endKnown(j) < D.jobReportMs).sort((a, b) => rank(a) - rank(b) || at(b) - at(a));
}

/** So many lines, then one for the rest. */
const LINES = 3;

/**
 * The lines in sight, and what is behind the last one. Two of them always have a place, whatever stands before them: the
 * newest that runs, so that no row of old failures hides it, and the line that was `touched`. That one takes the last place,
 * and what runs the one before it. Where none runs, one that waits has the third place, until a touched line needs it.
 */
export function firstJobs(jobs: readonly JobView[], touched: string | null): { shown: JobView[]; rest: JobView[] } {
  const shown = jobs.slice(0, LINES);
  const works = jobs.find((j) => runs(j) && !j.waits);
  const run = works ?? jobs.find((j) => runs(j) && !needsYes(j));
  if (run && !shown.includes(run)) shown[LINES - 1] = run;
  const mine = jobs.find((j) => j.jobId === touched);
  if (mine && !shown.includes(mine)) {
    shown.splice(shown.at(-1) === works ? -2 : -1, 1);
    shown.push(mine);
  }
  return { shown, rest: jobs.filter((j) => !shown.includes(j)) };
}

/** "and 4 more, 2 failed": what went wrong is said also where its line is not in sight. */
export function restWords(rest: readonly JobView[], locale?: string): string {
  const failed = rest.filter(wentWrong).length;
  return `and ${rest.length.toLocaleString(locale)} more${failed > 0 ? `, ${failed.toLocaleString(locale)} failed` : ""}`;
}

/** The machine of a job, as its line needs it. */
export type JobMachine = Pick<Machine, "name" | "state">;

const THERE = new Set<Machine["state"]>(["online", "starting", "stopping"]);

/** Nobody hears of the job now: what is known of it is as old as its `asOf`. */
export const unheard = (job: JobView, m: JobMachine): boolean => job.silent === true || !THERE.has(m.state);

/**
 * Where a job runs, for a line that would read like another one: `npm test` twice on one machine, in two folders. Its
 * project, or its folder when the other one is in a project of the same name. Null for any other job.
 */
export function placeOf(job: JobView, jobs: readonly JobView[], projectOf: (job: JobView) => string | null): string | null {
  const twins = jobs.filter((j) => j.name === job.name && j.deviceId === job.deviceId && (j.cwd !== job.cwd || j.spaceId !== job.spaceId));
  if (twins.length === 0) return null;
  const project = projectOf(job);
  return (twins.some((j) => projectOf(j) === project) ? null : project) || job.cwd || null;
}

/** What a line says beside the job's name and its machine's: "12 of 40 · 14 min", "getting ready", "failed after 21 min". */
export function jobWords(job: JobView, m: JobMachine, now: number, locale?: string): string {
  if (!runs(job)) {
    if (job.notStarted) return "did not start";
    const long = longWords((job.endedAt ?? job.asOf) - job.startedAt, locale);
    const how = wasAsked(job) ? "stopped" : job.lost || job.stoppedBy === "machine" ? "was cut off" : job.failed ? "failed" : "done";
    return long ? `${how} after ${long}` : how;
  }
  if (job.waits !== undefined) return job.waits === "env" ? "waits for its values" : job.waits === "data" ? "waiting for data" : "getting ready";
  const far = share(job) === null ? null : `${job.done!.toLocaleString(locale)} of ${job.total!.toLocaleString(locale)}${job.tests ? " tests" : ""}`;
  if (unheard(job, m)) return `${far ?? "was running"} at ${clockWords(Math.min(now, job.asOf), now, locale)}`;
  const quiet = quietFor(job, now);
  return [far, longWords(now - job.startedAt, locale) ?? "just started", quiet >= HOUR ? `quiet for ${longWords(quiet - (quiet % HOUR), locale)}` : null].filter(Boolean).join(" · ");
}

/** For how long it has printed nothing: from an hour on its line says so, before that only the open one. */
const quietFor = (job: JobView, now: number): number => (job.quietSince === undefined ? 0 : now - job.quietSince);

/** When it was, for the open line: "since 14:02", "waits since 14:02", "14:02 to 16:16". */
export function jobTimes(job: JobView, now: number, locale?: string): string {
  const [from, to] = [job.startedAt, job.endedAt ?? job.asOf].map((at) => clockWords(at, now, locale));
  if (runs(job)) return `${job.waits ? "waits since" : "since"} ${from}`;
  if (job.notStarted || from === to) return to!;
  // Nobody saw the end of a lost one: only when the job last gave a sign of life is known.
  return `${from} to ${job.lost && !wasAsked(job) ? "about " : ""}${to}`;
}

const NOTES: Record<JobNote, (machine: string, project: string) => string> = {
  sleeps: (m) => `${m} can fall asleep by itself. The command then waits, and goes on when it wakes.`,
  packages: (m, project) => `Lunafold did not install the packages of ${project} on ${m}.`,
  env: (m, project) => `${m} does not have the .env values of ${project}.`,
  left: (m) => `Some files that it wrote stay on ${m}: they cannot be read there, or their names do not sync.`,
  changes: (m) => `Changes made elsewhere wait on ${m} while it runs.`,
  deletes: (m) => `Many files were deleted on ${m}, and your other machines still have them. To bring them back, type there: lunafold sync reject`,
};

/** Why a job was cut off; null for one that was not. */
function cutWords(job: JobView, machine: string): string | null {
  if (runs(job) || wasAsked(job) || job.notStarted) return null;
  if (job.stoppedBy === "machine") return `${machine} was stopped or restarted while it ran.`;
  return job.lost ? `${machine} went away while it ran, so nobody knows how it ended.` : null;
}

/** The names of the first two of n paths, and how many more. */
const named = (paths: string[], n: number): string => {
  const names = paths.slice(0, 2).map((p) => /[^/]+\/?$/.exec(p)?.[0] ?? p);
  return n > names.length ? `${names.join(", ")} and ${n - names.length} more` : names.join(" and ");
};

/** The databases that were still open at the end (jobs.md §13.9): true days later too, when they have come. The names are the machine's
 * words, and their folders are left out. */
function databaseWords({ count, files, unfinished = [] }: JobDatabases, machine: string): string[] {
  const servers = files.filter((p) => p.endsWith("/"));
  const killed = files.filter((p) => unfinished.includes(p));
  const open = files.filter((p) => !servers.includes(p) && !killed.includes(p));
  // The open ones stand first, and the folders last. So what has no name here is of the kind of the last one that has.
  const more = count - files.length;
  const serve = servers.length > 0 ? servers.length + more : 0;
  const kills = killed.length > 0 ? killed.length + (serve > 0 ? 0 : more) : 0;
  const opens = count - serve - kills;
  const [were, come, it] = opens === 1 ? ["was", "It comes", "it"] : ["were", "They come", "them"];
  return [
    ...(opens > 0 ? [`${named(open, opens)} ${were} still open on ${machine} when the command ended. ${come} after that program closes ${it}.`] : []),
    ...(kills > 0
      ? [`${named(killed, kills)} did not come. Open ${kills === 1 ? "it" : "them"} once on ${machine}, then ${kills === 1 ? "it comes" : "they come"}.`]
      : []),
    ...(serve > 0 ? [`${named(servers, serve)} ${serve === 1 ? "belongs" : "belong"} to a database server on ${machine} and ${serve === 1 ? "stays" : "stay"} there.`] : []),
  ];
}

/** Why a file stays on the machine of its command, for every reason of the contract (jobs.md §13.12) but those that have a whole sentence below. */
const STAYS: Record<Exclude<JobResultWhy, "no_room" | "day" | "missing">, (it: string) => string> = {
  too_large: () => "too large for your hub",
  private: (it) => `a secret can be in ${it}`,
  key: (it) => `a key seems to be in ${it}`,
  unreadable: (it) => `Lunafold cannot read or send ${it}`,
  database: (it) => `a program there did not close ${it}`,
  taken: () => "your hub has something else with that name",
  link: () => "only the link came, and not what it leads to",
  repository: () => "a git repository of its own does not come",
  rule: (it) => `a rule there keeps ${it} out of the sync`,
};

/** The files that did not go to the hub, and why (jobs.md §13.9, §13.12). The first ones wait, and come by themselves. */
const staysWords = ({ count, files }: JobResultStays, machine: string): string[] =>
  [...new Set(files.map((f) => f.why))].map((why, i, whys) => {
    const list = files.filter((f) => f.why === why).map((f) => f.path + (f.size === undefined ? "" : ` (${formatBytes(f.size)})`));
    const n = list.length + (i === whys.length - 1 ? count - files.length : 0);
    const [s, it, come] = n === 1 ? ["s", "it", "It comes"] : ["", "them", "They come"];
    const day = why === "day";
    if (why === "missing") return `${machine} has no ${named(list, n)}.`;
    return `${named(list, n)} ${
      day || why === "no_room"
        ? `wait${s} on ${machine}: your ${day ? "free hub is used up for today" : `hub has no room for ${it}`}. ${come} ${day ? "after 00:00 UTC, when" : "when there is room and"} ${machine} is on`
        : `stay${s} on ${machine}: ${(STAYS[why as keyof typeof STAYS] ?? STAYS.unreadable)(it)}`
    }.`;
  });

/** What became of the results that the start named. While some of them are only on the machine, it has to stay on, or to come back. */
function resultWords(job: JobView, m: JobMachine): string[] {
  if (!job.results || runs(job) || job.notStarted) return [];
  const { named: all, stays } = job.results;
  const waits = job.endSeq === undefined && !job.lost && !stays?.files.some((f) => f.why === "no_room" || f.why === "day");
  const one = all.length === 1;
  return [
    ...(stays ? staysWords(stays, m.name) : []),
    ...(waits ? [m.state === "online" ? `${named(all, all.length)} ${one ? "is" : "are"} still on ${one ? "its" : "their"} way. Keep ${m.name} on.` : `Some of ${named(all, all.length)} can be only on ${m.name}. It comes when ${m.name} is back.`] : []),
  ];
}

/** What a person should know of the job, a sentence each: where its machine is, why it was cut off, and what the machine said of itself. */
export function jobNotes(job: JobView, m: JobMachine, project: string, now: number, locale?: string): string[] {
  const alive = runs(job);
  const old = unheard(job, m);
  const quiet = alive && !old && quietFor(job, now) < HOUR ? longWords(quietFor(job, now), locale) : null;
  const cut = cutWords(job, m.name);
  const goesOn = m.state === "asleep" && !job.waits ? "It goes on when it wakes." : `This is how it was at ${clockWords(Math.min(now, job.asOf), now, locale)}.`;
  return [
    ...(alive && old && m.state !== "online" ? [`${m.name} ${awayWords(m.state)}. ${goesOn}`] : []),
    ...(quiet ? [`It has been quiet for ${quiet}.`] : []),
    ...(cut ? [cut] : []),
    // One that sleeps has said so already, and the end of a job is no time to warn of it.
    ...(job.notes ?? []).filter((n) => (n !== "sleeps" || (alive && !old)) && (n !== "changes" || alive) && (n !== "left" || (!job.behind && (!job.databases || job.databases.others)))).flatMap((n) => NOTES[n]?.(m.name, project) ?? []),
    ...(job.behind ? staysWords(job.behind, m.name) : []),
    ...resultWords(job, m),
    ...(job.databases ? databaseWords(job.databases, m.name) : []),
  ];
}

const LAST_LINES = 20;
// eslint-disable-next-line no-control-regex
const COLOURS = /\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|.)/g;
// eslint-disable-next-line no-control-regex
const CONTROLS = /[\x00-\x08\x0b-\x1f\x7f-\x9f]/g;

/** The last lines of an output, without colours; of a line that rewrites itself what it says last. The machine does the same. */
export function lastLines(text: string): string {
  const lines = text.replace(COLOURS, "").replace(/\r+\n/g, "\n").replace(/[\r\n\s]+$/, "").split("\n");
  return lines.slice(-LAST_LINES).map((l) => l.slice(l.lastIndexOf("\r") + 1).replace(CONTROLS, "")).join("\n");
}

// Not called yet: what stands in a session

/** The button of a job that went wrong, and the message that a tap sends; null for any other. The agent is the session's own. */
export function askWords(job: JobRef, agentName: string): { button: string; message: string } | null {
  if (runs(job) || wasAsked(job) || !(job.failed || job.lost || job.stoppedBy === "machine")) return null;
  return { button: `Ask ${agentName} to look`, message: `Look at the output of ${job.jobId} and fix what failed.` };
}

/** "2 programs running", for a project's line; null for none. Without quiet ones, and those of a silent or `away` machine. */
export function countOnHome(jobs: readonly JobView[], away: ReadonlySet<string>, locale?: string): string | null {
  const n = jobs.filter((j) => runs(j) && j.quietSince === undefined && !j.silent && !away.has(j.deviceId)).length;
  return n === 0 ? null : `${n.toLocaleString(locale)} ${n === 1 ? "program" : "programs"} running`;
}

// The output

/** What the page holds of an output: parts in the order of their bytes, none over another. */
export interface ShownOutput {
  job: JobView;
  size: number;
  parts: ReadonlyArray<Pick<JobOutput, "from" | "to" | "text">>;
  /** The byte to ask from next. */
  to: number;
  kept: boolean;
}

/**
 * Puts an answer to what is shown. `asked` is the byte that the page asked from, null when it asked for the end. An answer to
 * a search is no part of this.
 *
 * A text is masked and has no control codes, so nobody can say which of its letters is which byte: only whole parts are put
 * beside each other. The one known place inside a part is where its last line begins: a machine answers from the beginning of
 * the line in which `asked` is, so the answer has that line anew, longer or rewritten. Any other answer that covers a
 * part by half is left out, and the next question, from `to`, brings the rest. The end that the hub kept cannot be asked for
 * again: it takes the place of such a part, and the line that names a gap says what went with it.
 *
 * Beyond `maxChars` the oldest parts go. The newest one always stays.
 */
export function mergeOutput(shown: ShownOutput | null, answer: JobOutput, asked: number | null, maxChars: number): ShownOutput {
  const old = shown?.job.jobId === answer.job.jobId ? shown : null;
  const parts = put(old?.parts ?? [], answer, asked);
  let chars = parts.reduce((n, p) => n + p.text.length, 0);
  let first = 0;
  while (chars > maxChars && first < parts.length - 1) chars -= parts[first++]!.text.length;
  return {
    job: old && isOlder(answer.job, old.job) ? old.job : answer.job,
    size: Math.max(old?.size ?? 0, whole(answer.size) ? answer.size : 0),
    parts: parts.slice(first),
    to: parts.at(-1)?.to ?? 0,
    kept: answer.kept === true,
  };
}

/** An answer that comes late does not make a job run again. */
const isOlder = (job: JobView, than: JobView): boolean => (runs(job) !== runs(than) ? runs(job) : job.asOf < than.asOf);

function put(parts: ShownOutput["parts"], { from, to, text, kept }: JobOutput, asked: number | null): ShownOutput["parts"] {
  if (!whole(from) || !whole(to) || from >= to || typeof text !== "string") return parts;
  if (parts.some((p) => p.from <= from && p.to >= to)) return parts;
  const before = parts.filter((p) => p.from < from);
  const after = parts.filter((p) => p.to > to);
  if (after[0] && after[0].from < to) return parts;
  const last = before.at(-1);
  if (last && last.to > from) {
    if (kept) before.pop();
    else if (last.to === asked) before[before.length - 1] = { from: last.from, to: from, text: last.text.slice(0, last.text.lastIndexOf("\n") + 1) };
    else return parts;
  }
  return [...before, { from, to, text }, ...after];
}

/** The output as text. What is missing before or between the parts is one line, in the words in which a machine says it. */
export function outputText(shown: ShownOutput): string {
  let [text, at] = ["", 0];
  for (const p of shown.parts) {
    if (p.from > at) text += `${text && !text.endsWith("\n") ? "\n" : ""}[Lunafold: bytes ${at} to ${p.from} are left out here.]\n`;
    text += p.text;
    at = p.to;
  }
  return text;
}
