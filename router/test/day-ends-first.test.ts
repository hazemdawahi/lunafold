// The hub's own day ends before Cloudflare's (files-api.md §3.3, D-1126): its size here is counted, not guessed. After it
// what writes is refused, but computers that are at work go on writing rows by themselves, and those have to fit too.
import { evictDurableObject, reset, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { contentIdOf, crc32, crc32Hex, sha256Hex } from "../../contracts/ts/src/files-service.ts";
import example from "../../contracts/examples/stream/DeviceStatusMsg.hardware.json";
import { DEFAULTS, FREE_PLAN_DEFAULTS } from "../../contracts/ts/src/index.ts";
import { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { ownDay } from "../src/control/db.ts";
import { goesOnLate, LATE, type Route } from "../src/control/http.ts";
import { jobRoutes } from "../src/control/routes-jobs.ts";
import { DAY_MS, HOUR_MS, nextUtcMidnight, setClock } from "../src/lib/clock.ts";
import { bootstrap, call, cookieOf, device, fails, key, ok, received, registers, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { NewComputer, openDoor, sayYes } from "./helpers/join.ts";

const ROWS = FREE_PLAN_DEFAULTS.doRowsWrittenPerDay;
const vars = env as unknown as { LUNAFOLD_PLAN: string; LUNAFOLD_MACHINE_PROVIDER: string };
/** A day that has not come yet, so that no alarm of the test comes by itself. */
const clock = { t: nextUtcMidnight(Date.now()) + 2 * DAY_MS };
let dep: Deployment;
let web: Web;
let k = 0;
const nextKey = () => key(++k);

const stub = () => env.CONTROL.getByName("control");
const inside = <T>(fn: (app: App, state: DurableObjectState) => T | Promise<T>): Promise<T> =>
  runInDurableObject(stub(), (c: Control, state) => fn((c as unknown as { app: App }).app, state));

interface Computer {
  id: string;
  token: string;
  peer: Peer;
  kind: "laptop" | "machine";
}
let mac: Computer;
let pc: Computer;
let server: Computer;
let page: Peer;

async function connects(token: string, id: string, kind: "laptop" | "machine"): Promise<Computer> {
  return { id, token, kind, peer: (await device(token, kind)).peer };
}

beforeAll(() => setClock(() => clock.t));
/** Each test has a hub of its own on the Free plan, an hour into a day. */
beforeEach(async () => {
  await reset();
  clock.t = nextUtcMidnight(clock.t) + HOUR_MS;
  vars.LUNAFOLD_PLAN = "paid";
  dep = await bootstrap("own");
  web = await webLogin(dep.admin.token);
  const admin = { token: dep.admin.token };
  const other = await ok(call("POST", "/v1/devices", admin, { kind: "laptop", name: "My PC" }), 201);
  const { code } = await ok(call("POST", "/v1/enrollment-codes", admin, { kind: "machine", name: "gpu-box" }), 201);
  const box = await ok(call("POST", "/v1/enroll", {}, { code, appVersion: "0.1.3", os: "linux", arch: "amd64" }), 201);
  Object.assign(vars, { LUNAFOLD_PLAN: "free", LUNAFOLD_MACHINE_PROVIDER: "own" });
  await evictDurableObject(stub(), { webSockets: "close" });
  mac = await connects(dep.laptop.token, dep.laptop.device.deviceId, "laptop");
  pc = await connects(other.token, other.device.deviceId, "laptop");
  server = await connects(box.token, box.device.deviceId, "machine");
  page = (await viewer(web.cookie, ["status", "sessions"])).peer;
  // Their heartbeats, which the runtime answers and dates by its own clock.
  await inside((app) => void Object.assign(app.hub, { lastSeen: () => clock.t }));
});
afterAll(() => {
  Object.assign(vars, { LUNAFOLD_PLAN: "paid", LUNAFOLD_MACHINE_PROVIDER: "fly" });
  setClock(null);
});

/** The hub has used this much of the day, and it is as if it had just saved that. */
const spend = (n: number, what: "used" | "requests" = "used") => inside((app) => void (app.quota.percent(clock.t), Object.assign(app.quota, { used: 0, requests: 0, [what]: n, woken: null, ended: false })));

/** The rows that Cloudflare counts for `fn`: those that statements write, and those that the hub adds for alarms. */
async function rows(fn: () => Promise<unknown>): Promise<number> {
  const cursors: { rowsWritten: number }[] = [];
  let added = 0;
  await inside((app) => {
    const { sql } = app.db;
    const exec = sql.exec.bind(sql);
    const add = app.db.addRows.bind(app.db);
    Object.assign(sql, { exec: (q: string, ...args: never[]) => (cursors.push(exec(q, ...args)), cursors.at(-1)) });
    Object.assign(app.db, { addRows: (n: number) => ((added += n), add(n)) });
  });
  await fn();
  return inside((app) => {
    delete (app.db.sql as { exec?: unknown }).exec;
    delete (app.db as { addRows?: unknown }).addRows;
    return cursors.reduce((n, c) => n + c.rowsWritten, added);
  });
}

let count = 0;
/** What a device says of itself; with `moves` it has files on their way, and other ones each time. */
async function reports(c: Computer, moves: boolean): Promise<void> {
  const seq = await inside((app) => app.files.nsRow(dep.space.spaceId)!.head_seq);
  const n = { namespace: dep.space.spaceId, state: moves ? "syncing" : "idle", appliedSeq: seq, pendingUploads: moves ? ++count : 0, pendingDownloads: 0, lastSyncAt: clock.t };
  c.peer.send({ type: "device.status", status: { sync: { state: n.state, namespaces: [n], guards: [] }, agents: example.status.agents, diskFreeBytes: null, uptimeS: 5, warnings: [] } });
  await c.peer.request({ type: "from.a.newer.version" }); // its answer comes after the report was read
}

/** An agent in a terminal of a computer: a prompt takes the session, and its end gives it back. */
class Terminal {
  private epoch = 0;
  constructor(
    readonly on: Computer,
    readonly id: string,
  ) {}
  async open(): Promise<this> {
    const attached = { kind: "tui", wrapped: true, pid: 7 };
    const session = { sessionId: this.id, agent: "claude", spaceId: dep.space.spaceId, cwd: "shop", title: null, kind: "tui", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached };
    expect((await registers(this.on.peer, session)).type).toBe("ack");
    return this;
  }
  async begins(): Promise<void> {
    this.epoch = (await this.on.peer.request({ type: "lease.request", sessionId: this.id, kind: "tui", reason: "tui_prompt" })).result.lease.epoch;
    await this.state("running");
  }
  async renews(): Promise<void> {
    const { leases } = (await this.on.peer.request({ type: "lease.renew", leases: [{ sessionId: this.id, epoch: this.epoch }] })).result;
    expect(leases).toMatchObject([{ ok: true }]);
  }
  async ends(): Promise<void> {
    await this.state("idle");
    const continuation = { needed: false, reason: "none", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null };
    const resumeFrom = { agentSeq: 0, spaceSeqs: {}, transcript: null };
    expect((await this.on.peer.request({ type: "lease.release", sessionId: this.id, epoch: this.epoch, continuation, resumeFrom })).type).toBe("ack");
  }
  private async state(state: "running" | "idle"): Promise<void> {
    expect((await this.on.peer.request({ type: "session.state", sessionId: this.id, epoch: this.epoch, state, turnId: null, snapshot: null })).type).toBe("ack");
  }
}

/** The alarms that are due by now, one after the other. */
async function alarms(): Promise<void> {
  for (let i = 0; i < 20 && (await inside(async (_app, state) => ((await state.storage.getAlarm()) ?? Infinity) <= clock.t)); i++) await runDurableObjectAlarm(stub());
}

/** An hour in which these agents work and these devices have moving counts. The others are there, and the page is open. */
async function hour(working: Terminal[], moving: Computer[]): Promise<void> {
  const step = working.length > 0 ? DEFAULTS.presenceCheckIntervalMs : DEFAULTS.deviceReportSaveIntervalMs / 2; // with no lease no alarm is due sooner
  for (const t of working) await t.begins();
  for (let ms = step; ms <= HOUR_MS; ms += step) {
    clock.t += step;
    if (ms % DEFAULTS.leaseRenewIntervalMs === 0) for (const t of working) await t.renews();
    if (ms % (DEFAULTS.deviceReportSaveIntervalMs / 2) === 0) for (const c of moving) await reports(c, true); // more often costs no row
    if (ms % 60_000 === 0) for (const c of [mac, pc]) if (!moving.includes(c)) await reports(c, false);
    if (ms % DEFAULTS.deviceStatusIdleIntervalMs === 0) await reports(server, false);
    await alarms();
  }
  for (const t of working) await t.ends();
}

const commit = (changes: Json[]) => call("POST", `/v1/ns/${dep.space.spaceId}/commit`, { token: mac.token }, { idempotencyKey: nextKey(), changes, options: { autoParents: true } });

describe("the rows of a day", () => {
  // Measured in a real account: the hub's own count was up to 2.3 % lower than Cloudflare's.
  const UNSEEN = 1.023;
  /**
   * Hours of work that the rest of the day holds, with two computers, an agent on each and ten prompts an hour, after
   * uploads took all that they may in the first hour. Three fifths of the rows are the renewals of the two leases, at two
   * rows each, since the index on `active` is written with every session.
   */
  const WORK_HOURS = 7;

  it("fit into Cloudflare's day, with what is written after the hub's own", async () => {
    const [a, b] = [await new Terminal(mac, "5e550000-0000-4000-8000-000000000001").open(), await new Terminal(pc, "5e550000-0000-4000-8000-000000000002").open()];
    await spend(0);
    for (const c of [mac, pc, server]) await reports(c, false); // the first one of each is news
    await alarms();
    const quiet = await rows(() => hour([], []));
    const agent = await rows(() => hour([a], []));
    const moving = await rows(() => hour([], [mac]));
    const work = await rows(() => hour([a, b], [mac, pc]));
    const prompt = await rows(async () => (await a.begins(), await a.ends(), await alarms()));
    const last = await rows(() => ok(commit(Array.from({ length: DEFAULTS.commitMaxChanges }, (_, i) => ({ op: "mkdir", path: `big/d${i}/x`, base: { absent: true }, mtimeMs: clock.t })))));
    await spend(ownDay(ROWS));
    const late = await rows(() => hour([a, b], [mac, pc]));

    // Uploads stop here; then the hub's own day goes on for `left` rows, and after it computers write what they must.
    const stop = Math.ceil((ownDay(ROWS) * (100 - DEFAULTS.doNowReservePercent)) / 100);
    const left = ownDay(ROWS) - stop;
    const [before, after] = [work + 10 * prompt, late + 10 * prompt];
    const day = (hours: number) => {
      const own = Math.min(hours, left / before);
      return (stop + own * before + (hours - own) * after + (23 - hours) * quiet) * UNSEEN + last;
    };
    const holds = Array.from({ length: 24 }, (_, h) => h).filter((h) => day(h) < ROWS).length - 1;
    const counted = JSON.stringify({ quiet, agent, moving, work, late, prompt, last, holds, ten: Math.ceil(day(10)) });
    expect(holds, counted).toBeGreaterThanOrEqual(WORK_HOURS);
    // An agent alone is most of it, and what only notes a time is left out once the hub's own day is over.
    expect(late, counted).toBeLessThan(work - 100);
    expect(quiet, counted).toBeLessThan(150);
  }, 480_000);
});

describe.each([["used", "doRowsWrittenPerDay"], ["requests", "doRequestsPerDay"]] as const)("the hub's own day is over: %s", (what, quota) => {
  const END = ownDay(FREE_PLAN_DEFAULTS[quota]);
  const who = () => ({ token: mac.token });
  const files = () => `/v1/ns/${dep.space.spaceId}`;
  const dir = (path: string) => commit([{ op: "mkdir", path, base: { any: true }, mtimeMs: clock.t }]);
  const refused = async (res: Promise<Response>, what = ""): Promise<void> => {
    const resetAt = nextUtcMidnight(clock.t);
    const error = await fails(res, 503, "platform_quota_exceeded");
    expect(error.details, what).toEqual({ quota, resetAt, retryAfterMs: resetAt - clock.t });
  };
  const bytes = new TextEncoder().encode("hello");
  /** Stores `a.txt`, and makes an app password. */
  const stored = async () => {
    const sha256 = await sha256Hex(bytes);
    const chunks = [{ sha256, size: bytes.byteLength }];
    await ok(call("PUT", `/v1/blobs/${sha256}`, who(), bytes), 201);
    await ok(commit([{ op: "put", path: "a.txt", base: { any: true }, kind: "file", mtimeMs: clock.t, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) }]));
    const { password, appPassword } = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
    const dav = (method: string, path: string, headers: Record<string, string> = {}, body?: string) =>
      exports.default.fetch(new Request(`https://router.test/dav/${dep.space.davName}/${path}`, { method, headers: { Authorization: `Basic ${btoa(`luna:${password}`)}`, ...headers }, ...(body === undefined ? {} : { body }) }));
    return { sha256, appPassword, dav };
  };
  it("refuses what writes and goes on with what only reads", async () => {
    const { sha256, dav } = await stored();
    const page = { cookie: web.cookie };

    await spend(END - 50, what); // near its end, and not there
    await ok(dir("before"));
    await spend(END, what);
    const writes: Record<string, () => Promise<Response>> = {
      "a commit": () => dir("after"),
      "an upload": () => call("PUT", `/v1/blobs/${"0".repeat(64)}`, who(), bytes),
      "sign in": () => call("POST", "/v1/auth/login/options", {}, {}),
      "a new app password": () => call("POST", "/v1/app-passwords", page, { name: "Files", spaces: null }),
      "a setup code": () => call("POST", "/v1/setup-codes", page, {}),
      "a setting": () => call("PUT", "/v1/mode", who(), { mode: "cloud" }),
    };
    for (const [name, send] of Object.entries(writes)) await refused(send(), name);
    for (const res of [dav("PUT", "b.txt", {}, "x"), dav("MKCOL", "b"), dav("DELETE", "a.txt"), dav("LOCK", "a.txt", {}, '<lockinfo xmlns="DAV:"><lockscope><exclusive/></lockscope><locktype><write/></locktype></lockinfo>')]) {
      expect((await res).status).toBe(503);
    }

    for (const reader of [who(), page]) {
      for (const path of ["/v1/status", "/v1/devices", "/v1/sessions", `${files()}/entries?path=`, `${files()}/history?path=a.txt`, `${files()}/locks`]) await ok(call("GET", path, reader));
      expect(await (await call("GET", `${files()}/file?path=a.txt`, reader)).text()).toBe("hello");
    }
    const batch = await call("POST", "/v1/blobs/batch-get", who(), { sha256s: [sha256] });
    expect([batch.status, (await batch.text()).endsWith("hello")]).toEqual([200, true]);
    expect((await dav("PROPFIND", "", { Depth: "1" })).status).toBe(207);
    expect(await (await dav("GET", "a.txt")).text()).toBe("hello");
    const { warnings } = await ok(call("GET", "/v1/status", page));
    expect((warnings as Json[]).filter((w) => w.code === "free_plan_quota").map((w) => w.details)).toEqual([{ percent: 100, quota }]);
  });

  it("still shuts out a computer or a browser that is lost, and the owner recovers", async () => {
    const { sha256, appPassword, dav } = await stored();
    const page = { cookie: web.cookie };
    const lost = { token: pc.token };
    const reads = () => [call("GET", `${files()}/entries?path=`, lost), call("GET", `${files()}/file?path=a.txt`, lost), call("POST", "/v1/blobs/batch-get", lost, { sha256s: [sha256] })];
    const signIn = async (as: Who): Promise<Response> => {
      const o = await ok(call("POST", "/v1/auth/login/options", as, {}));
      return call("POST", "/v1/auth/login/verify", as, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) });
    };
    const phone = { cookie: cookieOf(await signIn({}))! };
    const phoneId = (await ok(call("GET", "/v1/auth/me", phone))).webSession.webSessionId;

    clock.t += DEFAULTS.stepUpMaxAgeMs + 1; // so what follows asks for a new unlock
    await spend(END, what);
    for (const res of reads()) expect((await res).status).toBe(200);
    await fails(call("DELETE", `/v1/devices/${pc.id}`, page), 403, "step_up_required");
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${pc.id}`, page), 204);
    expect(await pc.peer.waitClosed()).toMatchObject({ code: 4401 });
    await evictDurableObject(stub()); // it is stored, also on this day
    for (const res of reads()) await fails(res, 401, "unauthorized");
    await ok(call("DELETE", `/v1/web-sessions/${phoneId}`, page), 204);
    await fails(call("GET", "/v1/status", phone), 401, "unauthorized");
    await ok(call("DELETE", `/v1/app-passwords/${appPassword.appPasswordId}`, { token: dep.admin.token }), 204);
    expect((await dav("GET", "a.txt")).status).toBe(401);
    await ok(call("POST", "/v1/auth/logout", page, {}), 204);
    await fails(call("GET", "/v1/status", page), 401, "unauthorized");

    // Nothing is left that is signed in: `npx lunafold --recover` writes a new secret and uses it once.
    const token = "lfb_" + "after-the-end-of-the-day-".padEnd(43, "0");
    const hash = await sha256Hex(new TextEncoder().encode(token));
    await inside((app) => void Object.assign(app, { env: { ...app.env, LUNAFOLD_BOOTSTRAP_SHA256: hash } }));
    const recovered = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: { name: "New Mac", appVersion: "0.1.3", os: "darwin", arch: "arm64" } }), 201);
    await fails(call("GET", "/v1/status", who()), 401, "unauthorized");
    await ok(call("GET", "/v1/status", { token: recovered.laptop.token }));
    // What writes waits for the next day, for the owner too.
    await refused(call("PUT", "/v1/mode", { token: recovered.laptop.token }, { mode: "cloud" }));
  });

  it("writes no row for a stranger who asks to sign in", async () => {
    await spend(END, what);
    // A made-up token of a recovery is a text that nobody has checked, and a computer signs in nowhere.
    const strangers: Who[] = [{}, { token: "lfb_" + "0".repeat(43) }, { token: pc.token }, { cookie: `${web.cookie.split("=")[0]}=${"0".repeat(43)}` }];
    const ask = async () => {
      for (const who of strangers) for (const step of ["options", "verify"]) await refused(call("POST", `/v1/auth/login/${step}`, who, { ceremonyId: "cer_x", response: { id: "x" } }), JSON.stringify(who));
    };
    await ask(); // the end of the day is saved, and an alarm is set
    expect(await rows(ask)).toBe(0);
  });

  it("over a sleep of the hub, a restart and a new version of it, until 00:00 UTC", async () => {
    await spend(END - 10, what);
    // The commit that crosses the end is let through. The object that wakes up right after it knows that the day is over.
    let n = 0;
    while ((await dir(`last${n}`)).ok) n += 1;
    expect(n).toBeGreaterThan(0);
    await evictDurableObject(stub());
    await refused(dir("sleep"));
    await evictDurableObject(stub(), { webSockets: "close" });
    await refused(dir("restart"));
    await runInDurableObject(stub(), async (c: Control, state) => {
      const app = new App(state, env);
      await app.init();
      (c as unknown as { app: App }).app = app;
    });
    await refused(dir("version"));
    clock.t = nextUtcMidnight(clock.t) - 1;
    await refused(dir("the last moment"));
    await ok(call("GET", "/v1/status", who()));
    clock.t += 1;
    await ok(dir("next"));
  });

  it("ends the two waits of setup, but for an answer that is there", async () => {
    const [asks, has] = [await new NewComputer("Asks").asks({ door: await openDoor(web) }), await new NewComputer("Has").asks({ door: await openDoor(web) })];
    await sayYes(web, has.id, has.number);
    expect((await asks.stands()).state).toBe("asks");
    await spend(END, what);
    await refused(call("GET", `/v1/join-requests/${asks.id}`));
    expect((await has.stands()).state).toBe("approved");
    await spend(0);
    expect((await asks.stands()).state).toBe("asks");

    const passkeys = (as: Json) => call("GET", "/v1/passkeys", as);
    const admin = { token: dep.admin.token };
    await spend(END, what);
    expect((await ok(passkeys(admin))).passkeys.length).toBeGreaterThan(0);
    await inside((app) => app.db.run("DELETE FROM passkey"));
    await refused(passkeys(admin));
    await spend(0);
    expect((await ok(passkeys(admin))).passkeys).toEqual([]);
  });
});

describe("an open page", () => {
  /** What the page heard last of the day, in percent and 0 without the warning; null when it heard nothing. */
  const heard = async (): Promise<number | null> => {
    const last = (await received(page, "status.changed")).at(-1);
    return last === undefined ? null : ((last.status.warnings as Json[]).find((w) => w.code === "free_plan_quota")?.details.percent ?? 0);
  };

  it("hears once that the day is almost used, and once that it is over", async () => {
    await reports(mac, false);
    await alarms();
    await heard();
    for (const [share, hears] of [[79, null], [86, 86], [95, null], [100, 100], [104, null]] as const) {
      await spend((ownDay(ROWS) * share) / 100);
      await reports(mac, false);
      expect([share, await heard()]).toEqual([share, hears]);
    }
  });

  it("hears at 00:00 UTC that a new day has begun, though no computer is there to say something", async () => {
    await spend(ownDay(ROWS));
    for (const c of [mac, pc, server]) c.peer.close();
    clock.t = nextUtcMidnight(clock.t) - 1000;
    await alarms();
    expect(await heard()).toBe(100);
    clock.t += 1000;
    await alarms();
    expect(await heard()).toBe(0);
  });
});

describe("what goes on after the hub's own day (D-1129)", () => {
  const nameOf = (r: Route) => `${r.method} /${r.pattern.join("/")}`;
  /** What these routes answer to someone: `404 not_found`. */
  async function answers(as: Who, names: Record<string, string>): Promise<Record<string, string>> {
    const all: Record<string, string> = {};
    for (const name of LATE) {
      if (name === "POST /v1/auth/logout" && as.cookie !== undefined) continue; // it would end what asks
      const [method, pattern] = name.split(" ") as [string, string];
      const path = pattern.replace(/(\w+)\/\{\w+\}/g, (_, of: string) => `${of}/${names[of] ?? "none"}`);
      const res = await call(method, path, as, method === "POST" ? {} : undefined);
      const text = await res.text();
      all[name] = `${res.status} ${res.ok ? "" : JSON.parse(text).error.code}`.trim();
    }
    return all;
  }

  it("is a list of routes that are there, and nothing else", async () => {
    const owner = { kind: "web_session", id: "wss_x", name: "Web", passkeyId: "psk_x", sessionHash: "x" } as const;
    const all = await inside((app) => [...(app as unknown as { routes: Route[] }).routes, ...jobRoutes(() => Object.assign({}))]);
    expect([...new Set(all.filter((r) => goesOnLate(r, owner)).map(nameOf))].sort()).toEqual([...LATE].sort());
  });

  it("lets nobody use up the rest of the day with made-up tokens of a recovery", async () => {
    await spend(ownDay(ROWS));
    const token = "lfb_" + "0".repeat(43);
    const guess = () => call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: { name: "x", appVersion: "0", os: "x", arch: "x" } });
    for (let i = 0; i < DEFAULTS.codeFailuresMax; i++) await fails(guess(), 401, "code_invalid");
    expect(await rows(() => fails(guess(), 429, "rate_limited"))).toBe(0);
  });

  it("stops a reply that runs", async () => {
    const agent = await new Terminal(mac, "5e550000-0000-4000-8000-000000000003").open();
    await agent.begins();
    await spend(ownDay(ROWS));
    expect(await ok(call("POST", `/v1/sessions/${agent.id}/cancel`, { cookie: web.cookie }, {}), 202)).toEqual({ sent: true });
    expect(await received(mac.peer, "session.cancel")).toMatchObject([{ sessionId: agent.id }]);
  });

  it("answers the owner as on any other day, and gives a lost computer nothing more", async () => {
    const [page, lost] = [{ cookie: web.cookie }, { token: pc.token }];
    await stepUp(web);
    const real = { devices: mac.id, machines: server.id };
    const before = [await answers(page, {}), await answers(lost, real)] as const;
    await spend(ownDay(ROWS));
    const after = [await answers(page, {}), await answers(lost, real)] as const;
    expect(after[0]).toEqual(before[0]);
    // A computer that asks to sign in is a stranger, and those wait for the next day.
    const signIn = Object.fromEntries(["options", "verify"].map((step) => [`POST /v1/auth/login/${step}`, "503 platform_quota_exceeded"]));
    expect(after[1]).toEqual({ ...before[1], ...signIn });
    // Only these are for a computer too; its list of machines counts with a signed yes alone (contracts/trust.md §11.1).
    expect(Object.keys(before[1]).filter((name) => before[1][name] !== "403 forbidden").sort()).toEqual([
      "POST /v1/auth/login/options", "POST /v1/auth/login/verify", "POST /v1/devices/{deviceId}/jobs/{jobId}/stop",
      "POST /v1/machines/{id}/stop", "PUT /v1/ns/{ns}/keep/{id}", "PUT /v1/trust/{n}",
    ]);
  });
});
