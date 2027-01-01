// Environment values in a workspace with a list of machines (values.md §12), at the real hub: it keeps each copy as its
// computer signed it, gives each machine only its own, and asks the list alone who may have one. It proves nothing to a
// machine: what a hub in the wrong hands answers is tried against the program (app/internal/runtime/values).
import { beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS, type MachineList, type Signed } from "../../contracts/ts/src/index.ts";
import { removeDevice } from "../src/control/routes-misc.ts";
import { newId } from "../src/lib/ids.ts";
import { bootstrap, call, device, fails, key, ok, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";
import { Chain, newCode, newMachine, type M } from "./helpers/lists.ts";
import { inApp } from "./helpers/push.ts";
import { expectFits } from "./helpers/schema.ts";

let dep: Deployment;
let web: Web;
let chain: Chain;
let mac: M;
let air: M;
let gpu: M;
let count = 0;
const who: Record<string, Who> = {};
/** The hub's version of each copy, by machine and place. */
const T = 1_798_600_000_000;

const place = (root: string, name = ".env") => ({ spaceId: dep.space.spaceId, root, name });
const project = (root: string) => ({ spaceId: dep.space.spaceId, root });
/** Bytes that nobody could open: the hub only looks at their form. */
const sealed = (text: string) => "BA" + text.replaceAll(/[^A-Za-z0-9]/g, "-").padEnd(448, "_");
const textOf = (f: Json, to: string, version: number, more: Json = {}): string => JSON.stringify({ to, ...f, version, edited: T, sealed: sealed(`${f.root} ${f.name} ${to} ${version}`), ...more });
/** One copy, signed by `by` as a computer does it. */
async function copy(by: M, f: Json, to: M | "recovery", version = T, more: Json = {}, replaces = 0, list = chain.last.list): Promise<{ signed: Signed; replaces: number }> {
  return { signed: await chain.sign("values", list, textOf(f, to === "recovery" ? to : to.id, version, more), by), replaces };
}
const put = (by: M, f: Json, copies: Json[], names = ["A", "B"], more: Json = { edited: T }) => call("PUT", "/v1/values/files", who[by.id]!, { ...f, names, copies, ...more });
const send = async (by: M, f: Json, ...copies: Json[]): Promise<string[]> => (await ok(put(by, f, copies))).copies.map((c: Json) => `${c.status}@${c.version}`);
const mine = async (m: M): Promise<Json> => {
  const got = await ok(call("GET", "/v1/values/mine", who[m.id]!));
  expectFits(got, "MyValuesResponse", "values.json");
  return got;
};
const has = async (m: M): Promise<string[]> => (await mine(m)).files.map((f: Json) => `${f.root}/${f.name}@${f.version - T}`);
const fetchCopy = (m: M, f: Json) => call("GET", `/v1/values/mine/copy?${new URLSearchParams(f)}`, who[m.id]!);
const view = async (): Promise<Json> => {
  const got = await ok(call("GET", "/v1/values", who[mac.id]!));
  expectFits(got, "ValuesView", "values.json");
  return got;
};
const fileOf = async (f: Json): Promise<Json> => (await view()).files.find((x: Json) => x.root === f.root && x.name === f.name);
/** Every copy for the recovery code, by its place. */
async function code(m = mac): Promise<Record<string, Json>> {
  const out: Record<string, Json> = {};
  for (let next = ""; ; ) {
    const got = await ok(call("GET", `/v1/values/recovery${next}`, who[m.id]!));
    expectFits(got, "RecoveryCopies", "values.json");
    expect(got.copies.length).toBeLessThanOrEqual(DEFAULTS.valueCopiesPerRequestMax);
    for (const s of got.copies) {
      const t = JSON.parse(s.text);
      expect(t.to).toBe("recovery");
      expect(out[`${t.root}/${t.name}`]).toBeUndefined();
      out[`${t.root}/${t.name}`] = s;
    }
    if (got.next === undefined) return out;
    next = `?after=${encodeURIComponent(got.next)}`;
  }
}
/** The next list, signed with a yes on `mac`, or by the code. */
async function relist(change: (l: MachineList) => void, by: M | "code" = mac): Promise<void> {
  const s = await chain.next(by, "yes", change);
  await ok(call("PUT", `/v1/trust/${s.list}`, who[mac.id]!, s), 204);
  chain.lists.push(s);
}
const line = (l: MachineList, m: M) => l.machines.find((x) => x.id === m.id)!;
const allow = (...roots: string[]) => relist((l) => void (line(l, gpu).values = { only: roots.map(project) }));
const token = async (m: M) => void (who[m.id] = { token: await inApp((app) => app.auth.issueDeviceToken(m.id, Date.now())) });
const commit = (by: M, changes: Json[]) =>
  inApp((app) => app.lists.newest()).then(() => ok(call("POST", `/v1/ns/${dep.space.spaceId}/commit`, who[by.id]!, { idempotencyKey: key(++count), changes, options: { autoParents: true } })));

beforeAll(async () => {
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  chain = new Chain(dep.deploymentId, [{ id: dep.space.spaceId, name: "Files" }], await newCode());
  mac = await newMachine("computer", "MacBook Air", dep.laptop.device.deviceId);
  air = await newMachine("computer", "Air");
  gpu = await newMachine("server", "gpu-box");
  who[mac.id] = { token: dep.laptop.token };
});

describe("before there is a list", () => {
  it("takes no signed copy, has none for a recovery code, and goes on with the form of before", async () => {
    chain.lists.push(await chain.first(mac, air, gpu));
    await fails(put(mac, place("before"), [await copy(mac, place("before"), "recovery")]), 422, "invalid_request");
    expect(await code()).toEqual({});
    await ok(put(mac, place("before"), []));
    expect((await mine(mac)).files).toEqual([]);
    await ok(call("PUT", "/v1/trust/1", who[mac.id]!, chain.last), 204);
    for (const m of [air, gpu]) await token(m);
  });
});

describe("a copy (§12.2)", () => {
  const f = () => place("shop");

  it("is kept as its computer signed it, and only its own machine gets it", async () => {
    await allow("shop");
    const [toAir, toGpu, toCode] = [await copy(mac, f(), air), await copy(mac, f(), gpu), await copy(mac, f(), "recovery")];
    expect(await send(mac, f(), toAir, toGpu, toCode)).toEqual([`stored@${T}`, `stored@${T}`, `stored@${T}`]);
    for (const [m, c] of [[air, toAir], [gpu, toGpu]] as const) {
      expect(await has(m)).toEqual(["shop/.env@0"]);
      const got = await ok(fetchCopy(m, f()));
      expect(got).toEqual({ signed: c.signed });
      expectFits(got, "MyValuesCopy", "values.json");
    }
    expect(await has(mac)).toEqual([]);
    await fails(fetchCopy(mac, f()), 404, "not_found");
    expect(await code()).toEqual({ "shop/.env": toCode.signed });
    const known = await fileOf(f());
    expect(known.copies.map((c: Json) => [c.to, c.version, c.sealKey]).sort()).toEqual(
      [[air.id, T, air.line.seal], [gpu.id, T, gpu.line.seal], ["recovery", T, chain.code.seal]].sort(),
    );
    expect(await send(mac, f(), toAir), "the same request once more").toEqual([`stored@${T}`]);
  });

  it("is not there for a server while its project is kept on one computer, and comes back with it", async () => {
    const at = `/v1/ns/${dep.space.spaceId}/keep/${newId("kep_")}`;
    const before = await mine(gpu);
    expect((await ok(call("PUT", at, who[mac.id]!, { path: "shop", seenSeq: await inApp((app) => app.files.nsRow(dep.space.spaceId)!.head_seq) }))).rev).toBeGreaterThan(0);
    expect(JSON.stringify(await mine(gpu))).not.toContain("shop");
    await fails(fetchCopy(gpu, f()), 404, "not_found");
    expect(await has(air)).toEqual(["shop/.env@0"]);
    await ok(fetchCopy(air, f()));
    await ok(call("DELETE", at, who[mac.id]!));
    expect(await mine(gpu)).toEqual(before);
    await ok(fetchCopy(gpu, f()));
  });

  it("takes the place of the version that it names, only with a higher one", async () => {
    expect(await send(mac, f(), await copy(mac, f(), gpu, T + 5, {}, 0))).toEqual([`stale@${T}`]);
    expect(await send(mac, f(), await copy(mac, f(), gpu, T, { edited: T + 1 }, T))).toEqual([`stale@${T}`]);
    expect(await send(mac, f(), await copy(mac, f(), gpu, T - 1, {}, T))).toEqual([`stale@${T}`]);
    const next = await copy(mac, f(), gpu, T + 5, {}, T);
    expect(await send(mac, f(), next)).toEqual([`stored@${T + 5}`]);
    expect(await ok(fetchCopy(gpu, f()))).toEqual({ signed: next.signed });
  });

  it("is refused in every form that no computer of the list signed for this file, and the good one stays", async () => {
    const before = [await ok(fetchCopy(gpu, f())), await code()];
    const good = await copy(mac, f(), gpu, T + 9, {}, T + 5);
    const stranger = await newMachine("computer", "Stranger", mac.id);
    const bad: [string, Json][] = [
      ["the form of before the list", { to: gpu.id, sealKey: gpu.line.seal, version: T + 9, replaces: T + 5, sealed: sealed("x") }],
      ["another computer's", await copy(air, f(), gpu, T + 9, {}, T + 5)],
      ["another key", await copy(stranger, f(), gpu, T + 9, {}, T + 5)],
      ["a changed text", { ...good, signed: { ...good.signed, text: good.signed.text.replace("BAshop", "BAshoq") } }],
      ["another list in its head", { ...good, signed: { ...good.signed, list: 1 } }],
      ["a yes", { ...good, signed: await chain.sign("values", chain.last.list, good.signed.text, mac, "yes") }],
      ["another purpose", { ...good, signed: await chain.sign("start", chain.last.list, good.signed.text, mac) }],
      ["the code", { ...good, signed: await chain.sign("values", chain.last.list, good.signed.text, "code") }],
      ["another project", await copy(mac, place("other"), gpu, T + 9, {}, T + 5)],
      ["another file", await copy(mac, place("shop", ".env.local"), gpu, T + 9, {}, T + 5)],
      ["no version", await copy(mac, f(), gpu, 0, {}, T + 5)],
      ["no bytes", await copy(mac, f(), gpu, T + 9, { sealed: "A=1" }, T + 5)],
      ["a line as a name", await copy(mac, f(), gpu, T + 9, { out: ["A=secret"] }, T + 5)],
    ];
    for (const [what, c] of bad) {
      const e = await fails(put(mac, f(), [c]), 422, "invalid_request");
      expect(JSON.stringify(e), what).not.toContain("secret");
    }
    expect([await ok(fetchCopy(gpu, f())), await code()]).toEqual(before);
  });

  it("goes only to whom the list gives the project, by the key of the list", async () => {
    const g = place("private");
    const gone = await newMachine("server", "gone");
    expect(await send(mac, g, await copy(mac, g, gpu), await copy(mac, g, air), await copy(mac, g, mac), await copy(mac, g, gone), await copy(mac, g, "recovery"))).toEqual(
      ["no_key@0", `stored@${T}`, "no_key@0", "no_key@0", `stored@${T}`],
    );
    expect(await has(gpu)).toEqual(["shop/.env@5"]);
    await fails(fetchCopy(gpu, g), 404, "not_found");
    // What a server hears of a project that it may not have: a place and numbers, never a name of a value.
    expect((await mine(gpu)).asks).toContainEqual({ ...project("private"), files: 1, names: 2 });
  });

  it("is never one that a server sends", async () => {
    await fails(put(gpu, f(), [await copy(gpu, f(), air, T + 20)]), 403, "forbidden");
  });

  it("no key of a hello, and none of the hub's own yeses, changes who gets what", async () => {
    const before = await view();
    const d = await device((who[gpu.id] as { token: string }).token, "machine", { sealKey: "BA" + "x".repeat(85) });
    expect(await has(gpu)).toEqual(["shop/.env@5"]);
    expect((await inApp((app) => app.devices.get(gpu.id)!.sealKey))!).toBe(gpu.line.seal);
    d.peer.close();
    const page = { cookie: web.cookie };
    const old: [string, string, Who, Json][] = [
      ["POST", "/v1/values/yes/options", page, { project: project("private"), deviceId: gpu.id }],
      ["POST", "/v1/values/yes", page, {}],
      ["DELETE", "/v1/values/yes/yes_01m9zkxhfgt1v2w3x4y5z6a7b8", page, undefined as unknown as Json],
      ["POST", "/v1/values/again", page, { ...project("shop"), deviceId: gpu.id }],
      ["POST", "/v1/values/refused", who[mac.id]!, { deviceId: air.id, sealKey: air.line.seal }],
      ["POST", "/v1/values/hold/end", who[mac.id]!, { deviceId: air.id }],
      ["GET", `/v1/values/owner/copies?deviceId=${air.id}&passkeyId=x`, page, undefined as unknown as Json],
      ["POST", "/v1/values/owner/copies", page, {}],
    ];
    for (const [method, path, w, body] of old) expect((await fails(call(method, path, w, body), 403, "forbidden")).details).toEqual({ reason: "list" });
    const { now: _a, ...was } = before;
    const { now: _b, ...is } = await view();
    expect(is).toEqual(was);
    expect(is).toMatchObject({ yeses: [] });
  });

  it("a server hears what it may have and lacks, and whether a computer is on that can send it", async () => {
    await allow("shop", "private");
    expect(await mine(gpu)).toMatchObject({ files: [{ root: "shop" }], asks: [{ root: "before" }], waiting: [{ ...project("private"), files: 1, soon: false }], ended: [], yeses: [] });
    const d = await device((who[mac.id] as { token: string }).token, "laptop");
    expect((await mine(gpu)).waiting).toEqual([{ ...project("private"), files: 1, soon: true }]);
    d.peer.close();
    const g = place("private");
    expect(await send(mac, g, await copy(mac, g, gpu, T + 1))).toEqual([`stored@${T + 1}`]);
    expect((await mine(gpu)).waiting).toEqual([]);
  });

  it("takes the largest request that a computer can make", async () => {
    const g = place("large");
    const names = Array.from({ length: DEFAULTS.valueNamesMax }, (_, i) => `N${String(i).padStart(DEFAULTS.valueNameMaxChars - 1, "_")}`);
    const most = "BA" + "a".repeat(Math.ceil(((65 + DEFAULTS.valueFileMaxBytes + DEFAULTS.sealPadBytes + 16) * 4) / 3) - 2);
    const c = await copy(mac, g, "recovery", T, { sealed: most, out: names });
    expect((JSON.stringify(c).length + 1) * DEFAULTS.valueCopiesPerRequestMax + JSON.stringify(names).length).toBeLessThan(DEFAULTS.jsonBodyMaxBytes);
    const got = await ok(put(mac, g, [c], names));
    expect(got.copies).toEqual([{ to: "recovery", status: "stored", version: T }]);
    expect((await code())["large/.env"]).toEqual(c.signed);
  });
});

describe("what a list takes away", () => {
  it("a project that a server may not have any more: its copy goes, its version and the copies of the others stay", async () => {
    await allow("shop");
    expect(await has(gpu)).toEqual(["shop/.env@5"]);
    await fails(fetchCopy(gpu, place("private")), 404, "not_found");
    const held = await inApp((app) => app.db.all("SELECT version, seal_key, sealed FROM value_copy WHERE device = ? AND root = 'private'", gpu.id));
    expect(held).toEqual([{ version: T + 1, seal_key: null, sealed: null }]);
    expect(await has(air)).toContain("private/.env@0");
    expect(Object.keys(await code())).toContain("private/.env");
    await allow("shop", "private"); // again: only a new copy brings it back, and not one with a version of before
    expect(await has(gpu)).toEqual(["shop/.env@5"]);
    const g = place("private");
    expect(await send(mac, g, await copy(mac, g, gpu, T + 1))).toEqual([`stale@${T + 1}`]);
    expect(await send(mac, g, await copy(mac, g, gpu, T + 2, {}, T + 1))).toEqual([`stored@${T + 2}`]);
  });

  it("a forgotten project: every version stays, and the copy for the code until somebody asks for that too", async () => {
    const g = place("forgotten");
    await send(mac, g, await copy(mac, g, air), await copy(mac, g, "recovery"));
    await ok(call("DELETE", `/v1/values/files?${new URLSearchParams(g)}`, who[mac.id]!), 204);
    expect(await has(air)).not.toContain("forgotten/.env@0");
    expect(Object.keys(await code())).toContain("forgotten/.env");
    expect(await fileOf(g)).toBeUndefined();
    expect(await send(mac, g, await copy(mac, g, air, T))).toEqual([`stale@${T}`]);
    const all = (more = {}) => `/v1/values/files?${new URLSearchParams({ ...project("forgotten"), ...more })}`;
    await fails(call("DELETE", all({ recovery: "1" }), { cookie: web.cookie }), 403, "forbidden");
    await ok(call("DELETE", all(), who[mac.id]!), 204);
    expect(Object.keys(await code()), "the page takes nothing, and a daemon nothing from the code").toContain("forgotten/.env");
    await ok(call("DELETE", all({ recovery: "1" }), who[mac.id]!), 204);
    expect(Object.keys(await code())).not.toContain("forgotten/.env");
    expect(await send(mac, g, await copy(mac, g, "recovery", T)), "nor is this version one to use again").toEqual([`stale@${T}`]);
  });

  it("a file that is gone from its computer: nobody gets it any more, and the code still opens it", async () => {
    const g = place("deleted");
    await send(mac, g, await copy(mac, g, air), await copy(mac, g, "recovery"));
    await ok(put(mac, g, [], []));
    expect(await has(air)).not.toContain("deleted/.env@0");
    expect(Object.keys(await code())).toContain("deleted/.env");
  });

  it("a project that moved: its copies for machines end at the old place, the one for the code stays there", async () => {
    const g = place("old-place");
    await send(mac, g, await copy(mac, g, air), await copy(mac, g, "recovery"));
    await inApp((app) => void app.values.projectLeft(g.spaceId, g.root, Infinity));
    expect(await has(air)).not.toContain("old-place/.env@0");
    expect(Object.keys(await code())).toContain("old-place/.env");
  });
});

describe("the recovery code (§12.3, §12.6)", () => {
  it("its copies come eight at a time, each once, to a computer and to nobody else", async () => {
    for (let i = 0; i < 9; i++) await send(mac, place(`many/${i}`), await copy(mac, place(`many/${i}`), "recovery"));
    await send(mac, place("many/0", ".env.local"), await copy(mac, place("many/0", ".env.local"), "recovery"));
    const all = await code(air);
    expect(Object.keys(all).filter((k) => k.startsWith("many/"))).toHaveLength(10);
    expect(Object.keys(all).length).toBeGreaterThan(DEFAULTS.valueCopiesPerRequestMax);
    for (const w of [who[gpu.id]!, { cookie: web.cookie }, { token: dep.admin.token }]) await fails(call("GET", "/v1/values/recovery", w), 403, "forbidden");
    for (const after of ["", "x", "[]", '["a","b"]', '["a","b",1]', "null"]) await fails(call("GET", `/v1/values/recovery?after=${encodeURIComponent(after)}`, who[mac.id]!), 422, "invalid_request");
  });

  it("before a computer goes, another one signs its copy again: the same bytes and version, and no word about the file", async () => {
    const g = place("only-air");
    const by = await copy(air, g, "recovery");
    await send(air, g, by);
    const before = await fileOf(g);
    const again = await copy(mac, g, "recovery", T, { was: air.id }, T);
    const other = await copy(mac, g, "recovery", T, { was: air.id, sealed: sealed("another text") }, T);
    const send0 = async (c: Json) => (await ok(put(mac, g, [c], [], {}))).copies[0].status;
    expect(await send0(other)).toBe("stale");
    expect(await send0(await copy(mac, g, "recovery", T + 1, { was: air.id }, T))).toBe("stale");
    expect((await code())["only-air/.env"]).toEqual(by.signed);
    expect(await send0(again)).toBe("stored");
    expect((await code())["only-air/.env"]).toEqual(again.signed);
    const after = await fileOf(g);
    expect(after.copies[0].by).toBe(mac.id);
    expect({ ...after, copies: null }).toEqual({ ...before, copies: null });
    // The computers hear who made it: only that says that it can be another text than theirs.
    expect([before.copies[0].was, after.copies[0].was]).toEqual([undefined, air.id]);
  });

  // One that no clock reaches, and one of a clock that is an hour ahead.
  const [high, signedAgain, HIGH] = ["high", "high-again", DEFAULTS.stampClockMaxMs + 1];
  const HOUR = Date.now() + 3_600_000;
  it("a number that no clock reaches counts while its signer is on the list", async () => {
    expect(await send(air, place("ahead"), await copy(air, place("ahead"), "recovery", HOUR))).toEqual([`stored@${HOUR}`]);
    expect(await send(mac, place("ahead"), await copy(mac, place("ahead"), "recovery", T, {}, HOUR))).toEqual([`stale@${HOUR}`]);
    for (const root of [high, signedAgain]) {
      expect(await send(air, place(root), await copy(air, place(root), "recovery", HIGH))).toEqual([`stored@${HIGH}`]);
      expect(await send(mac, place(root), await copy(mac, place(root), "recovery", T, {}, HIGH))).toEqual([`stale@${HIGH}`]);
    }
    const again = await copy(mac, place(signedAgain), "recovery", HIGH, { was: air.id }, HIGH);
    expect((await ok(put(mac, place(signedAgain), [again], [], {}))).copies[0].status).toBe("stored");
    expect(await send(mac, place(signedAgain), await copy(mac, place(signedAgain), "recovery", T, {}, HIGH))).toEqual([`stale@${HIGH}`]);
  });

  it("a machine that a list takes off loses its copies and its token; what the code opens stays", async () => {
    const before = await code();
    await relist((l) => void (l.machines = l.machines.filter((m) => m.id !== air.id)));
    expect(await inApp((app) => app.db.all("SELECT 1 FROM value_copy WHERE device = ?", air.id))).toEqual([]);
    expect((await call("GET", "/v1/values/mine", who[air.id]!)).status).toBe(401);
    expect(await send(mac, place("shop"), await copy(mac, place("shop"), air, T + 30))).toEqual(["no_key@0"]);
    expect(await code()).toEqual(before);
  });

  it("and no more once the list took its signer off: the next copy of the file is stored", async () => {
    expect(await send(mac, place("ahead"), await copy(mac, place("ahead"), "recovery", T, {}, HOUR))).toEqual([`stored@${T}`]);
    for (const root of [high, signedAgain]) {
      expect(await send(mac, place(root), await copy(mac, place(root), "recovery", T, {}, 0))).toEqual([`stale@${HIGH}`]);
      expect(await send(mac, place(root), await copy(mac, place(root), "recovery", T, {}, HIGH))).toEqual([`stored@${T}`]);
      expect(await send(mac, place(root), await copy(mac, place(root), "recovery", T - 1, {}, T))).toEqual([`stale@${T}`]);
    }
  });

  it("a token that outlives its machine gets nothing either", async () => {
    await inApp((app) => {
      const d = app.devices.get(gpu.id)!;
      const l = app.lists.newest()!;
      expect(l.machines.some((m) => m.id === d.deviceId)).toBe(true);
      // The hub alone takes a machine off: the list still names it, so its versions are what is lost, and no right.
      removeDevice(app, d, Date.now());
    });
    expect((await call("GET", "/v1/values/mine", who[gpu.id]!)).status).toBe(401);
  });

  it("a new code: a copy that was sealed for the old one stays until one for the new one is there, and never comes back", async () => {
    const [f, g] = [place("shop"), place("only-air")];
    const old = await code();
    const oldList = chain.last.list;
    const lateForTheOld = await copy(mac, f, "recovery", T + 50, {}, T, oldList);
    const next = await newCode();
    const s = await chain.next(mac, "yes", (l) => void (l.recovery = { sign: next.sign.pub, seal: next.seal }));
    const signed = { ...s, recoverySig: await next.sign.sign(chain.bytes("list", s)) };
    await ok(call("PUT", `/v1/trust/${s.list}`, who[mac.id]!, signed), 204);
    chain.lists.push(signed);
    chain.code = next;
    expect(await code()).toEqual(old);
    expect((await fileOf(f)).copies.find((c: Json) => c.to === "recovery").sealKey).not.toBe(next.seal);
    expect(await send(mac, f, lateForTheOld)).toEqual([`no_key@${T}`]);
    const fresh = await copy(mac, f, "recovery", T + 51, {}, T);
    expect(await send(mac, f, fresh)).toEqual([`stored@${T + 51}`]);
    const now = await code();
    expect(now["shop/.env"]).toEqual(fresh.signed);
    expect(now["only-air/.env"], g.root).toEqual(old["only-air/.env"]);
    expect((await fileOf(f)).copies.find((c: Json) => c.to === "recovery").sealKey).toBe(next.seal);
  });
});
