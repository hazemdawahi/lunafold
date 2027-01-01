// The start of a command on another device through the real hub (jobs.md §13 and §15, files-api.md §12.2): real sockets, routes and
// tables. The devices say only what a test tells them; every test has a hub of its own under a fake clock. A server of the
// owner that is off or stops is in power-wired-start.test.ts.
import { evictDurableObject, reset, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS, FREE_PLAN_DEFAULTS, PROJECT_DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { newId } from "../src/lib/ids.ts";
import { bootstrap, call, device, fails, ok, received, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { GB, put, report } from "./helpers/data.ts";
import { joinComputer } from "./helpers/join.ts";
import { answer, newAsk, order, said as saidIn, signed } from "./helpers/orders.ts";

const DAY = 86_400_000;
const MARK = "marked-word-7f3a";
const GIT = { name: "Ada Lovelace", email: "ada@example.com" };
/** What never leaves the computer. The words are for the target, also one that this hub does not know. */
const STAYS = [{ why: "private", count: 14, files: ["train/key.pem", "train/.aws/"] }, { why: "later", count: 1, files: ["train/shared"] }];
const vars = env as unknown as { LUNAFOLD_PLAN: string };
const plan = vars.LUNAFOLD_PLAN;
const askMs = DEFAULTS.runAskMs;
const clock = { t: 0 };
let dep: Deployment;
let web: Web;
let space = "";
/** `air` is another computer, `gpu` a server. */
let id: { mac: string; air: string; gpu: string };
let mac: Peer;
let gpu: Peer;
let air: Peer;
let airToken = "";
let printed: unknown[][] = [];
const { log } = console;

const stub = () => env.CONTROL.getByName("control");
const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), (c: Control) => fn((c as unknown as { app: App }).app)) as Promise<T>;
const MAC = (): Who => ({ token: dep.laptop.token });
const caps = { capabilities: ["data", "data_relay", "job_start"] };
const home = (dir = "/Users/me/dev") => ({ paths: { home: "/Users/me", spaces: { [space]: dir } } });
const connectAir = async (more: Json = {}) => (await device(airToken, "laptop", { ...caps, ...home(), ...more })).peer;
const connectGpu = async (more: Json = {}) => (await device(dep.machine.token, "machine", { ...caps, os: "linux", ...more })).peer;

