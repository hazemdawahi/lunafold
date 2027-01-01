// Several servers of the owner's own in one hub (D-614 to D-619): each has its own code, name, state, set-up, warning, stop
// and start, and nothing that one of them does or suffers touches another. Real routes and sockets under a fake clock, for
// a hub that was made with a server and for one that was made without. adds.test.ts has the rules of an add by itself.
import { runInDurableObject } from "cloudflare:test";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS, type MachineStatus } from "../../contracts/ts/src/index.ts";
import { ownServers, sendPlans } from "../src/control/power/host.ts";
import { base64url, randomBytes, sha256Hex } from "../src/lib/crypto.ts";
import { call, connect, device, fails, instanceId, ok, type Json, type Peer, type Who } from "./helpers/client.ts";
import { boot, evict, soon, stub, withApp, World, type Live } from "./helpers/power.ts";
import { asRelease, setVars } from "./helpers/release-hub.ts";
import { expectFits } from "./helpers/schema.ts";

const MIN = 60_000;
const INFO = { appVersion: "0.2.0", os: "linux", arch: "amd64" };
const newClaim = () => base64url(randomBytes(32));
/** A server of the hub, connected or not. */
type Server = { id: string; token: string };

let w: World;
let ips = 0;
const admin = (): Who => ({ token: w.dep.admin.token });
const laptop = (): Who => ({ token: w.dep.laptop.token });
const status = (who: Who = w.owner()): Promise<Json> => ok(call("GET", "/v1/status", who));
const names = async (): Promise<string[]> => (await status()).devices.filter((d: Json) => d.kind === "machine").map((d: Json) => d.name);
const machines = async (): Promise<MachineStatus[]> => (await status()).machines ?? [];
const states = async () => (await machines()).map((m) => m.state);
const works = async (token: string) => (await call("GET", "/v1/status", { token, ip: "198.51.100.251" })).ok;
const code = (who: Who, body: Json) => call("POST", "/v1/enrollment-codes", who, { kind: "machine", ...body });
const ssh = (name: string, address = `root@${name}`): Json => ({ for: "new", via: "ssh", name, address, wholeFolder: true });
/** From an address of its own, so that no failure counts in another step. */
const enroll = (c: string, claim?: string) => call("POST", "/v1/enroll", { ip: `198.51.100.${++ips % 250}` }, { code: c, ...INFO, claim });
const remove = (s: Server) => ok(call("DELETE", `/v1/devices/${s.id}`, admin()), 204);

/** A server that this computer adds; it has not said hello yet. */
async function added(name: string): Promise<Server> {
  const made = await ok(code(laptop(), ssh(name)), 201);
  const r = await ok(enroll(made.code, newClaim()), 201);
  w.clock.t += 1000;
  return { id: r.device.deviceId, token: r.token };
}
/** What the helpers of `w` do from now on, they do for this server. */
const about = (s: Server): World => Object.assign(w, { id: s.id, token: s.token });
/** It connects and says what it can do; each of its systems has a letter. */
const on = (s: Server, system: string, extra: Json = {}): Promise<Live> => about(s).server(system, w.hetzner(), extra);
/** The one that the hub got when it was set up, with the name "cloud". */
const first = (): Server => ({ id: w.id, token: w.token });
/** The owner's laptop, which can switch these servers on. */
const adopts = (...servers: Server[]): Promise<Live> => w.laptop(servers.map((s) => ({ ...w.adopts(), machineId: s.id })));
const tap = (s: Server, what: string, body: Json = {}, who: Who = w.owner()) => call("POST", `/v1/machines/${s.id}/${what}`, who, body);
/** The rest of a stop that was asked for, on a server where nothing runs. */
async function goesOff(s: Live): Promise<void> {
  const { orderId } = await w.off(s, "save");
  await w.offState(s, orderId, "save", "saved");
  await w.off(s, "off");
  await w.offState(s, orderId, "off", "off");
  await w.cut(s);
}

