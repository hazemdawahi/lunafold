// The routes that add a server to a hub that was made without one (auth.md §3, §3.1, §12; D-630 to D-633): who may use
// them, a server that comes, goes and is followed by another, the other two kinds of code beside it, and what a hub does
// that is older, fails or has a machine of a provider. adds.test.ts has the rules of an add itself.
import { evictDurableObject, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import pushOfServer from "../../contracts/examples/push/PushMessage.server.json";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setClock } from "../src/lib/clock.ts";
import { base64url, randomBytes, sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, ok, registers, runOn, stepUp, webLogin, yes, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { joinComputer, NewComputer, openDoor, sayYes } from "./helpers/join.ts";
import { asRelease, HUB, setVars } from "./helpers/release-hub.ts";
import { addPasskey } from "./helpers/second-passkey.ts";

const HOUR = DEFAULTS.enrollmentCodeTtlMs;
const QUIET = DEFAULTS.addQuietMs;
const INFO = { appVersion: "0.2.0", os: "linux", arch: "amd64" };
const LINE = { kind: "machine", for: "new", via: "line" };
const OLD = { kind: "machine", name: "box" };
const ssh = (name: string) => ({ kind: "machine", for: "new", via: "ssh", name, address: `root@${name}`, wholeFolder: true });
const newClaim = () => base64url(randomBytes(32));

// Ahead of the real time, so that no alarm comes by itself.
const clock = { t: Date.now() + 365 * 86_400_000 };
const stub = () => env.CONTROL.getByName("control");
const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), async (c: Control) => fn((c as unknown as { app: App }).app));
let asBefore: () => void;
let dep: Deployment;
let web: Web;
let admin: Who;
let laptop: Who;
/** The owner's page. A step-up gives it another cookie. */
const page: Who = {
  get cookie() {
    return web.cookie;
  },
};
let ips = 0;

/** What the hub takes on beside a new computer, which any hub with a passkey takes (joins.test.ts). */
const status = async () => {
  const s = await ok(call("GET", "/v1/status", laptop));
  return { ...s, connects: s.connects?.filter((c: string) => c !== "computer") };
};
const code = (who: Who, body: Json) => call("POST", "/v1/enrollment-codes", who, body);
/** From an address of its own, so that no failure of one test counts in another. */
const enroll = (c: string, claim?: string, more: Json = {}) => call("POST", "/v1/enroll", { ip: `198.51.100.${++ips % 250}` }, { code: c, ...INFO, claim, ...more });
const answer = (id: string, yes: unknown, who: Who = page) => call("POST", `/v1/adds/${id}/answer`, who, { yes });
const remove = (id: string, who: Who = admin) => call("DELETE", `/v1/devices/${id}`, who);
const works = async (token: string) => (await call("GET", "/v1/status", { token, ip: "198.51.100.251" })).ok;
const servers = async () => ((await status()).devices as Json[]).filter((d) => d.kind === "machine");
/** The step-up of the page is too old. */
const later = () => void (clock.t += DEFAULTS.stepUpMaxAgeMs + 1);

/** A server that `laptop` adds, connected. */
async function added(name: string): Promise<{ id: string; token: string; peer: Peer; device: Json }> {
  const made = await ok(code(laptop, ssh(name)), 201);
  const { device: d, token } = await ok(enroll(made.code, newClaim()), 201);
  const { peer } = await device(token, "machine");
  return { id: d.deviceId, token, peer, device: d };
}

/** So many servers that said hello once and are off now. */
const fill = (n: number) => withApp((app) => void Array.from({ length: n }, (_, i) => app.devices.create("machine", `off-${i}`, ++clock.t, { appVersion: "0.2.0", lastSeenAt: clock.t })));

beforeAll(async () => {
  setClock(() => clock.t);
  asBefore = asRelease();
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
});

beforeEach(async () => {
  // Hours pass in these tests, and an admin token lives one.
  const { token } = await withApp((app) => app.auth.issueAdminToken(dep.laptop.device.deviceId, clock.t));
  admin = { token };
  await stepUp(web);
});

afterEach(async () => {
  yes.given = true;
  await stepUp(web);
  for (const d of await servers()) await ok(remove(d.deviceId, page), 204);
  for (const a of (await status()).adds ?? []) await ok(call("DELETE", `/v1/adds/${a.addId}`, page), 204);
});

