// Jobs through the real hub (jobs.md §10, §12): real sockets, routes and pages, with two computers and a server that keep
// jobs. The devices say and do only what a test tells them, under a fake clock, and a phone that gets pushes hears nothing.
import { evictDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { call, device, fails, ok, received, sleep, stepUp, viewer, type Json, type Peer, type Who } from "./helpers/client.ts";
import { joinComputer } from "./helpers/join.ts";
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
const stop = (who: Name, by: Who, jobId = TRAIN) => call("POST", `${path(who, jobId)}/stop`, by);
const token = (who: Name): Who => ({ token: at[who].token });

/** The device answers its next question of this type; the question. */
async function answers(who: Name, type: "job.read" | "job.stop", result: Json): Promise<Json> {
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
    const answer = stop("server", token("mac"), TESTS);
    expect(await answers("server", "job.stop", { job: stopped })).toEqual({ type: "job.stop", jobId: TESTS, for: "owner" });
    expect((await ok(answer)).job).toMatchObject({ deviceId: at.server.id, endedAt: stopped.endedAt, stoppedBy: "owner" });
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
    const ends = async (who: "pc" | "server", last: Json, text: string) => {
      expect((await at[who].peer.request({ type: "job.ended", jobId: last.jobId, from: 0, size: text.length, text })).type).toBe("ack");
      await says(who, [last]);
    };
    await Promise.all([ends("pc", { ...train, endedAt: bed.clock.t, done: 10, total: 10 }, "saved model.pt"), ends("server", { ...tests, endedAt: bed.clock.t, failed: true }, "1 failed, 29 passed")]);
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
    await fails(call("POST", `/v1/devices/${more.device.deviceId}/jobs/${TRAIN}/stop`, web), 404, "not_found");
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
    for (const by of [web, admin, mac, token("pc")]) {
      const got = stop(where, by);
      expect(await answers(where, "job.stop", { job: job({ stoppedBy: "owner" }) })).toEqual({ type: "job.stop", jobId: TRAIN, for: "owner" });
      const body = await ok(got);
      expectFits(body, "JobStopResponse", "jobs.json");
      expect(body.job).toMatchObject({ endedAt: null, stoppedBy: "owner" }); // it runs on after its time, and says who asked
    }
    await fails(read(where, admin), 403, "forbidden");
    await fails(read(where, token("server")), 403, "forbidden");
    await fails(stop(where, token("server")), 403, "forbidden");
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
    await fails(stop(where, web), 503, "unavailable");
    await inApp((app) => app.jobs.prune(bed.clock.t + DEFAULTS.jobKeepDays * DAY));
    await fails(read(where, web), 503, "unavailable");
  });
});

it("a computer that sleeps is not asked, though its connection is open, and hears of no Stop when it wakes", async () => {
  await says("pc", [job()]);
  await at.pc.peer.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
  await fails(stop("pc", web), 503, "unavailable");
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
