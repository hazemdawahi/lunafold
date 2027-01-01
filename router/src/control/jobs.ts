// What the router knows of jobs (jobs.md §10, §12; D-852): each device's last list, which ends are news, and the end of an
// output that nobody has read.
import type { JobDatabases, JobElsewhere, JobFrom, JobOutputResponse, JobRef, JobResults, JobResultStays, JobView, Signed } from "../../../contracts/ts/src/index.ts";
import { DEFAULTS, JOB_NOTES, JOB_NOT_STARTED, JOB_RESULT_WHYS, JOB_STOPPERS, JOB_WAITS } from "../../../contracts/ts/src/index.ts";
import { validatePath } from "../../../contracts/ts/src/files-service.ts";
import { canonicalJson, isRecord, utf8Bytes } from "../lib/json.ts";
import type { Db } from "./db.ts";
import { signedOf, textOf } from "./job-signed.ts";
import type { Notify } from "./notify/notify.ts";

/** What `notify.jobEnded` takes. `lost`: it was cut off, also by a machine that stopped (jobs.md §9.1). */
export type JobRing = Parameters<Notify["jobEnded"]>[0] & { lost: boolean };

/** The device keeps jobs. No other one is asked for anything (jobs.md §12). */
export const knowsJobs = (d: { capabilities: readonly string[] }): boolean => d.capabilities.includes("jobs");

export interface JobsHost {
  readonly db: Db;
  /** Null: there is none, or it was removed. `awake`: false once a computer said that it sleeps. */
  device(deviceId: string): { name: string; kind: "laptop" | "machine"; capabilities: readonly string[]; lastSeenAt: number | null; awake: boolean } | null;
  /** Whether the device holds the session's lease, or ever held it: a job stays where it runs when its session moves. */
  held(deviceId: string, sessionId: string): boolean;
  /** Whether it holds the lease now. */
  holdsNow(deviceId: string, sessionId: string): boolean;
  /** Whether this laptop is the session's home. */
  homes(deviceId: string, sessionId: string): boolean;
  /** Whether the computer `by` ever asked the device for a command in that space (jobs.md §13.2). */
  started(deviceId: string, by: string, spaceId: string): boolean;
}

export interface JobsLimits {
  /** Jobs in a device's list, and ends that are kept for one device. */
  listMax: number;
  nameMaxChars: number;
  /** The end of a job that ran at least this long is news when it ends well too. */
  longMs: number;
  /** For how long an end is in the status of the pages. */
  reportMs: number;
  /** For how long a job that is over is kept: in the answers, and the end of its output; and how many bytes of that. */
  keepMs: number;
  endMaxBytes: number;
  /** One part of an output, and the characters of `find`. */
  readMaxBytes: number;
  findMaxChars: number;
  /** How long a device may take, and what is on top: a job's time to end, the wait of a reader for news. */
  answerMs: number;
  stopMs: number;
  waitMaxMs: number;
}

/**
 * `job_list`: a device's last list. `job_end`: the end of an output, one row for each job, in the place of its device; `sid`
 * is empty for a job without a session.
 */
export const JOBS_SQL = `
CREATE TABLE IF NOT EXISTS job_list (device TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS job_end (device TEXT NOT NULL, job TEXT NOT NULL, sid TEXT NOT NULL, at INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY (device, job)) WITHOUT ROWID;
`;

type StoredJob = JobRef & Pick<JobView, "endHeardAt">;

interface StoredList {
  at: number;
  jobs: StoredJob[];
  /** The ended jobs whose end was looked at. They stay a while after they left the list: an older one can come again. */
  handled: string[];
  /** The device sends no list any more since then. */
  silentAt?: number;
  /** The last report that it signed, as it came (jobs.md §15.6), and when it was written. */
  report?: Signed;
  reportAt?: number;
}

/** The list of a device that is there. */
type DeviceList = Pick<JobView, "deviceId" | "asOf" | "silent"> & { deviceName: string; able: boolean; jobs: StoredJob[] };

const viewOf = ({ deviceId, asOf, silent }: DeviceList, job: StoredJob): JobView => ({ ...job, deviceId, asOf, ...(silent && { silent }) });

interface StoredEnd {
  job: JobRef;
  from: number;
  size: number;
  text: string;
  /** What the device signed about it, for a computer. */
  signed?: Signed;
}

