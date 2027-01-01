// Jobs through the real hub (jobs.md §10, §12, §15): real sockets, routes and pages, with two computers and a server that keep
// jobs. The devices say and do only what a test tells them, under a fake clock, and a phone that gets pushes hears nothing.
import { evictDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import jobsSchema from "../../contracts/schema/jobs.json";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { base64url, randomBytes } from "../src/lib/crypto.ts";
import { call, device, fails, ok, received, sleep, stepUp, viewer, type Json, type Peer, type Who } from "./helpers/client.ts";
import { joinComputer } from "./helpers/join.ts";
import { answer, newAsk, order, said, signed } from "./helpers/orders.ts";
import { inApp, MIN, PushBed } from "./helpers/push.ts";
import { setVars } from "./helpers/release-hub.ts";
import { expectFits } from "./helpers/schema.ts";

const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
const bed = new PushBed();
const id = (n: number) => `job_01m9zkxhfgt1v2w3x4y5z6${String(n).padStart(4, "0")}`;
const TRAIN = id(1);
const TESTS = id(2);
const JOBS = { capabilities: ["jobs"] };

type Name = "mac" | "pc" | "server";
/** Each device: its id, its token, and its connection. */
const at: Record<Name, { id: string; token: string; peer: Peer }> = {} as never;
let web: Who;
let page: Peer;
let pushes = 0;

const job = (over: Json = {}): Json => ({ jobId: TRAIN, spaceId: bed.dep.space.spaceId, cwd: "search-model", startedAt: bed.clock.t, endedAt: null, name: "python train.py", ...over });
const status = (jobs?: unknown): Json => ({ type: "device.status", status: { sync: { state: "idle", namespaces: [], guards: [] }, agents: [], diskFreeBytes: null, uptimeS: 1, warnings: [], ...(jobs === undefined ? {} : { jobs }) } });

/** The time goes on for `ms`, and each alarm of the hub that is due by then comes. */
async function goesOn(ms: number): Promise<void> {
  const until = bed.clock.t + ms;
  for (;;) {
    const due = await inApp((_app, state) => state.storage.getAlarm());
    if (due === null || due > until) break;
    bed.clock.t = Math.max(bed.clock.t, due);
    await bed.fire();
  }
  bed.clock.t = until;
}

/** The device's next status, `after` its last one; the hub has it when this is over. */
async function says(who: Name, jobs?: unknown, after: number = DEFAULTS.deviceStatusMinIntervalMs): Promise<void> {
  bed.clock.t += after;
  at[who].peer.send(status(jobs));
  await received(at[who].peer, "none");
}

async function connect(who: Name, extra: Json = JOBS): Promise<Peer> {
  const peer = (await device(at[who].token, who === "server" ? "machine" : "laptop", extra)).peer;
  return (at[who].peer = peer);
}

/** The connection ends, and the hub has seen it. */
async function leave(who: Name): Promise<void> {
  at[who].peer.close();
  for (let i = 0; await inApp((app) => app.hub.connected(at[who].id)); i++) {
    if (i > 2000) throw new Error("the hub still has the connection");
    await sleep(5);
  }
}

const list = async (who: Who = web, query = ""): Promise<Json[]> => {
  const body = await ok(call("GET", `/v1/jobs${query}`, who));
  expectFits(body, "JobsResponse", "jobs.json");
  return body.jobs;
};
/** The jobs of `GET /v1/status`; undefined when the field is not there. */
const shown = async (): Promise<Json[] | undefined> => (await ok(call("GET", "/v1/status", web))).jobs;
const presence = async (who: Name): Promise<string> => (await ok(call("GET", "/v1/status", web))).devices.find((d: Json) => d.deviceId === at[who].id).presence;
/** `Device.asleep` of a device, as its owner's Mac reads it. */
const asleep = async (deviceId: string): Promise<true | undefined> => (await ok(call("GET", "/v1/devices", token("mac")))).devices.find((d: Json) => d.deviceId === deviceId).asleep;
const path = (who: Name, jobId = TRAIN) => `/v1/devices/${at[who].id}/jobs/${jobId}`;
const read = (who: Name, by: Who, jobId = TRAIN, query = "tail=100") => call("GET", `${path(who, jobId)}/output?${query}`, by);
/** Stop, with the text that this caller would sign if it had a key. */
const stop = (who: Name, by: Who, jobId = TRAIN) =>
  call("POST", `${path(who, jobId)}/stop`, by, order(at["token" in by && by.token === at.pc.token ? "pc" : "mac"].id, at[who].id, jobId, bed.clock.t));
const token = (who: Name): Who => ({ token: at[who].token });

/** The device answers the next Stop with what it signs; the question. */
async function ends(who: Name, result: Json): Promise<Json> {
  const { v: _, ts: __, id: replyTo, ...q } = await at[who].peer.next("job.stop", 20_000);
  at[who].peer.send({ type: "ack", replyTo, result: answer(at[who].id, q, "stop", bed.clock.t, result) });
  return q;
}
/** The device answers its next question of this type; the question. */
async function answers(who: Name, type: "job.read" | "job.stop" | "state.compare", result: Json): Promise<Json> {
  const q = await at[who].peer.next(type, 20_000);
  at[who].peer.send({ type: "ack", replyTo: q.id, result });
  const { v: _, ts: __, id: ___, ...said } = q;
  return said;
}
async function refuses(who: Name, code: string): Promise<void> {
  const q = await at[who].peer.next("job.read", 20_000);
  at[who].peer.send({ type: "error", replyTo: q.id, code, message: "x", retryable: false });
}
/** The computer asked the device for a command in the workspace, as its `PUT` notes it (jobs.md §13.2). */
const asked = (who: Name, by: string) =>
  inApp((app) => app.run(() => app.data.startOn(app.devices.get(at[who].id)!, by, bed.dep.space.spaceId, "search-model", bed.clock.t, TESTS)));
const nobodyAsked = async (who: Name) => expect([...(await received(at[who].peer, "job.read")), ...(await received(at[who].peer, "job.stop"))]).toEqual([]);

beforeAll(async () => {
  await bed.open();
  web = { cookie: bed.web.cookie };
  const pc = await joinComputer(bed.web, "My-PC");
  web = { cookie: bed.web.cookie };
  at.mac = { id: bed.dep.laptop.device.deviceId, token: bed.dep.laptop.token, peer: bed.laptop };
  at.pc = { id: pc.device.deviceId, token: pc.token, peer: null as never };
  at.server = { id: bed.dep.machine.device.deviceId, token: bed.dep.machine.token, peer: null as never };
  await bed.alarm(); // what the new devices themselves had to say
});

afterAll(() => bed.close());

beforeEach(async () => {
  await inApp((app) => app.run(() => ["job_list", "job_end"].forEach((t) => app.db.run(`DELETE FROM ${t}`))));
  for (const who of ["mac", "pc", "server"] as const) await connect(who);
  bed.laptop = at.mac.peer;
  (page as Peer | undefined)?.close();
  page = (await viewer(bed.web.cookie, ["status"])).peer;
  await received(page, "status.changed");
  pushes = bed.push.got.length;
});

describe("two jobs at once, one on a computer and one on a server", () => {
  it.each([["in one project", "search-model"], ["in two projects", "shop"]])("%s: each has its own news, its own Stop and its own end", async (_name, cwd) => {
    const from = { deviceId: at.mac.id, agent: "claude-code" };
    for (const who of ["pc", "server"] as const) await asked(who, at.mac.id);
    const train = job({ from, notes: ["sleeps"] });
    const tests = job({ jobId: TESTS, cwd, name: "npm test", startedAt: train.startedAt - 1, from });
    await Promise.all([says("pc", [train]), says("server", [tests])]);
    const both = [{ ...train, deviceId: at.pc.id }, { ...tests, deviceId: at.server.id }].map((j) => ({ ...j, asOf: expect.any(Number) }));
    expect(await list()).toEqual(both);
    expect(await list(token("mac"))).toEqual(both);
    expect(await shown()).toEqual(both);

    // The news of one leaves the other as it is, also when both come in the same moment.
    await Promise.all([says("pc", [{ ...train, done: 3, total: 10 }]), says("server", [{ ...tests, done: 12, total: 30, tests: true }])]);
    expect(await list()).toMatchObject([{ jobId: TRAIN, deviceId: at.pc.id, done: 3, total: 10 }, { jobId: TESTS, deviceId: at.server.id, done: 12, total: 30, tests: true }]);

    // A Stop of the tests reaches the server alone.
    const stopped = { ...tests, endedAt: bed.clock.t, stoppedBy: "owner" };
    const got = stop("server", token("mac"), TESTS);
    const q = await ends("server", { job: stopped });
    expect(Object.keys(q).sort()).toEqual(["ask", "jobId", "signed", "type"]);
    expect([q.jobId, JSON.parse(q.signed.text)]).toEqual([TESTS, expect.objectContaining({ job: TESTS, to: at.server.id })]);
    expect(said(await ok(got)).result.job).toEqual(stopped); // as the server signed it
    await says("server", [stopped]);
    await nobodyAsked("pc");
    expect(await list()).toMatchObject([{ jobId: TRAIN, endedAt: null, done: 3 }, { jobId: TESTS, stoppedBy: "owner" }]);

    // The training fails, and the other one stays as it ended.
    await says("pc", [{ ...train, endedAt: bed.clock.t, failed: true }]);
    expect(await list()).toMatchObject([{ jobId: TRAIN, deviceId: at.pc.id, failed: true }, { jobId: TESTS, deviceId: at.server.id, stoppedBy: "owner" }]);
    expect((await list())[1]).not.toHaveProperty("failed");
  });

  it("one ends while the other runs on, and while the machine of the other is away", async () => {
    await says("pc", [job()]);
    await says("server", [job({ jobId: TESTS, startedAt: bed.clock.t - 1 })]);
    await leave("pc");
    await says("server", [job({ jobId: TESTS, endedAt: bed.clock.t })]);
    expect(await list()).toMatchObject([{ jobId: TRAIN, deviceId: at.pc.id, endedAt: null, silent: true }, { jobId: TESTS, deviceId: at.server.id, endedAt: expect.any(Number) }]);
    expect((await list())[1]).not.toHaveProperty("silent");
  });

  it("run on and end while the computer that asked for them sleeps, and it reads both when it wakes", async () => {
    const from = { deviceId: at.mac.id, agent: "claude-code" };
    const train = job({ from, startedAt: bed.clock.t + 1 });
    const tests = job({ jobId: TESTS, cwd: "shop", name: "npm test", from });
    await Promise.all([says("pc", [train]), says("server", [tests])]);
    await at.mac.peer.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
    await leave("mac");
    await evictDurableObject(env.CONTROL.getByName("control"));

    await Promise.all([says("pc", [{ ...train, done: 3, total: 10 }]), says("server", [{ ...tests, done: 12, total: 30, tests: true }])]);
    const onPc = { jobId: TRAIN, deviceId: at.pc.id, from };
    const onServer = { jobId: TESTS, deviceId: at.server.id, from };
    expect(await shown()).toMatchObject([{ ...onPc, endedAt: null, done: 3, total: 10 }, { ...onServer, endedAt: null, done: 12, total: 30 }]);

    /** The end as its device tells it: its last words, then the list with it. */
    const over = async (who: "pc" | "server", last: Json, text: string) => {
      expect((await at[who].peer.request({ type: "job.ended", jobId: last.jobId, from: 0, size: text.length, text })).type).toBe("ack");
      await says(who, [last]);
    };
    await Promise.all([over("pc", { ...train, endedAt: bed.clock.t, done: 10, total: 10 }, "saved model.pt"), over("server", { ...tests, endedAt: bed.clock.t, failed: true }, "1 failed, 29 passed")]);
    // Both machines go too, before the laptop is opened.
    await Promise.all([leave("pc"), leave("server")]);
    await connect("mac");
    expect(await list(token("mac"))).toMatchObject([{ ...onServer, endedAt: expect.any(Number), failed: true }, { ...onPc, endedAt: expect.any(Number) }]);
    expect(await ok(read("pc", token("mac")))).toMatchObject({ text: "saved model.pt", kept: true, job: onPc });
    expect(await ok(read("server", token("mac"), TESTS))).toMatchObject({ text: "1 failed, 29 passed", kept: true, job: { ...onServer, failed: true } });
  });

  it("a device that names the job of the other gets nothing for it, and may not end it", async () => {
    await says("pc", [job()]);
    await says("server", [job({ endedAt: bed.clock.t, failed: true }), job({ jobId: TESTS })]);
    expect((await at.server.peer.request({ type: "job.ended", jobId: TRAIN, from: 0, size: 4, text: "mine" })).type).toBe("ack");
    expect((await list()).map((j) => [j.jobId, j.deviceId, j.endedAt]).sort()).toEqual([[TRAIN, at.pc.id, null], [TESTS, at.server.id, null]]);
    expect(await inApp((app) => app.db.all("SELECT * FROM job_end"))).toEqual([]);
  });
});

describe("the list of a device", () => {
  it("reaches the pages by itself, fits the contract, and is not there while no device has a job", async () => {
    await says("server", []);
    expect(await shown()).toBeUndefined();
    await received(page, "status.changed");
    await asked("server", at.mac.id);
    const j = job({ waits: "env", notes: ["env"], from: { deviceId: at.mac.id } });
    await says("server", [j]);
    const pushed = (await received(page, "status.changed")).at(-1)!.status;
    expect(pushed.jobs).toEqual([{ ...j, deviceId: at.server.id, asOf: expect.any(Number) }]);
    for (const one of pushed.jobs) expectFits(one, "JobView", "jobs.json");
    await says("server", [j]);
    expect(await received(page, "status.changed")).toEqual([]); // the same again is no news
  });

  it("is taken at once when it says something new, and the same again changes nothing", async () => {
    const j = job();
    await says("server", [j]);
    const before = bed.clock.t;
    const failed = { ...j, endedAt: before, failed: true };
    await says("server", [failed], 1);
    expect(await list()).toMatchObject([{ jobId: TRAIN, failed: true, endHeardAt: before + 1 }]);
    await says("server", [failed], 1);
    expect((await inApp((app) => app.devices.get(at.server.id)))!.lastSeenAt).toBe(before + 2); // each one counts (D-683)
    expect(await inApp((app) => app.db.one<{ at: number }>("SELECT json_extract(data, '$.at') AS at FROM job_list"))).toEqual({ at: before + 1 });
    await evictDurableObject(env.CONTROL.getByName("control"));
    expect(await list()).toMatchObject([{ jobId: TRAIN, failed: true, endHeardAt: before + 1 }]);
  });

  it("of 60 jobs has the first 50", async () => {
    await says("pc", Array.from({ length: 60 }, (_, n) => job({ jobId: id(100 + n), startedAt: bed.clock.t - n })));
    expect((await list()).map((j) => j.jobId)).toEqual(Array.from({ length: DEFAULTS.jobsReportMax }, (_, n) => id(100 + n)));
  });

  it("is not looked at when the device does not say that it keeps jobs, and that one is asked for nothing", async () => {
    await connect("pc", {});
    await says("pc", [job()]);
    expect(await list()).toEqual([]);
    expect(await at.pc.peer.request({ type: "job.ended", jobId: TRAIN, from: 0, size: 0, text: "" })).toMatchObject({ type: "error", code: "forbidden" });
    await fails(read("pc", token("mac")), 501, "not_supported");
    await nobodyAsked("pc");
  });

  it("stays when its device sleeps, is away or has just begun again, and says since when", async () => {
    await says("pc", [job()]);
    expect((await at.pc.peer.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 })).type).toBe("ack");
    expect([await presence("pc"), (await list())[0]!.endedAt]).toEqual(["sleeping", null]);
    await leave("pc");
    const closedAt = bed.clock.t;
    bed.clock.t += 10 * MIN;
    await evictDurableObject(env.CONTROL.getByName("control"));
    expect([await presence("pc"), await list()]).toEqual(["offline", [{ ...job({ startedAt: expect.any(Number) }), deviceId: at.pc.id, asOf: closedAt, silent: true }]]);
    await connect("pc");
    await says("pc"); // it has not read its jobs yet
    expect(await list()).toMatchObject([{ jobId: TRAIN, silent: true, asOf: closedAt }]);
    await says("pc", [job()]);
    expect((await list())[0]).not.toHaveProperty("silent");
    await says("pc", []);
    expect(await list()).toEqual([]);
  });

  it("goes with its device when that is removed, and the ends that were kept stay", async () => {
    const more = await joinComputer(bed.web, "Old-PC");
    web = { cookie: bed.web.cookie };
    const peer = (await device(more.token, "laptop", JOBS)).peer;
    peer.send(status([job({ endedAt: bed.clock.t, failed: true })]));
    expect((await peer.request({ type: "job.ended", jobId: TRAIN, from: 0, size: 4, text: "last" })).type).toBe("ack");
    // The job that it asked another machine for stays, and says who asked.
    await asked("server", more.device.deviceId);
    const start = job({ jobId: TESTS, from: { deviceId: more.device.deviceId, agent: "codex" } });
    await says("server", [start]);
    await peer.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
    expect([(await list()).length, await asleep(more.device.deviceId)]).toEqual([2, true]);
    await ok(call("DELETE", `/v1/devices/${more.device.deviceId}`, web), 204);
    await says("server", [{ ...start, done: 1, total: 2 }]);
    expect(await list()).toMatchObject([{ jobId: TESTS, done: 1, from: start.from }]);
    expect(await asleep(more.device.deviceId)).toBeUndefined();
    await says("server", []);
    expect(await shown()).toBeUndefined();
    const body = await ok(call("GET", `/v1/devices/${more.device.deviceId}/jobs/${TRAIN}/output?tail=9`, web));
    expect(body).toMatchObject({ text: "last", kept: true });
    await fails(call("POST", `/v1/devices/${more.device.deviceId}/jobs/${TRAIN}/stop`, token("mac"), order(at.mac.id, more.device.deviceId, TRAIN, bed.clock.t)), 404, "not_found");
  });
});