afterAll(() => {
  asBefore();
  setClock(null);
});

describe("who may use the routes (auth.md §12)", () => {
  it("lets each caller do what the table says, and nobody else", async () => {
    const { password } = await ok(call("POST", "/v1/app-passwords", page, { name: "Finder", spaces: null }), 201);
    const box = await added("box");
    const [none, machine]: Who[] = [{}, { token: box.token }];
    const no = { [401]: "unauthorized", [403]: "forbidden" } as Record<number, string>;
    await fill(15);
    // While there is no room, whoever may ask hears of that. An add that is not there is a 404 for whoever may see it.
    const table: [string, string, Json, [Who, number][]][] = [
      ["POST", "/v1/enrollment-codes", { ...OLD, deviceId: box.id }, [[none!, 401], [machine!, 403], [laptop, 403], [page, 403], [admin, 201]]],
      ["POST", "/v1/enrollment-codes", ssh("lab"), [[none!, 401], [machine!, 403], [laptop, 409], [page, 403], [admin, 409]]],
      ["POST", "/v1/enrollment-codes", LINE, [[none!, 401], [machine!, 403], [laptop, 403], [page, 409], [admin, 403]]],
      ["POST", "/v1/adds/add_x/answer", { yes: true }, [[none!, 401], [machine!, 403], [laptop, 403], [page, 404], [admin, 403]]],
      ["POST", "/v1/adds/add_x/answer", { yes: false }, [[none!, 401], [machine!, 403], [laptop, 403], [page, 404], [admin, 403]]],
      ["POST", "/v1/adds/add_x/stopped", undefined, [[none!, 401], [machine!, 403], [laptop, 404], [page, 403], [admin, 404]]],
      ["DELETE", "/v1/adds/add_x", undefined, [[none!, 401], [machine!, 403], [laptop, 403], [page, 404], [admin, 404]]],
    ];
    for (const [method, path, body, callers] of table) {
      callers.push([{ basic: `x:${password}` }, 401]);
      for (const [i, [who, expected]] of callers.entries()) {
        const res = await call(method, path, who, body);
        expect(res.status, `${method} ${path} ${JSON.stringify(body)} of caller ${i}`).toBe(expected);
        const said = expected === 201 ? undefined : (await res.json<Json>()).error;
        if (no[expected] !== undefined) expect(said.code).toBe(no[expected]);
        if (expected === 409) expect([said.code, said.details]).toEqual(["invalid_state", { state: "too_many", limit: 16 }]);
      }
    }
    expect(await works(box.token)).toBe(true);
    box.peer.close();
  });

  it("wants an unlock for a line and for a yes, and none for a no or to take an add away", async () => {
    const line = await ok(code(page, LINE), 201);
    const claim = newClaim();
    const { word } = await ok(enroll(line.code, claim), 202);
    later();
    await fails(code(page, LINE), 403, "step_up_required");
    await fails(answer(line.addId, true), 403, "step_up_required");
    for (const wrong of [undefined, "yes", 1, null]) await fails(answer(line.addId, wrong), 422, "invalid_request");
    expect((await status()).adds).toMatchObject([{ addId: line.addId, state: "asks", word }]);
    await ok(answer(line.addId, false), 204);
    expect((await fails(answer(line.addId, false), 409, "already_resolved")).details).toEqual({ resolvedBy: "no" });
    await fails(enroll(line.code, claim), 401, "code_invalid");
    expect((await status()).adds).toBeUndefined();
    const made = await ok(code(laptop, ssh("lab")), 201);
    await ok(call("DELETE", `/v1/adds/${made.addId}`, page), 204);
    await fails(call("DELETE", `/v1/adds/${made.addId}`, page), 404, "not_found");
    await fails(enroll(made.code, newClaim()), 401, "code_invalid");
  });

  it("tells install.sh whether a line still counts, and ties it to nobody", async () => {
    const counts = (c: unknown) => call("POST", "/v1/enroll/check", { ip: `198.51.100.${++ips % 250}` }, { code: c });
    // Another server was first with this one, and the owner has not answered yet: it stays the first.
    const [taken, first] = [await ok(code(page, LINE), 201), newClaim()];
    const { word } = await ok(enroll(taken.code, first), 202);
    await fails(counts(taken.code), 401, "code_invalid");
    expect((await ok(enroll(taken.code, first), 202)).word).toBe(word);
    // A newer line takes its place.
    const line = await ok(code(page, LINE), 201);
    const before = (await status()).adds;
    for (let i = 0; i < 2; i++) await ok(counts(line.code), 204);
    expect((await status()).adds).toEqual(before);
    await fails(counts(`lfe_${newClaim()}`), 401, "code_invalid");
    await fails(counts(7), 422, "invalid_request");
    // Another server that comes in meanwhile takes nothing from it, but for the room.
    (await added("box")).peer.close();
    await ok(counts(line.code), 204);
    await fill(15);
    expect((await fails(counts(line.code), 409, "invalid_state")).details).toEqual({ state: "too_many", limit: 16 });
    await ok(remove((await servers())[0]!.deviceId), 204);
    await ok(counts(line.code), 204);
    expect((await status()).adds).toEqual(before);
  });

  it("hears from the computer of an add that it stopped, and from no other", async () => {
    const mini = await ok(call("POST", "/v1/devices", admin, { kind: "laptop", name: "Mac mini" }), 201);
    const [made, line] = [await ok(code(laptop, ssh("lab")), 201), await ok(code(page, LINE), 201)];
    const stopped = (id: string, who: Who) => call("POST", `/v1/adds/${id}/stopped`, who);
    await fails(stopped(made.addId, { token: mini.token }), 404, "not_found");
    for (const who of [laptop, admin]) await fails(stopped(line.addId, who), 404, "not_found");
    const state = async () => (await status()).adds.find((a: Json) => a.addId === made.addId).state;
    expect(await state()).toBe("waiting");
    await ok(stopped(made.addId, laptop), 204);
    expect(await state()).toBe("stopped");
    clock.t += 1;
    await ok(enroll(made.code, newClaim()), 201);
    expect(await state()).toBe("waiting");
    await ok(remove(mini.device.deviceId), 204);
  });

  it("refuses a claim or a name of a wrong kind, and spends nothing on it", async () => {
    const made = await ok(code(laptop, ssh("lab")), 201);
    for (const claim of ["", "short", 7, `${newClaim()}x`]) await fails(enroll(made.code, claim as string), 422, "invalid_request");
    await fails(enroll(made.code, newClaim(), { hostname: 7 }), 422, "invalid_request");
    expect((await ok(enroll(made.code, newClaim(), { hostname: "" }), 201)).device.name).toBe("lab");
  });
});