describe.each(["own", "none"] as const)("a hub with the provider %s", (provider) => {
  let asBefore: () => void;
  beforeEach(async () => {
    asBefore = asRelease((app) => setVars(app, { LUNAFOLD_MACHINE_PROVIDER: provider }));
    w = await World.make();
  });
  afterEach(async () => {
    await w.end();
    asBefore();
  });

  describe("a code", () => {
    it("that was made for none makes a new server, also when another one came in before it was used", async () => {
      await remove(first());
      const early = await ok(code(admin(), { name: "box" }), 201);
      const a = await added("box");
      const live = await on(a, "a");
      const b = await ok(enroll(early.code), 201);
      expect([b.device.name, await names()]).toEqual(["box 2", ["box", "box 2"]]);
      expect([await works(a.token), await works(b.token), live.peer.closed]).toEqual([true, true, null]);
      expect((await machines()).map((m) => m.deviceId)).toEqual([a.id, b.device.deviceId]);
    });

    it("gives the server that it names a new token, and touches no other", async () => {
      const a = first();
      const b = await added("lab");
      const [one, two] = [await on(a, "a"), await on(b, "b")];
      const plans = await withApp((app) => ownServers(app).map((d) => app.orders.view(d.deviceId)?.state));
      expect(plans).toEqual(["on", "on"]);
      for (const wrong of [undefined, w.dep.laptop.device.deviceId, "dev_01m3f0e8y8fyaaajtar921sh8d", "x"]) {
        const e = await fails(code(admin(), { name: "lab", deviceId: wrong }), 422, "invalid_request");
        expect(e.details).toEqual({ field: "deviceId", reason: wrong === undefined ? "required" : "unknown" });
      }
      await fails(code(laptop(), { ...ssh("lab"), deviceId: b.id }), 422, "invalid_request");
      expect([await works(a.token), await works(b.token)]).toEqual([true, true]);

      const made = await ok(code(admin(), { name: "other", deviceId: b.id }), 201);
      // Two that use it at once: one has it.
      const both = await Promise.all([enroll(made.code), enroll(made.code)]);
      expect(both.map((r) => r.status).sort()).toEqual([201, 401]);
      const again = await both.find((r) => r.status === 201)!.json<Json>();
      expect([again.device.deviceId, again.device.name, await names()]).toEqual([b.id, "lab", ["cloud", "lab"]]);
      expect((await two.peer.waitClosed()).code).toBe(4401);
      expect([await works(a.token), await works(b.token), await works(again.token), one.peer.closed]).toEqual([true, false, true, null]);
      // What the hub knew of the other computer went, and all of the first one stayed.
      expect(await withApp((app) => ownServers(app).map((d) => app.orders.view(d.deviceId)?.state ?? null))).toEqual(["on", null]);
    });

    it("says which server it is for: the one that was named, the only one, or none", async () => {
      const forWhom = async (who: Who, body: Json) => {
        const made = await ok(code(who, body), 201);
        expectFits(made, "EnrollmentCodeResponse", "files-api.json");
        return made.deviceId;
      };
      expect(await forWhom(admin(), { name: "box" })).toBe(w.id);
      const b = await added("lab");
      expect([await forWhom(admin(), { name: "box", deviceId: b.id }), await forWhom(laptop(), ssh("gpu"))]).toEqual([b.id, undefined]);
      // Setup saw one server and asks for a code for another one: the one that it saw went, and this one came in meanwhile.
      await remove(first());
      expect(await forWhom(admin(), { name: "box" })).toBe(b.id);
      await remove(b);
      expect(await forWhom(admin(), { name: "box" })).toBeUndefined();
    });

    it("whose server was removed opens nothing", async () => {
      const b = await added("lab");
      const [his, mine] = [await ok(code(admin(), { name: "lab", deviceId: b.id }), 201), await ok(code(admin(), { name: "cloud", deviceId: w.id }), 201)];
      await remove(b);
      await fails(enroll(his.code), 401, "code_invalid");
      expect([await works(w.token), await names()]).toEqual([true, ["cloud"]]);
      expect((await ok(enroll(mine.code), 201)).device.deviceId).toBe(w.id);
    });

    it("of an admin makes no seventeenth server, and is good again once there is room", async () => {
      await remove(first());
      const made = await ok(code(admin(), { name: "box" }), 201);
      await withApp((app) => void Array.from({ length: 16 }, (_, i) => app.devices.create("machine", `off-${i}`, w.clock.t + i, { ...INFO, lastSeenAt: w.clock.t })));
      for (let i = 0; i < 2; i++) expect((await fails(enroll(made.code), 409, "invalid_state")).details).toEqual({ state: "too_many", limit: 16 });
      expect(await status()).toMatchObject({ connects: ["computer"] });
      expect((await machines()).length).toBe(16);
      await remove({ id: (await machines())[0]!.deviceId!, token: "" });
      expect((await ok(enroll(made.code), 201)).device.name).toBe("box");
    });

    it("of a copied server works in a full hub too: with the first one's token it would come in as that one", async () => {
      const a = first();
      const live = await on(a, "a");
      await withApp((app) => void Array.from({ length: 15 }, (_, i) => app.devices.create("machine", `off-${i}`, w.clock.t + i, { ...INFO, lastSeenAt: w.clock.t })));
      // Its disk is a copy of the first one's, on another system (D-403): asked again after a sign of life of that one, it hears so.
      const copy = { role: "machine", instanceId: instanceId(), bootId: boot("c"), ...INFO, capabilities: [], agents: [] };
      const says = async () => (await connect("/v1/ws/device", { token: a.token })).request({ type: "hello", ...copy });
      expect(await says()).toMatchObject({ type: "error", code: "unavailable" });
      w.clock.t += 5000;
      await w.alive(live.peer);
      w.clock.t += 5000;
      const told = await says();
      expect(told.type).toBe("device.copied");
      const its = await ok(enroll(told.enrollmentCode as string), 201);
      expect([its.device.name, its.device.deviceId === a.id, await works(a.token), await works(its.token)]).toEqual(["cloud 2", false, true, true]);
      expect([(await machines()).length, (await status()).connects]).toEqual([17, ["computer"]]);
      expect((await fails(code(laptop(), ssh("lab")), 409, "invalid_state")).details).toEqual({ state: "too_many", limit: 16 });
    });
  });

  it("servers that came in at the same moment keep their order when the hub starts anew", async () => {
    await withApp((app) => void Array.from({ length: 8 }, (_, i) => app.devices.create("machine", `box-${i}`, w.clock.t + 1000, { ...INFO, lastSeenAt: w.clock.t })));
    await remove(first());
    const order = async () => [(await status()).machine.deviceId, ...(await machines()).map((m) => m.deviceId)];
    const before = await order();
    expect(before.length).toBe(9);
    await evict();
    expect(await order()).toEqual(before);
  });

  describe("an add", () => {
    it("and another one at the same moment both come in, also when the hub starts anew in between", async () => {
      const mini = await ok(call("POST", "/v1/devices", admin(), { kind: "laptop", name: "Mac mini" }), 201);
      const makers = [laptop(), { token: mini.token }];
      const made = await Promise.all(["lab", "gpu"].map((name, i) => ok(code(makers[i]!, ssh(name)), 201)));
      await evict();
      const claims = made.map(newClaim);
      const came = await Promise.all(made.map((m, i) => ok(enroll(m.code, claims[i]!), 201)));
      await evict();
      // The hello of the first leaves the other one where it is.
      (await device(came[1]!.token, "machine")).peer.close();
      expect((await status()).adds).toMatchObject([{ name: "lab", state: "waiting", deviceId: came[0]!.device.deviceId }]);
      const again = await ok(enroll(made[0]!.code, claims[0]!), 201);
      expect(again.device.deviceId).toBe(came[0]!.device.deviceId);
      (await device(again.token, "machine")).peer.close();
      expect([(await status()).adds, (await names()).sort()]).toEqual([undefined, ["cloud", "gpu", "lab"]]);
    });

    it("of one server by two computers leaves one server and no row", async () => {
      const mini = await ok(call("POST", "/v1/devices", admin(), { kind: "laptop", name: "Mac mini" }), 201);
      const [mine, his] = await Promise.all([laptop(), { token: mini.token }].map((who) => ok(code(who, ssh("lab")), 201)));
      const claim = newClaim();
      // The second install came right after the first one: the server used both codes, and is known by its claim.
      const one = await ok(enroll(mine!.code, claim), 201);
      const two = await ok(enroll(his!.code, claim), 201);
      expect([await works(one.token), await works(two.token), await names()]).toEqual([false, true, ["cloud", "lab"]]);
      (await device(two.token, "machine")).peer.close();
      expect((await status()).adds).toBeUndefined();
      w.clock.t += 1000;
      // Or only one code was used, and the other computer says that its command ended.
      const [next, other] = await Promise.all([laptop(), { token: mini.token }].map((who) => ok(code(who, ssh("gpu")), 201)));
      (await device((await ok(enroll(next!.code, newClaim()), 201)).token, "machine")).peer.close();
      await ok(call("POST", `/v1/adds/${other!.addId}/stopped`, { token: mini.token }), 204);
      expect([(await status()).adds, await names()]).toEqual([undefined, ["cloud", "lab", "gpu"]]);
    });
  });

  it("no two devices have one name, however they come in", async () => {
    await remove(first());
    const inUse = await ok(call("POST", "/v1/devices", admin(), { kind: "laptop", name: "GPU-Box" }), 201);
    const one = await ok(enroll((await ok(code(admin(), { name: "gpu-box" }), 201)).code), 201);
    expect(one.device.name).toBe("gpu-box 2");
    w.clock.t += 1000;
    const long = "a-server-with-a-name-of-32-chars";
    expect(long.length).toBe(DEFAULTS.deviceNameMaxChars);
    await added(long);
    await added(long.toUpperCase());
    expect(await names()).toEqual(["gpu-box 2", long, "A-SERVER-WITH-A-NAME-OF-32-CHA 2"]);
    expect((await ok(call("POST", "/v1/devices", admin(), { kind: "laptop", name: "gpu-box" }), 201)).device.name).toBe("gpu-box 3");
    const rename = (id: string, name: string) => call("PATCH", `/v1/devices/${id}`, w.owner(), { name });
    expect((await fails(rename(one.device.deviceId, "gpu-BOX"), 409, "already_exists")).details).toEqual({ name: "gpu-BOX" });
    // Its own name in other letters is no other device's, and one that was removed frees its name.
    expect((await ok(rename(one.device.deviceId, "GPU-box 2"))).name).toBe("GPU-box 2");
    await remove({ id: inUse.device.deviceId, token: "" });
    expect((await ok(rename(one.device.deviceId, "gpu-BOX"))).name).toBe("gpu-BOX");
  });

  it("a recovery ends every key, and gives no name of a server to the computer", async () => {
    const b = await added("Mini");
    await on(b, "b");
    const token = "lfb_" + "recovery-".padEnd(43, "0");
    const hash = await sha256Hex(token);
    await withApp((app) => setVars(app, { LUNAFOLD_BOOTSTRAP_SHA256: hash }));
    const rec = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: { name: "mini", appVersion: "0.2.0", os: "darwin", arch: "arm64" } }), 201);
    expect([rec.laptop.device.name, rec.laptop.device.deviceId]).toEqual(["mini 2", w.dep.laptop.device.deviceId]);
    expect([await works(w.token), await works(b.token)]).toEqual([false, false]);
    const his = { token: rec.admin.token };
    await fails(code(his, { name: "Mini" }), 422, "invalid_request");
    const again = await ok(enroll((await ok(code(his, { name: "Mini", deviceId: b.id }), 201)).code), 201);
    expect([again.device.deviceId, again.device.name]).toEqual([b.id, "Mini"]);
    expect((await status(his)).devices.map((d: Json) => d.name).sort()).toEqual(["Mini", "cloud", "mini 2"]);
  });

  it("each has its own state: one off, one that sets itself up, one on", async () => {
    const [a, b, c] = [first(), await added("lab"), await added("gpu")];
    expect(await states()).toEqual(["offline", "offline", "offline"]);
    const one = await on(a, "a");
    await adopts(a, b, c);
    await on(b, "b", { setup: "running" });
    await on(c, "c");
    await ok(tap(a, "stop"), 202);
    await goesOff(one);
    const s = await status();
    expect(s.machines.map((m: Json) => [m.deviceId, m.provider, m.state, m.settingUp, m.power.state])).toEqual([
      [a.id, "own", "stopped", undefined, "off"],
      [b.id, "own", "starting", true, "on"],
      [c.id, "own", "ready", undefined, "on"],
    ]);
    expect(s.machine).toEqual(s.machines[0]);
    for (const m of s.machines) expectFits(m, "MachineStatus", "files-api.json");
    // The oldest one goes while the others are at work.
    await remove(a);
    const left = await status();
    expect([left.machines, left.machine, left.connects]).toEqual([s.machines.slice(1), s.machines[1], s.connects]);
    expect([await works(b.token), await works(c.token)]).toEqual([true, true]);
  });

  it("a page that watches hears each step of a stop of the second one, while the first stays on", async () => {
    const [a, b] = [first(), await added("lab")];
    await on(a, "a");
    const two = await on(b, "b");
    await adopts(a, b);
    const page = await w.page();
    page.messages.splice(0);
    await ok(tap(b, "stop"), 202);
    await goesOff(two);
    const shown = () => page.messages.filter((m) => m.type === "status.changed").map((m) => m.status.machines.map((x: Json) => `${x.power.state} ${x.power.step ?? ""}`.trim()));
    await soon(() => expect(shown().at(-1)?.[1]).toBe("off"));
    expect(new Set(shown().map(([x]) => x))).toEqual(new Set(["on"]));
    const steps = shown().map(([, y]) => y as string);
    expect(steps.filter((s, i) => s !== steps[i - 1])).toEqual(["stopping saving", "stopping going_off", "off"]);
    // Both plans went to the laptop, and a start of the second one is an order for that one.
    await w.unlock();
    await ok(tap(b, "start"), 202);
    await soon(async () => expect((await machines()).map((m) => m.power?.state)).toEqual(["on", "starting"]));
  });

  it("two stop at the same time, each by its own steps, and a removal ends one order alone", async () => {
    const [a, b] = [first(), await added("lab")];
    const [one, two] = [await on(a, "a"), await on(b, "b")];
    const l = await adopts(a, b);
    await Promise.all([ok(tap(a, "stop"), 202), ok(tap(b, "stop"), 202)]);
    const [x, y] = [await w.off(one, "save"), await w.off(two, "save")];
    expect(x.orderId).not.toBe(y.orderId);
    await w.offState(two, y.orderId, "save", "saved");
    expect((await machines()).map((m) => m.power?.step)).toEqual(["saving", "going_off"]);
    await remove(a);
    expect([await w.record(a.id), (await machines()).map((m) => [m.deviceId, m.power?.step])]).toEqual([null, [[b.id, "going_off"]]]);
    await w.off(two, "off");
    await w.offState(two, y.orderId, "off", "off");
    await w.cut(two);
    expect(await states()).toEqual(["stopped"]);
    await withApp((app) => sendPlans(app));
    await w.alive(l.peer);
    const plans = l.peer.messages.filter((m) => m.type === "machine.plans").at(-1)!;
    expect(plans.servers.map((s: Json) => [s.name, s.plan.machineId])).toEqual([["lab", b.id]]);
  });

  it("a computer gets the plan of every server, and a stop without an id is refused with several", async () => {
    const [a, b, c] = [first(), await added("lab"), await added("gpu")];
    for (const [i, s] of [a, b, c].entries()) await on(s, "abc"[i]!);
    const l = await adopts(a, b, c);
    const plans = l.peer.messages.filter((m) => m.type === "machine.plans").at(-1)!;
    expect(plans.servers.map((s: Json) => [s.name, s.plan.machineId])).toEqual([["cloud", a.id], ["lab", b.id], ["gpu", c.id]]);
    await w.unlock();
    for (const what of ["stop", "start"]) expect((await fails(call("POST", `/v1/machine/${what}`, admin(), {}), 409, "invalid_state")).details).toEqual({ state: "several" });
    expect((await machines()).map((m) => m.power?.state)).toEqual(["on", "on", "on"]);
    for (const s of [a, b]) await remove(s);
    expect((await ok(call("POST", "/v1/machine/stop", admin(), {}), 202)).deviceId).toBe(c.id);
  });

  it("each sets itself up, is late, and is warned of, by itself", async () => {
    const [a, b] = [first(), await added("lab")];
    const alarm = () => runInDurableObject(stub(), (_i, state) => state.storage.getAlarm());
    const slow = async () => (await status()).warnings.filter((x: Json) => x.code === "machine_setup_slow").map((x: Json) => x.details);
    const started = (s: Server, system: string, instance = instanceId()) => on(s, system, { setup: "running", instanceId: instance });
    const from = w.clock.t;
    const instance = instanceId();
    const one = await started(a, "a", instance);
    await w.pass(MIN);
    const two = await started(b, "b");
    expect(await states()).toEqual(["starting", "starting"]);
    expect(await alarm()).toBeLessThanOrEqual(from + DEFAULTS.machineSetupTimeoutMs);
    await w.pass(DEFAULTS.machineSetupTimeoutMs - MIN);
    expect([await states(), await slow()]).toEqual([["ready", "starting"], [{ deviceId: a.id, name: "cloud" }]]);
    await w.pass(MIN + 10_000);
    expect([await states(), await slow()]).toEqual([["ready", "ready"], [{ deviceId: a.id, name: "cloud" }, { deviceId: b.id, name: "lab" }]]);
    // What one says ends its own warning, and changes nothing of the other.
    expect((await two.peer.request({ type: "presence.awake" })).type).toBe("ack");
    expect(await slow()).toEqual([{ deviceId: a.id, name: "cloud" }]);
    await w.cut(two);
    await started(b, "b");
    expect([await states(), await slow()]).toEqual([["ready", "starting"], [{ deviceId: a.id, name: "cloud" }]]);
    await w.cut(one);
    await started(a, "a");
    expect([await states(), await slow()]).toEqual([["starting", "starting"], []]);
  });

  it("a warning about a set-up goes with its server", async () => {
    const b = await added("lab");
    await on(b, "b", { setup: "running" });
    await w.pass(DEFAULTS.machineSetupTimeoutMs + 10_000);
    const slow = async () => (await status()).warnings.filter((x: Json) => x.code === "machine_setup_slow").length;
    expect(await slow()).toBe(1);
    await remove(b);
    expect(await slow()).toBe(0);
  });

  it("a server's token sees nothing of the others, and does nothing to them", async () => {
    const [a, b] = [first(), await added("lab")];
    await on(a, "a");
    await on(b, "b");
    const adding = await ok(code(laptop(), ssh("gpu", "root@203.0.113.9")), 201);
    const his = await status(a);
    expect(await status()).toMatchObject({ machines: [{ deviceId: a.id }, { deviceId: b.id }], adds: [{ addId: adding.addId }] });
    for (const who of [laptop(), admin()]) expect(await status(who)).toMatchObject({ machines: [{}, {}], adds: [{}] });
    expect([Object.hasOwn(his, "machines"), Object.hasOwn(his, "adds"), JSON.stringify(his).includes("203.0.113.9")]).toEqual([false, false, false]);
    expect(his.machine.deviceId).toBe(a.id);

    /** Every route that has the id of a device, a server or an add in it. */
    const routes = await withApp((app) =>
      (app as unknown as { routes: { method: string; pattern: string[] }[] }).routes.filter(({ pattern: [, what, id] }) => ["devices", "machines", "adds"].includes(what!) && id !== undefined).map((r) => [r.method, r.pattern] as const),
    );
    expect(routes.length).toBeGreaterThanOrEqual(13);
    const before = await withApp((app) => JSON.stringify([app.devices.get(b.id), app.db.all("SELECT * FROM cred"), app.db.all("SELECT * FROM adds"), app.db.all("SELECT * FROM power")]));
    for (const [method, [v1, what, , ...rest]] of routes) {
      const path = ["", v1, what, what === "adds" ? adding.addId : b.id, ...rest.map((p) => (p === "{kind}" ? "claude" : p.startsWith("{") ? "job_01m3f0e8y8fyaaajtar921sh8d" : p))].join("/");
      const res = await call(method, path, a, method === "GET" ? undefined : { name: "mine", yes: true });
      expect([403, 404], `${method} ${path}: ${res.status} ${await res.text()}`).toContain(res.status);
    }
    await fails(code(a, { name: "lab", deviceId: b.id }), 403, "forbidden");
    await fails(code(a, ssh("lab")), 403, "forbidden");
    expect(await withApp((app) => JSON.stringify([app.devices.get(b.id), app.db.all("SELECT * FROM cred"), app.db.all("SELECT * FROM adds"), app.db.all("SELECT * FROM power")]))).toBe(before);
  });
});