const job = () => newId("job_");
const body = (more: Json = {}): Json => ({ spaceId: space, cwd: "train", command: `uv run train.py # ${MARK}`, seq: 7, ...more });
const by = (who: Who) => ("token" in who && who.token === airToken ? id.air : id.mac);
const sends = (to: string, jobId: string, who: Who, sent: Json) => call("PUT", `/v1/devices/${to}/jobs/${jobId}`, who, sent);
const start = (to: string, more: Json = {}, jobId = job(), who = MAC()) => sends(to, jobId, who, order(by(who), to, jobId, clock.t, body(more)));
const of = (p: Peer) => (p === gpu ? id.gpu : p === air ? id.air : id.mac);
const answers = (p: Peer, asked: Json, result: Json) => p.send({ type: "ack", replyTo: asked.id, result: answer(of(p), asked, "start", clock.t, result) });
/** What the device said, as the computer reads it from the signed text. */
const word = async (res: Promise<Response>): Promise<Json> => saidIn(await ok(res)).result;
/** What the computer signed, as the device got it. */
const textOf = (asked: Json): Json => JSON.parse(asked.signed.text) as Json;
/** The device takes the start, and the question that it got. */
async function runs(p: Peer, to: string, more: Json = {}, jobId = job()): Promise<Json> {
  const said = start(to, more, jobId);
  const asked = await p.next("job.start");
  answers(p, asked, { state: "runs", jobId, startedAt: clock.t });
  expect(await word(said)).toEqual({ state: "runs", jobId, startedAt: clock.t });
  return asked;
}
/** The device refuses the start. */
async function refused(p: Peer, to: string, why: string, jobId = job(), more: Json = {}): Promise<void> {
  const said = start(to, {}, jobId);
  answers(p, await p.next("job.start"), { state: "refused", why, jobId, ...more });
  expect(await word(said)).toMatchObject({ state: "refused", why });
}
const rows = (table: string) => withApp((app) => app.db.all<Json>(`SELECT * FROM ${table}`));
const everything = () => withApp((app) => JSON.stringify(app.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE '\\_%' ESCAPE '\\' AND name NOT LIKE 'sqlite%'").map(({ name }) => app.db.all(`SELECT * FROM "${name}"`))));
const alive = (p: Peer) => p.request({ type: "lease.renew", leases: [] });
const sleeps = (p: Peer) => p.request({ type: "presence.sleeping", reason: "system_sleep" });
async function cut(p: Peer, deviceId: string): Promise<void> {
  p.close();
  await vi.waitFor(() => withApp((app) => expect(app.devices.get(deviceId)?.closedAt ?? null).not.toBeNull()), { interval: 5, timeout: 20_000 });
}
const missing = async (token: string, query: string): Promise<Json> => {
  const { seq, ...said } = await ok(call("GET", `/v1/data/missing?spaceId=${space}&${query}`, { token }));
  expect(seq).toBe(await withApp((app) => app.files.nsRow(space)!.head_seq));
  return said;
};
const says = async (p: Peer, ...changes: Json[]) => {
  const { result } = await p.request<Json>({ type: "data.say", changes });
  for (const a of result.answers) expect(a.error).toBeUndefined();
};
const big = (path: string, word: string, more: Json = {}) => put(path, 0, word, { spaceId: space, size: GB, ...more });
const disk = (more: Json = {}) => ({ spaceIds: [space], free: 900 * GB, total: 1000 * GB, reserve: 50 * GB, promised: 0, trash: 0, yields: 0, ...more });
const tells = (p: Peer, more: Json = {}) => p.request({ type: "data.report", ...report({ disks: [disk()], ...more }) });
/** The free plan, with this many rows of today used. Its count is exact from here on. */
async function free(used = 0): Promise<void> {
  vars.LUNAFOLD_PLAN = "free";
  await evictDurableObject(stub());
  await withApp((app) => (app.quota.percent(clock.t), void Object.assign(app.quota, { used, woken: null })));
}
const used = () => withApp((app) => ({ ...(app.quota as unknown as { used: number; requests: number }) }));

beforeEach(async () => {
  await reset();
  vars.LUNAFOLD_PLAN = plan;
  clock.t = Date.now() + 365 * DAY;
  setClock(() => clock.t);
  const fake = new FakeMachineProvider("fly", "paid");
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  space = dep.space.spaceId;
  web = await webLogin(dep.admin.token);
  const joined = await joinComputer(web, "Air");
  airToken = joined.token;
  id = { mac: dep.laptop.device.deviceId, air: joined.device.deviceId, gpu: dep.machine.device.deviceId };
  mac = (await device(dep.laptop.token, "laptop", { ...caps, ...home() })).peer;
  gpu = await connectGpu();
  air = await connectAir();
  printed = [];
  for (const how of ["log", "info", "warn", "error", "debug"] as const) vi.spyOn(console, how).mockImplementation((...args) => void printed.push(args));
});
afterEach(() => {
  vi.restoreAllMocks();
  Object.assign(DEFAULTS, { runAskMs: askMs });
  for (const p of [mac, gpu, air]) p.close();
});
afterAll(() => {
  vars.LUNAFOLD_PLAN = plan;
  setClock(null);
  setProviderFactory(null);
});

describe("a start on another device", () => {
  it("asks a server once, with what the computer signed as it came, and gives back what the server signed as it came", async () => {
    const jobId = job();
    const sent = order(id.mac, id.gpu, jobId, clock.t, body({ agent: "codex", git: GIT, withoutEnv: true, live: true, olderFiles: true, stays: STAYS }));
    const said = sends(id.gpu, jobId, MAC(), sent);
    const { v: _v, ts: _ts, id: mid, ...asked } = await gpu.next("job.start");
    expect(asked).toEqual({ type: "job.start", jobId, ...sent });
    const result = { state: "waits", jobId, waits: "data", notes: ["env", "a word of later"], startedAt: 5, canClose: true, more: MARK };
    const theirs = answer(id.gpu, asked, "start", clock.t, result);
    gpu.send({ type: "ack", replyTo: mid, result: { ...theirs, beside: MARK } });
    expect(await ok(said)).toEqual(theirs);
    expect(await received(gpu, "job.start")).toEqual([]);
    expect(await received(air, "job.start")).toEqual([]);
  });

  it("gives a computer the same, with no word of its own, and no page is told of it", async () => {
    const { peer } = await viewer(web.cookie, [`files:${space}`, "status"]);
    const { v: _v, ts: _ts, id: _id, ...asked } = await runs(air, id.air, { git: GIT }, "job_01m9zkt2v4c8w6n1x5r9d3f7hb");
    expect(Object.keys(asked).sort()).toEqual(["ask", "jobId", "signed", "type"]);
    expect(textOf(asked)).toMatchObject({ ...body(), git: GIT, to: id.air });
    await peer.request({ type: "test.probe" });
    expect(JSON.stringify(peer.messages)).not.toContain(MARK);
    peer.close();
  });

  it("what stands beside the signed text reaches nobody, and a field of the text that the hub does not know goes on", async () => {
    const jobId = job();
    const sent = order(id.mac, id.gpu, jobId, clock.t, body({ later: { a: 1 } }));
    const said = sends(id.gpu, jobId, MAC(), { ...sent, command: "rm -rf", from: { deviceId: id.air }, trust: true, databases: ["train/data/app.db"] });
    const { v: _v, ts: _ts, id: mid, ...asked } = await gpu.next("job.start");
    expect(asked).toEqual({ type: "job.start", jobId, ...sent });
    gpu.send({ type: "error", replyTo: mid, code: "forbidden", message: MARK, retryable: false, details: { reason: "update", more: MARK } });
    const error = await fails(said, 403, "forbidden");
    expect(error.details).toEqual({ reason: "update" });
    expect(JSON.stringify(error)).not.toContain(MARK);
  });

  it("the same id is asked again each time: the device alone knows it, also with another command", async () => {
    const jobId = job();
    await runs(gpu, id.gpu, {}, jobId);
    await runs(gpu, id.gpu, {}, jobId);
    const other = start(id.gpu, { command: "another one" }, jobId);
    const asked = await gpu.next("job.start");
    expect(textOf(asked)).toMatchObject({ job: jobId, command: "another one" });
    answers(gpu, asked, { state: "refused", why: "same", jobId: "job_01m9zkt2v4c8w6n1x5r9d3f7hb", waits: "files" });
    expect(await word(other)).toEqual({ state: "refused", why: "same", jobId: "job_01m9zkt2v4c8w6n1x5r9d3f7hb", waits: "files" });
    expect(await rows("data_start")).toHaveLength(1);
  });

  it("goes out while many other questions are open, and holds up none", async () => {
    const all = Array.from({ length: 12 }, () => job());
    const said = all.map((jobId) => start(id.gpu, {}, jobId));
    for (const _ of all) {
      const asked = await gpu.next("job.start");
      answers(gpu, asked, { state: "refused", why: "full", jobId: asked.jobId });
    }
    for (const [i, s] of said.entries()) expect(await word(s)).toEqual({ state: "refused", why: "full", jobId: all[i] });
  });
});

describe("an answer that is none", () => {
  const unavailable = async (res: Promise<Response>) => {
    const error = await fails(res, 503, "unavailable");
    expect(JSON.stringify(error)).not.toContain(MARK);
    expect(error.details?.asked).toBeUndefined(); // it may have the start
  };

  it("one that is not signed. A signed one goes to the computer as it is: the hub knows no wrong one from a right one", async () => {
    for (const make of [
      () => ({}),
      (jobId: string) => ({ state: "runs", jobId, startedAt: 5 }),
      () => ({ answer: MARK }),
      () => ({ answer: { by: id.gpu, sig: MARK } }),
      () => ({ answer: { by: 5, text: MARK } }),
    ]) {
      const jobId = job();
      const said = start(id.gpu, {}, jobId);
      gpu.send({ type: "ack", replyTo: (await gpu.next("job.start")).id, result: make(jobId) });
      await unavailable(said);
    }
    for (const text of ["{", "[]", '"x"', "{}", '{"result":{"state":"done"}}']) {
      const said = start(id.gpu);
      const theirs = { answer: { ...signed(id.gpu, {}), text } };
      gpu.send({ type: "ack", replyTo: (await gpu.next("job.start")).id, result: theirs });
      expect(await ok(said)).toEqual(theirs);
    }
    expect(await rows("data_start")).toHaveLength(1); // none of them was a refusal
  });

  it("the word of a device that takes nothing of it goes on, with nothing else of the device", async () => {
    for (const reason of ["unsigned", "signer", "lists", "may_not", "update"]) {
      const said = start(id.gpu);
      gpu.send({ type: "error", replyTo: (await gpu.next("job.start")).id, code: "forbidden", message: MARK, retryable: false, details: { reason, by: MARK } });
      const error = await fails(said, 403, "forbidden");
      expect(error.details).toEqual({ reason }); // no `asked: false`: the device was asked
      expect(JSON.stringify(error)).not.toContain(MARK);
    }
    const said = start(id.gpu);
    gpu.send({ type: "error", replyTo: (await gpu.next("job.start")).id, code: "forbidden", message: MARK, retryable: false, details: { reason: MARK } });
    await unavailable(said);
  });

  it("an error of the device, whatever its code is: it is no word of the router", async () => {
    for (const code of ["not_found", "forbidden", "internal"]) {
      const said = start(id.gpu);
      const { id: replyTo } = await gpu.next("job.start");
      gpu.send({ type: "error", replyTo, code, message: MARK, retryable: false });
      await unavailable(said);
    }
  });

  it("one that comes after the time, or from another device", async () => {
    Object.assign(DEFAULTS, { runAskMs: 300 });
    const jobId = job();
    const said = start(id.gpu, {}, jobId);
    const asked = await gpu.next("job.start");
    answers(air, asked, { state: "runs", jobId, startedAt: 5 });
    await unavailable(said);
    answers(gpu, asked, { state: "runs", jobId, startedAt: 5 });
    await alive(gpu); // the late one hurts nothing
    Object.assign(DEFAULTS, { runAskMs: askMs });
    await runs(gpu, id.gpu, {}, jobId);
  });

  it("the server goes away before it answers: unavailable, and then offline with the same id, never a state", async () => {
    const jobId = job();
    const said = start(id.gpu, {}, jobId);
    await gpu.next("job.start");
    expect(await rows("data_start")).toEqual([expect.objectContaining({ device: id.gpu, by: id.mac, since: clock.t })]);
    const { t: since } = clock;
    gpu.close();
    await unavailable(said);
    await cut(gpu, id.gpu);
    clock.t += 5000;
    expect((await fails(start(id.gpu, {}, jobId), 409, "machine_unavailable")).details).toEqual({ deviceId: id.gpu, reason: "offline", since, asked: false });
    gpu = await connectGpu();
    await runs(gpu, id.gpu, {}, jobId);
    expect(await rows("data_start")).toEqual([expect.objectContaining({ since })]);
  });

  it("the computer falls asleep before it answers: no state, and asleep from then on", async () => {
    Object.assign(DEFAULTS, { runAskMs: 1000 });
    const said = start(id.air);
    await air.next("job.start");
    await sleeps(air);
    await unavailable(said);
    expect((await fails(start(id.air), 409, "machine_unavailable")).details).toMatchObject({ deviceId: id.air, reason: "asleep", since: expect.any(Number) });
  });
});

describe("what the router refuses by itself", () => {
  /** It says that the device was not asked, so nothing can have begun there. */
  const refuses = async (res: Promise<Response>, status: number, code: string): Promise<Json> => {
    const { asked, ...details } = (await fails(res, status, code)).details;
    expect(asked).toBe(false);
    return details;
  };
  const none = async () => {
    for (const p of [gpu, air]) if (p.closed === null) expect(await received(p, "job.start")).toEqual([]);
    expect(await rows("data_start")).toEqual([]);
  };

  it("the named results reach the device, and its word that it has them comes back", async () => {
    const jobId = job();
    const results = ["train/outputs", "train/model.pt"];
    const said = start(id.gpu, { results }, jobId);
    const asked = await gpu.next("job.start");
    expect(textOf(asked)["results"]).toEqual(results);
    answers(gpu, asked, { state: "runs", jobId, startedAt: 5, results: true });
    expect(await word(said)).toEqual({ state: "runs", jobId, startedAt: 5, results: true });
    const again = start(id.gpu, { results }, jobId);
    answers(gpu, await gpu.next("job.start"), { state: "refused", why: "results", jobId });
    expect(await word(again)).toEqual({ state: "refused", why: "results", jobId });
  });

  it("a request of another shape, with the name of the field and nothing of what stands in it", async () => {
    const bad: [Json, string][] = [
      [{ spaceId: "x" }, "spaceId"],
      [{ spaceId: undefined }, "spaceId"],
      [{ cwd: `../${MARK}` }, "cwd"],
      [{ cwd: "/etc" }, "cwd"],
      [{ cwd: 5 }, "cwd"],
      [{ command: "" }, "command"],
      [{ command: undefined }, "command"],
      [{ command: `${MARK}\u001b[31m` }, "command"],
      [{ command: `${MARK}\r` }, "command"],
      [{ command: MARK.padEnd(DEFAULTS.runCommandMaxChars + 1, "x") }, "command"],
      [{ seq: undefined }, "seq"],
      [{ seq: -1 }, "seq"],
      [{ seq: 1.5 }, "seq"],
      [{ withoutEnv: false }, "withoutEnv"],
      [{ live: false }, "live"],
      [{ live: "yes" }, "live"],
      [{ olderFiles: false }, "olderFiles"],
      [{ agent: "x".repeat(65) }, "agent"],
      ...[[], "outputs", [`../${MARK}`], ["/etc"], [""], [7], ["a", "a"], Array.from({ length: DEFAULTS.runResultsMax + 1 }, (_, i) => `r${i}`)].map((results): [Json, string] => [{ results }, "results"]),
    ];
    for (const [more, field] of bad) {
      const error = await fails(start(id.gpu, more), 422, "invalid_request");
      expect(error.details, JSON.stringify(more).slice(0, 80)).toMatchObject({ field, asked: false });
      expect(JSON.stringify(error)).not.toContain(MARK);
    }
    expect(await refuses(start(id.gpu, {}, "job_x"), 422, "invalid_request")).toMatchObject({ field: "jobId" });
    await none();
    await runs(gpu, id.gpu, { cwd: "", command: "a\tb\nc".padEnd(DEFAULTS.runCommandMaxChars, "x") });
  });

  it("a text of somebody else, for another job or another machine, and one that is not signed", async () => {
    const jobId = job();
    const good = order(id.mac, id.gpu, jobId, clock.t, body());
    const bad: [Json, string, string][] = [
      [body(), "signed", "required"], // the form from before
      [{ ask: good.ask, signed: good.signed.text }, "signed", "required"],
      [order(id.air, id.gpu, jobId, clock.t, body()), "signed", "by"],
      [order(id.mac, id.air, jobId, clock.t, body()), "signed", "to"],
      [order(id.mac, id.gpu, job(), clock.t, body()), "signed", "job"],
      [{ ...good, signed: { ...good.signed, text: MARK } }, "signed", "job"],
    ];
    for (const [sent, field, reason] of bad) {
      const error = await fails(sends(id.gpu, jobId, MAC(), sent), 422, "invalid_request");
      expect(error.details).toMatchObject({ field, reason, asked: false });
      expect(JSON.stringify(error)).not.toContain(MARK);
    }
    for (const ask of [undefined, "", "short", 5, `${newAsk()}x`, `${newAsk().slice(0, 21)}!`]) {
      expect(await refuses(sends(id.gpu, jobId, MAC(), { ...good, ask }), 422, "invalid_request")).toMatchObject({ field: "ask" });
    }
    await none();
  });

  it("a start by anything but a computer", async () => {
    const { password } = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
    for (const who of [{ token: dep.machine.token }, { cookie: web.cookie }, { token: dep.admin.token }, { basic: ["x", password] }] as Json[]) {
      const res = await start(id.air, {}, job(), who as Who);
      expect([401, 403]).toContain(res.status);
      await res.text();
    }
    await fails(start(id.air, {}, job(), {}), 401, "unauthorized");
    await none();
    expect(await ok(call("GET", "/v1/health"))).toBeTruthy();
  });

  it("the caller itself, a device that is none, and one without the workspace", async () => {
    expect(await refuses(start(id.mac), 422, "invalid_request")).toEqual({ field: "deviceId", reason: "itself" });
    await refuses(start(newId("dev_")), 404, "not_found");
    expect(await refuses(start(id.gpu, { spaceId: newId("spc_") }), 409, "invalid_state")).toEqual({ state: "no_space" });
    air.close();
    air = await connectAir({ paths: { home: "/Users/me", spaces: {} } });
    expect(await refuses(start(id.air), 409, "invalid_state")).toEqual({ state: "no_space" });
    await none();
    await ok(call("DELETE", `/v1/devices/${id.air}`, { cookie: web.cookie }), 204);
    await refuses(start(id.air), 404, "not_found");
  });

  it("a computer that sleeps, or is not connected, and a server on which nobody is heard any more", async () => {
    const { t: since } = clock;
    await sleeps(air);
    clock.t += 1000;
    expect(await refuses(start(id.air), 409, "machine_unavailable")).toMatchObject({ deviceId: id.air, reason: "asleep", since });
    await air.request({ type: "presence.awake" });
    await runs(air, id.air);
    const before = await rows("data_start");
    const at = clock.t;
    await cut(air, id.air);
    clock.t += 1000;
    expect(await refuses(start(id.air), 409, "machine_unavailable")).toEqual({ deviceId: id.air, reason: "offline", since: at });
    clock.t += DAY;
    await alive(mac);
    expect(await refuses(start(id.gpu), 409, "machine_unavailable")).toMatchObject({ deviceId: id.gpu, reason: "offline", since: expect.any(Number) });
    expect(await rows("data_start")).toEqual(before);
  });

  it("a device that cannot run it: why it sleeps comes before what it can", async () => {
    air.close();
    air = await connectAir({ capabilities: ["data"], os: "windows" });
    expect(await refuses(start(id.air), 501, "not_supported")).toEqual({ capability: "job_start", reason: "windows" });
    await sleeps(air);
    expect(await refuses(start(id.air), 409, "machine_unavailable")).toMatchObject({ reason: "asleep" });
    air.close();
    air = await connectAir({ capabilities: ["data"] });
    expect(await refuses(start(id.air), 501, "not_supported")).toEqual({ capability: "job_start", reason: "update" });
    gpu.close();
    gpu = await connectGpu({ capabilities: ["data"] });
    expect(await refuses(start(id.gpu), 501, "not_supported")).toEqual({ capability: "job_start", reason: "update" });
    await none();
    // The word of the device alone counts, whatever system it runs on.
    air.close();
    air = await connectAir({ os: "windows" });
    await runs(air, id.air);
  });
});

it("the command and the name for commits stand nowhere: in no table, no log, no error and no event", async () => {
  const { peer } = await viewer(web.cookie, [`files:${space}`, "status"]);
  const secret = { command: `echo ${MARK}`, git: { name: MARK, email: `${MARK}@example.com` } };
  const texts: string[] = [];
  const jobId = job();
  const good = start(id.gpu, secret, jobId);
  answers(gpu, await gpu.next("job.start"), { state: "runs", jobId, startedAt: 5 });
  texts.push(await (await good).text());
  const bad = start(id.gpu, secret);
  const { id: replyTo } = await gpu.next("job.start");
  gpu.send({ type: "error", replyTo, code: "internal", message: MARK, retryable: false });
  texts.push(await (await bad).text());
  Object.assign(DEFAULTS, { runAskMs: 300 });
  texts.push(await (await start(id.gpu, secret)).text()); // nobody answers
  texts.push(await (await start(id.gpu, { ...secret, seq: "x" })).text());
  Object.assign(DEFAULTS, { runAskMs: askMs });
  await gpu.next("job.start");
  const late = start(id.gpu, secret);
  await gpu.next("job.start");
  await cut(gpu, id.gpu);
  texts.push(await (await late).text());
  texts.push(await (await start(id.gpu, secret)).text());
  // Something in the hub breaks on the way.
  gpu = await connectGpu();
  await withApp((app) => void vi.spyOn(app.keep, "asked").mockImplementationOnce(() => { throw new Error("broken"); }));
  const broken = await start(id.gpu, secret);
  expect(broken.status).toBe(500);
  texts.push(await broken.text());
  await peer.request({ type: "test.probe" });

  expect(texts).toHaveLength(7);
  expect(texts.join("\n")).not.toContain(MARK);
  expect(await everything()).toContain(id.gpu);
  expect(await everything()).not.toContain(MARK);
  expect(JSON.stringify(peer.messages)).not.toContain(MARK);
  await withApp(() => console.log("heard by the test"));
  const lines = printed.flat().map((x) => (x instanceof Error ? `${x.message} ${x.stack}` : typeof x === "string" ? x : JSON.stringify(x))).join("\n");
  expect(lines).toContain("heard by the test");
  expect(lines).not.toContain(MARK);
  peer.close();
});

describe("the row of a start", () => {
  it("is written before the device is asked, keeps its first time, and stays when a later start is refused", async () => {
    const { t: since } = clock;
    const jobId = job();
    const said = start(id.gpu, {}, jobId);
    const asked = await gpu.next("job.start");
    const row = { space, project: expect.any(String), root: "train", device: id.gpu, by: id.mac, since };
    expect(await rows("data_start")).toEqual([row]);
    expect(await rows("data_use")).toEqual([expect.objectContaining({ space, device: id.gpu })]);
    answers(gpu, asked, { state: "runs", jobId, startedAt: clock.t });
    await ok(said);
    clock.t += 60_000;
    for (const p of [mac, gpu, air]) await alive(p);
    await refused(gpu, id.gpu, "full");
    await runs(gpu, id.gpu);
    expect(await rows("data_start")).toEqual([row]);
    // A computer is no server of a session: the files of a project come to it only while it waits.
    await runs(air, id.air);
    expect(await rows("data_use")).toHaveLength(1);
    expect(await rows("data_start")).toHaveLength(2);
  });

  it("goes with the device, and with the computer that asked", async () => {
    await runs(gpu, id.gpu);
    await runs(air, id.air);
    const other = start(id.gpu, {}, job(), { token: airToken });
    const asked = await gpu.next("job.start");
    expect(asked.signed.by).toBe(id.air);
    answers(gpu, asked, { state: "runs", jobId: asked.jobId, startedAt: 5 });
    await ok(other);
    expect(await rows("data_start")).toHaveLength(3);
    await ok(call("DELETE", `/v1/devices/${id.air}`, { cookie: web.cookie }), 204);
    expect(await rows("data_start")).toEqual([expect.objectContaining({ device: id.gpu, by: id.mac })]);
  });

  it("goes with the workspace", async () => {
    await runs(gpu, id.gpu);
    await withApp((app) => app.run(() => app.db.run("INSERT INTO data_start SELECT ?, project, root, device, \"by\", since FROM data_start", newId("spc_"))));
    expect(await rows("data_start")).toHaveLength(2);
    await withApp((app) => app.run(() => app.data.prune()));
    expect(await rows("data_start")).toEqual([expect.objectContaining({ space })]);
  });
});

describe("a start that the device refuses", () => {
  /** The hub plans at most once a second. */
  const planned = async () => {
    for (const p of [mac, air, gpu]) await p.request({ type: "test.probe" });
    clock.t += 1001;
    await withApp((app) => app.run(() => app.data.desk.changed()));
  };
  const orders = async () => (await Promise.all([mac, air, gpu].map((p) => received(p, "data.transfer")))).flat();
  beforeEach(async () => {
    await tells(gpu);
    await tells(mac, { reach: [{ deviceId: id.gpu, ownNetwork: false }] });
    await tells(air);
    await says(mac, big("train/corpus.bin", "c", { size: 40 * GB }));
  });

  it("a computer that takes no commands gets none of the project's big files, and gives none of its own", async () => {
    await refused(air, id.air, "off_here");
    expect(await rows("data_start")).toEqual([]);
    clock.t += 60_000;
    for (const p of [mac, air, gpu]) await alive(p);
    await says(air, big("train/export.bin", "p"));
    await planned();
    expect(await orders()).toEqual([]);
  });

  it("what is on its way already ends", async () => {
    const jobId = job();
    const said = start(id.air, {}, jobId);
    const asked = await air.next("job.start");
    await planned();
    const order = await mac.next("data.transfer");
    expect(order).toMatchObject({ relay: true, transfer: { from: id.mac, to: id.air } });
    mac.send({ type: "ack", replyTo: order.id, result: {} });
    answers(air, await air.next("data.transfer"), {});
    answers(air, asked, { state: "refused", why: "off_here", jobId });
    await ok(said);
    await planned();
    expect(await air.next("data.cancel")).toMatchObject({ transferId: order.transfer.transferId });
    expect(await orders()).toEqual([]);
  });

  it("a server that has nothing of the project so far gets nothing of it", async () => {
    await refused(gpu, id.gpu, "disk");
    for (const table of ["data_start", "data_use"]) expect(await rows(table)).toEqual([]);
    await planned();
    expect(await orders()).toEqual([]);
  });

  it("the job that is there already keeps the row, and so does one that ended", async () => {
    await refused(air, id.air, "same", job(), { jobId: job() });
    expect(await rows("data_start")).toHaveLength(1);
    await refused(gpu, id.gpu, "over");
    expect(await rows("data_start")).toHaveLength(2);
  });

  it.each(["first", "second"])("another start of the project that was taken keeps the row: the refusal comes %s", async (order) => {
    const [no, yes] = [job(), job()];
    const said = [start(id.gpu, {}, no)];
    const asked = [await gpu.next("job.start")];
    said.push(start(id.gpu, { command: "another one" }, yes));
    asked.push(await gpu.next("job.start"));
    const say = [
      () => answers(gpu, asked[0]!, { state: "refused", why: "full", jobId: no }),
      () => answers(gpu, asked[1]!, { state: "waits", waits: "data", jobId: yes, startedAt: clock.t }),
    ];
    if (order === "second") say.reverse();
    for (const [i, answer] of say.entries()) {
      answer();
      await ok(said[order === "second" ? 1 - i : i]!);
    }
    for (const table of ["data_start", "data_use"]) expect(await rows(table)).toHaveLength(1);
    await planned();
    expect((await gpu.next("data.transfer")).transfer).toMatchObject({ from: id.mac, to: id.gpu });
  });

  it("no answer keeps the row, and a refusal of the same id takes it back", async () => {
    const jobId = job();
    const said = start(id.air, {}, jobId);
    const { id: replyTo } = await air.next("job.start");
    air.send({ type: "error", replyTo, code: "unavailable", message: "x", retryable: true });
    await fails(said, 503, "unavailable");
    expect(await rows("data_start")).toHaveLength(1);
    await refused(air, id.air, "off_here", jobId);
    expect(await rows("data_start")).toEqual([]);
  });

  it("a session that was started there meanwhile keeps the project on the server", async () => {
    const jobId = job();
    const said = start(id.gpu, {}, jobId);
    const asked = await gpu.next("job.start");
    await withApp((app) => app.run(() => app.data.sessionOn({ spaceId: space, cwd: "train" } as never, app.devices.get(id.gpu)!, clock.t)));
    answers(gpu, asked, { state: "refused", why: "full", jobId });
    await ok(said);
    expect(await rows("data_start")).toEqual([]);
    expect(await rows("data_use")).toHaveLength(1);
  });

  it("on a day that is used up its word still comes", async () => {
    await free();
    const jobId = job();
    const said = start(id.air, {}, jobId);
    const asked = await air.next("job.start");
    await withApp((app) => void Object.assign(app.quota, { used: FREE_PLAN_DEFAULTS.doRowsWrittenPerDay }));
    await withApp((app) => void vi.spyOn(app.db, "run").mockImplementation(() => { throw new FilesError("platform_quota_exceeded", "x"); }));
    answers(air, asked, { state: "refused", why: "off_here", jobId });
    expect(await word(said)).toEqual({ state: "refused", why: "off_here", jobId });
  });
});

describe("what a server deleted itself", () => {
  const A = { files: 1, bytes: 3 * GB, folder: "train/data", from: "" };
  beforeEach(async () => {
    await tells(gpu);
    await tells(mac, { reach: [{ deviceId: id.gpu, ownNetwork: false }] });
    await says(mac, big("train/data/a.bin", "a", { size: 3 * GB }), big("other/data/b.bin", "b"));
    await runs(gpu, id.gpu);
    await runs(gpu, id.gpu, { cwd: "other" });
    await says(gpu, big("train/data/a.bin", "a", { size: 3 * GB }), big("other/data/b.bin", "b"), big("train/checkpoints/1.pt", "1"), big("train/data/made.bin", "m"));
    await says(mac, big("train/checkpoints/1.pt", "1"), big("train/data/made.bin", "m"));
    const gone = (path: string) => ({ spaceId: space, op: "delete", path, kind: "file", base: 1 });
    await says(gpu, ...["train/data/a.bin", "other/data/b.bin", "train/checkpoints/1.pt", "train/data/made.bin"].map(gone));
    clock.t += 60_000;
    for (const p of [mac, gpu, air]) await alive(p);
    await received(gpu, "data.transfer");
  });
  const lacks = (cwd = "train") => missing(dep.machine.token, `cwd=${cwd}`);

  it("stays away, and comes again for a new start: not the results that it made itself, and nothing of another project", async () => {
    expect(await lacks()).toMatchObject({ files: 0, bytes: 0 });
    await runs(gpu, id.gpu);
    expect(await lacks()).toMatchObject({ ...A, files: 2, bytes: 4 * GB, from: id.mac });
    expect((await gpu.next("data.transfer")).transfer.set.path).toMatch(/^train\/data\//);
    expect(await lacks("other")).toMatchObject({ files: 0, bytes: 0 });
  });

  it("stays away when the start was refused", async () => {
    await refused(gpu, id.gpu, "full");
    expect(await lacks()).toMatchObject({ files: 0, bytes: 0 });
  });

  it("stays away when the job of the new start deletes it", async () => {
    await runs(gpu, id.gpu);
    await says(gpu, big("train/data/a.bin", "a", { size: 3 * GB }));
    await says(gpu, { spaceId: space, op: "delete", path: "train/data/a.bin", kind: "file", base: 1 });
    expect(await lacks()).toMatchObject({ files: 1, bytes: GB });
  });
});

describe("the big files of a start, through the whole hub", () => {
  beforeEach(async () => {
    await tells(gpu);
    await tells(mac, { reach: [{ deviceId: id.gpu, ownNetwork: false }] });
    await tells(air);
  });

  it("a server sees what it lacks, and the caller then what is still there", async () => {
    await says(mac, big("train/data/a.bin", "a", { size: 3 * GB }));
    await runs(gpu, id.gpu);
    expect(await missing(dep.machine.token, "cwd=train")).toEqual({ files: 1, bytes: 3 * GB, folder: "train/data", from: id.mac });
    await says(gpu, big("train/data/a.bin", "a", { size: 3 * GB }));
    expect(await missing(dep.machine.token, "cwd=train")).toEqual({ files: 0, bytes: 0 });
    clock.t += 1;
    await says(gpu, big("train/checkpoints/last.pt", "l"));
    expect(await missing(dep.laptop.token, `cwd=train&on=${id.gpu}`)).toMatchObject({ files: 1, bytes: GB, folder: "train/checkpoints", from: id.gpu });
    expect(await missing(dep.machine.token, `cwd=train&on=${id.gpu}`)).toMatchObject({ files: 1 });
    await fails(call("GET", `/v1/data/missing?spaceId=${space}&cwd=train&on=${id.air}`, MAC()), 404, "not_found");
    await fails(call("GET", `/v1/data/missing?spaceId=${space}&cwd=train`, { cookie: web.cookie }), 403, "forbidden");
  });

  it("a computer that waits gets the room of a start, and only while it waits", async () => {
    // It has the room, and not for what comes by itself.
    await tells(air, { disks: [disk({ free: 100 * GB, reserve: 10 * GB })] });
    await says(mac, big("train/data/a.bin", "a", { size: 85 * GB }));
    await runs(air, id.air);
    expect((await missing(airToken, "cwd=train")).why).toBeUndefined();
    const running = () => withApp((app) => (app.data as unknown as { projects(s: string): Json[] }).projects(space).find((p) => p.root === "train")!.on.some((d: Json) => d.deviceId === id.air && d.running));
    expect(await running()).toBe(true);
    clock.t += 2 * DEFAULTS.runDataAskMs + 1;
    expect(await running()).toBe(false);
    // What the caller asks about the results makes nobody wait.
    for (const p of [mac, gpu, air]) await alive(p);
    await missing(airToken, `cwd=train&on=${id.air}`);
    expect(await running()).toBe(false);
  });

  it("a start names no databases any more: what stands beside the signed text counts for nothing", async () => {
    await says(mac, big("train/data/app.db", "yesterday"));
    const jobId = job();
    const said = sends(id.gpu, jobId, MAC(), { ...order(id.mac, id.gpu, jobId, clock.t, body()), databases: ["train/data/app.db"] });
    answers(gpu, await gpu.next("job.start"), { state: "runs", jobId, startedAt: 5 });
    await ok(said);
    expect(await withApp((app) => [...app.data.desk.records.all(space)].filter((r) => r.open))).toEqual([]);
  });

  it("a server that only asks gets no project", async () => {
    await says(mac, big("train/data/a.bin", "a"));
    expect(await missing(dep.machine.token, "cwd=train")).toMatchObject({ files: 1 });
    expect(await withApp((app) => (app.data as unknown as { projects(s: string): Json[] }).projects(space).flatMap((p) => p.on))).toEqual([]);
  });

  it("a file that only a third computer has holds nothing up: the answer names it", async () => {
    await says(air, big("train/checkpoints/old.pt", "old", { size: 2 * GB }));
    await says(mac, big("train/data/a.bin", "a"));
    await runs(gpu, id.gpu);
    const elsewhere = { files: 1, bytes: 2 * GB, folder: "train/checkpoints", from: id.air };
    expect(await missing(dep.machine.token, "cwd=train")).toMatchObject({ files: 1, bytes: GB, elsewhere });
    await says(gpu, big("train/data/a.bin", "a"));
    expect(await missing(dep.machine.token, "cwd=train")).toEqual({ files: 0, bytes: 0, elsewhere });
  });
});

describe("the free day", () => {
  it("a start costs few rows, the same one again none, and ten hours of waiting none either", async () => {
    await free();
    await tells(gpu);
    await tells(mac);
    const cost = async (what: () => Promise<unknown>) => {
      const a = await used();
      await what();
      const b = await used();
      return { rows: b.used - a.used, requests: Math.round((b.requests - a.requests) * 100) / 100 };
    };
    const first = await cost(() => runs(gpu, id.gpu));
    const again = await cost(() => runs(gpu, id.gpu));
    await says(mac, big("train/data/a.bin", "a", { size: 28 * GB }));
    await missing(dep.machine.token, "cwd=train");
    const wait = { rows: 0, requests: 0 };
    const asks = (10 * 3_600_000) / DEFAULTS.runDataAskMs;
    for (let i = 0; i < asks; i++) {
      clock.t += DEFAULTS.runDataAskMs;
      if (clock.t % DAY < DEFAULTS.runDataAskMs) await free(); // a new day of the plan counts from nothing
      for (const p of [mac, gpu]) await alive(p);
      const one = await cost(() => missing(dep.machine.token, "cwd=train"));
      wait.rows += one.rows;
      wait.requests += one.requests;
    }
    log(`one start: ${JSON.stringify(first)}, again: ${JSON.stringify(again)}, ten hours of ${asks} questions: ${JSON.stringify(wait)}`);
    expect(first.rows).toBeLessThanOrEqual(10);
    expect(again.rows).toBeLessThanOrEqual(2);
    expect(again.requests).toBeLessThanOrEqual(2);
    expect(wait.rows).toBeLessThanOrEqual(asks / 10);
    expect(wait.requests).toBeLessThanOrEqual(2 * asks);
  });

  it("a day that is used up refuses the start with the time at which it goes on, and nothing reaches the device", async () => {
    await free(FREE_PLAN_DEFAULTS.doRowsWrittenPerDay);
    const res = await start(id.gpu);
    const resetAt = Math.ceil((clock.t + 1) / DAY) * DAY;
    expect(res.headers.get("Retry-After")).toBe(String(Math.ceil((resetAt - clock.t) / 1000)));
    expect((await fails(res, 503, "platform_quota_exceeded")).details).toEqual({ quota: "doRowsWrittenPerDay", resetAt, retryAfterMs: resetAt - clock.t, asked: false });
    // Before every other check, and the same where the day ends in the middle of the request.
    expect((await fails(start(id.gpu, { cwd: "/etc" }, "job_x"), 503, "platform_quota_exceeded")).details).toMatchObject({ asked: false });
    expect(await received(gpu, "job.start")).toEqual([]);
    expect(await missing(dep.machine.token, "cwd=train")).toEqual({ files: 0, bytes: 0 }); // reads go on
  });

  it("a day that ends with the row of the start refuses it too, before anybody is asked", async () => {
    await free();
    await withApp((app) => void vi.spyOn(app.db, "run").mockImplementationOnce(() => { throw new FilesError("platform_quota_exceeded", "x", { quota: "doRowsWrittenPerDay" }); }));
    expect((await fails(start(id.gpu), 503, "platform_quota_exceeded")).details).toEqual({ quota: "doRowsWrittenPerDay", asked: false });
    expect(await received(gpu, "job.start")).toEqual([]);
  });
});
