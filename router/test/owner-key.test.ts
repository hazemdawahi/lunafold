// The owner's keys at the hub (values.md §11; D-895, D-896): nothing of them while the switch is off, and with it on, as a
// test sets it here: the offer, the key that a passkey signed, what computers and the page get, the copies that the page
// opens for a new computer, a second passkey, and what ends a key. Bytes are stand-ins: the hub opens none.
import { reset } from "cloudflare:test";
import { afterAll, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS, parseJoin } from "../../contracts/ts/src/index.ts";
import { ownerKeyText, parseValuesYes } from "../../contracts/ts/src/values.ts";
import { setClock } from "../src/lib/clock.ts";
import { base64url, fromBase64url } from "../src/lib/crypto.ts";
import { BOOTSTRAP_TOKEN, bootstrap, call, device, fails, ok, stepUp, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { NewComputer, openDoor, sayYes, typed } from "./helpers/join.ts";
import { inApp } from "./helpers/push.ts";
import { expectFits } from "./helpers/schema.ts";
import { addPasskey } from "./helpers/second-passkey.ts";

const HOME = { asn: 3320, country: "DE" };
const AWAY = { asn: 21928, country: "US" };
const WRAPPED = "secret_wrapped_".padEnd(222, "w");
const clock = { t: 0 };
let dep: Deployment;
let web: Web;
let first: { id: string; token: string };
let peer: Peer;
let count = 0;

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000;
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  first = { id: dep.laptop.device.deviceId, token: dep.laptop.token };
  peer = (await device(first.token, "laptop", { capabilities: ["values"], sealKey: newKey() }, HOME)).peer;
  await turn(4);
});
afterAll(() => setClock(null));

const turn = (max: number): Promise<void> => inApp((app) => void (app.ownerKeys.max = max));
const newKey = () => "BA" + String(++count).padStart(85, "k");
const hash = async (text: string) => base64url(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text))));
const idOf = async (who: Web): Promise<string> => (await ok(call("GET", "/v1/auth/me", { cookie: who.cookie }))).passkeyId;
const view = async (): Promise<Json> => {
  const v = await ok(call("GET", "/v1/values", first));
  expectFits(v, "ValuesView", "values.json");
  return v;
};
async function told(): Promise<number> {
  await peer.request({ type: "presence.awake" });
  return peer.messages.splice(0).filter((m) => m.type === "values.changed").length;
}

const login = (who: Web, more: Json) => call("POST", "/v1/auth/login/options", { cookie: who.cookie }, { stepUp: true, ...more });
const verify = async (who: Web, o: Json, more: Json = {}, path = "/v1/auth/login/verify") =>
  call("POST", path, { cookie: who.cookie }, { ceremonyId: o.ceremonyId, response: await who.auth.assert(o.optionsJSON), ...more });

/** The passkey of this page gets a key at a step-up. */
async function make(who = web): Promise<{ passkeyId: string; sealKey: string; mix: string }> {
  const sealKey = newKey();
  const o = await ok(login(who, { ownerKey: sealKey }));
  expectFits(o, "LoginOptionsResponse", "files-api.json");
  expect(o.ownerKey.do).toBe("keep");
  await ok(verify(who, o, { ownerKey: { wrapped: WRAPPED } }));
  return { passkeyId: await idOf(who), sealKey, mix: o.ownerKey.mix };
}
/** The touch that opens the key. */
async function open(who = web): Promise<Json> {
  const o = await ok(login(who, { openOwnerKey: true }));
  expectFits(o, "LoginOptionsResponse", "files-api.json");
  await ok(verify(who, o));
  return o;
}

// -- files and a new computer ---------------------------------------------------------------------------

const file = (root: string, name = ".env") => ({ spaceId: dep.space.spaceId, root, name });
const sealed = (text: string) => "BA" + text.replaceAll(" ", "-").padEnd(448, "_");
const send = async (f: Json, to: string, sealKey: string, version = 1, text = `owner ${version}`): Promise<Json> =>
  (await ok(call("PUT", "/v1/values/files", first, { ...f, names: ["A"], copies: [{ to, sealKey, version, replaces: version - 1, sealed: sealed(text) }], edited: clock.t }))).copies[0];
