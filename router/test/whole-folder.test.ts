// A server gets the whole folder with the person's yes and nothing before it, and nothing more once it is removed
// (whole-folder.md §1, §2 and §4). Real routes and sockets.
import { reset } from "cloudflare:test";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { Route } from "../src/control/http.ts";
import { symlinkContentIdOf } from "../../contracts/ts/src/files-service.ts";
import { ROUTES_WITHOUT_YES } from "../src/control/whole-folder.ts";
import { base64url, randomBytes } from "../src/lib/crypto.ts";
import { newId } from "../src/lib/ids.ts";
import { bootstrap, call, connect, device, fails, key, ok, received, saysYes, sleep, webLogin, yes, type Deployment, type Json, type Peer } from "./helpers/client.ts";
import { order } from "./helpers/orders.ts";
import { withApp } from "./helpers/power.ts";
import { asRelease, setVars } from "./helpers/release-hub.ts";
import { expectFits } from "./helpers/schema.ts";

const INFO = { appVersion: "0.2.0", os: "linux", arch: "amd64" };
const ADDRESS = "sam@gpu-box";
let dep: Deployment;
let peers: Peer[] = [];
let commits = 0;
let asBefore: () => void;

const laptop = () => ({ token: dep.laptop.token });
const code = (body: Json = {}) => call("POST", "/v1/enrollment-codes", laptop(), { kind: "machine", for: "new", via: "ssh", name: "gpu-box", address: ADDRESS, ...body });
async function server(body: Json = {}): Promise<{ id: string; token: string }> {
  const made = await ok(code(body), 201);
  const r = await ok(call("POST", "/v1/enroll", {}, { code: made.code, ...INFO, claim: base64url(randomBytes(32)) }), 201);
  return { id: r.device.deviceId, token: r.token };
}
async function on(token: string, role: "laptop" | "machine" = "machine", extra: Json = {}) {
  const d = await device(token, role, { capabilities: ["power", "ports", "data", "job_start", "keep_here"], ...extra });
  peers.push(d.peer);
  return d;
}
const status = (who = laptop() as Json): Promise<Json> => ok(call("GET", "/v1/status", who));
const shown = async (id: string): Promise<Json> => (await status()).devices.find((d: Json) => d.deviceId === id);
const index = (token: string) => call("GET", `/v1/ns/${dep.space.spaceId}/index`, { token });
const folder = (path: string) => ok(call("POST", `/v1/ns/${dep.space.spaceId}/commit`, laptop(), { idempotencyKey: key(++commits), changes: [{ op: "mkdir", path, base: { absent: true }, mtimeMs: 1 }] }));
const JOB = `job_${"0".repeat(25)}1`;
const start = (id: string) =>
  call("PUT", `/v1/devices/${id}/jobs/${JOB}`, laptop(), order(dep.laptop.device.deviceId, id, JOB, Date.now(), { spaceId: dep.space.spaceId, cwd: "", command: "true", seq: 0 }));

beforeEach(async () => {
  await reset();
  asBefore = asRelease((app) => setVars(app, { LUNAFOLD_MACHINE_PROVIDER: "none" }));
  yes.given = false;
  dep = await bootstrap("none");
});
afterEach(() => {
  for (const p of peers) p.close();
  peers = [];
  yes.given = true;
  asBefore();
});

