// Environment values at the hub (values.md §3.2, §4, §5, §6.1; D-540 to D-543, D-546), through real requests, sockets and
// passkeys, under a fake clock: which copy is stored, when names change, what a machine gets with which yes, what makes no
// yes, what taking it back, another key, a removal and a recovery leave, who may ask, and what every limit answers.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { parseValuesYes } from "../../contracts/ts/src/values.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import type { Env } from "../src/env.ts";
import { setClock } from "../src/lib/clock.ts";
import { base64url, fromBase64url, sha256Hex, toHex } from "../src/lib/crypto.ts";
import { SoftAuthenticator } from "./helpers/authenticator.ts";
import { ORIGIN, bootstrap, call, cookieOf, device, fails, key, ok, stepUp, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

interface Machine {
  id: string;
  token: string;
  key: string;
  peer: Peer;
}

const NOTHING = { files: [], ended: [], yeses: [] };
const NOBODY = "dev_01m9zkxhfgt1v2w3x4y5z6a7b8";
const clock = { t: Date.now() };
const logged: string[] = [];
const machines = new Map<string, Machine>();
let dep: Deployment;
let web: Web;
let spaceId: string;
let otherSpaceId: string;
let laptop: Peer;
let count = 0;

async function withApp<T>(fn: (app: App) => T | Promise<T>): Promise<T> {
  return runInDurableObject(env.CONTROL.getByName("control"), async (instance: Control) => fn((instance as unknown as { app: App }).app));
}

// -- machines ---------------------------------------------------------------------------------------

const newKey = () => "BA" + String(++count).padStart(85, "k");

/** A connected machine of its own. Today a deployment makes one; nothing in the hub's values depends on that. */
async function machine(hello: Json = { sealKey: newKey() }): Promise<Machine> {
  const { id, token } = await withApp(async (app) => {
    const d = app.devices.create("machine", `box-${++count}`, clock.t, { wholeFolder: { at: clock.t, by: "" } });
    return { id: d.deviceId, token: await app.auth.issueDeviceToken(d.deviceId, clock.t) };
  });
  const m = { id, token, key: hello.sealKey, peer: (await device(token, "machine", hello)).peer };
  machines.set(id, m);
  return m;
}

/** The machine starts again and says this in its `hello`. */
async function again(m: Machine, hello: Json): Promise<void> {
  clock.t += 1;
  m.peer = (await device(m.token, "machine", hello)).peer;
  m.key = hello.sealKey ?? m.key;
}

const deviceView = async (id: string): Promise<Json> => (await ok(call("GET", "/v1/devices", { token: dep.laptop.token }))).devices.find((d: Json) => d.deviceId === id);
const remove = (m: Machine) => ok(call("DELETE", `/v1/devices/${m.id}`, { token: dep.admin.token }), 204);

/** How many `values.changed` the peer got since the last look: the ack comes after whatever was sent before it. */
async function told(peer: Peer): Promise<number> {
  await peer.request({ type: "presence.awake" });
  return peer.messages.splice(0).filter((m) => m.type === "values.changed").length;
}

// -- files and copies -------------------------------------------------------------------------------

const place = (root: string, name = ".env", space = spaceId) => ({ spaceId: space, root, name });
/** Bytes that nobody could open: the hub only looks at their form. */
const sealed = (text: string) => "BA" + text.padEnd(448, "_");
const copy = (m: Machine, version: Json, text = "x") => ({ to: m.id, sealKey: m.key, version, replaces: version - 1, sealed: sealed(text) });
const put = (f: Json, names: Json, copies: Json, token = dep.laptop.token) => call("PUT", "/v1/values/files", { token }, { ...f, names, copies });
const say = async (f: Json, names: string[], ...copies: Json[]): Promise<Json[]> => (await ok(put(f, names, copies))).copies;
/** Stores this version for the machine and returns its bytes, which are different for every file, machine and version. */
async function store(f: Json, m: Machine, version = 1): Promise<string> {
  const text = [f.spaceId, f.root, f.name, m.id, version].join("-").replace(/[^A-Za-z0-9]/g, "-");
  expect(await say(f, ["A"], copy(m, version, text))).toEqual([{ to: m.id, status: "stored", version }]);
  return sealed(text);
}

const wholeView = (who: Json = { token: dep.laptop.token }): Promise<Json> => ok(call("GET", "/v1/values", who));
/** What the hub holds; `now`, its clock, is not part of that. */
const view = async (who?: Json): Promise<Json> => {
  const { now: _now, ...rest } = await wholeView(who);
  return rest;
};
const same = (a: Json) => (b: Json) => a.spaceId === b.spaceId && a.root === b.root && a.name === b.name;
const fileOf = async (f: Json): Promise<Json> => (await view()).files.find(same(f));
const allOfMine = (m: Machine): Promise<Json> => ok(call("GET", "/v1/values/mine", { token: m.token }));
/** What the machine may have, and what ended. What is not decided yet (`asks`, `waiting`) has tests of its own. */
const mine = async (m: Machine): Promise<Json> => {
  const { asks: _asks, waiting: _waiting, ...rest } = await allOfMine(m);
  return rest;
};
/** What the hub says about this project alone, since every test here leaves some. */
const asksFor = async (m: Machine, f: Json): Promise<Json[]> => (await allOfMine(m)).asks.filter((a: Json) => a.spaceId === f.spaceId && a.root === f.root);
const listed = async (m: Machine): Promise<string[]> => (await mine(m)).files.map((f: Json) => `${f.root}/${f.name}@${f.version}`);
const fetchCopy = (m: Machine, f: Json) => call("GET", `/v1/values/mine/copy?${new URLSearchParams(f)}`, { token: m.token });

// -- the yes ----------------------------------------------------------------------------------------

const projectOf = (f: Json) => ({ spaceId: f.spaceId, root: f.root });
const ask = (project: Json, deviceId: Json, who = web) => call("POST", "/v1/values/yes/options", { cookie: who.cookie }, { project, deviceId });
const answer = (ceremonyId: string, response: Json, who: Json = { cookie: web.cookie }) => call("POST", "/v1/values/yes", who, { ceremonyId, response });
async function giveYes(project: Json, deviceId: string | null, who = web): Promise<Json> {
  const o = await ok(ask(project, deviceId, who));
  return ok(answer(o.ceremonyId, await who.auth.assert(o.optionsJSON), { cookie: who.cookie }), 201);
}
const takeBack = (yes: Json, who: Json = { cookie: web.cookie }) => call("DELETE", `/v1/values/yes/${yes.yesId}`, who);
/** The order in which the hub lists yeses: two that were given in one millisecond have theirs by chance. */
const listedYeses = (yeses: Json[]) => [...yeses].sort((a, b) => (a.yesId < b.yesId ? -1 : 1));
const yesIds = async (): Promise<string[]> => (await view()).yeses.map((y: Json) => y.yesId);

/** One more passkey, on another authenticator, with a web session of its own. */
async function addPasskey(owner: Web): Promise<Web & { passkeyId: string }> {
  clock.t += 1;
  await stepUp(owner);
  const o = await ok(call("POST", "/v1/auth/register/options", { cookie: owner.cookie }, {}));
  const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
  const { passkey } = await ok(call("POST", "/v1/auth/register/verify", { cookie: owner.cookie }, { ceremonyId: o.ceremonyId, response: await auth.register(o.optionsJSON), name: "Another" }), 201);
  return { ...(await signIn(auth)), passkeyId: passkey.passkeyId };
}

async function signIn(auth: SoftAuthenticator): Promise<Web> {
  const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response: await auth.assert(o.optionsJSON) });
  const cookie = cookieOf(res)!;
  await ok(res);
  return { cookie, auth };
}

// -- folders ----------------------------------------------------------------------------------------

/** A linked folder of its own, with these folders in it. */
async function linked(...paths: string[]): Promise<string> {
  const { spaceId: space } = await ok(call("POST", "/v1/spaces", { token: dep.admin.token }, { name: `Folder ${++count}`, caseInsensitive: true }), 201);
  await commit(space, paths.map(folder));
  return space;
}
const commit = (space: string, changes: Json[], who: Json = { token: dep.laptop.token }): Promise<Json> => {
  clock.t += 1000;
  return ok(call("POST", `/v1/ns/${space}/commit`, who, { idempotencyKey: key(++count), changes: changes.map((c) => ({ base: { any: true }, ...c })), options: { autoParents: true } }));
};
const folder = (path: string): Json => ({ op: "mkdir", path, mtimeMs: clock.t });
const gone = (path: string): Json => ({ op: "delete", path, recursive: true });
/** How a computer says that a folder was renamed there (state.md §4.1). */
const renamed = (space: string, from: string, to: string): Promise<Json> =>
  withApp((app) => ({ ...folder(to), movedFrom: from, movedFromVersion: app.files.tree.get(space, from)!.version, seenSeq: app.files.nsRow(space)!.head_seq }));

const passkeyOf = async (who: Web): Promise<string> => (await ok(call("GET", "/v1/auth/me", { cookie: who.cookie }))).passkeyId;