describe("a hub made without a server (D-631)", () => {
  const session = "9b1ace00-0000-4000-8000-0000000000a1";
  const shown = async () => ok(call("GET", `/v1/sessions/${session}`, page));

  it("takes one, runs a session on it, loses it, and takes another", async () => {
    const before = await status();
    expect([before.machine.provider, before.machine.state, before.connects]).toEqual(["none", "not_configured", ["server", "line"]]);
    await fails(call("POST", "/v1/machine/start", admin), 409, "machine_not_configured");
    const mac = (await device(dep.laptop.token, "laptop")).peer;
    const at = { updatedAt: clock.t, createdAt: clock.t };
    await registers(mac, { sessionId: session, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, ...at, attached: null });

    /** The owner picks `peer`'s server and writes, and the session goes on there. `picked`: 200 when its place is the server already. */
    const goesTo = async (id: string, peer: Peer, picked: 200 | 202) => {
      await ok(runOn(web, session, id), picked);
      await ok(call("POST", `/v1/sessions/${session}/prompt`, page, { idempotencyKey: newClaim(), content: [{ type: "text", text: "go on" }] }), 202);
      const grant = await peer.wait((m) => m.type === "lease.granted" && m.lease.sessionId === session, "the grant");
      peer.send({ type: "ack", replyTo: grant.id });
      await peer.request({ type: "session.state", sessionId: session, epoch: grant.lease.epoch, state: "idle" });
      expect(await shown()).toMatchObject({ state: "idle", where: "cloud" });
    };

    const made = await ok(code(laptop, ssh("build-box")), 201);
    const first = await ok(enroll(made.code, newClaim()), 201);
    expect(first).toMatchObject({ deploymentId: dep.deploymentId, device: { name: "build-box", addedBy: dep.laptop.device.deviceId } });
    // The address stays in the hub: only the add shows it, until the server is there.
    expect(JSON.stringify(await servers())).not.toContain("root@");
    expect((await status()).machine).toMatchObject({ provider: "own", state: "offline", alwaysOn: true, deviceId: first.device.deviceId });
    const one = (await device(first.token, "machine")).peer;
    const there = await status();
    expect([there.machine.provider, there.machine.state, there.connects, there.adds]).toEqual(["own", "ready", ["server", "line"], undefined]);
    for (const what of ["start", "stop"]) await fails(call("POST", `/v1/machine/${what}`, admin, {}), 409, "machine_always_on");
    await goesTo(first.device.deviceId, one, 202);

    await ok(remove(first.device.deviceId, page), 204);
    expect((await one.waitClosed()).code).toBe(4401);
    const after = await status();
    expect([after.machine.provider, after.machine.state, after.connects]).toEqual(["none", "not_configured", ["server", "line"]]);

    clock.t += DEFAULTS.leaseTtlMs + 1;
    expect((await shown()).pausedReason).toBe("machine_not_configured");
    const second = await added("lab");
    expect((await status()).machine).toMatchObject({ provider: "own", state: "ready", deviceId: second.id });
    await goesTo(second.id, second.peer, 200);
    for (const p of [second.peer, mac]) p.close();
  });

  it("offers a line only with both variables and in a release, and nothing where a provider runs the machine", async () => {
    const real = await withApp((app) => ({ ...app.env }));
    const line = await ok(code(page, LINE), 201);
    expect(line.command).toContain(`LUNAFOLD_ENROLL_CODE=${line.code} sh`);
    expect(line.command).toContain(`--router-url ${HUB} `);
    const version = (v: string) => withApp((app) => void Object.assign(app, { version: v }));
    const without: [() => Promise<void>, () => Promise<void>][] = (["LUNAFOLD_INSTALL_SHA256", "LUNAFOLD_MACHINE_IMAGE"] as const).map((k) => [
      () => withApp((app) => setVars(app, { [k]: undefined })),
      () => withApp((app) => setVars(app, { [k]: real[k] })),
    ]);
    for (const [take, back] of [...without, [() => version("0.0.0-dev"), () => version("0.2.0")] as const]) {
      await take();
      expect((await status()).connects).toEqual(["server"]);
      expect((await fails(code(page, LINE), 409, "invalid_state")).details).toEqual({ state: "no_line" });
      await back();
    }
    // The older line lives on, since none took its place.
    expect((await status()).adds.map((a: Json) => a.addId)).toEqual([line.addId]);
    const made = await ok(code(laptop, ssh("lab")), 201);
    for (const kind of ["fly", "local"] as const) {
      await withApp((app) => setVars(app, { LUNAFOLD_MACHINE_PROVIDER: kind }));
      const s = await status();
      expect([s.machine.provider, s.connects]).toEqual([kind, []]);
      for (const refused of [code(laptop, ssh("lab")), code(page, LINE), enroll(made.code, newClaim())]) expect((await fails(refused, 409, "invalid_state")).details).toEqual({ state: "other_provider" });
    }
    await withApp((app) => setVars(app, { LUNAFOLD_MACHINE_PROVIDER: "own" }));
    expect((await status()).connects).toEqual(["server", "line"]);
    await withApp((app) => setVars(app, { LUNAFOLD_MACHINE_PROVIDER: "none" }));
  });
});