describe("the mark of the list", () => {
  const STEP = DEFAULTS.deviceReportSaveIntervalMs;
  const ask = (mark?: string, who: Who = token("mac")) => call("GET", "/v1/jobs", who, undefined, mark === undefined ? {} : { "If-None-Match": mark });
  /** The list as one gets it who has the one of `mark`; null when that is still the newest. */
  async function after(mark?: string, who?: Who): Promise<{ mark: string; jobs: Json[] | null }> {
    const res = await ask(mark, who);
    const text = await res.text();
    if (res.status === 304) {
      expect([text, res.headers.get("ETag")]).toEqual(["", mark]);
      return { mark: mark!, jobs: null };
    }
    expect(res.status).toBe(200);
    return { mark: res.headers.get("ETag")!, jobs: (JSON.parse(text) as Json).jobs };
  }

  it("tells of a change of each field that a job has, and of nothing else", async () => {
    await asked("pc", at.mac.id);
    await asked("server", at.mac.id);
    const s = await bed.session({ peer: at.mac.peer });
    bed.clock.t = (Math.floor(bed.clock.t / STEP) + 1) * STEP; // all that is said below falls into one step of the time
    const [t, from] = [bed.clock.t, { deviceId: at.mac.id }];
    const runs = job({ startedAt: t - HOUR });
    const over = { ...runs, endedAt: t };
    const steps: [who: Name, jobs: Json[]][] = [
      ["pc", [{ ...runs, waits: "files" }]],
      ["pc", [{ ...runs, waits: "data" }]],
      ["pc", [{ ...runs, waits: "data", canClose: true }]],
      ["pc", [runs]],
      ["pc", [{ ...runs, from }]],
      ["pc", [{ ...runs, notes: ["sleeps"] }]],
      ["pc", [{ ...runs, notes: ["sleeps", "changes"] }]],
      ["pc", [{ ...runs, name: "python other.py" }]],
      ["pc", [{ ...runs, cwd: "shop" }]],
      ["pc", [{ ...runs, spaceId: `spc_${"0".repeat(26)}` }]],
      ["pc", [{ ...runs, startedAt: t - HOUR + 1 }]],
      ["pc", [{ ...runs, done: 1, total: 9 }]],
      ["pc", [{ ...runs, done: 2, total: 9 }]],
      ["pc", [{ ...runs, done: 2, total: 10 }]],
      ["pc", [{ ...runs, done: 2, total: 10, tests: true }]],
      ["pc", [{ ...runs, quietSince: t - 5 }]],
      ["pc", [{ ...runs, stoppedBy: "owner" }]],
      ["pc", [over]],
      ["pc", [{ ...over, endedAt: t + 1 }]],
      ["pc", [{ ...over, failed: true }]],
      ["pc", [{ ...over, failed: true, notStarted: "env" }]],
      ["pc", [{ ...over, failed: true, notStarted: "files", olderFiles: true }]],
      ["pc", [{ ...over, lost: true }]],
      ["pc", [{ ...over, stoppedBy: "machine" }]],
      ["pc", [{ ...over, read: true }]],
      ["pc", [{ ...over, behind: { count: 1, files: [{ path: "search-model/model.bin", size: 5, why: "no_room" }] } }]],
      ["pc", [{ ...over, behind: { count: 1, files: [{ path: "search-model/model.bin", size: 5, why: "day" }] } }]],
      ["pc", [{ ...over, endSeq: 7 }]],
      ["pc", [{ ...over, endSeq: 8 }]],
      ["pc", [{ ...over, endSeq: 8, databases: { count: 1, files: ["search-model/dev.db"] } }]],
      ["pc", [{ ...over, endSeq: 8, results: { named: ["search-model/out/"], files: 1, bytes: 2 } }]],
      ["pc", [{ ...over, endSeq: 8, results: { named: ["search-model/out/"], files: 2, bytes: 3 } }]],
      ["pc", [{ ...over, jobId: TESTS }]],
      ["pc", [{ ...over, jobId: TESTS }, runs]],
      ["pc", []],
      ["server", [runs]],
      ["server", []],
      ["mac", [job({ sessionId: s.id })]],
    ];
    const seen = new Set<string>();
    let last = await after();
    let had: Json[] = last.jobs!;
    for (const [n, [who, jobs]] of steps.entries()) {
      await says(who, jobs, 1);
      const next = await after(last.mark);
      expect(next.jobs, `step ${n}`).toEqual(await list(token("mac")));
      expect(next.mark).not.toBe(last.mark);
      const [a, b] = [had[0] ?? {}, next.jobs![0] ?? {}];
      for (const k of new Set([...Object.keys(a), ...Object.keys(b)])) if (JSON.stringify(a[k]) !== JSON.stringify(b[k])) seen.add(k);
      [last, had] = [next, next.jobs!];
      // The same again, and a sign of life, are nothing new.
      await says(who, jobs, 1);
      expect((await after(last.mark)).jobs, `step ${n} again`).toBeNull();
    }
    expect(bed.clock.t - t).toBeLessThan(STEP);

    // Its connection ends: the time of the last word counts to the millisecond from then on.
    const [before] = had;
    await s.release();
    last = await after(last.mark, web);
    expect(last.jobs).toBeNull();
    await leave("mac");
    const away = await after(last.mark, web);
    expect(away.jobs).toMatchObject([{ ...before, silent: true, asOf: bed.clock.t }]);
    seen.add("silent");
    // A field that a job gets one day has to stand in the steps above.
    expect([...seen].sort()).toEqual([...Object.keys(jobsSchema.$defs.JobRefCore.properties), ...Object.keys(jobsSchema.$defs.JobView.properties)].sort());
  });

  it("is a new one when a device that is there was heard of a step later, when its connection ends, and when a job leaves by its age", async () => {
    await says("pc", [job()]);
    const first = await after();
    await says("pc", [job({ startedAt: first.jobs![0]!.startedAt })], STEP);
    const later = await after(first.mark);
    expect(later.jobs).toMatchObject([{ jobId: TRAIN, asOf: bed.clock.t }]);
    await leave("pc");
    const silent = await after(later.mark);
    expect(silent.jobs).toMatchObject([{ silent: true }]);
    expect((await after(silent.mark)).jobs).toBeNull();
    // Its machine has been away for nearly as long as such a job is kept.
    const last = bed.clock.t - DEFAULTS.jobKeepDays * DAY + MIN;
    await inApp((app) => app.db.run("UPDATE job_list SET data = json_set(data, '$.silentAt', ?)", last));
    const old = await after(silent.mark);
    expect(old.jobs).toMatchObject([{ asOf: last }]);
    bed.clock.t += MIN;
    expect((await after(old.mark)).jobs).toEqual([]); // nobody said anything, and the list is another one all the same
  });

  it("is that of the one who asks, and opens nothing to a machine or to one without a token", async () => {
    await says("pc", [job()]);
    const mac = await after();
    expect((await after(mac.mark, web)).jobs).toBeNull(); // the owner's page sees the same list
    expect((await after(mac.mark, token("server"))).jobs).toEqual([]);
    await fails(ask(mac.mark, {}), 401, "unauthorized");
    expect((await after('W/"another"')).jobs).toHaveLength(1);
  });

  it("holds when the hub starts again", async () => {
    await says("pc", [job()]);
    await leave("pc");
    const { mark } = await after();
    await evictDurableObject(env.CONTROL.getByName("control"));
    expect((await after(mark)).jobs).toBeNull();
  });
});