async function join(cf = HOME): Promise<{ id: string; token: string; key: string }> {
  const key = newKey();
  const mac = await new NewComputer("MacBook-Air", { ip: "192.0.2.50", cf }, { sealKey: key }).asks({ door: await openDoor(web) });
  await sayYes(web, mac.id, mac.number);
  const { device: d, token } = await mac.comesIn();
  await device(token, "laptop", { capabilities: ["values"], sealKey: key }, cf);
  return { id: d.deviceId, token, key };
}
const copies = (who: Who, deviceId: string, passkeyId: string) => call("GET", `/v1/values/owner/copies?${new URLSearchParams({ deviceId, passkeyId })}`, who);
const listed = async (deviceId: string, passkeyId: string): Promise<Json> => {
  const got = await ok(copies({ cookie: web.cookie }, deviceId, passkeyId));
  expectFits(got, "OwnerCopiesResponse", "values.json");
  return got;
};
const bringBody = (c: { id: string; key: string }, passkeyId: string, files: Json[]) => ({
  deviceId: c.id,
  passkeyId,
  sealKey: c.key,
  copies: files.map((f) => ({ spaceId: f.spaceId, root: f.root, name: f.name, from: f.version, version: f.next, replaces: f.replaces, sealed: sealed(`for ${f.root}`) })),
});
const bring = (body: Json, who: Who = { cookie: web.cookie }) => call("POST", "/v1/values/owner/copies", who, body);

describe("the switch (§11.1)", () => {
  it("is off: no answer names an owner's key, and what a page sends of one is ignored", async () => {
    expect(DEFAULTS.ownerKeysMax).toBe(0);
    await turn(DEFAULTS.ownerKeysMax);
    await fails(call("POST", "/v1/auth/login/options", {}, { stepUp: true, ownerKey: "x" }), 401, "unauthorized");
    for (const more of [{}, { ownerKey: newKey() }, { ownerKey: "of another form" }, { openOwnerKey: true }, { ownerYes: true, ownerKey: newKey() }]) {
      const o = await ok(login(web, more));
      expect(o).not.toHaveProperty("ownerKey");
      expect(o.statement === undefined, "a plain step-up signs no text").toBe(!("ownerYes" in more));
      await ok(verify(web, o, { ownerKey: { wrapped: WRAPPED } }));
    }
    const c = await join();
    const asked = await ok(call("POST", "/v1/values/yes/options", { cookie: web.cookie }, { project: null, deviceId: c.id, ownerKey: newKey() }));
    expect(asked).not.toHaveProperty("ownerKey");
    expect(await view()).not.toHaveProperty("ownerKeys");
    expect(await send(file("shop"), await idOf(web), newKey())).toMatchObject({ status: "no_key" });
    await fails(copies({ cookie: web.cookie }, c.id, await idOf(web)), 403, "step_up_required");
    expect(await inApp((app) => app.db.all("SELECT * FROM value_owner_key"))).toEqual([]);
  });

  it("off again: a key that was made is neither listed nor sealed for", async () => {
    const k = await make();
    await turn(0);
    expect(await view()).not.toHaveProperty("ownerKeys");
    expect(await send(file("shop"), k.passkeyId, k.sealKey)).toMatchObject({ status: "no_key" });
  });

  it("a passkey is asked for its `prf` as it is made, only while the switch is on", async () => {
    await stepUp(web);
    const asked = async () => (await ok(call("POST", "/v1/auth/register/options", { cookie: web.cookie }, {}))).optionsJSON.extensions ?? {};
    expect((await asked()).prf).toEqual({});
    await turn(0);
    expect(await asked()).not.toHaveProperty("prf");
  });
});

