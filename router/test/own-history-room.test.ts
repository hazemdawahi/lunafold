// Earlier versions of files give way before anything waits (state.md §7.2, D-808): on made-up logs, on all three kinds of
// storage, against a model of the rule. What is listed can be read and restored, what is not is gone, and what must never
// give way is there.
import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { DAY_MS, HOUR_MS } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { blobKey, blobStore } from "../src/lib/store.ts";
import { call, fails, ok, type Json } from "./helpers/client.ts";
import { advance, change, commit, deploy, hub, laptop, meta, moved, nextKey, piece, restart, spend, status, until, upload, useOwnHub, vars, withApp, type Piece } from "./helpers/own-hub.ts";

useOwnHub();
const ns = () => `/v1/ns/${hub.dep.space.spaceId}`;
const q = encodeURIComponent;

/** One version as the test knows it. */
interface Version {
  path: string;
  seq: number;
  piece: Piece;
  /** The commit that replaced it (its time), or that deleted it. */
  replacedAt?: number;
  deletedAt?: number;
}
const known: Version[] = [];
const current = (path: string) => known.find((v) => v.path === path && v.replacedAt === undefined && v.deletedAt === undefined);

async function write(path: string, p?: Piece): Promise<Version> {
  p ??= await upload(3000 + Math.round(Math.random() * 5000));
  hub.t += 1000; // a commit comes after its upload: only so GC knows that the blob was named since
  const { seq } = await ok(commit([await change(path, [p])]));
  const before = current(path);
  if (before !== undefined) before.replacedAt = hub.t;
  const v: Version = { path, seq, piece: p };
  known.push(v);
  return v;
}

async function remove(path: string): Promise<void> {
  await ok(commit([{ op: "delete", path, base: { any: true }, recursive: true }]));
  for (const v of known) if ((v.path === path || v.path.startsWith(`${path}/`)) && v.replacedAt === undefined && v.deletedAt === undefined) v.deletedAt = hub.t;
}

/** All pages of a path's history, a few rows at a time. */
async function history(path: string, limit: number): Promise<Json[]> {
  const out: Json[] = [];
  for (let before: number | null = null; ; ) {
    const page: Json = await ok(call("GET", `${ns()}/history?path=${q(path)}&limit=${limit}${before === null ? "" : `&beforeSeq=${before}`}`, laptop()));
    expect(page.versions.length).toBeLessThanOrEqual(limit);
    out.push(...page.versions);
    before = page.nextBeforeSeq;
    if (before === null) return out;
    expect(page.versions.length, "a page that is not the last one").toBe(limit);
  }
}

const read = (v: Version) => call("GET", `${ns()}/file?path=${q(v.path)}&atSeq=${v.seq}`, laptop());
const isStored = async (p: Piece) => (await blobStore(env).head(blobKey(p.sha))) !== null;
const from = async () => ((await status()).storage.historyFrom as number | undefined) ?? 0;
const stays = (v: Version, since: number) => v.replacedAt === undefined || v.replacedAt >= since;

/** Holds everything that the hub lists and serves against the rule. A restore names its contents anew, so it comes last in a test. */
async function check(since: number, restores = true): Promise<void> {
  for (const path of new Set(known.map((v) => v.path))) {
    const mine = known.filter((v) => v.path === path);
    const want = mine.filter((v) => stays(v, since)).map((v) => v.seq).sort((a, b) => b - a);
    for (const limit of [1, 3, 100]) {
      const listed = (await history(path, limit)).filter((r) => r.entry !== null).map((r) => r.seq as number);
      expect(listed, `${path}, ${limit} a page, from ${since}`).toEqual(want);
    }
  }
  for (const v of known) {
    const res = await read(v);
    if (stays(v, since)) {
      expect(res.status, `${v.path} at ${v.seq}`).toBe(200);
      expect(await sha256Hex(new Uint8Array(await res.arrayBuffer()))).toBe(v.piece.sha);
      if (!restores) continue;
      const to = `back/${v.seq}`;
      await ok(call("POST", `${ns()}/restore`, laptop(), { idempotencyKey: nextKey(), path: v.path, seq: v.seq, to }));
      const back = await call("GET", `${ns()}/file?path=${q(to)}`, laptop());
      expect(await sha256Hex(new Uint8Array(await back.arrayBuffer()))).toBe(v.piece.sha);
    } else {
      expect(res.status, `${v.path} at ${v.seq}`).toBe(404);
      await fails(call("POST", `${ns()}/restore`, laptop(), { idempotencyKey: nextKey(), path: v.path, seq: v.seq, to: `back/${v.seq}` }), 404, "not_found");
    }
  }
}