beforeAll(async () => {
  for (const m of ["debug", "log", "info", "warn", "error"] as const) vi.spyOn(console, m).mockImplementation((...args) => void logged.push(args.map(String).join(" ")));
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  spaceId = dep.space.spaceId;
  otherSpaceId = (await ok(call("POST", "/v1/spaces", { token: dep.admin.token }, { name: "Other" }), 201)).spaceId;
  laptop = (await device(dep.laptop.token, "laptop")).peer;
});

afterAll(() => {
  setClock(null);
  vi.restoreAllMocks();
  expect(logged.filter((line) => /[A-Za-z0-9_-]{448}|secret/.test(line)), "no log line holds sealed bytes or a refused text").toEqual([]);
});

describe("copies and names (§4.2)", () => {
  it("stores a copy only over the version it names, only with a higher one, and a repeat changes nothing", async () => {
    const m = await machine();
    const f = place("versions");
    expect(await say(f, ["A"], copy(m, 2)), "the first is version 1").toEqual([{ to: m.id, status: "stale", version: 0 }]);
    expect(await fileOf(f), "nothing stored, no names either").toBeUndefined();

    const first = copy(m, 1, "one");
    expect(await say(f, ["B", "A", "B"], first)).toEqual([{ to: m.id, status: "stored", version: 1 }]);
    const by = dep.laptop.device.deviceId;
    const held = { ...f, names: ["A", "B"], by, at: clock.t, copies: [{ to: m.id, version: 1, sealKey: m.key, by, at: clock.t }] };
    expect(await fileOf(f)).toEqual(held);
    expect(await told(m.peer)).toBe(1);

    clock.t += 1000;
    expect(await say(f, ["OTHER"], first), "sent again, since its answer was lost").toEqual([{ to: m.id, status: "stored", version: 1 }]);
    expect(await say(f, ["OTHER"], copy(m, 1, "another"))).toEqual([{ to: m.id, status: "stale", version: 1 }]);
    expect(await say(f, ["OTHER"], copy(m, 3))).toEqual([{ to: m.id, status: "stale", version: 1 }]);
    expect(await fileOf(f)).toEqual(held);
    expect(await told(m.peer)).toBe(0);

    expect(await say(f, ["C"], copy(m, 2, "two"))).toEqual([{ to: m.id, status: "stored", version: 2 }]);
    expect(await say(f, ["OTHER"], first)).toEqual([{ to: m.id, status: "stale", version: 2 }]);
    expect(await fileOf(f)).toMatchObject({ names: ["C"], at: clock.t, copies: [{ version: 2, at: clock.t }] });
    expect(await told(m.peer)).toBe(1);

    // A computer that knows higher versions than a router whose storage came back from an earlier time (§4.4).
    const over = (version: number, replaces: number, text: string) => ({ ...copy(m, version, text), replaces });
    expect(await say(f, ["C"], over(7, 1, "seven")), "it did not see version 2").toEqual([{ to: m.id, status: "stale", version: 2 }]);
    expect(await say(f, ["C"], over(7, 2, "seven"))).toEqual([{ to: m.id, status: "stored", version: 7 }]);
    expect(await say(f, ["C"], over(7, 7, "another")), "not above it").toEqual([{ to: m.id, status: "stale", version: 7 }]);
    expect((await fileOf(f)).copies).toMatchObject([{ to: m.id, version: 7 }]);
  });

  it("stores nothing for a key that is not the machine's, and says the version held", async () => {
    const [m, keyless] = [await machine(), await machine({})];
    const f = place("keys");
    await store(f, m);
    const before = await view();
    const wrong = [{ ...copy(m, 2), sealKey: newKey() }, ...[NOBODY, dep.laptop.device.deviceId, keyless.id].map((to) => ({ ...copy(m, 1), to }))];
    expect(await say(f, ["OTHER"], ...wrong)).toEqual(wrong.map(({ to }) => ({ to, status: "no_key", version: to === m.id ? 1 : 0 })));
    expect(await view()).toEqual(before);
  });

  it("takes the names that come alone or with a stored copy, from whichever computer sent them last", async () => {
    const [a, b] = [await machine(), await machine()];
    const f = place("", "apps/web/.env.local");
    const first = dep.laptop.device.deviceId;
    const second = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Second" }), 201);
    await say(f, ["B", "A"]);
    expect(await fileOf(f)).toEqual({ ...f, names: ["A", "B"], by: first, at: clock.t, copies: [] });

    clock.t += 1000;
    const res = await ok(put(f, ["C"], [copy(a, 1), copy(b, 7)], second.token));
    expect(res.copies.map((c: Json) => c.status)).toEqual(["stored", "stale"]);
    expect(await fileOf(f)).toMatchObject({ names: ["C"], by: second.device.deviceId, at: clock.t, copies: [{ to: a.id, by: second.device.deviceId }] });

    await say(f, []);
    expect(await fileOf(f)).toMatchObject({ names: [], by: first, copies: [{ to: a.id, by: second.device.deviceId }] });
    expect(await say(f, ["OLD"], copy(a, 1)), "a repeat brings no older names back").toEqual([{ to: a.id, status: "stored", version: 1 }]);
    expect((await fileOf(f)).names).toEqual([]);
  });

  it("keeps when a file got its text, by its own clock, and the names of another computer's later edit", async () => {
    const [a, b] = [await machine(), await machine()];
    const f = place("edited");
    const t = clock.t;
    const first = dep.laptop.device.deviceId;
    const second = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Second" }), 201);
    const send = (edited: number, names: string[], copies: Json[] = [], token = dep.laptop.token) => ok(call("PUT", "/v1/values/files", { token }, { ...f, names, copies, edited }));
    await send(t - 1000, ["NEW"], [copy(a, 1)]);
    // Its copy is for a machine that the first computer does not seal for: it has no other values.
    await send(t - 5000, ["OLD"], [copy(b, 1)], second.token);
    const { names, by, copies } = await fileOf(f);
    expect([names, by]).toEqual([["NEW"], first]);
    expect(copies.map((c: Json) => [c.to, c.by, c.edited]).sort()).toEqual([[a.id, first, t - 1000], [b.id, second.device.deviceId, t - 5000]].sort());
    await send(0, ["SAMPLE"], [], second.token); // a file that gives way to every other
    expect(await fileOf(f)).toMatchObject({ names: ["NEW"], by: first });

    await send(t, ["LATER"], [], second.token);
    expect(await fileOf(f)).toMatchObject({ names: ["LATER"], by: second.device.deviceId });
    await send(t + 60_000, ["AHEAD"], [copy(a, 2)]);
    expect(await fileOf(f), "no time ahead of the hub's clock").toMatchObject({ names: ["AHEAD"], by: first });
    expect((await fileOf(f)).copies.find((c: Json) => c.to === a.id)).toMatchObject({ version: 2, edited: t });

    await send(t, []);
    await send(0, ["SAMPLE"], [], second.token);
    expect(await fileOf(f), "names of nobody are no edit").toMatchObject({ names: ["SAMPLE"], by: second.device.deviceId });
    expect((await wholeView()).now).toBe(clock.t);
    await ok(call("DELETE", `/v1/devices/${second.device.deviceId}`, { token: dep.admin.token }), 204);
  });

  it("gets the time of an edit in the tables that an older hub made, and keeps what they hold", async () => {
    const m = await machine();
    const f = place("older-hub");
    await store(f, m);
    const before = await fileOf(f);
    await withApp((app) => {
      for (const table of ["value_file", "value_copy"]) app.db.run(`ALTER TABLE ${table} DROP COLUMN edited`);
      app.db.migrate();
    });
    expect(await fileOf(f)).toEqual(before);
    await ok(call("PUT", "/v1/values/files", { token: dep.laptop.token }, { ...f, names: ["A"], copies: [copy(m, 2)], edited: clock.t }));
    expect((await fileOf(f)).copies).toMatchObject([{ version: 2, edited: clock.t }]);
  });

  it("answers the bytes in `mine/copy` only", async () => {
    const m = await machine();
    const f = place("bytes");
    const bytes = await store(f, m);
    const yes = await giveYes(projectOf(f), m.id);
    const answers = [await view(), await view({ cookie: web.cookie }), await view({ token: dep.admin.token }), await mine(m), yes];
    for (const path of ["/v1/status", "/v1/devices"]) answers.push(await ok(call("GET", path, { token: m.token })));
    answers.push(await say(f, ["A"], { ...copy(m, 1), sealed: bytes }), await say(f, ["A"], copy(m, 1)));
    expect(JSON.stringify(answers)).not.toContain(bytes.slice(0, 40));
    expect(await ok(fetchCopy(m, f))).toEqual({ version: 1, sealed: bytes });
    await ok(takeBack(yes), 204);
    m.peer.send({ type: "session.ephemeral" });
    await told(m.peer);
    expect(logged.join("\n"), "what afterAll looks through holds the hub's own lines").toContain("session.ephemeral dropped");
  });
});

