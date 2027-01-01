// A computer joins with keys (trust.md §4.2, §15): the hub as a letter box. It keeps the first text of each step, hands all
// of them to both sides, takes them in their order only, and says "in" for a signed list alone. No token comes out of here.
import { reset } from "cloudflare:test";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS, joinedDeviceId, type MachineList, type Signed } from "../../contracts/ts/src/index.ts";
import { setClock } from "../src/lib/clock.ts";
import { base64url, randomBytes, sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, ok, webLogin, type Deployment, type Json } from "./helpers/client.ts";
import { JOINS, proveAccount, setSecret } from "./helpers/join.ts";
import { inApp } from "./helpers/push.ts";

const TTL = DEFAULTS.joinRequestTtlMs;
const clock = { t: 0 };
const b64 = (n: number): string => base64url(randomBytes(n));
let dep: Deployment;

/** Stands in for lists.ts: what the hub holds, and what somebody put. */
interface Fake {
  list: MachineList | null;
  put: { n: number; signed: Signed }[];
}
const machine = (id: string, name: string, day = b64(32)): MachineList["machines"][number] => ({ id, name, kind: "computer", since: 1, day, seal: b64(65), values: { all: true } });
const setList = (list: MachineList | null): Promise<void> =>
  inApp((app) => {
    const fake: Fake = { list, put: [] };
    const door = {
      fake,
      reset: () => undefined,
      newest: () => fake.list,
      after: (n: number) => ({ lists: (fake.list?.n ?? 0) > n ? [signed(JSON.stringify(fake.list))] : [] }),
      put: async (n: number, s: Signed) => void fake.put.push({ n, signed: s }),
    };
    Object.assign(app, { lists: door });
  });
const puts = (): Promise<Fake["put"]> => inApp((app) => (app as unknown as { lists: { fake: Fake } }).lists.fake.put);
const listWith = (...more: MachineList["machines"]): MachineList => ({ n: 1 + more.length, at: 1, spaces: [], recovery: { sign: "", seal: "" }, machines: [machine(dep.laptop.device.deviceId, "Test MacBook"), ...more] });
const signed = (text: string, how: Partial<Signed> = {}): Signed => ({ format: 1, key: 0, by: "dev_x", list: 1, with: "day", text, sig: b64(64), ...how });

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000;
  setClock(() => clock.t);
  dep = await bootstrap("none");
  await setSecret(undefined);
  await setList(listWith());
});
afterAll(() => setClock(null));

class Pc {
  claim = b64(32);
  id = "";
  day = b64(32);
  opened: Json;
  readonly commit: Json;
  constructor(readonly name = "My-PC") {
    this.commit = { name, day: this.day, seal: b64(65), commit: "ab".repeat(32) };
  }
  async tries(proof: string, more: Json = {}): Promise<Response> {
    return call("POST", JOINS, { ip: "192.0.2.9" }, { os: "windows", arch: "amd64", appVersion: "0.2.0", claimSha256: await sha256Hex(this.claim), accountProof: proof, ...more });
  }
  async asks(): Promise<this> {
    this.opened = await ok(this.tries(await proveAccount(clock.t)), 201);
    this.id = this.opened.requestId;
    return this;
  }
  call(method: string, path: string, body?: unknown, claim = this.claim): Promise<Response> {
    return call(method, `${JOINS}/${this.id}${path}`, { ip: "192.0.2.9" }, body, { "Lunafold-Claim": claim });
  }
  step(step: string, body: Json): Promise<Response> {
    return this.call("PUT", `/steps/${step}`, body);
  }
}
const theirs = (method: string, path: string, body?: unknown, token = dep.laptop.token): Promise<Response> => call(method, `${JOINS}${path}`, { token }, body);

/** A page that signed in before there was a list: with one an admin token opens none (auth.md §13.2). */
const pageOfBefore = async (): Promise<{ cookie: string }> => {
  await setList(null);
  const web = await webLogin(dep.admin.token);
  await setList(listWith());
  return web;
};

/** What a computer reads in the status. */
const waits = async (): Promise<Json[]> => (await ok(call("GET", "/v1/status", { token: dep.laptop.token }))).joins ?? [];