/** Sets the budget so that what is stored is this share of it, in percent. */
const near = (percent: number, more = 0) =>
  withApp((app) => {
    app.settingsStore.update({ storageBudgetBytes: 1_000_000_000 });
    app.db.setMeta("storage_bytes", (1_000_000_000 * percent) / 100 + more);
  });
/** What the hub has stored is this share of a budget made for it. */
const tight = (percent: number) => withApp((app) => void app.settingsStore.update({ storageBudgetBytes: Math.floor((app.storageBytes() * 100) / percent) }));
/** The hourly part, and the steps of a GC run that it began. */
async function hour(): Promise<void> {
  await advance(HOUR_MS);
  for (let i = 0; i < 20 && (await meta("maint")).gcRunning; i++) await advance(1500);
}

const STORES = ["own", "both", "bucket"] as const;
async function becomes(store: (typeof STORES)[number]): Promise<void> {
  known.length = 0;
  if (store === "own") return;
  deploy("r2");
  await restart();
  await until(moved);
  if (store === "bucket") vars.BLOBS = undefined;
  await restart();
}

describe.each(STORES)("with its files in: %s", (store) => {
  it("lets the oldest replaced versions go, a day at once, and keeps every one that is still listed", async () => {
    await becomes(store);
    const paths = ["a.txt", "src/b.txt", "src/c.txt", "gone/d.txt", "gone/e.txt"];
    let step = 0;
    for (let day = 0; day < 9; day++) {
      for (const path of paths) {
        // Some days have two versions, some none; one comes back to contents that it had before.
        step += 1;
        if (step % 4 === 0) continue;
        await write(path, step % 7 === 0 ? known.find((v) => v.path === path)?.piece : undefined);
        if (step % 3 === 0) await write(path);
      }
      if (day === 2) await remove("src/c.txt"); // and written again on a later day
      if (day === 4) await remove("gone");
      await advance(DAY_MS);
    }
    await remove("gone");
    const seen = known.length;
    await tight(84);
    await hour();
    expect([await from(), known.length]).toEqual([0, seen]);
    await check(0, false);

    let last = 0;
    let moves = 0;
    for (let i = 0; i < 12; i++) {
      await tight(86);
      const before = await withApp((app) => app.storageBytes());
      await hour();
      await hour();
      const since = await from();
      expect(since).toBeGreaterThanOrEqual(last);
      expect(since).toBeLessThanOrEqual(hub.t - DEFAULTS.historyGiveMinDays * DAY_MS);
      if (since > last) {
        moves += 1;
        expect(await withApp((app) => app.storageBytes())).toBeLessThan(before);
      }
      for (const v of known) if (stays(v, since)) expect(await isStored(v.piece), `${v.path} at ${v.seq}`).toBe(true);
      last = since;
    }
    expect(moves).toBeGreaterThan(0);
    await check(last);
    // The log itself is whole: a device that was away reads every change.
    const feed = await ok(call("GET", `${ns()}/changes?since=0&limit=1000`, laptop()));
    expect(feed.changes[0].seq).toBe(1);
    // A folder that was deleted comes back as its delete found it.
    const folder = (await ok(call("GET", `${ns()}/deleted?prefix=`, laptop()))).items.find((i: Json) => i.path === "gone");
    await ok(call("POST", `${ns()}/restore`, laptop(), { idempotencyKey: nextKey(), path: "gone", seq: folder.lastEntry.version, to: "again", recursive: true }));
    for (const name of ["d.txt", "e.txt"]) {
      const newest = known.filter((v) => v.path === `gone/${name}`).sort((a, b) => b.seq - a.seq)[0]!;
      const back = await call("GET", `${ns()}/file?path=again/${name}`, laptop());
      expect(await sha256Hex(new Uint8Array(await back.arrayBuffer())), name).toBe(newest.piece.sha);
    }
  });

  it("begins at its share of the budget, and one byte below it not", async () => {
    await becomes(store);
    const first = await write("a.txt");
    const second = await write("a.txt");
    await advance(3 * DAY_MS);
    await until(async () => !(await meta("maint")).gcRunning);
    const give = async (more: number) => {
      await near(DEFAULTS.historyGivePercent, more);
      // The last run left the same, so none begins for what it would find.
      await withApp((app) => app.db.setMeta("maint", { ...app.db.getMeta<Json>("maint"), gcLeft: app.storageBytes() }));
      await advance(HOUR_MS);
      return from();
    };
    expect(await give(-1)).toBe(0);
    await check(0, false);
    expect(await give(0)).toBeGreaterThan(first.replacedAt!);
    for (let i = 0; i < 20 && (await meta("maint")).gcRunning; i++) await advance(1500);
    expect([await isStored(first.piece), await isStored(second.piece)]).toEqual([false, true]);
    await check(await from());
  });
});

