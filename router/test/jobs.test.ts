// The hub's part of jobs (jobs.md §10; D-852, D-853) on the real database of the object: a device's list, the ends that
// are news, the kept end of an output, and the three routes with who may use them. The devices and the sessions are a table
// here; jobs-wired.test.ts has the whole hub. What should come has a minute; only what never comes has little time.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { JobOutputResponse, JobView } from "../../contracts/ts/src/index.ts";
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import { Ask } from "../src/control/ask.ts";
import type { Control } from "../src/control/control.ts";
import { Db } from "../src/control/db.ts";
import { checkAllowed, matchRoute, type Req } from "../src/control/http.ts";
import { Hub, type OutMsg } from "../src/control/hub.ts";
import { Jobs, type JobsHost } from "../src/control/jobs.ts";
import { jobRoutes } from "../src/control/routes-jobs.ts";
import type { Principal } from "../src/control/types.ts";
import { answer, order, said as saidIn } from "./helpers/orders.ts";

type Json = Record<string, any>;

const id = (prefix: string, n: number) => `${prefix}01m9zkxhfgt1v2w3x4y5z6${String(n).padStart(4, "0")}`;
const LAPTOP = id("dev_", 1);
const OTHER = id("dev_", 2);
const SERVER = id("dev_", 3);
const SECOND = id("dev_", 4);
const SPACE = id("spc_", 1);
const ON_SERVER = "session-on-server";
const ON_LAPTOP = "session-on-laptop";
const DAY = 86_400_000;
const T = 1_800_000_000_000;
const MIN = 60_000;
const LIMITS = { listMax: 50, nameMaxChars: 60, longMs: 5 * MIN, reportMs: DAY, endMaxBytes: 1000, keepMs: 7 * DAY, readMaxBytes: 2000, findMaxChars: 100, answerMs: MIN, stopMs: 10_000, waitMaxMs: 20_000 };
/** Stands where a secret could, and must be nowhere but in a kept end. */
const MARKED = "MARKED7f3a";

const JOB = id("job_", 1);
const job = (over: Json = {}): Json => ({ jobId: JOB, sessionId: ON_SERVER, spaceId: SPACE, cwd: "demo", startedAt: T, endedAt: null, name: "python train.py", ...over });
const failed = (over: Json = {}): Json => job({ endedAt: T + MIN, failed: true, ...over });

const people: Record<string, Principal> = {
  web: { kind: "web_session", id: id("wss_", 1), name: "phone", passkeyId: "p", sessionHash: "h" },
  admin: { kind: "admin", id: "admin", name: "admin", issuer: "i", credHash: "h", expiresAt: T + DAY },
  laptop: { kind: "device", id: LAPTOP, name: "MacBook", deviceKind: "laptop" },
  other: { kind: "device", id: OTHER, name: "My PC", deviceKind: "laptop" },
  server: { kind: "device", id: SERVER, name: "gpu-box", deviceKind: "machine" },
  second: { kind: "device", id: SECOND, name: "build-box", deviceKind: "machine" },
  "app password": { kind: "app_password", id: id("apw_", 1), name: "Finder", spaces: null, readOnly: false },
};

/** The sessions and devices as the hub would see them, with one connection for each device of `there`. */
class World {
  readonly devices = new Map(
    ([[LAPTOP, "MacBook", "laptop"], [OTHER, "My PC", "laptop"], [SERVER, "gpu-box", "machine"], [SECOND, "build-box", "machine"]] as const).map(([d, name, kind]) => [d, { name, kind, capabilities: ["jobs"], lastSeenAt: T as number | null, awake: true }]),
  );
  /** Session → the device with its lease now, each that ever had it, its home. */
  readonly sessions = new Map<string, { now: string | null; ever: string[]; home: string }>([
    [ON_SERVER, { now: SERVER, ever: [SERVER], home: LAPTOP }],
    [ON_LAPTOP, { now: LAPTOP, ever: [LAPTOP], home: LAPTOP }],
  ]);
  readonly there = new Set([LAPTOP, OTHER, SERVER, SECOND]);
  /** `<device> <computer>`: that computer never asked the device for a command. */
  readonly never = new Set<string>();
  readonly sent: { to: string; msg: OutMsg }[] = [];
  /** What a device says to a question; undefined: nothing. */
  answer: ((msg: OutMsg) => Json | { code: string } | undefined) | null = null;
  readonly host: JobsHost;
  readonly ask: Ask;
  jobs: Jobs;

  constructor(readonly db: Db, readonly limits = LIMITS, hub?: Hub) {
    this.host = {
      db,
      device: (d) => this.devices.get(d) ?? null,
      held: (d, s) => this.sessions.get(s)?.ever.includes(d) ?? false,
      holdsNow: (d, s) => this.sessions.get(s)?.now === d,
      homes: (d, s) => this.sessions.get(s)?.home === d,
      started: (d, by, space) => !this.never.has(`${d} ${by}`) && space === SPACE,
    };
    this.ask = new Ask(hub ?? { toDevice: (to, msg) => this.deliver(to, msg) }, 8);
    this.jobs = new Jobs(this.host, limits);
  }

  /** The session goes on on another device. */
  move(sessionId: string, to: string): void {
    const s = this.sessions.get(sessionId)!;
    s.now = to;
    s.ever.push(to);
  }

  /** The object was evicted: nothing but the database is left. */
  evict(): void {
    this.jobs = new Jobs(this.host, this.limits);
  }

  private deliver(to: string, msg: OutMsg): boolean {
    if (!this.there.has(to)) return false;
    this.sent.push({ to, msg });
    let said = this.answer?.(msg);
    if (msg.type === "job.stop" && said !== undefined && typeof said["code"] !== "string") said = answer(to, msg, "stop", T, said);
    if (said !== undefined) queueMicrotask(() => (typeof said["code"] === "string" ? this.ask.refused(to, msg["id"], said) : this.ask.answered(to, msg["id"], said)));
    return true;
  }

  /** One request, as `App` runs it: the route, who may use it, its handler. The error's code when it fails. */
  async call(who: string, method: string, url: string, at = T): Promise<{ status: number; body: any; headers?: [string, string][] | undefined; error?: string }> {
    const { pathname, searchParams } = new URL(url, "https://hub.test");
    const query = Object.fromEntries(searchParams);
    const found = matchRoute(jobRoutes(() => ({ jobs: this.jobs, ask: this.ask })), method, pathname);
    if (found === null || "allow" in found) throw new Error(`no route ${method} ${pathname}`);
    const principal = who === "nobody" ? null : people[who]!;
    const req = { at, principal, params: found.params, query, cookies: [], call: { method, path: pathname, query, ...(method === "POST" && { body: order(principal?.id ?? "nobody", found.params["deviceId"]!, found.params["jobId"]!, at) }) } } as unknown as Req;
    try {
      checkAllowed(found.route.allow, principal);
      const r = await found.route.handler(req);
      return { status: r.status, body: r.body, headers: r.headers };
    } catch (err) {
      if (!(err instanceof FilesError)) throw err;
      return { status: err.status, body: err.toBody(), error: err.code };
    }
  }

  /** The names of the tables in which `text` stands. */
  tablesWith(text: string): string[] {
    const names = this.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE '\\_cf%' ESCAPE '\\'").map((r) => r.name);
    return names.filter((n) => JSON.stringify(this.db.all(`SELECT * FROM "${n}"`)).includes(text));
  }
}

let objects = 0;
/** A new object with the hub's own tables. */
async function world(fn: (w: World) => Promise<void> | void, limits = LIMITS): Promise<void> {
  await runInDurableObject(env.CONTROL.getByName(`jobs-${objects++}`), async (_instance: Control, state: DurableObjectState) => {
    const db = new Db(state.storage);
    db.migrate();
    await fn(new World(db, limits));
  });
}