describe("a machine's key (§3.2)", () => {
  const events = async (m: Machine): Promise<number> =>
    (await ok(call("GET", "/v1/status", { token: m.token }))).warnings.filter((w: Json) => w.code === "security_event" && w.details.event === "seal_key_changed" && w.details.deviceId === m.id).length;

  it("keeps a first one without an event and tells the computers; takes it in its one form, also from a computer (§10.1)", async () => {
    const m = await machine({});
    await told(laptop);
    for (const sealKey of [newKey().slice(1), `${newKey()}A`, `C${newKey().slice(1)}`, newKey().replace("k", "="), 7, null]) await again(m, { sealKey });
    expect(await deviceView(m.id)).not.toHaveProperty("sealKey");
    expect(await told(laptop)).toBe(0);
    const sealKey = newKey();
    await again(m, { sealKey });
    expect((await deviceView(m.id)).sealKey).toBe(sealKey);
    expect(await told(laptop)).toBe(1);
    expect(await events(m)).toBe(0);

    const own = newKey();
    laptop = (await device(dep.laptop.token, "laptop", { sealKey: own })).peer;
    expect(await deviceView(dep.laptop.device.deviceId)).toMatchObject({ sealKey: own });
  });

  it("is never one that another machine has: then this one counts as without a key", async () => {
    const first = await machine();
    const f = place("shared");
    await store(f, first);
    const yes = await giveYes(projectOf(f), null);
    const second = await machine({ sealKey: first.key });
    expect(await deviceView(second.id)).not.toHaveProperty("sealKey");
    expect(await mine(second)).toEqual(NOTHING);
    expect([(await deviceView(first.id)).sealKey, await listed(first)]).toEqual([first.key, ["shared/.env@1"]]);
    await again(second, { sealKey: newKey() });
    expect((await deviceView(second.id)).sealKey, "its own, later").toBe(second.key);
    await ok(takeBack(yes), 204);
  });

  it("with another one drops the bytes, keeps the versions and raises one event; the same one or none changes nothing", async () => {
    const [m, other] = [await machine(), await machine()];
    const f = place("disk");
    await store(f, m);
    await store(f, m, 2);
    await store(f, other);
    const yes = await giveYes(projectOf(f), null);
    await ok(fetchCopy(m, f));
    await told(laptop);
    const before = await view();
    await again(m, { sealKey: m.key });
    await again(m, {});
    expect(await view()).toEqual(before);
    expect([await told(laptop), await events(m)]).toEqual([0, 0]);

    const old = copy(m, 3);
    await again(m, { sealKey: newKey() });
    expect([await told(laptop), await events(m)]).toEqual([1, 1]);
    const { copies } = await fileOf(f);
    expect(copies.find((c: Json) => c.to === m.id)).toMatchObject({ version: 2, sealKey: null });
    expect(copies.find((c: Json) => c.to === other.id)).toMatchObject({ version: 1, sealKey: other.key });
    expect(await mine(m), "covered still, but there is nothing for the new key").toEqual(NOTHING);
    await fails(fetchCopy(m, f), 404, "not_found");
    expect(await listed(other)).toEqual(["disk/.env@1"]);

    expect(await say(f, ["A"], old)).toEqual([{ to: m.id, status: "no_key", version: 2 }]);
    expect(await say(f, ["A"], copy(m, 1))).toEqual([{ to: m.id, status: "stale", version: 2 }]);
    const bytes = await store(f, m, 3);
    expect(await ok(fetchCopy(m, f))).toEqual({ version: 3, sealed: bytes });
    await ok(takeBack(yes), 204);
  });
});

describe("what a yes covers (§5.3)", () => {
  it("is exactly the project and the machine it names", async () => {
    const [m, other] = [await machine(), await machine()];
    const shop = [place("cover"), place("cover", "apps/web/.env.local")];
    const all = [...shop, place("cover/api"), place("Cover"), place(""), place("cover", ".env", otherSpaceId)];
    const bytes = new Map<Json, string[]>();
    for (const f of all) bytes.set(f, [await store(f, m), await store(f, other)]);

    const project = projectOf(shop[0]);
    const cases: [string, Json, string | null, Json[], Json[]][] = [
      ["one project on one machine", project, m.id, shop, []],
      ["one project on every machine", project, null, shop, shop],
      ["every project on one machine", null, m.id, all, []],
      ["every project on every machine", null, null, all, all],
    ];
    expect([await mine(m), await mine(other)], "without one, not even a place").toEqual([NOTHING, NOTHING]);
    for (const f of all) await fails(fetchCopy(m, f), 404, "not_found");
    for (const [name, p, deviceId, ...want] of cases) {
      const yes = await giveYes(p, deviceId);
      for (const [i, who] of [m, other].entries()) {
        const files = want[i]!;
        const got = await mine(who);
        expect(got.files.length, name).toBe(files.length);
        expect(got.yeses, name).toEqual(files.length > 0 ? [yes] : []);
        for (const f of all) {
          expect(got.files.filter(same(f)), name).toEqual(files.includes(f) ? [{ ...f, version: 1 }] : []);
          if (files.includes(f)) expect(await ok(fetchCopy(who, f)), name).toEqual({ version: 1, sealed: bytes.get(f)![i] });
          else await fails(fetchCopy(who, f), 404, "not_found");
        }
      }
      await ok(takeBack(yes), 204);
    }
  });

  it("holds for files that come later, and for one machine only with the key it names", async () => {
    const m = await machine();
    const f = place("later");
    const first = await giveYes(projectOf(f), m.id);
    await store(f, m);
    await store(place("later", ".env.local"), m);
    expect(await listed(m)).toEqual(["later/.env@1", "later/.env.local@1"]);

    await again(m, { sealKey: newKey() });
    await store(f, m, 2);
    expect(await mine(m)).toEqual(NOTHING);
    const second = await giveYes(projectOf(f), m.id);
    expect(await listed(m)).toEqual(["later/.env@2"]);
    const ids = await yesIds();
    expect([ids.includes(first.yesId), ids.includes(second.yesId)], "in the place of the older one").toEqual([false, true]);
    await ok(takeBack(second), 204);

    const every = await giveYes(projectOf(f), null);
    await again(m, { sealKey: newKey() });
    await store(f, m, 3);
    expect(await listed(m)).toEqual(["later/.env@3"]);
    await ok(takeBack(every), 204);
  });
});