describe.each(["server", "pc"] as const)("a job on the %s", (where) => {
  it("each route with each kind of token", async () => {
    const [mac, admin] = [token("mac"), { token: bed.dep.admin.token }];
    await says(where, [job()]);
    const inStatus = async (by: Who) => (await ok(call("GET", "/v1/status", by))).jobs;
    for (const by of [web, admin, mac, token("pc")]) expect([await list(by), await inStatus(by)]).toEqual([[expect.anything()], [expect.anything()]]);
    expect([await list(token("server")), await inStatus(token("server"))]).toEqual([[], undefined]);
    expect((await call("GET", "/v1/jobs")).status).toBe(401);

    for (const by of [web, mac, token("pc")]) {
      const got = read(where, by);
      expect(await answers(where, "job.read", { job: job(), from: 0, to: 5, size: 5, text: "hello" })).toEqual({ type: "job.read", jobId: TRAIN, for: "owner", tail: 100 });
      const res = await got;
      expect(res.headers.get("Cache-Control")).toBe("no-store");
      const body = await ok(res);
      expectFits(body, "JobOutputResponse", "jobs.json");
      expect(body).toMatchObject({ text: "hello", job: { deviceId: at[where].id } });
    }
    for (const by of [mac, token("pc")]) {
      const got = stop(where, by);
      const q = await ends(where, { job: job({ stoppedBy: "owner" }) });
      const body = await ok(got);
      expectFits(body, "SignedAnswer", "job-signed.json");
      expect(said(body)).toMatchObject({ ask: q.ask, result: { job: { endedAt: null, stoppedBy: "owner" } } }); // it runs on after its time, and says who asked
    }
    // Nobody else has a key that signs one: not a page, and not who has the admin token.
    for (const by of [web, admin, token("server")]) await fails(stop(where, by), 403, "forbidden");
    await fails(call("POST", `${path(where)}/stop`, mac), 422, "invalid_request"); // the form from before
    for (const [text, of] of [[order(at.mac.id, at[where].id, TESTS, 1), "job"], [order(at.mac.id, at.mac.id, TRAIN, 1), "to"], [order(at.server.id, at[where].id, TRAIN, 1), "by"]] as const) {
      expect((await fails(call("POST", `${path(where)}/stop`, mac, text), 422, "invalid_request")).details).toMatchObject({ field: "signed", reason: of });
    }
    await fails(read(where, admin), 403, "forbidden");
    await fails(read(where, token("server")), 403, "forbidden");
    for (const res of [await read(where, {}), await stop(where, {})]) expect(res.status).toBe(401);
    await nobodyAsked(where);
  });

  it("whose id no list has: a computer hears its device, and everybody else that there is none", async () => {
    await says(where, []);
    await asked(where, at.mac.id);
    const start = job({ jobId: TESTS, waits: "files", from: { deviceId: at.mac.id } });
    const got = read(where, token("mac"), TESTS);
    await answers(where, "job.read", { job: start, from: 0, to: 0, size: 0, text: "Waits for the files." });
    expect(await ok(got)).toMatchObject({ text: "Waits for the files.", job: { ...start, deviceId: at[where].id } });
    const unknown = read(where, token("mac"), TESTS);
    await refuses(where, "not_found");
    await fails(unknown, 404, "not_found");
    for (const by of [web, token("server")]) await fails(read(where, by, TESTS), 404, "not_found");
    await nobodyAsked(where);
    await leave(where);
    await fails(read(where, token("mac"), TESTS), 503, "unavailable");
  });

  it("has a kept end while its device is off, for a week and not longer", async () => {
    await says(where, [job()]);
    expect((await at[where].peer.request({ type: "job.ended", jobId: TRAIN, from: 90, size: 100, text: "out of tim" })).type).toBe("ack");
    await says(where, [job({ endedAt: bed.clock.t, failed: true })]);
    await leave(where);
    const body = await ok(read(where, web));
    expectFits(body, "JobOutputResponse", "jobs.json");
    expect(body).toMatchObject({ from: 90, to: 100, size: 100, text: "out of tim", kept: true, job: { failed: true, deviceId: at[where].id } });
    await fails(stop(where, token("mac")), 503, "unavailable");
    await inApp((app) => app.jobs.prune(bed.clock.t + DEFAULTS.jobKeepDays * DAY));
    await fails(read(where, web), 503, "unavailable");
  });
});