describe("the steps", () => {
  it("goes the whole way, tells the computers, and says in for a list alone", async () => {
    const { peer } = await device(dep.laptop.token, "laptop");
    const pc = await new Pc().asks();
    expect(pc.opened).toEqual({ requestId: pc.id, host: expect.any(String), expiresAt: clock.t + TTL, deploymentId: dep.deploymentId, deviceId: joinedDeviceId(pc.id) });
    expect(await waits()).toEqual([]); // nothing to look at before its keys are bound
    await ok(pc.step("commit", pc.commit), 204);
    await peer.wait((m) => m.type === "joins.changed", "the word that somebody asks");
    expect(await waits()).toEqual([{ requestId: pc.id, via: "account", state: "asks", name: "My-PC", os: "windows", arch: "amd64", createdAt: clock.t, expiresAt: clock.t + TTL }]);

    const answer = { list: signed("{}"), nonce: b64(32) };
    await ok(theirs("PUT", `/${pc.id}/steps/answer`, answer), 204);
    await ok(pc.step("open", { nonce: b64(32) }), 204);
    const ready = { ready: signed("{}", { by: pc.id, list: 0 }) };
    await ok(pc.step("ready", ready), 204);
    const both = [await ok(pc.call("GET", "")), await ok(theirs("GET", `/${pc.id}`))];
    expect(both[0]).toEqual(both[1]);
    expect(both[0]).toMatchObject({ state: "asks", on: ["Test MacBook"], icon: ["Test MacBook"], steps: { commit: pc.commit, answer, ready } });

    // Another machine under this id is not this one.
    await setList(listWith(machine(joinedDeviceId(pc.id), "My-PC")));
    expect((await ok(pc.call("GET", ""))).state).toBe("asks");
    await setList(listWith(machine(joinedDeviceId(pc.id), "My-PC", pc.day)));
    expect(await ok(pc.call("GET", ""))).toMatchObject({ state: "in", place: null, madeOn: "Test MacBook", space: { spaceId: dep.space.spaceId } });
    expect(await waits()).toEqual([]);
  });

  it("names every computer that is on, also while the hub's own restart has cut their lines", async () => {
    // Setup puts a secret of the hub in just before it asks, and that restarts the hub: the first computer that is back is
    // not the only one that is on, or it would answer by itself (§15.3).
    const { peer } = await device(dep.laptop.token, "laptop");
    const pc = await new Pc().asks();
    const on = async (): Promise<string[]> => (await ok(pc.call("GET", ""))).on;
    const closedAt = (at?: null): Promise<number | null> =>
      inApp((app) => {
        const d = app.devices.get(dep.laptop.device.deviceId)!;
        if (at !== undefined) app.devices.save(Object.assign(d, { closedAt: at }));
        return d.closedAt;
      });
    expect(await on()).toEqual(["Test MacBook"]);
    peer.close();
    await vi.waitFor(async () => expect(await closedAt()).not.toBeNull());
    expect(await on(), "one that has just been switched off is asked nothing").toEqual([]);
    await closedAt(null); // the hub itself went away, and heard of no close
    expect(await on()).toEqual(["Test MacBook"]);
  });

  it("gives no token and makes no device, whatever is sent", async () => {
    const pc = await new Pc().asks();
    await ok(pc.step("commit", pc.commit), 204);
    await fails(pc.call("POST", "/device", { claim: pc.claim }), 403, "forbidden"); // auth.md §13.2
    const all = await ok(call("GET", "/v1/devices", { token: dep.laptop.token }));
    expect(all.devices.map((d: Json) => d.name)).toEqual(["Test MacBook"]);
  });

  it("takes them in their order, the first text of each, and only from the side that it belongs to", async () => {
    const pc = await new Pc().asks();
    await fails(pc.step("open", { nonce: b64(32) }), 409, "invalid_state");
    await ok(pc.step("commit", pc.commit), 204);
    await ok(pc.step("commit", pc.commit), 204); // the answer was lost
    await fails(pc.step("commit", { ...pc.commit, day: b64(32) }), 409, "already_resolved");
    await fails(pc.step("open", { nonce: b64(32) }), 409, "invalid_state"); // the nonce stays closed until the other side is bound
    await fails(pc.step("answer", { list: signed("{}"), nonce: b64(32) }), 422, "invalid_request");
    await fails(theirs("PUT", `/${pc.id}/steps/commit`, pc.commit), 422, "invalid_request");
    await ok(theirs("PUT", `/${pc.id}/steps/answer`, { list: signed("{}"), nonce: b64(32) }), 204);
    await fails(theirs("PUT", `/${pc.id}/steps/answer`, { list: signed("{}"), nonce: b64(32) }), 409, "already_resolved");
    await fails(pc.step("ready", { ready: signed("{}") }), 409, "invalid_state");
    await fails(pc.step("commit", { ...pc.commit, name: "Another" }), 409, "already_resolved");
    await fails(pc.step("commit", { ...pc.commit, name: "Say yes to me" }), 422, "invalid_request");
    await fails(pc.step("what", {}), 404, "not_found");
  });

  it("ends with a no of either side, and after its time", async () => {
    for (const side of ["new", "on"]) {
      const pc = await new Pc().asks();
      await ok(pc.step("commit", pc.commit), 204);
      await ok(side === "new" ? pc.step("no", { why: "number" }) : theirs("PUT", `/${pc.id}/steps/no`, { why: "person" }), 204);
      expect(await ok(pc.call("GET", ""))).toMatchObject({ state: "no", steps: { no: { why: side === "new" ? "number" : "person" } } });
      expect(Object.keys((await ok(pc.call("GET", ""))).steps)).toEqual(["no"]);
      await fails(pc.call("GET", "/trust"), 410, "expired");
      expect(await waits()).toEqual([]);
    }
    const late = await new Pc().asks();
    clock.t += TTL;
    expect(await ok(late.call("GET", ""))).toMatchObject({ state: "ended", on: [], icon: [], steps: {} });
    await fails(late.call("GET", "/trust"), 410, "expired");
    await fails(late.step("commit", late.commit), 410, "expired");
  });
});