describe("without the yes", () => {
  it("every route but seven is closed for the server, whatever is added later", async () => {
    const s = await server();
    const open = await withApp((app) =>
      (app as unknown as { routes: Route[] }).routes.filter((r) => r.allow.includes("machine")).map((r) => ({ method: r.method, path: `/${r.pattern.join("/")}` })),
    );
    expect(open.length).toBeGreaterThan(30);
    for (const { method, path } of open) {
      if (ROUTES_WITHOUT_YES.includes(`${method} ${path}`)) continue;
      const to = path.replace("{ns}", dep.space.spaceId).replace(/\{\w+\}/g, s.id);
      const res = await call(method, to, { token: s.token }, method === "GET" || method === "DELETE" ? undefined : {});
      const said = (await res.json()) as Json;
      // Without sessions of our own some are closed for every server.
      expect([res.status, said.error?.code ?? said.code], `${method} ${path}`).toEqual([403, "forbidden"]);
    }
  });

  it("its welcome does not say the yes, and nothing that names a file, a value or a command comes to it", async () => {
    const s = await server();
    const { peer, welcome } = await on(s.token);
    expectFits(welcome, "DeviceWelcomeMsg", "stream.json");
    expect(welcome).not.toHaveProperty("wholeFolder");
    expect(welcome).not.toHaveProperty("kept");
    await folder("work");
    await fails(start(s.id), 409, "machine_unavailable");
    await sleep(50);
    for (const type of ["sync.head", "values.changed", "job.start", "forwards.changed", "lock.changed"]) expect(await received(peer, type), type).toEqual([]);
    const refused = await peer.request({ type: "lease.renew", leases: [] });
    expect(refused).toMatchObject({ type: "error", code: "forbidden", details: { reason: "waits_for_yes" } });
  });

  it("everybody sees that it waits, and only a server is not told the address", async () => {
    const s = await server();
    await on(s.token);
    const d = await shown(s.id);
    expect(d.waitsForYes).toEqual({ address: ADDRESS });
    expectFits(d, "Device", "files-api.json");
    const all = await ok(call("GET", "/v1/devices", { token: s.token }));
    expect(all.devices.find((x: Json) => x.deviceId === s.id).waitsForYes).toEqual({});
    expect((await status()).machines[0].state).toBe("ready");
  });

  it("a start names the reason and the address for the command that asks", async () => {
    const s = await server();
    await on(s.token);
    expect((await fails(start(s.id), 409, "machine_unavailable")).details).toMatchObject({ reason: "waits_for_yes", address: ADDRESS, asked: false });
  });
});

describe("the yes", () => {
  it("with the code: the server has it from its first hello", async () => {
    const s = await server({ wholeFolder: true });
    const { welcome } = await on(s.token);
    expect(welcome.wholeFolder).toBe(true);
    expect(await shown(s.id)).not.toHaveProperty("waitsForYes");
    await ok(index(s.token));
  });

  it("later, for one that is connected: its connection ends, and the next welcome says so", async () => {
    const s = await server();
    const { peer } = await on(s.token);
    await fails(index(s.token), 403, "forbidden");
    await saysYes(dep, s.id);
    await peer.waitClosed();
    expect((await on(s.token)).welcome.wholeFolder).toBe(true);
    await ok(index(s.token));
    await saysYes(dep, s.id); // once more changes nothing
  });

  it("comes from a computer: no page and no server can say it", async () => {
    const s = await server();
    const other = await server({ wholeFolder: true, address: "sam@other" });
    const web = await webLogin(dep.admin.token);
    await fails(call("POST", `/v1/devices/${s.id}/whole-folder`, { cookie: web.cookie }), 403, "forbidden");
    for (const { token } of [s, other]) await fails(call("POST", `/v1/devices/${s.id}/whole-folder`, { token }), 403, "forbidden");
    await fails(call("POST", `/v1/devices/${dep.laptop.device.deviceId}/whole-folder`, laptop()), 404, "not_found");
    expect((await shown(s.id)).waitsForYes).toEqual({ address: ADDRESS });
  });

  it("is for that server: one that takes its place with an admin's code waits", async () => {
    const s = await server({ wholeFolder: true });
    await on(s.token);
    const again = await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "gpu-box", deviceId: s.id }), 201);
    const r = await ok(call("POST", "/v1/enroll", {}, { code: again.code, ...INFO }), 201);
    expect(r.device.deviceId).toBe(s.id);
    await fails(index(r.token), 403, "forbidden");
  });

  it("a server from before the yes waits too, and what it has said of its files stays", async () => {
    const s = await server({ wholeFolder: true });
    await withApp((app) => {
      const { wholeFolder: _none, ...old } = app.devices.get(s.id)!;
      app.devices.save(old);
    });
    await fails(index(s.token), 403, "forbidden");
    expect((await shown(s.id)).waitsForYes).toEqual({ address: ADDRESS });
  });
});

