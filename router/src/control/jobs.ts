// What the router knows of jobs (jobs.md §10; D-852): each device's last list, which ends are news, and the end of an
// output that nobody has read. Not switched on: no device sends a list, and nothing calls this yet.
import type { JobRef as KnownJobRef, JobStopper } from "../../../contracts/ts/src/index.ts";
import { JOB_STOPPERS } from "../../../contracts/ts/src/index.ts";
import { validatePath } from "../../../contracts/ts/src/files-service.ts";
import { canonicalJson, isRecord, utf8Bytes } from "../lib/json.ts";
import type { Db } from "./db.ts";
import type { Notify } from "./notify/notify.ts";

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

/** A job of a session on another device, for that session's grant. */
export interface JobElsewhere extends JobRef {
  deviceName: string;
  asOf: number;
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

/** What `notify.jobEnded` takes. `lost`: it was cut off, also by a machine that stopped (jobs.md §9.1). */
export type JobRing = Parameters<Notify["jobEnded"]>[0] & { sessionId: string; lost: boolean };

export interface JobsHost {
  readonly db: Db;
  /** Null: there is none, or it was removed. */
  device(deviceId: string): { name: string; capabilities: readonly string[]; lastSeenAt: number | null } | null;
  /** Whether the device holds the session's lease, or ever held it: a job stays where it runs when its session moves. */
  held(deviceId: string, sessionId: string): boolean;
  /** Whether it holds the lease now. */
  holdsNow(deviceId: string, sessionId: string): boolean;
  /** Whether this laptop is the session's home. */
  homes(deviceId: string, sessionId: string): boolean;
}

export interface JobsLimits {
  /** Jobs in a device's list, and ends that are kept for one device. */
  listMax: number;
  nameMaxChars: number;
  /** A job that ran at least this long rings when it ends well. */
  longMs: number;
  /** The kept end of an output: its bytes, and for how long. */
  endMaxBytes: number;
  endKeepMs: number;
  /** One part of an output, and the characters of `find`. */
  readMaxBytes: number;
  findMaxChars: number;
  /** How long a device may take, and how long a reader may wait for news on top. */
  answerMs: number;
  waitMaxMs: number;
}

/** `job_list`: a device's last list. `job_end`: the end of an output, one row for each job, in the place of its device. */
export const JOBS_SQL = `
CREATE TABLE IF NOT EXISTS job_list (device TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS job_end (device TEXT NOT NULL, job TEXT NOT NULL, sid TEXT NOT NULL, at INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY (device, job)) WITHOUT ROWID;
`;

type StoredJob = JobRef & Pick<JobView, "endHeardAt">;

interface StoredList {
  at: number;
  jobs: StoredJob[];
  /** The ended jobs that were looked at for a ring. They stay a while after they left the list: an older one can come again. */
  handled: string[];
  /** The device sends no list any more since then. */
  silentAt?: number;
}

/** The list of a device that is there. */
type DeviceList = Pick<JobView, "deviceId" | "asOf" | "silent"> & { deviceName: string; able: boolean; jobs: StoredJob[] };

const viewOf = ({ deviceId, asOf, silent }: DeviceList, job: StoredJob): JobView => ({ ...job, deviceId, asOf, ...(silent && { silent }) });

interface StoredEnd {
  job: JobRef;
  from: number;
  size: number;
  text: string;
}

const JOB_ID = /^job_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const SPACE_ID = /^spc_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const SESSION_ID = /^[A-Za-z0-9._:-]{1,128}$/;
/** Words as D-852 lets them out of a machine: no option, quote, assignment, variable, operator, address or control character. */
const NAME = /^(?!-)[\p{L}\p{N}._/+:-]+( (?!-)[\p{L}\p{N}._/+:-]+)*$/u;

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

/** A device's JobRef with the fields that are right and no others; null when one that every job has is wrong. */
export function takeJob(v: unknown, nameMaxChars: number): JobRef | null {
  if (!isRecord(v)) return null;
  const { jobId, sessionId, spaceId, cwd, startedAt, endedAt, name, done, total, quietSince } = v;
  if (typeof jobId !== "string" || !JOB_ID.test(jobId)) return null;
  if (typeof sessionId !== "string" || !SESSION_ID.test(sessionId)) return null;
  if (typeof spaceId !== "string" || !SPACE_ID.test(spaceId)) return null;
  if (!isPath(cwd) || !isWhole(startedAt) || (endedAt !== null && !isWhole(endedAt))) return null;
  const job: JobRef = { jobId, sessionId, spaceId, cwd, startedAt, endedAt };
  for (const flag of ["failed", "lost", "read"] as const) if (v[flag] === true) job[flag] = true;
  if (typeof name === "string" && [...name].length <= nameMaxChars && NAME.test(name) && !name.includes("://")) job.name = name;
  if (isWhole(done) && isWhole(total) && total >= 1 && done <= total) Object.assign(job, { done, total, ...(v["tests"] === true && { tests: true }) });
  if (isWhole(quietSince)) job.quietSince = quietSince;
  const stoppedBy = JOB_STOPPERS.find((s) => s === v["stoppedBy"]);
  if (stoppedBy !== undefined) job.stoppedBy = stoppedBy;
  return job;
}

/** The last `max` bytes of a text, from the start of a character on. */
function lastBytes(text: string, max: number): string {
  const bytes = new TextEncoder().encode(text);
  if (bytes.length <= max) return text;
  let from = bytes.length - max;
  while (from < bytes.length && (bytes[from]! & 0xc0) === 0x80) from++;
  return new TextDecoder("utf-8", { fatal: false, ignoreBOM: true }).decode(bytes.subarray(from));
}

export class Jobs {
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
      return [{ deviceId: r.device, deviceName: device.name, able: device.capabilities.includes("jobs"), asOf, ...(silentAt !== undefined && { silent: true as const }), jobs }];
    });
  }

  /**
   * The whole list in a `device.status`. Without one (`undefined`: a status that has none, or the device's connection ended)
   * the last list stays, as it was then. A job counts when the device already had it, for the same session, or holds or ever
   * held that session (D-852). `rings` are the ends that are news.
   */
  report(deviceId: string, list: unknown, at: number): { changed: boolean; rings: JobRing[] } {
    const { listMax, nameMaxChars, longMs } = this.limits;
    const old = this.stored(deviceId);
    if (!Array.isArray(list)) {
      const changed = old.silentAt === undefined && old.jobs.some((j) => j.endedAt === null);
      if (changed) this.save(deviceId, { ...old, silentAt: at });
      return { changed, rings: [] };
    }
    let others: Set<string> | null = null;
    const jobs = new Map<string, StoredJob>();
    for (const v of list.slice(0, listMax)) {
      const job = takeJob(v, nameMaxChars);
      if (job === null || jobs.has(job.jobId)) continue;
      const known = old.jobs.find((j) => j.jobId === job.jobId);
      if (known !== undefined && known.sessionId !== job.sessionId) continue;
      if (known === undefined) {
        if (!this.host.held(deviceId, job.sessionId)) continue;
        others ??= new Set(this.lists().flatMap((l) => (l.deviceId === deviceId ? [] : l.jobs.map((j) => j.jobId))));
        if (others.has(job.jobId)) continue; // a job runs on one device
      }
      const endHeardAt = known?.endHeardAt ?? (job.endedAt === null || old.handled.includes(job.jobId) ? undefined : at);
      jobs.set(job.jobId, { ...job, ...(job.endedAt !== null && endHeardAt !== undefined && { endHeardAt }) });
    }
    const ended = [...jobs.values()].filter((j) => j.endedAt !== null);
    const handled = [...new Set([...ended.map((j) => j.jobId), ...old.handled])].slice(0, 2 * listMax);
    const next: StoredList = { at, jobs: [...jobs.values()], handled };
    if (canonicalJson({ ...old, at }) === canonicalJson(next)) return { changed: false, rings: [] };
    this.host.db.tx(() => {
      this.save(deviceId, next);
      for (const j of next.jobs) if (j.read === true) this.host.db.run("DELETE FROM job_end WHERE device = ? AND job = ?", deviceId, j.jobId);
    });
    const rings = ended.flatMap((j): JobRing[] => {
      if (old.handled.includes(j.jobId) || j.stoppedBy === "owner" || j.stoppedBy === "agent" || j.read === true) return [];
      const ranMs = Math.max(0, j.endedAt! - j.startedAt);
      const { jobId, sessionId, spaceId, cwd, failed = false } = j;
      const lost = j.lost === true || j.stoppedBy === "machine";
      return failed || lost || ranMs >= longMs ? [{ jobId, sessionId, spaceId, cwd, deviceId, ranMs, failed, lost }] : [];
    });
    return { changed: true, rings };
  }

  /**
   * The jobs of all devices, or of one session or device: running ones first, then the newest. Without those of a device
   * whose version knows no jobs any more: nobody would hear of their end.
   */
  view(of: { sessionId?: string; deviceId?: string } = {}): JobView[] {
    return this.lists()
      .filter((l) => l.able && (of.deviceId === undefined || l.deviceId === of.deviceId))
      .flatMap((l) => l.jobs.map((j) => viewOf(l, j)))
      .filter((j) => of.sessionId === undefined || j.sessionId === of.sessionId)
      .sort((a, b) => Number(a.endedAt !== null) - Number(b.endedAt !== null) || b.startedAt - a.startedAt);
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

  /**
   * `job.ended`: the last text of a job in this device's own list that nobody has read. It can come before the list that
   * names the end. Whether it was kept; the oldest one of the device makes room.
   */
  keepEnd(deviceId: string, m: Record<string, unknown>, at: number): boolean {
    const { jobId, sessionId, from, size, text } = m;
    const job = this.stored(deviceId).jobs.find((j) => j.jobId === jobId);
    if (job === undefined || job.sessionId !== sessionId || job.read === true) return false;
    if (typeof text !== "string" || !isWhole(from) || !isWhole(size) || from > size) return false;
    const last = lastBytes(text, this.limits.endMaxBytes);
    // What is cut here is masked text, so its bytes are only about those of the output.
    const start = Math.min(size, from + utf8Bytes(text) - utf8Bytes(last));
    const end: StoredEnd = { job: { ...job, endedAt: job.endedAt ?? at }, from: start, size, text: last };
    this.host.db.tx(() => {
      this.host.db.run(
        "INSERT INTO job_end (device, job, sid, at, data) VALUES (?, ?, ?, ?, ?) ON CONFLICT (device, job) DO UPDATE SET data = excluded.data",
        deviceId, job.jobId, job.sessionId, at, JSON.stringify(end),
      );
      this.host.db.run(
        "DELETE FROM job_end WHERE device = ? AND job IN (SELECT job FROM job_end WHERE device = ? ORDER BY at DESC, job DESC LIMIT -1 OFFSET ?)",
        deviceId, deviceId, this.limits.listMax,
      );
    });
    return true;
  }

  /** The kept end of a job, also when its device is gone. */
  kept(deviceId: string, jobId: string, at: number): JobOutput | null {
    const row = this.host.db.one<{ at: number; data: string }>("SELECT at, data FROM job_end WHERE device = ? AND job = ? AND at > ?", deviceId, jobId, at - this.limits.endKeepMs);
    if (row === null) return null;
    const { job, from, size, text } = JSON.parse(row.data) as StoredEnd;
    const listed = this.find(deviceId, jobId);
    return { job: listed !== null && listed.endedAt !== null ? listed : { ...job, deviceId, asOf: row.at }, from, to: size, size, text, kept: true };
  }

  prune(at: number): void {
    this.host.db.run("DELETE FROM job_end WHERE at <= ?", at - this.limits.endKeepMs);
  }

  /** The device was removed: its list goes, and the ends that were kept stay until their time. */
  dropDevice(deviceId: string): void {
    this.host.db.run("DELETE FROM job_list WHERE device = ?", deviceId);
  }

  /** The session was deleted: nothing of its jobs stays. */
  dropSession(sessionId: string): void {
    this.host.db.tx(() => {
      this.host.db.run("DELETE FROM job_end WHERE sid = ?", sessionId);
      for (const { device } of this.host.db.all<{ device: string }>("SELECT device FROM job_list")) {
        const list = this.stored(device);
        const jobs = list.jobs.filter((j) => j.sessionId !== sessionId);
        if (jobs.length < list.jobs.length) this.save(device, { ...list, jobs });
      }
    });
  }
}