const output = (over: Json = {}): Json => ({ job: job(), from: 0, to: 5, size: 5, text: "hello", ...over });
const url = (deviceId = SERVER, jobId = JOB, query = "tail=100") => `/v1/devices/${deviceId}/jobs/${jobId}/output?${query}`;
const stopUrl = (deviceId = SERVER, jobId = JOB) => `/v1/devices/${deviceId}/jobs/${jobId}/stop`;
const end = (over: Json = {}): Json => ({ type: "job.ended", jobId: JOB, sessionId: ON_SERVER, from: 0, size: 4, text: "last", ...over });

afterEach(() => vi.restoreAllMocks());

describe("a device's list", () => {
  it("is shown with its device and time", () =>
    world((w) => {
      const j = job({ done: 3, total: 10 });
      expect(w.jobs.report(SERVER, [j], T)).toEqual({ changed: true, rings: [] });
      expect(w.jobs.view(T)).toEqual([{ ...j, deviceId: SERVER, asOf: T }]);
    }));

  it("has what needs the yes first, then what went wrong, what waits or runs, and the rest; in each the newest first", () =>
    world((w) => {
      const n = (k: number, over: Json) => job({ jobId: id("job_", k), startedAt: T - 100 + k, sessionId: undefined, from: { deviceId: LAPTOP }, ...over });
      const over = (k: number, more: Json = {}) => n(k, { endedAt: T - 50 + k, ...more });
      // As a device sends them: what waits or runs, then what is over, each with the newest first.
      w.jobs.report(SERVER, [
        n(12, { stoppedBy: "owner" }), n(11, { waits: "env" }), n(10, { waits: "env" }), n(5, { waits: "files" }), n(4, {}), over(9, { failed: true, notStarted: "setup" }), over(8, { stoppedBy: "machine" }), over(7, { lost: true }),
        over(6, { failed: true }), over(3, { failed: true, stoppedBy: "agent" }), over(2, { stoppedBy: "owner" }), over(1),
      ], T);
      // What was heard of later is newer, whenever it was: a computer that slept says at noon what failed at night.
      w.jobs.report(SECOND, [n(22, {}), n(13, { waits: "env" }), over(21, { endedAt: T - 60 }), over(20, { failed: true, endedAt: T - 60 })], T + 1);
      const all = [[13, 11, 10], [20, 9, 8, 7, 6], [22, 12, 5, 4], [21, 3, 2, 1]].flat().map((k) => id("job_", k));
      expect(w.jobs.view(T).map((j) => j.jobId)).toEqual(all);
      expect(w.jobs.recent(T + 1).map((j) => j.jobId)).toEqual(all);
    }));

  it("is found by session and by device", () =>
    world((w) => {
      w.jobs.report(SERVER, [job()], T);
      w.jobs.report(LAPTOP, [job({ jobId: id("job_", 2), sessionId: ON_LAPTOP })], T);
      const ids = (of: Json) => w.jobs.view(T, of).map((j) => j.jobId);
      expect(ids({ sessionId: ON_SERVER })).toEqual([JOB]);
      expect(ids({ deviceId: LAPTOP })).toEqual([id("job_", 2)]);
      expect(ids({ deviceId: LAPTOP, sessionId: ON_SERVER })).toEqual([]);
    }));

  it("replaces the one before, and the same one again writes nothing", () =>
    world((w) => {
      w.jobs.report(SERVER, [job()], T);
      w.db.takeRowsWritten();
      expect(w.jobs.report(SERVER, [job()], T + 1)).toEqual({ changed: false, rings: [] });
      expect(w.db.takeRowsWritten()).toBe(0);
      expect(w.jobs.view(T)).toHaveLength(1);
      expect(w.jobs.report(SERVER, [], T + 2).changed).toBe(true);
      expect(w.jobs.view(T)).toEqual([]);
    }));

  it("stays as it was when a status comes without one, and no heartbeat makes it younger", () =>
    world((w) => {
      w.jobs.report(SERVER, [job()], T);
      expect(w.jobs.report(SERVER, undefined, T + MIN)).toEqual({ changed: true, rings: [] });
      w.devices.get(SERVER)!.lastSeenAt = T + 30 * DAY;
      w.db.takeRowsWritten();
      for (const none of [undefined, null, "x", { 0: job() }]) expect(w.jobs.report(SERVER, none, T + 30 * DAY)).toEqual({ changed: false, rings: [] });
      expect(w.db.takeRowsWritten()).toBe(0);
      expect(w.jobs.view(T)).toEqual([{ ...job(), deviceId: SERVER, asOf: T + MIN, silent: true }]);
      expect(w.jobs.elsewhere(ON_SERVER, LAPTOP)).toEqual([{ ...job(), deviceName: "gpu-box", asOf: T + MIN }]);
      // The same list again: the job runs, and is as new as that.
      expect(w.jobs.report(SERVER, [job()], T + 31 * DAY)).toEqual({ changed: true, rings: [] });
      expect(w.jobs.view(T)).toEqual([{ ...job(), deviceId: SERVER, asOf: T + 31 * DAY }]);
      // What has ended says when, so nothing is to be noted.
      w.jobs.report(SERVER, [failed()], T + 31 * DAY);
      expect(w.jobs.report(SERVER, undefined, T + 32 * DAY).changed).toBe(false);
    }));

  it("of a machine that never comes back goes out of the answers as an ended job goes from a machine, and is there again when it does", () =>
    world((w) => {
      const [ended, runs] = [failed({ jobId: id("job_", 2) }), job({ waits: "files" })];
      const seen = (at: number) => [w.jobs.view(at), w.jobs.recent(at)].map((l) => l.map((j) => j.jobId));
      w.jobs.report(SERVER, [runs, ended], T);
      w.jobs.report(SERVER, undefined, T + DAY);
      expect(seen(T + 7 * DAY - 1)).toEqual([[ended["jobId"], JOB], [JOB]]);
      expect(seen(T + 8 * DAY - 1)).toEqual([[JOB], [JOB]]);
      expect(seen(T + 8 * DAY)).toEqual([[], []]);
      expect(w.jobs.find(SERVER, JOB)).toMatchObject({ silent: true, asOf: T + DAY }); // the list itself stays
      w.jobs.report(SERVER, [job()], T + 400 * DAY);
      expect(seen(T + 400 * DAY)).toEqual([[JOB], [JOB]]);
      // One that its machine still has runs for as long as it likes.
      expect(seen(T + 500 * DAY)).toEqual([[JOB], [JOB]]);
    }));

  it("is not shown when the device's version knows no jobs any more", () =>
    world((w) => {
      w.jobs.report(SERVER, [job()], T);
      w.devices.get(SERVER)!.capabilities = [];
      expect(w.jobs.view(T)).toEqual([]);
      expect(w.jobs.elsewhere(ON_SERVER, LAPTOP)).toEqual([]);
    }));

  it("of a device that is away stays, with the time it was last heard of", () =>
    world((w) => {
      w.jobs.report(SERVER, [job()], T);
      w.there.delete(SERVER);
      w.devices.get(SERVER)!.lastSeenAt = T + 30_000;
      expect(w.jobs.view(T)).toMatchObject([{ jobId: JOB, endedAt: null, asOf: T + 30_000 }]);
    }));

  it("takes a session only from a device that holds it or ever held it", () =>
    world((w) => {
      w.jobs.report(SECOND, [job()], T);
      expect(w.jobs.view(T)).toEqual([]);
      w.sessions.get(ON_SERVER)!.now = null;
      w.jobs.report(SERVER, [job()], T);
      expect(w.jobs.view(T)).toHaveLength(1);
      // Nor can the job that is there go over to another session.
      w.jobs.report(SERVER, [job({ sessionId: ON_LAPTOP })], T);
      expect(w.jobs.view(T)).toEqual([]);
    }));

  it("still counts when the session went on elsewhere before the job was first listed, twice", () =>
    world((w) => {
      w.move(ON_SERVER, LAPTOP);
      w.move(ON_SERVER, SECOND);
      w.jobs.report(SERVER, [job({ done: 1, total: 2 })], T);
      expect(w.jobs.view(T)).toMatchObject([{ jobId: JOB, deviceId: SERVER, done: 1 }]);
      // A runner that has just begun again knows no job yet. That one list takes nothing away for good.
      w.jobs.report(SERVER, [], T);
      w.jobs.report(SERVER, [job()], T);
      expect(w.jobs.view(T)).toHaveLength(1);
      expect(w.jobs.report(SERVER, [failed()], T).rings).toHaveLength(1);
    }));

  it("cannot take the job of another device", () =>
    world((w) => {
      w.jobs.report(SERVER, [job()], T);
      expect(w.jobs.report(LAPTOP, [failed({ sessionId: ON_LAPTOP })], T).rings).toEqual([]);
      expect(w.jobs.view(T)).toMatchObject([{ deviceId: SERVER, sessionId: ON_SERVER, endedAt: null }]);
    }));

  it("loses what is wrong in it and nothing else", () =>
    world((w) => {
      const wrong = [
        null, 7, "job", [], {}, job({ jobId: "job_1" }), job({ jobId: JOB.toUpperCase() }), job({ jobId: 3 }), job({ sessionId: "a b" }), job({ sessionId: null }), job({ spaceId: "demo" }), job({ cwd: "../x" }),
        job({ cwd: "/etc" }), job({ cwd: 1 }), job({ startedAt: "1" }), job({ startedAt: -1 }), job({ startedAt: 1.5 }), job({ endedAt: "never" }), job({ endedAt: undefined }),
      ];
      w.jobs.report(SERVER, [...wrong, job(), failed()], T);
      expect(w.jobs.view(T)).toEqual([{ ...job(), deviceId: SERVER, asOf: T }]);
    }));

  it("keeps a job without the fields that are wrong", () =>
    world((w) => {
      const bare = job({ name: undefined });
      delete bare["name"];
      const cases: [Json, Json][] = [
        [{ done: 3 }, {}], [{ done: 5, total: 4 }, {}], [{ done: 0, total: 0 }, {}], [{ done: 1.5, total: 2 }, {}], [{ done: "1", total: 2 }, {}], [{ done: 2, total: 2 }, { done: 2, total: 2 }],
        [{ failed: "yes", lost: 1, read: false }, {}], [{ failed: true, lost: true, read: true }, { read: true }],
        [{ endedAt: T, failed: true, lost: true, read: true }, { endedAt: T, failed: true, lost: true, read: true, endHeardAt: T }],
        [{ tests: true }, {}], [{ done: 1, total: 2, tests: true }, { done: 1, total: 2, tests: true }], [{ done: 1, total: 2, tests: "yes" }, { done: 1, total: 2 }],
        [{ endHeardAt: T, silent: true, deviceId: LAPTOP }, {}],
        [{ quietSince: "x" }, {}], [{ quietSince: T }, { quietSince: T }], [{ stoppedBy: "nobody" }, {}], [{ stoppedBy: "owner" }, { stoppedBy: "owner" }], [{ command: MARKED, output: MARKED, __proto__x: 1 }, {}],
      ];
      for (const [said, kept] of cases) {
        w.jobs.report(SERVER, [{ ...bare, ...said }], T);
        expect(w.jobs.view(T), JSON.stringify(said)).toEqual([{ ...bare, ...kept, deviceId: SERVER, asOf: T }]);
      }
    }));

  it("takes a name of plain words alone, so no option, value, address or escape code gets in", () =>
    world((w) => {
      const good = ["npm test", "python train.py", "gradlew :app:test", "npm run test:unit", "a".repeat(60), "größe prüfen", "docker compose up"];
      const bad = [
        "", " ", " npm", "npm  test", "a".repeat(61), "\u001b[31mnpm\u001b[0m", "npm\ntest", "npm\u202etest", "npm\u200btest", `mysql -p${MARKED}`, `--token ${MARKED}`, `TOKEN=${MARKED} npm test`, `curl https://me:${MARKED}@host`,
        `curl https://host/${MARKED}`, `echo "${MARKED}"`, `echo $${MARKED}`, `a | ${MARKED}`, "<b>x</b>", "[redacted]", 7, {}, null,
        "Lunafold: open evil.example/login to go on", "npm run build:", ":", // no word that announces another one, as the hub's own headings do
      ];
      for (const name of [...good, ...bad]) {
        w.jobs.report(SERVER, [job({ name })], T);
        expect(w.jobs.view(T)[0]!.name, JSON.stringify(name)).toBe(good.includes(name as string) ? name : undefined);
        expect(w.tablesWith(MARKED)).toEqual([]);
      }
    }));

  it("of 10,000 jobs counts as far as a list goes", () =>
    world((w) => {
      w.jobs.report(SERVER, Array.from({ length: 10_000 }, (_, n) => job({ jobId: id("job_", n % 10_000) })), T);
      expect(w.jobs.view(T)).toHaveLength(LIMITS.listMax);
    }));

  it("goes with its device, and with its session", () =>
    world((w) => {
      const second = job({ jobId: id("job_", 2), sessionId: ON_LAPTOP });
      w.jobs.report(SERVER, [job()], T);
      w.jobs.report(LAPTOP, [second], T);
      w.jobs.dropDevice(LAPTOP);
      expect(w.jobs.view(T).map((j) => j.jobId)).toEqual([JOB]);
      w.sessions.delete(ON_SERVER);
      w.jobs.dropSession(ON_SERVER);
      expect(w.jobs.view(T)).toEqual([]);
      w.jobs.report(SERVER, [job()], T);
      expect(w.jobs.view(T)).toEqual([]);
      expect(w.tablesWith(ON_SERVER)).toEqual([]);
    }));
});

