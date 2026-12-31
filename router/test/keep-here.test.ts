// Folders that are kept on one computer (keep-here.md §5 to §8, files-api.md §6.2, state.md §11.3) through the real hub: real
// sockets, routes and tables under a fake clock, with two computers and a server that say only what a test tells them.
import { evictDurableObject, reset, runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex } from "../../contracts/ts/src/files-service.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { WITH_LIST } from "../src/control/doors.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { newId } from "../src/lib/ids.ts";
import { bootstrap, call, device, fails, key, ok, received, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { GB, put as big, report } from "./helpers/data.ts";
import { joinComputer } from "./helpers/join.ts";
import { answer, order, said as saidIn } from "./helpers/orders.ts";
import { expectFits } from "./helpers/schema.ts";

const MIN = 60_000;
const DAY = 86_400_000;
const enc = new TextEncoder();
const clock = { t: 0 };
const vars = env as unknown as { LUNAFOLD_PLAN: string };
const plan = vars.LUNAFOLD_PLAN;
const capabilities = ["keep_here", "jobs", "job_start", "data", "data_relay"];
const paths = (dir = "/Users/me/dev") => ({ paths: { home: "/Users/me", spaces: { [space]: dir } } });

/** What a device says beside the end of its session. */
const RELEASE = { continuation: { needed: false, reason: "none", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null }, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } };

let dep: Deployment;
let web: Web;
let space = "";
let n = 0;
/** `air` is another computer, `gpu` a server. */
let id: { mac: string; air: string; gpu: string };
let token: { mac: string; air: string; gpu: string };
let mac: Peer;
let air: Peer;
let gpu: Peer;

const stub = () => env.CONTROL.getByName("control");
const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), (c: Control) => fn((c as unknown as { app: App }).app)) as Promise<T>;
const as = (who: keyof typeof token): Who => ({ token: token[who] });
const owner = (): Who => ({ cookie: web.cookie });
const files = (path: string) => expect.objectContaining({ path });

const connectMac = async (more: Json = {}) => (await device(token.mac, "laptop", { capabilities, ...paths(), ...more })).peer;
const connectAir = async (more: Json = {}) => device(token.air, "laptop", { capabilities, ...paths(), ...more });
const connectGpu = async (more: Json = {}) => device(token.gpu, "machine", { capabilities, os: "linux", ...more });
async function leaves(p: Peer, deviceId: string): Promise<void> {
  p.close();
  await vi.waitFor(() => withApp((app) => expect(app.hub.connected(deviceId)).toBe(false)), { interval: 5, timeout: 20_000 });
}
/** A computer asks the server for a command, and what the server says to it. */
const starts = (who: "mac" | "air", cwd: string, jobId: string) =>
  call("PUT", `/v1/devices/${id.gpu}/jobs/${jobId}`, as(who), order(id[who], id.gpu, jobId, clock.t, { spaceId: space, cwd, command: "npm test", seq: 1 }));
const takes = (asked: Json, result: Json) => gpu.send({ type: "ack", replyTo: asked.id, result: answer(id.gpu, asked, "start", clock.t, result) });
/** The hub sleeps, and wakes for the next request. */
const sleeps = () => evictDurableObject(stub());