const JOB_ID = /^job_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
export const SPACE_ID = /^spc_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const SESSION_ID = /^[A-Za-z0-9._:-]{1,128}$/;
/**
 * Words as D-852 lets them out of a machine: no option, quote, assignment, variable, operator, address or control character,
 * and none that ends with a colon, so that no name reads like words of Lunafold's own.
 */
const NAME = /^(?!-)[\p{L}\p{N}._/+:-]*[\p{L}\p{N}._/+-]( (?!-)[\p{L}\p{N}._/+:-]*[\p{L}\p{N}._/+-])*$/u;

export const isJobId = (v: string): boolean => JOB_ID.test(v);

const isWhole = (v: unknown): v is number => Number.isSafeInteger(v) && (v as number) >= 0;

function isPath(v: unknown): v is string {
  if (typeof v !== "string") return false;
  try {
    validatePath(v, true);
    return true;
  } catch {
    return false;
  }
}

/** An agent's name as it said it: nothing that does not show, or that turns the direction of writing. */
const AGENT = /^[^\p{C}\p{Zl}\p{Zp}]{1,64}$/u;

/** Who asked for a job: a computer whose question went through this router, with its agent when that name is right. */
function takeFrom(v: unknown, host: JobsHost, device: string, spaceId: string): JobFrom | undefined {
  if (!isRecord(v)) return undefined;
  const { deviceId, agent } = v;
  if (typeof deviceId !== "string" || host.device(deviceId)?.kind !== "laptop" || !host.started(device, deviceId, spaceId)) return undefined;
  return { deviceId, ...(typeof agent === "string" && AGENT.test(agent) && { agent }) };
}

/** Who asked for a job stays with it, also once that computer was removed and the job's device can name it no more. */
export const keptFrom = (known: JobRef | null | undefined): Pick<JobRef, "from"> => (known?.from === undefined ? {} : { from: known.from });

/** The databases that were still open at the end of a job, as its device names them (jobs.md §13.9). */
function takeDatabases(v: unknown): JobDatabases | undefined {
  if (!isRecord(v) || !Array.isArray(v["files"])) return undefined;
  // A "/" at the end is the folder of a database server.
  const files = v["files"].slice(0, DEFAULTS.flushPendingMax).filter((p): p is string => typeof p === "string" && p !== "" && isPath(p.replace(/([^/])\/$/, "$1")));
  const { count } = v;
  if (files.length === 0 || !isWhole(count) || count < files.length) return undefined;
  const unfinished = Array.isArray(v["unfinished"]) ? files.filter((p) => (v["unfinished"] as unknown[]).includes(p)) : [];
  return { count, files, ...(unfinished.length > 0 && { unfinished }), ...(v["others"] === true && { others: true }) };
}

/** A path of a result: a folder ends in "/". */
const isResultPath = (p: unknown): p is string => typeof p === "string" && p !== "" && isPath(p.replace(/([^/])\/$/, "$1"));

/** Files of a command that did not go home, as its device names them: only those that are right. */
function takeStays(v: unknown): JobResultStays | undefined {
  if (!isRecord(v) || !Array.isArray(v["files"])) return undefined;
  const files = v["files"].slice(0, DEFAULTS.flushPendingMax).flatMap((f: unknown) => {
    const why = isRecord(f) ? JOB_RESULT_WHYS.find((w) => w === f["why"]) : undefined;
    if (!isRecord(f) || why === undefined || !isResultPath(f["path"])) return [];
    return [{ path: f["path"], ...(isWhole(f["size"]) && { size: f["size"] }), why }];
  });
  const { count } = v;
  return files.length > 0 && isWhole(count) && count >= files.length ? { count, files } : undefined;
}

/** The results that a start named, and after the end what became of them (jobs.md §13.12). A folder ends in "/". */
function takeResults(v: unknown, ended: boolean): JobResults | undefined {
  if (!isRecord(v) || !Array.isArray(v["named"])) return undefined;
  const named = v["named"].slice(0, DEFAULTS.runResultsMax).filter(isResultPath);
  if (named.length === 0) return undefined;
  const { files, bytes } = v;
  if (!ended || !isWhole(files) || !isWhole(bytes)) return { named };
  const stays = takeStays(v["stays"]);
  return { named, files, bytes, ...(stays !== undefined && { stays }) };
}