describe.each(["fly", "local"] as const)("a hub whose machine is one of %s", (provider) => {
  let asBefore: () => void;
  beforeEach(async () => {
    asBefore = asRelease((app) => setVars(app, { LUNAFOLD_MACHINE_PROVIDER: provider }));
    w = await World.make();
  });
  afterEach(async () => {
    await w.end();
    asBefore();
  });

  it("has one machine as before: no list, the oldest one gets a code without an id, and nothing goes by itself", async () => {
    // A copy of it that enrolled (D-403) and has not said hello.
    const made = await withApp(async (app) => {
      const { mintEnrollmentCode } = await import("../src/control/routes-auth.ts");
      return mintEnrollmentCode(app, "cloud", w.clock.t, { copyOf: w.id, instanceId: "COPY".padEnd(26, "0") }).enrollmentCode;
    });
    w.clock.t += 1000;
    const copy = await ok(enroll(made), 201);
    await on(first(), "a");
    const s = await status();
    expect([Object.hasOwn(s, "machines"), s.machine.provider, s.machine.deviceId, await names()]).toEqual([false, provider, w.id, ["cloud", "cloud 2"]]);
    const again = await ok(enroll((await ok(code(admin(), { name: "cloud" }), 201)).code), 201);
    expect([again.device.deviceId, await works(copy.token)]).toEqual([w.id, true]);
    await fails(call("POST", `/v1/machines/${copy.device.deviceId}/stop`, admin(), {}), 404, "not_found");
    expect((await fails(code(laptop(), ssh("lab")), 409, "invalid_state")).details).toEqual({ state: "other_provider" });
    w.clock.t += 2 * DEFAULTS.addQuietMs;
    await withApp((app) => app.alarm());
    expect([await names(), await works(copy.token)]).toEqual([["cloud", "cloud 2"], true]);
  });
});