describe("making one (§11.2)", () => {
  it("a step-up offers, the statement's nonce names the key, and computers get it with its proof and never the wrapped half", async () => {
    expect((await ok(login(web, {}))).ownerKey).toEqual({ do: "offer" });
    await told();
    const sealKey = newKey();
    const o = await ok(login(web, { ownerKey: sealKey }));
    const says = JSON.parse(o.statement);
    expect(says).toEqual({ lunafold: "owner-key", v: 1, deploymentId: dep.deploymentId, passkeyId: await idOf(web), at: clock.t, nonce: await hash(ownerKeyText(sealKey, o.ownerKey.mix)) });
    expect(o.optionsJSON.challenge).toBe(await hash(o.statement));
    expect(o.optionsJSON.allowCredentials.map((c: Json) => c.id)).toEqual([web.auth.id]);
    await ok(verify(web, o, { ownerKey: { wrapped: WRAPPED } }));
    expect(await told()).toBe(1);

    const v = await view();
    expect(v.ownerKeys).toMatchObject([{ passkeyId: says.passkeyId, sealKey, mix: o.ownerKey.mix, statement: o.statement }]);
    expect(JSON.parse(new TextDecoder().decode(fromBase64url(v.ownerKeys[0].clientDataJSON))).challenge).toBe(o.optionsJSON.challenge);
    expect(JSON.stringify(v)).not.toContain("secret_wrapped");
    const status = await ok(call("GET", "/v1/status", { cookie: web.cookie }));
    expect(status.ownerYes ?? null, "it says yes to no mode").toBeNull();
    expect(await ok(login(web, {})), "it has one now").not.toHaveProperty("ownerKey");
    // Another one for the same passkey: a plain step-up, and the first key stays.
    const again = await ok(login(web, { ownerKey: newKey() }));
    expect(again).not.toHaveProperty("statement");
    await ok(verify(web, again, { ownerKey: { wrapped: WRAPPED } }));
    expect((await view()).ownerKeys).toHaveLength(1);
  });

  it("two pages that offer at the same time: the first one that comes back counts", async () => {
    const [a, b] = [newKey(), newKey()];
    const [x, y] = [await ok(login(web, { ownerKey: a })), await ok(login(web, { ownerKey: b }))];
    await ok(verify(web, y, { ownerKey: { wrapped: WRAPPED } }));
    await ok(verify(web, x, { ownerKey: { wrapped: WRAPPED } }));
    expect((await view()).ownerKeys.map((k: Json) => k.sealKey)).toEqual([b]);
  });

  it("without the wrapped half there is no key and the step-up counts; one of another form uses nothing up", async () => {
    const o = await ok(login(web, { ownerKey: newKey() }));
    for (const ownerKey of ["x", {}, { wrapped: "short" }]) await fails(verify(web, o, { ownerKey }), 422, "invalid_request");
    clock.t += 1;
    const { webSession } = await ok(verify(web, o));
    expect(webSession.stepUpAt).toBe(clock.t);
    expect(JSON.stringify(webSession)).not.toContain("opened");
    expect(await view()).not.toHaveProperty("ownerKeys");
    // The wrapped half alone, at a step-up that named no key, makes none.
    await ok(verify(web, await ok(login(web, {})), { ownerKey: { wrapped: WRAPPED } }));
    expect(await view()).not.toHaveProperty("ownerKeys");
  });

  it("the fields count only beside a step-up and never together", async () => {
    const bare = (body: Json) => call("POST", "/v1/auth/login/options", {}, body);
    await fails(bare({ ownerKey: newKey() }), 422, "invalid_request");
    await fails(bare({ openOwnerKey: true }), 422, "invalid_request");
    await fails(login(web, { ownerKey: newKey(), openOwnerKey: true }), 422, "invalid_request");
    await fails(login(web, { ownerYes: true, openOwnerKey: true }), 422, "invalid_request");
    await fails(login(web, { ownerKey: "BA" }), 422, "invalid_request");
    expect(await ok(bare({})), "a sign-in is asked nothing").not.toHaveProperty("ownerKey");
    expect(await ok(login(web, { openOwnerKey: true })), "there is none to open").not.toHaveProperty("ownerKey");
  });

  it("every yes offers one too: to modes, to values, and to a join, whose readers still read the text", async () => {
    const modes = newKey();
    expect((await ok(login(web, { ownerYes: true }))).ownerKey).toEqual({ do: "offer" });
    const m = await ok(login(web, { ownerYes: true, ownerKey: modes }));
    expect(JSON.parse(m.statement).nonce).toBe(await hash(ownerKeyText(modes, m.ownerKey.mix)));
    await ok(verify(web, m, { ownerKey: { wrapped: WRAPPED } }));
    expect((await ok(call("GET", "/v1/status", { cookie: web.cookie }))).ownerYes, "the yes counts as well").toMatchObject({ at: clock.t });
    expect((await view()).ownerKeys).toMatchObject([{ sealKey: modes }]);
    await inApp((app) => app.ownerKeys.drop(null));

    const c = await join();
    const values = newKey();
    const v = await ok(call("POST", "/v1/values/yes/options", { cookie: web.cookie }, { project: null, deviceId: c.id, ownerKey: values }));
    expectFits(v, "ValuesYesOptionsResponse", "values.json");
    expect(parseValuesYes(v.statement)!.nonce).toBe(await hash(ownerKeyText(values, v.ownerKey.mix)));
    await ok(verify(web, v, { ownerKey: { wrapped: WRAPPED } }, "/v1/values/yes"), 201);
    expect((await view()).ownerKeys).toMatchObject([{ sealKey: values }]);
    await inApp((app) => app.ownerKeys.drop(null));

    const mac = await new NewComputer("Third", { ip: "192.0.2.51" }, { sealKey: newKey() }).asks({ door: await openDoor(web) });
    expect((await ok(typed(web, mac.id, mac.number))).ownerKey).toEqual({ do: "offer" });
    const joins = newKey();
    const j = await ok(call("POST", `/v1/join-requests/${mac.id}/yes/options`, { cookie: web.cookie }, { number: mac.number, ownerKey: joins }));
    expect(parseJoin(j.statement)!.nonce).toBe(await hash(ownerKeyText(joins, j.ownerKey.mix)));
    await ok(verify(web, j, { ownerKey: { wrapped: WRAPPED } }, `/v1/join-requests/${mac.id}/yes`));
    await mac.comesIn();
    expect((await view()).ownerKeys).toMatchObject([{ sealKey: joins }]);
  });

  it("each passkey has its own, up to the limit", async () => {
    await turn(1);
    const phone = await addPasskey(web, "Phone");
    await make(phone);
    expect(await ok(login(web, {})), "no room").not.toHaveProperty("ownerKey");
    expect(await ok(login(web, { ownerKey: newKey() }))).not.toHaveProperty("ownerKey");
    await turn(2);
    clock.t += 1;
    await make();
    expect((await view()).ownerKeys.map((k: Json) => k.passkeyId).sort()).toEqual([await idOf(web), phone.passkeyId].sort());
  });
});

