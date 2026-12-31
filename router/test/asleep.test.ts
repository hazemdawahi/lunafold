// The hub as people get it (contracts/launch.md): somebody knocks at each door of what sleeps, and gets the refusal. First
// the same hub is awake and gets what an earlier version leaves behind: a conversation, an app password, a push address, a
// start key, an open port and messages that wait for a device.
import { evictDurableObject, runDurableObjectAlarm } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import refusal from "../../contracts/examples/common/ErrorResponse.not-in-this-version.json";
import powerReport from "../../contracts/examples/power/PowerReport.no-plan.json";
import awsKey from "../../contracts/examples/power/StartKeyRequest.aws.json";
import { contentIdOf, crc32, crc32Hex, sha256Hex } from "../../contracts/ts/src/files-service.ts";
import { SLEEPING_CAPABILITIES, SLEEPING_MESSAGES, SLEEPING_SETTINGS, type SleepingFeature } from "../../contracts/ts/src/launch.ts";
import type { Route } from "../src/control/http.ts";
import { ASLEEP, PAGE_WRITES } from "../src/control/launch.ts";
import { setCloudFetch } from "../src/control/startkey/cloud.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, device, fails, key, node, ok, ORIGIN, portReport, received, stepUp, tunnel, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { inApp } from "./helpers/push.ts";

const vars = env as { LUNAFOLD_SESSIONS?: string | undefined; LUNAFOLD_AWAKE?: string | undefined; LUNAFOLD_MACHINE_PROVIDER?: string };
const given = { ...vars };
const clock = { t: Date.UTC(2099, 0, 5, 9) };
const no = (feature: SleepingFeature) => ({ ...refusal.error, details: { ...refusal.error.details, feature } });
let dep: Deployment;
let web: Web;
let who: Record<"page" | "laptop" | "machine" | "admin", Who>;
let left: { password: string; passwordId: string; pushId: string; machineId: string };
/** Calls to a cloud provider or a push service. */
let outside = 0;
const peers: Peer[] = [];
let n = 0;

const stub = () => env.CONTROL.getByName("control");
async function start(awake: string | undefined): Promise<void> {
  vars.LUNAFOLD_AWAKE = awake;
  await evictDurableObject(stub());
}
async function open(role: "laptop" | "machine", extra: Json = {}): Promise<{ peer: Peer; welcome: Json }> {
  const d = await device(who[role].token!, role, extra);
  peers.push(d.peer);
  return d;
}
const NAMED = Object.keys(SLEEPING_CAPABILITIES);
const rows = (): Promise<Json> =>
  inApp((app) => Object.fromEntries(["ns", "sess", "lease", "outbox", "power", "forward", "push_ring", "apppw"].flatMap((t) => (app.db.one("SELECT 1 AS x FROM sqlite_master WHERE name = ?", t) === null ? [] : [[t, app.db.all(`SELECT * FROM ${t}`)]]))));