describe("what a machine signed", () => {
  const report = (who: Name, jobs: Json[], more: Json = {}) => signed(at[who].id, { at: bed.clock.t, os: "linux", jobs, ...more });
  const tells = async (who: Name, r: unknown, after = 1) => {
    bed.clock.t += after;
    const { type, status: s } = status();
    at[who].peer.send({ type, status: { ...s, report: r } });
    await received(at[who].peer, "none");
  };
  const reports = async (who: Who) => {
    const body = await ok(call("GET", "/v1/jobs", who));
    expectFits(body, "JobsResponse", "jobs.json");
    return body.reports;
  };

  it("its report goes to computers as it came, and pages see the jobs that stand in it", async () => {
    const r = report("server", [job()]);
    await tells("server", r);
    expect(await list()).toMatchObject([{ jobId: TRAIN, deviceId: at.server.id }]);
    expect(await reports(token("mac"))).toEqual([r]);
    for (const by of [web, token("server")]) expect(await reports(by)).toBeUndefined();
    // The hub wakes again, and still has it.
    await evictDurableObject(env.CONTROL.getByName("control"));
    expect(await reports(token("mac"))).toEqual([r]);
    // One that did not read its jobs yet takes the place of none that has them.
    const { jobs: _, ...none } = JSON.parse(report("server", []).text);
    await tells("server", signed(at.server.id, none));
    expect(await reports(token("mac"))).toEqual([r]);
    const later = report("server", [job({ endedAt: bed.clock.t })]);
    await tells("server", later);
    expect([await reports(token("mac")), (await list())[0]!.endedAt]).toEqual([[later], expect.any(Number)]);
  });

  it("the same report signed anew is no new list for a while, and one that says something else is", async () => {
    const STEP = DEFAULTS.deviceReportSaveIntervalMs;
    bed.clock.t = (Math.floor(bed.clock.t / STEP) + 1) * STEP;
    const [runs, says] = [job({ startedAt: bed.clock.t - HOUR }), (more: Json = {}) => ({ ...report("server", [{ ...runs, ...more }]), sig: base64url(randomBytes(64)) })];
    const ask = (mark?: string) => call("GET", "/v1/jobs", token("mac"), undefined, mark === undefined ? {} : { "If-None-Match": mark });
    await tells("server", says());
    const mark = (await ask()).headers.get("ETag")!;
    await tells("server", says());
    expect((await ask(mark)).status).toBe(304);
    await tells("server", says({ done: 1, total: 9 }));
    const next = await ask(mark);
    expect((await ok(next)).reports).toMatchObject([{ text: expect.stringContaining('"done":1') }]);
    await tells("server", says({ done: 1, total: 9 }), STEP);
    expect((await ask(next.headers.get("ETag")!)).status).toBe(200);
  });

  it("a report that is none changes nothing", async () => {
    const r = report("server", [job()]);
    await tells("server", r);
    for (const bad of [5, "x", {}, { ...r, text: "{" }, { ...r, text: '{"jobs":5}' }, { by: at.server.id }]) await tells("server", bad);
    expect(await list()).toMatchObject([{ jobId: TRAIN }]);
    expect(await reports(token("mac"))).toEqual([r]);
  });

  it("an output goes to a computer as the machine signed it, with the number of the question", async () => {
    await tells("server", report("server", [job()]));
    const ask = newAsk();
    const got = read("server", token("mac"), TRAIN, `tail=100&ask=${ask}`);
    const { v: _v, ts: _ts, id: replyTo, ...q } = await at.server.peer.next("job.read", 20_000);
    expect(q).toEqual({ type: "job.read", jobId: TRAIN, for: "owner", tail: 100, ask });
    const theirs = answer(at.server.id, q, "read", bed.clock.t, { job: job(), from: 0, to: 5, size: 5, text: "hello", later: 1 });
    at.server.peer.send({ type: "ack", replyTo, result: theirs });
    const res = await got;
    expect(res.headers.get("Cache-Control")).toBe("no-store");
    const body = await ok(res);
    expectFits(body, "SignedAnswer", "job-signed.json");
    expect(body).toEqual(theirs);
    await fails(read("server", token("mac"), TRAIN, "tail=100&ask=short"), 422, "invalid_request");
    // An answer without a signature is none.
    const plain = read("server", token("mac"), TRAIN, `tail=100&ask=${newAsk()}`);
    await answers("server", "job.read", { job: job(), from: 0, to: 5, size: 5, text: "hello" });
    await fails(plain, 503, "unavailable");
  });

  it("an end that was kept goes out as it was signed, while its machine is away", async () => {
    await tells("server", report("server", [job()]));
    const end = signed(at.server.id, { at: bed.clock.t, jobs: [job({ endedAt: bed.clock.t })], end: { from: 0, size: 4, text: "last" } });
    expect((await at.server.peer.request({ type: "job.ended", jobId: TRAIN, signed: end })).type).toBe("ack");
    await tells("server", report("server", [job({ endedAt: bed.clock.t })]));
    await leave("server");
    const query = `tail=100&ask=${newAsk()}`;
    const body = await ok(read("server", token("mac"), TRAIN, query));
    expectFits(body, "SignedAnswer", "job-signed.json");
    expect(body).toEqual({ kept: end });
    expect(await ok(read("server", web))).toMatchObject({ text: "last", kept: true }); // a page reads the hub's own word
  });

  it("a Stop of an id that no list has reaches the machine, which closes it: a start that comes late does nothing", async () => {
    await tells("server", report("server", []));
    const got = stop("server", token("mac"), TESTS);
    await ends("server", { error: { code: "not_found" } });
    expect(said(await ok(got)).result).toEqual({ error: { code: "not_found" } });
    await fails(stop("server", token("mac"), "job_x"), 404, "not_found");
    await nobodyAsked("server");
  });
});