describe("opening it for a computer (§11.4)", () => {
  /** Two files that the owner has copies of, and a computer that came in while no other one sealed for it. */
  async function ready(cf = HOME) {
    const k = await make();
    for (const root of ["one", "two"]) expect(await send(file(root), k.passkeyId, k.sealKey)).toMatchObject({ status: "stored", version: 1 });
    return { k, c: await join(cf) };
  }
  const computer = async (id: string): Promise<Json> => (await view()).computers.find((x: Json) => x.deviceId === id);

  it("one touch lists what the computer lacks, the page sends it sealed again, and then nothing is left", async () => {
    const { k, c } = await ready();
    expect(await computer(c.id)).toMatchObject({ projects: 2, here: 0, openable: 2 });
    clock.t += DEFAULTS.stepUpMaxAgeMs + 1; // the touch of the join opened it, too
    await fails(copies({ cookie: web.cookie }, c.id, k.passkeyId), 403, "step_up_required");
    const o = await open();
    expect(o.ownerKey).toEqual({ do: "open", mix: k.mix, sealKey: k.sealKey, wrapped: WRAPPED });
    expect(o.optionsJSON.allowCredentials.map((x: Json) => x.id)).toEqual([web.auth.id]);

    const got = await listed(c.id, k.passkeyId);
    expect(got.sealKey).toBe(c.key);
    expect(got.files).toEqual(["one", "two"].map((root) => ({ ...file(root), version: 1, sealed: sealed("owner 1"), next: 1, replaces: 0 })));
    const mac = (await device(c.token, "laptop", { capabilities: ["values"], sealKey: c.key }, HOME)).peer;
    const body = bringBody(c, k.passkeyId, got.files);
    expectFits(body, "PutOwnerCopiesRequest", "values.json");
    const stored = { copies: [1, 2].map(() => ({ to: c.id, status: "stored", version: 1 })) };
    expect(await ok(bring(body))).toEqual(stored);
    await mac.next("values.changed");
    expect(await ok(bring(body)), "sent again, since its answer was lost").toEqual(stored);
    expect((await listed(c.id, k.passkeyId)).files).toEqual([]);
    expect(await computer(c.id)).not.toHaveProperty("openable");
    expect((await ok(call("GET", "/v1/values/mine", c))).files.map((f: Json) => f.root)).toEqual(["one", "two"]);
    expect((await view()).files[0], "it counts as sent by the computer that had it").toMatchObject({ by: first.id, names: ["A"] });

    await ok(call("POST", "/v1/values/mine/have", c, { files: ["one", "two"].map((root) => ({ ...file(root), version: 1 })) }), 204);
    expect((await listed(c.id, k.passkeyId)).files).toEqual([]);
    expect((await ok(bring(body))).copies.map((x: Json) => x.status), "it has them").toEqual(["stale", "stale"]);
  });

  it("takes only what was opened from the present copy, for the computer's present key", async () => {
    const { k, c } = await ready();
    await open();
    const { files } = await listed(c.id, k.passkeyId);
    const body = bringBody(c, k.passkeyId, files);
    expect(await send(file("one"), k.passkeyId, k.sealKey, 2)).toMatchObject({ status: "stored" });
    expect((await ok(bring(body))).copies.map((x: Json) => x.status)).toEqual(["stale", "stored"]);
    expect((await listed(c.id, k.passkeyId)).files).toMatchObject([{ root: "one", version: 2, next: 1, replaces: 0 }]);
    expect((await ok(bring({ ...body, sealKey: newKey() }))).copies.map((x: Json) => x.status)).toEqual(["stale", "no_key"]);
    expect((await ok(bring(bringBody(c, k.passkeyId, [{ ...file("never"), version: 1, next: 1, replaces: 0 }])))).copies).toMatchObject([{ status: "stale", version: 0 }]);
    for (const more of [{ copies: [] }, { copies: Array(DEFAULTS.valueCopiesPerRequestMax + 1).fill(body.copies[0]) }, { copies: [null] }, { copies: [{ ...body.copies[0], sealed: "x" }] }]) {
      await fails(bring({ ...body, ...more }), 422, "invalid_request");
    }
  });

  it("nothing leaves for a computer that waits, is apart, or has no yes", async () => {
    const { k, c } = await ready(AWAY);
    await open();
    const nothing = async (why: string) => {
      expect((await listed(c.id, k.passkeyId)).files, why).toEqual([]);
      const body = bringBody(c, k.passkeyId, [{ ...file("one"), version: 1, next: 1, replaces: 0 }]);
      expect((await ok(bring(body))).copies.map((x: Json) => x.status), why).toEqual(["no_key"]);
      expect(await computer(c.id), why).not.toHaveProperty("openable");
    };
    await nothing("it waits");
    await ok(call("POST", "/v1/values/hold/end", first, { deviceId: c.id }), 204);
    expect((await listed(c.id, k.passkeyId)).files).toHaveLength(2);
    await device(c.token, "laptop", { sealKey: c.key, valuesApart: "shared" }, HOME);
    await nothing("apart");
    await device(c.token, "laptop", { sealKey: c.key }, HOME);
    await ok(call("DELETE", `/v1/values/yes/${(await computer(c.id)).yes.yesId}`, { cookie: web.cookie }), 204);
    await nothing("after Stop");
  });

  it("only the web session whose touch opened that key reads the copies, and only while it is fresh", async () => {
    const { k, c } = await ready();
    const phone = await addPasskey(web, "Phone");
    await stepUp(phone);
    await open();
    await fails(copies({ cookie: phone.cookie }, c.id, k.passkeyId), 403, "step_up_required");
    await fails(copies({ cookie: web.cookie }, c.id, phone.passkeyId), 403, "step_up_required");
    for (const who of [first, c, { token: dep.admin.token }]) {
      await fails(copies(who, c.id, k.passkeyId), 403, "forbidden");
      await fails(bring(bringBody(c, k.passkeyId, []), who), 403, "forbidden");
    }
    await fails(copies({}, c.id, k.passkeyId), 401, "unauthorized");
    await fails(copies({ cookie: web.cookie }, "dev_01m9zkxhfgt1v2w3x4y5z6a7b8", k.passkeyId), 404, "not_found");
    clock.t += DEFAULTS.stepUpMaxAgeMs;
    await ok(copies({ cookie: web.cookie }, c.id, k.passkeyId));
    clock.t += 1;
    await stepUp(web); // a fresh touch that opened nothing
    await fails(copies({ cookie: web.cookie }, c.id, k.passkeyId), 403, "step_up_required");
  });

  it("another passkey than the one that was asked does not open it", async () => {
    await ready();
    const phone = await addPasskey(web, "Phone");
    const o = await ok(login(phone, { openOwnerKey: true }));
    expect(o.optionsJSON.allowCredentials.map((x: Json) => x.id), "the oldest that has a key").toEqual([web.auth.id]);
    await fails(verify(phone, o), 401, "unauthorized");
  });

  it("the one touch of a join, or of a yes for a computer, opens it too, and no other yes does", async () => {
    const { k, c } = await ready();
    const mac = await new NewComputer("Third", { ip: "192.0.2.51", cf: HOME }, { sealKey: newKey() }).asks({ door: await openDoor(web) });
    const j = await ok(typed(web, mac.id, mac.number));
    expect(j.ownerKey).toMatchObject({ do: "open", wrapped: WRAPPED });
    await ok(verify(web, j, {}, `/v1/join-requests/${mac.id}/yes`));
    const { device: d, token } = await mac.comesIn();
    expect((await listed(d.deviceId, k.passkeyId)).files, "before its first hello nobody knows whether it may take them").toEqual([]);
    await device(token, "laptop", { sealKey: d.sealKey }, HOME);
    expect((await listed(d.deviceId, k.passkeyId)).files).toHaveLength(2);

    clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
    const y = await ok(call("POST", "/v1/values/yes/options", { cookie: web.cookie }, { project: null, deviceId: c.id }));
    expect(y.ownerKey).toMatchObject({ do: "open" });
    await ok(verify(web, y, {}, "/v1/values/yes"), 201);
    expect((await listed(c.id, k.passkeyId)).files).toHaveLength(2);
    expect(await ok(login(web, { ownerYes: true }))).not.toHaveProperty("ownerKey");
    const old = await new NewComputer("Old", { ip: "192.0.2.52" }).asks({ door: await openDoor(web) });
    expect(await ok(typed(web, old.id, old.number)), "it takes no values").not.toHaveProperty("ownerKey");
  });
});

