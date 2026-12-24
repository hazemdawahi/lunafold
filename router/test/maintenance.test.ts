// state.md §7.4–§7.5 under a fake clock: GC keeps referenced and fresh blobs, deletes stale unreferenced ones and
// purged ones without grace; index checkpoints land in the bucket; a step that fails waits before it runs again (also
// when the database cannot store the wait), and a cleanup that keeps failing is a status warning with the reason.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex } from "../../contracts/ts/src/files-service.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { blobStore, setBlobStoreForTests } from "../src/lib/store.ts";
import { bootstrap, call, key, ok, stepUp, webLogin, type Deployment, type Json, type Web } from "./helpers/client.ts";
import { inStore } from "./helpers/store.ts";

const clock = { t: Date.now() };
const HOUR = 3_600_000;
let dep: Deployment;
let web: Web;
let k = 7000;
const enc = new TextEncoder();

async function advance(ms: number): Promise<void> {
  clock.t += ms;
  await runDurableObjectAlarm(env.CONTROL.getByName("control"));
}

async function put(path: string, text: string): Promise<string> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  await call("PUT", `/v1/blobs/${sha}`, { token: dep.laptop.token }, bytes);
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  await ok(
    call("POST", `/v1/ns/${dep.space.spaceId}/commit`, { token: dep.laptop.token }, {
      idempotencyKey: key(++k),
      changes: [{ op: "put", path, base: { absent: true }, kind: "file", mtimeMs: clock.t, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) }],
    }),
  );
  return sha;
}

const exists = async (sha: string) => (await inStore.head(`blobs/${sha}`)) !== null;

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
});

afterAll(() => setClock(null));