/** A device's JobRef with the fields that are right and no others (jobs.md §10); null when one that every job has is wrong. */
export function takeJob(v: unknown, nameMaxChars: number, host: JobsHost, device: string): JobRef | null {
  if (!isRecord(v)) return null;
  const { jobId, sessionId, spaceId, cwd, startedAt, endedAt, name, done, total, quietSince, notes, endSeq } = v;
  if (typeof jobId !== "string" || !JOB_ID.test(jobId)) return null;
  // One that is there and wrong names no session that the device ever held.
  if (sessionId !== undefined && (typeof sessionId !== "string" || !SESSION_ID.test(sessionId))) return null;
  if (typeof spaceId !== "string" || !SPACE_ID.test(spaceId)) return null;
  if (!isPath(cwd) || !isWhole(startedAt) || (endedAt !== null && !isWhole(endedAt))) return null;
  const job: JobRef = { jobId, ...(sessionId !== undefined && { sessionId }), spaceId, cwd, startedAt, endedAt };
  if (v["read"] === true) job.read = true;
  if (typeof name === "string" && [...name].length <= nameMaxChars && NAME.test(name) && !name.includes("://")) job.name = name;
  if (isWhole(done) && isWhole(total) && total >= 1 && done <= total) Object.assign(job, { done, total, ...(v["tests"] === true && { tests: true }) });
  const stoppedBy = JOB_STOPPERS.find((s) => s === v["stoppedBy"]);
  if (stoppedBy !== undefined) job.stoppedBy = stoppedBy;
  const known = Array.isArray(notes) ? JOB_NOTES.filter((n) => notes.includes(n)) : [];
  if (known.length > 0) job.notes = known;
  const from = takeFrom(v["from"], host, device, spaceId);
  if (from !== undefined) job.from = from;
  const results = takeResults(v["results"], endedAt !== null);
  if (results !== undefined) job.results = results;
  if (endedAt === null) {
    if (isWhole(quietSince)) job.quietSince = quietSince;
    const says = JOB_WAITS.find((w) => w === v["waits"]);
    const waits = says === "env" && from === undefined ? "files" : says; // the owner is asked for a yes only for what he started
    if (waits !== undefined) Object.assign(job, { waits, ...(v["canClose"] === true && { canClose: true }) });
    return job;
  }
  for (const flag of ["failed", "lost"] as const) if (v[flag] === true) job[flag] = true;
  const notStarted = JOB_NOT_STARTED.find((n) => n === v["notStarted"]);
  if (notStarted !== undefined && job.failed === true) Object.assign(job, { notStarted, ...(v["olderFiles"] === true && { olderFiles: true }) });
  const behind = takeStays(v["behind"]);
  if (behind !== undefined) job.behind = behind;
  if (isWhole(endSeq)) {
    job.endSeq = endSeq;
    const databases = takeDatabases(v["databases"]);
    if (databases !== undefined) job.databases = databases;
  }
  return job;
}

/** It was cut off: its machine stopped, or nobody knows whether it finished. */
const cutOff = (j: JobRef): boolean => j.lost === true || j.stoppedBy === "machine";
/** Somebody asked for its end. */
const asked = (j: JobRef): boolean => j.stoppedBy === "owner" || j.stoppedBy === "agent";

/** Its place in a list (jobs.md §12): what needs the owner's yes, what went wrong, what waits or runs, the rest. */
const rank = (j: JobRef): number => (j.endedAt === null ? (j.waits === "env" ? 0 : 2) : !asked(j) && (j.failed === true || cutOff(j)) ? 1 : 3);
/** When it was new: its start, or the time when the router heard of its end. */
const newAt = (j: JobView): number => (j.endedAt === null ? j.startedAt : (j.endHeardAt ?? j.endedAt));

/** The last `max` bytes of a text, from the start of a character on. */
function lastBytes(text: string, max: number): string {
  const bytes = new TextEncoder().encode(text);
  if (bytes.length <= max) return text;
  let from = bytes.length - max;
  while (from < bytes.length && (bytes[from]! & 0xc0) === 0x80) from++;
  return new TextDecoder("utf-8", { fatal: false, ignoreBOM: true }).decode(bytes.subarray(from));
}

export class Jobs {
  /** By device, a report that is newer than the written one. */
  private readonly newest = new Map<string, Signed>();

  constructor(
    readonly host: JobsHost,
    readonly limits: JobsLimits,
  ) {}