describe("what a day costs (config.md §9)", () => {
  /** Rows, and those of them that are an alarm, of one quiet day with so many servers that say what an idle one says. */
  async function day(idle: number, off: number): Promise<{ rows: number; alarms: number }> {
    const cost = { rows: 0, alarms: 0 };
    const asBefore = asRelease((app) => {
      const run = app.db.run.bind(app.db);
      app.db.run = (q, ...args) => {
        const n = run(q, ...args);
        cost.rows += n;
        return n;
      };
      // A connection answers the platform's pings, which wake no hub.
      app.hub.lastSeen = () => w.clock.t;
      const { storage } = app.ctx;
      const setAlarm = storage.setAlarm.bind(storage);
      storage.setAlarm = (at) => ((cost.rows += 1), (cost.alarms += 1), setAlarm(at));
    });
    w = await World.make();
    try {
      await remove(first());
      const peers: { peer: Peer; instance: string }[] = [];
      for (let i = 0; i < idle + off; i++) {
        const s = await added(`box-${i}`);
        const peer = await connect("/v1/ws/device", { token: s.token });
        const instance = instanceId();
        await peer.request({ type: "hello", role: "machine", instanceId: instance, bootId: boot("abcdef"[i]!), ...INFO, capabilities: ["power"], agents: [] });
        if (i < idle) peers.push({ peer, instance });
        else {
          peer.close();
          await soon(async () => expect(await withApp((app) => app.devices.get(s.id)?.closedAt ?? null)).not.toBeNull());
        }
      }
      const until = async (end: number) => {
        // As the platform does: the alarm when it is due, and no other call.
        for (;;) {
          const due = await withApp((app) => (app as unknown as { alarmAt: number | null }).alarmAt);
          if (due === null || due > end) break;
          w.clock.t = Math.max(w.clock.t, due);
          await withApp((app) => app.alarm());
        }
        w.clock.t = end;
      };
      const report = { sync: { state: "idle", namespaces: [], guards: [] }, agents: [], diskFreeBytes: 1e11, uptimeS: 1, warnings: [] };
      const says = async () => {
        for (const { peer } of peers) {
          peer.send({ type: "device.status", status: { ...report, diskFreeBytes: 1e11 - (w.clock.t % 1e9) } });
          await peer.request({ type: "lease.renew", leases: [] });
        }
      };
      await says();
      await until(w.clock.t + 60 * MIN);
      Object.assign(cost, { rows: 0, alarms: 0 });
      const from = w.clock.t;
      for (let t = from; t < from + 24 * 60 * MIN; t += DEFAULTS.deviceStatusIdleIntervalMs) {
        await until(t);
        await says();
      }
      for (const { peer } of peers) peer.close();
      return { ...cost };
    } finally {
      await w.end();
      asBefore();
    }
  }

  // Measured: 25 rows for each. Once an hour the hub saves when it last saw a device.
  it("is at most 300 rows for each idle server and none for one that is off, and neither sets an alarm of its own", { timeout: 300_000 }, async () => {
    const alone = await day(0, 0);
    const [one, three, off] = [await day(1, 0), await day(3, 0), await day(1, 2)];
    expect(one.rows - alone.rows).toBeLessThanOrEqual(300);
    expect(three.rows - alone.rows).toBeLessThanOrEqual(900);
    // The hub saves its own count of the day at a random point (db.ts `RowQuota`), so a row more or less says nothing.
    expect(off.rows).toBeLessThanOrEqual(one.rows + 3);
    expect([three.alarms, off.alarms]).toEqual([one.alarms, one.alarms]);
  });
});
