// The values of the owner's computers at the hub (values.md §10, auth.md §4.7; D-890 to D-894, D-897): the key and the yes
// of a join, what leaves the hub and when, the hour at a new place, two computers that seal the same file, what is counted,
// Stop, removal, another key, a recovery, who may ask, and what it all costs in rows. Real requests and sockets under a
// fake clock, and every test has a deployment of its own.
import { reset, runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS, parseJoin } from "../../contracts/ts/src/index.ts";
import { parseValuesYes } from "../../contracts/ts/src/values.ts";
import { setClock } from "../src/lib/clock.ts";
import { BOOTSTRAP_TOKEN, bootstrap, call, cookieOf, device, fails, ok, stepUp, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { NewComputer, openDoor, sayYes, typed } from "./helpers/join.ts";
import { inApp } from "./helpers/push.ts";
import { expectFits } from "./helpers/schema.ts";

type Cf = NonNullable<Who["cf"]>;
interface Computer {
  id: string;
  token: string;
  key: string;
}

const HOUR = DEFAULTS.valuesNewPlaceWaitMs;
const DAY = 86_400_000;
const HOME: Cf = { asn: 3320, country: "DE" };
const AWAY: Cf = { asn: 21928, country: "US" };
const NOBODY = "dev_01m9zkxhfgt1v2w3x4y5z6a7b8";
const clock = { t: 0 };
let dep: Deployment;
let web: Web;
let first: Computer;
let count = 0;

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * DAY; // ahead, so that no alarm comes by itself
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  first = { id: dep.laptop.device.deviceId, token: dep.laptop.token, key: newKey() };
});
afterAll(() => setClock(null));

/** The page signs in again with its passkey. */
async function signIn(): Promise<void> {
  const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) });
  web = { ...web, cookie: cookieOf(res)! };
  await ok(res);
}

const newKey = () => "BA" + String(++count).padStart(85, "k");
const admin = () => ({ token: dep.admin.token });
const later = async (ms: number): Promise<void> => {
  clock.t += ms;
  await runDurableObjectAlarm(env.CONTROL.getByName("control"));
};

// -- computers --------------------------------------------------------------------------------------

/**
 * The computer connects, from `cf`, and knows this section unless `more` says otherwise. Null: Cloudflare does not run the
 * hub, so nothing says where a request comes from.
 */
async function hello(c: Computer, cf: Cf | null = HOME, more: Json = {}): Promise<Peer> {
  clock.t += 1;
  return (await device(c.token, "laptop", { capabilities: ["values"], sealKey: c.key, ...more }, cf ?? undefined)).peer;
}

const request = async (name: string, cf: Cf | null, key: string | null, ip = "192.0.2.50") =>
  new NewComputer(name, { ip, ...(cf === null ? {} : { cf }) }, key === null ? {} : { sealKey: key }).asks({ door: await openDoor(web) });

/** A computer that joined, and was not there since. */
async function letIn(name: string, cf: Cf | null = HOME, key: string | null = newKey(), ip?: string): Promise<Computer> {
  clock.t += 1;
  const mac = await request(name, cf, key, ip);
  await sayYes(web, mac.id, mac.number);
  const got = await mac.comesIn();
  return { id: got.device.deviceId, token: got.token, key: key ?? newKey() };
}

/** One that joined with a key, and connected from the same place. `since` is when it joined. */
async function join(name: string, cf: Cf | null = HOME, ip?: string): Promise<Computer & { since: number }> {
  const c = await letIn(name, cf, newKey(), ip);
  const since = clock.t;
  await hello(c, cf);
  return { ...c, since };
}

async function server(): Promise<Computer & { peer: Peer }> {
  const made = await inApp(async (app) => {
    const d = app.devices.create("machine", `box-${++count}`, clock.t, { wholeFolder: { at: clock.t, by: "" } });
    return { id: d.deviceId, token: await app.auth.issueDeviceToken(d.deviceId, clock.t) };
  });
  const key = newKey();
  return { ...made, key, peer: (await device(made.token, "machine", { sealKey: key }, AWAY)).peer };
}

/** How many `values.changed` came since the last look. */
async function told(peer: Peer): Promise<number> {
  await peer.request({ type: "presence.awake" });
  return peer.messages.splice(0).filter((m) => m.type === "values.changed").length;
}

// -- files --------------------------------------------------------------------------------------------

const file = (root: string, name = ".env") => ({ spaceId: dep.space.spaceId, root, name });
const sealed = (text: string) => "BA" + text.replaceAll(" ", "-").padEnd(448, "_");
const copy = (to: Computer, text = "x", version = 1, replaces = version - 1) => ({ to: to.id, sealKey: to.key, version, replaces, sealed: sealed(text) });
const put = (by: Computer, f: Json, names: string[], copies: Json[], edited = clock.t) => ok(call("PUT", "/v1/values/files", by, { ...f, names, copies, edited }));
const status = async (by: Computer, f: Json, ...copies: Json[]): Promise<string[]> => (await put(by, f, ["A"], copies)).copies.map((c: Json) => c.status);
const fetchCopy = (c: Computer, f: Json) => call("GET", `/v1/values/mine/copy?${new URLSearchParams(f)}`, c);
/** These files are its own, from long ago, with the name A if they do not say else. With a version it took that copy: `took`. */
const have = (c: Computer, ...files: Json[]) => call("POST", "/v1/values/mine/have", c, { files: files.map((f) => ({ names: ["A"], edited: 1, ...f })) });
const took = (c: Computer, f: Json, version = 1, names = ["A"]) => ok(have(c, { ...f, version, names }), 204);
const isDone = (c: Computer, ...ended: Json[]) => ok(call("POST", "/v1/values/mine/have", c, { files: [], ended }), 204);

async function asks(c: Computer): Promise<Json> {
  const got = await ok(call("GET", "/v1/values/mine", c));
  expectFits(got, "MyValuesResponse", "values.json");
  expect(got).toMatchObject({ yeses: [], asks: [], waiting: [] });
  return got;
}
const named = (files: Json[]): string[] => files.map((f) => `${f.root}/${f.name}${f.version === undefined ? "" : `@${f.version}`}`).sort();
async function mine(c: Computer): Promise<string[]> {
  const got = await asks(c);
  expect(got.ended).toEqual([]);
  return named(got.files);
}
const ended = async (c: Computer): Promise<string[]> => named((await asks(c)).ended);

/** The computer makes a folder and renames it, as its file sync says it (state.md §4.1). */
async function rename(by: Computer, from: string, to: string): Promise<void> {
  const { spaceId } = dep.space;
  const commit = (changes: Json[]) =>
    ok(call("POST", `/v1/ns/${spaceId}/commit`, by, { idempotencyKey: `rename-${String(++count).padStart(20, "0")}`, changes: changes.map((c) => ({ base: { any: true }, ...c })), options: { autoParents: true } }));
  await commit([{ op: "mkdir", path: from, mtimeMs: clock.t }]);
  const seen = await inApp((app) => ({ movedFromVersion: app.files.tree.get(spaceId, from)!.version, seenSeq: app.files.nsRow(spaceId)!.head_seq }));
  clock.t += 1000;
  await commit([{ op: "mkdir", path: to, mtimeMs: clock.t, movedFrom: from, ...seen }, { op: "delete", path: from, recursive: true }]);
}

async function view(who: Who = { cookie: web.cookie }): Promise<Json> {
  const got = await ok(call("GET", "/v1/values", who));
  expectFits(got, "ValuesView", "values.json");
  for (const c of got.computers) expect(c.waits.reduce((n: number, w: Json) => n + w.projects, 0), "the waits add up").toBe(c.projects - c.here);
  return got;
}
const computer = async (c: Computer): Promise<Json> => (await view()).computers.find((x: Json) => x.deviceId === c.id);
/** What the page says of a computer: `[here, "why by projects", ...]`, with the names of `who` for their ids. */
async function says(c: Computer, who: Record<string, Computer>): Promise<(number | string)[]> {
  const { here, waits } = await computer(c);
  const nameOf = (id: string) => Object.entries(who).find(([, x]) => x.id === id)?.[0] ?? id;
  return [here, ...waits.map((w: Json) => `${w.why} ${nameOf(w.by)} ${w.projects}`).sort()];
}
const said = async (f: Json): Promise<Json[]> => (await view()).files.find((x: Json) => x.root === f.root && x.name === f.name).on ?? [];
/** The computers that said they have this file, with the latest `edited` that each one compared its own one with. */
const on = async (f: Json): Promise<Json> => Object.fromEntries((await said(f)).map((o) => [o.deviceId, o.edited]));
/** What each of them lacks. */
const lacks = async (f: Json): Promise<Json> => Object.fromEntries((await said(f)).map((o) => [o.deviceId, (o.lacks ?? []).join()]));

// -- the yes ------------------------------------------------------------------------------------------