it("a computer that sleeps is not asked, though its connection is open, and hears of no Stop when it wakes", async () => {
  await says("pc", [job()]);
  await at.pc.peer.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
  await fails(stop("pc", token("mac")), 503, "unavailable");
  await fails(read("pc", token("mac"), TESTS), 503, "unavailable");
  await at.pc.peer.request({ type: "presence.awake" });
  await nobodyAsked("pc");
  await connect("pc");
  await nobodyAsked("pc");
  const got = read("pc", web);
  await answers("pc", "job.read", { job: job(), from: 0, to: 0, size: 0, text: "" });
  await ok(got);
});

it("a question ends with its connection, and big files still go beside eight open ones", async () => {
  await says("pc", [job()]);
  const open = Array.from({ length: DEFAULTS.jobAsksMax }, () => read("pc", web, TRAIN, "from=0&waitMs=20000"));
  for (let i = 0; i < open.length; i++) await at.pc.peer.next("job.read", 20_000);
  await fails(read("pc", web), 429, "rate_limited");
  const urgent = inApp((app) => app.ask.ask(at.pc.id, { type: "data.browse" }, 20_000, true));
  const q = await at.pc.peer.next("data.browse", 20_000);
  at.pc.peer.send({ type: "ack", replyTo: q.id, result: { fine: true } });
  expect(await urgent).toEqual({ fine: true });
  at.pc.peer.close();
  for (const one of open) await fails(one, 503, "unavailable");
});