describe("giving it (§5.1, §5.2)", () => {
  let newer: Web & { passkeyId: string };

  beforeAll(async () => {
    newer = await addPasskey(web);
  });

  it("asks the oldest passkey to sign the hash of a text that names hub, project, machine and key", async () => {
    const m = await machine();
    const project = { spaceId, root: 'a "strange" föhn\u2028' };
    const o = await ok(ask(project, m.id, newer));
    expect(parseValuesYes(o.statement)).toEqual({
      lunafold: "values-yes",
      v: 1,
      deploymentId: dep.deploymentId,
      passkeyId: await passkeyOf(web),
      project,
      deviceId: m.id,
      keys: [{ deviceId: m.id, sealKey: m.key }],
      at: clock.t,
      nonce: expect.stringMatching(/^[A-Za-z0-9_-]{43}$/),
    });
    expect(toHex(fromBase64url(o.optionsJSON.challenge))).toBe(await sha256Hex(o.statement));
    expect(o.optionsJSON).toMatchObject({ rpId: env.LUNAFOLD_RP_ID, userVerification: "required", timeout: DEFAULTS.webauthnTimeoutMs, allowCredentials: [{ id: web.auth.id, type: "public-key", transports: ["internal"] }] });

    const [one, two] = [await ok(ask(null, null)), await ok(ask(null, null))];
    const every = parseValuesYes(one.statement)!;
    expect([every.project, every.deviceId]).toEqual([null, null]);
    const withKey = (await ok(call("GET", "/v1/devices", { token: dep.laptop.token }))).devices.filter((d: Json) => d.kind === "machine" && d.sealKey !== undefined);
    expect(every.keys, "of every machine that has one").toEqual(withKey.map((d: Json) => ({ deviceId: d.deviceId, sealKey: d.sealKey })).sort((a: Json, b: Json) => (a.deviceId < b.deviceId ? -1 : 1)));
    expect(two.optionsJSON.challenge).not.toBe(one.optionsJSON.challenge);
  });

  it("keeps the text and the signature, steps up the session, and tells its machine and the computers", async () => {
    const [m, other] = [await machine(), await machine()];
    const f = place("given");
    clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
    await fails(call("POST", "/v1/setup-codes", { cookie: web.cookie }, {}), 403, "step_up_required");
    const o = await ok(ask(projectOf(f), m.id));
    const response = await web.auth.assert(o.optionsJSON);
    const { warnings } = await ok(call("GET", "/v1/status", { cookie: web.cookie }));
    for (const p of [laptop, m.peer, other.peer]) await told(p);
    const yes = await ok(answer(o.ceremonyId, response), 201);
    const { clientDataJSON, authenticatorData, signature } = response.response;
    expect(yes).toEqual({ yesId: expect.stringMatching(/^yes_[0-7][0-9a-hjkmnp-tv-z]{25}$/), statement: o.statement, clientDataJSON, authenticatorData, signature });
    expect((await view()).yeses).toContainEqual(yes);
    expect([await told(laptop), await told(m.peer), await told(other.peer)]).toEqual([1, 1, 0]);
    expect((await ok(call("GET", "/v1/auth/me", { cookie: web.cookie }))).webSession.stepUpAt).toBe(clock.t);
    expect((await ok(call("GET", "/v1/status", { cookie: web.cookie }))).warnings, "no security event").toEqual(warnings);

    const every = await giveYes(projectOf(f), null);
    expect([await told(laptop), await told(m.peer), await told(other.peer)]).toEqual([1, 1, 1]);
    await ok(takeBack(yes), 204);
    expect([await told(laptop), await told(m.peer), await told(other.peer)]).toEqual([0, 1, 0]);
    await ok(takeBack(every), 204);
    expect([await told(laptop), await told(m.peer), await told(other.peer)]).toEqual([0, 1, 1]);
  });

  it("keeps the signature as base64url with no padding, however it was sent: a machine reads no other form", async () => {
    const o = await ok(ask({ spaceId, root: "padded" }, null));
    const response = await web.auth.assert(o.optionsJSON);
    const parts = { ...response.response };
    const padded = Object.fromEntries(Object.entries(parts).map(([k, v]) => [k, typeof v === "string" ? v.padEnd(Math.ceil(v.length / 4) * 4, "=") : v]));
    expect(padded).not.toEqual(parts);
    const yes = await ok(answer(o.ceremonyId, { ...response, response: padded }), 201);
    expect(yes).toMatchObject({ clientDataJSON: parts.clientDataJSON, authenticatorData: parts.authenticatorData, signature: parts.signature });
    await ok(takeBack(yes), 204);
  });

  it("is a question of its own: taking back the yes to a mode that approves by itself leaves it open, and answers neither for the other", async () => {
    const m = await machine();
    const ownerYes = () => ok(call("POST", "/v1/auth/login/options", { cookie: web.cookie }, { stepUp: true, ownerYes: true }));
    const signIn = async (o: Json, response?: Json) => call("POST", "/v1/auth/login/verify", { cookie: web.cookie }, { ceremonyId: o.ceremonyId, response: response ?? (await web.auth.assert(o.optionsJSON)) });
    await ok(signIn(await ownerYes()));
    const [values, modes] = [await ok(ask({ spaceId, root: "own" }, m.id)), await ownerYes()];
    await ok(call("DELETE", "/v1/owner-yes", { cookie: web.cookie }), 204);
    await fails(signIn(modes), 401, "unauthorized");
    const yes = await ok(answer(values.ceremonyId, await web.auth.assert(values.optionsJSON)), 201);
    await ok(takeBack(yes), 204);
  });

  it("is made by nothing but that passkey's answer, once, in time and in the web session that asked", async () => {
    const m = await machine();
    const project = { spaceId, root: "strict" };
    const before = await view();
    const refused = async (what: string, status: number, code: string, answering: (o: Json) => Promise<Json>, who: Json = { cookie: web.cookie }) => {
      const o = await ok(ask(project, m.id));
      await fails(answer(o.ceremonyId, await answering(o.optionsJSON), who), status, code);
      await fails(answer(o.ceremonyId, await web.auth.assert(o.optionsJSON)), 401, "unauthorized");
      expect(await view(), what).toEqual(before);
    };
    await refused("another passkey", 401, "unauthorized", (o) => newer.auth.assert(o));
    await refused("no look at the owner", 401, "unauthorized", (o) => web.auth.assert(o, { userVerified: false }));
    await refused("another text", 401, "unauthorized", (o) => web.auth.assert(o, { challenge: base64url(new Uint8Array(32)) }));
    await refused("another web session", 403, "forbidden", (o) => web.auth.assert(o), { cookie: (await signIn(web.auth)).cookie });
    await refused("too late", 401, "unauthorized", (o) => {
      clock.t += DEFAULTS.webauthnChallengeTtlMs + 1;
      return web.auth.assert(o);
    });
    for (const body of [{}, { stepUp: true }, { stepUp: true, ownerYes: true }]) {
      const o = await ok(call("POST", "/v1/auth/login/options", { cookie: web.cookie }, body));
      await fails(answer(o.ceremonyId, await web.auth.assert(o.optionsJSON)), 401, "unauthorized");
    }
    expect(await view(), "a sign-in, a step-up or a yes to a mode").toEqual(before);

    const o = await ok(ask(project, m.id));
    await fails(call("POST", "/v1/auth/login/verify", { cookie: web.cookie }, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) }), 401, "unauthorized");
    const once = await ok(ask(project, m.id));
    const response = await web.auth.assert(once.optionsJSON);
    const yes = await ok(answer(once.ceremonyId, response), 201);
    await fails(answer(once.ceremonyId, response), 401, "unauthorized");
    expect((await view()).yeses).toEqual(listedYeses([...before.yeses, yes]));
    await ok(takeBack(yes), 204);
  });

  it("counts each failure as a failed sign-in", async () => {
    const who = { cookie: web.cookie, ip: "198.51.100.31" };
    const response = await web.auth.assert({ challenge: "AAAA" });
    for (let i = 0; i < DEFAULTS.loginFailuresMax; i++) await fails(answer("cer_x", response, who), 401, "unauthorized");
    await fails(answer("cer_x", response, who), 429, "rate_limited");
  });

  it("is not asked for what is not there, and a missing field never means everything", async () => {
    const [m, keyless] = [await machine(), await machine({})];
    const project = { spaceId, root: "asked" };
    for (const space of ["spc_01m4ct3ve8hmpcbsmmqz5y9jyz", "agt_claude"]) await fails(ask({ spaceId: space, root: "" }, m.id), 404, "not_found");
    await fails(ask(project, NOBODY), 404, "not_found");
    await fails(ask(project, dep.laptop.device.deviceId), 422, "invalid_request"); // a yes for a computer is for every project (§10.2)
    for (const root of ["../up", "/abs", "a//b", "a\0b"]) await fails(ask({ spaceId, root }, m.id), 400, "invalid_path");
    expect((await fails(ask(project, keyless.id), 409, "invalid_state")).details).toEqual({ state: "no_seal_key" });
    for (const p of [undefined, "asked", [], {}, { root: "asked" }, { spaceId }]) await fails(ask(p, m.id), 422, "invalid_request");
    for (const id of [undefined, 7, "", [m.id]]) await fails(ask(project, id), 422, "invalid_request");
  });
});

describe("taking it back (§5.4)", () => {
  it("names what the machine was given, at every ask, until a yes covers it again", async () => {
    const m = await machine();
    const [given, never] = [place("back"), place("back", ".env.local")];
    await store(given, m);
    await store(never, m);
    const yes = await giveYes(projectOf(given), m.id);
    await ok(fetchCopy(m, given));
    await store(given, m, 2);

    clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
    await fails(call("POST", "/v1/setup-codes", { cookie: web.cookie }, {}), 403, "step_up_required");
    await ok(takeBack(yes), 204);
    await fails(takeBack(yes), 404, "not_found");
    for (let i = 0; i < 2; i++) expect(await mine(m), "also when only an earlier version was fetched").toEqual({ files: [], ended: [given], yeses: [] });
    for (const f of [given, never]) await fails(fetchCopy(m, f), 404, "not_found");
    expect((await fileOf(given)).copies, "the sealed copy stays").toMatchObject([{ version: 2, sealKey: m.key }]);

    const wide = await giveYes(null, null);
    clock.t += 1;
    const narrow = await giveYes(projectOf(given), m.id);
    expect(await mine(m)).toEqual({ files: [{ ...given, version: 2 }, { ...never, version: 1 }], ended: [], yeses: listedYeses([wide, narrow]) });
    await ok(takeBack(wide, { token: dep.admin.token }), 204);
    expect(await mine(m), "one of two is enough").toMatchObject({ ended: [], yeses: [narrow] });
    await ok(takeBack(narrow), 204);
    expect(await mine(m), "not fetched again, but still there").toEqual({ files: [], ended: [given], yeses: [] });
  });

  it("alone ends a file: a yes that another key made useless takes nothing out before", async () => {
    const m = await machine();
    const [f, other] = [place("useless"), place("useless/other")];
    for (const x of [f, other]) await store(x, m);
    const yeses = [await giveYes(projectOf(f), m.id), await giveYes(projectOf(other), m.id)];
    for (const x of [f, other]) await ok(fetchCopy(m, x));
    const old = m.key;
    await again(m, { sealKey: newKey() });
    expect(await mine(m)).toEqual(NOTHING);
    await ok(takeBack(yeses[0]), 204);
    expect(await mine(m), "the disk may be the old one").toEqual({ files: [], ended: [f], yeses: [] });

    await ok(takeBack(await giveYes(projectOf(other), null)), 204);
    expect((await mine(m)).ended).toEqual([f, other]);
    await again(m, { sealKey: old });
    expect((await mine(m)).ended, "with its old key back, the yes for that key holds again").toEqual([f]);
    await ok(takeBack(yeses[1]), 204);
  });
});

