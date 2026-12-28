// The hub's count of its free day (files-api.md §3.3, D-504): the rows and the requests of the contents count with its own,
// uploads to the own storage end while a part of either is left for the rest of the hub, and a restart keeps the count.
import { exports } from "cloudflare:workers";
import { expect, it, vi } from "vitest";
import { DEFAULTS, UPLOAD_HEADER, UPLOAD_HEADER_WAIT } from "../../contracts/ts/src/index.ts";
import { RowQuota } from "../src/control/db.ts";
import { DAY_MS, nextUtcMidnight } from "../src/lib/clock.ts";
import { call, device, fails, ok, runOn, webLogin, type Json } from "./helpers/client.ts";
import { MIB, advance, deploy, hub, laptop, name, piece, put, readAll, restart, save, saveMany, spend, status, upload, used, useOwnHub, withApp } from "./helpers/own-hub.ts";

useOwnHub();

it("counts what Cloudflare counts: rows of contents, calls to its objects, requests and alarms", async () => {
  await spend(0);
  await status();
  const start = await used();
  await upload(4 * MIB);
  await status();
  const large = await used();
  // Four rows and four calls for the piece; a call to `Control` before it, one after it, and the status.
  expect(large.rows - start.rows).toBeGreaterThanOrEqual(4);
  expect(large.requests - start.requests).toBe(4 + 3);

  await saveMany(200, (i) => `src/f${i}.txt`);
  await status();
  const many = await used();
  expect(many.rows - large.rows).toBeGreaterThanOrEqual(200);
  // One call for each object, and four to `Control`: before the batch, after it, the commit, the status.
  expect(many.requests - large.requests).toBe(DEFAULTS.doShards + 4);
  await readAll();
  await status();
  // Each file is a call to `Control` and one to its object.
  expect((await used()).requests - many.requests).toBeGreaterThanOrEqual(400);
});

it("counts the row of an alarm with the entry that sets it, since the object may sleep right after", async () => {
  await spend(0);
  await status();
  const start = await used();
  await withApp((app) => void Object.assign(app, { alarmAt: null })); // it woke up, so the next entry sets the alarm
  await status();
  expect(await used()).toEqual({ rows: start.rows + 1, requests: start.requests + 1 });
});

it("reads a piece by its name with one call for each row: the object says how long it is", async () => {
  const small = await upload(1000);
  const large = await upload(4 * MIB);
  await spend(0);
  await status();
  for (const [p, rows] of [[small, 1], [large, 4]] as const) {
    const start = await used();
    expect((await (await call("GET", `/v1/blobs/${p.sha}`, laptop())).arrayBuffer()).byteLength).toBe(p.bytes.byteLength);
    await status();
    expect((await used()).requests - start.requests).toBe(1 + rows + 1);
  }
});

it("hears from WebDAV too what a Worker asked the objects for", async () => {
  await save("photo.jpg", 5000);
  // Here the Worker and `Control` share one counter, so the count proves nothing: each request has to say it.
  const said: unknown[] = [];
  await withApp((app) => {
    const { filesRpc } = app;
    app.filesRpc = (c) => (said.push([typeof c.calls, c.storage]), filesRpc.call(app, c));
  });
  const { password } = await ok(call("POST", "/v1/app-passwords", { token: hub.dep.admin.token }, { name: "Finder", spaces: null }), 201);
  const headers = { Authorization: `Basic ${btoa(`luna:${password}`)}` };
  const res = await exports.default.fetch(new Request(`https://router.test/dav/${hub.dep.space.davName}/photo.jpg`, { headers }));
  expect((await res.arrayBuffer()).byteLength).toBe(5000);
  expect(said.length).toBeGreaterThan(1);
  expect(said).toEqual(said.map(() => ["number", "do"]));
});

it("writes nothing when the maintenance finds nothing to do", async () => {
  await save("a.txt", 5000);
  await advance(1500);
  const saves = vi.spyOn(await withApp((app) => app.db), "setMeta");
  for (let i = 0; i < 5; i++) await advance(1500);
  expect(saves.mock.calls.filter(([k]) => k === "maint")).toEqual([]);
  saves.mockRestore();
});

