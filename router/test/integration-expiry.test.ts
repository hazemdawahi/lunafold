// Integration phase 2 (docs/integration/router.md): the WebDAV lock block cap holds across UTC midnight (sec-router
// F7, state.md §11.3) and viewer sockets end with their web session (sec-router F5, auth.md §5). Fake clock.
import { runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex, sha256Hex, type FilesPrincipal, type LockRequest } from "../../contracts/ts/src/files-service.ts";
import { DAY_MS, HOUR_MS, setClock } from "../src/lib/clock.ts";
import { normalizeAppPassword, sha256Hex as sha256Text } from "../src/lib/crypto.ts";
import { RouterFilesService } from "../src/worker/files-service.ts";
import { bootstrap, call, cookieOf, fails, key, ok, viewer, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";

const enc = new TextEncoder();
const MIN = 60_000;
/** Start of a UTC day well after the real clock, so no state of other runs matters. */
const DAY0 = Math.ceil(Date.now() / DAY_MS) * DAY_MS + 10 * DAY_MS;
const clock = { t: DAY0 - 2 * MIN };
const svc = new RouterFilesService(env, () => undefined);
let dep: Deployment;
let web: Web;
let laptop: Who;
let ns: string;
let hostile: FilesPrincipal;
let n = 70_000;
const nextKey = () => key(++n);

async function put(path: string, text: string, base: Json): Promise<Response> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  const stored = await call("PUT", `/v1/blobs/${sha}`, laptop, bytes, { "Content-Type": "application/octet-stream" });
  expect([200, 201]).toContain(stored.status);
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  const change = { op: "put", path, base, kind: "file", mtimeMs: 1_765_000_000_000, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
  return call("POST", `/v1/ns/${ns}/commit`, laptop, { idempotencyKey: nextKey(), changes: [change], options: { autoParents: true } });
}

const webdavLock = (path: string): LockRequest => ({ path, depth: 0, scope: "exclusive", kind: "webdav", reason: "webdav", informational: false, timeoutS: DEFAULTS.webdavLockTimeoutMaxS, owner: null });

/** Another web session of the registered passkey (auth.md §3 sign-in). */
async function login(): Promise<string> {
  const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const response = await web.auth.assert(o.optionsJSON);
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response });
  const cookie = cookieOf(res)!;
  await ok(res);
  return cookie;
}

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  ns = dep.space.spaceId;
  const pw = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Hostile client", spaces: null }), 201);
  const v = await env.CONTROL.getByName("control").verifyAppPassword(await sha256Text(normalizeAppPassword(pw.password)!), "192.0.2.80");
  if (!v.ok || v.value === null) throw new Error("app password verification failed");
  hostile = v.value;
  await ok(await put("locked/p.txt", "v1", { absent: true }));
  await ok(await put("locked/q.txt", "v1", { absent: true }));
});

afterAll(() => setClock(null));

describe("WebDAV lock block cap across UTC midnight (sec-router F7, state.md §11.3)", () => {
  it("starts a day's window at the first refresh after midnight", async () => {
    clock.t = DAY0 - MIN; // 23:59:00
    const lock = await svc.locks.acquire(hostile, ns, webdavLock("locked/p.txt"));
    clock.t = DAY0 + 5 * MIN; // 00:05:00
    await svc.locks.refresh(hostile, ns, lock.token!, DEFAULTS.webdavLockTimeoutMaxS);
    clock.t = DAY0 + 15 * MIN;
    await fails(put("locked/p.txt", "v2", { any: true }), 423, "locked");
    clock.t = DAY0 + 5 * MIN + DEFAULTS.webdavLockBlockMaxS * 1000 + 1000; // 901 s after the refresh
    await ok(await put("locked/p.txt", "v3", { any: true }));
  });

  it("starts it at the first blocked device commit when the lock was not refreshed that day", async () => {
    const day1 = DAY0 + DAY_MS;
    clock.t = day1 - MIN; // 23:59:00 of the next day
    await svc.locks.acquire(hostile, ns, webdavLock("locked/q.txt"));
    clock.t = day1 + MIN;
    await fails(put("locked/q.txt", "v2", { any: true }), 423, "locked");
    clock.t = day1 + MIN + DEFAULTS.webdavLockBlockMaxS * 1000 - 1000;
    await fails(put("locked/q.txt", "v2", { any: true }), 423, "locked");
    clock.t = day1 + MIN + DEFAULTS.webdavLockBlockMaxS * 1000;
    await ok(await put("locked/q.txt", "v3", { any: true }));
  });
});

describe("viewer sockets and web-session expiry (sec-router F5, auth.md §5)", () => {
  it("closes an expired session's viewer with 4401 on its next message and before any push", async () => {
    web.cookie = await login();
    const a = await viewer(web.cookie, [`files:${ns}`]);
    const b = await viewer(await login(), [`files:${ns}`]);
    await a.peer.next("files.changed");
    await b.peer.next("files.changed");
    clock.t += DEFAULTS.webSessionTtlDays * DAY_MS;

    a.peer.send({ type: "subscribe", topics: ["status"] });
    expect((await a.peer.waitClosed()).code).toBe(4401);
    expect(a.peer.messages.filter((m: Json) => m.type === "status.changed")).toEqual([]);

    await ok(await put("after-expiry.txt", "x", { absent: true }));
    expect((await b.peer.waitClosed()).code).toBe(4401);
    expect(b.peer.messages.filter((m: Json) => m.type === "files.changed")).toEqual([]);
    await fails(call("GET", "/v1/auth/me", { cookie: web.cookie }), 401, "unauthorized");
  });

  it("keeps a viewer whose session slid with HTTP use, and the hourly prune ends it at the absolute expiry", async () => {
    web.cookie = await login();
    const c = await viewer(web.cookie, [`files:${ns}`]);
    await c.peer.next("files.changed");
    clock.t += DEFAULTS.webSessionTtlDays * DAY_MS - DAY_MS;
    await ok(call("GET", "/v1/auth/me", { cookie: web.cookie }));
    clock.t += 2 * DAY_MS;
    await ok(await put("slid.txt", "x", { absent: true }));
    expect((await c.peer.next("files.changed")).namespace).toBe(ns);

    clock.t += DEFAULTS.webSessionMaxAgeDays * DAY_MS;
    // The first alarm schedules the hourly prune (no maintenance state yet), the next one runs it.
    const control = env.CONTROL.getByName("control");
    expect(await runDurableObjectAlarm(control)).toBe(true);
    clock.t += HOUR_MS;
    await runDurableObjectAlarm(control);
    expect((await c.peer.waitClosed()).code).toBe(4401);
  });
});