describe("what the owner has not decided, and what a machine waits for (§6.1)", () => {
  it("lists a project with values that no yes covers by its place and numbers alone", async () => {
    const [m, other, mute] = [await machine(), await machine(), await machine({})];
    const f = place("asked");
    await say(f, ["STRIPE_KEY", "DB_URL"]);
    await say(place("asked", "api/.env"), ["DB_URL"]);
    await say(place("asked", "web/.env"), []);
    await say(place("asked-empty"), []);
    const project = { spaceId, root: "asked", files: 2, names: 3 };
    expect([await asksFor(m, f), await asksFor(other, f)]).toEqual([[project], [project]]);
    expect(await asksFor(m, place("asked-empty")), "nothing to hand over").toEqual([]);
    expect(JSON.stringify(await allOfMine(m))).not.toMatch(/STRIPE_KEY|DB_URL/);
    expect(await allOfMine(mute), "nobody could seal for it").toEqual({ ...NOTHING, asks: [], waiting: [] });

    const yes = await giveYes(projectOf(f), m.id);
    expect([await asksFor(m, f), await asksFor(other, f)], "decided for that machine alone").toEqual([[], [project]]);
    await ok(takeBack(yes), 204);
    expect(await asksFor(m, f)).toEqual([project]);
  });

  it("lists one with a yes for every machine only where that names another key and no copy is there", async () => {
    const m = await machine();
    const f = place("asked-later");
    await say(f, ["A"]);
    const yes = await giveYes(projectOf(f), null);
    const later = await machine();
    expect([await asksFor(m, f), await asksFor(later, f)]).toEqual([[], [{ spaceId, root: "asked-later", files: 1, names: 1 }]]);
    await store(f, later); // a computer that read the key over SSH
    expect(await asksFor(later, f)).toEqual([]);
    await again(later, { sealKey: newKey() });
    expect(await asksFor(later, f), "a new disk").toHaveLength(1);
    await ok(takeBack(yes), 204);
  });

  it("says for each project how many files that a yes covers have no copy yet, and whether their computer can seal now", async () => {
    const m = await machine();
    const second = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Second" }), 201);
    const id = second.device.deviceId;
    const connect = async (): Promise<Peer> => (await device(second.token, "laptop")).peer;
    const f = place("waited");
    const waits = async () => (await allOfMine(m)).waiting.filter((w: Json) => w.root === f.root).map((w: Json) => [w.spaceId === spaceId, w.files, w.soon]);
    await say(f, ["A"]);
    await ok(put(place("waited", "api/.env"), ["B"], [], second.token));
    await ok(put(place("waited", "old/.env"), [], [], second.token)); // gone from the computer
    expect(await waits(), "nobody allowed it: a question, no wait").toEqual([]);
    const yes = await giveYes(projectOf(f), m.id);
    await told(laptop);
    expect(await waits(), "this computer is connected").toEqual([[true, 2, true]]);
    await store(f, m);
    expect(await waits(), "the other one never was").toEqual([[true, 1, false]]);

    let peer = await connect();
    expect(await waits()).toEqual([[true, 1, true]]);
    await peer.request({ type: "presence.sleeping", reason: "system_sleep" });
    expect(await waits(), "it sleeps, with a socket that is still open").toEqual([[true, 1, false]]);
    await peer.request({ type: "presence.awake" });
    expect(await waits()).toEqual([[true, 1, true]]);
    clock.t += DEFAULTS.offlineAfterMs + 1;
    expect(await waits(), "it went without a word").toEqual([[true, 1, false]]);

    peer = await connect();
    const closedAt = (at?: number | null) =>
      withApp((app) => {
        const d = app.devices.get(id)!;
        if (at !== undefined) app.devices.save(Object.assign(d, { closedAt: at }));
        return d.closedAt;
      });
    peer.close();
    await vi.waitFor(async () => expect(await closedAt()).toBe(clock.t));
    expect(await waits(), "its line was cut a moment ago").toEqual([[true, 1, true]]);
    clock.t += DEFAULTS.wsCloseGraceMs;
    expect(await waits()).toEqual([[true, 1, false]]);
    await closedAt(null); // the hub itself went away, and heard of no close
    expect(await waits(), "it comes back by itself").toEqual([[true, 1, true]]);
    await ok(call("DELETE", `/v1/devices/${id}`, { token: dep.admin.token }), 204);
    expect(await waits(), "a removed one never comes").toEqual([[true, 1, false]]);
    await ok(takeBack(yes), 204);
    expect(await waits()).toEqual([]);
  });

  it("asks about a project that only a yes for every project covers, until a copy is there: no computer seals on that word", async () => {
    const m = await machine();
    const f = place("asked-everything");
    await say(f, ["A"]);
    const yes = await giveYes(null, m.id);
    const waits = async () => (await allOfMine(m)).waiting.filter((w: Json) => w.root === f.root);
    expect([await asksFor(m, f), await waits()]).toEqual([[{ ...projectOf(f), files: 1, names: 1 }], []]);
    await store(f, m); // a computer that read the key over SSH
    await say(place("asked-everything", "api/.env"), ["B"]);
    await told(laptop);
    expect([await asksFor(m, f), await waits()]).toEqual([[], [{ ...projectOf(f), files: 1, soon: true }]]);
    await ok(takeBack(yes), 204);
  });

  it("names to a machine with lists of projects only what it has, by each folder's own rule for names, and hides nothing that a yes covers", async () => {
    const m = await machine();
    const mac = await linked("work");
    const linux = (await ok(call("POST", "/v1/spaces", { token: dep.admin.token }, { name: `Folder ${++count}`, caseInsensitive: false }), 201)).spaceId as string;
    for (const root of ["", "orchid", "work/shop", "work/shop/api", "work/shop2", "Tools/Cli"]) await say(place(root, ".env", mac), ["A"]);
    for (const root of ["orchid", "Shop"]) await say(place(root, ".env", linux), ["A"]);
    const yeses: Json[] = [];
    for (const root of ["orchid-allowed", "work/allowed"]) {
      await say(place(root, ".env", mac), ["A"]);
      yeses.push(await giveYes({ spaceId: mac, root }, m.id));
    }
    const given = place("orchid-given", ".env", mac);
    await store(given, m);
    yeses.push(await giveYes(projectOf(given), m.id));

    const answer = (within: string, who: Json = { token: m.token }): Promise<Response> => call("GET", `/v1/values/mine?within=${encodeURIComponent(within)}`, who);
    /** The projects that the answer names, as `space root`, and that it names each only where it should. */
    const named = async (lists: Json): Promise<{ asks: string[]; waiting: string[] }> => {
      const said = await ok(answer(JSON.stringify(lists)));
      expect(said.files, "what the owner allowed comes with every list").toEqual([{ ...given, version: 1 }]);
      expect(said.yeses.map((y: Json) => y.yesId)).toEqual([yeses[2]!.yesId]);
      const of = (all: Json[]): string[] => all.map((a) => `${a.spaceId === mac ? "mac" : a.spaceId === linux ? "linux" : a.spaceId} ${a.root}`).sort();
      return { asks: of(said.asks), waiting: of(said.waiting) };
    };
    expect(await named({ [mac]: ["work/shop"] })).toEqual({ asks: ["mac work/shop", "mac work/shop/api"], waiting: [] });
    expect(await named({ [mac]: ["WORK/shop/API/src", "tools"] }), "a part of a project, and a folder around one").toEqual({ asks: ["mac Tools/Cli", "mac work/shop", "mac work/shop/api"], waiting: [] });
    expect(await named({ [mac]: ["work"], [linux]: ["shop"] }), "another case is another name there").toEqual({ asks: ["mac work/shop", "mac work/shop/api", "mac work/shop2"], waiting: ["mac work/allowed"] });
    expect(await named({ [linux]: ["Shop"], spc_gone: ["orchid"] })).toEqual({ asks: ["linux Shop"], waiting: [] });
    expect(await named({ [linux]: [""] })).toEqual({ asks: ["linux Shop", "linux orchid"], waiting: [] });
    expect(await named({ [mac]: [] })).toEqual({ asks: [], waiting: [] });
    expect(await named({})).toEqual({ asks: [], waiting: [] });

    // Two lists that fill the address: they come through the Worker.
    const long = (n: number): string[] => Array.from({ length: n }, (_, i) => `${i}`.padEnd(190, "x"));
    expect(await named({ [mac]: ["work/shop", ...long(39)], [linux]: ["Shop", ...long(39)] })).toEqual({ asks: ["linux Shop", "mac work/shop", "mac work/shop/api"], waiting: [] });
    const wrong = ["", "[]", '["orchid"]', "null", '"a"', '{"a"', '{"a": "b"}', '{"a": null}', '{"a": [1]}', '{"a": ["/b"]}', '{"a": ["../b"]}', '{"a": [], "b": ["c/"]}', JSON.stringify({ a: long(81) })];
    for (const text of wrong) expect((await fails(answer(text), 422, "invalid_request")).details.field, text.slice(0, 40)).toBe("within");
    // A computer has everything, and nobody reads it from one.
    await ok(answer("no list", { token: dep.laptop.token }));
    // Without it nothing changes.
    expect((await allOfMine(m)).asks.filter((a: Json) => a.spaceId === mac || a.spaceId === linux)).toHaveLength(8);
    for (const yes of yeses) await ok(takeBack(yes), 204);
  });

  it("tells the computers of a new project, since they look only at projects", async () => {
    const space = await linked("plain", "plain/sub");
    const start = async (cwd: string) => {
      clock.t += 1000;
      const session = { sessionId: `session-${++count}`, agent: "claude", spaceId: space, cwd, title: null, kind: "tui", stateSync: "metadata", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null };
      expect((await laptop.request({ type: "session.register", session })).type).toBe("ack");
    };
    await told(laptop);
    await start("plain");
    expect(await told(laptop), "a folder where a session started").toBe(1);
    await start("plain/sub");
    expect(await told(laptop), "the same project").toBe(0);
    await commit(space, [folder("shop/.git/objects")]);
    expect(await told(laptop), "a repository").toBe(1);
    await commit(space, [folder("shop/src")]);
    expect(await told(laptop)).toBe(0);
  });
});