describe("what ends one (§11.5)", () => {
  const left = () => inApp((app) => [app.db.all("SELECT * FROM value_owner_key").length, app.db.all("SELECT * FROM value_copy").length]);

  it("its passkey's deletion takes the key and its copies, and the other passkey's stay", async () => {
    const phone = await addPasskey(web, "Phone");
    const [a, b] = [await make(), await make(phone)];
    for (const k of [a, b]) await send(file("one"), k.passkeyId, k.sealKey);
    expect(await left()).toEqual([2, 2]);
    await stepUp(web);
    await ok(call("DELETE", `/v1/passkeys/${phone.passkeyId}`, { cookie: web.cookie }), 204);
    expect(await left()).toEqual([1, 1]);
    expect((await view()).ownerKeys.map((k: Json) => k.passkeyId)).toEqual([a.passkeyId]);
    expect(await send(file("two"), b.passkeyId, b.sealKey)).toMatchObject({ status: "no_key" });
  });

  it("a recovery takes all of them, also while the switch is off", async () => {
    const k = await make();
    await send(file("one"), k.passkeyId, k.sealKey);
    await turn(0);
    await inApp((app) => app.db.setMeta("bootstrap_used", []));
    await ok(call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, { recover: true, laptop: { name: "New", appVersion: "0.2.0", os: "darwin", arch: "arm64" } }), 201);
    expect(await left()).toEqual([0, 0]);
  });
});
