// A free day whose rows are used up (files-api.md §3.3, D-504): Cloudflare then refuses every statement that may write, and
// every alarm, until 00:00 UTC. It starts no object of the account either, which no test here can show. One that still runs
// answers what only reads; a write says when it is over.
import { runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { expect, it } from "vitest";
import { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { DAY_MS, HOUR_MS, nextUtcMidnight } from "../src/lib/clock.ts";
import { call, fails, ok, webLogin } from "./helpers/client.ts";
import { advance, hub, laptop, put, piece, readAll, save, stub, useOwnHub, withApp } from "./helpers/own-hub.ts";

useOwnHub();
const platform = { refuses: false };

const through = <T extends object>(target: T, own: Partial<Record<keyof T, unknown>>): T =>
  new Proxy(target, {
    get: (t, key) => {
      if (key in own) return own[key as keyof T];
      const value: unknown = Reflect.get(t, key);
      return typeof value === "function" ? value.bind(t) : value;
    },
  });

/** Starts the hub again, on storage that Cloudflare refuses to write while `platform.refuses`. */
const start = () =>
  runInDurableObject(stub(), async (c: Control, state) => {
    const refuse = () => {
      if (platform.refuses) throw new Error("Exceeded allowed rows written in Durable Objects free tier.");
    };
    const sql = through(state.storage.sql, {
      exec: (query: string, ...args: SqlStorageValue[]) => {
        if (!/^\s*SELECT/i.test(query)) refuse();
        return state.storage.sql.exec(query, ...args);
      },
    });
    const storage = through(state.storage, { sql, setAlarm: async (at: number) => (refuse(), state.storage.setAlarm(at)) });
    const app = new App(through(state, { storage }), env);
    await app.init();
    (c as unknown as { app: App }).app = app;
  });

it("starts, answers what only reads, and works again the next day", async () => {
  await save("a.txt", 5000);
  await save("a.txt", 6000);
  const web = await webLogin(hub.dep.admin.token);
  const { password } = await ok(call("POST", "/v1/app-passwords", { token: hub.dep.admin.token }, { name: "Finder", spaces: null }), 201);
  const dav = (method: string, path: string, headers: Record<string, string> = {}) =>
    exports.default.fetch(new Request(`https://router.test/dav/${hub.dep.space.davName}/${path}`, { method, headers: { Authorization: `Basic ${btoa(`luna:${password}`)}`, ...headers } }));
  expect((await dav("GET", "a.txt")).status).toBe(200);

  // Two hours later the page and the app want to note that they are used.
  hub.t += 2 * HOUR_MS;
  // It is its first start with a version that wants to note something at the start.
  await withApp((app) => (app.db.deleteMeta("budget_held"), app.db.deleteMeta("bucket_kind")));
  platform.refuses = true;
  try {
    await start();
    const ns = `/v1/ns/${hub.dep.space.spaceId}`;
    for (const who of [laptop(), { cookie: web.cookie }]) {
      await ok(call("GET", "/v1/status", who));
      expect((await ok(call("GET", `${ns}/entries?path=`, who))).entries).toHaveLength(1);
      expect((await ok(call("GET", `${ns}/history?path=a.txt`, who))).versions).toHaveLength(2);
      const file = await call("GET", `${ns}/file?path=a.txt`, who);
      expect([file.status, (await file.arrayBuffer()).byteLength]).toEqual([200, 6000]);
    }
    expect((await dav("PROPFIND", "", { Depth: "1" })).status).toBe(207);
    expect((await (await dav("GET", "a.txt")).arrayBuffer()).byteLength).toBe(6000);

    const p = await piece(500);
    for (const res of [call("PUT", "/v1/mode", laptop(), { mode: "cloud" }), call("PATCH", ns.replace("ns", "spaces"), { token: hub.dep.admin.token }, { name: "x" })]) {
      expect((await fails(res, 503, "platform_quota_exceeded")).details).toMatchObject({ quota: "doRowsWrittenPerDay", resetAt: nextUtcMidnight(hub.t) });
    }
    // The cleanup of that day fails and waits; nobody is cut off by it.
    await advance(HOUR_MS);
    await ok(call("GET", "/v1/status", laptop()));

    platform.refuses = false;
    hub.t += DAY_MS;
    await ok(call("PUT", "/v1/mode", laptop(), { mode: "cloud" }));
    await ok(put(p), 201);
    await readAll();
  } finally {
    platform.refuses = false;
  }
});