describe("the way back (§4.6, §6.6)", () => {
  const forget = (query: Json, who: Json = { token: dep.laptop.token }) => call("DELETE", `/v1/values/files?${new URLSearchParams(query)}`, who);

  it("forgets the files of exactly one place, or one of them: a given one ends until a new copy, and its version goes on", async () => {
    const [m, never] = [await machine(), await machine()];
    const [f, second, inner] = [place("forgotten"), place("forgotten", "api/.env"), place("forgotten/inner")];
    const yes = await giveYes(projectOf(f), null);
    const inside = await giveYes(projectOf(inner), m.id);
    for (const file of [f, second, inner]) {
      for (const version of [1, 2]) await store(file, m, version);
      await ok(fetchCopy(m, file));
    }
    await store(f, never);
    for (const peer of [m.peer, never.peer]) await told(peer);

    await ok(forget(second), 204);
    expect(await mine(m)).toMatchObject({ files: [{ ...f, version: 2 }, { ...inner, version: 2 }], ended: [second] });
    expect([await told(m.peer), await told(never.peer)], "only a machine that was given it").toEqual([1, 0]);

    await ok(forget(projectOf(f), { cookie: web.cookie }), 204);
    expect([await fileOf(f), await fileOf(second)]).toEqual([undefined, undefined]);
    expect(await mine(m), "the one inside is another project").toMatchObject({ files: [{ ...inner, version: 2 }], ended: [f, second] });
    expect(await mine(never)).toEqual(NOTHING);
    expect(await yesIds(), "the yeses stay").toEqual(expect.arrayContaining([yes.yesId, inside.yesId]));
    expect(await asksFor(m, f)).toEqual([]);

    expect(await say(f, ["A"], copy(m, 1)), "an old version never comes again").toEqual([{ to: m.id, status: "stale", version: 2 }]);
    await store(f, m, 3);
    expect(await mine(m)).toMatchObject({ files: [{ ...f, version: 3 }, { ...inner, version: 2 }], ended: [second] });
    await store(f, never, 1);

    await ok(forget(place("nothing-here")), 204);
    await ok(forget({ spaceId: "spc_01m4ct3ve8hmpcbsmmqz5y9jyz", root: "" }), 204);
    const before = await view();
    for (const wrong of [{ spaceId }, { root: "" }, { spaceId, root: "forgotten", name: "" }]) await fails(forget(wrong), 422, "invalid_request");
    expect(await view(), "a missing field never means everything").toEqual(before);
    for (const y of [yes, inside]) await ok(takeBack(y), 204);
  });

  it("asks a machine once more for the computer's values, with a new time for each ask", async () => {
    const [m, other] = [await machine(), await machine()];
    const f = place("again");
    const ask = (body: Json) => call("POST", "/v1/values/again", { cookie: web.cookie }, body);
    const body = { deviceId: m.id, ...projectOf(f) };
    await say(f, ["A"]);
    await fails(ask(body), 404, "not_found"); // it has nothing of it
    for (const to of [m, other]) await store(f, to);
    const yes = await giveYes(projectOf(f), null);
    for (const peer of [m.peer, other.peer]) await told(peer);

    const times: number[] = [];
    for (let i = 0; i < 2; i++) {
      await ok(ask(body), 204);
      times.push((await mine(m)).files[0].again);
    }
    expect(times[0]).toBe(clock.t);
    expect(times[1], "in the same millisecond too").toBeGreaterThan(times[0]!);
    expect([await told(m.peer), await told(other.peer)]).toEqual([2, 0]);
    expect((await mine(other)).files).toEqual([{ ...f, version: 1 }]);
    for (const wrong of [{ ...body, deviceId: NOBODY }, { ...body, root: "nothing-here" }]) await fails(ask(wrong), 404, "not_found");

    await again(m, { sealKey: newKey() });
    await store(f, m, 2);
    const fresh = await giveYes(projectOf(f), m.id);
    expect((await mine(m)).files, "a new disk has no values of its own from before").toEqual([{ ...f, version: 2 }]);
    for (const y of [yes, fresh]) await ok(takeBack(y), 204);
  });
});

describe("what a day costs (D-785)", () => {
  it("writes two rows for a changed file and its copy, and none for asking", async () => {
    const m = await machine();
    const files = Array.from({ length: 10 }, (_, i) => place(`day/${i}`));
    let written = 0;
    await withApp((app) => {
      const take = app.db.takeRowsWritten.bind(app.db);
      app.db.takeRowsWritten = () => {
        const n = take();
        written += n;
        return n;
      };
    });
    const rows = async (fn: () => Promise<unknown>): Promise<number> => {
      const before = written;
      await fn();
      return written - before;
    };
    const yes = await giveYes(null, m.id);
    const first = await rows(async () => { for (const f of files) await store(f, m); });
    const fetched = await rows(async () => { for (const f of files) await ok(fetchCopy(m, f)); });
    const asked = await rows(async () => { for (let i = 0; i < 20; i++) { await allOfMine(m); await view(); for (const f of files) await ok(fetchCopy(m, f)); } });
    const changed = await rows(async () => { for (const f of files) await store(f, m, 2); });
    expect({ first, fetched, asked, changed }).toEqual({ first: 20, fetched: 10, asked: 0, changed: 20 });
    await ok(takeBack(yes), 204);
  });
});

describe("a project that moves (§5.4, state.md §17.2)", () => {
  it("ends at its old place, whatever yes covers that: with one inside it, not with one whose name only starts the same", async () => {
    const space = await linked("shop/.git", "shop/api/.git", "shopping/.git");
    const [m, other] = [await machine(), await machine()];
    const files = [place("shop", ".env", space), place("shop/api", ".env", space), place("shopping", ".env", space)];
    const [shop, api, shopping] = files as [Json, Json, Json];
    for (const f of files) for (const to of [m, other]) await store(f, to);
    const [, , stays, every] = [await giveYes(projectOf(shop), m.id), await giveYes(projectOf(api), m.id), await giveYes(projectOf(shopping), m.id), await giveYes(null, other.id)];
    for (const f of files) for (const to of [m, other]) await ok(fetchCopy(to, f));
    const never = await machine();
    await store(shop, never);
    const asked = await ok(ask(projectOf(shop), m.id));
    for (const { peer } of [m, other, never]) await told(peer);

    await commit(space, [await renamed(space, "shop", "store"), gone("shop")]);
    expect([await told(m.peer), await told(other.peer), await told(never.peer)]).toEqual([1, 1, 0]);
    for (let i = 0; i < 2; i++) expect(await mine(m)).toEqual({ files: [{ ...shopping, version: 1 }], ended: [shop, api], yeses: [stays] });
    expect(await mine(other), "a yes for every project goes on, elsewhere").toEqual({ files: [{ ...shopping, version: 1 }], ended: [shop, api], yeses: [every] });
    expect(await mine(never)).toEqual(NOTHING);
    await fails(fetchCopy(other, shop), 404, "not_found");
    const ended = await fileOf(shop);
    expect([ended.names, ended.copies.map((c: Json) => [c.version, c.sealKey])], "the versions go on").toEqual([[], [[1, null], [1, null], [1, null]]]);
    await fails(answer(asked.ceremonyId, await web.auth.assert(asked.optionsJSON)), 401, "unauthorized");

    // Another project comes to the old place: what it gets is its own.
    await commit(space, [folder("shop/.git")]);
    const own = await giveYes(projectOf(shop), m.id);
    expect((await mine(m)).ended, "a yes brings nothing back").toEqual([shop, api]);
    for (const to of [m, other]) await store(shop, to, 2);
    expect(await mine(m)).toEqual({ files: [{ ...shop, version: 2 }, { ...shopping, version: 1 }], ended: [api], yeses: listedYeses([stays, own]) });
    expect(await mine(other)).toEqual({ files: [{ ...shop, version: 2 }, { ...shopping, version: 1 }], ended: [api], yeses: [every] });
    for (const yes of [stays, own, every]) await ok(takeBack(yes), 204);
  });

  it("keeps what was sent and allowed for its new place before the file sync told of the move", async () => {
    const space = await linked("shop/.git");
    const m = await machine();
    let old = place("shop", ".env", space);
    await store(old, m);
    let yes = await giveYes(projectOf(old), m.id);
    const ended: Json[] = [];
    const ways: [string, () => Promise<Json[]>][] = [
      ["store", async () => [await renamed(space, "shop", "store"), gone("shop")]],
      ["Store", async () => [{ op: "move", from: "store", to: "Store" }]],
      ["Store/api", async () => [await renamed(space, "Store", "Store/api")]],
    ];
    for (const [root, move] of ways) {
      await ok(fetchCopy(m, old));
      const now = place(root, ".env", space);
      clock.t += 1;
      await store(now, m);
      yes = await giveYes(projectOf(now), m.id);
      await commit(space, await move());
      ended.push(old);
      expect(await mine(m)).toEqual({ files: [{ ...now, version: 1 }], ended: ended.sort((a, b) => (a.root < b.root ? -1 : 1)), yeses: [yes] });
      old = now;
    }
    await ok(takeBack(yes), 204);
  });

  it("takes the place of one that was there; a folder that is deleted and made again there is still that one", async () => {
    const space = await linked("shop/.git", "store/.git", "third/.git");
    const m = await machine();
    const f = place("store", ".env", space);
    await store(f, m);
    const yes = await giveYes(projectOf(f), m.id);
    await ok(fetchCopy(m, f));
    await commit(space, [gone("store")]);
    await commit(space, [folder("store/.git")]);
    await commit(space, [gone("store")]);
    expect(await mine(m)).toEqual({ files: [{ ...f, version: 1 }], ended: [], yeses: [yes] });

    clock.t += 1;
    await store(f, m, 2); // on the computer the other folder is there already
    await commit(space, [await renamed(space, "shop", "store"), gone("shop")]);
    expect(await mine(m), "the yes was for the one before, whose text the machine still has").toEqual({ files: [], ended: [f], yeses: [] });
    const own = await giveYes(projectOf(f), m.id);
    expect(await mine(m)).toEqual({ files: [{ ...f, version: 2 }], ended: [], yeses: [own] });
    await ok(fetchCopy(m, f));

    await commit(space, [await renamed(space, "third", "store"), gone("third")]);
    expect(await mine(m), "one that goes now").toEqual({ files: [], ended: [f], yeses: [] });
    expect((await fileOf(f)).copies).toMatchObject([{ version: 2, sealKey: null }]);
  });

  it("counts a move as the projects do: one on the web too, in any case, and not for what another computer put there meanwhile", async () => {
    const space = await linked("Work/shop/.git", "home");
    const m = await machine();
    const [shop, theirs, there] = [place("work/shop", ".env", space), place("Work/theirs", ".env", space), place("old/theirs", ".env", space)];
    const yeses: Json[] = [];
    for (const f of [shop, theirs, there]) {
      await store(f, m);
      yeses.push(await giveYes(projectOf(f), m.id));
      await ok(fetchCopy(m, f));
    }
    const move = await renamed(space, "Work", "old");
    await commit(space, [folder("Work/theirs"), folder("old/theirs")], { cookie: web.cookie });
    await commit(space, [move, gone("Work/shop")]);
    expect(await mine(m)).toEqual({ files: [theirs, there].map((f) => ({ ...f, version: 1 })), ended: [shop], yeses: listedYeses(yeses.slice(1)) });
    await commit(space, [{ op: "move", from: "Work", to: "home/Work" }], { cookie: web.cookie });
    expect(await mine(m)).toEqual({ files: [{ ...there, version: 1 }], ended: [theirs, shop], yeses: yeses.slice(2) });
    await ok(takeBack(yeses[2]!), 204);
  });
});