it("the end that is kept stands for a device that is away, and not for one that has eight open questions", async () => {
  await says("pc", [job()]);
  expect((await at.pc.peer.request({ type: "job.ended", jobId: TRAIN, from: 90, size: 100, text: "out of tim" })).type).toBe("ack");
  await says("pc", [job({ endedAt: bed.clock.t }), job({ jobId: TESTS })]);
  const open = Array.from({ length: DEFAULTS.jobAsksMax }, () => read("pc", web, TESTS, "from=0&waitMs=20000"));
  for (let i = 0; i < open.length; i++) await at.pc.peer.next("job.read", 20_000);
  await fails(read("pc", token("mac"), TRAIN, "from=6"), 429, "rate_limited");
  at.pc.peer.close();
  for (const one of open) await fails(one, 503, "unavailable");
  expect(await ok(read("pc", token("mac"), TRAIN, "from=6"))).toMatchObject({ kept: true, text: "out of tim" });
});

it("a computer that checks signatures hears of eight open questions too, and gets no end that the hub kept in their place", async () => {
  const over = { endedAt: bed.clock.t };
  const end = signed(at.pc.id, { at: bed.clock.t, jobs: [job(over)], end: { from: 90, size: 100, text: "out of tim" } });
  await says("pc", [job()]);
  expect((await at.pc.peer.request({ type: "job.ended", jobId: TRAIN, signed: end })).type).toBe("ack");
  await says("pc", [job(over), job({ jobId: TESTS })]);
  const open = Array.from({ length: DEFAULTS.jobAsksMax }, () => read("pc", web, TESTS, "from=0&waitMs=20000"));
  for (let i = 0; i < open.length; i++) await at.pc.peer.next("job.read", 20_000);
  const busy = await read("pc", token("mac"), TRAIN, `from=6&ask=${newAsk()}`);
  at.pc.peer.close();
  for (const one of open) await fails(one, 503, "unavailable");
  expect(await ok(read("pc", token("mac"), TRAIN, `from=6&ask=${newAsk()}`))).toEqual({ kept: end });
  await fails(busy, 429, "rate_limited");
});

