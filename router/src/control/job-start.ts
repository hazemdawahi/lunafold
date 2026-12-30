// The start of a command on another device of the owner (contracts/jobs.md §13, files-api.md §12.2): checked here, asked once
// on the open connection, and answered with the device's own word. The command and `git` stand in no table, no log and no text
// of an error. What the router refuses by itself is an error, so that nobody takes it for the device's answer.
import {
  DEFAULTS,
  JOB_NOTES,
  JOB_START_WHYS,
  JOB_WAITS,
  PROJECT_DEFAULTS,
  type JobGitAuthor,
  type JobStartRequest,
  type JobStartResult,
  type JsonObject,
} from "../../../contracts/ts/src/index.ts";
import { FilesError, validatePath } from "../../../contracts/ts/src/files-service.ts";
import { toFilesError } from "../lib/http.ts";
import { isRecord, utf8Bytes } from "../lib/json.ts";
import type { App } from "./app.ts";
import type { StoredDevice } from "./devices.ts";
import { bodyOf, int, invalid, notFound, optStr, reply, route, str, type Req, type Route } from "./http.ts";
import { waitsForYes } from "./whole-folder.ts";
import type { OutMsg } from "./hub.ts";

const JOB_ID = /^job_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
const SPACE_ID = /^spc_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
/** No control character but tab and line feed. */
const COMMAND = /^[^\u0000-\u0008\u000b-\u001f\u007f]*$/;
const AGENT_MAX_CHARS = 64;

/** Go contract.GitAuthor.Valid: both on one line each. One that breaks this refuses nothing. */
function gitOf(v: unknown): JobGitAuthor | undefined {
  if (!isRecord(v)) return undefined;
  const { name, email } = v;
  const good = (s: unknown): s is string => typeof s === "string" && s !== "" && utf8Bytes(s) <= PROJECT_DEFAULTS.gitAuthorMaxBytes && !/[\u0000-\u001f\u007f]/.test(s);
  return good(name) && good(email) ? { name, email } : undefined;
}

/** The big databases that a program on the computer has open. A name that breaks the rules is left out, and refuses nothing. */
function openOnes(v: unknown): string[] {
  const good = (p: unknown): p is string => {
    try {
      if (typeof p === "string") validatePath(p, false);
      return typeof p === "string";
    } catch {
      return false;
    }
  };
  return Array.isArray(v) ? v.slice(0, DEFAULTS.pendingPathsMax).filter(good) : [];
}

function takeStart(b: Record<string, unknown>): JobStartRequest {
  const cwd = b["cwd"];
  try {
    if (typeof cwd !== "string") throw invalid("cwd", "type");
    validatePath(cwd, true);
  } catch {
    throw invalid("cwd", "path"); // without the path
  }
  const { withoutEnv, live } = b;
  if (withoutEnv !== undefined && withoutEnv !== true) throw invalid("withoutEnv", "value");
  if (live !== undefined && live !== true) throw invalid("live", "value");
  const agent = optStr(b, "agent", { max: AGENT_MAX_CHARS });
  const git = gitOf(b["git"]);
  const databases = openOnes(b["databases"]);
  return {
    spaceId: str(b, "spaceId", { pattern: SPACE_ID }),
    cwd,
    command: str(b, "command", { max: DEFAULTS.runCommandMaxChars, pattern: COMMAND }),
    seq: int(b, "seq", { min: 0 }),
    ...(agent !== undefined && { agent }),
    ...(withoutEnv && { withoutEnv }),
    ...(live && { live }),
    ...(git !== undefined && { git }),
    ...(databases.length > 0 && { databases }),
  };
}

/** The device's answer with only the words that the contract names; null when it is none. */
function takeResult(said: Record<string, unknown>, asked: string): JobStartResult | null {
  const { state, jobId, startedAt } = said;
  const waits = JOB_WAITS.find((w) => w === said["waits"]);
  if (typeof jobId !== "string" || !JOB_ID.test(jobId)) return null;
  if (state === "refused") {
    const why = JOB_START_WHYS.find((w) => w === said["why"]);
    if (why === undefined || (why !== "same" && jobId !== asked)) return null;
    return { state, why, jobId, ...(why === "same" && waits !== undefined && { waits }) };
  }
  if (jobId !== asked || !Number.isSafeInteger(startedAt) || (startedAt as number) < 0) return null;
  const list: unknown = said["notes"];
  const notes = Array.isArray(list) ? JOB_NOTES.filter((n) => list.includes(n)) : [];
  const more = { ...(notes.length > 0 && { notes }), startedAt: startedAt as number };
  if (state === "runs") return { state, jobId, ...more };
  if (state !== "waits" || waits === undefined) return null;
  return { state, jobId, waits, ...(said["canClose"] === true && { canClose: true as const }), ...more };
}