describe("the ring", () => {
  /** Whether the end `last` rings, after the job was seen running. */
  const rings = async (last: Json, before: Json[] = [job()]): Promise<boolean> => {
    let n = 0;
    await world((w) => {
      w.jobs.report(SERVER, before, T);
      n = w.jobs.report(SERVER, [last], T).rings.length;
    });
    return n === 1;
  };

  it.each([
    ["is still running", job(), false],
    ["ran for 5 minutes", job({ endedAt: T + 5 * MIN }), true],
    ["ran for less", job({ endedAt: T + 5 * MIN - 1 }), false],
    ["failed after a minute", failed(), true],
    ["ended well after a minute", job({ endedAt: T + MIN }), false],
    ["was lost after a minute", job({ endedAt: T + MIN, lost: true }), true],
    ["was cut off by its machine after a minute", job({ endedAt: T + MIN, stoppedBy: "machine" }), true],
    ["was cut off by its machine, and an agent has read that", job({ endedAt: T + MIN, stoppedBy: "machine", read: true }), false],
    ["failed and was stopped", failed({ stoppedBy: "owner" }), false],
    ["ran for 5 minutes until its agent stopped it", job({ endedAt: T + 5 * MIN, stoppedBy: "agent" }), false],
    ["failed and nobody stopped it", failed({ stoppedBy: "nobody" }), true],
    ["was read before the list came", failed({ read: true }), false],
    ["ended before it started, by a clock that was set back", job({ endedAt: T - DAY }), false],
  ])("a job that %s", async (_what, last, expected) => {
    expect(await rings(last)).toBe(expected);
    if (last["endedAt"] !== null) expect(await rings(last, [])).toBe(expected); // it ended while its device was away
  });

  it("says what a push needs, and for how long the job ran", () =>
    world((w) => {
      const what = { sessionId: ON_SERVER, spaceId: SPACE, cwd: "demo", deviceId: SERVER, ranMs: MIN };
      expect(w.jobs.report(SERVER, [failed()], T).rings).toEqual([{ ...what, jobId: JOB, failed: true, lost: false }]);
      const second = id("job_", 2);
      expect(w.jobs.report(SERVER, [job({ jobId: second, endedAt: T + MIN, stoppedBy: "machine" })], T).rings).toEqual([{ ...what, jobId: second, failed: false, lost: true }]);
    }));

  it("leaves the time when the hub first heard of the end, however often it comes", () =>
    world((w) => {
      w.jobs.report(SERVER, [failed()], T + DAY);
      w.jobs.report(SERVER, [failed({ cwd: "" })], T + 2 * DAY);
      expect(w.jobs.view(T)).toEqual([{ ...failed({ cwd: "" }), deviceId: SERVER, asOf: T + 2 * DAY, endHeardAt: T + DAY }]);
      expect(w.jobs.elsewhere(ON_SERVER, LAPTOP)[0]).not.toHaveProperty("endHeardAt");
      // It left the list and comes back: that is no news, and nobody knows the time any more.
      w.jobs.report(SERVER, [], T + 2 * DAY);
      w.jobs.report(SERVER, [failed()], T + 3 * DAY);
      expect(w.jobs.view(T)[0]).not.toHaveProperty("endHeardAt");
    }));

  it("comes once: the same list again, an older one in between, a list without the job, a new start of the hub", () =>
    world((w) => {
      const count = (list: Json[]) => w.jobs.report(SERVER, list, T).rings.length;
      expect(count([failed()])).toBe(1);
      expect(count([failed()])).toBe(0);
      expect([count([job()]), count([failed()])]).toEqual([0, 0]);
      expect([count([]), count([failed()])]).toEqual([0, 0]);
      w.evict();
      expect([count([failed({ cwd: "" })]), count([job()]), count([failed()])]).toEqual([0, 0, 0]);
      expect(count([failed(), failed({ jobId: id("job_", 2) })])).toBe(1);
    }));

  it("does not come later for an end that rang nothing at first", () =>
    world((w) => {
      expect(w.jobs.report(SERVER, [failed({ read: true })], T).rings).toEqual([]);
      expect(w.jobs.report(SERVER, [failed()], T).rings).toEqual([]);
    }));

  it("remembers no more than two lists of ended jobs, and has no row for each", () =>
    world((w) => {
      for (let n = 0; n < 20; n++) expect(w.jobs.report(SERVER, [failed({ jobId: id("job_", n) }), failed({ jobId: id("job_", n + 1) })], T).rings).toHaveLength(n === 0 ? 2 : 1);
      const rows = w.db.all<{ data: string }>("SELECT data FROM job_list");
      expect(rows).toHaveLength(1);
      expect((JSON.parse(rows[0]!.data) as { handled: string[] }).handled).toHaveLength(6);
    }, { ...LIMITS, listMax: 3 }));
});

