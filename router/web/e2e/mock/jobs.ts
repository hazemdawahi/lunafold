import type { JobOutputResponse, JobStopResponse, JobView, Presence } from "../../src/contract.ts";
import type { State } from "./state.ts";
import { fail, ok, ulid, type ApiReq, type Out } from "./util.ts";

// Jobs in the mock hub (contracts/jobs.md §10, §12). A test says which there are and what they printed; nothing goes on by
// itself. Without a word of a test there is none, and the status has no list.

export interface JobsSaid {
  /** The whole list from now on. An id, the times and the folder are given where the test does not say them. */
  jobs?: Array<Partial<JobView> & Pick<JobView, "deviceId">>;
  /** What each job printed, by its name. */
  printed?: Record<string, string>;
  /**
   * Machines that come or go, by their id. The jobs of one that is not there are as they were when it was last heard of. A
   * computer that is `asleep` has slept for so long that its connection has ended: the hub calls it offline then.
   */
  presence?: Record<string, Presence | "asleep">;
}

/** What the tests have said, by the state it is for. */
const printed = new WeakMap<State, Record<string, string>>();

/** `POST /__mock/jobs`: only what is given changes. */
export function setJobs(st: State, { jobs, printed: texts, presence = {} }: JobsSaid): JobView[] {
  const now = Date.now();
  for (const d of st.devices) {
    const to = presence[d.deviceId];
    if (!to) continue;
    d.presence = to === "asleep" ? "offline" : to;
    if (to === "asleep" || to === "sleeping") d.asleep = true;
    else delete d.asleep;
  }
  const server = presence[st.status.machine.deviceId ?? ""];
  if (server) st.status.machine.state = server === "online" ? "ready" : "offline";
  if (texts) printed.set(st, texts);
  if (jobs) st.status.jobs = jobs.map((j) => ({ jobId: `job_${ulid()}`, spaceId: st.status.spaces[0]!.spaceId, cwd: "search-model", startedAt: now, endedAt: null, asOf: now, ...j }));
  const list = (st.status.jobs ?? []).map(({ silent: _, ...j }): JobView => (isThere(st, j.deviceId) ? { ...j, asOf: jobs ? j.asOf : now } : { ...j, silent: true }));
  if (list.length > 0) st.status.jobs = list;
  else delete st.status.jobs;
  return list;
}

const isThere = (st: State, deviceId: string) => st.devices.find((d) => d.deviceId === deviceId)?.presence === "online";

export function jobsRoutes(st: State, r: ApiReq, tell: () => void): Out | null {
  const [, deviceId, jobId, what] = /^\/v1\/devices\/([^/]+)\/jobs\/([^/]+)\/(output|stop)$/.exec(r.path) ?? [];
  if (!deviceId) return null;
  const job = st.status.jobs?.find((j) => j.jobId === jobId && j.deviceId === deviceId);
  if (!job) return fail(404, "not_found");
  if (what === "output" && r.method === "GET") {
    const text = printed.get(st)?.[job.name ?? ""];
    // The hub kept the end of a job that is over; of one that runs only its machine knows more.
    const there = isThere(st, deviceId);
    if (!there && (job.endedAt === null || text === undefined)) return fail(503, "unavailable");
    const bytes = Buffer.byteLength(text ?? "");
    const tail = Math.min(bytes, Number(r.query.get("tail")));
    return ok({ job, from: bytes - tail, to: bytes, size: bytes, text: (text ?? "").slice(-tail || undefined), ...(there ? {} : { kept: true }) } satisfies JobOutputResponse, 200, { "Cache-Control": "no-store" });
  }
  if (what !== "stop" || r.method !== "POST") return null;
  if (!isThere(st, deviceId)) return fail(503, "unavailable");
  if (job.endedAt === null) Object.assign(job, { endedAt: Date.now(), stoppedBy: "owner", asOf: Date.now() });
  delete job.waits;
  tell();
  return ok({ job } satisfies JobStopResponse);
}