it("a session that is deleted takes what is kept of its jobs with it, and nothing of a job without one", async () => {
  const s = await bed.session({ peer: at.mac.peer });
  await says("mac", [job({ sessionId: s.id, endedAt: bed.clock.t, failed: true }), job({ jobId: TESTS, endedAt: bed.clock.t, failed: true })]);
  for (const m of [{ jobId: TRAIN, sessionId: s.id }, { jobId: TESTS }]) await at.mac.peer.request({ type: "job.ended", ...m, from: 0, size: 4, text: "last" });
  expect(await list(web, `?sessionId=${s.id}`)).toHaveLength(1);
  await s.release();
  await stepUp(bed.web);
  web = { cookie: bed.web.cookie };
  await ok(call("DELETE", `/v1/sessions/${s.id}?purge=1`, web), 204);
  expect((await list()).map((j) => j.jobId)).toEqual([TESTS]);
  expect(await inApp((app) => app.db.all("SELECT job FROM job_end"))).toEqual([{ job: TESTS }]);
});

it("nothing rings, whatever ends", async () => {
  const t = bed.clock.t;
  const ends = [{ failed: true }, { failed: true, notStarted: "files" }, { lost: true }, { failed: true, stoppedBy: "machine" }, {}].map((over, n) => job({ jobId: id(200 + n), startedAt: t, endedAt: t + 9 * HOUR, ...over }));
  const waits = job({ jobId: id(300), waits: "env" });
  await says("pc", [...ends.map((j) => ({ ...j, endedAt: null, failed: undefined, lost: undefined, notStarted: undefined, stoppedBy: undefined })), waits]);
  // The list itself knows which of them are news.
  expect(await inApp((app) => app.db.tx(() => app.jobs.report(at.pc.id, [...ends, waits], t).rings.length))).toBe(ends.length);
  await inApp((app) => app.db.run("DELETE FROM job_list"));
  await says("pc", [...ends, waits], 9 * HOUR);
  expect(await list()).toHaveLength(6);
  for (const ms of [0, MIN, HOUR]) {
    bed.clock.t += ms;
    await bed.alarm();
  }
  expect(Object.values(await bed.rings()).filter((r) => r.kind === "job_ended")).toEqual([]);
  expect(bed.push.got.slice(pushes).filter((p) => p.text.includes("search-model") || p.text.includes("train"))).toEqual([]);
});

it("a computer that fell asleep is said to sleep until it is back, and one that went for another reason is not", async () => {
  const goes = (reason: string) => at.pc.peer.request({ type: "presence.sleeping", reason, flushBudgetMs: 1000 });
  const now = async () => [await presence("pc"), await asleep(at.pc.id)];
  expect(await now()).toEqual(["online", undefined]);
  await goes("system_sleep");
  expect(await now()).toEqual(["sleeping", true]);
  await goesOn(21_000);
  expect(await now()).toEqual(["sleeping", true]);
  await goesOn(15_000); // its connection is still open, and silent for too long
  expect(await now()).toEqual(["offline", true]);
  await leave("pc");
  await goesOn(8 * HOUR);
  await evictDurableObject(env.CONTROL.getByName("control"));
  expect(await now()).toEqual(["offline", true]);
  await connect("pc");
  expect(await now()).toEqual(["online", undefined]);

  await goes("system_sleep");
  await at.pc.peer.request({ type: "presence.awake" });
  expect(await now()).toEqual(["online", undefined]);
  for (const reason of ["shutdown", "user"]) {
    await goes("system_sleep");
    await goes(reason); // the last word counts
    expect(await now()).toEqual(["sleeping", undefined]);
    await leave("pc");
    await goesOn(MIN);
    expect(await now()).toEqual(["offline", undefined]);
    await connect("pc");
  }
});