const askYes = (c: { id: string }, project: Json = null) => call("POST", "/v1/values/yes/options", { cookie: web.cookie }, { project, deviceId: c.id });
async function bring(c: { id: string }): Promise<Json> {
  const o = await ok(askYes(c));
  return ok(call("POST", "/v1/values/yes", { cookie: web.cookie }, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) }), 201);
}
const stop = (yesId: string) => call("DELETE", `/v1/values/yes/${yesId}`, { cookie: web.cookie });
const endHour = (by: Who, c: { id: string }) => call("POST", "/v1/values/hold/end", by, { deviceId: c.id });
const heldUntil = async (c: Computer): Promise<number | undefined> => (await computer(c)).heldUntil;
const stopIt = async (c: Computer) => ok(stop((await computer(c)).yes.yesId), 204);

/** The rows that the hub writes while `fn` runs, as it counts them for the free day. */
async function rows(fn: () => Promise<unknown>): Promise<number> {
  let n = 0;
  await inApp((app) => {
    const take = app.db.takeRowsWritten.bind(app.db);
    take();
    app.db.takeRowsWritten = () => {
      const more = take();
      n += more;
      return more;
    };
  });
  await fn();
  await inApp((app) => void delete (app.db as Json).takeRowsWritten);
  return n;
}

describe("the key and the yes of a join (§10.1, §10.2)", () => {
  it("a request with a key gets version 2 of the statement; the device has the key and the yes, and the others hear it", async () => {
    const old = await hello(first);
    await put(first, file("shop"), ["A"], []);
    await told(old);
    const key = newKey();
    const mac = await request("MacBook-Air", HOME, key);
    expect((await ok(call("GET", "/v1/status", { cookie: web.cookie }))).joins).toMatchObject([{ requestId: mac.id, values: true }]);
    const options = await ok(typed(web, mac.id, mac.number));
    const { claimSha256, numberSha256 } = await mac.hashes();
    expect(parseJoin(options.statement)).toMatchObject({ v: 2, sealKey: key, claimSha256, numberSha256, number: mac.number });
    expect(options).not.toHaveProperty("ownerKey");
    await sayYes(web, mac.id, mac.number);
    const got = await mac.comesIn();
    const d = got.device;
    expect(d.sealKey).toBe(key);
    expect(d.deviceId, "the one that this request makes, and no other").toBe(mac.id.replace("jrq_", "dev_"));
    // Until its first hello nobody knows whether another person is an administrator there, and its claim still opens the door.
    expect(await told(old)).toBe(0);
    expect(JSON.stringify(await view())).not.toContain(mac.claim);
    expect((await view()).computers.map((x: Json) => x.deviceId)).toEqual([first.id]);
    expect(await status(first, file("shop"), copy({ id: d.deviceId, token: "", key }))).toEqual(["no_key"]);
    const { token } = await mac.comesIn(); // its answer was lost: the same device, and no second yes

    const c = { id: d.deviceId, token, key };
    await hello(c);
    expect(await told(old)).toBe(1);
    const seen = (await view({ token: first.token })).computers.find((x: Json) => x.deviceId === c.id);
    expect(seen).toMatchObject({ sealKey: key, projects: 1, here: 0, waits: [{ why: "coming", by: first.id, projects: 1 }] });
    expect(parseJoin(seen.yes.statement)).toMatchObject({ v: 2, sealKey: key, requestId: mac.id });
    expect(seen.yes.claim, "by which a computer sees that the number was the one on the new screen").toBe(mac.claim);
    expect((await view()).yeses, "no yes for a machine").toEqual([]);
    await hello(c);
    expect(await told(old), "nothing is new").toBe(0);
    await fails(mac.come(), 410, "expired");
  });

  it("one without a key gets version 1 and comes in; it has no yes until the owner gives one on the page", async () => {
    await hello(first);
    await put(first, file("shop"), ["A"], []);
    const mac = await request("Old", HOME, null);
    expect((await ok(call("GET", "/v1/status", { cookie: web.cookie }))).joins[0]).not.toHaveProperty("values");
    const options = await ok(typed(web, mac.id, mac.number));
    expect(options.statement).toContain(`"v":1,`);
    await sayYes(web, mac.id, mac.number);
    const got = await mac.comesIn();
    const c = { id: got.device.deviceId, token: got.token, key: newKey() };
    expect((await fails(askYes(c), 409, "invalid_state")).details).toEqual({ state: "no_seal_key" });
    await hello(c, HOME, { sealKey: undefined, capabilities: [] });
    expect(await computer(c), "an older one").toMatchObject({ sealKey: null });
    await hello(c);
    expect(await computer(c)).toMatchObject({ sealKey: c.key });
    expect(await computer(c)).not.toHaveProperty("yes");
    expect(await status(first, file("shop"), copy(c)), "nothing is kept for one without a yes").toEqual(["no_key"]);

    expect((await fails(askYes(c, { spaceId: dep.space.spaceId, root: "shop" }), 422, "invalid_request")).details).toMatchObject({ field: "project" });
    const yes = await bring(c);
    expect(parseValuesYes(yes.statement)).toMatchObject({ project: null, deviceId: c.id, keys: [{ deviceId: c.id, sealKey: c.key }] });
    expect((await computer(c)).yes).toEqual(yes);
    expect(await status(first, file("shop"), copy(c))).toEqual(["stored"]);
    expect(await mine(c)).toEqual(["shop/.env@1"]);
    const { warnings } = await ok(call("GET", "/v1/status", { cookie: web.cookie }));
    expect(warnings.filter((w: Json) => w.details?.event === "values_allowed").map((w: Json) => w.details), "every screen of the owner says it").toEqual([{ event: "values_allowed", deviceId: c.id, name: "Old" }]);
  });

  it("a card says nothing of values while no project has any, and a key of another form is refused", async () => {
    await request("MacBook-Air", HOME, newKey());
    expect((await ok(call("GET", "/v1/status", { cookie: web.cookie }))).joins[0]).not.toHaveProperty("values");
    const door = await openDoor(web);
    expect((await fails(new NewComputer("Bad", {}, { sealKey: "BA" }).tries({ door }), 422, "invalid_request")).details).toMatchObject({ field: "sealKey" });
  });

  it("a yes for every machine is none for a computer, and one for a computer is none for a machine", async () => {
    await hello(first);
    const [c, box] = [await letIn("MacBook-Air", HOME, null), await server()];
    await hello(c);
    const o = await ok(call("POST", "/v1/values/yes/options", { cookie: web.cookie }, { project: null, deviceId: null }));
    expect(parseValuesYes(o.statement)!.keys.map((k) => k.deviceId)).toEqual([box.id]);
    await ok(call("POST", "/v1/values/yes", { cookie: web.cookie }, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) }), 201);
    expect(await computer(c)).not.toHaveProperty("yes");
    expect(await mine(c)).toEqual([]);
    await bring(c);
    expect((await view()).yeses).toHaveLength(1);
  });
});

describe("not a byte leaves before it may (§10.2 to §10.4)", () => {
  it("not while it waits, not while it is apart, and not after Stop", async () => {
    await hello(first);
    const c = await join("MacBook-Air", AWAY);
    const f = file("shop");
    let peer = await hello(c, AWAY);
    expect(await status(first, f, copy(c)), "sealed at once, so that the old computer can go off").toEqual(["stored"]);
    expect(await told(peer), "nothing to ask for yet").toBe(0);
    expect(await mine(c)).toEqual([]);
    await fails(fetchCopy(c, f), 404, "not_found");
    await later(HOUR);
    expect(await told(peer)).toBe(1);
    expect(await mine(c)).toEqual(["shop/.env@1"]);

    for (const why of ["managed", "shared"]) {
      peer = await hello(c, AWAY, { valuesApart: why });
      expect(await computer(c)).toMatchObject({ apart: why });
      expect(await mine(c)).toEqual([]);
      await fails(fetchCopy(c, f), 404, "not_found");
      expect(await status(first, file("other"), copy(c))).toEqual(["no_key"]);
    }
    await hello(c, AWAY, { valuesApart: "something" });
    expect(await computer(c)).not.toHaveProperty("apart");
    await fails(fetchCopy(c, f), 404, "not_found"); // the hub kept no bytes for it meanwhile
    expect(await status(first, f, copy(c, "again", 2))).toEqual(["stored"]);
    expect(await ok(fetchCopy(c, f))).toEqual({ version: 2, sealed: sealed("again") });

    await stopIt(c);
    expect(await mine(c)).toEqual([]);
    await fails(fetchCopy(c, f), 404, "not_found");
  });

  it("the other computers hear when one is not apart any more", async () => {
    const old = await hello(first);
    const c = await letIn("MacBook-Air");
    await hello(c, HOME, { valuesApart: "managed" });
    await told(old);
    await hello(c, HOME, { valuesApart: "managed" });
    expect(await told(old)).toBe(0);
    await hello(c);
    expect(await told(old)).toBe(1);
  });

  it("another computer's copies are not there for the one that asks", async () => {
    await hello(first);
    const [a, b] = [await join("A"), await join("B")];
    await status(first, file("shop"), copy(a, "for a"));
    expect(await mine(b)).toEqual([]);
    await fails(fetchCopy(b, file("shop")), 404, "not_found");
    expect(await ok(fetchCopy(a, file("shop")))).toEqual({ version: 1, sealed: sealed("for a") });
  });
});