describe("garbage collection and checkpoints", () => {
  it("keeps referenced and fresh blobs, deletes stale unreferenced ones, and purged ones at once", async () => {
    const kept = await put("kept.txt", "referenced content");
    const purged = await put("purge-me.txt", "purged content");
    const orphan = enc.encode("never committed");
    const orphanSha = await sha256Hex(orphan);
    await ok(call("PUT", `/v1/blobs/${orphanSha}`, { token: dep.laptop.token }, orphan), 201);

    await advance(DEFAULTS.gcIntervalHours * HOUR + 1);
    for (let i = 0; i < 3; i++) await advance(1500);
    expect(await exists(orphanSha)).toBe(true);

    await stepUp(web);
    await ok(call("POST", `/v1/ns/${dep.space.spaceId}/purge`, { cookie: web.cookie }, { idempotencyKey: key(++k), paths: ["purge-me.txt"] }));
    await advance(DEFAULTS.gcIntervalHours * HOUR + 1);
    for (let i = 0; i < 3; i++) await advance(1500);
    expect(await exists(purged)).toBe(false);
    expect(await exists(orphanSha)).toBe(true);

    await advance((DEFAULTS.gcGraceDays + 1) * 24 * HOUR);
    for (let i = 0; i < 3; i++) await advance(1500);
    expect(await exists(orphanSha)).toBe(false);
    expect(await exists(kept)).toBe(true);
  });

  it("writes index checkpoints with a manifest", async () => {
    const listed = await inStore.list({ prefix: `checkpoints/${dep.space.spaceId}/` });
    const manifests = listed.objects.filter((o) => o.key.endsWith("/manifest.json"));
    expect(manifests.length).toBeGreaterThan(0);
    const m = (await (await inStore.get(manifests[manifests.length - 1]!.key))!.json()) as { namespace: string; parts: string[] };
    expect(m.namespace).toBe(dep.space.spaceId);
    const part = await (await inStore.get(manifests[manifests.length - 1]!.key.replace("manifest.json", m.parts[0]!)))!.text();
    expect(part).toContain('"path":"kept.txt"');
  });

  const stub = () => env.CONTROL.getByName("control");
  const maint = () =>
    runInDurableObject(stub(), (instance: Control) => {
      const app = (instance as unknown as { app: App }).app;
      return { ...app.db.getMeta<{ nextPrune: number; nextGc: number; gcRunning: boolean }>("maint")!, deadline: app.maintenance.nextDeadline(clock.t) };
    });
  const alarmAt = () => runInDurableObject(stub(), (_instance: Control, state) => state.storage.getAlarm());
  let lists = 0;
  /** The bucket answers every listing with an error, as R2 does during an incident. */
  const failListings = () => {
    const real = blobStore(env);
    lists = 0;
    setBlobStoreForTests({
      head: (key) => real.head(key),
      get: (key, range) => real.get(key, range),
      getText: (key) => real.getText(key),
      putBlob: (sha, bytes) => real.putBlob(sha, bytes),
      put: (key, body) => real.put(key, body),
      delete: (keys) => real.delete(keys),
      list: async () => {
        lists += 1;
        throw new Error("the bucket answered 500");
      },
    });
  };
  const cleanupWarnings = async () => ((await ok(call("GET", "/v1/status", { token: dep.laptop.token }))).warnings as Json[]).filter((w) => w.code === "cleanup_failing");

  it("tries a failed GC step again after a wait, and keeps the prune's next time", async () => {
    failListings();
    try {
      await advance(DEFAULTS.gcIntervalHours * HOUR + 1);
      expect(lists).toBe(1);
      // The GC step waits a minute: it is not due at once. The prune of the same alarm is done and keeps its next time.
      expect(await alarmAt()).toBe(clock.t + 60_000);
      const failed = await maint();
      expect(failed.deadline).toBe(clock.t + 60_000);
      expect(failed.nextPrune).toBe(clock.t + HOUR);
      // Alarms that come meanwhile for other reasons do not run the step.
      for (let i = 0; i < 5; i++) await advance(100);
      expect(lists).toBe(1);
      // A second failure in a row doubles the wait.
      await advance(60_000 - 500);
      expect(lists).toBe(2);
      expect((await maint()).deadline).toBe(clock.t + 120_000);
    } finally {
      setBlobStoreForTests(null);
    }
    // The bucket answers again: the step runs when its wait is over, and the run ends.
    await advance(120_000);
    expect(await maint()).toMatchObject({ gcRunning: false, nextGc: clock.t + DEFAULTS.gcIntervalHours * HOUR });
    // Two failures in a row were a short incident: the status never spoke of it.
    expect(await cleanupWarnings()).toEqual([]);
  });

  it("tells the owner why when the cleanup keeps failing, tries once an hour at most, and takes the warning back when it works", async () => {
    const MIN = 60_000;
    failListings();
    let first = 0;
    try {
      await advance(DEFAULTS.gcIntervalHours * HOUR + 1);
      first = clock.t;
      expect([lists, (await maint()).deadline - clock.t]).toEqual([1, MIN]);
      await advance(MIN);
      expect([lists, (await maint()).deadline - clock.t]).toEqual([2, 2 * MIN]);
      expect(await cleanupWarnings()).toEqual([]);
      // The third failure in a row, 3 minutes in: the status says what fails, since when, why, and when it is tried again.
      await advance(2 * MIN);
      expect(lists).toBe(3);
      expect(await cleanupWarnings()).toEqual([
        {
          code: "cleanup_failing",
          message: "The router's cleanup keeps failing while removing unused data: the bucket answered 500",
          details: { part: "gc", failures: 3, since: first, retryAt: clock.t + 4 * MIN, error: "the bucket answered 500" },
          deviceId: null,
        },
      ]);
      // The wait doubles up to one hour and stays there: no run comes sooner, none later.
      for (const [n, wait] of [
        [4, 4 * MIN],
        [5, 8 * MIN],
        [6, 16 * MIN],
        [7, 32 * MIN],
        [8, 60 * MIN],
        [9, 60 * MIN],
      ] as const) {
        await advance(wait - 1);
        expect(lists).toBe(n - 1);
        await advance(1);
        expect(lists).toBe(n);
      }
      const late = await maint();
      expect(late.deadline).toBe(clock.t + 60 * MIN);
      expect(await alarmAt()).toBe(clock.t + 60 * MIN);
      // The hourly prune comes before the part that fails, so it still ran with this try.
      expect(late.nextPrune).toBe(clock.t + HOUR);
      // One warning, kept up to date.
      const warned = await cleanupWarnings();
      expect(warned).toHaveLength(1);
      expect(warned[0].details).toEqual({ part: "gc", failures: 9, since: first, retryAt: clock.t + 60 * MIN, error: "the bucket answered 500" });
    } finally {
      setBlobStoreForTests(null);
    }
    // The bucket answers again: the next try works, and the warning goes.
    await advance(60 * MIN);
    expect(await maint()).toMatchObject({ gcRunning: false, nextGc: clock.t + DEFAULTS.gcIntervalHours * HOUR });
    expect(await cleanupWarnings()).toEqual([]);
  });

  it("waits after a failure also when the database refuses every write, the one that stores the wait too", async () => {
    // The Free plan's daily rows are used up, or the disk is full: the prune fails, and so does saving the state.
    let refused = 0;
    const refuseWrites = (on: boolean) =>
      runInDurableObject(stub(), (instance: Control) => {
        const db = (instance as unknown as { app: App }).app.db as unknown as { run?: () => number };
        if (on) {
          db.run = () => {
            refused += 1;
            throw new Error("exceeded the rows written allowed for the day");
          };
        } else delete db.run;
      });
    await refuseWrites(true);
    try {
      await advance(HOUR + 1);
      expect(refused).toBeGreaterThan(0);
      // Not 100 ms later: the wait holds though it could not be stored.
      expect(await alarmAt()).toBe(clock.t + 60_000);
      const tried = refused;
      for (let i = 0; i < 5; i++) await advance(100);
      expect(refused).toBe(tried);
      await advance(60_000 - 500);
      expect(refused).toBeGreaterThan(tried);
      expect((await maint()).deadline).toBe(clock.t + 120_000);
    } finally {
      await refuseWrites(false);
    }
    // The database takes writes again: the prune runs when the wait is over, and the state is stored.
    await advance(120_000);
    expect(await maint()).toMatchObject({ nextPrune: clock.t + HOUR, failures: 0, retryAt: 0, deadline: clock.t + HOUR });
  });

  it("names its own state as the failing part when only that cannot be stored", async () => {
    const refuseState = (on: boolean) =>
      runInDurableObject(stub(), (instance: Control) => {
        const db = (instance as unknown as { app: App }).app.db as unknown as { run?: (query: string, ...args: unknown[]) => number };
        const real = Object.getPrototypeOf(db).run as (query: string, ...args: unknown[]) => number;
        if (on) {
          db.run = (query, ...args) => {
            if (query.startsWith("INSERT INTO meta") && args[0] === "maint") throw new Error("the row is too large");
            return real.call(db, query, ...args);
          };
        } else delete db.run;
      });
    await refuseState(true);
    try {
      // The prune is due, so there is something to store, and every part before the save works: three runs in a row end at the save.
      await advance(HOUR);
      await advance(60_000);
      expect(await cleanupWarnings()).toEqual([]);
      await advance(120_000);
      const warned = await cleanupWarnings();
      expect(warned.map((w) => [w.message, w.details.part, w.details.failures])).toEqual([["The router's cleanup keeps failing while storing its own state: the row is too large", "state", 3]]);
    } finally {
      await refuseState(false);
    }
    await advance(240_000);
    expect(await cleanupWarnings()).toEqual([]);
    expect(await maint()).toMatchObject({ failures: 0, retryAt: 0 });
  });
});
