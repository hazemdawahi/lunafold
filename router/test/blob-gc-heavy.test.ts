// The room a heavy Claude Code user takes in the hub (state.md §7.4, D-351), under the test clock: one conversation that
// grows all day for 10 days. Each of its 888 versions a day uploads a new last piece of up to 4 MiB, about 1.9 GB a day,
// which is the median day of the measured sample. The bucket keeps sizes only; the cleanup runs at its own times.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, expect, it } from "vitest";
import { DEFAULTS, type Chunk, type CommitRequest } from "../../contracts/ts/src/index.ts";
import { contentIdOf, type FilesPrincipal } from "../../contracts/ts/src/files-service.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { DAY_MS, HOUR_MS, setClock } from "../src/lib/clock.ts";
import { blobKey, setBlobStoreForTests, type StoredObject } from "../src/lib/store.ts";
import { bootstrap, key, type Deployment } from "./helpers/client.ts";

const PIECE = DEFAULTS.workerChunkBytes;
/** New versions of the transcript. */
const AN_HOUR = 37;
const A_DAY = 24 * AN_HOUR;
const DAYS = 10;
const SID = "0b5f6b4e-1111-4222-8333-444455556666";

/** Ahead of the real time, so that no alarm of the object comes by itself beside those that the test runs. */
const clock = { t: Date.now() + 365 * DAY_MS };
const bucket = new Map<string, StoredObject>();
let dep: Deployment;

const stub = () => env.CONTROL.getByName("control");
const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), async (c: Control) => fn((c as unknown as { app: App }).app));
const sum = (sizes: Iterable<number>) => [...sizes].reduce((a, b) => a + b, 0);
const held = () => sum([...bucket.values()].map((o) => o.size));

/** The chunks of version `v`: whole pieces, then the last one, which is new in every version. The transcript fills one piece a day. */
function chunksOf(v: number): Chunk[] {
  const size = Math.round((v * PIECE) / A_DAY);
  const whole = Math.floor(size / PIECE);
  // Two ids differ in their first digits, as two hashes do.
  const id = (kind: number, n: number) => `${kind}${n.toString(16).padStart(11, "0")}`.padEnd(64, "0");
  const chunks = Array.from({ length: whole }, (_, n) => ({ sha256: id(1, n), size: PIECE }));
  return size % PIECE === 0 ? chunks : [...chunks, { sha256: id(2, v), size: size % PIECE }];
}

/** The laptop syncs version `v`: check, upload what the hub does not have, and commit a moment later. */
async function sync(app: App, v: number): Promise<void> {
  const chunks = chunksOf(v);
  const p = { kind: "device", id: dep.laptop.device.deviceId, name: "Mac", deviceKind: "laptop" } as FilesPrincipal & { deviceKind: "laptop" };
  const writes = chunks.map((c) => ({ ...c, existed: bucket.has(blobKey(c.sha256)) }));
  for (const w of writes) if (!w.existed) bucket.set(blobKey(w.sha256), { key: blobKey(w.sha256), size: w.size, uploaded: clock.t - 100 });
  const gone = await app.blobsReported({ kind: "device", id: p.id, laptop: true }, writes);
  expect(gone).toEqual({ ok: true, value: [] });
  const put = { op: "put", path: `sessions/${SID}/transcript.jsonl`, base: { any: true }, kind: "file", mtimeMs: clock.t, size: sum(chunks.map((c) => c.size)), chunks, crc32: "00000000", exec: false, contentId: await contentIdOf(chunks) };
  const req = { idempotencyKey: key(v), changes: [put], epochs: { [SID]: 0 }, options: { autoParents: true } };
  await app.commit(p, "agt_claude", req as unknown as CommitRequest, "test", { hash: String(v) });
}

beforeAll(async () => {
  setClock(() => clock.t);
  setBlobStoreForTests({
    head: async (k) => bucket.get(k) ?? null,
    get: async () => null,
    getText: async () => null,
    putBlob: async () => ({ existed: false }),
    put: async () => undefined,
    list: async (prefix, cursor, limit) => {
      const keys = [...bucket.keys()].filter((k) => k.startsWith(prefix) && (cursor === null || k > cursor)).sort();
      return { objects: keys.slice(0, limit).map((k) => bucket.get(k)!), cursor: keys.length > limit ? keys[limit - 1]! : null };
    },
    delete: async (keys) => keys.forEach((k) => bucket.delete(k)),
  });
  dep = await bootstrap("none");
  await runDurableObjectAlarm(stub()); // the cleanup's days start here
});

afterAll(() => {
  setClock(null);
  setBlobStoreForTests(null);
});

it("holds the newest versions and at most one day of released pieces, not 7 days of uploads", async () => {
  const uploads = new Map<string, StoredObject>();
  const days: { live: number; before: number; after: number; sevenDays: number }[] = [];
  for (let day = 1, v = 0; day <= DAYS; day++) {
    for (let h = 0; h < 24; h++) {
      const from = clock.t;
      await withApp(async (app) => {
        for (let i = 1; i <= AN_HOUR; i++) {
          clock.t = from + Math.round((i * HOUR_MS) / AN_HOUR);
          await sync(app, ++v);
        }
      });
      for (const [k, o] of bucket) uploads.set(k, o);
      if (h < 23) await runDurableObjectAlarm(stub()); // the hourly prune; GC is due with the last hour of the day
    }
    // What a stored version names: the newest historyMaxVersionsPerPath versions, the current one included.
    const live = new Map<string, number>();
    for (let n = Math.max(1, v - DEFAULTS.historyMaxVersionsPerPath + 1); n <= v; n++) for (const c of chunksOf(n)) live.set(blobKey(c.sha256), c.size);
    const before = held();
    do await runDurableObjectAlarm(stub());
    while (await withApp((app) => app.db.getMeta<{ gcRunning: boolean }>("maint")!.gcRunning));
    // Nothing that a version names is gone, and nothing else is left.
    expect([...bucket.keys()].sort()).toEqual([...live.keys()].sort());
    expect(await withApp((app) => app.storageBytes())).toBe(held());
    // What the rule before D-351 would hold after this run: it kept every upload for 7 days, released or not.
    const sevenDays = sum([...uploads.values()].filter((o) => live.has(o.key) || clock.t - o.uploaded < DEFAULTS.gcGraceDays * DAY_MS).map((o) => o.size));
    days.push({ live: sum(live.values()), before, after: held(), sevenDays });
  }
  const aDay = sum([...uploads.values()].map((o) => o.size)) / DAYS;
  const gb = (bytes: number) => Math.round(bytes / 1e7) / 100;
  expect(gb(aDay)).toBe(1.86);
  // The versions that history keeps, and before a run at most the pieces that one day released.
  for (const d of days) {
    expect(d.after).toBe(d.live);
    expect(d.before - d.live).toBeLessThanOrEqual(aDay + PIECE);
  }
  const { before, after, sevenDays } = days[DAYS - 1]!;
  expect({ before: gb(before), after: gb(after), sevenDays: gb(sevenDays) }).toEqual({ before: 3.41, after: 1.55, sevenDays: 13.06 });
}, 180_000); // 4 seconds, and up to a minute on a very busy computer
