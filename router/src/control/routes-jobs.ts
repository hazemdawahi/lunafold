// The routes of jobs (jobs.md §12; D-852, D-853): the list, an output as its machine gives it right now, and Stop. An output
// is passed on and stands in no table and no log. A computer sends and gets what was signed (§15), a page what the router reads of it.
import type { DeviceId, JobId, JobOutputResponse, JobsResponse, JobView, Signed, SignedAnswer } from "../../../contracts/ts/src/index.ts";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { now } from "../lib/clock.ts";
import { isRecord, utf8Bytes } from "../lib/json.ts";
import { sha256HexSync } from "../lib/sha256.ts";
import type { Ask } from "./ask.ts";
import { forbid, invalid, isDevice, notFound, queryInt, reply, route, str, type Req, type Route } from "./http.ts";
import { answerOf, askOf, orderOf, textOf } from "./job-signed.ts";
import { isJobId, keptFrom, knowsJobs, takeJob, type Jobs } from "./jobs.ts";

export interface JobsApi {
  jobs: Jobs;
  ask: Ask;
}

const unavailable = (): FilesError => new FilesError("unavailable", "the device does not answer");
const isMachine = (req: Req): boolean => isDevice(req.principal) && req.principal.deviceKind === "machine";
const isLaptop = (req: Req): boolean => isDevice(req.principal) && req.principal.deviceKind === "laptop";

/** What the caller sees of these jobs (auth.md §12): a machine only those of the sessions that it holds, everybody else all. */
export const jobsSeenBy = (req: Req, { host }: Jobs, all: JobView[]): JobView[] =>
  isMachine(req) ? all.filter((j) => j.sessionId !== undefined && host.holdsNow(req.principal!.id, j.sessionId)) : all;

/** For whom the device is asked: a machine speaks for a session that it holds, everybody else for the owner. */
function asker(req: Req, { host }: Jobs, job: JobView): string {
  if (!isMachine(req)) return "owner";
  if (job.sessionId === undefined || !host.holdsNow(req.principal!.id, job.sessionId)) forbid("a machine reaches only the jobs of the sessions it holds");
  return job.sessionId;
}

/** What a question is about. Without `known` only the device can say whether there is such a job. */
interface Asked {
  deviceId: DeviceId;
  jobId: JobId;
  known: JobView | null;
}

/** Asks a device once. */
export async function askDevice({ jobs, ask }: JobsApi, deviceId: string, msg: { type: "job.read" | "job.stop" | "state.compare" } & Record<string, unknown>, ms: number): Promise<Record<string, unknown>> {
  const device = jobs.host.device(deviceId);
  if (device === null) throw unavailable();
  if (!knowsJobs(device)) throw new FilesError("not_supported", "this device keeps no jobs");
  // The connection of a computer that sleeps can stay open for a while, and what goes out on it arrives when it wakes.
  if (!device.awake) throw unavailable();
  return ask.ask(deviceId, msg, ms, msg.type === "job.stop"); // readers that wait never hold up a Stop
}

/** The device's answer to a page: the result, and the job in it with only what is right. */
async function question(api: JobsApi, { deviceId, jobId, known }: Asked, msg: { type: "job.read" } & Record<string, unknown>, ms: number): Promise<{ result: Record<string, unknown>; job: JobView }> {
  const { jobs } = api;
  const result = await askDevice(api, deviceId, { ...msg, jobId }, ms);
  const said = takeJob(result["job"], jobs.limits.nameMaxChars, jobs.host, deviceId);
  if (said === null || said.jobId !== jobId || (known !== null && said.sessionId !== known.sessionId)) throw unavailable();
  return { result, job: { ...said, ...keptFrom(known), deviceId, asOf: now(), ...(said.endedAt !== null && known?.endHeardAt !== undefined && { endHeardAt: known.endHeardAt }) } };
}

const isPart = (v: Record<string, unknown>): v is { from: number; to: number } =>
  Number.isSafeInteger(v["from"]) && Number.isSafeInteger(v["to"]) && (v["from"] as number) >= 0 && (v["from"] as number) <= (v["to"] as number);

/** The device reads at most `maxBytes`. Its text can be longer: `[redacted]` stands for a shorter value too. */
function takeOutput(result: Record<string, unknown>, job: JobView, maxBytes: number): JobOutputResponse {
  const { size, text, gone } = result;
  if (!isPart(result) || !Number.isSafeInteger(size) || (size as number) < result.to || typeof text !== "string" || utf8Bytes(text) > 2 * maxBytes) throw unavailable();
  return { job, from: result.from, to: result.to, size: size as number, text, ...(isRecord(gone) && isPart(gone) && { gone: { from: gone.from, to: gone.to } }) };
}

/**
 * The mark of a list (jobs.md §12): all of it, as this caller sees it. Only the time at which a device that is there was last
 * heard of counts in steps, since each sign of life moves it, also in what it signed.
 */
