// Who may stop and start an own server, and the start key that a laptop puts after the owner's yes (auth.md §12, power.md
// §8.6, §10, §14), on the whole router with real sockets.
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import awsKey from "../../contracts/examples/power/StartKeyRequest.aws.json";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { Env } from "../src/env.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { call, fails, ok, type Json, type Who } from "./helpers/client.ts";
import { strange, withApp, World, type Live } from "./helpers/power.ts";

let w: World;
beforeEach(async () => {
  w = await World.make();
});
afterEach(() => w.end());

const admin = (): Who => ({ token: w.dep.admin.token });
const mine = (): Who => ({ token: w.dep.laptop.token });
const machine = (): Who => ({ token: w.token });
const second = async (): Promise<{ token: string; id: string }> => {
  const r = await ok(call("POST", "/v1/devices", admin(), { kind: "laptop", name: "Second laptop" }), 201);
  return { token: r.token, id: r.device.deviceId };
};
const other = async (): Promise<Who> => ({ token: (await second()).token });
const none = async (): Promise<Who> => ({});
const appPassword = async (): Promise<Who> => {
  const { username, password, appPassword: p, token } = await ok(call("POST", "/v1/app-passwords", admin(), { name: "Finder", spaces: null }), 201);
  return { basic: `${username ?? "lunafold"}:${password ?? p ?? token}` };
};
const noHeader = async (): Promise<Who> => ({ cookie: w.web.cookie, csrf: false });
const elsewhere = async (): Promise<Who> => ({ cookie: w.web.cookie, origin: "https://evil.example" });
type Caller = () => Promise<Who>;
const page: Caller = async () => w.owner();
const unlocked: Caller = async () => (await w.unlock(), w.owner());

/** What every route answers to every caller: 202, or the status and code of the refusal. */
const ROUTES: Record<string, [string, Caller, number, string?][]> = {
  stop: [
    ["nobody", none, 401, "unauthorized"],
    ["an app password", appPassword, 401, "unauthorized"],
    ["the server itself", async () => machine(), 403, "forbidden"],
    ["a page without its header", noHeader, 403, "csrf_required"],
    ["another site", elsewhere, 403, "origin_mismatch"],
    ["a laptop that has not adopted it", other, 409, "invalid_state"],
    ["a laptop that has", async () => mine(), 202],
    ["a page", page, 202],
    ["an admin's token", async () => admin(), 202],
  ],
  start: [
    ["nobody", none, 401, "unauthorized"],
    ["an app password", appPassword, 401, "unauthorized"],
    ["the server itself", async () => machine(), 403, "forbidden"],
    ["a page without its header", noHeader, 403, "csrf_required"],
    ["another site", elsewhere, 403, "origin_mismatch"],
    ["a page without the unlock", page, 403, "step_up_required"],
    ["a laptop that has not adopted it", other, 409, "invalid_state"],
    ["a laptop that has", async () => mine(), 202],
    ["a page with the unlock", unlocked, 202],
    ["an admin's token", async () => admin(), 202],
  ],
  restart: [
    ["nobody", none, 401, "unauthorized"],
    ["an app password", appPassword, 401, "unauthorized"],
    ["the server itself", async () => machine(), 403, "forbidden"],
    ["a page without its header", noHeader, 403, "csrf_required"],
    ["another site", elsewhere, 403, "origin_mismatch"],
    ["a laptop that has adopted it", async () => mine(), 403, "forbidden"],
    ["a page", page, 202],
    ["an admin's token", async () => admin(), 202],
  ],
  "start-key": [
    ["nobody", none, 401, "unauthorized"],
    ["an app password", appPassword, 401, "unauthorized"],
    ["the server itself", async () => machine(), 403, "forbidden"],
    ["a page without its header", noHeader, 403, "csrf_required"],
    ["another site", elsewhere, 403, "origin_mismatch"],
    ["a laptop that has adopted it", async () => mine(), 403, "forbidden"],
    ["a page without the unlock", page, 403, "step_up_required"],
    ["a page with the unlock", unlocked, 202],
    ["an admin's token", async () => admin(), 202],
  ],
};

