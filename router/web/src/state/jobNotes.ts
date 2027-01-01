import type { JobDatabases, JobNote, JobResultStays, JobResultWhy, JobView } from "../contract.ts";
import { formatBytes } from "../lib/format.ts";
import { clockWords, HOUR, longWords, quietFor, runs, unheard, wasAsked, type JobMachine } from "./jobs.ts";
import { awayWords } from "./words.ts";

// What the open line of a job says of it, a sentence each (contracts/jobs.md §10, §13). Of its own: only the list of jobs loads it.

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
