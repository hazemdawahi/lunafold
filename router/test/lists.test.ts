// The lists of machines at the real hub (trust.md §3, §10.2, §11.1): which one it takes, what it makes of it, and who
// gets a token. Everything that is refused here would let a machine in, or end the tokens of all.
import { evictDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS, type MachineList, type Signed } from "../../contracts/ts/src/index.ts";
import { LIST_ANEW } from "../src/control/lists.ts";
import { removeDevice } from "../src/control/routes-misc.ts";
import { bootstrap, BOOTSTRAP_TOKEN, call, cookieOf, device, fails, ok, ORIGIN, received, viewer, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";
import { Chain, Ed, LocalPasskey, newCode, newId, newMachine, sealKey, type M } from "./helpers/lists.ts";
import { inApp } from "./helpers/push.ts";
import { expectFits } from "./helpers/schema.ts";

const HOST = new URL(ORIGIN).host;
let dep: Deployment;
let web: Web;
let chain: Chain;
let mac: M;
let air: M;
let gpu: M;
let who: Who;
const token: Record<string, string> = {};
let at = Date.now();

const put = (s: Json, n: number = s.list, w: Who = who) => call("PUT", `/v1/trust/${n}`, w, s);
const lists = async (after = 0, w: Who = who): Promise<Json> => ok(call("GET", `/v1/trust?after=${after}`, w));
const devices = async (): Promise<Json[]> => (await ok(call("GET", "/v1/devices", { token: dep.admin.token }))).devices.filter((d: Json) => d.revokedAt == null);
const line = (l: MachineList, m: M) => l.machines.find((x) => x.id === m.id)!;

/** The list goes to the hub and is the newest from now on. */
async function take(s: Signed): Promise<void> {
  await ok(put(s), 204);
  chain.lists.push(s);
}
/** Refused, and the newest list is the one of before. */
async function refused(s: Json, status: number, code: string, details: Json = {}): Promise<void> {
  const e = await fails(put(s), status, code);
  expect(e.details ?? {}).toMatchObject(details);
  const after = await lists();
  expect(after.lists.at(-1) ?? null).toEqual(chain.lists.at(-1) ?? null);
}
/** Asks for a token as the program does; every one is later than the last. */
async function ask(m: M, more: { host?: string; at?: number; key?: Ed; list?: number; purpose?: "token" | "start"; by?: string } = {}, ip = "192.0.2.77"): Promise<Response> {
  const text = JSON.stringify({ host: more.host ?? HOST, at: more.at ?? (at = Math.max(at + 1, Date.now())), nonce: "AAAAAAAAAAAAAAAAAAAAAA" });
  const as = { ...m, id: more.by ?? m.id, day: more.key ?? m.day };
  return call("POST", "/v1/trust/token", { ip }, await chain.sign("token", more.list ?? chain.last.list, text, as));
}

beforeAll(async () => {
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  who = { token: dep.laptop.token };
  chain = new Chain(dep.deploymentId, [{ id: dep.space.spaceId, name: "Files" }], await newCode());
  mac = await newMachine("computer", "MacBook Air", dep.laptop.device.deviceId);
  air = await newMachine("computer", "Air", newId(), await new LocalPasskey().make());
  gpu = await newMachine("server", "gpu-box");
});

describe("the first list", () => {
  it("is not there at first, and nobody gets a token by a key", async () => {
    expect(await lists()).toEqual({ lists: [] });
    const s = await chain.sign("token", 0, "{}", mac);
    expect((await fails(call("POST", "/v1/trust/token", {}, s), 401, "unauthorized")).details).toEqual({ reason: "not_on_list" });
  });

  it("is signed by the code that it names, and by nothing else", async () => {
    const good = await chain.first(mac);
    await refused(await chain.sign("list", 1, good.text, mac), 403, "forbidden", { reason: "signature" });
    await refused(await chain.sign("list", 1, good.text, mac, "yes"), 403, "forbidden", { reason: "signature" });
    await refused({ ...good, text: good.text.replace("MacBook Air", "MacBook Bad") }, 403, "forbidden", { reason: "signature" });
    const other = new Chain("dep_other", chain.spaces, chain.code);
    await refused(await other.first(mac), 403, "forbidden", { reason: "signature" });
    await take(good);
    expect(await lists()).toEqual({ lists: [good] });
    expectFits(good, "Signed", "trust.json");
    await ok(put(good), 204); // the very same once more
    await refused(await chain.first(air), 409, "conflict", { n: 1, hash: await chain.hash(good) });
  });
});

describe("the next list", () => {
  it("with a new machine needs a yes: the day key cannot sign it", async () => {
    const add = (m: M) => (l: MachineList) => void l.machines.push(m.line);
    await refused(await chain.next(mac, "day", add(air)), 403, "forbidden", { reason: "rights" });
    await refused(await chain.next(mac, "day", add(gpu)), 403, "forbidden", { reason: "rights" });
    // A machine that is not on the list yet signs itself in.
    await refused(await chain.next(air, "yes", add(air)), 403, "forbidden", { reason: "signature" });
    const [page, dev] = [await viewer(web.cookie, ["status"]), await device(dep.laptop.token, "laptop")];
    await take(await chain.next(mac, "yes", (l) => (add(air)(l), add(gpu)(l))));
    expect(await received(dev.peer, "trust.changed")).toMatchObject([{ v: 1, n: 2 }]);
    const [seen] = await received(page.peer, "trust.changed");
    expect(seen).toMatchObject({ v: 1, n: 2 });
    expectFits(seen, "TrustChangedMsg", "stream.json");
    dev.peer.close();
    page.peer.close();
    expect((await devices()).map((d) => [d.deviceId, d.name, d.kind]).sort()).toEqual(
      [[mac.id, "MacBook Air", "laptop"], [air.id, "Air", "laptop"], [gpu.id, "gpu-box", "machine"]].sort(),
    );
  });

  it("is refused in every wrong form", async () => {
    const bad: [string, (l: Json) => void][] = [
      ["number", (l) => (l.n = 0)],
      ["before", (l) => delete l.before],
      ["no computer", (l) => (l.machines = [gpu.line])],
      ["name", (l) => (l.machines[1].name = "macbook AIR")],
      ["name", (l) => (l.machines[1].name = "MacBook Air ")],
      ["name", (l) => (l.machines[1].name = "MacBook  Air")],
      ["id", (l) => (l.machines[1].id = mac.id)],
      ["key", (l) => (l.machines[1].day = mac.line.day)],
      ["key", (l) => (l.machines[1].seal = mac.line.seal)],
      ["key", (l) => (l.machines[1].day = l.recovery.sign)],
      ["yes", (l) => (l.machines[1].yes = mac.line.yes)],
      ["server", (l) => (l.machines[2].yes = { kind: "password", key: air.line.day })],
      ["computer", (l) => (l.machines[0].files = "all")],
      ["values", (l) => (l.machines[2].values = { all: true, only: [] })],
      ["another key for an id", (l) => (l.machines[1].day = chain.code.sign.pub.replace(/^./, "x"))],
    ];
    for (const [reason, change] of bad) await refused({ ...(await chain.next(mac, "yes", change)), list: chain.list.n + 1 }, 422, "invalid_request", { reason });
    const good = await chain.next(mac, "yes", () => {});
    await fails(put(good, good.list + 1), 422, "invalid_request");
    await refused({ ...good, sig: undefined }, 422, "invalid_request", { field: "sig" });
    await refused({ ...good, format: 2 }, 501, "not_supported");
    await refused({ ...good, text: "x".repeat(DEFAULTS.trustListMaxBytes + 1) }, 413, "too_large", { limitName: "trustListMaxBytes" });
  });

  it("is the yes to the whole folder for a server that it says so of, and takes it back", async () => {
    const waits = async () => (await devices()).find((d) => d.deviceId === gpu.id)!.waitsForYes;
    expect(await waits()).toBeUndefined();
    await take(await chain.next(mac, "yes", (l) => void delete line(l, gpu).files));
    expect(await waits()).toEqual({});
    // Nobody says it beside the list.
    for (const by of [who, { token: dep.admin.token }]) expect((await fails(call("POST", `/v1/devices/${gpu.id}/whole-folder`, by), 403, "forbidden")).details).toEqual({ reason: "list" });
    expect(await waits()).toEqual({});
    await take(await chain.next(mac, "yes", (l) => void (line(l, gpu).files = "all")));
    expect(await waits()).toBeUndefined();
  });

  it("follows the newest one: a second one with the same number is told of the first", async () => {
    const [one, two] = [await chain.next(mac, "yes", (l) => void (line(l, gpu).files = undefined)), await chain.next(air, "yes", (l) => void (line(l, gpu).values = { all: true }))];
    await take(one);
    await refused(two, 409, "conflict", { n: one.list, hash: await chain.hash(one) });
    const skips = await chain.next(mac, "yes", (l) => void (l.n += 1));
    await refused(skips, 409, "conflict");
  });

  it("is never signed by a day key, not even one with less", async () => {
    const spaceId = dep.space.spaceId;
    const only = { only: [{ spaceId, root: "demo" }] };
    await take(await chain.next(mac, "yes", (l) => Object.assign(line(l, gpu), { files: "all", values: only })));
    const less = (l: MachineList) => void (line(l, gpu).values = { only: [] });
    const changes: ((l: MachineList) => void)[] = [
      less,
      (l) => void (line(l, gpu).values = { all: true }),
      (l) => void delete line(l, gpu).files,
      (l) => void (line(l, mac).folders = { [spaceId]: "/tmp" }),
      (l) => void (l.machines = l.machines.filter((m) => m.id !== air.id)),
      () => {},
    ];
    for (const change of changes) for (const m of [mac, gpu]) await refused(await chain.next(m, "day", change), 403, "forbidden", { reason: "rights" });
    // One text that Go's reader understands in another way than this hub: no machine would take it.
    const text = (await chain.next(mac, "yes", less)).text;
    for (const [a, b] of [['"only":[]', '"only":[],"All":true'], ['"kind":"server"', '"kind":"server","FILES":"all"'], ['"kind":"server"', '"kind":"server","fileſ":"all"'], ['"machines":', '"machines":[],"machines":'], ['"since":1', '"since":1.0'], ['"since":1', '"since":1e0']] as const) {
      expect(text).toContain(a);
      await refused(await chain.sign("list", chain.list.n + 1, text.replace(a, b), mac, "yes"), 422, "invalid_request", { reason: "written in two ways" });
    }
    await take(await chain.next(mac, "yes", less));
    await take(await chain.next(mac, "yes", (l) => void delete line(l, gpu).files));
  });

  it("is signed by a passkey of localhost that saw the person, over this very text", async () => {
    const change = (l: MachineList) => void (line(l, gpu).files = "all");
    const good = await chain.next(air, "yes", change);
    const bytes = chain.bytes("list", good);
    const no = { reason: "signature" };
    await refused({ ...good, yes: await air.passkey!.yes(bytes, false) }, 403, "forbidden", no);
    await refused({ ...good, yes: await air.passkey!.yes(chain.bytes("values", good)) }, 403, "forbidden", no);
    // Without the day key of the computer that asked, or with another one's: a passkey can travel.
    await refused({ ...good, sig: await mac.day.sign(bytes) }, 403, "forbidden", no);
    await refused({ ...good, yes: undefined }, 403, "forbidden", no);
    // The passkey of the hub's page, and one whose page is another machine's: each stands in the list, so only its page is wrong.
    for (const [origin, rp] of [[ORIGIN, HOST], ["http://192.168.1.5:18790", "localhost"], ["https://localhost", "localhost"], ["http://localhost:18790", HOST]] as const) {
      const p = await new LocalPasskey(origin, rp).make();
      await take(await chain.next(mac, "yes", (l) => void (line(l, air).yes = { kind: "passkey", id: p.id, key: p.key })));
      await refused(await chain.next({ ...air, passkey: p }, "yes", change), 403, "forbidden", no);
    }
    await take(await chain.next(mac, "yes", (l) => void (line(l, air).yes = { kind: "passkey", id: air.passkey!.id, key: air.passkey!.key })));
    await take(await chain.next(air, "yes", change));
  });
});

describe("the recovery code", () => {
  it("is another one only when the new one signed too", async () => {
    const code = await newCode();
    const s = await chain.next(mac, "yes", (l) => void (l.recovery = { sign: code.sign.pub, seal: code.seal }));
    const bytes = chain.bytes("list", s);
    await refused(s, 403, "forbidden", { reason: "signature" });
    await refused({ ...s, recoverySig: await chain.code.sign.sign(bytes) }, 403, "forbidden", { reason: "signature" });
    const old = chain.code;
    await take({ ...s, recoverySig: await code.sign.sign(bytes) });
    // The old one lets nobody in any more.
    const mini = await newMachine("computer", "Mac mini");
    await refused(await chain.next("code", "day", (l) => void l.machines.push(mini.line)), 403, "forbidden", { reason: "signature" });
    expect(old.sign.pub).not.toBe(code.sign.pub);
    chain.code = code;
  });

  it("decides over a list with a higher number, whatever it follows, and never over an older one", async () => {
    const jump = (n: number) => chain.next("code", "day", (l) => Object.assign(l, { n, before: "0".repeat(64) }));
    await refused(await jump(chain.list.n), 409, "conflict");
    await take(await jump(chain.list.n + 5));
  });
});

describe("a token", () => {
  it("goes to a key of the newest list", async () => {
    for (const m of [air, gpu]) {
      const r = await ok(await ask(m), 201);
      expect(r.device).toMatchObject({ deviceId: m.id, name: m.line.name });
      token[m.id] = r.token;
      await lists(0, { token: r.token });
    }
    await fails(put(await chain.next(mac, "yes", () => {}), chain.list.n + 1, { token: token[gpu.id] }), 403, "forbidden");
  });

  it("not to another key, for another hub, for another purpose, or twice for one text", async () => {
    const no = async (r: Response, reason: string) => expect((await fails(r, 401, "unauthorized")).details).toMatchObject({ reason });
    await no(await ask(air, { key: await Ed.make() }, "192.0.2.80"), "signature");
    await no(await ask(air, { key: gpu.day }, "192.0.2.80"), "signature");
    await no(await ask(air, { host: "evil.example.com" }, "192.0.2.80"), "signature");
    const text = JSON.stringify({ host: HOST, at: ++at, nonce: "AAAAAAAAAAAAAAAAAAAAAA" });
    const start = await chain.sign("start", chain.last.list, text, air);
    await no(await call("POST", "/v1/trust/token", { ip: "192.0.2.81" }, start), "signature");
    await no(await call("POST", "/v1/trust/token", { ip: "192.0.2.81" }, await chain.sign("token", chain.last.list, text, air, "yes")), "signature");
    const s = await chain.sign("token", chain.last.list, JSON.stringify({ host: HOST, at: (at = Math.max(at + 1, Date.now())), nonce: "AAAAAAAAAAAAAAAAAAAAAA" }), air);
    token[air.id] = (await ok(call("POST", "/v1/trust/token", { ip: "192.0.2.82" }, s), 201)).token;
    await no(await call("POST", "/v1/trust/token", { ip: "192.0.2.82" }, s), "clock");
  });

  it("tells a machine with a wrong clock the time, and that time is good", async () => {
    const e = await fails(await ask(gpu, { at: Date.now() - DEFAULTS.trustClockSlackMs - 60_000 }), 401, "unauthorized");
    expect(e.details.reason).toBe("clock");
    expect(Math.abs(e.details.now - Date.now())).toBeLessThan(DEFAULTS.trustClockSlackMs);
    token[gpu.id] = (await ok(await ask(gpu, { at: e.details.now }), 201)).token;
  });

  it("comes back to a machine of the list that the hub alone took off", async () => {
    await inApp((app) => removeDevice(app, app.devices.get(gpu.id)!, Date.now()));
    expect((await fails(call("GET", "/v1/trust", { token: token[gpu.id]! }), 401, "unauthorized")).details).toEqual({ reason: "revoked" });
    token[gpu.id] = (await ok(await ask(gpu), 201)).token;
    await lists(0, { token: token[gpu.id]! });
    expect((await devices()).map((d) => d.deviceId)).toContain(gpu.id);
  });

  it("a machine that a page of an earlier version took off is there again when the hub starts, and its old token opens nothing", async () => {
    for (const m of [air, gpu]) await inApp((app) => removeDevice(app, app.devices.get(m.id)!, Date.now()));
    expect(await devices()).toHaveLength(1);
    await evictDurableObject(env.CONTROL.getByName("control"));
    expect((await devices()).map((d) => [d.deviceId, d.kind, d.name]).toSorted()).toEqual([mac, air, gpu].map((m) => [m.id, m.line.kind === "computer" ? "laptop" : "machine", m.line.name]).toSorted());
    for (const m of [air, gpu]) {
      await fails(call("GET", "/v1/trust", { token: token[m.id]! }), 401, "unauthorized");
      token[m.id] = (await ok(await ask(m), 201)).token;
      await lists(0, { token: token[m.id]! });
    }
    expect((await lists()).lists.at(-1), "no list was made for it").toEqual(chain.last);
  });

  it("guessing counts as a wrong code", async () => {
    const wrong = await Ed.make();
    let last = 0;
    for (let i = 0; i < 40 && last !== 429; i++) last = (await ask(air, { key: wrong }, "192.0.2.99")).status;
    expect(last).toBe(429);
  });
});

describe("another way in", () => {
  it("is closed once there is a list: no admin token and no code makes a device", async () => {
    const admin = { token: dep.admin.token };
    const list = { reason: "list" };
    expect((await fails(call("POST", "/v1/devices", admin, { kind: "laptop", name: "Evil" }), 403, "forbidden")).details).toEqual(list);
    expect((await fails(call("POST", "/v1/enrollment-codes", admin, { kind: "machine", name: "evil" }), 403, "forbidden")).details).toEqual(list);
    expect((await fails(call("POST", "/v1/enroll", {}, { code: "lfe_x", appVersion: "0.1.3", os: "linux", arch: "amd64" }), 403, "forbidden")).details).toEqual(list);
    expect(await devices()).toHaveLength(3);
  });

  it("setup that takes the hub for a new one ends no token of those that are here", async () => {
    await inApp((app) => app.db.setMeta("bootstrap_used", [])); // a recovery needs a token that was not used
    const again = { recover: true, passkeys: "none", laptop: { name: "PC", appVersion: "0.1.3", os: "windows", arch: "amd64" } };
    const e = await fails(call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, again), 409, "invalid_state");
    expect(e.details).toEqual({ state: "listed" });
    expect((await lists()).lists.at(-1)).toEqual(chain.last);
    expect(await devices()).toHaveLength(3);
  });
});