it("a job of nine hours costs a free hub under 1,000 requests and 200 rows", async () => {
  const cost = { rows: 0, words: 0 };
  page.close(); // it runs in the background, and nobody looks
  while (await inApp((app) => app.hub.hasViewers("status"))) await sleep(5);
  const provider = await inApp((app) => app.env.LUNAFOLD_MACHINE_PROVIDER);
  await inApp((app) => {
    const { db, hub } = app;
    setVars(app, { LUNAFOLD_MACHINE_PROVIDER: "own" }); // the hub looks after no server that it could stop to save money
    hub.lastSeen = () => bed.clock.t; // the devices ping, and the platform answers for the hub without waking it
    const take = db.takeRowsWritten.bind(db);
    db.takeRowsWritten = () => {
      const n = take();
      cost.rows += n;
      return n;
    };
  });
  /** Nine hours in which the server says its status every five minutes, and with a job also each whole percent. */
  const hours = async (jobs: (percent: number) => Json[]): Promise<typeof cost> => {
    await says("server", []);
    Object.assign(cost, { rows: 0, words: 0 });
    const [began, idle, percent] = [bed.clock.t, DEFAULTS.deviceStatusIdleIntervalMs, (9 * HOUR) / 100];
    const times = new Set(Array.from({ length: (9 * HOUR) / idle }, (_, n) => (n + 1) * idle));
    if (jobs(0).length > 0) for (let n = 0; n <= 100; n++) times.add(n * percent + 1);
    for (const t of [...times].sort((a, b) => a - b)) {
      await goesOn(began + t - bed.clock.t);
      await says("server", jobs(Math.min(100, Math.floor(t / percent))), 0);
      cost.words += 1;
    }
    return { ...cost };
  };
  const quiet = await hours(() => []);
  const j = job();
  const busy = await hours((done) => [{ ...j, done, total: 100, ...(done === 100 && { endedAt: j.startedAt + 9 * HOUR }) }]);
  await at.server.peer.request({ type: "job.ended", jobId: TRAIN, from: 0, size: 4, text: "last" });
  const rows = cost.rows - quiet.rows;
  console.log(`nine hours: ${busy.words} words and ${cost.rows} rows with a job, ${quiet.words} and ${quiet.rows} without`);
  expect(busy.words + 1).toBeLessThan(1000);
  expect(await list()).toMatchObject([{ jobId: TRAIN, done: 100, total: 100, endedAt: j.startedAt + 9 * HOUR }]);
  expect(rows).toBeLessThan(200);
  await inApp((app) => {
    setVars(app, { LUNAFOLD_MACHINE_PROVIDER: provider });
    delete (app.hub as Partial<typeof app.hub>).lastSeen;
  });
});

// state.md §18.10: the hub passes the question and the signed answer on, as they are.
it("a computer asks another machine what it knows of the files, and nobody else does", async () => {
  const compare = (where: Name, by: Who, body: Json) => call("POST", `/v1/devices/${at[where].id}/compare`, by, body);
  const ask = { spaceId: bed.dep.space.spaceId, ask: newAsk() };
  const answer = { ...signed(at.server.id, { ask: ask.ask, of: "compare" }), more: "as it came" };
  for (const more of [{}, { after: "" }, { after: "work/shop/a.txt" }]) {
    const got = compare("server", token("mac"), { ...ask, ...more });
    expect(await answers("server", "state.compare", { answer })).toEqual({ type: "state.compare", ...ask, ...more });
    const res = await got;
    expect(res.headers.get("Cache-Control")).toBe("no-store");
    expect(await ok(res)).toEqual({ answer });
  }
  const none = compare("server", token("mac"), ask);
  await answers("server", "state.compare", { lines: [] }); // one that is not signed is no answer
  await fails(none, 503, "unavailable");
  for (const by of [web, token("server")]) await fails(compare("pc", by, ask), 403, "forbidden");
  await fails(compare("server", token("mac"), { ...ask, ask: "short" }), 422, "invalid_request");
  await fails(compare("server", token("mac"), { ...ask, spaceId: "work" }), 422, "invalid_request");
  await fails(compare("server", token("mac"), { ...ask, after: "../a" }), 400, "invalid_path");
  await leave("server");
  await fails(compare("server", token("mac"), ask), 503, "unavailable");
});

// Last: after this time no page is signed in any more. An admin token is over after an hour, so the tests above are quick.
it("the list shows the failure of a night for a day from when its computer woke, and in the list of the tool for longer", async () => {
  await says("pc", [job()]);
  await leave("pc");
  const failed = job({ startedAt: bed.clock.t, endedAt: bed.clock.t + MIN, failed: true });
  bed.clock.t += 2 * DAY;
  await connect("pc");
  await says("pc", [failed]);
  const heard = bed.clock.t;
  await at.pc.peer.request({ type: "job.ended", jobId: TRAIN, from: 0, size: 4, text: "last" });
  expect(await shown()).toMatchObject([{ jobId: TRAIN, failed: true, endHeardAt: heard }]);
  bed.clock.t = heard + DAY;
  web = { cookie: bed.web.cookie };
  expect(await shown()).toBeUndefined();
  expect(await list()).toHaveLength(1);
  const ends = () => inApp((app) => app.db.all("SELECT job FROM job_end"));
  await inApp((app) => app.maintenance.prune(heard + DEFAULTS.jobKeepDays * DAY - 1));
  expect(await ends()).toEqual([{ job: TRAIN }]);
  await inApp((app) => app.maintenance.prune(heard + DEFAULTS.jobKeepDays * DAY));
  expect(await ends()).toEqual([]);
});