describe("the ring of a server that asks (push.md §5)", () => {
  const rings = () => withApp((app) => app.db.all<{ k: string; data: string }>("SELECT k, data FROM push_ring").filter((r) => r.k.startsWith("add_")));

  it("names the server and opens its question, says the word nowhere, and ends with the answer; over SSH nothing rings", async () => {
    await ok(code(laptop, ssh("lab")), 201);
    expect(await rings()).toEqual([]);
    for (const yes of [true, false]) {
      const line = await ok(code(page, LINE), 201);
      const { word } = await ok(enroll(line.code, newClaim(), { hostname: "gpu-box.example.com" }), 202);
      const [ring, ...more] = await rings();
      expect([ring?.k, more]).toEqual([line.addId, []]);
      const { title, body, path } = JSON.parse(ring!.data);
      const { navigate } = pushOfServer.notification;
      expect([title, body, path]).toEqual(["gpu-box", pushOfServer.notification.body, navigate.slice(new URL(navigate).origin.length)]);
      expect(ring!.data).not.toContain(word);
      await ok(answer(line.addId, yes), 204);
      expect(await rings()).toEqual([]);
      clock.t += 1000;
    }
  });
});

describe("the other codes beside it (D-615, D-630)", () => {
  it("an admin's code gives the server that is there a new token, and ends the add that it came with", async () => {
    const made = await ok(code(laptop, ssh("box")), 201);
    const claim = newClaim();
    const first = await ok(enroll(made.code, claim), 201);
    const again = await ok(enroll((await ok(code(admin, OLD), 201)).code), 201);
    expect(again.device.deviceId).toBe(first.device.deviceId);
    expect([await works(first.token), await works(again.token)]).toEqual([false, true]);
    // Whoever had the old claim cannot take the server back.
    await fails(enroll(made.code, claim), 401, "code_invalid");
    expect(await works(again.token)).toBe(true);
    expect((await status()).adds).toBeUndefined();
  });

  it("an admin's code is good for one of those that use it at once, and of two for one server one token stays good", async () => {
    const one = await ok(code(admin, OLD), 201);
    const all = await Promise.all([1, 2, 3, 4].map(async () => (await enroll(one.code)).status));
    expect(all.sort()).toEqual([201, 401, 401, 401]);
    const codes = [await ok(code(admin, OLD), 201), await ok(code(admin, OLD), 201)];
    const tokens = await Promise.all(codes.map(async (c) => (await ok(enroll(c.code), 201)).token as string));
    expect((await Promise.all(tokens.map(works))).sort()).toEqual([false, true]);
    expect((await servers()).length).toBe(1);
  });

  it("a code for a new server and an admin's that was made for none bring two servers in at the same instant", async () => {
    for (let i = 0; i < 4; i++) {
      const [made, his] = [await ok(code(laptop, ssh("lab")), 201), await ok(code(admin, OLD), 201)];
      const uses = [() => enroll(made.code, newClaim()), () => enroll(his.code)];
      const both = await Promise.all((i % 2 === 0 ? uses : uses.reverse()).map((use) => use()));
      const tokens = await Promise.all(both.map(async (r) => (await ok(r, 201)).token as string));
      expect([(await servers()).map((d) => d.name).sort(), await Promise.all(tokens.map(works))]).toEqual([["box", "lab"], [true, true]]);
      for (const d of await servers()) await ok(remove(d.deviceId), 204);
    }
  });

  it("a copied server becomes a second one with a free name, also in a full hub, and takes the room of one", async () => {
    const box = await added("box");
    const copy = await withApp(async (app) => {
      const { mintEnrollmentCode } = await import("../src/control/routes-auth.ts");
      return mintEnrollmentCode(app, "box", clock.t, { copyOf: box.id, instanceId: "COPY".padEnd(26, "0") }).enrollmentCode;
    });
    await fill(15);
    const second = await ok(enroll(copy, newClaim()), 201);
    expect([second.device.name, second.device.deviceId === box.id, await works(box.token)]).toEqual(["box 2", false, true]);
    // One that goes makes no room for another one yet: there were seventeen.
    await ok(remove((await servers()).find(({ name }) => name === "off-0")!.deviceId), 204);
    const s = await status();
    expect([s.machines.length, s.connects, s.machine.deviceId]).toEqual([16, [], box.id]);
    expect((await fails(code(laptop, ssh("lab")), 409, "invalid_state")).details).toEqual({ state: "too_many", limit: 16 });
    box.peer.close();
  });

  it("counts an unknown code once", async () => {
    const ip = "198.51.100.252";
    const count = () => withApp((app) => app.db.all<{ k: string; n: number }>("SELECT k, n FROM rate").filter((r) => r.k.includes(ip)).map((r) => r.n));
    for (const n of [1, 2]) {
      await fails(call("POST", "/v1/enroll", { ip }, { code: `lfe_${newClaim()}`, ...INFO, claim: newClaim() }), 401, "code_invalid");
      expect(await count()).toEqual([n]);
    }
  });
});