describe("every caller on every route", () => {
  for (const [route, callers] of Object.entries(ROUTES)) {
    it(route, { timeout: 120_000 }, async () => {
      for (const [name, caller, status, code] of callers) {
        await w.end();
        w = await World.make();
        const s = await w.server("a", w.aws());
        const l = await w.laptop([w.adopts(w.aws())]);
        if (route === "start") await w.stops(s);
        const before = await w.record();
        for (const p of [s, l]) p.peer.messages.splice(0);
        const answer = await w.tap(route, {}, await caller());
        expect([answer.status, status === 202 ? undefined : (await answer.clone().json() as Json).error.code], `${name}: ${await answer.text()}`).toEqual([status, code]);
        // A refusal is before everything: no record changes, and nobody hears of it.
        if (status !== 202) {
          expect(await w.record(), name).toBe(before);
          expect([...w.orders(l.peer), ...(s.peer.closed === null ? w.orders(s.peer) : [])], name).toEqual([]);
        } else expect(await w.record(), name).not.toBe(before);
      }
    });
  }

  it("the older two routes: a page and an admin only, and the start needs the unlock", async () => {
    await w.stops(await w.server().then(async (s) => (await w.laptop(), s)));
    for (const what of ["start", "stop"]) {
      await fails(w.post(`/v1/machine/${what}`, {}, {}), 401, "unauthorized");
      await fails(w.post(`/v1/machine/${what}`, {}, mine()), 403, "forbidden");
      await fails(w.post(`/v1/machine/${what}`, {}, machine()), 403, "forbidden");
    }
    await fails(w.post("/v1/machine/start"), 403, "step_up_required");
    await ok(w.post("/v1/machine/start", {}, admin()), 202);
  });

  it("an id that is not the server's is not found, whoever asks", async () => {
    await w.server();
    await w.laptop();
    await w.unlock();
    for (const id of [w.dep.laptop.device.deviceId, "dev_01m3f0e8y8fyaaajtar921sh8d", "x"]) {
      for (const what of ["stop", "start", "restart", "start-key"]) await fails(w.post(`/v1/machines/${id}/${what}`), 404, "not_found");
    }
  });
});

describe("what a socket may say", () => {
  it("a server says nothing for a laptop, a laptop nothing for a server, and a wrong word is refused", async () => {
    const s = await w.server();
    const l = await w.laptop();
    await ok(w.tap("stop"), 202);
    const { orderId } = await w.off(s, "save");
    const before = await w.record();
    const state = { orderId, step: "save", state: "saved" };
    const result = { orderId, result: { machineId: w.id, action: "stop", class: "ok", state: "stopped", message: "", at: 1 } };
    expect(await l.peer.request({ type: "device.poweroff_state", state })).toMatchObject({ type: "error", code: "forbidden" });
    expect(await s.peer.request({ type: "machine.power_result", result })).toMatchObject({ type: "error", code: "forbidden" });
    expect(await s.peer.request({ type: "machine.key_result", result: { orderId, machineId: w.id, action: "make", class: "ok", message: "" } })).toMatchObject({ type: "error", code: "forbidden" });
    expect(await s.peer.request({ type: "device.poweroff_state", state: { ...state, orderId: "pwr_x" } })).toMatchObject({ type: "error", code: "invalid_message" });
    expect(await l.peer.request({ type: "machine.power_result", result: { ...result, result: {} } })).toMatchObject({ type: "error", code: "invalid_message" });
    // Right in form, and nobody asked for it.
    expect((await l.peer.request({ type: "machine.power_result", result })).type).toBe("ack");
    expect((await w.offState(s, strange(), "save", "saved")).type).toBe("ack");
    expect(await w.record()).toBe(before);
  });

  it("a laptop hears of the server and its plan, again when that changes, and of a new name", async () => {
    const l = await w.laptop();
    expect((await l.peer.next("machine.plans")).servers).toEqual([]);
    l.peer.messages.splice(0);
    const s = await w.server();
    expect((await l.peer.next("machine.plans")).servers).toEqual([{ name: "cloud", plan: w.hetzner().plan }]);
    await w.says(s, { power: w.hetzner() });
    expect(l.peer.messages).toEqual([]);
    await w.says(s, { power: w.aws() });
    expect((await l.peer.next("machine.plans")).servers).toMatchObject([{ plan: { provider: "aws" } }]);
    await ok(call("PATCH", `/v1/devices/${w.id}`, w.owner(), { name: "gpu-box" }));
    expect((await l.peer.next("machine.plans")).servers).toMatchObject([{ name: "gpu-box" }]);
  });
});