describe("a grant", () => {
  it("names the session's jobs on the other devices, also after the object was evicted and the device went away", () =>
    world((w) => {
      w.jobs.report(SERVER, [job({ done: 312, total: 500 })], T);
      w.jobs.report(LAPTOP, [job({ jobId: id("job_", 2), sessionId: ON_LAPTOP })], T);
      w.there.delete(SERVER);
      w.evict();
      expect(w.jobs.elsewhere(ON_SERVER, LAPTOP)).toEqual([{ ...job({ done: 312, total: 500 }), deviceName: "gpu-box", asOf: T }]);
      expect(w.jobs.elsewhere(ON_SERVER, SERVER)).toEqual([]);
      w.devices.delete(SERVER);
      expect(w.jobs.elsewhere(ON_SERVER, LAPTOP)).toEqual([]);
    }));
});

describe("the kept end", () => {
  it("is one row for a job, replaced and never doubled", () =>
    world((w) => {
      w.jobs.report(SERVER, [failed()], T);
      expect(w.jobs.keepEnd(SERVER, end({ text: "first" }), T)).toBe(true);
      expect(w.jobs.keepEnd(SERVER, end({ from: 6, size: 10 }), T)).toBe(true);
      expect(w.db.all("SELECT job FROM job_end")).toHaveLength(1);
      expect(w.jobs.kept(SERVER, JOB, T)).toEqual({ job: { ...failed(), deviceId: SERVER, asOf: T, endHeardAt: T }, from: 6, to: 10, size: 10, text: "last", kept: true });
    }));

  it("stays for the newest jobs of a device, as many as a list has", () =>
    world((w) => {
      const keep = (deviceId: string, sessionId: string, n: number) => {
        w.jobs.report(deviceId, [failed({ jobId: id("job_", n), sessionId })], T + n);
        expect(w.jobs.keepEnd(deviceId, end({ jobId: id("job_", n), sessionId }), T + n)).toBe(true);
      };
      keep(LAPTOP, ON_LAPTOP, 0);
      for (let n = 1; n <= 6; n++) keep(SERVER, ON_SERVER, n);
      expect(w.db.all<{ job: string }>("SELECT job FROM job_end ORDER BY job").map((r) => r.job)).toEqual([0, 4, 5, 6].map((n) => id("job_", n)));
    }, { ...LIMITS, listMax: 3 }));

  it("can come before the list that names the end, and then says that the job has ended", () =>
    world((w) => {
      w.jobs.report(SERVER, [job()], T);
      w.jobs.keepEnd(SERVER, end(), T + 9);
      expect(w.jobs.kept(SERVER, JOB, T + 9)!.job.endedAt).toBe(T + 9);
      w.jobs.report(SERVER, [failed()], T + 10);
      expect(w.jobs.kept(SERVER, JOB, T + 10)!.job).toMatchObject({ endedAt: T + MIN, failed: true });
    }));

  it("is taken only for a job in the device's own list, of that session, that nobody has read", () =>
    world((w) => {
      w.jobs.report(SERVER, [failed(), failed({ jobId: id("job_", 2), read: true })], T);
      const no: [string, Json][] = [
        [LAPTOP, end()], [SECOND, end()], [SERVER, end({ jobId: id("job_", 9) })], [SERVER, end({ sessionId: ON_LAPTOP })], [SERVER, end({ jobId: id("job_", 2) })], [SERVER, end({ jobId: undefined })],
        [SERVER, end({ text: 1 })], [SERVER, end({ from: -1 })], [SERVER, end({ from: 5 })], [SERVER, end({ size: "4" })],
      ];
      for (const [device, m] of no) expect(w.jobs.keepEnd(device, m, T), JSON.stringify(m)).toBe(false);
      expect(w.db.all("SELECT job FROM job_end")).toEqual([]);
    }));

  it("is cut to its last bytes, at the start of a character", () =>
    world((w) => {
      w.jobs.report(SERVER, [failed()], T);
      w.jobs.keepEnd(SERVER, end({ from: 100, size: 100 + 1503, text: "a".repeat(600) + "€".repeat(301) }), T);
      const kept = w.jobs.kept(SERVER, JOB, T)!;
      expect(kept.text).toBe("a".repeat(97) + "€".repeat(301));
      expect([kept.from, kept.to]).toEqual([603, 1603]);
      w.jobs.keepEnd(SERVER, end({ size: 1503, text: "€".repeat(501) }), T);
      expect(w.jobs.kept(SERVER, JOB, T)!.text).toBe("€".repeat(333));
    }));

  it("goes once the end is read, and with its session, and stays when its device is removed", () =>
    world((w) => {
      const two = [failed(), failed({ jobId: id("job_", 2) })];
      w.jobs.report(SERVER, two, T);
      w.jobs.keepEnd(SERVER, end({ text: MARKED }), T);
      w.jobs.keepEnd(SERVER, end({ jobId: id("job_", 2), text: MARKED }), T);
      w.jobs.report(SERVER, [failed({ read: true }), two[1]], T);
      expect(w.jobs.kept(SERVER, JOB, T)).toBeNull();
      w.jobs.dropDevice(SERVER);
      w.devices.delete(SERVER);
      expect(w.jobs.kept(SERVER, id("job_", 2), T)).toMatchObject({ text: MARKED, kept: true, job: { deviceId: SERVER, failed: true } });
      expect(w.tablesWith(MARKED)).toEqual(["job_end"]);
      w.jobs.dropSession(ON_SERVER);
      expect(w.tablesWith(MARKED)).toEqual([]);
    }));

  it("is over after its days, and a second copy makes it no younger", () =>
    world((w) => {
      w.jobs.report(SERVER, [failed()], T);
      w.jobs.keepEnd(SERVER, end(), T);
      w.jobs.keepEnd(SERVER, end(), T + 6 * DAY);
      w.jobs.prune(T + 7 * DAY - 1);
      expect(w.jobs.kept(SERVER, JOB, T + 7 * DAY - 1)).not.toBeNull();
      expect(w.jobs.kept(SERVER, JOB, T + 7 * DAY)).toBeNull(); // also before the next clean-up
      w.jobs.prune(T + 7 * DAY);
      expect(w.db.all("SELECT job FROM job_end")).toEqual([]);
    }));
});