  private stored(deviceId: string): StoredList {
    const row = this.host.db.one<{ data: string }>("SELECT data FROM job_list WHERE device = ?", deviceId);
    return row === null ? { at: 0, jobs: [], handled: [] } : (JSON.parse(row.data) as StoredList);
  }

  private save(deviceId: string, list: StoredList): void {
    this.host.db.run("INSERT INTO job_list (device, data) VALUES (?, ?) ON CONFLICT (device) DO UPDATE SET data = excluded.data", deviceId, JSON.stringify(list));
  }

  /** The lists of the devices that are still there. */
  private lists(): DeviceList[] {
    return this.host.db.all<{ device: string; data: string }>("SELECT device, data FROM job_list").flatMap((r) => {
      const device = this.host.device(r.device);
      if (device === null) return [];
      const { at, jobs, silentAt } = JSON.parse(r.data) as StoredList;
      // A list that says nothing new is not written, so the row can be older than what the device last said.
      const asOf = silentAt ?? Math.max(at, device.lastSeenAt ?? 0);
      return [{ deviceId: r.device, deviceName: device.name, able: knowsJobs(device), asOf, ...(silentAt !== undefined && { silent: true as const }), jobs }];
    });
  }

  /** What a list makes of the last one, and that one; null when there is nothing to write. `news`: more than a new report. */
  private next(deviceId: string, list: unknown, at: number, signed: Signed | null): { old: StoredList; next: StoredList; news: boolean } | null {
    const { listMax, nameMaxChars } = this.limits;
    const old = this.stored(deviceId);
    const report = signed === null ? {} : { report: signed, reportAt: at };
    if (!Array.isArray(list)) {
      const silent = old.silentAt === undefined && old.jobs.some((j) => j.endedAt === null);
      return silent || (signed !== null && old.report === undefined) ? { old, next: { ...old, ...report, ...(silent && { silentAt: at }) }, news: silent } : null;
    }
    let others: Set<string> | null = null;
    const jobs = new Map<string, StoredJob>();
    for (const v of list.slice(0, listMax)) {
      const job = takeJob(v, nameMaxChars, this.host, deviceId);
      if (job === null || jobs.has(job.jobId)) continue;
      const known = old.jobs.find((j) => j.jobId === job.jobId);
      if (known !== undefined && known.sessionId !== job.sessionId) continue;
      if (known === undefined) {
        if (job.sessionId !== undefined && !this.host.held(deviceId, job.sessionId)) continue;
        others ??= new Set(this.lists().flatMap((l) => (l.deviceId === deviceId ? [] : l.jobs.map((j) => j.jobId))));
        if (others.has(job.jobId)) continue; // a job runs on one device
      }
      const endHeardAt = known?.endHeardAt ?? (job.endedAt === null || old.handled.includes(job.jobId) ? undefined : at);
      jobs.set(job.jobId, { ...job, ...keptFrom(known), ...(job.endedAt !== null && endHeardAt !== undefined && { endHeardAt }) });
    }
    const ended = [...jobs.values()].flatMap((j) => (j.endedAt === null ? [] : [j.jobId]));
    const handled = [...new Set([...ended, ...old.handled])].slice(0, 2 * listMax);
    const next: StoredList = { at, jobs: [...jobs.values()], handled };
    const { report: _, reportAt = 0, ...was } = old;
    const news = canonicalJson({ ...was, at }) !== canonicalJson(next);
    // The time in a report is news to a computer, and a row for each of them would be too much: what is in memory is newer.
    const due = signed !== null && at - reportAt >= DEFAULTS.trustClockSlackMs / 2;
    return news || due ? { old, next: { ...next, ...report }, news } : null;
  }

  /** A `device.status`: the report that the device signed, else the list of one that signs none. */
  reported(deviceId: string, status: Record<string, unknown>, at: number): { changed: boolean; rings: JobRing[] } {
    const signed = signedOf(status["report"]);
    const text = signed?.by === deviceId ? textOf(signed) : null;
    if (signed === null || text === null || text["end"] !== undefined) return this.report(deviceId, status["jobs"], at);
    const list = text["jobs"];
    // A device that began a moment ago has not read its jobs yet: what it said before is what a computer has to go by.
    const old = this.newest.get(deviceId) ?? this.stored(deviceId).report;
    const keeps = !Array.isArray(list) && old !== undefined && Array.isArray(textOf(old)["jobs"]);
    if (!keeps) this.newest.set(deviceId, signed);
    return this.report(deviceId, list, at, keeps ? null : signed);
  }