describe("the start key of the owner's yes", () => {
  const path = () => `/v1/devices/${w.id}/start-key`;
  const put = (orderId: unknown, who: Who = mine(), more: Json = {}) => call("PUT", path(), who, { ...awsKey, ...(orderId === undefined ? {} : { orderId }), ...more });
  const added = async () => (await w.warnings("security_event")).filter((x) => x.details.event === "start_key_added").length;
  const makes = async (l: Live) => (await l.peer.next("machine.key")).order;
  const says = (l: Live, order: Json, cls: string, message = "") => l.peer.request({ type: "machine.key_result", result: { orderId: order.orderId, machineId: w.id, action: order.action, class: cls, message } });
  let l: Live;
  let s: Live;
  beforeEach(async () => {
    s = await w.server("a", w.aws());
    l = await w.laptop([w.adopts(w.aws())]);
  });
  /** He says yes, and the laptop makes the key and puts it. */
  async function yes(): Promise<string> {
    await w.unlock();
    await ok(w.tap("start-key"), 202);
    const order = await makes(l);
    expect(order).toMatchObject({ action: "make", machineId: w.id, planHash: w.aws().planHash, notAfter: expect.any(Number) });
    await ok(put(order.orderId));
    await says(l, order, "ok");
    return order.orderId;
  }

  it("only the laptop that was asked puts it, once, for this server, and he is told", async () => {
    expect(await w.power()).toMatchObject({ key: "none", keyOffer: true });
    await fails(put(strange()), 403, "forbidden");
    await fails(put(undefined), 403, "forbidden");
    await w.unlock();
    await ok(w.tap("start-key"), 202);
    await ok(w.tap("start-key"), 202);
    const { orderId } = await makes(l);
    expect(w.orders(l.peer)).toEqual([]);
    expect((await w.power()).keyOffer).toBeUndefined();
    const two = await second();
    await w.laptop([w.adopts(w.aws())], two.token);
    await fails(put(orderId, { token: two.token }), 403, "forbidden");
    await fails(put(orderId, machine()), 403, "forbidden");
    await fails(put(orderId, w.owner()), 403, "forbidden");
    await fails(put(strange()), 403, "forbidden");
    await fails(put(undefined), 403, "forbidden");
    await fails(put(orderId, mine(), { id: "i-0fedcba9876543210" }), 403, "forbidden");
    expect(w.cloud.calls).toEqual([]);
    expect(await added()).toBe(0);
    const answer = await ok(put(orderId));
    expect(answer).toMatchObject({ state: "ready" });
    expect(JSON.stringify(answer)).not.toContain(awsKey.secret);
    expect(await added()).toBe(1);
    await fails(put(orderId), 403, "forbidden");
    await says(l, { orderId, action: "make" }, "ok");
    await fails(put(orderId), 403, "forbidden");
    expect(await w.power()).toMatchObject({ key: "ready" });
  });

  it("not after his ten minutes, and not for another plan than he saw", async () => {
    await w.unlock();
    await ok(w.tap("start-key"), 202);
    const first = await makes(l);
    await w.pass(DEFAULTS.startKeyTapMs);
    await fails(put(first.orderId), 403, "forbidden");
    expect(await w.power()).toMatchObject({ keyOffer: true, keyError: { class: "timeout" } });
    await w.unlock();
    await ok(w.tap("start-key"), 202);
    const next = await makes(l);
    await w.says(s, { power: w.aws({ planHash: "f".repeat(64) }) });
    await fails(put(next.orderId), 403, "forbidden");
    expect(w.cloud.calls).toEqual([]);
    expect(await added()).toBe(0);
  });

  it("stops and starts the server with every computer off, and nobody else's token opens it", async () => {
    await yes();
    await w.cut(l);
    await w.stops(s);
    w.cloud.aws.state = "stopped";
    expect(await w.power()).toMatchObject({ state: "off", by: ["key"], can: { start: true } });
    // The laptop's own token works for the laptop alone.
    await fails(w.tap("start", {}, mine()), 409, "invalid_state");
    await w.unlock();
    await ok(w.tap("start"), 202);
    await expect.poll(() => w.cloud.calls.filter((c) => c.includes("Action=StartInstances") && !c.includes("DryRun")).length, { timeout: 20_000 }).toBe(1);
    await w.server("b", w.aws());
    expect((await w.power()).state).toBe("on");
  });

  it("removed on the page, it is deleted at the provider by the laptop", async () => {
    await yes();
    await fails(call("DELETE", path(), mine()), 403, "forbidden");
    await w.unlock();
    await ok(call("DELETE", path(), w.owner()), 204);
    const order = await makes(l);
    expect(order).toMatchObject({ action: "remove", planHash: w.aws().planHash });
    expect(await w.power()).toMatchObject({ key: "none" });
    await says(l, order, "ok");
    expect(await withApp((app) => JSON.parse(app.db.one<{ data: string }>("SELECT data FROM power WHERE id = ?", w.id)!.data).key)).toBeUndefined();
  });

  it("a key that AWS refuses is checked at once, and he is offered a new one when a laptop wakes", async () => {
    await yes();
    await w.pass(DEFAULTS.startKeySettleMs);
    await w.cut(l);
    await w.stops(s);
    w.cloud.aws.key = { ...w.cloud.aws.key, keyId: "AKIAI44QH8DHBEXAMPLE" };
    await w.unlock();
    await ok(w.tap("start"), 202);
    await expect.poll(async () => (await w.power()).state, { timeout: 20_000 }).toBe("not_started");
    // The second look, `startKeyRetryMs` after the first one, settles it.
    await expect.poll(async () => (await w.pass(5000), (await w.power()).key), { timeout: 20_000 }).toBe("failed");
    expect(await w.warnings("start_key_failed")).toHaveLength(1);
    await w.laptop([w.adopts(w.aws())]);
    expect(await w.power()).toMatchObject({ key: "failed", keyOffer: true });
  });

  it("a removal while the laptop makes the key wins", async () => {
    await w.unlock();
    await ok(w.tap("start-key"), 202);
    const { orderId } = await makes(l);
    await ok(call("DELETE", path(), w.owner()), 204);
    await fails(put(orderId), 403, "forbidden");
    expect(await w.power()).toMatchObject({ key: "none" });
    expect(await added()).toBe(0);
  });

  it("the server's own token never reads the provider's words, which can name his account", async () => {
    const words = "User: arn:aws:iam::123456789012:user/him is not authorized to perform: iam:CreateUser";
    await w.unlock();
    await ok(w.tap("start-key"), 202);
    await says(l, await makes(l), "not_allowed", words);
    for (const where of ["/v1/machine", "/v1/status"]) {
      const seen = async (who: Who) => JSON.stringify(await ok(call("GET", where, who)));
      expect(await seen(w.owner())).toContain(words);
      expect(await seen(machine())).not.toContain("arn:aws");
    }
  });

  /** The ways in which the router forgets a key without a word of the laptop. */
  const FORGETS: Record<string, () => Promise<unknown>> = {
    "the server is removed": async () => (await w.unlock(), ok(call("DELETE", `/v1/devices/${w.id}`, w.owner()), 204)),
    "the server enrolls again": async () => w.enroll((await ok(w.post("/v1/enrollment-codes", { kind: "machine", name: "box" }, admin()), 201)).code),
    "the owner recovers": async () => {
      const token = "lfb_" + "test-recovery-token-".padEnd(43, "0");
      const hash = await sha256Hex(token);
      await withApp((app) => void ((app as unknown as { env: Env }).env = { ...app.env, LUNAFOLD_BOOTSTRAP_SHA256: hash } as Env));
      const r = await ok(w.post("/v1/bootstrap", { recover: true, laptop: { name: "New Mac", appVersion: "0.1.0", os: "darwin", arch: "arm64" } }, { token }), 201);
      w.dep.laptop.token = r.laptop.token;
    },
  };
  for (const [what, forget] of Object.entries({ ...FORGETS, "he removes the key": async () => (await w.unlock(), ok(call("DELETE", path(), w.owner()), 204)) })) {
    it(`knows whose key it was when ${what} after a boot without a plan`, async () => {
      await yes();
      await w.says(s, { power: { provider: "aws", noPlan: "ids", restart: true } });
      await w.cut(l);
      const id = w.id;
      await forget();
      expect(JSON.parse((await w.record(id))!).key).toEqual({ mark: w.aws().planHash });
    });
  }
  for (const [what, forget] of Object.entries(FORGETS)) {
    it(`leaves a mark when ${what}, and the next laptop deletes the key`, async () => {
      await yes();
      await w.cut(l);
      const id = w.id;
      await forget();
      expect(JSON.parse((await w.record(id))!)).toEqual({ key: { mark: w.aws().planHash } });
      const next = await w.laptop([{ machineId: id, planHash: w.aws().planHash }]);
      const order = await makes(next);
      expect(order).toMatchObject({ action: "remove", machineId: id });
      expect(next.peer.messages.filter((m) => m.type === "machine.plans" && m.removed !== undefined)).toEqual([]);
      await next.peer.request({ type: "machine.key_result", result: { orderId: order.orderId, machineId: id, action: "remove", class: "ok", message: "" } });
      expect(await w.record(id)).toBeNull();
      // Only now the laptop may forget a server that the owner removed.
      const told = next.peer.messages.filter((m) => m.type === "machine.plans" && m.removed !== undefined).map((m) => m.removed);
      expect(told).toEqual(what === "the server is removed" ? [[id]] : []);
    });
  }
});