describe("what ends an add", () => {
  it("a server that never said hello loses its place with all it had, and the hub wakes once for each change", async () => {
    const made = await ok(code(laptop, ssh("box")), 201);
    const lost = await ok(enroll(made.code, newClaim()), 201);
    await withApp((app) => app.hub.push(lost.device.deviceId, { type: "device.drain", reason: "stop", deadlineMs: 1 }));
    const outbox = () => withApp((app) => app.db.all("SELECT id FROM outbox WHERE device = ?", lost.device.deviceId).length);
    const from = clock.t;
    // The platform's alarm, each time it is due until the hour after.
    const wakes: number[] = [];
    for (;;) {
      const due = await withApp((app) => (app as unknown as { alarmAt: number | null }).alarmAt);
      if (due === null || due > from + 2 * QUIET) break;
      clock.t = Math.max(clock.t, due);
      const adds = await withApp(async (app) => {
        const before = app.adds.nextChangeAt(clock.t);
        await app.alarm();
        return before !== null && before <= clock.t;
      });
      if (adds) wakes.push(clock.t - from);
      expect(wakes.length).toBeLessThan(3);
    }
    // It stopped and lost its place at the same moment.
    expect(wakes).toEqual([QUIET]);
    clock.t = from + 2 * QUIET;
    // Its token went with its place, since it reads files without a hello too. The add stays, for Try again.
    const s = await status();
    expect([s.connects, s.adds.map((a: Json) => [a.state, a.deviceId]), await servers()]).toEqual([["server", "line"], [["stopped", undefined]], []]);
    expect((await fails(call("GET", "/v1/status", { token: lost.token }), 401, "unauthorized")).details).toEqual({ reason: "revoked" });
    const next = await ok(enroll((await ok(code(laptop, ssh("lab")), 201)).code, newClaim()), 201);
    expect((await servers()).map((d) => d.name)).toEqual(["lab"]);
    expect([await works(next.token), await outbox()]).toEqual([true, 0]);
  });

  it("a removed computer ends its codes at once, and no other's", async () => {
    const mini = await ok(call("POST", "/v1/devices", admin, { kind: "laptop", name: "Mac mini" }), 201);
    const [his, mine] = [await ok(code({ token: mini.token }, ssh("lab")), 201), await ok(code(laptop, ssh("box")), 201)];
    const [gone, came] = await Promise.all([remove(mini.device.deviceId), enroll(his.code, newClaim())]);
    await ok(gone, 204);
    const list = ((await status()).adds as Json[]).map((a) => a.addId);
    // Either the server came in before, and it stays, or it did not.
    expect([came.status, list, (await servers()).length]).toEqual([came.status === 201 ? 201 : 401, [mine.addId], came.status === 201 ? 1 : 0]);
    await fails(enroll(his.code, newClaim()), 401, "code_invalid");
  });

  it.each(["its computer is removed", "the owner takes the add away"])("a server that never said hello loses its place also when %s before", async (how) => {
    const mini = await ok(call("POST", "/v1/devices", admin, { kind: "laptop", name: "Mac mini" }), 201);
    const made = await ok(code({ token: mini.token }, ssh("lab")), 201);
    const lab = await ok(enroll(made.code, newClaim()), 201);
    if (how === "its computer is removed") await ok(remove(mini.device.deviceId), 204);
    else await ok(call("DELETE", `/v1/adds/${made.addId}`, page), 204);
    const until = clock.t + QUIET;
    clock.t = until - 1;
    await withApp((app) => app.alarm());
    expect([await works(lab.token), await withApp((app) => app.adds.nextChangeAt(clock.t))]).toEqual([true, until]);
    clock.t = until;
    await withApp((app) => app.alarm());
    expect([await works(lab.token), await servers()]).toEqual([false, []]);
    await call("DELETE", `/v1/devices/${mini.device.deviceId}`, admin);
  });

  it("an admin's code ends with its computer, and a copy's code with the server that it copied", async () => {
    const mini = await ok(call("POST", "/v1/devices", admin, { kind: "laptop", name: "Mac mini" }), 201);
    const { token } = await withApp((app) => app.auth.issueAdminToken(mini.device.deviceId, clock.t));
    const [his, mine] = [await ok(code({ token }, OLD), 201), await ok(code(admin, OLD), 201)];
    await ok(remove(mini.device.deviceId), 204);
    await fails(enroll(his.code), 401, "code_invalid");
    const { device: box } = await ok(enroll(mine.code), 201);
    const copy = await withApp(async (app) => {
      const { mintEnrollmentCode } = await import("../src/control/routes-auth.ts");
      return mintEnrollmentCode(app, "box", clock.t, { copyOf: box.deviceId, instanceId: "COPY".padEnd(26, "0") }).enrollmentCode;
    });
    await ok(remove(box.deviceId), 204);
    await fails(enroll(copy, newClaim()), 401, "code_invalid");
    expect(await servers()).toEqual([]);
  });

  it("a yes ends with the passkey that gave it, and not once its server has a device", async () => {
    const lines: [string, boolean, number][] = [["the lost phone", false, 401], ["the lost phone", true, 201], ["the owner's other one", false, 201]];
    for (const [by, came, answers] of lines) {
      const lost = await addPasskey(web, "Lost phone");
      await stepUp(lost);
      const line = await ok(code({ cookie: lost.cookie }, LINE), 201);
      const claim = newClaim();
      await ok(enroll(line.code, claim), 202);
      await stepUp(web);
      await ok(answer(line.addId, true, by === "the lost phone" ? { cookie: lost.cookie } : page), 204);
      if (came) await ok(enroll(line.code, claim), 201);
      await ok(call("DELETE", `/v1/passkeys/${lost.passkeyId}`, page), 204);
      expect((await enroll(line.code, claim)).status, by).toBe(answers);
      expect([(await servers()).length, ((await status()).adds ?? []).length]).toEqual(answers === 201 ? [1, 1] : [0, 0]);
      for (const d of await servers()) await ok(remove(d.deviceId, page), 204);
    }
  });

  it("a yes in the last moment of the hour counts for addQuietMs, and one after it is too late", async () => {
    for (const late of [0, 1]) {
      await stepUp(web);
      const line = await ok(code(page, LINE), 201);
      const claim = newClaim();
      clock.t = line.expiresAt - 60_000;
      await ok(enroll(line.code, claim), 202);
      await stepUp(web);
      clock.t = line.expiresAt - 1 + late;
      // The server asks at the same instant.
      const [said] = await Promise.all([answer(line.addId, true), enroll(line.code, claim)]);
      if (late === 1) await fails(said, 410, "expired");
      else await ok(said, 204);
      clock.t = line.expiresAt + QUIET - 2;
      await ok(enroll(line.code, claim), late === 1 ? 401 : 201);
      await stepUp(web);
      for (const d of await servers()) await ok(remove(d.deviceId, page), 204);
    }
  });

  it("a recovery ends every code, and rings no more", async () => {
    const line = await ok(code(page, LINE), 201);
    const claim = newClaim();
    await ok(enroll(line.code, claim), 202);
    const box = await ok(code(laptop, ssh("box")), 201);
    const token = "lfb_" + "recovery-".padEnd(43, "0");
    const hash = await sha256Hex(token);
    await withApp((app) => setVars(app, { LUNAFOLD_BOOTSTRAP_SHA256: hash }));
    const rec = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: { name: "Test MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" } }), 201);
    laptop = { token: rec.laptop.token };
    web = await signIn();
    expect((await status()).adds).toBeUndefined();
    for (const [c, k] of [[line.code, claim], [box.code, newClaim()]]) await fails(enroll(c, k), 401, "code_invalid");
    expect(await withApp((app) => app.db.all("SELECT k FROM push_ring"))).toEqual([]);
  });

  /** The passkey is still there after a recovery, and its web session is not. */
  async function signIn(): Promise<Web> {
    const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
    const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) });
    return { cookie: res.headers.get("set-cookie")!.split(";")[0]!, auth: web.auth };
  }
});

