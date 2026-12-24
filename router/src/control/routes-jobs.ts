// The routes of jobs (D-852, D-853): the list, an output as its machine gives it right now, and Stop. An output is passed
// on and stands in no table and no log. Not switched on: no list of routes has these yet.
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { now } from "../lib/clock.ts";
import { isRecord, utf8Bytes } from "../lib/json.ts";
import type { Ask } from "./ask.ts";
import { forbid, invalid, isDevice, notFound, queryInt, reply, route, str, type Req, type Route } from "./http.ts";
import { takeJob, type JobOutput, type Jobs, type JobView } from "./jobs.ts";

export interface JobsApi {
  jobs: Jobs;
  ask: Ask;
}

const unavailable = (): FilesError => new FilesError("unavailable", "the device does not answer");
const isMachine = (req: Req): boolean => isDevice(req.principal) && req.principal.deviceKind === "machine";

/** For whom the device is asked: a machine speaks for the session that it holds, everybody else for the owner. */
function asker(req: Req, { host }: Jobs, job: JobView): string {
  if (!isMachine(req)) return "owner";
  if (!host.holdsNow(req.principal!.id, job.sessionId)) forbid("a machine reaches only the jobs of the sessions it holds");
  return job.sessionId;
}

/** Asks the job's device once. The result, and the job in it with only what is right. */
async function question({ jobs, ask }: JobsApi, job: JobView, msg: { type: "job.read" | "job.stop" } & Record<string, unknown>, ms: number): Promise<{ result: Record<string, unknown>; job: JobView }> {
  const { jobId, deviceId } = job;
  const device = jobs.host.device(deviceId);
  if (device === null) throw unavailable();
  if (!device.capabilities.includes("jobs")) throw new FilesError("not_supported", "this device needs a newer version of Lunafold for this");
  const result = await ask.ask(deviceId, { ...msg, jobId }, ms, msg.type === "job.stop"); // readers that wait never hold up a Stop
  const said = takeJob(result["job"], jobs.limits.nameMaxChars);
  if (said === null || said.jobId !== jobId || said.sessionId !== job.sessionId) throw unavailable();
  return { result, job: { ...said, deviceId, asOf: now(), ...(said.endedAt !== null && job.endHeardAt !== undefined && { endHeardAt: job.endHeardAt }) } };
}

const isPart = (v: Record<string, unknown>): v is { from: number; to: number } =>
  Number.isSafeInteger(v["from"]) && Number.isSafeInteger(v["to"]) && (v["from"] as number) >= 0 && (v["from"] as number) <= (v["to"] as number);

/** The device reads at most `maxBytes`. Its text can be longer: `[redacted]` stands for a shorter value too. */
function takeOutput(result: Record<string, unknown>, job: JobView, maxBytes: number): JobOutput {
  const { size, text, gone } = result;
  if (!isPart(result) || !Number.isSafeInteger(size) || (size as number) < result.to || typeof text !== "string" || utf8Bytes(text) > 2 * maxBytes) throw unavailable();
  return { job, from: result.from, to: result.to, size: size as number, text, ...(isRecord(gone) && isPart(gone) && { gone: { from: gone.from, to: gone.to } }) };
}

function list(req: Req, { jobs }: JobsApi) {
  const { sessionId, deviceId } = req.query;
  const all = jobs.view({ ...(sessionId !== undefined && { sessionId }), ...(deviceId !== undefined && { deviceId }) });
  return reply(200, { jobs: isMachine(req) ? all.filter((j) => jobs.host.holdsNow(req.principal!.id, j.sessionId)) : all });
}

async function output(req: Req, api: JobsApi) {
  const { jobs } = api;
  const { limits } = jobs;
  const deviceId = req.params["deviceId"]!;
  const jobId = req.params["jobId"]!;
  const kept = () => jobs.kept(deviceId, jobId, req.at);
  const job = jobs.find(deviceId, jobId) ?? kept()?.job ?? notFound("no such job");
  const as = asker(req, jobs, job);
  const which = (["tail", "from", "find"] as const).filter((k) => req.query[k] !== undefined);
  if (which.length !== 1) throw invalid("tail", "one_of_tail_from_find");
  const what =
    which[0] === "find" ? { find: str(req.query, "find", { max: limits.findMaxChars }) }
    : which[0] === "from" ? { from: queryInt(req.query, "from", { min: 0 }) ?? 0 }
    : { tail: queryInt(req.query, "tail", { min: 1, max: limits.readMaxBytes }) ?? limits.readMaxBytes };
  const waitMs = queryInt(req.query, "waitMs", { min: 0, max: limits.waitMaxMs }) ?? 0;
  let body: JobOutput | null;
  try {
    const said = await question(api, job, { type: "job.read", for: as, ...what, ...(waitMs > 0 && { waitMs }) }, limits.answerMs + waitMs);
    body = takeOutput(said.result, said.job, limits.readMaxBytes);
  } catch (err) {
    body = err instanceof FilesError && err.code !== "forbidden" ? kept() : null;
    if (body === null) throw err;
  }
  return reply(200, body, { headers: [["Cache-Control", "no-store"]] });
}

async function stop(req: Req, api: JobsApi) {
  const { jobs } = api;
  const p = req.principal;
  const job = jobs.find(req.params["deviceId"]!, req.params["jobId"]!) ?? notFound("no such job");
  const as = asker(req, jobs, job);
  if (isDevice(p) && p.deviceKind === "laptop" && job.deviceId !== p.id && !jobs.host.homes(p.id, job.sessionId)) forbid("a computer stops its own jobs and those of its sessions");
  const said = await question(api, job, { type: "job.stop", for: as }, jobs.limits.answerMs);
  return reply(200, { job: said.job });
}

export function jobRoutes(of: (req: Req) => JobsApi): Route[] {
  const to = (handler: (req: Req, api: JobsApi) => ReturnType<Route["handler"]>) => (req: Req) => handler(req, of(req));
  return [
    route("GET", "/v1/jobs", ["laptop", "machine", "web", "admin"], to(list)),
    route("GET", "/v1/devices/{deviceId}/jobs/{jobId}/output", ["laptop", "machine", "web"], to(output)),
    route("POST", "/v1/devices/{deviceId}/jobs/{jobId}/stop", ["laptop", "machine", "web", "admin"], to(stop)),
  ];
}