describe("what it gets, in numbers", () => {
  it("counts the projects of all folders, and a private one is in no number", async () => {
    for (const p of ["api", "api/.git", "api/.git/objects", "web", "web/.git", "web/.git/objects", "notes"]) await folder(p);
    const s = await status();
    expect(s.folder).toEqual({ projects: 2, bytes: 0 });
    expectFits(s, "DeploymentStatus", "files-api.json");
    // A link of ten bytes in each of two projects, and one of the two becomes private.
    const ns = `/v1/ns/${dep.space.spaceId}`;
    const target = "0123456789";
    const link = async (path: string) => ({ op: "put", path, base: { absent: true }, kind: "symlink", mtimeMs: 1, target, contentId: await symlinkContentIdOf(target) });
    await ok(call("POST", `${ns}/commit`, laptop(), { idempotencyKey: key(++commits), changes: [await link("api/a"), await link("web/a")] }));
    expect((await status()).folder).toEqual({ projects: 2, bytes: 20 });
    const seenSeq = (await status()).sync.namespaces.find((x: Json) => x.namespace === dep.space.spaceId).headSeq;
    const kept = newId("kep_");
    await ok(call("PUT", `${ns}/keep/${kept}`, laptop(), { path: "web", seenSeq }));
    expect((await status()).folder).toEqual({ projects: 1, bytes: 10 });
    await ok(call("DELETE", `${ns}/keep/${kept}`, laptop()));
    expect((await status()).folder).toEqual({ projects: 2, bytes: 20 });
  });

  it("a server without the room says both numbers", async () => {
    const s = await server({ wholeFolder: true });
    const { peer } = await on(s.token);
    const namespace = {
      namespace: dep.space.spaceId, appliedSeq: 0, pendingUploads: 0, pendingDownloads: 0, state: "paused", pausedReason: "space_too_large",
      lastError: { code: "insufficient_storage", message: "x", retryable: false, details: { spaceBytes: 2_100_000_000, freeBytes: 3_000_000_000, limitName: "machineSpaceMaxPercent" } },
    };
    peer.send({ type: "device.status", status: { sync: { state: "paused", namespaces: [namespace], guards: [] }, agents: [], diskFreeBytes: 3e9, uptimeS: 1, warnings: [] } });
    await peer.request({ type: "lease.renew", leases: [] });
    const d = await shown(s.id);
    expect(d.fileSync).toMatchObject({ state: "paused", pausedReason: "space_too_large", noRoom: { spaceBytes: 2_100_000_000, freeBytes: 3_000_000_000 } });
    expectFits(d, "Device", "files-api.json");
  });
});

describe("after Remove", () => {
  it("the old key opens nothing: no route, no connection, no value, also a day later", async () => {
    const s = await server({ wholeFolder: true });
    const { peer } = await on(s.token);
    await ok(call("DELETE", `/v1/devices/${s.id}`, { token: dep.admin.token }), 204);
    await peer.waitClosed();
    await folder("later");
    for (const days of [0, 1]) {
      await withApp(async (app) => expect(app.devices.get(s.id)?.revokedAt).not.toBeNull());
      if (days > 0) await withApp((app) => app.maintenance.run?.(Date.now() + 86_400_000));
      const open = await withApp((app) =>
        (app as unknown as { routes: Route[] }).routes.filter((r) => r.allow.includes("machine")).map((r) => ({ method: r.method, path: `/${r.pattern.join("/")}` })),
      );
      for (const { method, path } of open) {
        const to = path.replace("{ns}", dep.space.spaceId).replace(/\{\w+\}/g, s.id);
        const res = await call(method, to, { token: s.token }, method === "GET" || method === "DELETE" ? undefined : {});
        expect(res.status, `${method} ${path}`).toBe(401);
        await res.body?.cancel();
      }
      await expect(connect("/v1/ws/device", { token: s.token })).rejects.toThrow();
      await fails(start(s.id), 404, "not_found");
    }
    await fails(call("POST", `/v1/devices/${s.id}/whole-folder`, laptop()), 404, "not_found");
  });
});