/** A put of this text at `path`, whatever is there. */
async function file(path: string, text = path, base: Json = { any: true }): Promise<Json> {
  const bytes = enc.encode(text);
  const sha256 = await sha256Hex(bytes);
  await (await call("PUT", `/v1/blobs/${sha256}`, as("mac"), bytes, { "Content-Type": "application/octet-stream" })).text();
  const chunks = [{ sha256, size: bytes.byteLength }];
  return { op: "put", path, base, kind: "file", mtimeMs: 1_765_000_000_000, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
}
const mkdir = (path: string): Json => ({ op: "mkdir", path, base: { any: true }, mtimeMs: 1_765_000_000_000 });
const remove = (path: string): Json => ({ op: "delete", path, base: { any: true }, recursive: true });
const commit = (who: Who, changes: Json[], more: Json = {}, ns = space) => {
  const { options, ...rest } = more;
  return call("POST", `/v1/ns/${ns}/commit`, who, { idempotencyKey: key(++n), changes, options: { autoParents: true, ...options }, ...rest });
};
const head = (ns = space) => withApp((app) => app.files.nsRow(ns)!.head_seq);
const tree = (ns = space) => withApp((app) => app.db.all<Json>("SELECT * FROM dirent WHERE ns = ? ORDER BY dir, shard", ns));

const kept = () => newId("kep_");
async function keep(who: Who, path: string, keptId = kept(), seenSeq?: number, ns = space): Promise<Response> {
  return call("PUT", `/v1/ns/${ns}/keep/${keptId}`, who, { path, seenSeq: seenSeq ?? (await head(ns)) });
}
const again = (who: Who, keptId: string, ns = space) => call("DELETE", `/v1/ns/${ns}/keep/${keptId}`, who);
/** Keeps it on the Mac; its id. */
async function closes(path: string, ns = space): Promise<string> {
  const keptId = kept();
  const answer = await ok(keep(as("mac"), path, keptId, undefined, ns));
  expectFits(answer, "KeepResponse", "files-api.json");
  return keptId;
}
const list = () => withApp((app) => ({ rev: app.db.getMeta<number>("kept_rev") ?? 0, paths: app.db.all<{ data: string }>("SELECT data FROM kept").map((r) => (JSON.parse(r.data) as Json).path).sort() }));

/** The change is refused for the folder that is kept, and nothing of it is done. */
async function shut(change: () => Promise<Response>, path: string, about?: string, ns = space): Promise<Json> {
  const [before, was] = [await tree(ns), await head(ns)];
  const { details, retryable } = await fails(change(), 423, "locked");
  expect(retryable, "nobody sends it again and again").toBe(false);
  expectFits(details.lock, "Lock", "state.json");
  expect(details.lock).toMatchObject({ kept: true, path, namespace: ns, token: null, holder: { kind: "device", id: id.mac } });
  if (about !== undefined) expect(details.path).toBe(about);
  expect(await tree(ns)).toEqual(before);
  expect(await head(ns)).toBe(was);
  return details.lock;
}

const projects = (who: Who = owner(), query = "") => ok(call("GET", `/v1/projects${query}`, who));
const roots = (answer: Json): string[] => answer.projects.map((p: Json) => p.root).sort();
const says = (p: Peer, more: Json = {}) => p.send({ type: "device.status", status: { sync: { state: "idle", namespaces: [], guards: [] }, agents: [], diskFreeBytes: null, uptimeS: 1, warnings: [], ...more } });
/** The device's next status, and the hub has it. */
async function status(p: Peer, more: Json = {}): Promise<void> {
  clock.t += DEFAULTS.deviceStatusMinIntervalMs;
  says(p, more);
  await received(p, "none");
}
const job = (more: Json = {}): Json => ({ jobId: "job_01m9zkxhfgt1v2w3x4y5z60001", spaceId: space, cwd: "shop", startedAt: clock.t, endedAt: null, name: "npm test", from: { deviceId: id.mac }, ...more });

beforeEach(async () => {
  await reset();
  vars.LUNAFOLD_PLAN = plan;
  clock.t = Date.now() + 365 * DAY;
  setClock(() => clock.t);
  const fake = new FakeMachineProvider("fly", "paid");
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  space = dep.space.spaceId;
  web = await webLogin(dep.admin.token);
  const joined = await joinComputer(web, "Air");
  id = { mac: dep.laptop.device.deviceId, air: joined.device.deviceId, gpu: dep.machine.device.deviceId };
  token = { mac: dep.laptop.token, air: joined.token, gpu: dep.machine.token };
  mac = await connectMac();
  air = (await connectAir()).peer;
  gpu = (await connectGpu()).peer;
  // Three projects of the same size. `shop-old` begins like `shop` and is another folder.
  const all = ["shop", "shop-old", "blog"].flatMap((p) => [`${p}/.git/HEAD`, `${p}/src/a.ts`, `${p}/notes.md`]);
  await ok(commit(as("mac"), await Promise.all(all.map((p) => file(p)))));
});
afterEach(() => {
  for (const p of [mac, air, gpu]) p.close();
});
afterAll(() => {
  vars.LUNAFOLD_PLAN = plan;
  setClock(null);
  setProviderFactory(null);
});

describe("who may close and open a folder", () => {
  it("closes it for a computer and opens it for any other one", async () => {
    const keptId = await closes("shop");
    expect(await list()).toEqual({ rev: 1, paths: ["shop"] });
    expect(await ok(again(as("air"), keptId))).toEqual({ rev: 2 });
    expect(await list()).toEqual({ rev: 2, paths: [] });
  });

  it("refuses a server, a page, the admin key, an app password and nobody", async () => {
    const { password } = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
    const keptId = await closes("shop");
    const others: [Who, number, string][] = [
      [as("gpu"), 403, "forbidden"],
      [owner(), 403, "forbidden"],
      [{ token: dep.admin.token }, 403, "forbidden"],
      [{ basic: `me:${password}` }, 401, "unauthorized"],
      [{}, 401, "unauthorized"],
    ];
    for (const [who, code, word] of others) {
      await fails(keep(who, "blog"), code, word);
      await fails(again(who, keptId), code, word);
    }
    expect(await list()).toEqual({ rev: 1, paths: ["shop"] });
  });

  it("lets only a page ask a computer to keep a project", async () => {
    const { password } = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
    const shop = (await projects()).projects.find((p: Json) => p.root === "shop").projectId;
    const ask = (who: Who) => call("POST", `/v1/projects/${shop}/keep`, who, { deviceId: id.mac });
    for (const who of [as("mac"), as("air"), as("gpu"), { token: dep.admin.token }]) await fails(ask(who), 403, "forbidden");
    for (const who of [{ basic: `me:${password}` }, {}]) await fails(ask(who), 401, "unauthorized");
    expect(await received(mac, "folder.keep")).toEqual([]);
  });

  it("takes nothing from a computer that was removed, and what it closed stays closed until another one opens it", async () => {
    const keptId = kept();
    await ok(keep(as("air"), "shop", keptId));
    await ok(call("DELETE", `/v1/devices/${id.air}`, { token: dep.admin.token }), 204);
    await fails(keep(as("air"), "blog"), 401, "unauthorized");
    await fails(again(as("air"), keptId), 401, "unauthorized");
    await fails(commit(as("mac"), [await file("shop/src/a.ts", "new")]), 423, "locked");
    expect(await list()).toEqual({ rev: 1, paths: ["shop"] });
    await ok(again(as("mac"), keptId));
    await ok(commit(as("mac"), [await file("shop/src/a.ts", "new")]));
  });

  it("checks the shape of what it is asked", async () => {
    const at = await head();
    const asks = (path: string, body: unknown, ns = space) => call("PUT", `/v1/ns/${ns}/keep/${path}`, as("mac"), body);
    expect((await fails(asks("kep_short", { path: "shop", seenSeq: at }), 422, "invalid_request")).details.field).toBe("id");
    for (const path of ["", "/shop", "shop/", "shop/../blog", "."]) expect((await fails(asks(kept(), { path, seenSeq: at }), 422, "invalid_request")).details.field).toBe("path");
    for (const seenSeq of [undefined, -1, "7", 1.5]) expect((await fails(asks(kept(), { path: "shop", seenSeq }), 422, "invalid_request")).details.field).toBe("seenSeq");
    await fails(asks(kept(), { path: "shop", seenSeq: at }, "agt_claude"), 404, "not_found");
    await fails(asks(kept(), { path: "shop", seenSeq: at }, "spc_01m9zkxhfgt1v2w3x4y5z6a7b8"), 404, "not_found");
    expect(await list()).toEqual({ rev: 0, paths: [] });
  });
});

describe("twice and out of order", () => {
  it("gives the same answer to the same id, and refuses it for another folder", async () => {
    const keptId = kept();
    const first = await ok(keep(as("mac"), "shop", keptId));
    expect(await ok(keep(as("mac"), "shop", keptId))).toEqual(first);
    // Also when the caller does not know yet what the hub has: it is closed already.
    expect(await ok(keep(as("mac"), "shop", keptId, 0))).toEqual(first);
    expect((await fails(keep(as("mac"), "blog", keptId), 422, "invalid_request")).details).toEqual({ field: "id", reason: "taken" });
    expect(await list()).toEqual({ rev: 1, paths: ["shop"] });
    expect(await received(air, "folder.kept")).toHaveLength(1);
  });

  it("opens twice, and before it was closed, with the same answer", async () => {
    expect(await ok(again(as("mac"), kept()))).toEqual({ rev: 0 });
    const keptId = await closes("shop");
    expect(await ok(again(as("mac"), keptId))).toEqual({ rev: 2 });
    expect(await ok(again(as("air"), keptId))).toEqual({ rev: 2 });
    expect(await received(air, "folder.kept")).toHaveLength(2);
    expect(await received(air, "lock.changed")).toHaveLength(1);
  });

  it("keeps the first row when two computers close one folder at once", async () => {
    const [a, b] = [kept(), kept()];
    const answers = await Promise.all([keep(as("mac"), "shop", a), keep(as("air"), "shop", b)].map((r) => ok(r)));
    expect(answers).toEqual([{ rev: 1 }, { rev: 1 }]);
    const { kept: rows } = await projects();
    expect(rows).toHaveLength(1);
    // The one that came second opens nothing with its own id.
    const [first, second] = rows[0].id === a ? [a, b] : [b, a];
    expect(await ok(again(as("mac"), second))).toEqual({ rev: 1 });
    expect(await list()).toEqual({ rev: 1, paths: ["shop"] });
    await ok(again(as("mac"), first));
    expect((await list()).paths).toEqual([]);
  });

  it("takes a folder again that was opened, and the project has the id that it had", async () => {
    const before = (await projects()).projects;
    const first = await closes("shop");
    await ok(again(as("mac"), first));
    expect((await projects()).projects.map((p: Json) => p.projectId).sort()).toEqual(before.map((p: Json) => p.projectId).sort());
    const second = await closes("shop");
    expect((await projects()).kept.map((k: Json) => k.id)).toEqual([second]);
  });
});

describe("while a folder is closed", () => {
  it("refuses every change at or below it, from a computer, a server and a page, and none beside it", async () => {
    await closes("shop");
    for (const who of [as("mac"), as("air"), as("gpu"), owner()]) {
      const lock = await shut(async () => commit(who, [await file("shop/src/a.ts", "new")]), "shop", "shop/src/a.ts");
      expect(lock.expiresAt).toBeGreaterThan(clock.t);
      await shut(async () => commit(who, [await file("shop/new/b.ts")]), "shop", "shop/new/b.ts");
      await shut(() => commit(who, [mkdir("shop/dir")]), "shop", "shop/dir");
      await shut(() => commit(who, [remove("shop/notes.md")]), "shop", "shop/notes.md");
      if (who.cookie === undefined) await shut(() => commit(who, [remove("shop")]), "shop", "shop"); // a page deletes no repository
    }
    await ok(commit(as("air"), [await file("shop-old/notes.md", "new"), await file("blog/notes.md", "new"), await file("shopping.md")]));
  });

  it("names the closed folder for a commit with one path below it and one beside it, and does nothing of it", async () => {
    await closes("shop");
    await shut(async () => commit(as("air"), [await file("blog/notes.md", "new"), await file("shop/notes.md", "new")]), "shop", "shop/notes.md");
    await shut(async () => commit(as("air"), [await file("shop/notes.md", "new"), await file("blog/notes.md", "new")]), "shop", "shop/notes.md");
  });

  it("makes no conflict copy", async () => {
    await closes("shop");
    await shut(async () => commit(as("air"), [await file("shop/notes.md", "new", { version: 1 })], { options: { onConflict: "conflict_copy" } }), "shop", "shop/notes.md");
  });

  it("refuses a move and a copy into it, out of it and of a folder around it", async () => {
    await ok(commit(as("mac"), [await file("work/api/main.go"), await file("work/api/in/deep.go"), await file("work/other.md")]));
    await closes("work/api");
    const move = (from: string, to: string): Json => ({ op: "move", from, to, base: { any: true }, toBase: { any: true } });
    const copy = (from: string, to: string): Json => ({ op: "copy", from, to, toBase: { any: true } });
    for (const who of [as("air"), owner()]) {
      await shut(() => commit(who, [move("blog/notes.md", "work/api/notes.md")]), "work/api", "work/api/notes.md");
      await shut(() => commit(who, [move("work/api/main.go", "blog/main.go")]), "work/api", "work/api/main.go");
      await shut(() => commit(who, [move("work/api", "blog/api")]), "work/api", "work/api");
      await shut(() => commit(who, [move("work", "life")]), "work/api", "work");
      await shut(() => commit(who, [remove("work")]), "work/api", "work");
      await shut(() => commit(who, [copy("blog/notes.md", "work/api/notes.md")]), "work/api", "work/api/notes.md");
      await shut(() => commit(who, [copy("blog/src", "work/api")]), "work/api", "work/api");
    }
    // Beside it in the same folder, and a copy that only reads it.
    await ok(commit(as("air"), [move("work/other.md", "work/more.md")]));
    await ok(commit(as("air"), [copy("work/api/main.go", "blog/main.go")]));
  });

  it("refuses to bring an older version back into it, alone or with the folder around it, and to purge there", async () => {
    await ok(commit(as("mac"), [await file("work/api/main.go", "one"), await file("work/other.md")]));
    const seq = await head();
    await ok(commit(as("mac"), [await file("work/api/main.go", "two")]));
    const keptId = await closes("work/api");
    const restore = (who: Who, body: Json) => call("POST", `/v1/ns/${space}/restore`, who, { idempotencyKey: key(++n), seq, ...body });
    for (const who of [as("air"), owner()]) {
      await shut(() => restore(who, { path: "work/api/main.go" }), "work/api", "work/api/main.go");
      await shut(() => restore(who, { path: "work/other.md", to: "work/api/other.md" }), "work/api", "work/api/other.md");
      await shut(() => restore(who, { path: "work/api", recursive: true }), "work/api");
    }
    await stepUp(web);
    const purge = (path: string) => call("POST", `/v1/ns/${space}/purge`, owner(), { idempotencyKey: key(++n), paths: [path] });
    await shut(() => purge("work/api/main.go"), "work/api", "work/api/main.go");
    await shut(() => purge("work"), "work/api", "work");
    await ok(purge("blog/notes.md"));
    await ok(again(as("mac"), keptId));
    await ok(restore(owner(), { path: "work/api/main.go" }));
  });

  it("refuses WebDAV: a put, a new folder, a delete, a move, a copy and a property", async () => {
    const { password } = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
    const url = (path: string) => `https://lunafold.example/dav/${dep.space.davName}/${path}`; // it answers on https alone
    const to = (path: string) => ({ Destination: url(path), Overwrite: "T" });
    const dav = async (method: string, path: string, headers: Record<string, string> = {}, body?: Uint8Array<ArrayBuffer>) => {
      const res = await exports.default.fetch(new Request(url(path), { method, headers: { Authorization: `Basic ${btoa(`me:${password}`)}`, ...headers }, body: body ?? null }));
      await res.text();
      return res.status;
    };
    await closes("shop");
    const before = await tree();
    const text = enc.encode("by the Finder");
    const props = enc.encode('<?xml version="1.0"?><D:propertyupdate xmlns:D="DAV:" xmlns:Z="urn:z"><D:set><D:prop><Z:color>red</Z:color></D:prop></D:set></D:propertyupdate>');
    const answers = {
      put: await dav("PUT", "shop/notes.md", {}, text),
      mkcol: await dav("MKCOL", "shop/dir/"),
      delete: await dav("DELETE", "shop/notes.md"),
      folder: await dav("DELETE", "shop/src/"),
      move: await dav("MOVE", "blog/notes.md", to("shop/moved.md")),
      out: await dav("MOVE", "shop/notes.md", to("blog/moved.md")),
      copy: await dav("COPY", "blog/notes.md", to("shop/copy.md")),
      property: await dav("PROPPATCH", "shop/notes.md", { "Content-Type": "application/xml" }, props),
    };
    expect(answers).toEqual({ put: 423, mkcol: 423, delete: 423, folder: 423, move: 423, out: 423, copy: 423, property: 423 });
    expect(await tree()).toEqual(before);
    // It can be read, and the folder beside it takes a file.
    expect(await dav("GET", "shop/notes.md")).toBe(200);
    expect(await dav("PUT", "blog/finder.md", {}, text)).toBe(201);
  });

  it("opens it for no force, no lock token and no lock of the caller", async () => {
    const lock = await ok(call("POST", `/v1/ns/${space}/locks`, as("mac"), { path: "shop", depth: "infinity", reason: "user", timeoutS: 3600 }), 201);
    await closes("shop");
    const change = await file("shop/notes.md", "new");
    await shut(() => commit(owner(), [change], { options: { force: true } }), "shop");
    await shut(() => commit(as("mac"), [change], { options: { lockTokens: [lock.token] } }), "shop");
  });

  it("asks again about a delete that waited for the owner's yes", async () => {
    const many = await Promise.all(Array.from({ length: 60 }, (_, i) => file(`shop/data/f${i}.txt`)));
    await ok(commit(as("gpu"), many));
    const { details } = await fails(commit(as("mac"), [remove("shop/data")]), 409, "mass_delete_guard");
    const keptId = await closes("shop");
    const yes = () => call("POST", `/v1/guards/${details.confirmationId}/confirm`, owner(), {});
    await shut(yes, "shop", "shop/data");
    // The question stays, and is answered once the folder syncs again.
    await ok(again(as("mac"), keptId));
    expect((await ok(yes())).guard.state).toBe("confirmed");
  });

  it("answers a commit that it had taken before with what it had said", async () => {
    const body = { idempotencyKey: key(++n), changes: [await file("shop/notes.md", "last")], options: { autoParents: true } };
    const send = () => call("POST", `/v1/ns/${space}/commit`, as("air"), body);
    const first = await ok(send());
    await closes("shop");
    expect((await ok(send())).seq).toBe(first.seq);
  });

  it("compares names as the space does", async () => {
    await closes("shop");
    await shut(async () => commit(as("air"), [await file("SHOP/notes.md", "new")]), "shop");
    const { spaceId } = await ok(call("POST", "/v1/spaces", owner(), { name: "Linux", caseInsensitive: false }), 201);
    await ok(commit(as("mac"), [await file("shop/a.md"), await file("Shop/a.md")], {}, spaceId));
    await closes("shop", spaceId);
    await ok(commit(as("air"), [await file("Shop/a.md", "new")], {}, spaceId));
    await shut(async () => commit(as("air"), [await file("shop/a.md", "new")], {}, spaceId), "shop", "shop/a.md", spaceId);
  });

  it("reads it as before on a computer and on a page", async () => {
    await closes("shop");
    for (const who of [as("air"), as("mac"), owner()]) {
      const entry = await ok(call("GET", `/v1/ns/${space}/entry?path=shop/notes.md`, who));
      expect(entry.path ?? entry.entry.path).toBe("shop/notes.md");
      const res = await call("GET", `/v1/ns/${space}/file?path=shop/notes.md`, who);
      expect([res.status, await res.text()]).toEqual([200, "shop/notes.md"]);
      expect((await ok(call("GET", `/v1/ns/${space}/history?path=shop/notes.md`, who))).versions).toHaveLength(1);
    }
    const index = await ok(call("GET", `/v1/ns/${space}/index`, as("air")));
    expect(index.entries).toContainEqual(files("shop/notes.md"));
    expect(index).not.toHaveProperty("kept");
  });
});

describe("a server and a folder that is kept on one computer", () => {
  /** The doors of a server that take or give no path of a file, and why. */
  const NO_PATH: Record<string, string> = {
    "GET /v1/health": "nothing", "GET /v1/settings": "the hub's own", "GET /v1/mode": "the hub's own", "GET /v1/devices": "machines", "GET /v1/machine": "a machine",
    "GET /v1/trust": "signed texts", "GET /v1/blobs/{sha256}": "a hash", "POST /v1/blobs/batch-get": "hashes", "PUT /v1/blobs/{sha256}": "a hash", "POST /v1/blobs/batch": "hashes",
    "POST /v1/blobs/missing": "hashes", "GET /v1/devices/{deviceId}/jobs/{jobId}/output": "a job of its own",
    "GET /v1/data/missing": "its own copies, sleeps", "POST /v1/data/bring": "sleeps",
  };
  /** In these tests a server may restore and lock too: the doors that a list of machines closes. */
  const ns = "/v1/ns/{ns}";
  const ONE = ["entry?path=", "entry?chunks=1&path=", "entry?atSeq=2&path=", "file?path=", "file?atSeq=2&path=", "zip?path=", "entries?path=", "history?path="];
  const MANY = [
    `${ns}/index`, `${ns}/index?prefix=shop`, `${ns}/index?within=["shop","blog"]`, `${ns}/changes?since=0`, `${ns}/changes?since=0&compact=1`, `${ns}/changes?since=0&within=["shop"]`,
    `${ns}/entries?path=`, `${ns}/zip?path=`, `${ns}/deleted`, `${ns}/deleted?prefix=shop&chunks=1`, `${ns}/locks`, `${ns}/locks?prefix=shop`, `${ns}/conflicts`,
  ];
  const ALSO = ["/v1/status", "/v1/spaces", "/v1/projects", "/v1/guards", "/v1/jobs", "/v1/values/mine"];
  const at = (path: string) => path.replace("{ns}", space).replace(/=(\[.*\])/, (_, l: string) => `=${encodeURIComponent(l)}`);
  /** The whole answer as text, a zip too, without the names of the closed folders that everybody hears. */
  async function get(who: Who, path: string): Promise<[number, string]> {
    const res = await call("GET", at(path), who);
    const text = new TextDecoder("latin1").decode(await res.arrayBuffer());
    if (!text.startsWith("{")) return [res.status, text];
    const { kept: _names, ...rest } = JSON.parse(text) as Json;
    return [res.status, JSON.stringify(rest)];
  }
  const hidden = /shop(?!-old)/i;

  /** A folder with all that a door could show: versions, a delete, a move out of it, a copy elsewhere, a lock and a delete that waits. */
  async function full(): Promise<Json> {
    await ok(commit(as("air"), [await file("shop/notes.md", "second"), await file("shop/old.md"), await file("shop/gone.md", "it moved out"), await file("blog/copy.md")]));
    await ok(commit(as("mac"), [remove("shop/old.md"), { op: "move", from: "shop/gone.md", to: "blog/came.md", base: { any: true } }], { message: "out of shop" }));
    const of = { path: "shop/notes.md", deviceName: "Air", at: clock.t };
    const { seq } = await ok(commit(as("air"), [{ ...(await file("blog/a copy.md")), conflictOf: of }, { ...(await file("shop/a copy.md")), conflictOf: of }]));
    expect(seq).toBe(await head());
    const lock = await ok(call("POST", `/v1/ns/${space}/locks`, as("mac"), { path: "shop/notes.md", reason: "user" }), 201);
    await ok(commit(as("gpu"), await Promise.all(Array.from({ length: DEFAULTS.massDeleteMinFiles + 1 }, (_, i) => file(`shop/many/${i}.txt`)))));
    await fails(commit(as("mac"), [remove("shop/many")]), 409, "mass_delete_guard");
    return lock;
  }

  it("gets the answer of a path that never was, at every door", async () => {
    await full();
    const paths = ["shop", "shop/notes.md", "shop/src", "shop/old.md", "shop/gone.md", "SHOP/notes.md", "shop/many/1.txt"];
    const open = new Map(await Promise.all(MANY.map(async (p) => [p, await get(as("gpu"), p)] as const)));
    for (const [p, [status, text]] of open) expect([p, status, hidden.test(text)], "or this door proves nothing").toEqual([p, 200, true]);
    await closes("shop");
    for (const p of paths) {
      for (const door of ONE) {
        const [seen, never] = [await get(as("gpu"), `${ns}/${door}${p}`), await get(as("gpu"), `${ns}/${door}${p.replace(/shop/i, "never")}`)];
        expect([door, p, ...seen]).toEqual([door, p, never[0], never[1].replaceAll("never", p.slice(0, 4))]);
        expect(await get(as("air"), `${ns}/${door}${p}`), "a computer reads it").toEqual(await get(owner(), `${ns}/${door}${p}`));
      }
    }
    for (const p of [...MANY, ...ALSO]) {
      const [status, text] = await get(as("gpu"), p);
      expect([p, status, hidden.test(text)]).toEqual([p, 200, false]);
      if (MANY.includes(p)) expect([p, hidden.test((await get(as("air"), p))[1])], "a computer reads it").toEqual([p, true]);
    }
    // Every door of a server stands in one of the lists above, so that a new one is looked at.
    const walked = [...ONE.map((d) => `${ns}/${d}`), ...MANY, ...ALSO].map((p) => `GET ${p.split("?")[0]}`);
    const doors = [...WITH_LIST].filter(([, by]) => by.includes("server")).map(([name]) => name);
    expect(doors.filter((d) => !walked.includes(d) && NO_PATH[d] === undefined)).toEqual(["POST /v1/ns/{ns}/commit", "GET /v1/values/mine/copy"]);
  });

  it("names the closed folders beside what it leaves out, and to nobody else", async () => {
    const at = await head();
    await closes("shop");
    await closes("blog");
    for (const p of ["index", "index?prefix=shop", "index?limit=1", "changes?since=0", `changes?since=${at}`, "changes?since=0&limit=1"]) {
      const page = await ok(call("GET", `/v1/ns/${space}/${p}`, as("gpu")));
      expectFits(page, p.startsWith("index") ? "IndexPage" : "ChangesPage", p.startsWith("index") ? "files-api.json" : "state.json");
      expect([p, page.kept.toSorted()]).toEqual([p, ["blog", "shop"]]);
      for (const who of [as("air"), ...(p.startsWith("index") ? [] : [owner()])]) expect(await ok(call("GET", `/v1/ns/${space}/${p}`, who))).not.toHaveProperty("kept");
    }
    // The position goes on, so that a server does not ask for the same for ever.
    const page = await ok(call("GET", `/v1/ns/${space}/changes?since=0`, as("gpu")));
    expect([page.nextSince, page.hasMore, page.head]).toEqual([at, false, at]);
  });

  it("neither writes into it nor takes anything out of it", async () => {
    await full();
    await closes("shop");
    await shut(async () => commit(as("gpu"), [await file("shop/notes.md", "mine")]), "shop", "shop/notes.md");
    await shut(async () => commit(as("gpu"), [remove("shop")]), "shop");
    for (const op of ["copy", "move"]) {
      const lock = await shut(() => commit(as("gpu"), [{ op, from: "shop/notes.md", to: "blog/taken.md", base: { any: true } }]), "shop");
      expect(JSON.stringify(lock)).not.toContain("notes");
    }
    const same = async (ask: (path: string) => Promise<Response>) => {
      const [seen, never] = [await ask("shop/notes.md"), await ask("never/notes.md")];
      expect([seen.status, (await seen.text()).replaceAll("shop", "never")]).toEqual([never.status, await never.text()]);
      expect(seen.status).toBeGreaterThanOrEqual(400);
    };
    await same((path) => call("POST", `/v1/ns/${space}/restore`, as("gpu"), { idempotencyKey: key(++n), path, seq: 1, to: "blog/taken.md" }));
    await same((path) => call("POST", `/v1/ns/${space}/restore`, as("gpu"), { idempotencyKey: key(++n), path, seq: 1, to: "blog/taken", recursive: true }));
    await same((path) => call("POST", `/v1/ns/${space}/locks`, as("gpu"), { path, reason: "user" }));
  });

  it("hears its name and no path in it, also one that is added while it is closed", async () => {
    const lock = await full();
    for (const p of [air, gpu]) {
      await received(p, "none");
      p.messages.splice(0);
    }
    await closes("shop");
    await ok(call("DELETE", `/v1/ns/${space}/locks/${lock.lockId}`, as("mac")), 204);
    expect(await received(air, "lock.changed")).toMatchObject([{ path: "shop/notes.md", lock: null }]);
    await received(gpu, "none");
    const heard = JSON.stringify(gpu.messages);
    expect(heard).toContain('"path":"shop"');
    expect(heard).not.toMatch(/shop\//);
    await leaves(gpu, id.gpu);
    const { peer, welcome } = await connectGpu();
    gpu = peer;
    expect(welcome.kept.folders.map((k: Json) => k.path)).toEqual(["shop"]);
    expect(JSON.stringify(welcome)).not.toMatch(/shop\//);
  });

  it("gets the whole project once it syncs again", async () => {
    await full();
    const before = await Promise.all(MANY.map((p) => get(as("gpu"), p)));
    const keptId = await closes("shop");
    await ok(again(as("mac"), keptId));
    expect(await Promise.all(MANY.map((p) => get(as("gpu"), p)))).toEqual(before);
    expect(await ok(call("GET", `/v1/ns/${space}/index`, as("gpu")))).not.toHaveProperty("kept");
  });
});

describe("two folders, and two spaces", () => {
  it("keeps a folder inside another closed one closed when only one of them opens", async () => {
    const inner = await closes("shop/src");
    const outer = await closes("shop");
    expect(await list()).toEqual({ rev: 2, paths: ["shop", "shop/src"] });
    await ok(again(as("mac"), outer));
    await ok(commit(as("air"), [await file("shop/notes.md", "new")]));
    await shut(async () => commit(as("air"), [await file("shop/src/a.ts", "new")]), "shop/src");
    await shut(() => commit(as("air"), [remove("shop")]), "shop/src", "shop");
    const wide = await closes("shop");
    await ok(again(as("mac"), inner));
    await shut(async () => commit(as("air"), [await file("shop/src/a.ts", "new")]), "shop");
    await ok(again(as("mac"), wide));
    await ok(commit(as("air"), [await file("shop/src/a.ts", "new")]));
  });

  it("makes no second row for a folder inside a closed one", async () => {
    await closes("shop");
    expect(await ok(keep(as("air"), "shop/src"))).toEqual({ rev: 1 });
    expect(await list()).toEqual({ rev: 1, paths: ["shop"] });
  });

  it("closes a folder in one space and not the one of that name in another", async () => {
    const { spaceId: work } = await ok(call("POST", "/v1/spaces", owner(), { name: "work" }), 201);
    await ok(commit(as("mac"), [await file("shop/notes.md")], {}, work));
    const keptId = await closes("shop", work);
    await ok(commit(as("air"), [await file("shop/notes.md", "new")]));
    await shut(async () => commit(as("air"), [await file("shop/notes.md", "new")], {}, work), "shop", "shop/notes.md", work);
    // The id belongs to its own space.
    await ok(again(as("mac"), keptId, space));
    expect((await list()).paths).toEqual(["shop"]);
    expect(roots(await projects(owner(), `?spaceId=${space}`))).toContain("shop");
    expect((await projects(owner(), `?spaceId=${space}`)).kept).toBeUndefined();
    expect((await projects(owner(), `?spaceId=${work}`)).kept).toHaveLength(1);
  });
});

describe("the lists", () => {
  it("shows a closed project beside the others and not among them, and nothing where none is closed", async () => {
    expect(await projects()).not.toHaveProperty("kept");
    await ok(commit(as("mac"), [await file("shop/tools/cli/.git/HEAD")]));
    clock.t += MIN;
    const keptId = await closes("shop");
    for (const who of [owner(), as("air"), as("gpu"), { token: dep.admin.token }]) {
      const answer = await projects(who);
      expectFits(answer, "ProjectsResponse", "files-api.json");
      expect(roots(answer)).toEqual(expect.arrayContaining(["blog", "shop-old"]));
      expect(roots(answer).filter((r) => r === "shop" || r.startsWith("shop/"))).toEqual([]);
      expect(answer.kept).toEqual([{ id: keptId, spaceId: space, path: "shop", name: "shop", deviceId: id.mac, deviceName: dep.laptop.device.name, since: clock.t }]);
    }
  });

  it("tells every connected device that knows it the whole list, and no other one", async () => {
    await leaves(air, id.air);
    air = (await connectAir({ capabilities: ["jobs"] })).peer;
    const shop = await closes("shop");
    const blog = await closes("blog");
    for (const p of [mac, gpu]) {
      const lists = await received(p, "folder.kept");
      for (const m of lists) expectFits(m, "FolderKeptMsg", "stream.json");
      expect(lists.map((m) => [m.rev, m.folders.map((k: Json) => k.id)])).toEqual([[1, [shop]], [2, [blog, shop]]]);
    }
    expect(await received(air, "folder.kept")).toEqual([]);
    await ok(again(as("mac"), shop));
    expect((await received(gpu, "folder.kept")).map((m) => [m.rev, m.folders.map((k: Json) => k.path)])).toEqual([[3, ["blog"]]]);
  });

  it("says once to everybody that the lock is gone", async () => {
    const keptId = await closes("shop");
    for (const p of [mac, air, gpu]) expect(await received(p, "lock.changed")).toEqual([]);
    await ok(again(as("mac"), keptId));
    for (const p of [mac, air, gpu]) expect(await received(p, "lock.changed")).toMatchObject([{ namespace: space, path: "shop", lock: null }]);
  });

  it("gives a device that was off the list in its next welcome, also from a hub that slept", async () => {
    await leaves(air, id.air);
    const keptId = await closes("shop");
    await sleeps();
    const back = await connectAir();
    air = back.peer;
    expectFits(back.welcome, "DeviceWelcomeMsg", "stream.json");
    expect(back.welcome.kept).toMatchObject({ rev: 1, folders: [{ id: keptId, path: "shop" }] });
    await leaves(gpu, id.gpu);
    const server = await connectGpu({ capabilities: ["jobs"] });
    gpu = server.peer;
    expect(server.welcome).not.toHaveProperty("kept");
    await shut(async () => commit(as("gpu"), [await file("shop/notes.md", "new")]), "shop");
  });

  it("says in a welcome that nothing is closed, with the number of the last change", async () => {
    await leaves(air, id.air);
    await ok(again(as("mac"), await closes("shop")));
    const back = await connectAir();
    air = back.peer;
    expect(back.welcome.kept).toEqual({ rev: 2, folders: [] });
  });

  it("tells the pages that look at the projects", async () => {
    const { peer: page } = await viewer(web.cookie, ["sessions"]);
    await page.next("projects.changed");
    await received(page, "projects.changed");
    const keptId = await closes("shop");
    const closed = await page.next("projects.changed");
    expectFits(closed, "ProjectsChangedMsg", "stream.json");
    expect(closed.kept).toMatchObject([{ id: keptId, path: "shop" }]);
    expect(roots(closed)).not.toContain("shop");
    const second = (await viewer(web.cookie, ["sessions"])).peer;
    expect((await second.next("projects.changed")).kept).toMatchObject([{ id: keptId }]);
    await ok(again(as("mac"), keptId));
    const open = await page.next("projects.changed");
    expect(open).not.toHaveProperty("kept");
    expect(roots(open)).toContain("shop");
    page.close();
    second.close();
  });

  it("follows a new name of the computer", async () => {
    await closes("shop");
    await received(gpu, "folder.kept");
    await ok(call("PATCH", `/v1/devices/${id.mac}`, { token: dep.admin.token }, { name: "Studio" }));
    expect((await projects()).kept[0].deviceName).toBe("Studio");
    expect((await received(gpu, "folder.kept")).map((m) => [m.rev, m.folders[0].deviceName])).toEqual([[2, "Studio"]]);
    await ok(call("PATCH", `/v1/devices/${id.gpu}`, { token: dep.admin.token }, { name: "gpu-box" }));
    expect(await received(gpu, "folder.kept")).toEqual([]);
  });

  it("leaves the sessions of the project in the list that a computer reads", async () => {
    const sessionId = "11111111-2222-4333-8444-555555555555";
    const session = { sessionId, agent: "claude", spaceId: space, cwd: "shop", title: null, kind: "tui", stateSync: "metadata", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null };
    expect((await mac.request({ type: "session.register", session })).type).toBe("ack");
    await closes("shop");
    const { sessions } = await ok(call("GET", "/v1/sessions", as("air")));
    expect(sessions.map((s: Json) => s.sessionId)).toContain(sessionId);
  });
});

describe("what refuses to close a folder", () => {
  it("a change below it that the computer has not seen, and none beside it", async () => {
    const seen = await head();
    await ok(commit(as("air"), [await file("shop-old/notes.md", "new"), await file("top.md")]));
    const first = kept();
    await ok(keep(as("mac"), "shop", first, seen));
    await ok(again(as("mac"), first));
    for (const change of [await file("shop/notes.md", "new"), remove("shop/src/a.ts"), { op: "move", from: "blog/notes.md", to: "shop/moved.md", base: { any: true }, toBase: { any: true } }]) {
      const before = await head();
      await ok(commit(as("air"), [change]));
      const { details } = await fails(keep(as("mac"), "shop", kept(), before), 409, "conflict");
      expect(details.headSeq).toBe(await head());
    }
    expect((await list()).paths).toEqual([]);
    await ok(keep(as("mac"), "shop", kept(), await head()));
  });

  it("a session that another device has, by its first folder or the one it is in now, until it ends", async () => {
    const sessionId = "11111111-2222-4333-8444-555555555555";
    const holds = async (p: Peer, cwd: string, startCwd?: string) => {
      const session = { sessionId, agent: "claude", spaceId: space, cwd, ...(startCwd !== undefined && { startCwd }), title: null, kind: "acp", stateSync: "metadata", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null };
      expect((await p.request({ type: "session.register", session })).type).toBe("ack");
      return (await p.request({ type: "lease.request", sessionId, kind: "acp", reason: "local_new" })).result.lease.epoch as number;
    };
    const epoch = await holds(gpu, "shop/src");
    const { details } = await fails(keep(as("mac"), "shop"), 409, "invalid_state");
    expect(details).toEqual({ state: "session", deviceName: dep.machine.device.name });
    await ok(again(as("mac"), await closes("blog")));
    expect((await gpu.request({ type: "lease.release", sessionId, epoch, ...RELEASE })).type).toBe("ack");
    await closes("shop");
  });

  it("not a session of the computer itself", async () => {
    const sessionId = "11111111-2222-4333-8444-555555555555";
    const session = { sessionId, agent: "claude", spaceId: space, cwd: "shop", title: null, kind: "acp", stateSync: "metadata", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null };
    expect((await mac.request({ type: "session.register", session })).type).toBe("ack");
    expect((await mac.request({ type: "lease.request", sessionId, kind: "acp", reason: "local_new" })).type).toBe("ack");
    await closes("shop");
  });

  it("a command that runs on another device, and then its results until they are home", async () => {
    const name = dep.machine.device.name;
    const refused = async () => (await fails(keep(as("mac"), "shop"), 409, "invalid_state")).details;
    // Who asked for a command counts only when the question went through this router (jobs.md §10).
    const jobId = newId("job_");
    const said = starts("mac", "shop/src", jobId);
    takes(await gpu.next("job.start"), { state: "runs", jobId, startedAt: clock.t });
    await ok(said);
    await status(gpu, { jobs: [job({ jobId, cwd: "shop/src" })] });
    expect(await refused()).toEqual({ state: "command", deviceName: name });
    const ended = job({ jobId, cwd: "shop/src", endedAt: clock.t });
    await status(gpu, { jobs: [ended] });
    expect(await refused()).toEqual({ state: "results", deviceName: name });
    await status(gpu, { jobs: [{ ...ended, endSeq: await head() }] });
    await closes("shop");
  });

  it("no command in another folder, none of the computer itself, and none that never ran or was not started from elsewhere", async () => {
    await status(gpu, { jobs: [job({ cwd: "shop-old" })] });
    await status(mac, { jobs: [job({ from: { deviceId: id.gpu } })] });
    await ok(again(as("mac"), await closes("shop")));
    await status(gpu, { jobs: [job({ endedAt: clock.t, failed: true, notStarted: "setup" })] });
    await ok(again(as("mac"), await closes("shop")));
    const { from: _, ...own } = job({ endedAt: clock.t });
    await status(gpu, { jobs: [own] });
    await closes("shop");
  });

  it("no device that was removed", async () => {
    await status(air, { jobs: [job()] });
    await fails(keep(as("mac"), "shop"), 409, "invalid_state");
    await ok(call("DELETE", `/v1/devices/${id.air}`, { token: dep.admin.token }), 204);
    await closes("shop");
  });

  it("a command that a device was just asked for, until it says no or its list shows what became of it", async () => {
    const start = (jobId: string) => starts("air", "shop", jobId);
    const refusal = async () => (await fails(keep(as("mac"), "shop"), 409, "invalid_state")).details.state;
    const [first, second] = [newId("job_"), newId("job_")];
    let said = start(first);
    let asked = await gpu.next("job.start");
    expect(await refusal()).toBe("command");
    takes(asked, { state: "refused", jobId: first, why: "full" });
    expect(saidIn(await ok(said)).result.state).toBe("refused");
    await ok(again(as("mac"), await closes("shop")));
    said = start(second);
    asked = await gpu.next("job.start");
    takes(asked, { state: "runs", jobId: second, startedAt: clock.t });
    await ok(said);
    expect(await refusal()).toBe("command");
    await status(gpu, { jobs: [job({ jobId: second, endedAt: clock.t, endSeq: await head() })] });
    await closes("shop");
  });

  it("the most folders at once, with the name of the limit", async () => {
    await withApp((app) => app.run(() => {
      for (let i = 0; i < DEFAULTS.keepHereFoldersMax - 1; i++) {
        const row = { id: kept(), spaceId: space, path: `p${i}`, name: `p${i}`, deviceId: id.mac, deviceName: "Mac", since: clock.t };
        app.db.run("INSERT INTO kept (id, data) VALUES (?, ?)", row.id, JSON.stringify(row));
      }
    }));
    await sleeps();
    const last = await closes("shop");
    const { details } = await fails(keep(as("mac"), "blog"), 413, "too_large");
    expect(details).toMatchObject({ limitName: "keepHereFoldersMax", limit: DEFAULTS.keepHereFoldersMax });
    await ok(again(as("mac"), last));
    await closes("blog");
  });
});

describe("a command in a closed folder", () => {
  it("is not started by a computer, and nobody is asked", async () => {
    await closes("shop");
    const start = (cwd: string) => starts("air", cwd, newId("job_"));
    await shut(() => start("shop/src"), "shop", "shop/src");
    expect(await received(gpu, "job.start")).toEqual([]);
  });
});

describe("a page asks a computer", () => {
  const shop = async () => (await projects()).projects.find((p: Json) => p.root === "shop").projectId as string;
  const ask = async (body: Json, project?: string) => call("POST", `/v1/projects/${project ?? (await shop())}/keep`, owner(), body);
  async function answers(result: unknown): Promise<Response> {
    const said = ask({ deviceId: id.mac });
    const q = await mac.next("folder.keep");
    expectFits(q, "FolderKeepMsg", "stream.json");
    expect(q).toMatchObject({ spaceId: space, path: "shop" });
    mac.send({ type: "ack", replyTo: q.id, result });
    return said;
  }

  it("and gets the answer of that computer, with only the words of the contract", async () => {
    const all = [
      { state: "kept", hubCopy: true, others: true },
      { state: "stopping" },
      { state: "stopping", reason: "command", deviceName: "gpu-box" },
      { state: "refused", reason: "session", deviceName: "gpu-box" },
      { state: "refused", reason: "review" },
    ];
    for (const result of all) {
      const got = await ok(answers({ ...result, command: "npm test" }));
      expectFits(got, "KeepAnswer", "files-api.json");
      expect(got).toEqual(result);
    }
    // The hub itself closed nothing: the computer does.
    expect(await list()).toEqual({ rev: 0, paths: [] });
    expect(await received(air, "folder.keep")).toEqual([]);
  });

  it("and is told so when the computer says nothing that is an answer", async () => {
    for (const result of [null, {}, { state: "gone" }, { state: "refused" }, { state: "refused", reason: "weather" }]) await fails(answers(result), 503, "unavailable");
  });

  it("and is told what is wrong with the question", async () => {
    await fails(ask({ deviceId: id.mac }, "prj_01m9zkxhfgt1v2w3x4y5z6a7b8"), 404, "not_found");
    await fails(ask({ deviceId: "dev_01m9zkxhfgt1v2w3x4y5z6a7b8" }), 404, "not_found");
    expect((await fails(ask({}), 422, "invalid_request")).details.field).toBe("deviceId");
    expect((await fails(ask({ deviceId: id.gpu }), 422, "invalid_request")).details).toEqual({ field: "deviceId", reason: "server" });
    const top = (await projects()).projects.find((p: Json) => p.root === "");
    if (top !== undefined) expect((await fails(ask({ deviceId: id.mac }, top.projectId), 422, "invalid_request")).details).toEqual({ field: "projectId", reason: "linked_folder" });
    const project = await shop();
    await leaves(air, id.air);
    await fails(ask({ deviceId: id.air }), 503, "unavailable");
    air = (await connectAir({ capabilities: ["jobs"] })).peer;
    expect((await fails(ask({ deviceId: id.air }), 501, "not_supported")).details).toEqual({ capability: "keep_here" });
    await closes("shop");
    await fails(ask({ deviceId: id.mac }, project), 404, "not_found");
    await ok(call("DELETE", `/v1/devices/${id.air}`, { token: dep.admin.token }), 204);
    await fails(ask({ deviceId: id.air }, (await projects()).projects.find((p: Json) => p.root === "blog").projectId), 404, "not_found");
  });
});

describe("the number of folders that only a computer knows", () => {
  const shown = async (deviceId: string) => (await ok(call("GET", "/v1/status", owner()))).devices.find((d: Json) => d.deviceId === deviceId).keptHere;

  it("stands with the computer, from its connection too when the hub slept, and goes with the next report", async () => {
    expect(await shown(id.mac)).toBeUndefined();
    await status(mac, { keptHere: 3 });
    expect(await shown(id.mac)).toBe(3);
    await sleeps();
    expect(await shown(id.mac)).toBe(3);
    await status(mac, { keptHere: 4 });
    await sleeps();
    expect(await shown(id.mac)).toBe(4);
    await status(mac);
    expect(await shown(id.mac)).toBeUndefined();
    await sleeps();
    expect(await shown(id.mac)).toBeUndefined();
  });

  it("is dropped when it is no such number, or from a device that does not keep folders", async () => {
    for (const keptHere of [0, -1, 1.5, "3", null, DEFAULTS.keepHereFoldersMax + 1, { n: 3 }]) {
      await status(mac, { keptHere: 2 });
      await status(mac, { keptHere });
      expect(await shown(id.mac)).toBeUndefined();
    }
    await status(mac, { keptHere: DEFAULTS.keepHereFoldersMax });
    expect(await shown(id.mac)).toBe(DEFAULTS.keepHereFoldersMax);
    await status(gpu, { keptHere: 3 });
    expect(await shown(id.gpu)).toBeUndefined();
  });
});

describe("big files of a closed folder", () => {
  const says = (p: Peer, path: string, word: string) => p.request<Json>({ type: "data.say", changes: [big(path, 0, word, { spaceId: space, size: GB })] });
  const reports = (p: Peer) => p.request({ type: "data.report", ...report({ disks: [{ spaceIds: [space], free: 900 * GB, total: 1000 * GB, reserve: 50 * GB, promised: 0, trash: 0, yields: 0 }] }) });

  it("are not moved to a device or missed there, and no word about one is taken", async () => {
    expect((await says(air, "shop/data/a.bin", "a1")).result.answers[0].error).toBeUndefined();
    expect((await says(air, "blog/data/b.bin", "b1")).result.answers[0].error).toBeUndefined();
    const missing = async (cwd: string) => (await ok(call("GET", `/v1/data/missing?spaceId=${space}&cwd=${cwd}`, as("mac")))).files;
    expect([await missing("shop"), await missing("blog")]).toEqual([1, 1]);
    const keptId = await closes("shop");
    expect([await missing("shop"), await missing("blog")]).toEqual([0, 1]);
    expect((await says(air, "shop/data/new.bin", "n1")).result.answers[0].error).toMatchObject({ code: "locked" });
    await shut(() => call("POST", "/v1/data/forget", owner(), { spaceId: space, path: "shop/data/a.bin" }), "shop", "shop/data/a.bin");
    expect((await says(air, "blog/data/new.bin", "n2")).result.answers[0].error).toBeUndefined();
    await reports(mac);
    await ok(again(as("mac"), keptId));
    expect(await missing("shop")).toBe(1);
    expect((await says(air, "shop/data/new.bin", "n1")).result.answers[0].error).toBeUndefined();
  });
});

describe("what a quiet day costs", () => {
  /** The free plan, whose count is exact from here on. */
  async function free(): Promise<void> {
    vars.LUNAFOLD_PLAN = "free";
    await sleeps();
    await withApp((app) => (app.quota.percent(clock.t), void Object.assign(app.quota, { used: 0, woken: null })));
  }
  const used = () => withApp((app) => ({ ...(app.quota as unknown as { used: number; requests: number }) })).then(({ used: rows, requests }) => ({ rows, requests }));
  async function cost(what: () => Promise<unknown>): Promise<{ rows: number; requests: number }> {
    const before = await used();
    await what();
    const after = await used();
    return { rows: after.rows - before.rows, requests: after.requests - before.requests };
  }

  it("is the same with folders closed: a commit, a status, a list and a connection", async () => {
    await free();
    const day = async (round: string) => ({
      commit: await cost(async () => ok(commit(as("air"), [await file("blog/notes.md", round)]))),
      status: await cost(() => status(mac, { diskFreeBytes: 5 })),
      list: await cost(() => projects()),
      connection: await cost(async () => {
        await leaves(air, id.air);
        air = (await connectAir()).peer;
      }),
    });
    // Housekeeping writes a row now and then, in the middle of anything. One row or request more each time would be twenty.
    const rounds = 20;
    const all = async () => {
      const sum: Record<string, number> = {};
      for (let i = 0; i < rounds; i++) {
        for (const [what, { rows, requests }] of Object.entries(await day(`${++n}`))) {
          sum[`${what}, rows`] = (sum[`${what}, rows`] ?? 0) + rows;
          sum[`${what}, requests`] = (sum[`${what}, requests`] ?? 0) + requests;
        }
      }
      return sum;
    };
    await all();
    const before = await all();
    const keptId = await closes("shop");
    await day("what follows the click itself");
    for (const [what, sum] of Object.entries(await all())) expect(sum, what).toBeLessThan(before[what]! + rounds / 2);
    const rowsOf = await cost(() => ok(again(as("mac"), keptId)));
    expect(rowsOf.requests).toBeLessThanOrEqual(1);
    expect(rowsOf.rows).toBeLessThanOrEqual(4);
    // A no costs a request and no row.
    await closes("shop");
    const change = await file("shop/notes.md", "new");
    expect((await cost(() => fails(commit(as("air"), [change]), 423, "locked"))).rows).toBe(0);
  });
});

// ---- attack probes (a clone only) ----
describe("attack", () => {
  const nsp = () => `/v1/ns/${space}`;
  const text = async (path: string) => { const r = await call("GET", path, as("gpu")); return [r.status, new TextDecoder("latin1").decode(await r.arrayBuffer())] as [number, string]; };

  it("P1 a copy elsewhere names its original in the list of deleted paths and in the history", async () => {
    const of = { path: "shop/secret-name.md", deviceName: "Air", at: clock.t };
    await ok(commit(as("air"), [{ ...(await file("blog/a copy.md")), conflictOf: of }], { message: "because of shop/secret-name.md" }));
    await ok(commit(as("air"), [await file("shop/x.md"), await file("blog/both.md")], { message: "both, see shop/x.md" }));
    await closes("shop");
    console.log("P1 history copy", (await text(`${nsp()}/history?path=blog/a copy.md`))[1].includes("secret-name"));
    console.log("P1 history message", (await text(`${nsp()}/history?path=blog/both.md`))[1].includes("shop/x.md"));
    await ok(commit(as("air"), [remove("blog/a copy.md")]));
    console.log("P1 deleted", (await text(`${nsp()}/deleted?chunks=1`))[1].includes("secret-name"));
    console.log("P1 index/feed/entries", (await text(`${nsp()}/index`))[1].includes("secret-name"), (await text(`${nsp()}/changes?since=0`))[1].includes("secret-name"), (await text(`${nsp()}/changes?since=0`))[1].includes("shop/x.md"));
  });

  it("P2 the project had another name before the click", async () => {
    await ok(commit(as("mac"), [{ op: "move", from: "shop", to: "atelier", base: { any: true } }]));
    await closes("atelier");
    const del = await text(`${nsp()}/deleted?chunks=1&prefix=shop`);
    const items = JSON.parse(del[1]).items as Json[];
    console.log("P2 deleted names", items.map((i) => i.path).join(","), "hashes", items.filter((i) => i.lastEntry?.chunks?.length > 0).length);
    const at = await text(`${nsp()}/file?path=shop/notes.md&atSeq=1`);
    console.log("P2 text of the private file by its old name", at[0], at[1].slice(0, 40));
    const z = await text(`${nsp()}/changes?since=0`);
    console.log("P2 feed names", (z[1].match(/shop\/[a-z.\/A-Z]+/g) ?? []).length);
    console.log("P2 history", (await text(`${nsp()}/history?path=shop/notes.md`))[1].slice(0, 200));
  });

  it("P3 pages while the folder closes between two of them, and a hub that went back", async () => {
    const first = await ok(call("GET", `${nsp()}/index?limit=5`, as("gpu")));
    await closes("shop");
    const second = await ok(call("GET", `${nsp()}/index?limit=50&cursor=${encodeURIComponent(first.nextCursor)}`, as("gpu")));
    console.log("P3", "kept" in first, JSON.stringify(second.kept));
  });

  it("P4 other writings and odd paths", async () => {
    await ok(commit(as("mac"), [await file("caf\u00e9/geheim.md"), await file("STRASSE/x.md"), await file("\u212aelvin/k.md")]));
    await closes("caf\u00e9");
    await closes("STRASSE");
    await closes("\u212aelvin");
    for (const p of ["cafe\u0301/geheim.md", "CAF\u00c9/geheim.md", "stra\u00dfe/x.md", "strasse/x.md", "Kelvin/k.md", "kelvin/k.md", "\u212aelvin/k.md", "./shop/notes.md", "blog/../caf\u00e9/geheim.md", "caf\u00e9//geheim.md", "caf\u00e9/", "/caf\u00e9/geheim.md"]) {
      for (const door of ["file?path=", "entry?chunks=1&path=", "history?path=", "entries?path=", "zip?path=", "index?prefix=", "deleted?prefix=", "locks?prefix="]) {
        const [s, t] = await text(`${nsp()}/${door}${encodeURIComponent(p)}`);
        const { kept: _k, ...rest } = t.startsWith("{") ? JSON.parse(t) : { t };
        if (s === 200 && /geheim|x\.md|k\.md/.test(JSON.stringify(rest))) console.log("P4 OPEN", door, p, JSON.stringify(rest).slice(0, 200));
      }
    }
    console.log("P4 done");
  });

  it("P5 errors of a commit that say what is there", async () => {
    await ok(commit(as("air"), [await file("shop/deep/one.md"), await file("shop/two.md")]));
    await closes("shop");
    const put = await file("shop/two.md", "mine", { absent: true });
    const tries: [string, Json[]][] = [
      ["put there", [put]], ["put not there", [{ ...put, path: "shop/none.md" }]], ["put over the folder", [{ ...put, path: "shop" }]],
      ["put below a file", [{ ...put, path: "shop/two.md/x" }]], ["mkdir there", [{ op: "mkdir", path: "shop/deep", base: { absent: true }, mtimeMs: 1 }]],
      ["delete none", [remove("shop/none.md")]], ["move in", [{ op: "move", from: "blog/notes.md", to: "shop/two.md", base: { any: true } }]],
      ["copy a tree around", [{ op: "copy", from: "shop/deep", to: "blog/deep", base: { any: true } }]],
      ["mkdir that came from there", [{ op: "mkdir", path: "blog/new", base: { absent: true }, mtimeMs: 1, movedFrom: "shop/deep", movedFromVersion: 1 }]],
      ["copy of", [{ ...(await file("blog/c.md")), conflictOf: { path: "shop/two.md", deviceName: "x", at: 1 } }]],
    ];
    for (const [what, changes] of tries) {
      const r = await commit(as("gpu"), changes, { options: { autoParents: false } });
      console.log("P5", what, r.status, (await r.text()).slice(0, 260));
    }
    console.log("P5 list", JSON.stringify((await text("/v1/projects"))[1]).slice(0, 600));
  });

  it("P6 what a server hears of a project below, and of counts", async () => {
    await ok(commit(as("air"), [await file("shop/inner/.git/HEAD"), await file("shop/inner/a.md")]));
    const inner = await closes("shop/inner");
    await closes("shop");
    console.log("P6 names", JSON.stringify((await ok(call("GET", "/v1/projects", as("gpu")))).kept.map((k: Json) => k.path)));
    const st = await ok(call("GET", "/v1/status", as("gpu")));
    console.log("P6 counts", JSON.stringify(st.spaces), JSON.stringify(st.sync), JSON.stringify(st.folder));
    void inner;
  });

  it("P7 only the inner folder is closed on another computer after the outer one", async () => {
    const outer = await closes("shop");
    const other = kept();
    const answered = await ok(keep(as("air"), "shop/src", other));
    console.log("P7 the inner close while the outer is closed", JSON.stringify(answered), JSON.stringify(await list()));
    await ok(again(as("mac"), outer));
    console.log("P7 after the outer opens", JSON.stringify(await list()), (await text(`${nsp()}/file?path=shop/src/a.ts`))[0]);
  });
});