describe("a machine that is removed", () => {
  it("loses its token with the list, hears of the list, and a stranger hears of none", async () => {
    const was = chain.last.list;
    await take(await chain.next(mac, "yes", (l) => void (l.machines = l.machines.filter((m) => m.id !== gpu.id))));
    await fails(call("GET", "/v1/trust", { token: token[gpu.id] }), 401, "unauthorized");
    expect((await devices()).map((d) => d.deviceId).sort()).toEqual([mac.id, air.id].sort());
    const e = await fails(await ask(gpu, { list: was }, "192.0.2.90"), 401, "unauthorized");
    expect(e.details).toEqual({ reason: "not_on_list", lists: [chain.last] });
    expect((await fails(await ask(gpu, { list: was, key: await Ed.make() }, "192.0.2.90"), 401, "unauthorized")).details).toEqual({ reason: "signature" });
    expect((await fails(await ask(gpu, { list: was, by: newId() }, "192.0.2.90"), 401, "unauthorized")).details).toEqual({ reason: "not_on_list" });
  });

  it("hears of the list that took it off and never of a later one, also with a token that ended", async () => {
    const pro = await newMachine("computer", "MacBook Pro");
    await take(await chain.next(mac, "yes", (l) => void l.machines.push(pro.line)));
    const had = chain.last;
    const old = (await ok(ask(pro, {}, "192.0.2.92"), 201)).token;
    await take(await chain.next(mac, "yes", (l) => void (l.machines = l.machines.filter((m) => m.id !== pro.id))));
    const off = chain.last;
    const later = await newMachine("server", "a-new-name");
    await take(await chain.next(mac, "yes", (l) => void l.machines.push(later.line)));
    await take(await chain.next(mac, "yes", (l) => void (l.machines = l.machines.filter((m) => m.id !== later.id))));
    const told = async (list: number) => (await fails(await ask(pro, { list }, "192.0.2.92"), 401, "unauthorized")).details;
    expect(await told(had.list)).toEqual({ reason: "not_on_list", lists: [off] });
    expect(await told(had.list - 1)).toEqual({ reason: "not_on_list", lists: [had, off] });
    for (const n of [off.list, off.list + 1]) expect(await told(n)).toEqual({ reason: "not_on_list", lists: [] });
    expect(JSON.stringify(await fails(call("GET", "/v1/trust", { token: old }), 401, "unauthorized"))).not.toContain("a-new-name");
  });

  it("a server without your yes: one that no list names hears of none, and one that a list names follows them all", async () => {
    const stranger = newId();
    const inTheHub = await inApp((app) => {
      app.devices.create("machine", "old-box", Date.now(), { deviceId: stranger });
      return app.auth.issueDeviceToken(stranger, Date.now());
    });
    expect(await ok(call("GET", "/v1/trust", { token: inTheHub }))).toEqual({ lists: [] });
    await inApp((app) => removeDevice(app, app.devices.get(stranger)!, Date.now()));
    const late = await newMachine("server", "late-box");
    const { files: _none, ...waits } = late.line;
    await take(await chain.next(mac, "yes", (l) => void l.machines.push(waits)));
    const its = await inApp((app) => app.auth.issueDeviceToken(late.id, Date.now()));
    await fails(call("GET", `/v1/ns/${dep.space.spaceId}/index`, { token: its }), 403, "forbidden");
    expect((await ok(call("GET", "/v1/trust", { token: its }))).lists.at(-1)).toEqual(chain.last);
  });

  it("is named by the code as one that was lost, by its id, and only when it is off the list", async () => {
    const pro = await newMachine("computer", "MacBook Pro");
    await take(await chain.next(mac, "yes", (l) => void l.machines.push(pro.line)));
    token[pro.id] = (await ok(ask(pro, {}, "192.0.2.91"), 201)).token;
    const out = (lost: unknown) => (l: Json) => Object.assign(l, { machines: l.machines.filter((m: Json) => m.id !== pro.id), lost });
    for (const wrong of [[mac.id], ["MacBook Pro"], [dep.space.spaceId], [pro.id, pro.id], pro.id]) await refused(await chain.next("code", "day", out(wrong)), 422, "invalid_request", { reason: "lost" });
    const good = await chain.next("code", "day", out([pro.id]));
    await refused(await chain.sign("list", good.list, good.text.replace('"lost":', '"Lost":'), "code"), 422, "invalid_request", { reason: "written in two ways" });
    await take(good);
    await fails(call("GET", "/v1/trust", { token: token[pro.id] }), 401, "unauthorized");
  });

  it("does not come back under its id or its key, by a yes or by the code", async () => {
    const fresh = await newMachine("server", "gpu-box");
    const add = (l: MachineList) => void l.machines.push(gpu.line);
    await refused(await chain.next(mac, "yes", add), 403, "forbidden", { reason: "rights" });
    await refused(await chain.next("code", "day", add), 403, "forbidden", { reason: "rights" });
    const back: [string, M["line"]][] = [
      ["another key for an id", { ...fresh.line, id: gpu.id }],
      ["another key for an id", { ...fresh.line, day: gpu.line.day }],
    ];
    for (const [reason, m] of back) await refused(await chain.next(mac, "yes", (l) => void l.machines.push(m)), 422, "invalid_request", { reason });
    await take(await chain.next(mac, "yes", (l) => void l.machines.push(fresh.line)));
    gpu = fresh;
  });

  it("there are never more servers than a hub has", async () => {
    const many: M[] = [];
    for (let i = 0; i < DEFAULTS.machinesMax; i++) many.push(await newMachine("server", `box-${i}`));
    await refused(await chain.next(mac, "yes", (l) => void l.machines.push(...many.map((m) => m.line))), 409, "invalid_state", { state: "too_many", limit: DEFAULTS.machinesMax });
  });
});