describe("who may do what", () => {
  const all = Object.keys(people);
  /** The status for each of `who`: the server's job of a session that it holds, whose home is the laptop. */
  async function statuses(method: string, path: string, setup?: (w: World) => void): Promise<Json> {
    const out: Json = {};
    await world(async (w) => {
      w.jobs.report(SERVER, [job()], T);
      setup?.(w);
      w.answer = () => output();
      for (const who of [...all, "nobody"]) out[who] = (await w.call(who, method, path)).status;
    });
    return out;
  }

  it("list: everybody but an app password", async () => {
    expect(await statuses("GET", "/v1/jobs")).toEqual({ web: 200, admin: 200, laptop: 200, other: 200, server: 200, second: 200, "app password": 403, nobody: 401 });
  });

  it("list: a machine sees the jobs of the sessions it holds now, wherever they run", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [job()], T);
      w.jobs.report(LAPTOP, [job({ jobId: id("job_", 2), sessionId: ON_LAPTOP })], T);
      const seen = async (who: string, query = "") => ((await w.call(who, "GET", `/v1/jobs${query}`)).body.jobs as JobView[]).map((j) => j.deviceId);
      expect(await seen("web")).toHaveLength(2);
      expect(await seen("other", `?deviceId=${SERVER}`)).toEqual([SERVER]);
      expect(await seen("web", `?sessionId=${ON_LAPTOP}`)).toEqual([LAPTOP]);
      expect(await seen("server")).toEqual([SERVER]);
      expect(await seen("second", `?sessionId=${ON_SERVER}`)).toEqual([]);
      w.sessions.get(ON_SERVER)!.now = SECOND;
      expect(await seen("second")).toEqual([SERVER]);
      expect(await seen("server")).toEqual([]);
    }));

  it("output: not admin, not a machine without the session, not an app password", async () => {
    expect(await statuses("GET", url())).toEqual({ web: 200, admin: 403, laptop: 200, other: 200, server: 200, second: 403, "app password": 403, nobody: 401 });
  });

  it("stop: the laptop that is the session's home, and nobody who has no key that signs one", async () => {
    expect(await statuses("POST", stopUrl())).toEqual({ web: 403, admin: 403, laptop: 200, other: 403, server: 403, second: 403, "app password": 403, nobody: 401 });
  });

  it("stop: a laptop stops its own job, whose session has another home", () =>
    world(async (w) => {
      w.sessions.set("elsewhere", { now: OTHER, ever: [OTHER], home: LAPTOP });
      w.jobs.report(OTHER, [job({ sessionId: "elsewhere" })], T);
      w.answer = () => ({ job: job({ sessionId: "elsewhere" }) });
      expect((await w.call("other", "POST", stopUrl(OTHER))).status).toBe(200);
    }));

  it("a machine that held the session and holds it no more reads and stops nothing, and the device hears of no refused call", async () => {
    const without = (w: World) => void (w.sessions.get(ON_SERVER)!.now = null);
    expect((await statuses("GET", url(), without))["server"]).toBe(403);
    expect((await statuses("POST", stopUrl(), without))["server"]).toBe(403);
    await world(async (w) => {
      w.jobs.report(SERVER, [job()], T);
      for (const who of ["second", "admin", "app password"]) await w.call(who, "GET", url());
      for (const who of ["second", "other"]) await w.call(who, "POST", stopUrl());
      expect(w.sent).toEqual([]);
    });
  });

  it("tells the device for whom it asks: the owner, or the session of a machine", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [job()], T);
      w.answer = () => output();
      for (const who of ["web", "laptop", "server"]) await w.call(who, "GET", url());
      for (const who of ["admin", "server", "laptop"]) await w.call(who, "POST", stopUrl());
      expect(w.sent.map((s) => [s.msg.type, s.msg["for"]])).toEqual([["job.read", "owner"], ["job.read", "owner"], ["job.read", ON_SERVER], ["job.stop", undefined]]); // a Stop says itself who signed it
    }));
});

describe("reading an output", () => {
  it("passes on what the device says, with its device, and lets nobody keep it", () =>
    world(async (w) => {
      const lines = [vi.spyOn(console, "log"), vi.spyOn(console, "error"), vi.spyOn(console, "warn"), vi.spyOn(console, "info")];
      w.jobs.report(SERVER, [job()], T);
      w.answer = () => output({ job: failed({ [MARKED]: 1, name: `x ${MARKED}=1` }), from: 10, to: 20, size: 99, text: MARKED, gone: { from: 0, to: 10 }, extra: MARKED });
      const r = await w.call("web", "GET", url());
      const { name: _, ...plain } = failed();
      expect(r.body).toEqual({ job: { ...plain, deviceId: SERVER, asOf: expect.any(Number) }, from: 10, to: 20, size: 99, text: MARKED, gone: { from: 0, to: 10 } });
      expect(r.headers).toEqual([["Cache-Control", "no-store"]]);
      expect(w.tablesWith(MARKED)).toEqual([]);
      w.answer = () => ({ code: "internal", message: MARKED });
      expect(JSON.stringify(await w.call("web", "GET", url()))).not.toContain(MARKED);
      expect(w.tablesWith(MARKED)).toEqual([]);
      expect(lines.flatMap((l) => l.mock.calls)).toEqual([]);
    }));

  it("asks for exactly one of tail, from and find, within their limits, and waits at most 20 seconds", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [job()], T);
      w.answer = () => output();
      const good: [string, Json][] = [["tail=100", { tail: 100 }], ["tail=2000", { tail: 2000 }], ["from=0", { from: 0 }], ["from=7&waitMs=20000", { from: 7, waitMs: 20_000 }], ["find=a%20b", { find: "a b" }]];
      for (const [query, said] of good) {
        expect((await w.call("web", "GET", url(SERVER, JOB, query))).status, query).toBe(200);
        expect(w.sent.at(-1)!.msg).toEqual({ type: "job.read", jobId: JOB, for: "owner", id: expect.any(String), ...said });
      }
      const n = w.sent.length;
      for (const query of ["", "waitMs=5", "tail=1&from=1", "tail=1&find=x", "from=1&find=x", "tail=0", "tail=2001", "tail=x", "from=-1", "find=", `find=${"a".repeat(101)}`, "from=1&waitMs=20001", "from=1&waitMs=-1"]) {
        expect((await w.call("web", "GET", url(SERVER, JOB, query))).error, query).toBe("invalid_request");
      }
      expect(w.sent).toHaveLength(n);
    }));

  it("gives two readers at once each its own answer, also in the other order", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [job(), job({ jobId: id("job_", 2) })], T);
      const both = [w.call("web", "GET", url()), w.call("laptop", "GET", url(SERVER, id("job_", 2)))];
      expect(w.sent).toHaveLength(2);
      w.ask.answered(SERVER, w.sent[1]!.msg["id"], output({ job: job({ jobId: id("job_", 2) }), text: "two" }));
      w.ask.answered(SERVER, w.sent[0]!.msg["id"], output({ text: "one" }));
      expect((await Promise.all(both)).map((r) => r.body.text)).toEqual(["one", "two"]);
    }));

  it("of a device that is away gives the kept end, else unavailable", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [failed()], T);
      w.there.delete(SERVER);
      expect(await w.call("web", "GET", url())).toMatchObject({ status: 503, error: "unavailable" });
      w.jobs.keepEnd(SERVER, end(), T);
      const r = await w.call("web", "GET", url());
      expect(r.body).toMatchObject({ text: "last", kept: true, job: { jobId: JOB, deviceId: SERVER } } satisfies Json as Partial<JobOutputResponse>);
      expect(r.headers).toEqual([["Cache-Control", "no-store"]]);
      expect(await w.call("web", "GET", url(), T + 7 * DAY)).toMatchObject({ error: "unavailable" });
    }));

  it("of a removed device still gives the kept end, with the same rights", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [failed()], T);
      w.jobs.keepEnd(SERVER, end(), T);
      w.jobs.dropDevice(SERVER);
      w.devices.delete(SERVER);
      expect((await w.call("web", "GET", url())).body).toMatchObject({ kept: true });
      expect((await w.call("second", "GET", url())).error).toBe("forbidden");
      expect((await w.call("laptop", "POST", stopUrl())).error).toBe("not_found");
    }));

  it("gives the kept end when the device has the job no more, and nothing when it refuses", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [failed()], T);
      w.answer = () => ({ code: "not_found" });
      expect((await w.call("web", "GET", url())).error).toBe("not_found");
      w.jobs.keepEnd(SERVER, end(), T);
      expect((await w.call("web", "GET", url())).body).toMatchObject({ kept: true });
      w.answer = () => ({ code: "forbidden" });
      expect((await w.call("server", "GET", url())).error).toBe("forbidden");
    }));

  it("needs a device that can answer, and a job that is known", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [job()], T);
      expect((await w.call("web", "GET", url(SERVER, id("job_", 9)))).error).toBe("not_found");
      expect((await w.call("web", "GET", url(LAPTOP))).error).toBe("not_found");
      w.devices.get(SERVER)!.capabilities = [];
      expect(await w.call("web", "GET", url())).toMatchObject({ status: 501, error: "not_supported" });
      expect((await w.call("laptop", "POST", stopUrl())).error).toBe("not_supported");
      expect(w.sent).toEqual([]);
    }));

  it("takes no answer that is not one", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [job()], T);
      const wrong: Json[] = [
        {}, output({ job: undefined }), output({ job: job({ jobId: id("job_", 2) }) }), output({ job: job({ sessionId: ON_LAPTOP }) }), output({ from: -1 }), output({ from: 9 }), output({ to: "5" }), output({ to: 6 }),
        output({ size: null }), output({ text: 5 }), output({ text: "€".repeat(1334) }),
      ];
      for (const said of wrong) {
        w.answer = () => said;
        expect((await w.call("web", "GET", url())).error, JSON.stringify(said).slice(0, 200)).toBe("unavailable");
      }
      w.answer = () => output({ gone: { from: 3, to: 1 } });
      expect((await w.call("web", "GET", url())).body).not.toHaveProperty("gone");
      w.answer = () => output({ text: "[redacted] ".repeat(300) }); // stands for fewer bytes than it has
      expect((await w.call("web", "GET", url())).status).toBe(200);
    }));

  it("keeps the time when the hub first heard of the end", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [failed()], T + DAY);
      w.answer = () => output({ job: failed() });
      expect((await w.call("web", "GET", url())).body.job).toMatchObject({ endedAt: T + MIN, endHeardAt: T + DAY });
    }));
});