describe("the hour at a new place (§10.3)", () => {
  it("only another operator or country makes a computer wait: no address does, nor a hub that Cloudflare does not run", async () => {
    await hello(first);
    expect(await heldUntil(await join("Same", HOME, "198.51.100.9"))).toBeUndefined();
    // What Cloudflare does not know of a place is no reason to call it known.
    for (const cf of [AWAY, { ...HOME, country: "FR" }, { ...HOME, asn: 1 }, { country: "DE" }, { asn: 3320 }, {}]) {
      const c = await join("Away", cf);
      expect(await heldUntil(c)).toBe(c.since + HOUR);
    }
    expect(await heldUntil(await join("Nowhere", null))).toBeUndefined();
  });

  it("the place of a server, of a computer that waits, and of one without a yes is no known one", async () => {
    await hello(first);
    await server(); // it is AWAY
    const stranger = await join("Stranger", AWAY);
    const second = await join("Second", AWAY);
    expect(await heldUntil(second)).toBe(second.since + HOUR);
    await fails(endHour(stranger, second), 403, "forbidden");

    // It came in without a word of values: neither its card nor any screen said that it waits, and no hour ran.
    const FRANCE = { asn: 7, country: "FR" };
    const quiet = await letIn("Quiet", FRANCE, null);
    await hello(quiet, FRANCE);
    await later(2 * HOUR);
    await hello(quiet, FRANCE);
    const third = await join("Third", FRANCE);
    expect(await heldUntil(third)).toBe(third.since + HOUR);
    await fails(endHour(quiet, third), 403, "forbidden");
    clock.t += 1;
    await bring(quiet);
    expect(await heldUntil(quiet)).toBe(clock.t + HOUR);
  });

  it("a computer that stays connected says hello once, and its place counts all the same once it is in for an hour", async () => {
    await hello(first);
    const c = await join("MacBook-Air", HOME);
    await hello(c, AWAY); // it went there, and the owner let it in at home
    const early = await join("Early", AWAY);
    expect(await heldUntil(early)).toBe(early.since + HOUR);
    await later(HOUR);
    expect(await heldUntil(await join("Later", AWAY))).toBeUndefined();
  });

  it("the first computer never waits, wherever the owner gives it a yes", async () => {
    await hello(first, AWAY);
    await bring(first);
    expect(await heldUntil(first)).toBeUndefined();
    expect((await computer(first)).yes).toBeDefined();
  });

  it("ends by the clock, once, also for a computer that is off then", async () => {
    await hello(first);
    const c = await join("MacBook-Air", AWAY);
    await status(first, file("shop"), copy(c));
    await later(HOUR - 1000);
    expect(await heldUntil(c)).toBeDefined();
    await later(1000);
    expect(await heldUntil(c)).toBeUndefined();
    const peer = await hello(c, AWAY);
    expect(await mine(c)).toEqual(["shop/.env@1"]);
    await told(peer);
    await later(HOUR);
    expect(await told(peer)).toBe(0);
  });

  it("ends by a command on another computer that counts, and by nobody else", async () => {
    await hello(first);
    const c = await join("MacBook-Air", AWAY);
    const young = await join("Young", HOME);
    const peer = await hello(c, AWAY);
    await status(first, file("shop"), copy(c));
    for (const who of [c, young, { cookie: web.cookie }, admin(), await server()]) await fails(endHour(who, c), 403, "forbidden");
    await fails(endHour({}, c), 401, "unauthorized");
    await fails(endHour(first, { id: NOBODY }), 404, "not_found");
    expect(await mine(c)).toEqual([]);
    await told(peer);
    await ok(endHour(first, c), 204);
    expect(await told(peer)).toBe(1);
    expect(await mine(c)).toEqual(["shop/.env@1"]);
    await ok(endHour(first, c), 204); // twice
    expect(await told(peer)).toBe(0);
  });

  it("no two devices get one name, since that command goes by it", async () => {
    await hello(first);
    await join("MacBook-Air");
    const c = await join("Other", AWAY);
    const rename = (name: string) => call("PATCH", `/v1/devices/${c.id}`, { cookie: web.cookie }, { name });
    for (const name of ["MacBook-Air", "macbook-air"]) await fails(rename(name), 409, "already_exists");
    await ok(rename("other")); // its own, in other letters
  });

  it("a yes on the page starts an hour at a new place and never shortens one that runs", async () => {
    await hello(first);
    const c = await join("MacBook-Air", AWAY);
    await hello(c, HOME); // now it is at a place that is known
    await bring(c);
    expect(await heldUntil(c)).toBe(c.since + HOUR);

    const old = await letIn("Old", HOME, null);
    await hello(old, { asn: 7, country: "FR" });
    await bring(old);
    expect(await heldUntil(old)).toBe(clock.t + HOUR);
  });

  it("Stop lasts: the next yes starts a whole hour, however long the computer is in, and its own place is no known one", async () => {
    await hello(first);
    const c = await join("MacBook-Air", AWAY);
    await later(HOUR - 60_000);
    await stopIt(c);
    await bring(c);
    expect(await heldUntil(c), "a minute was left of the first one").toBe(clock.t + HOUR);

    await later(3 * HOUR);
    await hello(c, AWAY); // it counts now, and its place is noted
    expect(await heldUntil(await join("Friend", AWAY))).toBeUndefined();
    await stopIt(c);
    expect(await inApp((app) => app.db.all("SELECT * FROM value_place WHERE device = ?", c.id))).toEqual([]);
    await fails(endHour(c, c), 403, "forbidden");
    const other = await join("Other", AWAY);
    expect(await heldUntil(other), "a stopped one says nothing of a place").toBe(other.since + HOUR);
    await fails(endHour(c, other), 403, "forbidden");
    clock.t += 1;
    await bring(c);
    expect(await heldUntil(c)).toBe(clock.t + HOUR);
    await status(first, file("shop"), copy(c));
    expect(await mine(c)).toEqual([]);
  });

  it("a computer that is removed takes its places along, and a recovery every place", async () => {
    await hello(first);
    const c = await join("MacBook-Air", AWAY);
    await later(HOUR);
    await hello(c, AWAY);
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${c.id}`, { cookie: web.cookie }), 204);
    clock.t += 30 * DAY;
    await signIn();
    const next = await join("Next", AWAY);
    expect(await heldUntil(next)).toBe(next.since + HOUR);

    await inApp((app) => app.db.setMeta("bootstrap_used", []));
    clock.t += 1;
    await ok(call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, { recover: true, laptop: { name: "New", appVersion: "0.2.0", os: "darwin", arch: "arm64" } }), 201);
    expect(await inApp((app) => app.db.all("SELECT * FROM value_place"))).toEqual([]);
  });

  it("keeps a place for ninety days, writes a known one once a day, and at most so many", async () => {
    await hello(first);
    const places = () => inApp((app) => app.db.all<{ place: string; at: number }>("SELECT place, at FROM value_place ORDER BY at"));
    expect(await places()).toEqual([{ place: "3320 DE", at: clock.t }]);
    const at = clock.t;
    await hello(first);
    expect((await places())[0]!.at).toBe(at);
    clock.t += DEFAULTS.ownerPlaceNoteMs;
    await hello(first);
    expect((await places())[0]!.at).toBe(clock.t);
    for (let asn = 1; asn <= DEFAULTS.ownerPlacesMax; asn++) await hello(first, { asn, country: "DE" });
    expect(await places()).toHaveLength(DEFAULTS.ownerPlacesMax);
    expect((await places()).map((p) => p.place)).not.toContain("3320 DE");
    clock.t += DEFAULTS.ownerPlacesDays * DAY;
    await signIn(); // the web session is over, too
    const c = await join("MacBook-Air", { asn: 5, country: "DE" });
    expect(await heldUntil(c)).toBe(c.since + HOUR);
    await hello(first);
    expect(await places(), "the old ones went").toHaveLength(1);
  });
});

describe("two computers that seal, and a computer that has a file (§10.2, §10.5)", () => {
  it("two make one record: the second is stale, a later edit replaces it, and once the file is there nothing is kept", async () => {
    await hello(first);
    const [b, c] = [await join("B"), await join("C")];
    const f = file("shop");
    const t = clock.t;
    expect((await put(first, f, ["A"], [copy(c, "one")], t)).copies).toMatchObject([{ status: "stored", version: 1 }]);
    expect((await put(b, f, ["B"], [copy(c, "two")], t - 5)).copies).toMatchObject([{ status: "stale", version: 1 }]);
    expect((await put(b, f, ["B"], [copy(c, "two", 2)], t + 1)).copies).toMatchObject([{ status: "stored", version: 2 }]);
    expect((await view()).files[0].copies).toMatchObject([{ to: c.id, version: 2, by: b.id }]);
    expect(await said(f), "the one whose names stood there has the file; the other one compared its own with none yet").toEqual(
      expect.arrayContaining([{ deviceId: first.id, at: t, edited: t, lacks: ["B"] }, { deviceId: b.id, at: t, lacks: ["A"] }]),
    );

    clock.t += 1000;
    await took(c, f, 2, ["B"]);
    const taken = async () => (await view()).files[0];
    expect(await taken()).toMatchObject({ by: b.id, copies: [{ to: c.id, version: 2, sealKey: null }] });
    expect(await on(f)).toEqual({ [first.id]: t, [b.id]: undefined, [c.id]: t });
    expect(await mine(c)).toEqual([]);
    expect((await put(first, f, ["A"], [copy(c, "late")], t)).copies, "sealed on an older view").toEqual([{ to: c.id, status: "stale", version: 2 }]);
    const before = await taken();
    clock.t += 1000;
    await took(c, f, 2, ["B"]); // its answer was lost
    await ok(have(c, file("unknown"), { ...file("unknown"), version: 1 }), 204); // the hub does not know this one
    expect(await taken()).toEqual(before);
    expect((await view()).files).toHaveLength(1);
    expect(await status(first, f, copy(first))).toEqual(["no_key"]); // nobody seals for himself
  });

  it("a later edit from before the computer got the file comes after all; what is written there since stays where it is", async () => {
    await hello(first);
    const [b, c] = [await join("B"), await join("C")];
    const f = file("shop");
    clock.t += 60_000;
    const t = clock.t;
    await put(first, f, ["A"], [copy(c, "old")], t - 50_000); // B, with the later text, was off
    await took(c, f);
    expect(await says(c, { first, b })).toEqual([1]);

    clock.t += 5000;
    await hello(b);
    expect((await put(b, f, ["A"], [copy(c, "older", 2)], t - 50_000)).copies[0].status, "what it has already").toBe("stale");
    expect((await put(b, f, ["A"], [copy(c, "since", 2)], clock.t)).copies[0].status, "a change since").toBe("stale");
    await put(b, f, ["A"], [], t - 10_000);
    expect(await says(c, { first, b }), "its text is the one of before").toEqual([0, "coming b 1"]);
    expect((await put(b, f, ["A"], [copy(c, "later", 2)], t - 10_000)).copies[0].status).toBe("stored");
    expect(await mine(c)).toEqual(["shop/.env@2"]);
    await took(c, f, 1); // said late: the newer copy waits still
    expect(await mine(c)).toEqual(["shop/.env@2"]);
    await took(c, f, 2);
    expect((await on(f))[c.id]).toBe(t - 10_000);
    expect(await says(c, { first, b })).toEqual([1]);
  });

  it("what still waits for a computer follows the file that it is of, and no change of another one", async () => {
    await hello(first);
    const [b, c] = [await join("B"), await join("C")];
    const f = file("shop");
    clock.t += 60_000;
    const t = clock.t;
    await put(first, f, ["A"], [copy(c, "old")], t - 50_000);
    await took(c, f);
    await put(b, f, ["A"], [copy(c, "later", 2)], t - 10_000);
    clock.t += 60_000;
    expect((await put(first, f, ["A"], [copy(c, "elsewhere", 3)], clock.t)).copies[0].status).toBe("stale");
    expect((await put(b, f, ["A"], [copy(c, "the latest", 3)], clock.t)).copies[0].status).toBe("stored");
    expect(await mine(c)).toEqual(["shop/.env@3"]);
    await took(c, f, 3);
    clock.t += 60_000;
    expect((await put(b, f, ["A"], [copy(c, "and one more", 4)], clock.t)).copies[0].status, "nothing waits any more").toBe("stale");
  });

  it("a computer's own file counts at once, and is compared with the others' once", async () => {
    const peer = await hello(first);
    const c = await join("C");
    const f = file("shop");
    await put(first, f, ["A"], [copy(c)]);
    await told(peer);
    await ok(have(c, f), 204);
    expect(await told(peer), "the other one hears that a copy is wanted").toBe(1);
    const edited = clock.t;
    expect(await on(f)).toEqual({ [first.id]: edited, [c.id]: undefined });
    expect(await says(c, { first })).toEqual([1]);
    expect(await mine(c), "the copy still waits: its values can be others").toEqual(["shop/.env@1"]);
    await took(c, f);
    expect(await told(peer)).toBe(0);
    expect(await on(f)).toEqual({ [first.id]: edited, [c.id]: edited });
    expect(await mine(c)).toEqual([]);
    expect(await status(first, f, copy(c, "again", 2))).toEqual(["stale"]);
  });

  it("a name that came later does not count as here, until the computer has it", async () => {
    await hello(first);
    const [b, c] = [await join("B"), await join("C")];
    const f = file("shop");
    const all = { first, b, c };
    await put(first, f, ["A"], [copy(c)]);
    await took(c, f);
    await ok(have(b, f), 204); // its own
    clock.t += 60_000;
    await hello(first);
    await put(first, f, ["A", "NEW"], []);
    expect(await says(c, all), "no copy brings it").toEqual([0, "later first 1"]);
    expect(await says(b, all), "it was compared with none yet").toEqual([0, "coming first 1"]);
    clock.t += 1000;
    await ok(have(c, { ...f, names: ["A", "NEW"] }), 204); // the owner put it there himself
    expect(await says(c, all)).toEqual([1]);
    expect(await status(first, f, copy(c, "with it", 2)), "a change since").toEqual(["stale"]);
  });

  it("the names of the latest edit stand there, and those of every other file are known beside them", async () => {
    await hello(first);
    const [b, c] = [await join("B"), await join("C")];
    const f = file("shop");
    clock.t += 60_000;
    const t = clock.t;
    const names = async () => (await view()).files.map((x: Json) => [x.names.join(), x.by])[0];
    await put(first, f, ["A", "B"], [], t);
    for (const older of [["A"], ["A", "C", "D"], [], ["A", "B", "C"]]) await put(b, f, older, [], t - 1000);
    expect(await names()).toEqual(["A,B", first.id]);
    expect(await lacks(f), "D was taken out there, and is nowhere now").toEqual({ [first.id]: "C", [b.id]: "" });
    await ok(have(c, f), 204);
    expect((await lacks(f))[c.id]).toBe("B,C");

    clock.t += 1000;
    await put(first, f, ["A"], []);
    expect(await names()).toEqual(["A", first.id]);
    expect(await lacks(f), "what the latest edit took out nobody lacks").toEqual({ [first.id]: "C", [b.id]: "", [c.id]: "C" });
    await put(b, f, ["A", "B", "C", "E"], [], clock.t + 1);
    expect(await names()).toEqual(["A,B,C,E", b.id]);
    expect(await lacks(f), "nor does it come back to the one that took it out").toEqual({ [first.id]: "C,E", [b.id]: "", [c.id]: "B,C,E" });
  });

  it("three files that were made apart end with the names of all of them, whichever copy came first", async () => {
    await hello(first);
    await bring(first);
    const [b, c] = [await join("B"), await join("C")];
    const f = file("shop");
    const all = { first, b, c };
    clock.t += 60_000;
    const t = clock.t;
    const each: [Computer, string[], number][] = [[first, ["A", "ONE"], t - 3000], [b, ["A", "TWO"], t - 2000], [c, ["A", "THREE"], t - 1000]];
    for (const [who, names, edited] of each) {
      await hello(who);
      await put(who, f, names, [], edited);
    }
    expect(await lacks(f)).toEqual({ [first.id]: "THREE,TWO", [b.id]: "ONE,THREE", [c.id]: "ONE,TWO" });
    expect([await says(first, all), await says(b, all), await says(c, all)]).toEqual([[0, "coming c 1"], [0, "coming c 1"], [0, "coming first 1"]]);

    // B takes the copy of C, which came in the place of the first one's.
    expect((await put(first, f, ["A", "ONE"], [copy(b, "one")], t - 3000)).copies[0].status).toBe("stored");
    expect((await put(c, f, ["A", "THREE"], [copy(b, "three", 2)], t - 1000)).copies[0].status).toBe("stored");
    const peers = [await hello(first), await hello(c)];
    for (const p of peers) await told(p);
    await took(b, f, 2, ["A", "THREE", "TWO"]);
    expect([await told(peers[0]!), await told(peers[1]!)], "it lacks a name still").toEqual([1, 1]);
    expect(await lacks(f)).toEqual({ [first.id]: "THREE,TWO", [b.id]: "ONE", [c.id]: "ONE,TWO" });
    expect((await put(c, f, ["A", "THREE"], [copy(b, "again", 3)], t - 1000)).copies[0].status, "nothing new for it").toBe("stale");
    expect((await put(first, f, ["A", "ONE"], [copy(b, "one", 3)], t - 3000)).copies[0].status, "older than what it has, with a name that it lacks").toBe("stored");
    await took(b, f, 3, ["A", "ONE", "THREE", "TWO"]);
    expect(await says(b, all)).toEqual([1]);
    expect((await on(f))[b.id], "the later one of the two").toBe(t - 1000);
    // B has all of them now, so one copy of it is enough for each of the others.
    for (const who of [first, c]) expect((await put(b, f, ["A", "ONE", "THREE", "TWO"], [copy(who, "all")], t - 2000)).copies[0].status).toBe("stored");
    for (const who of [first, c]) await took(who, f, 1, ["A", "ONE", "THREE", "TWO"]);
    expect([await says(first, all), await says(b, all), await says(c, all)]).toEqual([[1], [1], [1]]);
  });

  it("a computer whose file is gone, or stays as it is, sends none and lacks none", async () => {
    await hello(first);
    const [b, c, d] = [await join("B"), await join("C"), await join("D")];
    const f = file("shop");
    const all = { first, b, c, d };
    await put(first, f, ["A"], [copy(b), copy(c)]);
    await took(b, f);
    await ok(have(c, { ...f, version: 1, names: undefined }), 204); // a link stands there
    clock.t += 1000;
    await put(b, f, [], []); // the owner deleted it
    await put(first, f, ["A", "B"], []);
    expect([await says(b, all), await says(c, all)]).toEqual([[1], [1]]);
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${first.id}`, { cookie: web.cookie }), 204);
    expect(await says(d, all), "nobody has it any more").toEqual([0, "gone first 1"]);
  });

  it("a file that a computer left as it is lacks nothing, also when that computer sends it, until its owner changes it there", async () => {
    await hello(first);
    await bring(first);
    const b = await join("B");
    const f = file("shop");
    const all = { first, b };
    clock.t += 60_000;
    const t = clock.t;
    for (const who of [first, b]) await hello(who);
    await put(first, f, ["A", "B"], [copy(b)], t - 5000);
    await ok(have(b, { ...f, version: 1, names: undefined, edited: undefined }), 204); // a quote in its own one never ends
    expect(await says(b, all)).toEqual([1]);

    // For the first one, B sends what is in it, and says once more what is in it.
    clock.t += 15_000;
    for (const send of [() => put(b, f, ["A", "MINE"], [copy(first)], t - 8000), () => ok(have(b, { ...f, names: ["A", "MINE"], edited: t - 8000 }), 204)]) {
      await send();
      expect([await says(first, all), await says(b, all)]).toEqual([[0, "coming b 1"], [1]]);
      expect(await lacks(f)).toEqual({ [first.id]: "MINE", [b.id]: "" });
      expect((await put(first, f, ["A", "B"], [copy(b, "again", 2)], t - 5000)).copies[0].status).toBe("stale");
    }

    // The owner ends the quote, and what came for the file before comes again.
    clock.t += 15_000;
    for (const who of [first, b]) await hello(who);
    await put(b, f, ["A", "MINE"], [], clock.t);
    expect(await lacks(f)).toEqual({ [first.id]: "MINE", [b.id]: "B" });
    expect(await says(b, all)).toEqual([0, "coming first 1"]);
    expect((await put(first, f, ["A", "B"], [copy(b, "again", 2)], t - 5000)).copies[0].status).toBe("stored");
    await took(b, f, 2, ["A", "B", "MINE"]);
    expect(await says(b, all)).toEqual([1]);
  });

  it("a file that a computer left as it is is no newer for that: who took what is in it waits for nothing", async () => {
    await hello(first);
    const [b, c] = [await join("B"), await join("C")];
    const f = file("shop");
    const t = clock.t;
    await put(first, f, ["A"], [copy(b)], t);
    clock.t += 60_000;
    await ok(have(b, { ...f, version: 1, names: undefined, edited: undefined }), 204); // it has a second hard link
    await put(b, f, ["A", "MINE"], [copy(c)], t + 5000);
    clock.t += 1000;
    await ok(have(c, { ...f, version: 1, names: ["A", "MINE"], edited: t + 5000 }), 204);
    expect(await says(c, { first, b, c })).toEqual([1]);
  });

  it("a file that a computer left as it is keeps the names that it had; one that is deleted there has none", async () => {
    await hello(first);
    const [b, c] = [await join("B"), await join("C")];
    const f = file("shop");
    const all = { first, b, c };
    await put(first, f, ["A"], [copy(b)]);
    clock.t += 10_000;
    const edited = clock.t;
    await put(b, f, ["MINE"], [copy(c)], edited);
    await ok(have(c, { ...f, version: 1, names: ["MINE"], edited }), 204); // the text of B, as it is
    expect(await says(first, all)).toEqual([0, "later b 1"]);

    clock.t += 1000;
    await ok(have(b, { ...f, version: 1, names: undefined, edited: undefined }), 204); // it has a second hard link
    expect([await says(first, all), await says(b, all)], "nobody took out what is still in it").toEqual([[0, "later b 1"], [1]]);
    expect((await said(f)).filter((o) => o.asIs).map((o) => o.deviceId), "which says so").toEqual([b.id]);
    expect(await lacks(f)).toEqual({ [first.id]: "MINE", [b.id]: "", [c.id]: "A" });

    clock.t += 1000;
    await put(b, f, [], []); // the owner deleted it
    expect(await lacks(f), "the latest edit took it out").toEqual({ [first.id]: "", [b.id]: "", [c.id]: "A" });
  });

  it("a name that only an older file has goes to every computer; one that a later edit adds stays where it was written", async () => {
    await hello(first);
    await bring(first);
    const [b, c] = [await join("B"), await join("C")];
    const f = file("shop");
    const all = { first, b, c };
    clock.t += 60_000;
    const t = clock.t;
    await hello(first);
    await put(first, f, ["A"], [copy(c)], t); // B, with a file of its own, is off
    await took(c, f);
    expect(await on(f)).toEqual({ [first.id]: t, [c.id]: t });
    clock.t += 1000;
    await hello(b);
    await put(b, f, ["A", "ONLY"], [], t - 1000);
    expect(await lacks(f)).toEqual({ [first.id]: "ONLY", [b.id]: "", [c.id]: "ONLY" });
    expect([await says(first, all), await says(c, all)]).toEqual([[0, "coming b 1"], [0, "coming b 1"]]);
    const both = await put(b, f, ["A", "ONLY"], [copy(first), copy(c, "both", 2)], t - 1000);
    expect(both.copies.map((x: Json) => x.status)).toEqual(["stored", "stored"]);
    clock.t += 1000;
    await took(first, f, 1, ["A", "ONLY"]);
    await took(c, f, 2, ["A", "ONLY"]);
    expect([await says(first, all), await says(c, all)]).toEqual([[1], [1]]);
    expect(await status(first, f, copy(b)), "its own file is compared once").toEqual(["stored"]);
    await took(b, f, 1, ["A", "ONLY"]);

    // C has that text, and its owner adds a name there.
    clock.t += 60_000;
    await hello(b);
    await put(c, f, ["A", "NEW", "ONLY"], [], clock.t);
    expect(await lacks(f)).toEqual({ [first.id]: "NEW", [b.id]: "NEW", [c.id]: "" });
    expect([await says(first, all), await says(b, all)]).toEqual([[0, "later c 1"], [0, "later c 1"]]);
    expect((await put(c, f, ["A", "NEW", "ONLY"], [copy(b, "with it", 2)])).copies[0].status, "to bring a change is not this part").toBe("stale");
  });

  it("a text that goes out once more is no new one: what was changed elsewhere since stays there, whoever speaks first", async () => {
    await hello(first);
    const [one, two] = [file("one"), file("two")];
    const t = clock.t;
    for (const f of [one, two]) await put(first, f, ["A"], [], t);

    // The owner adds a name to both on B, which comes in later. The first computer seals both for it then, and works the time
    // of its own edit out anew: it is a few milliseconds off (§4.4).
    clock.t += 60_000;
    const edited = clock.t;
    clock.t += 5000;
    const b = await join("B");
    await hello(first);
    const seals = async (f: Json) => expect((await put(first, f, ["A"], [copy(b)], t + 3)).copies[0].status).toBe("stored");
    const speaks = (f: Json) => ok(have(b, { ...f, names: ["A", "NEW"], edited }), 204);
    await seals(one);
    await speaks(one);
    await speaks(two);
    await seals(two);
    expect(await says(first, { first, b })).toEqual([0, "later b 2"]);
    const { files } = await view();
    expect(files.map((f: Json) => f.on.find((o: Json) => o.deviceId === first.id).at)).toEqual([t, t]);
    expect(files.map((f: Json) => f.at), "by which a new computer knows that its own file is the younger one (§4.4)").toEqual([t, t]);
    expect(await rows(() => put(first, file("three"), ["A"], [], t)), "names that are new here").toBe(1);
    for (const off of [-3, 3]) expect(await rows(() => put(first, file("three"), ["A"], [], t + off)), "and once more").toBe(0);
  });

  it("a merge elsewhere is as new as the edit in it, however soon that was after the file came here", async () => {
    await hello(first);
    const [one, two] = [file("one"), file("two")];
    for (const f of [one, two]) await put(first, f, ["A"], [], clock.t);
    clock.t += 5000;
    const edited = clock.t;
    clock.t += 60_000;
    const [b, c] = [await join("B"), await join("C")];
    for (const f of [one, two]) await put(b, f, ["A", "NEW"], [copy(c)], edited);

    // C merges it into a file of its own. That text has a time from before the edit, so that it never wins over it (§10.5).
    const has = (f: Json) => ok(have(c, { ...f, version: 1, names: ["A", "NEW"], edited: edited - 1 }), 204);
    const sends = (f: Json) => put(c, f, ["A", "NEW"], [], edited - 30_000);
    await has(one);
    await sends(one);
    await sends(two);
    await has(two);
    expect(await says(first, { first, b, c })).toEqual([0, "later b 2"]);
    expect((await view()).files.map((f: Json) => f.by), "whose edit it is").toEqual([b.id, b.id]);
  });

  it("an edit on both: what was changed elsewhere since stays there, whoever speaks first", async () => {
    await hello(first);
    const [one, two] = [file("one"), file("two")];
    const t = clock.t;
    for (const f of [one, two]) await put(first, f, ["A"], [], t);
    clock.t += 60_000;
    const edited = clock.t; // the owner adds a name to both on B, which comes in later
    clock.t += 20_000;
    const own = clock.t; // and changes a value of both on the first computer
    clock.t += 20_000;
    const b = await join("B");
    await hello(first);
    const seals = async (f: Json) => expect((await put(first, f, ["A"], [copy(b)], own)).copies[0].status).toBe("stored");
    const speaks = (f: Json) => ok(have(b, { ...f, names: ["A", "NEW"], edited }), 204);
    await seals(one);
    await speaks(one);
    await speaks(two);
    await seals(two);
    expect(await says(first, { first, b })).toEqual([0, "later b 2"]);
    for (const f of [one, two]) expect((await said(f)).find((o) => o.deviceId === first.id), "since when it has the file").toMatchObject({ at: t });
  });

  it("what the owner took out stays out when a computer that got the whole text passes it on", async () => {
    await hello(first);
    const [b, c] = [await join("B"), await join("C")];
    const all = { first, b, c };
    for (const [i, off] of [-3, 0, 3].entries()) {
      for (const who of [first, b, c]) await hello(who);
      const f = file(`shop-${i}`);
      await put(first, f, ["A", "OUT"], [copy(b)]);
      await ok(have(b, { ...f, version: 1, names: ["A", "OUT"], edited: clock.t }), 204);
      clock.t += 60_000;
      const out = clock.t;
      await put(first, f, ["A"], [copy(c)], out);
      await ok(have(c, { ...f, version: 1, names: ["A"], edited: out }), 204);
      clock.t += 60_000;
      const d = await join(`D${i}`);
      for (const who of [first, b, c]) await hello(who);
      expect((await put(c, f, ["A"], [copy(d)], out + off)).copies[0].status).toBe("stored");
      expect((await view()).files.find((x: Json) => x.root === f.root).by, "whose edit it is").toBe(first.id);
      expect(await lacks(f), `${off} ms off`).toEqual({ [first.id]: "", [b.id]: "", [c.id]: "" });
    }
    expect(await says(c, all)).toEqual([3]);
  });

  it("a copy that replaces the whole text of an earlier one takes no name out; only the owner does", async () => {
    await hello(first);
    const [b, c, d] = [await join("B"), await join("C"), await join("D")];
    const f = file("shop");
    const all = { first, b, c, d };
    clock.t += 60_000;
    const t = clock.t;
    for (const who of [first, b]) await hello(who);
    await put(first, f, ["A", "ONE"], [copy(c), copy(d)], t - 2000);
    for (const who of [c, d]) await ok(have(who, { ...f, version: 1, names: ["A", "ONE"], edited: t - 2000 }), 204);
    await put(b, f, ["A", "TWO"], [copy(c, "two", 2), copy(d, "two", 2)], t - 1000);
    await ok(have(c, { ...f, version: 2, names: ["A", "TWO"], edited: t - 1000 }), 204); // the text of B, as it is
    await ok(have(d, { ...f, version: 2, names: ["A", "TWO"], edited: clock.t }), 204); // its owner took ONE out before TWO came
    expect(await lacks(f)).toEqual({ [first.id]: "TWO", [b.id]: "ONE", [c.id]: "ONE", [d.id]: "" });
    expect([await says(c, all), await says(d, all)]).toEqual([[0, "coming first 1"], [1]]);
    const again = await put(first, f, ["A", "ONE"], [copy(c, "one", 3), copy(d, "one", 3)], t - 2000);
    expect(again.copies.map((x: Json) => x.status)).toEqual(["stored", "stale"]);
    await ok(have(c, { ...f, version: 3, names: ["A", "ONE", "TWO"], edited: t - 1000 }), 204);
    expect(await says(c, all)).toEqual([1]);
  });

  it("a file that is gone where it came from comes no more to who has not taken it; a server keeps what the owner allowed", async () => {
    await hello(first);
    const [b, box] = [await join("B"), await server()];
    const f = file("shop");
    await put(first, f, ["A"], [copy(b), copy(box)]);
    clock.t += 1000;
    await put(b, f, [], []);
    expect((await view()).files[0], "that it is not on another one says nothing").toMatchObject({ names: ["A"], by: first.id });
    expect(await mine(b)).toEqual(["shop/.env@1"]);
    await put(first, f, [], []);
    expect(await mine(b)).toEqual([]);
    expect(await inApp((app) => app.db.all("SELECT device FROM value_copy WHERE sealed IS NOT NULL"))).toEqual([{ device: box.id }]);
    clock.t += 1000;
    expect(await status(first, f, copy(b, "new", 2)), "made again").toEqual(["stored"]);
    expect(await mine(b)).toEqual(["shop/.env@2"]);
    await ok(call("PUT", "/v1/values/files", first, { ...f, names: [], copies: [], left: "tracked", edited: clock.t }));
    expect(await mine(b), "git takes it along from now on").toEqual([]);
  });

  it("a file that stays where it is says why, with no name, and never in the place of names that another computer sent", async () => {
    await hello(first);
    const [b, c] = [await join("B"), await join("C")];
    const f = file("shop");
    const left = (by: Computer, why: Json, x = f, more: Json = {}) => call("PUT", "/v1/values/files", by, { ...x, names: [], copies: [], left: why, ...more });
    await ok(left(first, "tracked"));
    expect((await view()).files).toMatchObject([{ names: [], by: first.id, left: "tracked", copies: [] }]);
    const all = { first, b, c };
    expect([await says(first, all), await says(c, all)]).toEqual([[1], [0, "left first 1"]]);
    await ok(have(c, { ...f, names: undefined }), 204); // git brought it there
    expect(await says(c, all)).toEqual([1]);

    await ok(left(b, "link"));
    expect((await view()).files[0], "the first word stands").toMatchObject({ by: first.id, left: "tracked" });
    clock.t += 1000;
    await put(b, f, ["A"], []);
    expect((await view()).files[0]).toMatchObject({ names: ["A"], by: b.id });
    expect((await view()).files[0]).not.toHaveProperty("left");
    await ok(left(first, "tracked"));
    expect((await view()).files[0]).toMatchObject({ names: ["A"], by: b.id });

    await ok(left(b, "too_large"));
    expect((await view()).files[0]).toMatchObject({ names: [], by: b.id, left: "too_large" });
    await put(b, f, [], []); // it is gone
    expect(await computer(c)).toMatchObject({ projects: 0 });

    for (const [why, more] of [["other", {}], [1, {}], ["link", { names: ["A"] }], ["link", { copies: [copy(c)] }]] as const) {
      expect((await fails(left(first, why, f, more), 422, "invalid_request")).details).toMatchObject({ field: "left" });
    }
    await ok(left(b, "too_large"));
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${b.id}`, { cookie: web.cookie }), 204);
    expect((await view()).files, "it went with the computer").toEqual([]);
  });

  it("another project at the same place: every computer but the one that moved the folder hears that its files are of the one before", async () => {
    const peers = [await hello(first)];
    const [b, c] = [await join("B"), await join("C")];
    peers.push(await hello(b), await hello(c));
    const f = file("shop");
    await put(first, f, ["A"], [copy(b), copy(c)]);
    await took(b, f);
    for (const p of peers) await told(p);
    await rename(b, "shop", "old/shop");
    for (const p of peers) expect(await told(p)).toBe(1);
    expect([await ended(first), await ended(b), await ended(c)]).toEqual([["shop/.env"], [], ["shop/.env"]]);
    expect((await view()).files).toMatchObject([{ names: [], copies: [{ sealKey: null }, { sealKey: null }] }]);
    expect((await view()).files[0]).not.toHaveProperty("on");

    clock.t += 1000;
    expect((await put(b, f, ["B"], [copy(c, "of the new one", 2)])).copies[0].status).toBe("stored");
    await ok(have(c, f), 204); // its word is of the project before
    expect((await view()).files[0]).not.toHaveProperty("on");
    await isDone(c, f, file("unknown"));
    expect(await ended(c)).toEqual([]);
    expect(await mine(c)).toEqual(["shop/.env@2"]);
    await took(c, f, 2, ["B"]);
    expect(await says(c, { first, b })).toEqual([1]);
    expect(await says(first, { first, b })).toEqual([0, "coming b 1"]);
    // One that may take nothing hears it too.
    await hello(first, HOME, { valuesApart: "shared" });
    expect(await ended(first)).toEqual(["shop/.env"]);
  });

  it("the one whose names stand there has the file without a word", async () => {
    await hello(first);
    const c = await join("C");
    await put(first, file("shop"), ["A"], []);
    expect(await rows(() => ok(have(first, { ...file("shop"), edited: clock.t }), 204))).toBe(0);
    expect(await on(file("shop"))).toEqual({});
    expect(await computer(first)).toMatchObject({ projects: 1, here: 1, waits: [] });
    expect(await computer(c)).toMatchObject({ projects: 1, here: 0 });
  });

  it("a project that is forgotten, or that moved away, is on no computer any more", async () => {
    await hello(first);
    const c = await join("C");
    await put(first, file("shop"), ["A"], []);
    await ok(have(c, file("shop")), 204);
    await ok(call("DELETE", `/v1/values/files?spaceId=${dep.space.spaceId}&root=shop`, first), 204);
    await put(first, file("shop"), ["A"], []);
    expect((await view()).files[0]).not.toHaveProperty("on");
    await ok(have(c, file("shop")), 204);
    await inApp((app) => app.run(() => app.values.projectLeft(dep.space.spaceId, "shop", clock.t - 1)));
    expect((await view()).files[0], "it said so since").toHaveProperty("on");
    await inApp((app) => app.run(() => app.values.projectLeft(dep.space.spaceId, "shop", Infinity)));
    expect((await view()).files[0]).not.toHaveProperty("on");
  });

  it("what is known already writes nothing, but names that come after the folder went are about the one that is there now", async () => {
    await hello(first);
    const at = clock.t;
    await put(first, file("shop"), ["A"], [], at);
    const file0 = async () => (await view()).files[0];
    clock.t += 1000;
    await put(first, file("shop"), ["A"], [], at);
    expect(await file0()).toMatchObject({ at });
    await inApp((app) => app.run(() => app.values.folderGone(dep.space.spaceId, "shop", clock.t)));
    clock.t += 1000;
    await put(first, file("shop"), ["A"], [], at);
    expect(await file0()).toMatchObject({ at: clock.t });
  });

  it("refuses a list that is empty, too long or of another form", async () => {
    const f = file("shop");
    const line = "PASSWORD=not a name";
    const names = [[line], "A", Array.from({ length: DEFAULTS.valueNamesMax + 1 }, (_, i) => `N${i}`)].map((n) => [{ ...f, names: n }]);
    for (const files of [undefined, [], "x", [null], [{ spaceId: 1 }], [{ ...f, version: 0 }], [{ ...f, edited: -1 }], ...names, Array(DEFAULTS.valueHaveFilesMax + 1).fill(f)]) {
      expect(JSON.stringify(await fails(call("POST", "/v1/values/mine/have", first, { files }), 422, "invalid_request")), "nothing of it comes back").not.toContain(line);
      if (Array.isArray(files) && files.length > 0) await fails(call("POST", "/v1/values/mine/have", first, { files: [], ended: files }), 422, "invalid_request");
    }
  });
});

describe("what the page counts (§10.6)", () => {
  it("each project once, with the first reason that fits, by a computer that has the file", async () => {
    const [second, third] = [await join("Second"), await join("Third")];
    const c = await join("C");
    const peers = [await hello(first), await hello(second), await hello(third, HOME, { capabilities: [] })];
    await put(first, file("one"), ["A"], []);
    await put(first, file("two"), ["A"], []);
    await put(first, file("two", ".env.local"), ["B"], []);
    await put(second, file("three"), ["A"], []);
    await put(third, file("four"), ["A"], []);
    await put(third, file("nothing"), [], []); // no computer has it
    expect(await computer(c)).toMatchObject({ projects: 4, here: 0 });
    const waits = async (of = c) => (await computer(of)).waits.map((w: Json) => [w.why, w.by, w.projects]).sort();
    const by = (list: [string, Computer, number][]) => list.map(([why, who, n]) => [why, who.id, n]).sort();
    expect(await waits()).toEqual(by([["coming", first, 2], ["coming", second, 1], ["old", third, 1]]));

    await ok(have(c, file("one"), file("two")), 204);
    expect(await computer(c)).toMatchObject({ here: 1 });
    peers[0]!.close();
    await vi.waitFor(async () => expect(await inApp((app) => app.devices.get(first.id)!.closedAt)).not.toBeNull(), 5000);
    clock.t += DEFAULTS.wsCloseGraceMs + 1;
    expect(await waits()).toEqual(by([["off", first, 1], ["coming", second, 1], ["old", third, 1]]));
    expect(await status(first, file("two", ".env.local"), copy(c))).toEqual(["stored"]);
    expect(await waits(), "its copy is there").toEqual(by([["coming", first, 1], ["coming", second, 1], ["old", third, 1]]));

    await ok(have(second, file("four")), 204);
    expect(await waits(), "another one has it too, and can send it").toEqual(by([["coming", first, 1], ["coming", second, 2]]));
    expect((await computer(c)).waits.every((w: Json) => !("name" in w)), "the page knows their names").toBe(true);
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${third.id}`, { cookie: web.cookie }), 204);
    expect(await waits()).toEqual(by([["coming", first, 1], ["coming", second, 2]]));
    await ok(call("DELETE", `/v1/devices/${second.id}`, { cookie: web.cookie }), 204);
    expect(await waits()).toEqual(by([["coming", first, 1], ["gone", second, 1], ["gone", third, 1]]));
    expect(Object.fromEntries((await computer(c)).waits.map((w: Json) => [w.by, w.name])), "no list has these any more").toEqual({ [first.id]: undefined, [second.id]: "Second", [third.id]: "Third" });
  });

  it("one computer: itself, with everything", async () => {
    await hello(first);
    await put(first, file("shop"), ["A"], []);
    expect((await view()).computers).toEqual([{ deviceId: first.id, sealKey: first.key, projects: 1, here: 1, waits: [] }]);
  });
});