describe("a machine that goes, or comes again (§3.4, §6.4)", () => {
  it("removed: each of its tokens says `revoked` for good, and its copies and own yeses are gone", async () => {
    const [m, other] = [await machine(), await machine()];
    const f = place("removed");
    for (const to of [m, other]) await store(f, to);
    await giveYes(projectOf(f), m.id);
    const every = await giveYes(projectOf(f), null);
    const open = await ok(ask(null, m.id));
    const { token: next } = await ok(call("POST", `/v1/devices/${m.id}/rotate-token`, { token: dep.admin.token }, {}));
    await remove(m);

    await fails(answer(open.ceremonyId, await web.auth.assert(open.optionsJSON)), 404, "not_found");
    await fails(ask(projectOf(f), m.id), 404, "not_found");
    const { files, yeses } = await view();
    expect(files.find(same(f)).copies.map((c: Json) => c.to)).toEqual([other.id]);
    expect(yeses).toEqual([every]);
    expect(await say(f, ["A"], copy(m, 1))).toEqual([{ to: m.id, status: "no_key", version: 0 }]);
    expect(await listed(other)).toEqual(["removed/.env@1"]);

    const { t } = clock;
    clock.t += DEFAULTS.tokenRotationOverlapMs + 1;
    for (const token of [m.token, next, m.token]) expect((await fails(call("GET", "/v1/values/mine", { token }), 401, "unauthorized")).details).toEqual({ reason: "revoked" });
    clock.t = t;
    await ok(takeBack(every), 204);
  });

  it("the names of a removed computer stay until another one sends its own, whatever edit that is, and the others are told", async () => {
    const m = await machine();
    const old = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Air" }), 201);
    const f = place("of-the-air");
    await ok(put({ ...f, edited: clock.t }, ["A", "B"], [], old.token));
    await say({ ...f, edited: 0 }, ["A"]);
    expect(await fileOf(f), "an older edit wins nothing").toMatchObject({ names: ["A", "B"], by: old.device.deviceId });
    await told(laptop);
    await ok(call("DELETE", `/v1/devices/${old.device.deviceId}`, { token: dep.admin.token }), 204);
    expect(await told(laptop)).toBe(1);
    expect(await asksFor(m, f), "no agent starts without them in silence").toEqual([{ ...projectOf(f), files: 1, names: 2 }]);
    await say({ ...f, edited: 0 }, ["A"]);
    expect(await fileOf(f)).toMatchObject({ names: ["A"], by: dep.laptop.device.deviceId });
  });

  it("a computer is told so too, and the admin tokens it got end with it", async () => {
    const old = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Old Mac" }), 201);
    const r = await ok(call("POST", "/v1/admin-token-requests", { token: old.token }, { purpose: "cli" }), 201);
    await stepUp(web);
    await ok(call("POST", `/v1/admin-token-requests/${r.requestId}/approve`, { cookie: web.cookie }, { userCode: r.userCode }));
    const { token: issued } = await ok(call("GET", `/v1/admin-token-requests/${r.requestId}`, { token: old.token }));
    await view({ token: issued });
    await ok(call("DELETE", `/v1/devices/${old.device.deviceId}`, { token: dep.admin.token }), 204);
    expect((await fails(call("GET", "/v1/values", { token: old.token }), 401, "unauthorized")).details).toEqual({ reason: "revoked" });
    await fails(call("GET", "/v1/values", { token: issued }), 401, "unauthorized");
  });

  it("enrolled again: it lives on with its copies and yeses, and its old token is only a wrong one", async () => {
    const { devices } = await ok(call("GET", "/v1/devices", { token: dep.admin.token }));
    const m = machines.get(devices.find((d: Json) => d.kind === "machine" && d.revokedAt === null).deviceId)!;
    const f = place("enrolled");
    await store(f, m);
    const yes = await giveYes(projectOf(f), m.id);
    const { code } = await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "box" }), 201);
    const enrolled = await ok(call("POST", "/v1/enroll", {}, { code, appVersion: "0.1.0", os: "linux", arch: "amd64" }), 201);
    expect(enrolled.device.deviceId).toBe(m.id);
    expect((await fails(call("GET", "/v1/values/mine", { token: m.token }), 401, "unauthorized")).details, "`revoked` would empty its files").toBeUndefined();
    m.token = enrolled.token;
    expect(await listed(m)).toEqual(["enrolled/.env@1"]);
    await ok(takeBack(yes), 204);
  });
});

describe("who may ask (auth.md §12)", () => {
  it("lets each credential reach its own routes only", async () => {
    const m = await machine();
    const { password } = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
    const who = { laptop: { token: dep.laptop.token }, machine: { token: m.token }, web: { cookie: web.cookie }, admin: { token: dep.admin.token }, app: { basic: `finder:${password}` }, nobody: {} };
    const rows: [string, string, string[]][] = [
      ["GET", "/v1/values", ["laptop", "web", "admin"]],
      ["PUT", "/v1/values/files", ["laptop"]],
      ["DELETE", "/v1/values/files", ["laptop", "web", "admin"]],
      ["POST", "/v1/values/again", ["web", "admin"]],
      ["GET", "/v1/values/mine", ["laptop", "machine"]],
      ["GET", "/v1/values/mine/copy", ["laptop", "machine"]],
      ["POST", "/v1/values/yes/options", ["web"]],
      ["POST", "/v1/values/yes", ["web"]],
      ["DELETE", "/v1/values/yes/yes_x", ["web", "admin"]],
    ];
    for (const [method, path, allowed] of rows) {
      const passed: string[] = [];
      for (const [name, credential] of Object.entries(who)) {
        const res = await call(method, path, credential, method === "GET" ? undefined : {});
        await res.text();
        if (res.status !== 401 && res.status !== 403) passed.push(name);
      }
      expect(passed, `${method} ${path}`).toEqual(allowed);
    }
  });
});