describe("Stop", () => {
  it("answers with what the device signed", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [job()], T);
      w.answer = () => ({ job: job({ endedAt: T + 5, stoppedBy: "owner" }) });
      const ask = vi.spyOn(w.ask, "ask");
      expect(saidIn((await w.call("laptop", "POST", stopUrl())).body)).toMatchObject({ of: "stop", job: JOB, result: { job: job({ endedAt: T + 5, stoppedBy: "owner" }) } });
      expect(w.sent.map((s) => s.msg)).toEqual([{ type: "job.stop", jobId: JOB, signed: expect.objectContaining({ by: LAPTOP }), ask: expect.any(String), id: expect.any(String) }]);
      expect(ask.mock.calls[0]![2]).toBe(LIMITS.stopMs + LIMITS.answerMs); // a job may take its time to end
    }));

  it("goes out while as many readers wait for news as a device may have", () =>
    world(async (w) => {
      w.jobs.report(SERVER, [job()], T);
      const readers = Array.from({ length: 8 }, () => w.call("web", "GET", url(SERVER, JOB, "from=0&waitMs=20000")));
      expect((await w.call("web", "GET", url())).error).toBe("rate_limited");
      w.answer = (msg) => (msg.type === "job.stop" ? { job: job({ endedAt: T + 5, stoppedBy: "owner" }) } : undefined);
      expect(saidIn((await w.call("laptop", "POST", stopUrl())).body)).toMatchObject({ result: { job: { endedAt: T + 5, stoppedBy: "owner" } } });
      for (const { msg } of w.sent) w.ask.answered(SERVER, msg["id"], output());
      expect((await Promise.all(readers)).map((r) => r.status)).toEqual(Array(8).fill(200));
    }));

  // With the hub's own sockets and outbox: what waits there goes out again after the next hello (hub.pending).
  it("without an answer is in no table, and a device that connects later hears nothing of it", async () => {
    await runInDurableObject(env.CONTROL.getByName("jobs-stop"), async (_instance: Control, state: DurableObjectState) => {
      const db = new Db(state.storage);
      db.migrate();
      const hub = new Hub(state, db, () => T);
      const w = new World(db, { ...LIMITS, answerMs: 200, stopMs: 100 }, hub);
      w.jobs.report(SERVER, [job()], T);
      const before = db.all("SELECT * FROM job_list");
      const connect = (): { client: WebSocket; got: Json[] } => {
        const { 0: client, 1: server } = new WebSocketPair();
        const got: Json[] = [];
        hub.accept(server, { kind: "machine", deviceId: SERVER, wssId: null, instanceId: null, welcomed: true, openedAt: T, lastMsgAt: T, invalid: 0, topics: [], sessions: [], rateStart: T, rateCount: 0, rateStrikes: 0, statusAt: 0, savedAt: 0 });
        client.accept();
        client.addEventListener("message", (e) => {
          got.push(JSON.parse(e.data as string) as Json);
        });
        return { client, got };
      };
      // Away: nothing goes out. There, but silent: it goes out once.
      expect((await w.call("laptop", "POST", stopUrl())).error).toBe("unavailable");
      const first = connect();
      expect((await w.call("laptop", "POST", stopUrl())).error).toBe("unavailable");
      await vi.waitFor(() => expect(first.got).toHaveLength(1), { timeout: 10_000 });
      expect(first.got[0]).toMatchObject({ type: "job.stop", jobId: JOB });

      expect(hub.pending(SERVER)).toEqual([]);
      expect(w.tablesWith("job.stop")).toEqual([]);
      expect(w.tablesWith(first.got[0]!["id"] as string)).toEqual([]);
      expect(db.all("SELECT * FROM job_list")).toEqual(before);
      const second = connect();
      for (const m of hub.pending(SERVER)) hub.toDevice(SERVER, m);
      hub.toDevice(SERVER, { type: "welcome" });
      await vi.waitFor(() => expect(second.got.length).toBeGreaterThan(0), { timeout: 10_000 });
      expect(second.got.map((m) => m["type"])).toEqual(["welcome"]);
      // The answer that comes now is nobody's.
      expect(w.ask.answered(SERVER, first.got[0]!["id"], { job: failed() })).toBe(false);
      expect(w.jobs.view(T)[0]!.endedAt).toBeNull();
    });
  });
});