describe("what ends a yes (auth.md §11)", () => {
  /** A computer with one file there and one on its way. */
  async function ready(): Promise<{ c: Computer; yesId: string }> {
    await hello(first);
    const c = await join("C");
    await hello(c);
    await status(first, file("there"), copy(c));
    await ok(have(c, file("there")), 204);
    await status(first, file("coming"), copy(c));
    return { c, yesId: (await computer(c)).yes.yesId };
  }
  const bytes = (c: Computer) => inApp((app) => app.db.all("SELECT name FROM value_copy WHERE device = ? AND sealed IS NOT NULL", c.id).length);

  it("Stop: the yes and what it has not fetched go, what is there stays, and a new yes brings the rest as the next version", async () => {
    const { c, yesId } = await ready();
    const peer = await hello(c);
    await ok(stop(yesId), 204);
    expect(await told(peer)).toBe(1);
    await fails(stop(yesId), 404, "not_found");
    expect(await bytes(c)).toBe(0);
    expect(await computer(c)).toMatchObject({ here: 1, waits: [{ why: "coming", projects: 1 }] });
    expect(await status(first, file("coming"), copy(c, "late", 2))).toEqual(["no_key"]);
    await bring(c);
    expect(await status(first, file("coming"), copy(c, "again", 2))).toEqual(["stored"]);
    expect(await mine(c)).toEqual(["coming/.env@2"]);
  });

  it("another key: its copies and its yes go, the owner hears it, and the files that are there stay there", async () => {
    const { c } = await ready();
    const old = await hello(first);
    await told(old);
    const before = c.key;
    c.key = newKey();
    await hello(c);
    expect(await told(old)).toBe(1);
    expect(await bytes(c)).toBe(0);
    expect(await computer(c)).toMatchObject({ sealKey: c.key, here: 1 });
    expect(await computer(c)).not.toHaveProperty("yes");
    const { warnings } = await ok(call("GET", "/v1/status", { cookie: web.cookie }));
    expect(warnings.map((w: Json) => w.details?.event)).toContain("seal_key_changed");
    await hello(first, HOME, { sealKey: c.key });
    expect((await computer(first)).sealKey, "two computers never share a key").toBe(first.key);
    c.key = before;
    await hello(c);
    expect(await computer(c), "an old yes does not come back with the old key").not.toHaveProperty("yes");
  });

  it("a yes that was asked for an earlier key counts for nothing", async () => {
    const { c } = await ready();
    const o = await ok(askYes(c));
    c.key = newKey();
    await hello(c);
    await ok(call("POST", "/v1/values/yes", { cookie: web.cookie }, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) }), 201);
    expect(await computer(c)).not.toHaveProperty("yes");
    expect(await status(first, file("coming"), copy(c, "x", 2))).toEqual(["no_key"]);
  });

  it("removal: nothing of it is left, its token opens nothing, and it is not told what waited", async () => {
    const { c } = await ready();
    await ok(call("POST", "/v1/values/refused", c, { deviceId: c.id, sealKey: c.key }), 204);
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${c.id}`, { cookie: web.cookie }), 204);
    for (const res of [call("GET", "/v1/values/mine", c), fetchCopy(c, file("coming")), have(c, file("coming")), endHour(c, first), call("POST", "/v1/values/refused", c, { deviceId: first.id, sealKey: first.key })]) {
      expect((await fails(res, 401, "unauthorized")).details).toEqual({ reason: "revoked" });
    }
    expect(await status(first, file("coming"), copy(c, "x", 2))).toEqual(["no_key"]);
    const left = await inApp((app) => ["value_copy", "value_yes", "value_on", "value_refused"].map((t) => app.db.all(`SELECT * FROM ${t}`).length));
    expect(left).toEqual([0, 0, 0, 0]);
    expect((await view()).computers).toHaveLength(1);
    await fails(askYes(c), 404, "not_found");
    await fails(endHour(first, c), 404, "not_found");
  });

  it("a deleted passkey takes the yeses along that it signed", async () => {
    const { c } = await ready();
    await stepUp(web);
    const { passkeys } = await ok(call("GET", "/v1/passkeys", { cookie: web.cookie }));
    await ok(call("DELETE", `/v1/passkeys/${passkeys[0].passkeyId}?force=1`, { cookie: web.cookie }), 204);
    expect((await view({ token: first.token })).computers.map((x: Json) => x.yes)).toEqual([undefined, undefined]);
    expect(await mine(c)).toEqual([]);
  });

  it("a recovery: no yes is left, and the computer that gets the first one's id has nothing yet", async () => {
    const { c } = await ready();
    await put(first, file("alone"), ["A"], []);
    await inApp((app) => app.db.setMeta("bootstrap_used", []));
    clock.t += 1;
    const back = await ok(call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, { recover: true, laptop: { name: "New", appVersion: "0.2.0", os: "darwin", arch: "arm64" } }), 201);
    expect(back.laptop.device.deviceId).toBe(first.id);
    const at = { id: first.id, token: back.laptop.token, key: newKey() };
    await signIn();
    const all = await view();
    expect(all.computers.map((x: Json) => x.yes)).toEqual([undefined, undefined]);
    expect(all.files.find((f: Json) => f.root === "there"), "the one that has the file sends it now").toMatchObject({ by: c.id });
    // Nobody but the first one had these two.
    expect(await computer(at)).toMatchObject({ sealKey: null, projects: 3, here: 0 });
    expect((await computer(at)).waits.map((w: Json) => [w.why, w.by, w.projects]).sort()).toEqual([["coming", c.id, 1], ["gone", first.id, 2]]);
    await hello(at);
    const { warnings } = await ok(call("GET", "/v1/status", { cookie: web.cookie }));
    expect(warnings.map((w: Json) => w.details?.event)).not.toContain("seal_key_changed");
    await bring(at);
    expect(await computer(at)).toMatchObject({ sealKey: at.key });
  });

  it("a recovery on the same computer: it sends the names of its files again, and one that another computer has is that one's", async () => {
    await hello(first);
    const edited = clock.t;
    for (const root of ["mine", "theirs"]) await put(first, file(root), ["A"], [], edited);
    await inApp((app) => app.db.setMeta("bootstrap_used", []));
    clock.t += 1;
    const back = await ok(call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, { recover: true, laptop: { name: "Same", appVersion: "0.2.0", os: "darwin", arch: "arm64" } }), 201);
    first = { ...first, token: back.laptop.token };
    await signIn();
    await hello(first);
    const c = await join("C");
    await hello(c);
    const names = async (who?: Who) => Object.fromEntries((await view(who)).files.map((f: Json) => [f.root, f.names]));
    // A computer sends the names of its own file only when the hub shows others, or none (values.md §4.5).
    expect(await names(first)).toEqual({ mine: [], theirs: [] });
    expect([await names(c), await names()]).toEqual([{ mine: ["A"], theirs: ["A"] }, { mine: ["A"], theirs: ["A"] }]);

    await put(first, file("mine"), ["A"], [], edited);
    expect(await names(first)).toEqual({ mine: ["A"], theirs: [] });
    expect(await computer(first)).toMatchObject({ projects: 2, here: 1 });

    await ok(have(c, file("theirs"), file("mine")), 204);
    const files = Object.fromEntries((await view()).files.map((f: Json) => [f.root, [f.by, f.on?.map((o: Json) => o.deviceId)]]));
    expect(files).toEqual({ mine: [first.id, expect.arrayContaining([first.id, c.id])], theirs: [c.id, [c.id]] });
    expect((await computer(first)).waits).toEqual([{ why: "coming", by: c.id, projects: 1 }]);
  });
});

describe("a computer that cannot check the yes (§10.2)", () => {
  it("is listed once until another yes comes, and only for the key that is there", async () => {
    await hello(first);
    const c = await join("C");
    const say = (sealKey: string, deviceId = c.id) => call("POST", "/v1/values/refused", first, { deviceId, sealKey });
    await fails(say(newKey()), 404, "not_found");
    await fails(say(c.key, NOBODY), 404, "not_found");
    await fails(say((await server()).key, (await server()).id), 404, "not_found");
    await ok(say(c.key), 204);
    await ok(say(c.key), 204);
    expect(await computer(c)).toMatchObject({ refusedBy: [first.id] });
    await bring(c);
    expect(await computer(c)).not.toHaveProperty("refusedBy");
    await ok(stop((await computer(c)).yes.yesId), 204);
    await ok(say(c.key), 204);
    expect(await computer(c), "there is no yes to refuse").not.toHaveProperty("refusedBy");
  });
});

describe("who may ask (§4.3)", () => {
  it("only a computer says what it has, and no route here is open to a server, a page or a stranger", async () => {
    const box = await server();
    const c = await join("C");
    const only: [string, Json][] = [
      ["/v1/values/mine/have", { files: [file("shop")] }],
      ["/v1/values/refused", { deviceId: c.id, sealKey: c.key }],
      ["/v1/values/hold/end", { deviceId: c.id }],
    ];
    for (const [path, body] of only) {
      for (const who of [{ token: box.token }, { cookie: web.cookie }, admin()]) await fails(call("POST", path, who, body), 403, "forbidden");
      await fails(call("POST", path, {}, body), 401, "unauthorized");
      await ok(call("POST", path, first, body), 204);
    }
    for (const who of [{ cookie: web.cookie }, admin()]) await fails(call("GET", "/v1/values/mine", who), 403, "forbidden");
    await fails(call("GET", "/v1/values", { token: box.token }), 403, "forbidden");
    await fails(call("PUT", "/v1/values/files", { token: box.token }, { ...file("shop"), names: [], copies: [] }), 403, "forbidden");
    await fails(call("POST", "/v1/values/yes/options", c, { project: null, deviceId: c.id }), 403, "forbidden");
    await fails(call("DELETE", `/v1/values/yes/${(await computer(c)).yes.yesId}`, c), 403, "forbidden");
  });
});

describe("what it costs (§10.7)", () => {
  it("a computer that joins 40 projects with two files each writes at most 260 rows, and a day without a change none", async () => {
    await hello(first);
    const files = Array.from({ length: 40 }, (_, i) => [file(`p${i}`), file(`p${i}`, ".env.local")]).flat();
    const taken = files.map((f) => ({ ...f, version: 1 }));
    const edited = clock.t;
    for (const f of files) await put(first, f, ["A"], [], edited);
    const c = await join("C");
    await hello(c);
    let requests = 0;
    const counted = <T>(p: Promise<T>): Promise<T> => (requests++, p);
    const written = await rows(async () => {
      await counted(view(first));
      for (const f of files) expect((await counted(put(first, f, ["A"], [copy(c)], edited))).copies[0].status).toBe("stored");
      expect(await counted(mine(c))).toHaveLength(80);
      for (const f of files) await ok(counted(fetchCopy(c, f)));
      await ok(counted(have(c, ...taken)), 204);
    });
    expect(await computer(c)).toMatchObject({ projects: 40, here: 40, waits: [] });
    expect(written).toBeLessThanOrEqual(260);
    expect(requests).toBeLessThanOrEqual(170);

    const quiet = await rows(async () => {
      await view(first);
      await view(c);
      await mine(c);
      await put(first, files[0], ["A"], [], edited);
      await ok(have(c, ...taken), 204);
      await later(DAY / 2);
    });
    expect(quiet, "but for the alarms that the day has anyway, and the last one's row counts too").toBeLessThanOrEqual(4);
  });
});