/** Why the device cannot be asked now, and since when; null: it can. */
function away(app: App, d: StoredDevice, at: number): JsonObject | null {
  const heard = d.closedAt ?? Math.max(d.lastSeenAt ?? 0, ...app.hub.deviceSockets(d.deviceId).map((ws) => app.hub.lastSeen(ws)));
  const since = heard > 0 ? { since: heard } : {};
  if (d.kind === "machine") {
    if (!app.orders.mayGrant(d.deviceId)) {
      const power = app.orders.view(d.deviceId);
      if (power?.state === "off" || power?.state === "stopping") return { reason: power.state, since: power.since };
      return { reason: "offline", ...since }; // it starts, and says `hello` when it is there
    }
    const state = app.devices.machine()?.deviceId === d.deviceId ? app.machine.state(at) : null;
    if (state === "draining" || state === "stopping") return { reason: "stopping" };
    if (state === "stopped" && !app.hub.connected(d.deviceId)) return { reason: "off", ...since };
  } else if (!d.awake) return { reason: "asleep", ...since };
  // Neither a line that closed a moment ago nor one on which nobody is heard any more brings a question to the device.
  return d.closedAt === null && app.hub.online(d.deviceId, null, at) ? null : { reason: "offline", ...since };
}

/** Checks the start and writes what it needs. What this throws is certain: nobody was asked, so nothing begins anywhere. */
function prepare(req: Req): { deviceId: string; jobId: string; msg: OutMsg } {
  const { app, at } = req;
  app.quota.check(at);
  const { jobId, deviceId } = req.params as { jobId: string; deviceId: string };
  if (!JOB_ID.test(jobId)) throw invalid("jobId", "format");
  const { git, agent, databases = [], ...ask } = takeStart(bodyOf(req));
  const { spaceId, cwd } = ask;
  const by = req.principal!.id;
  if (deviceId === by) throw invalid("deviceId", "itself");
  const d = app.devices.get(deviceId);
  if (d === null || d.revokedAt !== null) return notFound("no such device");
  if (app.files.nsRow(spaceId)?.kind !== "space" || (d.kind === "laptop" && d.paths?.spaces?.[spaceId] === undefined)) {
    throw new FilesError("invalid_state", "the device does not have this workspace", { state: "no_space" });
  }
  if (waitsForYes(d)) throw new FilesError("machine_unavailable", "the server waits for the person's yes to the whole folder", { deviceId, reason: "waits_for_yes", ...(d.address !== undefined && { address: d.address }) });
  const gone = away(app, d, at);
  if (gone !== null) throw new FilesError("machine_unavailable", "the device is not there now", { deviceId, ...gone });
  if (!d.capabilities.includes("job_start")) {
    throw new FilesError("not_supported", "the device cannot run commands for other computers", { capability: "job_start", reason: d.os === "windows" ? "windows" : "update" });
  }
  app.keep.check(spaceId, [{ path: cwd, recursive: false }], at);
  app.run(() => app.data.startOn(d, by, spaceId, cwd, at, jobId, databases));
  app.keep.asked({ deviceId, jobId, spaceId, cwd, at });
  // No agent's name: what counts for every agent are the server's own items, its values and its packages.
  const trust = d.kind === "machine" ? app.sessions.trust.grant(spaceId, cwd, "", "machine") : undefined;
  const msg = {
    type: "job.start",
    jobId,
    ...ask,
    ...(d.kind === "machine" && git !== undefined && { git }),
    from: { deviceId: by, ...(agent !== undefined && { agent }) },
    ...(trust !== undefined && { trust }),
  };
  return { deviceId, jobId, msg };
}

async function start(req: Req) {
  const { app } = req;
  let to: ReturnType<typeof prepare>;
  try {
    to = prepare(req);
  } catch (err) {
    const e = toFilesError(err);
    throw new FilesError(e.code, e.message, { ...e.details, asked: false });
  }
  const { deviceId, jobId, msg } = to;
  // Whatever the device refused with an `error`, its code would read as a word of the router (files-api.md §12.2).
  const said = await app.ask.ask(deviceId, msg, DEFAULTS.runAskMs, true).then((r) => takeResult(r, jobId), () => null);
  if (said === null) throw new FilesError("unavailable", "the device does not answer");
  // With `same` and `over` the device has a job of this project. On a day without rows the device's word still goes out.
  const taken = said.state !== "refused" || said.why === "same" || said.why === "over";
  app.db.note(() => app.run(() => app.data.startSaid(jobId, taken)));
  if (said.state === "refused") app.keep.refused(jobId);
  return reply(200, said);
}

export const jobStartRoutes = (): Route[] => [{ ...route("PUT", "/v1/devices/{deviceId}/jobs/{jobId}", ["laptop"], start), ownDay: true }];