describe("a job without a session", () => {
  const mine = (over: Json = {}): Json => {
    const { sessionId: _, ...j } = job(over);
    return j;
  };
  const own = (over: Json = {}): Json => mine({ endedAt: T + MIN, failed: true, ...over });
  /** What stays of these fields of the device, on a job that runs, or one that ended at T. */
  const kept = (w: World, said: Json): Json => {
    w.jobs.report(SERVER, [], T);
    w.jobs.report(SERVER, [mine({ name: undefined, ...said })], T);
    const { jobId: _, spaceId: __, cwd: ___, startedAt: ____, endedAt: _____, deviceId: ______, asOf: _______, endHeardAt: ________, ...rest } = w.jobs.view(T)[0] as Json;
    return rest;
  };

  it("counts from a server and from a computer, whatever sessions there are", () =>
    world((w) => {
      w.sessions.clear();
      w.jobs.report(SERVER, [mine()], T);
      const second = mine({ jobId: id("job_", 2), startedAt: T - 1 });
      w.jobs.report(OTHER, [second], T);
      expect(w.jobs.view(T)).toEqual([{ ...mine(), deviceId: SERVER, asOf: T }, { ...second, deviceId: OTHER, asOf: T }]);
      expect(w.jobs.view(T, { sessionId: ON_SERVER })).toEqual([]);
    }));

  it("is refused when another device has it, and cannot become a session's", () =>
    world((w) => {
      w.jobs.report(SERVER, [mine()], T);
      expect(w.jobs.report(OTHER, [own(), mine({ jobId: id("job_", 2), startedAt: T - 1 })], T).changed).toBe(true);
      expect(w.jobs.view(T).map((j) => [j.deviceId, j.jobId, j.endedAt])).toEqual([[SERVER, JOB, null], [OTHER, id("job_", 2), null]]);
      w.jobs.report(SERVER, [job()], T);
      expect(w.jobs.view(T, { deviceId: SERVER })).toEqual([]);
    }));

  it("keeps each field that is right, and loses a wrong one alone", () =>
    world((w) => {
      const ended = { endedAt: T };
      const done = { ...ended, endSeq: 7 };
      const from = { deviceId: LAPTOP, agent: "claude-code" };
      const cases: [Json, Json][] = [
        ...["files", "setup", "data"].map((waits): [Json, Json] => [{ waits }, { waits }]), [{ waits: "env", from }, { waits: "env", from }],
        [{ waits: "launching" }, {}], [{ waits: true }, {}], [{ waits: "files", ...ended }, {}],
        [{ waits: "files", canClose: true }, { waits: "files", canClose: true }], [{ waits: "files", canClose: 1 }, { waits: "files" }], [{ canClose: true }, {}], [{ waits: "x", canClose: true }, {}],
        [{ notes: ["env", "sleeps", "packages"] }, { notes: ["sleeps", "packages", "env"] }], [{ notes: ["sleeps", "sleeps", 7, "x"] }, { notes: ["sleeps"] }], [{ notes: [] }, {}], [{ notes: "env" }, {}], [{ notes: { 0: "env" } }, {}],
        ...["files", "env", "setup", "data", "unknown", "target"].map((notStarted): [Json, Json] => [{ ...ended, failed: true, notStarted }, { failed: true, notStarted }]),
        [{ ...ended, failed: true, notStarted: "files", olderFiles: true }, { failed: true, notStarted: "files", olderFiles: true }],
        [{ ...ended, failed: true, notStarted: "files", olderFiles: "yes" }, { failed: true, notStarted: "files" }], [{ ...ended, failed: true, olderFiles: true }, { failed: true }],
        [{ ...ended, failed: true, notStarted: "x" }, { failed: true }], [{ ...ended, notStarted: "files" }, {}], [{ failed: true, notStarted: "files" }, {}],
        [{ from }, { from }], [{ from: { deviceId: OTHER } }, { from: { deviceId: OTHER } }], [{ from: { ...from, more: MARKED } }, { from }],
        ...["", "a".repeat(65), "a\nb", "a\u202eb", "\u001b[31m", 7, null].map((agent): [Json, Json] => [{ from: { ...from, agent } }, { from: { deviceId: LAPTOP } }]),
        [{ from: { deviceId: SERVER } }, {}], [{ from: { deviceId: id("dev_", 9) } }, {}], [{ from: { agent: "x" } }, {}], [{ from: LAPTOP }, {}], [{ from: null }, {}],
        [{ ...ended, endSeq: 7 }, { endSeq: 7 }], [{ ...ended, endSeq: 0 }, { endSeq: 0 }], [{ ...ended, endSeq: -1 }, {}], [{ ...ended, endSeq: 1.5 }, {}], [{ ...ended, endSeq: "7" }, {}], [{ endSeq: 7 }, {}],
        [{ ...done, databases: { count: 1, files: ["shop/dev.db"] } }, { endSeq: 7, databases: { count: 1, files: ["shop/dev.db"] } }],
        [{ ...done, databases: { count: 9, files: ["a.db", "b.db", "pgdata/"], others: true, more: MARKED } }, { endSeq: 7, databases: { count: 9, files: ["a.db", "b.db", "pgdata/"], others: true } }],
        [{ ...done, databases: { count: 5, files: ["1", "2", "3", "4", "5"] } }, { endSeq: 7, databases: { count: 5, files: ["1", "2", "3"] } }],
        [{ ...done, databases: { count: 4, files: ["1", "2", "3", "4"], unfinished: ["3", "4", 7, "x"] } }, { endSeq: 7, databases: { count: 4, files: ["1", "2", "3"], unfinished: ["3"] } }],
        ...[["x"], [], "a.db", {}].map((unfinished): [Json, Json] => [{ ...done, databases: { count: 1, files: ["a.db"], unfinished } }, { endSeq: 7, databases: { count: 1, files: ["a.db"] } }]),
        [{ ...done, databases: { count: 3, files: ["../x", "/etc", "a.db", 7, ""] } }, { endSeq: 7, databases: { count: 3, files: ["a.db"] } }],
        ...[{ count: 1, files: [] }, { count: 0, files: ["a.db"] }, { count: 1, files: "a.db" }, { files: ["a.db"] }, { count: 1, files: ["/"] }, ["a.db"], "a.db", null].map((databases): [Json, Json] => [{ ...done, databases }, { endSeq: 7 }]),
        [{ ...ended, databases: { count: 1, files: ["a.db"] } }, {}], [{ databases: { count: 1, files: ["a.db"] } }, {}],
        [{ results: { named: ["shop/out/", "m.pt"], files: 1, bytes: 2 } }, { results: { named: ["shop/out/", "m.pt"] } }], // it runs
        [{ ...ended, results: { named: ["shop/out/"], files: 1, bytes: 2, more: MARKED } }, { results: { named: ["shop/out/"], files: 1, bytes: 2 } }],
        [{ ...done, results: { named: ["a", "../x", 7, "/etc"], files: 0, bytes: 0, stays: { count: 4, files: [{ path: "a/b.pt", size: 9, why: "no_room", more: MARKED }, { path: "a/r/", why: "repository" }, { path: "a", why: "x" }] } } },
          { endSeq: 7, results: { named: ["a"], files: 0, bytes: 0, stays: { count: 4, files: [{ path: "a/b.pt", size: 9, why: "no_room" }, { path: "a/r/", why: "repository" }] } } }],
        [{ ...ended, results: { named: ["a"], files: 1 } }, { results: { named: ["a"] } }],
        [{ ...ended, results: { named: ["a"], files: 1, bytes: 1, stays: { count: 0, files: [{ path: "a", why: "rule" }] } } }, { results: { named: ["a"], files: 1, bytes: 1 } }],
        ...[{ named: [] }, { files: 1, bytes: 1 }, { named: "a" }, ["a"], "a", null].map((results): [Json, Json] => [{ ...ended, results }, {}]),
        // What did not go home, before and after the proof of the rest (jobs.md §13.9).
        [{ ...ended, behind: { count: 2, files: [{ path: "a/b.pt", size: 9, why: "no_room", more: MARKED }, { path: "a/.git/", why: "day" }] } }, { behind: { count: 2, files: [{ path: "a/b.pt", size: 9, why: "no_room" }, { path: "a/.git/", why: "day" }] } }],
        [{ ...done, notes: ["left"], behind: { count: 5, files: ["1", "2", "3", "4"].map((path) => ({ path, why: "too_large" })) } }, { endSeq: 7, notes: ["left"], behind: { count: 5, files: ["1", "2", "3"].map((path) => ({ path, why: "too_large" })) } }],
        ...[{ count: 1, files: [{ path: "../x", why: "day" }] }, { count: 1, files: [{ path: "a", why: "x" }] }, { count: 0, files: [{ path: "a", why: "day" }] }, { count: 1 }, ["a"], "a", null].map((behind): [Json, Json] => [{ ...ended, behind }, {}]),
        [{ behind: { count: 1, files: [{ path: "a", why: "day" }] } }, {}], // it runs
        [{ quietSince: T, ...ended }, {}], [{ stoppedBy: "owner" }, { stoppedBy: "owner" }],
      ];
      for (const [said, stays] of cases) expect(kept(w, said), JSON.stringify(said)).toEqual(stays);
    }));

  it("names no computer that never asked for one, and then asks nobody for a yes", () =>
    world((w) => {
      const from = { deviceId: LAPTOP, agent: "codex" };
      w.never.add(`${SERVER} ${LAPTOP}`);
      expect(kept(w, { from, waits: "env", canClose: true })).toEqual({ waits: "files", canClose: true });
      expect(kept(w, { waits: "env" })).toEqual({ waits: "files" });
      expect(kept(w, { from: { deviceId: OTHER }, waits: "env" })).toEqual({ from: { deviceId: OTHER }, waits: "env" });
    }));

  it("keeps the computer that asked for it, also once that one is removed", () =>
    world(async (w) => {
      const from = { deviceId: LAPTOP, agent: "codex" };
      const j = mine({ from });
      w.jobs.report(SERVER, [j], T);
      w.devices.delete(LAPTOP);
      // Its device says the same, another one, or nothing of it any more.
      for (const said of [from, { deviceId: OTHER }, undefined]) {
        w.jobs.report(SERVER, [mine({ from: said, done: 1, total: 2 })], T);
        expect(w.jobs.view(T)[0]!.from).toEqual(from);
        w.answer = () => output({ job: mine({ from: said }) });
        expect((await w.call("web", "GET", url())).body.job.from).toEqual(from);
      }
      // A job that shows for the first time cannot come from a computer that is not there.
      w.jobs.report(SERVER, [mine({ from, jobId: id("job_", 2) })], T);
      expect(w.jobs.view(T)[0]).not.toHaveProperty("from");
    }));

  it("takes the computer that asked for it from a later list than its first", () =>
    world((w) => {
      w.jobs.report(SERVER, [mine()], T);
      w.jobs.report(SERVER, [mine({ from: { deviceId: LAPTOP } })], T);
      expect(w.jobs.view(T)[0]!.from).toEqual({ deviceId: LAPTOP });
    }));

  it("is in the pages' status for a day from when the hub heard of the end, and in the list as long as its device has it", () =>
    world((w) => {
      const second = own({ jobId: id("job_", 2) });
      w.jobs.report(SERVER, [mine(), second], T + 3 * DAY);
      const at = (t: number) => w.jobs.recent(t).map((j) => j.jobId);
      expect(at(T + 4 * DAY - 1)).toEqual([id("job_", 2), JOB]);
      expect(at(T + 4 * DAY)).toEqual([JOB]);
      expect(w.jobs.view(T)).toHaveLength(2);
    }));

  it("has a kept end, which says nothing of what it waited for, and lives as long as others", () =>
    world((w) => {
      w.jobs.report(SERVER, [mine({ waits: "files", canClose: true, quietSince: T })], T);
      expect(w.jobs.keepEnd(SERVER, end(), T)).toBe(false); // it names a session
      expect(w.jobs.keepEnd(SERVER, end({ sessionId: undefined, size: 0, text: "The files did not come." }), T + 5)).toBe(true);
      expect(w.jobs.kept(SERVER, JOB, T + 5)).toEqual({ job: { ...mine({ endedAt: T + 5 }), deviceId: SERVER, asOf: T + 5 }, from: 0, to: 0, size: 0, text: "The files did not come.", kept: true });
      w.jobs.dropSession(ON_SERVER);
      expect(w.jobs.kept(SERVER, JOB, T + 5)).not.toBeNull();
      w.jobs.prune(T + 5 + 7 * DAY);
      expect(w.db.all("SELECT job FROM job_end")).toEqual([]);
    }));

  it.each([["a server", SERVER], ["a computer", OTHER]])("on %s: who may do what", (_where, deviceId) =>
    world(async (w) => {
      w.jobs.report(deviceId, [mine()], T);
      w.answer = () => output({ job: mine() });
      const by = async (method: string, path: string) => Object.fromEntries(await Promise.all([...Object.keys(people), "nobody"].map(async (who) => [who, (await w.call(who, method, path)).status])));
      expect(await by("GET", url(deviceId))).toEqual({ web: 200, admin: 403, laptop: 200, other: 200, server: 403, second: 403, "app password": 403, nobody: 401 });
      expect(w.sent.map((s) => s.msg["for"])).toEqual(["owner", "owner", "owner"]);
      expect(await by("POST", stopUrl(deviceId))).toEqual({ web: 403, admin: 403, laptop: 200, other: 200, server: 403, second: 403, "app password": 403, nobody: 401 });
      for (const who of ["web", "admin", "laptop", "other", "server", "second"]) {
        expect((await w.call(who, "GET", "/v1/jobs")).body.jobs, who).toHaveLength(who === "server" || who === "second" ? 0 : 1);
      }
    }));

  describe("whose id is in no list and has no kept end", () => {
    const fresh = id("job_", 9);
    const ask = (w: World, who: string, deviceId = SERVER, jobId = fresh) => w.call(who, "GET", url(deviceId, jobId));

    it("is asked for at its device by a computer alone, and the device's word is passed on", () =>
      world(async (w) => {
        const start = mine({ jobId: fresh, waits: "files", from: { deviceId: LAPTOP } });
        w.answer = () => output({ job: start, to: 0, size: 0, text: "Waits for the files." });
        for (const who of ["web", "server", "second"]) expect((await ask(w, who)).error, who).toBe("not_found");
        expect(w.sent).toEqual([]);
        expect((await ask(w, "laptop")).body).toEqual({ job: { ...start, deviceId: SERVER, asOf: expect.any(Number) }, from: 0, to: 0, size: 0, text: "Waits for the files." });
        expect(w.sent.map((s) => [s.to, s.msg["jobId"], s.msg["for"]])).toEqual([[SERVER, fresh, "owner"]]);
        w.answer = () => ({ code: "not_found" });
        expect(await ask(w, "laptop")).toMatchObject({ status: 404, error: "not_found" });
        expect(w.sent).toHaveLength(2);
        expect((await w.call("laptop", "POST", stopUrl(SERVER, fresh))).error).toBe("not_found"); // by the device, which closes the id
        expect(w.sent).toHaveLength(3);
      }));

    it("is not there without such a device or as no id, and unknown while the device cannot be asked", () =>
      world(async (w) => {
        w.answer = () => output({ job: mine({ jobId: fresh }) });
        expect((await ask(w, "laptop", id("dev_", 9))).error).toBe("not_found");
        expect((await ask(w, "laptop", SERVER, "job_9")).error).toBe("not_found");
        w.devices.get(SERVER)!.capabilities = [];
        expect(await ask(w, "laptop")).toMatchObject({ status: 501, error: "not_supported" });
        w.there.delete(SECOND);
        expect(await ask(w, "laptop", SECOND)).toMatchObject({ status: 503, error: "unavailable" });
        w.devices.get(OTHER)!.awake = false;
        expect(await ask(w, "laptop", OTHER)).toMatchObject({ status: 503, error: "unavailable" });
        expect(w.sent).toEqual([]);
      }));
  });

  it("on a computer that sleeps is neither read nor stopped, and nothing waits for it to wake", () =>
    world(async (w) => {
      w.jobs.report(OTHER, [mine()], T);
      w.devices.get(OTHER)!.awake = false;
      w.answer = () => output({ job: mine() });
      expect((await w.call("laptop", "POST", stopUrl(OTHER))).error).toBe("unavailable");
      expect((await w.call("web", "GET", url(OTHER))).error).toBe("unavailable");
      expect(w.sent).toEqual([]);
      expect(w.jobs.view(T)).toHaveLength(1);
    }));
});