describe("who reads the lists", () => {
  it("each device, the page and an admin; nobody without a token", async () => {
    // A computer was removed above, so the page asks for the finger once more, and its passkey is still good (auth.md §13.1).
    await fails(call("GET", "/v1/trust", { cookie: web.cookie }), 401, "unauthorized");
    const asked = await ok(call("POST", "/v1/auth/login/options", {}, {}));
    const signed = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: asked.ceremonyId, response: await web.auth.assert(asked.optionsJSON) });
    web.cookie = cookieOf(signed)!;
    await ok(signed);
    for (const w of [who, { token: token[air.id]! }, { cookie: web.cookie }, { token: dep.admin.token }]) expect((await lists(chain.list.n - 1, w)).lists).toEqual([chain.last]);
    await fails(call("GET", "/v1/trust"), 401, "unauthorized");
    await fails(put(chain.last, chain.last.list, { cookie: web.cookie }), 403, "forbidden");
  });

  it("gets them in parts when they are long, always at least one", async () => {
    const long = "x".repeat(200_000);
    for (let i = 0; i < 6; i++) await take(await chain.next(mac, "yes", (l) => void (line(l, mac).folders = { [dep.space.spaceId]: `/${i}${long}` })));
    const got: Signed[] = [];
    let answers = 0;
    for (let more = true; more; answers++) {
      const r = await lists(got.at(-1)?.list ?? 0);
      expect(r.lists.length).toBeGreaterThan(0);
      got.push(...r.lists);
      more = r.more === true;
    }
    expect(answers).toBe(2);
    expect(got).toEqual(chain.lists);
  });
});