it("ends uploads that can wait with four tenths of the requests left, on the own storage alone, and nothing else", async () => {
  const [kept] = await save("kept.txt", 5000);
  await spend(59, "requests");
  await upload(500);
  await spend(90, "requests");
  const p = await piece(500);
  const refused = await fails(put(p, { [UPLOAD_HEADER]: UPLOAD_HEADER_WAIT }), 503, "platform_quota_exceeded");
  expect(refused.details).toMatchObject({ quota: "doRequestsPerDay", resetAt: nextUtcMidnight(hub.t) });
  expect(refused.retryAfterMs).toBe(nextUtcMidnight(hub.t) - hub.t);
  expect(((await status()).warnings as Json[]).filter((w) => w.code === "free_plan_quota")[0].details).toEqual({ quota: "doRequestsPerDay", percent: 90 });
  await name("copy.txt", [kept!]);
  (await device(hub.dep.laptop.token, "laptop")).peer.close();
  await ok(call("PUT", "/v1/mode", laptop(), { mode: "auto" }));
  await readAll();
  hub.t += DAY_MS;
  await ok(put(p), 201);

  deploy("r2");
  await spend(95, "requests");
  await upload(500);
});

it("lets no session go that still has something to upload in the last part of the day, and says when that ends", async () => {
  await spend(0);
  const web = await webLogin(hub.dep.admin.token);
  const made = await ok(call("POST", "/v1/devices", { token: hub.dep.admin.token }, { kind: "laptop", name: "My PC" }), 201);
  const pc = (await device(made.token, "laptop")).peer;
  const mac = (await device(hub.dep.laptop.token, "laptop")).peer;
  const sessionId = "9b1ace00-0000-4000-8000-000000000001";
  const session = { sessionId, agent: "claude", spaceId: hub.dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: hub.t, createdAt: hub.t, attached: null, behind: true };
  expect((await mac.request({ type: "session.register", session })).type).toBe("ack");
  const line = 100 - DEFAULTS.doNowReservePercent;
  await spend(line);
  expect((await fails(runOn(web, sessionId, made.device.deviceId), 503, "platform_quota_exceeded")).details).toMatchObject({ resetAt: nextUtcMidnight(hub.t) });
  await spend(line - 1);
  await ok(runOn(web, sessionId, made.device.deviceId), 202);
  await mac.wait((m) => m.type === "session.upload_request", "the upload request");
  for (const p of [pc, mac]) p.close();
});

it("keeps the count when the object sleeps or is replaced", async () => {
  await spend(0);
  for (let i = 0; i < 60; i++) await save(`f${i}.txt`, 100);
  const before = await used();
  expect(before.rows).toBeGreaterThan(300);
  await restart();
  await status();
  const after = await used();
  // At most what comes between two saves is lost.
  expect(before.rows + before.requests - after.rows - after.requests).toBeLessThan(100);
});

it("misses nothing over a day in which the object sleeps after each piece of work", async () => {
  // Where the count of an object begins is chance. Here the points are spread evenly, so that the test is a sure one.
  let n = 0;
  const chance = vi.spyOn(Math, "random").mockImplementation(() => (n++ * 0.618) % 1);
  const { count, saves } = await withApp((app) => {
    app.db.deleteMeta("rows_written");
    app.db.takeRowsWritten();
    const save = vi.spyOn(app.db, "setMeta");
    for (let i = 0; i < 1000; i++) {
      const awake = new RowQuota(app.db, 100_000);
      awake.record(hub.t, 6); // the check and the upload of a version
      app.db.addRows(5);
      awake.record(hub.t, 2); // its commit
    }
    return { count: app.db.getMeta<{ used: number; requests: number }>("rows_written")!, saves: save.mock.calls.length };
  });
  chance.mockRestore();
  expect(Math.abs(count.used - 5000)).toBeLessThan(500);
  expect(Math.abs(count.requests - 8000)).toBeLessThan(500);
  // A row for each hundred, as in an object that stays awake.
  expect(saves).toBeLessThan(150);
});