describe("the computer that added it", () => {
  it("is the same one after it joined again, also when it was removed in between (auth.md §4.7)", async () => {
    const first = await joinComputer(web);
    const made = await ok(code({ token: first.token }, ssh("lab")), 201);
    const server = (await ok(enroll(made.code, newClaim()), 201)).device;
    const addedBy = async () => (await servers()).find((d) => d.deviceId === server.deviceId)!.addedBy;
    expect(await addedBy()).toBe(first.device.deviceId);
    /** It asks again, with the key that it has from before. */
    const back = async (oldToken: string): Promise<{ device: Json; token: string }> => {
      const mac = await new NewComputer().asks({ door: await openDoor(web) });
      await sayYes(web, mac.id, mac.number);
      return ok(mac.come(mac.claim, oldToken), 201);
    };
    const second = await back(first.token);
    expect(second.device.deviceId).not.toBe(first.device.deviceId);
    expect(await addedBy()).toBe(second.device.deviceId);
    await ok(remove(second.device.deviceId), 204);
    const third = await back(second.token);
    expect(await addedBy()).toBe(third.device.deviceId);
    // One without such a key is another computer.
    const other = await joinComputer(web, "PC");
    expect(await addedBy()).toBe(third.device.deviceId);
    for (const d of [server, third.device, other.device]) await ok(remove(d.deviceId), 204);
  });
});