function markOf(body: JobsResponse): string {
  const steps = (j: JobView): JobView => (j.silent === true ? j : { ...j, asOf: Math.floor(j.asOf / DEFAULTS.deviceReportSaveIntervalMs) });
  // Each status of a device is signed anew, with its time.
  const said = (s: Signed): unknown => {
    const text = textOf(s);
    return { ...s, sig: "", text: typeof text["at"] === "number" ? { ...text, at: Math.floor(text["at"] / DEFAULTS.deviceReportSaveIntervalMs) } : s.text };
  };
  return `W/"${sha256HexSync(JSON.stringify([body.jobs.map(steps), (body.reports ?? []).map(said)]))}"`;
}

function list(req: Req, { jobs }: JobsApi) {
  const { sessionId, deviceId } = req.query;
  const all = jobs.view(req.at, { ...(sessionId !== undefined && { sessionId }), ...(deviceId !== undefined && { deviceId }) });
  const body: JobsResponse = { jobs: jobsSeenBy(req, jobs, all), ...(isLaptop(req) && { reports: jobs.reports() }) };
  const mark = markOf(body); // of the signed reports too: a computer reads nothing else
  const headers: [string, string][] = [["ETag", mark]];
  return req.call.headers?.["If-None-Match"] === mark ? reply(304, undefined, { headers }) : reply(200, body, { headers });
}

async function output(req: Req, api: JobsApi) {
  const { jobs } = api;
  const { limits } = jobs;
  const deviceId = req.params["deviceId"]!;
  const jobId = req.params["jobId"]!;
  const kept = () => jobs.kept(deviceId, jobId, req.at);
  const known = jobs.find(deviceId, jobId) ?? kept()?.job ?? null;
  // A start can have been accepted a moment ago, or its answer was lost: a computer hears it from the device itself.
  if (known === null && !(isLaptop(req) && isJobId(jobId) && jobs.host.device(deviceId) !== null)) notFound("no such job");
  const as = known === null ? "owner" : asker(req, jobs, known);
  const which = (["tail", "from", "find"] as const).filter((k) => req.query[k] !== undefined);
  if (which.length !== 1) throw invalid("tail", "one_of_tail_from_find");
  const what =
    which[0] === "find" ? { find: str(req.query, "find", { max: limits.findMaxChars }) }
    : which[0] === "from" ? { from: queryInt(req.query, "from", { min: 0 }) ?? 0 }
    : { tail: queryInt(req.query, "tail", { min: 1, max: limits.readMaxBytes }) ?? limits.readMaxBytes };
  const waitMs = queryInt(req.query, "waitMs", { min: 0, max: limits.waitMaxMs }) ?? 0;
  const ask = { type: "job.read", for: as, ...what, ...(waitMs > 0 && { waitMs }) } as const;
  const headers: [string, string][] = [["Cache-Control", "no-store"]];
  if (isLaptop(req) && req.query["ask"] !== undefined) { // a computer checks the answer itself
    const body = await askDevice(api, deviceId, { ...ask, jobId, ask: askOf(req.query) }, limits.answerMs + waitMs).then(
      (r): SignedAnswer => ({ answer: answerOf(r) }),
      (err: unknown): SignedAnswer => {
        const end = err instanceof FilesError && err.code !== "forbidden" && err.code !== "rate_limited" ? jobs.keptSigned(deviceId, jobId, req.at) : null;
        if (end === null) throw err;
        return { kept: end };
      },
    );
    return reply(200, body, { headers });
  }
  let body: JobOutputResponse | null;
  try {
    const said = await question(api, { deviceId, jobId, known }, ask, limits.answerMs + waitMs);
    body = takeOutput(said.result, said.job, limits.readMaxBytes);
  } catch (err) {
    // A device with too many open questions is there: whoever waits a moment gets the output itself.
    body = err instanceof FilesError && err.code !== "forbidden" && err.code !== "rate_limited" ? kept() : null;
    if (body === null) throw err;
  }
  return reply(200, body, { headers });
}

async function stop(req: Req, api: JobsApi) {
  const { jobs } = api;
  const { limits, host } = jobs;
  const p = req.principal!;
  const { signed, ask } = orderOf(req);
  const { deviceId, jobId } = req.params as { deviceId: DeviceId; jobId: JobId };
  // The device closes an id that it does not know, so that a start with it that comes late does nothing (jobs.md §15.5).
  if (!isJobId(jobId) || host.device(deviceId) === null) notFound("no such job");
  const sessionId = jobs.find(deviceId, jobId)?.sessionId;
  if (sessionId !== undefined && deviceId !== p.id && !host.homes(p.id, sessionId)) forbid("a computer stops no job of a session that has another home");
  // The device answers when the job has ended, and a job may take its time for that.
  const result = await askDevice(api, deviceId, { type: "job.stop", jobId, signed, ask }, limits.stopMs + limits.answerMs);
  return reply(200, { answer: answerOf(result) } satisfies SignedAnswer);
}

export function jobRoutes(of: (req: Req) => JobsApi): Route[] {
  const to = (handler: (req: Req, api: JobsApi) => ReturnType<Route["handler"]>) => (req: Req) => handler(req, of(req));
  return [
    route("GET", "/v1/jobs", ["laptop", "machine", "web", "admin"], to(list)),
    route("GET", "/v1/devices/{deviceId}/jobs/{jobId}/output", ["laptop", "machine", "web"], to(output)),
    route("POST", "/v1/devices/{deviceId}/jobs/{jobId}/stop", ["laptop"], to(stop)), // nobody else has a key that signs one
  ];
}