describe("limits (§4.1, §4.2)", () => {
  const names = (n: number, chars = 1) => Array.from({ length: n }, (_, i) => `N${i}`.padEnd(chars, "x"));
  /** What a computer really sends for a file of this size (values.md §2.1, §2.3). */
  const ofSize = (bytes: number) => base64url(new Uint8Array(65 + (Math.floor(bytes / DEFAULTS.sealPadBytes) + 1) * DEFAULTS.sealPadBytes + 16).fill(4, 0, 1));

  it("answers each with an error that repeats nothing, and stores nothing", async () => {
    const m = await machine();
    const f = place("limits");
    const c = copy(m, 1);
    const before = await view();
    const cases: [string, Json, Json, Json, number, string][] = [
      ["one name too many", f, names(DEFAULTS.valueNamesMax + 1), [c], 422, "invalid_request"],
      ["a name that is too long", f, ["N".repeat(DEFAULTS.valueNameMaxChars + 1)], [c], 422, "invalid_request"],
      ["a line that is no name", f, ["A", "URL=postgres://secret"], [c], 422, "invalid_request"],
      ["a name that is no text", f, [7], [c], 422, "invalid_request"],
      ["no names", f, undefined, [c], 422, "invalid_request"],
      ["no copies", f, [], undefined, 422, "invalid_request"],
      ["one copy too many", f, [], names(DEFAULTS.valueCopiesPerRequestMax + 1).map((to) => ({ ...c, to })), 422, "invalid_request"],
      ["a copy that is none", f, [], ["secret"], 422, "invalid_request"],
      ["one machine twice", f, [], [c, copy(m, 2)], 422, "invalid_request"],
      ...[0, 1.5, "1", undefined].map((v): [string, Json, Json, Json, number, string] => [`version ${v}`, f, [], [{ ...c, version: v }], 422, "invalid_request"]),
      ...[-1, 0.5, "0", undefined].map((v): [string, Json, Json, Json, number, string] => [`replaces ${v}`, f, [], [{ ...c, replaces: v }], 422, "invalid_request"]),
      ...[-1, 0.5, "1", null].map((v): [string, Json, Json, Json, number, string] => [`edited ${v}`, { ...f, edited: v }, ["A"], [c], 422, "invalid_request"]),
      ["a file that is too large", f, [], [{ ...c, sealed: ofSize(DEFAULTS.valueFileMaxBytes + 1 + DEFAULTS.sealPadBytes) }], 422, "invalid_request"],
      ["one character too few", f, [], [{ ...c, sealed: ofSize(0).slice(0, -1) }], 422, "invalid_request"],
      ["an open value", f, [], [{ ...c, sealed: btoa("URL=postgres://secret") }], 422, "invalid_request"],
      ["a long open value", f, [], [{ ...c, sealed: "secret".repeat(100) }], 422, "invalid_request"],
      ["another alphabet", f, [], [{ ...c, sealed: `${ofSize(0)}+/=` }], 422, "invalid_request"],
      ["a file that syncs", place("limits", ".env.example"), [], [c], 422, "invalid_request"],
      ["a file of another kind", place("limits", "config/app.json"), [], [c], 422, "invalid_request"],
      ["a file outside the project", place("limits", "../.env"), [], [c], 400, "invalid_path"],
      ["a project outside the space", place("../limits"), [], [c], 400, "invalid_path"],
      ["no such space", place("limits", ".env", "spc_01m4ct3ve8hmpcbsmmqz5y9jyz"), [], [c], 404, "not_found"],
      ["the agent's own files", place("limits", ".env", "agt_claude"), [], [c], 404, "not_found"],
    ];
    for (const [what, file, n, copies, status, code] of cases) {
      const res = await put(file, n, copies);
      const text = await res.text();
      expect([res.status, JSON.parse(text).error?.code], what).toEqual([status, code]);
      expect(text, what).not.toMatch(/secret|c2VjcmV0/);
    }
    expect(await view()).toEqual(before);
  });

  it("takes the largest request that a computer can make", async () => {
    const to: Machine[] = [];
    while (to.length < DEFAULTS.valueCopiesPerRequestMax) to.push(await machine());
    const largest = ofSize(DEFAULTS.valueFileMaxBytes);
    const res = await say(place("largest"), names(DEFAULTS.valueNamesMax, DEFAULTS.valueNameMaxChars), ...to.map((m) => ({ ...copy(m, 1), sealed: largest })));
    expect(res.map((c) => c.status)).toEqual(to.map(() => "stored"));
    const yes = await giveYes(null, to[0]!.id);
    expect((await ok(fetchCopy(to[0]!, place("largest")))).sealed).toBe(largest);
    await ok(takeBack(yes), 204);
  });

  it("takes no new file past `valueFilesMax`, and still a new version of one it has", async () => {
    const m = await machine();
    const f = place("full");
    await store(f, m);
    const { files } = await view();
    await withApp((app) =>
      app.db.run(
        "WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?) INSERT INTO value_file (space, root, name, names, writer, at) SELECT ?, 'many/' || i, '.env', '[]', 'dev_x', 0 FROM n",
        DEFAULTS.valueFilesMax - files.length,
        spaceId,
      ),
    );
    const before = await view();
    expect(before.files.length).toBe(DEFAULTS.valueFilesMax);
    expect((await fails(put(place("one-more"), ["A"], [copy(m, 1)]), 413, "too_large")).details).toEqual({ limitName: "valueFilesMax", limit: DEFAULTS.valueFilesMax });
    await fails(put(place("one-more"), ["A"], []), 413, "too_large");
    expect(await view()).toEqual(before);
    await store(f, m, 2);
    await withApp((app) => app.db.run("DELETE FROM value_file WHERE root LIKE 'many/%'"));
  });
});

// Last: it ends every credential.
describe("a recovery (auth.md §6)", () => {
  const roots = ["kept", "twice", "taken", "back-again"];
  let m: Machine;
  let admin: { token: string };

  it("deletes every yes and takes nothing from a machine; a removed one is still told", async () => {
    m = await machine();
    const gone = await machine();
    for (const root of roots) await store(place(root), m);
    const yes = new Map<string, Json>();
    for (const root of roots) {
      yes.set(root, await giveYes({ spaceId, root }, m.id));
      await ok(fetchCopy(m, place(root)));
    }
    await giveYes({ spaceId, root: "twice" }, null);
    for (const root of ["twice", "taken", "back-again"]) await ok(takeBack(yes.get(root)), 204);
    await giveYes({ spaceId, root: "back-again" }, m.id);
    await remove(gone);
    const open = await ok(ask(null, null));

    const token = "lfb_" + "values-recovery-".padEnd(43, "0");
    const hash = await sha256Hex(token);
    await withApp((app) => void ((app as unknown as { env: Env }).env = { ...app.env, LUNAFOLD_BOOTSTRAP_SHA256: hash } as Env));
    const rec = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: { name: "Recovered", appVersion: "0.1.0", os: "darwin", arch: "arm64" } }), 201);
    admin = { token: rec.admin.token };
    dep.laptop.token = rec.laptop.token;

    const { yeses, files } = await view(admin);
    expect(yeses).toEqual([]);
    expect(files.find(same(place("kept"))).copies).toMatchObject([{ to: m.id, version: 1, sealKey: m.key }]);
    expect((await fails(call("GET", "/v1/values/mine", { token: m.token }), 401, "unauthorized")).details).toBeUndefined();
    m.token = (await ok(call("POST", `/v1/devices/${m.id}/rotate-token`, admin, {}))).token;
    expect(await mine(m), "only what the owner took back himself").toEqual({ files: [], ended: [place("taken")], yeses: [] });
    expect((await fails(call("GET", "/v1/values/mine", { token: gone.token }), 401, "unauthorized")).details).toEqual({ reason: "revoked" });
    const back = await signIn(web.auth);
    await fails(answer(open.ceremonyId, await web.auth.assert(open.optionsJSON), { cookie: back.cookie }), 401, "unauthorized");
  });

  it("deletes a stranger's yeses with his passkey; one that the owner deletes himself takes its own along too, and ends no file", async () => {
    await giveYes(null, null, await signIn(web.auth));
    expect((await mine(m)).files).toHaveLength(roots.length);
    for (const { passkeyId } of (await ok(call("GET", "/v1/passkeys", admin))).passkeys) await ok(call("DELETE", `/v1/passkeys/${passkeyId}?force=1`, admin), 204);
    expect(await yesIds()).toEqual([]);
    const { files, ended } = await mine(m);
    expect([files, ended.filter(same(place("kept")))], "no server is emptied by it").toEqual([[], []]);

    const owner = await webLogin(admin.token);
    const yes = await giveYes({ spaceId, root: "kept" }, m.id, owner);
    const { passkeyId } = await addPasskey(owner);
    await ok(call("DELETE", `/v1/passkeys/${passkeyId}`, admin), 204);
    const phone = await addPasskey(owner);
    await stepUp(phone);
    await ok(call("DELETE", `/v1/passkeys/${await passkeyOf(owner)}`, { cookie: phone.cookie }), 204);
    expect(await yesIds(), "no device could check it any more").toEqual([]);
    expect(await mine(m), "he took nothing back").toEqual({ files: [], ended: ended.filter((f: Json) => f.root !== "kept"), yeses: [] });
    expect(await asksFor(m, place("kept")), "the owner is asked again").toEqual([{ spaceId, root: "kept", files: 1, names: 1 }]);
    await fails(takeBack(yes, { cookie: phone.cookie }), 404, "not_found");
    const next = await giveYes({ spaceId, root: "kept" }, m.id, phone);
    expect(await listed(m), "the version that the machine has already").toEqual(["kept/.env@1"]);
    await ok(takeBack(next, { cookie: phone.cookie }), 204);
    expect((await mine(m)).ended, "so this ends it, although it was not fetched again").toContainEqual(place("kept"));
  });
});