describe("an older or a failing hub", () => {
  it("gets the new table when it starts, and takes a server", async () => {
    await withApp((app) => app.db.run("DROP TABLE adds"));
    await evictDurableObject(stub());
    expect((await status()).connects).toEqual(["server", "line"]);
    (await added("box")).peer.close();
  });

  it("does all of a request or nothing when the database refuses a write", async () => {
    yes.given = false; // the store has only what the requests write
    const dump = () =>
      withApp((app) =>
        ["device", "cred", "code", "adds", "push_ring", "outbox"].map((t) => `${t}: ${JSON.stringify(app.db.all(`SELECT * FROM ${t}`))}`).join("\n"),
      );
    /** Sends `request` with its first write refused, then its second, until it passes; the last answer. */
    const worn = async (what: string, request: () => Promise<Response>): Promise<Response> => {
      const before = await dump();
      for (let nth = 1; ; nth++) {
        let failed = false;
        await withApp((app) => {
          let left = nth;
          const real = Object.getPrototypeOf(app.db).run;
          app.db.run = (q, ...args) => {
            // The hub's own notes after a request are not part of it.
            if (!failed && !q.includes("rows_written") && --left === 0) {
              failed = true;
              throw new FilesError("insufficient_storage", "the router's database is full");
            }
            return real.call(app.db, q, ...args);
          };
        });
        const res = await request();
        await withApp((app) => void delete (app.db as Partial<typeof app.db>).run);
        if (res.ok) {
          expect(nth, what).toBeGreaterThan(1);
          return res;
        }
        await fails(res, 507, "insufficient_storage");
        expect(await dump(), `${what}, write ${nth}`).toBe(before);
      }
    };
    const line = await ok(await worn("a line", () => code(page, LINE)), 201);
    const claim = newClaim();
    await ok(await worn("its server", () => enroll(line.code, claim)), 202);
    await ok(await worn("a yes", () => answer(line.addId, true)), 204);
    const first = await ok(await worn("the token", () => enroll(line.code, claim)), 201);
    const his = await ok(code(admin, OLD), 201);
    const again = await ok(await worn("an admin's code", () => enroll(his.code)), 201);
    await ok(call("POST", `/v1/devices/${again.device.deviceId}/whole-folder`, admin), 204);
    expect([again.device.deviceId, await works(again.token)]).toEqual([first.device.deviceId, true]);
    await ok(await worn("a removal", () => remove(first.device.deviceId)), 204);
    // A computer goes with its codes, or stays with them.
    const mini = await ok(call("POST", "/v1/devices", admin, { kind: "laptop", name: "Mac mini" }), 201);
    const made = await ok(code({ token: mini.token }, ssh("lab")), 201);
    await ok(await worn("a computer's removal", () => remove(mini.device.deviceId)), 204);
    await fails(enroll(made.code, newClaim()), 401, "code_invalid");
  });
});