describe("a new beginning", () => {
  it("needs the token of a recovery, and leaves the lists of before aside", async () => {
    const fresh = new Chain(chain.workspace, chain.spaces, await newCode());
    const pc = await newMachine("computer", "PC", mac.id);
    const s = await fresh.first(pc);
    for (const w of [who, { token: dep.admin.token }]) await fails(call("POST", "/v1/trust/new", w, s), 403, "forbidden");
    expect((await lists(chain.list.n - 1)).lists).toEqual([chain.last]);
    await inApp((app) => (app.db.setMeta(LIST_ANEW, true), app.lists.begin(s, Date.now(), true))); // as a recovery does: wrong-hands.test.ts has one
    expect(await lists()).toEqual({ lists: [s] });
    expect((await devices()).map((d) => d.deviceId)).toEqual([mac.id]);
    expect(await inApp((app) => app.db.all("SELECT n FROM trust").length)).toBe(chain.lists.length + 1);
    // The key of the chain before opens nothing.
    expect((await fails(await ask(mac, {}, "192.0.2.91"), 401, "unauthorized")).details).toEqual({ reason: "signature" });
    expect((await fails(await ask(air, { list: 1 }, "192.0.2.91"), 401, "unauthorized")).details).toEqual({ reason: "not_on_list", more: undefined, lists: [] });
  });
});