  /** For a computer: the last report of each device that is there, as it came. */
  reports(): Signed[] {
    const rows = this.host.db.all<{ device: string; data: string }>("SELECT device, data FROM job_list");
    const written = new Map(rows.map((r) => [r.device, (JSON.parse(r.data) as StoredList).report]));
    return [...new Set([...written.keys(), ...this.newest.keys()])].flatMap((device) => {
      const report = this.host.device(device) === null ? undefined : (this.newest.get(device) ?? written.get(device));
      return report === undefined ? [] : [report];
    });
  }

  /**
   * The whole list in a `device.status`. Without one (`undefined`: a status that has none, or the device's connection ended)
   * the last list stays, as it was then. A job without a session counts from every device; one of a session when the device
   * already had it, for the same session, or holds or ever held that session (D-852). `rings` are the ends that are news.
   */
  report(deviceId: string, list: unknown, at: number, signed: Signed | null = null): { changed: boolean; rings: JobRing[] } {
    const change = this.next(deviceId, list, at, signed);
    if (change === null) return { changed: false, rings: [] };
    const { old, next, news } = change;
    this.host.db.tx(() => {
      this.save(deviceId, next);
      for (const j of next.jobs) if (j.read === true) this.host.db.run("DELETE FROM job_end WHERE device = ? AND job = ?", deviceId, j.jobId);
    });
    const rings = next.jobs.flatMap((j): JobRing[] => {
      if (j.endedAt === null || old.handled.includes(j.jobId) || asked(j) || j.read === true) return [];
      const ranMs = Math.max(0, j.endedAt - j.startedAt);
      const { jobId, sessionId = null, spaceId, cwd, failed = false } = j;
      const lost = cutOff(j);
      return failed || lost || ranMs >= this.limits.longMs ? [{ jobId, sessionId, spaceId, cwd, deviceId, ranMs, failed, lost }] : [];
    });
    return { changed: news, rings };
  }

  /**
   * The jobs of all devices, or of one session or device, in the order of `rank`, each kind with the newest first. Without
   * those of a device whose version knows no jobs any more: nobody would hear of their end. One that is over goes after
   * `keepMs`, and so does one whose machine has said nothing of it for as long: its next list brings it back.
   */
  view(at: number, of: { sessionId?: string; deviceId?: string } = {}): JobView[] {
    return this.lists()
      .filter((l) => l.able && (of.deviceId === undefined || l.deviceId === of.deviceId))
      .flatMap((l) => l.jobs.map((j) => viewOf(l, j)))
      .filter((j) => of.sessionId === undefined || j.sessionId === of.sessionId)
      .filter((j) => (j.endedAt === null ? j.silent !== true || j.asOf > at - this.limits.keepMs : newAt(j) > at - this.limits.keepMs))
      .sort((a, b) => rank(a) - rank(b) || newAt(b) - newAt(a));
  }

  /** `DeploymentStatus.jobs`: what waits or runs, and what ended lately, from when the router heard of it. */
  recent(at: number): JobView[] {
    return this.view(at).filter((j) => j.endedAt === null || newAt(j) > at - this.limits.reportMs);
  }

  find(deviceId: string, jobId: string): JobView | null {
    const l = this.lists().find((one) => one.deviceId === deviceId);
    const job = l?.jobs.find((j) => j.jobId === jobId);
    return l === undefined || job === undefined ? null : viewOf(l, job);
  }

  /** `lease.granted.jobs`: the session's jobs on the devices other than the one that gets it. */
  elsewhere(sessionId: string, deviceId: string): JobElsewhere[] {
    return this.lists()
      .filter((l) => l.able && l.deviceId !== deviceId)
      .flatMap(({ deviceName, asOf, jobs }) => jobs.filter((j) => j.sessionId === sessionId).map(({ endHeardAt: _, ...j }) => ({ ...j, deviceName, asOf })));
  }