describe("who may", () => {
  it("shows nothing to a stranger, a server or a page", async () => {
    const pc = await new Pc().asks();
    for (const path of ["", "/trust"]) await fails(pc.call("GET", path, undefined, b64(32)), 401, "code_invalid");
    await fails(pc.call("PUT", "/steps/commit", pc.commit, b64(32)), 401, "code_invalid");
    await fails(call("GET", `${JOINS}/${pc.id}`, { ip: "192.0.2.10" }), 401, "code_invalid");
    const web = await pageOfBefore();
    await fails(call("GET", `${JOINS}/${pc.id}/trust`, { cookie: web.cookie }), 403, "forbidden");
  });

  it("takes a proof once, and the same computer gets its request again", async () => {
    const pc = new Pc();
    const proof = await proveAccount(clock.t);
    const first = await ok(pc.tries(proof), 201);
    expect(await ok(pc.tries(proof), 201)).toEqual(first);
    await fails(new Pc("Other").tries(proof), 401, "code_invalid");
    await fails(new Pc("Other").tries(await proveAccount(clock.t, false)), 401, "code_invalid");
  });

  it("says when there is no list to join, and lets the proof count again then", async () => {
    await setList(null);
    const pc = new Pc();
    const proof = await proveAccount(clock.t);
    expect((await fails(pc.tries(proof), 409, "invalid_state")).details).toEqual({ state: "no_list" });
    await setList(listWith());
    await ok(pc.tries(proof), 201);
  });

  it("a passkey of the page lets nobody in once there is a list", async () => {
    const web = await pageOfBefore();
    expect((await ok(call("GET", "/v1/status", { cookie: web.cookie }))).connects).not.toContain("computer");
    const old = { name: "Old", numberSha256: "cd".repeat(32) };
    expect((await fails(new Pc().tries(await proveAccount(clock.t), old), 409, "invalid_state")).details).toEqual({ state: "update" });
    await setList(null);
    expect((await ok(call("GET", "/v1/status", { cookie: web.cookie }))).connects).toContain("computer");
  });

  it("holds few at once", async () => {
    for (let i = 0; i < DEFAULTS.joinRequestsOpenMax; i++) await new Pc(`Pc-${i}`).asks();
    await fails(new Pc("One-more").tries(await proveAccount(clock.t)), 429, "rate_limited");
  });
});

describe("the recovery code", () => {
  it("reads the lists with its claim, and puts one that the code signed, and no other", async () => {
    const pc = await new Pc().asks();
    expect((await ok(pc.call("GET", "/trust?after=0"))).lists).toHaveLength(1);
    expect((await ok(pc.call("GET", "/trust?after=1"))).lists).toEqual([]);
    for (const how of ["day", "yes"] as const) await fails(pc.call("PUT", "/trust/2", signed("{}", { with: how })), 403, "forbidden");
    expect(await puts()).toEqual([]);
    const good = signed("{}", { with: "recovery", by: "recovery" });
    await ok(pc.call("PUT", "/trust/2", good), 204);
    expect(await puts()).toEqual([{ n: 2, signed: good }]);
  });
});