it("stops as soon as what stays would be under its share, and never enters the last day", async () => {
  known.length = 0;
  const olds: Version[] = [];
  for (let day = 0; day < 6; day++) {
    olds.push(await write("a.bin", await upload(100_000)));
    await advance(DAY_MS);
  }
  const start = hub.t;
  await until(async () => !(await meta("maint")).gcRunning);
  const set = (storageBytes: number, budget: number) =>
    withApp((app) => {
      app.settingsStore.update({ storageBudgetBytes: budget });
      app.db.setMeta("storage_bytes", storageBytes);
      app.db.setMeta("maint", { ...app.db.getMeta<Json>("maint"), gcLeft: storageBytes });
    });
  // Two of the versions have to go for 75 %: 860,000 less 100,000 is 76 %.
  await set(860_000, 1_000_000);
  await advance(HOUR_MS);
  const since = await from();
  expect(olds.map((v) => stays(v, since))).toEqual([false, false, true, true, true, true]);
  // With no room at all everything but the last day goes.
  await until(async () => !(await meta("maint")).gcRunning);
  await set(5_000_000, 1_000_000);
  await advance(HOUR_MS);
  expect(await from()).toBeLessThanOrEqual(hub.t - DAY_MS);
  expect(await from()).toBeGreaterThan(olds[3]!.replacedAt!);
  expect(olds.at(-2)!.replacedAt! + DAY_MS).toBeLessThanOrEqual(start);
  expect(olds.map((v) => stays(v, 0) && v.replacedAt === undefined).at(-1)).toBe(true);
  await until(async () => !(await meta("maint")).gcRunning);
  await check(await from());
});

it("leaves alone what a held commit and the prompts of a session name, and moves nothing for what frees nothing", async () => {
  known.length = 0;
  const [held, shown, both] = [await write("held.txt"), await write("shown.txt"), await write("both.txt")];
  await write("held.txt");
  await write("shown.txt");
  await write("both.txt");
  await write("copy.txt", both.piece); // still current elsewhere
  // A commit that waits for the owner, and a prompt that shows a picture.
  const [guarded] = [await change("again.txt", [held.piece])];
  await fails(call("POST", `${ns()}/commit`, laptop(), { idempotencyKey: nextKey(), changes: [guarded], options: { clientGuard: { reason: "batch_threshold", deleteCount: 60 } } }), 409, "mass_delete_guard");
  await withApp((app) => {
    const real = app.sessions.events.blobRefs.bind(app.sessions.events);
    app.sessions.events.blobRefs = (into) => (into.add(shown.piece.sha), real(into));
  });
  await advance(3 * DAY_MS);
  await until(async () => !(await meta("maint")).gcRunning);
  await withApp((app) => {
    app.settingsStore.update({ storageBudgetBytes: 1_000_000 });
    app.db.setMeta("storage_bytes", 2_000_000);
    app.db.setMeta("maint", { ...app.db.getMeta<Json>("maint"), gcLeft: 2_000_000, nextGive: 0 });
  });
  await advance(HOUR_MS);
  expect(await from()).toBe(0);
  // It asks again a day later, not every hour: each look reads the whole log.
  expect((await meta("maint")).nextGive).toBe(hub.t + DAY_MS);
  await check(0);
});

it("takes the day only up to the share that a cleanup may have, and goes on the next day", async () => {
  known.length = 0;
  const old = await write("a.txt");
  await write("a.txt");
  await advance(3 * DAY_MS);
  await until(async () => !(await meta("maint")).gcRunning);
  await spend(DEFAULTS.doDropRowsPercent);
  await near(90);
  await withApp((app) => app.db.setMeta("maint", { ...app.db.getMeta<Json>("maint"), gcLeft: app.storageBytes() }));
  await advance(HOUR_MS);
  expect(await from()).toBeGreaterThan(old.replacedAt!);
  expect([(await meta("maint")).gcRunning, await isStored(old.piece)]).toEqual([true, true]);
  const due = await withApp((app) => app.maintenance.nextDeadline(hub.t));
  expect(due - hub.t).toBeGreaterThanOrEqual(HOUR_MS - 1000); // no alarm each second meanwhile
  await fails(read(old), 404, "not_found");
  hub.t = (Math.floor(hub.t / DAY_MS) + 1) * DAY_MS;
  await until(async () => !(await meta("maint")).gcRunning);
  expect(await isStored(old.piece)).toBe(false);
});