async function put(by: Who, path: string, text: string): Promise<Json> {
  const bytes = new TextEncoder().encode(text);
  const chunks = [{ sha256: await sha256Hex(bytes), size: bytes.byteLength }];
  await (await call("PUT", `/v1/blobs/${chunks[0]!.sha256}`, by, bytes, { "Content-Type": "application/octet-stream" })).text();
  return { op: "put", path, base: { absent: true }, kind: "file", mtimeMs: 1, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
}
const commit = (by: Who, ns: string, changes: Json[]) => call("POST", `/v1/ns/${ns}/commit`, by, { idempotencyKey: key(++n), changes, options: { autoParents: true } });

beforeAll(async () => {
  vars.LUNAFOLD_SESSIONS = undefined;
  setClock(() => clock.t);
  setCloudFetch(async () => {
    outside += 1;
    return new Response("", { status: 500 });
  });
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  await stepUp(web);
  who = { page: web, laptop: { token: dep.laptop.token }, machine: { token: dep.machine.token }, admin: { token: dep.admin.token } };
  const machineId = dep.machine.device.deviceId;
  const { peer: mac } = await open("laptop", { capabilities: NAMED });
  const { peer: box } = await open("machine", { capabilities: NAMED });
  await ok(commit(who.laptop, "agt_claude", [await put(who.laptop, "agent-memory/a.md", "x")]));
  const app = await ok(call("POST", "/v1/app-passwords", who.page, { name: "Finder" }), 201);
  await ok(call("PUT", `/v1/devices/${machineId}/start-key`, who.admin, awsKey));
  box.send(portReport([node(3000)]));
  await received(box, "x");
  await ok(call("POST", "/v1/forwards", who.laptop, { machineId, port: 3000 }), 201);
  await inApp((a) => {
    a.hub.push(machineId, { type: "device.drain", reason: "stop", deadlineMs: 1 });
    a.hub.push(dep.laptop.device.deviceId, { type: "session.upload_request", sessionId: "s", epoch: 1 });
    a.db.run("INSERT INTO push_ring (k, data) VALUES ('job:x', ?)", JSON.stringify({ kind: "job_ended", came: clock.t, due: clock.t, until: clock.t + 9e6, path: "/#/" }));
  });
  left = { password: app.password, passwordId: app.appPassword.appPasswordId, pushId: "psh_none", machineId };
  for (const p of peers.splice(0)) p.close();
  outside = 0;
  await start(undefined);
});
afterAll(() => {
  for (const p of peers) p.close();
  Object.assign(vars, given);
  setClock(null);
  setCloudFetch(null);
});

describe("routes", () => {
  const routes = () => inApp((app) => (app as unknown as { routes: Route[] }).routes.map((r) => ({ name: `${r.method} /${r.pattern.join("/")}`, allow: r.allow as string[] })));
  const pathOf = (pattern: string) => pattern.replace("{ns}", dep.space.spaceId).replace("{sha256}", "a".repeat(64)).replace("/devices/{id}", `/devices/${left.machineId}`).replace("/machines/{id}", `/machines/${left.machineId}`).replace(/\{\w+\}/g, "x0000000-0000-4000-8000-000000000000");

  it("of what sleeps are refused for whoever may use them, and stay 401 without a credential", async () => {
    const table = await routes();
    const before = await rows();
    for (const [feature, names] of Object.entries(ASLEEP) as [SleepingFeature, string[]][]) {
      for (const name of feature === "sessions" ? [] : names) {
        const [method, pattern] = name.split(" ") as [string, string];
        const body = method === "GET" || method === "DELETE" ? undefined : {};
        await fails(call(method, pathOf(pattern), {}, body), 401, "unauthorized");
        for (const [kind, by] of Object.entries(who)) {
          const may = table.find((r) => r.name === name)!.allow.includes(kind === "page" ? "web" : kind);
          const res = await call(method, pathOf(pattern), by, body);
          const { error } = (await res.json()) as Json;
          if (!may) expect([name, kind, res.status]).toEqual([name, kind, 403]);
          // Sessions of our own answer first where only a computer could ask (background.ts).
          else if (feature === "agent_state" && kind !== "laptop" && method === "GET") expect([name, kind, error.details]).toEqual([name, kind, { reason: "sessions_off" }]);
          else expect([name, kind, res.status, error]).toEqual([name, kind, 501, no(feature)]);
        }
      }
    }
    expect(await rows()).toEqual(before);
  });

  it("that change a file are refused for a page, and a computer goes on", async () => {
    for (const name of PAGE_WRITES) {
      const [method, pattern] = name.split(" ") as [string, string];
      expect([name, await fails(call(method, pathOf(pattern), who.page, {}), 501, "not_supported")]).toEqual([name, no("page_files")]);
      expect([name, (await call(method, pathOf(pattern), who.laptop, {})).status]).not.toEqual([name, 501]);
    }
    await ok(commit(who.laptop, dep.space.spaceId, [await put(who.laptop, "notes.md", "kept")]));
    expect(await (await call("GET", `/v1/ns/${dep.space.spaceId}/file?path=notes.md`, who.page)).text()).toBe("kept");
  });

  it("of an agent's namespace are refused for every device", async () => {
    for (const by of [who.laptop, who.machine]) {
      const res = await call("GET", "/v1/ns/agt_claude/changes?since=0", by);
      expect(res.status).toBe(by === who.laptop ? 501 : 403);
      await res.text();
    }
    expect(await fails(commit(who.laptop, "agt_claude", [{ op: "mkdir", path: "new", base: { absent: true }, mtimeMs: 1 }]), 501, "not_supported")).toEqual(no("agent_state"));
  });

  it("take no setting of what sleeps, and change nothing then", async () => {
    await stepUp(web);
    const before = await ok(call("GET", "/v1/settings", who.page));
    for (const [field, feature] of Object.entries(SLEEPING_SETTINGS)) {
      expect(await fails(call("PATCH", "/v1/settings", who.page, { massDeletePercent: 77, [field]: 1000 }), 501, "not_supported")).toEqual(no(feature));
    }
    expect(await ok(call("GET", "/v1/settings", who.page))).toEqual(before);
    await ok(call("PATCH", "/v1/settings", who.page, { massDeletePercent: 40 }));
  });

  it("open no tunnel for a port of an earlier version", async () => {
    await open("laptop");
    await open("machine");
    await expect(tunnel(who.laptop.token!, left.machineId)).rejects.toThrow(/501.*"feature":"ports"/);
  });

  it("say nothing in the status of a server's power, or of a start key and an app password that failed before", async () => {
    await inApp((a) => {
      for (const code of ["start_key_failed", "app_password_exposed", "auth_failures_high"] as const) a.warnings.raise(code, code, { deviceId: left.machineId }, clock.t);
    });
    const codes = async () => (await ok(call("GET", "/v1/status", who.page))).warnings.map((w: Json) => w.code);
    // An own server that told a version with this feature how it is switched off.
    await inApp((a) => a.db.run("UPDATE device SET data = json_set(data, '$.capabilities', json('[\"power\"]'), '$.report', json(?)) WHERE data ->> 'deviceId' = ?", JSON.stringify({ power: powerReport }), left.machineId));
    vars.LUNAFOLD_MACHINE_PROVIDER = "own";
    for (const awake of ["power", undefined]) {
      await start(awake);
      const { machine, machines } = await ok(call("GET", "/v1/status", who.page));
      for (const m of [machine, ...machines]) expect([awake, m.deviceId, "power" in m]).toEqual([awake, left.machineId, awake === "power"]);
    }
    expect(await codes()).toContain("auth_failures_high");
    expect(await codes()).not.toContain("start_key_failed");
    expect(await codes()).not.toContain("app_password_exposed");
    vars.LUNAFOLD_MACHINE_PROVIDER = given.LUNAFOLD_MACHINE_PROVIDER!;
    await start(undefined);
  });

  it("say nothing of what is awake, and the names in a test", async () => {
    expect(await ok(call("GET", "/v1/status", who.page))).not.toHaveProperty("awake");
    await start("push,power");
    expect((await ok(call("GET", "/v1/status", who.page))).awake).toEqual(["power", "push"]);
    await start("all");
    expect((await ok(call("GET", "/v1/status", who.page))).awake).toEqual(["agent_state", "power", "ports", "file_apps", "page_files", "push", "ready", "gpu_driver", "copies", "fly", "budgets"]);
    await start(undefined);
  });
});

describe("beside the API", () => {
  it("/dav answers every method in plain words, also with a password of an earlier version, and asks for none", async () => {
    const files = async () => (await ok(call("GET", `/v1/ns/${dep.space.spaceId}/index`, who.laptop))).entries?.length;
    const before = await files();
    for (const method of ["OPTIONS", "PROPFIND", "GET", "PUT", "DELETE", "MKCOL", "MOVE", "LOCK"]) {
      for (const path of ["/dav", "/dav/", "/dav/Files/by-a-file-app.txt"]) {
        for (const headers of [{} as Record<string, string>, { Authorization: `Basic ${btoa(`x:${left.password}`)}` }]) {
          const res = await exports.default.fetch(new Request(ORIGIN + path, { method, headers, ...(method === "PUT" ? { body: "x" } : {}) }));
          expect([method, path, res.status, await res.text(), res.headers.get("WWW-Authenticate")]).toEqual([method, path, 501, "Not in this version.", null]);
        }
      }
    }
    expect(await files()).toBe(before);
  });

  it("what a phone shares goes to the first screen", async () => {
    const res = await exports.default.fetch(new Request(`${ORIGIN}/share-target`, { method: "POST", body: "x", redirect: "manual" }));
    expect([res.status, res.headers.get("Location")]).toEqual([303, "/"]);
  });
});

describe("messages", () => {
  const FROM: Record<string, "laptop" | "machine"> = { "machine.power_result": "laptop", "machine.key_result": "laptop", "device.poweroff_state": "machine", "forward.listening": "laptop", "presence.owner": "laptop" };

  it("of what sleeps are refused from a device, and write nothing", async () => {
    const both = { laptop: (await open("laptop", { capabilities: NAMED })).peer, machine: (await open("machine", { capabilities: NAMED })).peer };
    const before = await rows();
    for (const type of [...Object.keys(FROM), "lease.request", "lease.renew", "lease.release", "session.state", "session.register"]) {
      const peer = both[FROM[type] ?? "laptop"];
      const feature = SLEEPING_MESSAGES[type as keyof typeof SLEEPING_MESSAGES]!;
      const id = "s0000000-0000-4000-8000-000000000001";
      expect(await peer.request({ type, sessionId: id, kind: "tui", reason: "tui_prompt", epoch: 1, active: true, forwardId: "x", localPort: 1, result: {}, state: "running" })).toMatchObject({ type: "error", ...no(feature) });
      peer.ws.send(JSON.stringify({ v: 1, ts: 1, type }));
      expect([type, await received(peer, "error")]).toEqual([type, []]);
    }
    expect(await rows()).toEqual(before);
  });

  it("of what sleeps never reach a device, also none that waited there since an earlier version", async () => {
    const both = { laptop: await open("laptop", { capabilities: NAMED }), machine: await open("machine", { capabilities: NAMED }) };
    const ids = { laptop: dep.laptop.device.deviceId, machine: left.machineId };
    await inApp((app) => {
      for (const type of Object.keys(SLEEPING_MESSAGES)) {
        for (const id of Object.values(ids)) expect([type, app.hub.toDevice(id, { type })]).toEqual([type, false]);
        app.hub.push(ids.laptop, { type });
        app.hub.toDevices({ type });
      }
      app.hub.toDevices({ type: "sync.head", namespace: "agt_claude", seq: 99 });
      app.hub.toDevices({ type: "sync.head", namespace: dep.space.spaceId, seq: 1 });
      expect(app.db.all<{ msg: string }>("SELECT msg FROM outbox").map((r) => (JSON.parse(r.msg) as Json).type).sort()).toEqual(["device.drain", "session.upload_request"]);
    });
    for (const { peer, welcome } of Object.values(both)) {
      expect(Object.keys(welcome.heads)).toEqual([dep.space.spaceId]);
      expect((await received(peer, "sync.head")).map((m) => m.namespace)).toEqual([dep.space.spaceId]);
      expect(peer.messages.filter((m) => m.type in SLEEPING_MESSAGES)).toEqual([]);
    }
  });

  it("name no capability of what sleeps, neither one said now nor one stored before", async () => {
    const said = async () => (await ok(call("GET", "/v1/devices", who.admin))).devices.map((d: Json) => d.capabilities);
    await open("laptop", { capabilities: [...NAMED, "jobs"] });
    expect(await said()).toContainEqual(["jobs"]);
    expect((await said()).flat().filter((c: string) => NAMED.includes(c))).toEqual([]);
    await inApp((app) => {
      const d = app.devices.get(left.machineId)!;
      app.devices.save({ ...d, capabilities: [...NAMED, "jobs"] });
    });
    await start(undefined);
    expect((await said()).flat().filter((c: string) => NAMED.includes(c))).toEqual([]);
  });

  it("go to a page without what sleeps", async () => {
    const { peer } = await viewer(web.cookie, ["status"]);
    peers.push(peer);
    expect((await peer.next("status.changed")).status).not.toHaveProperty("awake");
  });
});

describe("time", () => {
  it("tries no start key and rings no phone", async () => {
    await inApp((app) => expect([app.startKeys.view(left.machineId).state !== "none", app.db.all("SELECT k FROM push_ring").length]).toEqual([true, 1]));
    clock.t += 3 * 86_400_000;
    await inApp((app) => app.afterEntry(clock.t));
    await runDurableObjectAlarm(stub());
    expect(outside).toBe(0);
    await inApp((app) => {
      app.notify.deviceAsks("add_x", "gpu-box", "server", "/#/machines", clock.t + 1e6, clock.t);
      expect(app.db.all("SELECT k FROM push_ring").length).toBe(1);
    });
  });
});

describe("what an earlier version gave can be taken back", () => {
  it("an app password, a push address, a start key and a lock", async () => {
    await stepUp(web);
    expect((await ok(call("GET", "/v1/app-passwords", who.page))).appPasswords).toHaveLength(1);
    expect((await call("DELETE", `/v1/app-passwords/${left.passwordId}`, who.page)).status).toBe(204);
    expect((await call("DELETE", `/v1/devices/${left.machineId}/start-key`, who.page)).status).toBe(204);
    expect((await ok(call("GET", `/v1/devices/${left.machineId}/start-key`, who.page))).state).toBe("none");
    for (const path of [`/v1/push/addresses/${left.pushId}`, `/v1/ns/${dep.space.spaceId}/locks/x`]) expect((await call("DELETE", path, who.page)).status).not.toBe(501);
  });
});
