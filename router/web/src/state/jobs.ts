import type { JobRef as KnownJobRef, JobStopper } from "../contract.ts";
import { isObject } from "../lib/isObject.ts";

// Jobs: commands of an agent that go on when its reply is over (contracts/jobs.md; DECISIONS.md D-851 to D-853). Which of
// them have a line, what the line says, and how the parts of an output that grows are put together. Not switched on:
// nothing calls this yet.
//
// A job's name, a machine's name and an output are text from outside: draw them as remote text. The name of a line stands
// alone, because digits that follow right-to-left letters would change their place: give it a <bdi> of its own.

/** jobs.md §10 with what a page shows (D-851, D-852). */
export interface JobRef extends KnownJobRef {
  /** The command's words before its first option or quote, without assignments, at most 60 characters. Made by the device. */
  name?: string;
  /** How far it is: whole numbers, 0 <= done <= total, total >= 1; both or neither. */
  done?: number;
  total?: number;
  /** They are tests, as the test runner itself said; else steps, or a percentage. Only with both numbers. */
  tests?: true;
  /** Runs, but gave no sign of life since then (epoch ms). */
  quietSince?: number;
  /** Who ended it. */
  stoppedBy?: JobStopper;
}

/** A job as the router shows it: `asOf` is the time of the device's last list. */
export interface JobView extends JobRef {
  deviceId: string;
  asOf: number;
  /** Its device sends no list any more: it was so at `asOf`. */
  silent?: true;
  /** When the router first heard of the end: later than `endedAt` for a machine that was away. */
  endHeardAt?: number;
}

/** A part of an output, masked: `text` stands for the bytes `from` to `to` of `size`. */
export interface JobOutput {
  job: JobView;
  from: number;
  to: number;
  size: number;
  text: string;
  /** What is kept no more of `from` to `to`. */
  gone?: { from: number; to: number };
  /** The end that the router kept: the device was not there to ask. */
  kept?: true;
}

const JOB_ID = /^job_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const whole = (v: unknown): v is number => Number.isSafeInteger(v) && (v as number) >= 0;

/** The jobs in a hub's answer. An entry that is none is left out, and so is a field that is not what it should be. */
export function jobsOf(answer: unknown): JobView[] {
  const list = isObject(answer) && Array.isArray(answer.jobs) ? (answer.jobs as unknown[]) : [];
  const jobs = new Map<string, JobView>();
  for (const j of list) {
    if (!isObject(j)) continue;
    const { jobId, sessionId, spaceId, cwd, deviceId, startedAt, endedAt, asOf, name, done, total, tests, quietSince, stoppedBy, silent, endHeardAt } = j;
    // The id goes into a message to the agent (askWords), so it is an id and nothing else.
    if (typeof jobId !== "string" || !JOB_ID.test(jobId)) continue;
    if (typeof sessionId !== "string" || typeof spaceId !== "string" || typeof cwd !== "string" || typeof deviceId !== "string") continue;
    if (!whole(startedAt) || !whole(asOf) || !(endedAt === null || whole(endedAt))) continue;
    jobs.set(jobId, {
      ...{ jobId, sessionId, spaceId, cwd, deviceId, startedAt, endedAt, asOf },
      ...(j.failed === true ? { failed: true } : {}),
      ...(j.lost === true ? { lost: true } : {}),
      ...(j.read === true ? { read: true } : {}),
      ...(typeof name === "string" && name.trim() ? { name: name.trim() } : {}),
      ...(whole(done) && whole(total) && total > 0 && done <= total ? { done, total, ...(tests === true ? { tests } : {}) } : {}),
      ...(whole(quietSince) ? { quietSince } : {}),
      ...(typeof stoppedBy === "string" && stoppedBy ? { stoppedBy: stoppedBy as JobStopper } : {}),
      ...(silent === true ? { silent } : {}),
      ...(whole(endHeardAt) ? { endHeardAt } : {}),
    });
  }
  return [...jobs.values()];
}

/** Whether it runs, as far as its machine has said. A job with an end has ended, whatever else is said of it. */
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

/** A line says `<name>, <words>`. */
export interface JobLine {
  /** What it is: "npm test", "500 tests". */
  name: string;
  /** How it is: "14 min on build-box", "312 done", "failed after 21 min". */
  words: string;
}

export interface LineWith {
  /** Its machine is not there: what runs is said as it was when the machine was last heard of, as for a silent one. */
  away?: boolean;
  /** For the tests; the page uses the browser's. */
  locale?: string;
}

export function jobLine(job: JobView, machineName: string | null, now: number, { away = false, locale }: LineWith = {}): JobLine {
  const name = job.name ?? "A program";
  if (!runs(job)) {
    const at = job.endedAt ?? job.asOf;
    const clock = clockWords(at, now, locale);
    if (job.stoppedBy === "machine") return { name, words: `cut off at ${clock} when ${machineName ?? "its machine"} ${away ? "stopped" : "restarted"}` };
    // Nobody saw this end: only when the job last gave a sign of life is known, and not why it ended.
    if (job.lost && !wasAsked(job)) return { name, words: `cut off, last heard of at ${clock}` };
    const how = wasAsked(job) ? "stopped" : job.failed ? "failed" : "done";
    const long = longWords(at - job.startedAt, locale);
    return { name, words: long ? `${how} after ${long}` : `${how} within a minute` };
  }
  const unheard = away || job.silent === true;
  const seen = unheard ? Math.min(now, job.asOf) : now;
  const line = runningLine(job, name, machineName, seen, locale);
  return unheard ? { ...line, words: `${line.words}, last heard of at ${clockWords(seen, now, locale)}` } : line;
}

function runningLine(job: JobView, name: string, machineName: string | null, now: number, locale?: string): JobLine {
  const quiet = job.quietSince === undefined ? null : longWords(now - job.quietSince, locale);
  if (quiet) return { name, words: `quiet for ${quiet}` };
  if (share(job) !== null) {
    const { done = 0, total = 1 } = job;
    if (job.tests) return { name: `${total.toLocaleString(locale)} ${total === 1 ? "test" : "tests"}`, words: `${done.toLocaleString(locale)} done` };
    return { name, words: `${Math.floor((done * 100) / total).toLocaleString(locale)}% done` };
  }
  return { name, words: `${longWords(now - job.startedAt, locale) ?? "just started"}${machineName ? ` on ${machineName}` : ""}` };
}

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