  /** `job.ended`, with a report of the job's end that the device signed or in the older form. */
  ended(deviceId: string, m: Record<string, unknown>, at: number): boolean {
    const signed = signedOf(m["signed"]);
    if (signed === null) return this.keepEnd(deviceId, m, at);
    const { end, jobs } = textOf(signed);
    const job: unknown = Array.isArray(jobs) && jobs.length === 1 ? jobs[0] : null;
    if (signed.by !== deviceId || !isRecord(end) || !isRecord(job) || job["jobId"] !== m["jobId"]) return false;
    return this.keepEnd(deviceId, { ...end, jobId: job["jobId"], sessionId: job["sessionId"] }, at, signed);
  }

  /**
   * `job.ended`: the last text of a job in this device's own list that nobody has read. It can come before the list that
   * names the end. Whether it was kept; the oldest one of the device makes room.
   */
  keepEnd(deviceId: string, m: Record<string, unknown>, at: number, signed: Signed | null = null): boolean {
    const { jobId, sessionId, from, size, text } = m;
    const job = this.stored(deviceId).jobs.find((j) => j.jobId === jobId);
    if (job === undefined || job.sessionId !== sessionId || job.read === true) return false;
    if (typeof text !== "string" || !isWhole(from) || !isWhole(size) || from > size) return false;
    const last = lastBytes(text, this.limits.endMaxBytes);
    // What is cut here is masked text, so its bytes are only about those of the output.
    const start = Math.min(size, from + utf8Bytes(text) - utf8Bytes(last));
    const { waits: _, canClose: __, quietSince: ___, ...ended } = job; // nothing of this is true of a job that has ended
    const end: StoredEnd = { job: { ...ended, endedAt: job.endedAt ?? at }, from: start, size, text: last, ...(signed !== null && utf8Bytes(text) <= 2 * this.limits.endMaxBytes && { signed }) };
    this.host.db.tx(() => {
      this.host.db.run(
        "INSERT INTO job_end (device, job, sid, at, data) VALUES (?, ?, ?, ?, ?) ON CONFLICT (device, job) DO UPDATE SET data = excluded.data",
        deviceId, job.jobId, job.sessionId ?? "", at, JSON.stringify(end),
      );
      this.host.db.run(
        "DELETE FROM job_end WHERE device = ? AND job IN (SELECT job FROM job_end WHERE device = ? ORDER BY at DESC, job DESC LIMIT -1 OFFSET ?)",
        deviceId, deviceId, this.limits.listMax,
      );
    });
    return true;
  }

  /** The kept end of a job, also when its device is gone. */
  kept(deviceId: string, jobId: string, at: number): JobOutputResponse | null {
    const row = this.host.db.one<{ at: number; data: string }>("SELECT at, data FROM job_end WHERE device = ? AND job = ? AND at > ?", deviceId, jobId, at - this.limits.keepMs);
    if (row === null) return null;
    const { job, from, size, text } = JSON.parse(row.data) as StoredEnd;
    const listed = this.find(deviceId, jobId);
    return { job: listed !== null && listed.endedAt !== null ? listed : { ...job, deviceId, asOf: row.at }, from, to: size, size, text, kept: true };
  }

  /** For a computer: what the job's device signed about its end. */
  keptSigned(deviceId: string, jobId: string, at: number): Signed | null {
    const row = this.host.db.one<{ data: string }>("SELECT data FROM job_end WHERE device = ? AND job = ? AND at > ?", deviceId, jobId, at - this.limits.keepMs);
    return row === null ? null : ((JSON.parse(row.data) as StoredEnd).signed ?? null);
  }

  prune(at: number): void {
    this.host.db.run("DELETE FROM job_end WHERE at <= ?", at - this.limits.keepMs);
  }

  /** The device was removed: its list goes, and the ends that were kept stay until their time. */
  dropDevice(deviceId: string): void {
    this.newest.delete(deviceId);
    this.host.db.run("DELETE FROM job_list WHERE device = ?", deviceId);
  }

  /** The session was deleted: nothing of its jobs stays. */
  dropSession(sessionId: string): void {
    this.host.db.tx(() => {
      this.host.db.run("DELETE FROM job_end WHERE sid = ?", sessionId);
      for (const { device } of this.host.db.all<{ device: string }>("SELECT device FROM job_list")) {
        const list = this.stored(device);
        const jobs = list.jobs.filter((j) => j.sessionId !== sessionId);
        if (jobs.length === list.jobs.length) continue;
        const { report: _, reportAt: __, ...rest } = list;
        this.newest.delete(device);
        this.save(device, { ...rest, jobs });
      }
    });
  }
}
