// The own storage beside a bucket (state.md §2.4, D-506): a deploy with a bucket starts the move, every file stays
// readable at every step of it, nothing leaves the own storage before the bucket has it, and a bucket that refuses stops
// neither new work nor the newest.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS, UPLOAD_HEADER, UPLOAD_HEADER_WAIT } from "../../contracts/ts/src/index.ts";
import { MovingStore } from "../src/blobs/moving.ts";
import { shardOf } from "../src/blobs/own.ts";
import type { Control } from "../src/control/control.ts";
import { HOUR_MS, nextUtcMidnight } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { blobKey, setBlobStoreForTests } from "../src/lib/store.ts";
import { call, device, fails, ok, sleep, stepUp, webLogin } from "./helpers/client.ts";
import {
  MIB, accept, advance, between, bucketKeys, but, cleanupWarnings, commit, controlRuns, deploy, dropFromBucket, hub, inBucket, inOwn, laptop, meta, moved, name, nextKey, own, piece, plainBucket, put, readAll, refuseAll, save, saveMany,
  spend, status, stub, until, upload, used, useOwnHub, vars, withApp,
} from "./helpers/own-hub.ts";

const DAY = DEFAULTS.gcIntervalHours * HOUR_MS;

describe("the move to a bucket", () => {
  useOwnHub();

  it("reads every file at every step, and says how far it is", async () => {
    await save("video.bin", 4 * MIB, 4 * MIB, 1000);
    await saveMany(600, (i) => `src/f${i}.txt`);
    expect(await bucketKeys()).toEqual([]);
    expect((await status()).storage).toEqual({ kind: "do", usedBytes: expect.any(Number) });

    deploy("r2");
    await readAll();
    const seen: number[] = [];
    await until(async () => {
      await readAll(10);
      const { storage } = await status();
      expect([storage.kind, storage.own]).toEqual([(await meta("home")) === "own" ? "do" : "r2", true]);
      if (storage.move?.copiedBytes > 0) seen.push(storage.move.copiedBytes / storage.move.totalBytes);
      return moved();
    });
    // More than one step, each one further than the last.
    expect(seen.length).toBeGreaterThan(1);
    expect(seen).toEqual([...new Set(seen)].sort((a, b) => a - b));
    expect(seen.at(-1)).toBeLessThanOrEqual(1);
    await readAll();
    for (const p of [...hub.files.values()].flat()) expect([await inBucket(p), await inOwn(p)]).toEqual([true, true]);
    expect((await status()).storage).toEqual({ kind: "r2", usedBytes: expect.any(Number), own: true });
    // Nothing more is due before the hourly work.
    expect([await meta("move"), await withApp((app) => app.maintenance.move.due(hub.t))]).toEqual([null, Infinity]);
  });

  it("ends a step after its bytes or its keys, and the hub answers while one runs", async () => {
    let puts = 0;
    await save("five.bin", 4 * MIB, 4 * MIB, 4 * MIB, 4 * MIB, 4 * MIB);
    await saveMany(300, (i) => `src/f${i}.txt`);
    deploy("r2");
    // The first copy waits in the bucket, as long as this test likes.
    const held = { here: false, open: false };
    hub.refuse = async (op) => {
      if (op !== "put") return false;
      puts++;
      if (held.here) return false;
      held.here = true;
      while (!held.open) await sleep(1);
      return false;
    };
    const step = advance(1500);
    while (!held.here) await sleep(1);
    await save("meanwhile.txt", 3000);
    expect((await ok(call("PUT", "/v1/mode", laptop(), { mode: "cloud" }))).mode).toBe("cloud");
    (await device(hub.dep.laptop.token, "laptop")).peer.close();
    held.open = true;
    await step;
    const steps = [{ keys: puts - 1, bytes: (await status()).storage.move.copiedBytes as number }];
    while (!(await moved())) {
      const before = { puts, bytes: (await meta("move")).copiedBytes };
      await advance(1500);
      steps.push({ keys: puts - before.puts, bytes: ((await meta("move"))?.copiedBytes ?? before.bytes) - before.bytes });
    }
    // The last object of a step can be 4 MiB.
    for (const s of steps) expect(s.keys <= DEFAULTS.blobBatchMaxCount && s.bytes < DEFAULTS.doMoveStepMaxBytes + 4 * MIB, JSON.stringify(s)).toBe(true);
    expect(steps.length).toBeGreaterThan(1);
    await readAll();
  });

  it("sends new files to the bucket, and keeps them here too while the free day has room for that", async () => {
    await save("before.txt", 5000);
    deploy("r2");
    const [both] = await save("both.txt", 5000);
    expect([await inBucket(both!), await inOwn(both!)]).toEqual([true, true]);

    // A Worker from before the deploy is refused, so its device sends the piece again, to a new one.
    const late = await piece(700);
    const old = env.BLOBS!.getByName(String(shardOf(blobKey(late.sha))));
    expect(await old.write([{ key: blobKey(late.sha), offset: 0, size: 700, data: late.bytes }])).toMatchObject({ ok: false, error: { code: "unavailable" } });
    await ok(put(late), 201);
    expect(await inBucket(late)).toBe(true);

    await spend(90);
    const [one] = await save("one.txt", 5000);
    expect([await inBucket(one!), await inOwn(one!)]).toEqual([true, false]);
    // The move waits for the next free day as well.
    expect(await withApp((app) => app.maintenance.move.due(hub.t))).toBe(nextUtcMidnight(hub.t));
    await advance(1500);
    expect(await meta("home")).toBe("both");
    await readAll();
    await advance(nextUtcMidnight(hub.t) - hub.t + 1000);
    await until(moved);
    await readAll();
  });

  it("takes rows of the free day only for the copies that it keeps here, and none for what can wait in its last four tenths", async () => {
    deploy("r2");
    await save("a.txt", 5000);
    await until(moved);
    const waits = { [UPLOAD_HEADER]: UPLOAD_HEADER_WAIT };
    const send = async (percent: number, headers = {}) => {
      await spend(percent);
      const p = await piece(500);
      await ok(call("PUT", `/v1/blobs/${p.sha}`, laptop(), p.bytes, headers), 201);
      return [await inBucket(p), await inOwn(p)];
    };
    const wait = 100 - DEFAULTS.doWaitReservePercent;
    const live = 100 - DEFAULTS.doRowsReservePercent;
    expect([await send(wait - 1, waits), await send(wait, waits), await send(wait), await send(live - 1), await send(live)]).toEqual([
      [true, true], [true, false], [true, true], [true, true], [true, false],
    ]);

    // Four rows for a large piece, and none for one that this storage had no room for.
    await spend(0);
    const rows = async (refused: boolean) => {
      const p = await piece(4 * MIB);
      const open = refused ? between(p, "keep", () => Promise.reject(new Error("no room"))) : () => {};
      const before = (await used()).rows;
      await ok(put(p), 201);
      open();
      expect(await inBucket(p)).toBe(true);
      return (await used()).rows - before;
    };
    // The count saves itself now and then, which is a row too.
    expect(Math.abs((await rows(true)) + 4 - (await rows(false)))).toBeLessThanOrEqual(1);
  });

  it("goes on after a bucket that failed anywhere, and after an object that was replaced in the middle of a step", async () => {
    await save("video.bin", 4 * MIB, 1000);
    await saveMany(300, (i) => `src/f${i}.txt`);
    deploy("r2");
    // It fails after some puts, again and again. What it took before that counts.
    let last = 0;
    for (const puts of [0, 7, 40]) {
      let left = puts;
      hub.refuse = (op) => op === "put" && --left < 0;
      await advance(HOUR_MS);
      await readAll();
      const { copiedBytes } = (await status()).storage.move;
      expect(copiedBytes > last, String(puts)).toBe(puts > 0);
      last = copiedBytes;
    }

    // `Control` is replaced while a copy is on its way.
    let waiting = false;
    let puts = 0;
    hub.refuse = async (op) => {
      if (op === "put" && ++puts > 20) waiting = true;
      while (waiting) await sleep(5);
      return false;
    };
    hub.t += HOUR_MS;
    const cut = runDurableObjectAlarm(stub()).catch(() => undefined);
    while (!waiting) await sleep(1);
    await runInDurableObject(stub(), (_c: Control, state) => state.abort()).catch(() => undefined);
    await cut;
    waiting = false;
    accept();
    await readAll();
    expect(await moved()).toBe(false);
    await until(moved);
    await readAll();
    // Nothing is missing there, and nothing is there under a wrong name.
    for (const p of [...hub.files.values()].flat()) expect(await inBucket(p)).toBe(true);
    for (const k of await bucketKeys("blobs/")) expect(blobKey(await sha256Hex(new Uint8Array(await (await env.BUCKET!.get(k))!.arrayBuffer())))).toBe(k);
  });

  it("deletes nothing, and says why, as long as the bucket refuses", async () => {
    const [p] = await save("a.txt", 5000);
    const before = (await own.list("", null, 1000)).objects.map((o) => o.key);
    deploy("r2");
    refuseAll();
    for (let i = 0; i < 2; i++) await advance(HOUR_MS);
    expect(await cleanupWarnings()).toEqual([]);
    for (let i = 0; i < 10; i++) await advance(HOUR_MS);
    const [warning] = await cleanupWarnings();
    expect(warning.details).toMatchObject({ part: "move", error: expect.stringContaining("the bucket refuses") });
    expect(warning.message).toContain("copying the files to the bucket");
    expect((await own.list("", null, 1000)).objects.map((o) => o.key)).toEqual(expect.arrayContaining(before));
    await readAll();
    accept();
    await advance(HOUR_MS);
    await until(moved);
    expect(await cleanupWarnings()).toEqual([]);
    expect(await inBucket(p!)).toBe(true);
  });

  it("does not bring back what a purge took", async () => {
    const web = await webLogin(hub.dep.admin.token);
    await saveMany(300, (i) => `src/f${i}.txt`);
    const gone = [...(await save("secret.txt", 5000)), ...(await save("other.txt", 5000))];
    deploy("r2");
    await advance(1500);
    expect(await moved()).toBe(false);
    await stepUp(web);
    await ok(call("POST", `/v1/ns/${hub.dep.space.spaceId}/purge`, { cookie: web.cookie }, { idempotencyKey: nextKey(), paths: ["secret.txt", "other.txt"] }));
    hub.files.delete("secret.txt");
    hub.files.delete("other.txt");
    await advance(DAY + 1);
    await until(async () => (await moved()) && !(await meta("maint")).gcRunning);
    for (const p of gone) expect([await inBucket(p), await inOwn(p)]).toEqual([false, false]);
    await readAll();
  });

  it("belongs to a deploy with both: any other one is refused from the first new file or the first step on", async () => {
    await saveMany(300, (i) => `src/f${i}.txt`);
    const absent = { sha256s: ["0".repeat(64)] };
    for (const begin of [() => save("b.txt", 5000), () => advance(1500)]) {
      await withApp((app) => (app.db.setMeta("home", "own"), app.resetCaches()));
      // Until then the deploy from before can come back.
      deploy("r2");
      await readAll(20);
      deploy("do");
      await readAll(20);
      deploy("r2");
      await begin();
      expect(await meta("home")).toBe("both");
      deploy("do");
      expect((await fails(call("POST", "/v1/blobs/missing", laptop(), absent), 503, "unavailable")).message).toContain("in a bucket");
    }
    deploy("r2");
    await save("c.txt", 5000);
    const { BLOBS } = vars;
    vars.BLOBS = undefined;
    expect((await fails(call("POST", "/v1/blobs/missing", laptop(), absent), 503, "unavailable")).message).toContain("in its own storage");
    vars.BLOBS = BLOBS;
    await until(moved);
    await readAll();
  });

  it("brings everything also when the bucket refused a Worker while `Control` still ran the deploy from before", async () => {
    const [old] = await save("old.txt", 5000);
    hub.t += 2 * HOUR_MS;
    await save("young.txt", 5000);
    await controlRuns("do");
    expect(await stub().bucketRefused()).toMatchObject({ ok: true });
    deploy("r2");
    await controlRuns("r2");
    await until(moved);
    expect(await inBucket(old!)).toBe(true);
    await readAll();
  });

  it("does not lose a commit that waits for a yes when the deploy from before comes back in its first second", async () => {
    const web = await webLogin(hub.dep.admin.token);
    const long = Array.from({ length: 4 }, (_, i) => String(i).repeat(250)).join("/");
    await saveMany(1000, (i) => `${long}/f${i}.txt`);
    hub.t += HOUR_MS;
    deploy("r2");
    const changes = [...hub.files.keys()].map((path) => ({ op: "delete", path, base: { any: true } }));
    const held = await fails(commit(changes), 409, "mass_delete_guard");
    // Its body is in the bucket alone, and the record says so.
    expect([(await bucketKeys("guards/")).length, await meta("home")]).toEqual([1, "both"]);
    deploy("do");
    await stepUp(web);
    const confirm = () => call("POST", `/v1/guards/${held.details.confirmationId as string}/confirm`, { cookie: web.cookie }, {});
    await fails(confirm(), 503, "unavailable");
    deploy("r2");
    await ok(confirm());
    hub.files.clear();
    await until(moved);
  });

  it("brings nothing to a bucket that another hub uses, and goes on when that one has left", async () => {
    await save("a.txt", 5000);
    await env.BUCKET!.put("hubs/dep_other.json", JSON.stringify({ origin: "https://other.example" }));
    deploy("r2");
    for (let i = 0; i < 4; i++) await advance(HOUR_MS);
    const [warning] = await cleanupWarnings();
    expect(warning.details).toMatchObject({ part: "move", error: expect.stringContaining("https://other.example") });
    expect(await bucketKeys("blobs/")).toEqual([]);
    await readAll();
    await env.BUCKET!.delete("hubs/dep_other.json");
    // For two days it could come back.
    await advance(HOUR_MS);
    expect((await cleanupWarnings())[0].details.error).toContain("the files stay here for now");
    await advance(2 * DAY);
    await until(moved);
    expect(await cleanupWarnings()).toEqual([]);
    await readAll();
  });

  it("runs to an S3 bucket by the same code", async () => {
    await save("video.bin", 4 * MIB, 1000);
    await saveMany(20, (i) => `src/f${i}.txt`);
    const objects = s3();
    deploy("s3");
    await until(moved);
    await save("after.txt", 5000);
    expect((await status()).storage).toEqual({ kind: "s3", usedBytes: expect.any(Number), own: true });
    for (const p of [...hub.files.values()].flat()) expect(await sha256Hex(objects.get(blobKey(p.sha))!)).toBe(p.sha);
    expect(await bucketKeys()).toEqual([]);
    await readAll();
  });
  afterEach(() => vi.unstubAllGlobals());

  /** An S3 bucket in memory, in place of the network: what the hub asks of one, and nothing else. */
  function s3(): Map<string, Uint8Array> {
    const objects = new Map<string, Uint8Array>();
    Object.assign(env, { S3_ENDPOINT: "https://s3.example.com", S3_BUCKET: "files", S3_ACCESS_KEY_ID: "id", S3_SECRET_ACCESS_KEY: "secret" });
    vi.stubGlobal("fetch", async (request: Request) => {
      const url = new URL(request.url);
      const name = decodeURIComponent(url.pathname.slice("/files/".length));
      const had = objects.get(name);
      const headers = { "Last-Modified": new Date(hub.t).toUTCString(), "Content-Length": String(had?.byteLength) };
      if (url.searchParams.has("list-type")) return new Response("<ListBucketResult/>");
      if (request.method === "PUT") {
        if (request.headers.get("If-None-Match") === "*" && had !== undefined) return new Response(null, { status: 412 });
        objects.set(name, new Uint8Array(await request.arrayBuffer()));
        return new Response(null);
      }
      if (had === undefined) return new Response(null, { status: 404 });
      if (request.method === "HEAD") return new Response(null, { headers });
      const [, from, to] = /^bytes=(\d+)-(\d+)$/.exec(request.headers.get("Range") ?? "") ?? [];
      if (from === undefined) return new Response(had.slice(), { headers });
      return new Response(had.slice(Number(from), Number(to) + 1), { status: 206, headers: { "Content-Range": `bytes ${from}-${to}/${had.byteLength}` } });
    });
    return objects;
  }
});

describe("the own storage beside the bucket", () => {
  useOwnHub("r2");

  it("carries the work while the bucket refuses, and hands it over once it answers", async () => {
    await save("known.txt", 5000);
    const [far] = await save("far.txt", 5000);
    await own.delete([blobKey(far!.sha)]);
    await readAll();

    refuseAll();
    // New files, one by one, in a batch and over WebDAV, a large one too. What is here is read, and a check lists what
    // nobody shows.
    await save("new.bin", 4 * MIB, 5000);
    await saveMany(30, (i) => `new/f${i}.txt`);
    const { password } = await ok(call("POST", "/v1/app-passwords", { token: hub.dep.admin.token }, { name: "Finder", spaces: null }), 201);
    const note = await piece(5000);
    const saved = await exports.default.fetch(
      new Request(`https://router.test/dav/${hub.dep.space.davName}/new-note.bin`, { method: "PUT", headers: { Authorization: `Basic ${btoa(`luna:${password}`)}` }, body: note.bytes as Uint8Array<ArrayBuffer> }),
    );
    expect(saved.status).toBe(201);
    hub.files.set("new-note.bin", [note]);
    hub.files.delete("far.txt");
    await readAll();
    await fails(call("GET", `/v1/blobs/${far!.sha}`, laptop()), 500, "internal");
    expect((await ok(call("POST", "/v1/blobs/missing", laptop(), { sha256s: [far!.sha] }))).missing).toEqual([far!.sha]);
    const fresh = [...hub.files].filter(([path]) => path.startsWith("new")).flatMap(([, parts]) => parts);
    for (const p of fresh) expect([await inBucket(p), await inOwn(p)]).toEqual([false, true]);
    // The status does not call this a move, and says after three tries what is wrong.
    expect([await meta("home"), (await status()).storage]).toEqual(["both", { kind: "r2", usedBytes: expect.any(Number), own: true }]);
    await advance(1500);
    expect(await cleanupWarnings()).toEqual([]);
    for (let i = 0; i < 2; i++) await advance(HOUR_MS);
    expect((await cleanupWarnings())[0].details).toMatchObject({ part: "move", error: expect.stringContaining("the bucket refuses") });

    accept();
    await advance(HOUR_MS);
    await until(moved);
    for (const p of fresh) expect(await inBucket(p)).toBe(true);
    expect(await cleanupWarnings()).toEqual([]);
    hub.files.set("far.txt", [far!]);
    await readAll();
  });

  it("finds what goes to the bucket between two looks", async () => {
    const bucket = plainBucket();
    const p = await piece(5000);
    const key = blobKey(p.sha);
    /** The own storage, but the object goes to the bucket right before it is asked for it. */
    const leaving = but(own, {
      get: async () => (await bucket.putBlob(p.sha, p.bytes), await own.delete([key]), null),
      head: async () => (await bucket.putBlob(p.sha, p.bytes), await own.delete([key]), null),
    });
    const store = new MovingStore(bucket, leaving, async () => undefined);
    for (const look of [async () => (await store.get(key))?.size, async () => (await store.head(key))?.size]) {
      await dropFromBucket(p);
      await own.putBlob(p.sha, p.bytes);
      expect(await look()).toBe(5000);
      expect(await inOwn(p)).toBe(false);
    }
    // A check asks the other way round: one that is here at its look counts as stored, wherever it goes next.
    await dropFromBucket(p);
    await own.putBlob(p.sha, p.bytes);
    const order: string[] = [];
    const watched = but(bucket, { head: async (k) => (order.push(k), bucket.head(k)) });
    expect((await new MovingStore(watched, own, async () => undefined).heads([key, "blobs/absent"])).map((o) => o?.size)).toEqual([5000, undefined]);
    expect(order).toEqual(["blobs/absent"]);
  });

  it("waits once for a bucket that does not answer, and not at every call", async () => {
    const bucket = plainBucket();
    setBlobStoreForTests(new MovingStore(bucket, own, () => stub().bucketRefused(), 100));
    let asked = 0;
    let silent = true;
    hub.refuse = async () => {
      asked++;
      while (silent) await sleep(5);
      return false;
    };
    await save("video.bin", 4 * MIB, 4 * MIB, 1000);
    await saveMany(20, (i) => `src/f${i}.txt`);
    await readAll();
    expect(asked).toBe(1);
    // A little later it is asked again: by the copy, with the six calls that it makes at once.
    await advance(1500);
    expect([(await meta("maint")).failures, asked > 1, asked <= 7]).toEqual([1, true, true]);
    silent = false;
    setBlobStoreForTests(null); // a new Worker
    await advance(HOUR_MS);
    await until(moved);
    for (const p of [...hub.files.values()].flat()) expect([await inOwn(p), await inBucket(p)]).toEqual([true, true]);
  });

  it("goes over what came once more when the bucket refused something behind it", async () => {
    refuseAll();
    await saveMany(300, (i) => `src/f${i}.txt`);
    accept();
    await advance(1500);
    expect((await meta("move")).cursor).not.toBeNull();
    // A key of the first object: the copy is past it.
    let late = await piece(100);
    while (shardOf(blobKey(late.sha)) !== 0) late = await piece(100);
    refuseAll();
    await ok(put(late), 201);
    accept();
    expect(await inBucket(late)).toBe(false);
    await until(moved);
    expect(await inBucket(late)).toBe(true);
    await readAll();
  });

  it("goes over it once more also when that happens during the first step, and else goes over it once", async () => {
    refuseAll();
    await save("a.txt", 5000);
    await save("b.txt", 5000);
    // The copy of the two is under way when the bucket refuses another one.
    const late = await piece(700);
    let copies = 0;
    hub.refuse = async (op, key) => {
      if (op !== "put" || !key.startsWith("blobs/")) return false;
      if (key === blobKey(late.sha)) return true;
      if (copies++ === 0) await ok(put(late), 201);
      return false;
    };
    await advance(1500);
    expect([copies, await inBucket(late), await meta("home")]).toEqual([2, false, "both"]);
    accept();
    await until(moved);
    expect(await inBucket(late)).toBe(true);
    // One pass is enough for what was here before it began, however often the bucket refused.
    refuseAll();
    for (const path of ["c.txt", "d.txt"]) await save(path, 5000);
    await advance(1500);
    accept();
    await advance(HOUR_MS);
    expect(await meta("home")).toBe("bucket");
    await readAll();
  });

  it("has nothing alone that the hub does not know of, wherever a request breaks off", async () => {
    const bucket = plainBucket();
    const order: string[] = [];
    const watched = but(bucket, { putBlob: (sha, bytes) => bucket.putBlob(sha, bytes).finally(() => order.push("bucket")) });
    const here = but(own, {
      putBlobs: (blobs) => (order.push("own"), own.putBlobs(blobs)),
      put: (key, body) => (order.push("own"), own.put(key, body)),
    });
    const store = new MovingStore(watched, here, async () => void order.push("told"));
    const [p, q, r] = [await piece(500), await piece(500), await piece(500)];
    await store.putBlob(p.sha, p.bytes, true);
    expect(order.splice(0)).toEqual(["bucket", "own"]);
    refuseAll();
    await store.putBlob(q.sha, q.bytes, true);
    expect(order.splice(0)).toEqual(["bucket", "told", "own", "told"]);
    await store.put("guards/a.json", "{}");
    expect(order).toEqual(["told", "own", "told"]);

    // When the hub does not hear of it, nothing is stored. A reader gets the bucket's own error, and a check no error.
    const unheard = new MovingStore(bucket, own, () => Promise.reject(new Error("no hub")));
    await expect(unheard.putBlob(r.sha, r.bytes, true)).rejects.toThrow("no hub");
    expect(await inOwn(r)).toBe(false);
    await expect(unheard.get(blobKey(r.sha))).rejects.toThrow("the bucket refuses");
    expect(await unheard.heads([blobKey(q.sha), blobKey(r.sha)])).toEqual([expect.objectContaining({ size: 500 }), null]);
  });

  it("brings the bucket also what comes here while the copy goes by, on an object whose clock is behind", async () => {
    const bucket = plainBucket();
    const slow = but(own, {
      putBlobs: async (blobs) => {
        accept();
        await until(moved);
        hub.t -= 600_000;
        const written = await own.putBlobs(blobs);
        hub.t += 600_000;
        return written;
      },
    });
    refuseAll();
    const p = await piece(5000);
    await new MovingStore(bucket, slow, () => stub().bucketRefused()).putBlob(p.sha, p.bytes, true);
    expect([await inOwn(p), await inBucket(p), await meta("home")]).toEqual([true, false, "both"]);
    await until(moved);
    expect(await inBucket(p)).toBe(true);
  });

  it("asks the bucket for something before it says that the bucket answers again", async () => {
    const [far] = await save("far.txt", 5000);
    await own.delete([blobKey(far!.sha)]);
    refuseAll();
    // Only a reader noticed, so there is nothing to bring.
    await fails(call("GET", `/v1/blobs/${far!.sha}`, laptop()), 500, "internal");
    await advance(1500);
    expect([await meta("home"), (await meta("maint")).failures]).toEqual(["both", 1]);
    accept();
    await advance(HOUR_MS);
    expect([await meta("home"), (await meta("maint")).failures]).toEqual(["bucket", 0]);
  });

  it("does not trouble anybody with one refusal", async () => {
    let refusals = 1;
    hub.refuse = (op) => op === "put" && refusals-- > 0;
    const [p] = await save("a.txt", 5000);
    expect([await inBucket(p!), await meta("home")]).toEqual([false, "both"]);
    await advance(1500);
    expect([await inBucket(p!), await meta("home")]).toEqual([true, "bucket"]);
    // `Control` stores something itself too: the body of a held commit.
    refusals = 1;
    await withApp((app) => app.store().put("guards/a.json", "{}"));
    expect([await bucketKeys("guards/"), await own.getText("guards/a.json"), await meta("home")]).toEqual([[], "{}", "both"]);
    await advance(1500);
    expect([await bucketKeys("guards/"), await meta("home")]).toEqual([["guards/a.json"], "bucket"]);
    expect(await cleanupWarnings()).toEqual([]);
  });

  it("takes nothing on a day that has no room for it: the bucket's error is the answer", async () => {
    await spend(90);
    refuseAll();
    const p = await piece(500);
    await fails(put(p), 500, "internal");
    expect(await inOwn(p)).toBe(false);
  });

  describe("in a small room", () => {
    // Each object has 2 MiB, so 32 pieces of 64 KiB. All of a test go to one object.
    const defaults = DEFAULTS as { doRoomBytes: number };
    const room = DEFAULTS.doRoomBytes;
    const SHARE = 2 * MIB;
    const SIZE = 64 * 1024;
    beforeEach(() => void (defaults.doRoomBytes = SHARE * DEFAULTS.doShards));
    afterEach(() => void (defaults.doRoomBytes = room));

    const saveIn3 = async (count: number) => {
      const parts = [];
      for (let i = 0; i < count; i++) {
        hub.t += 1000;
        parts.push(await upload(SIZE, 3));
        await name(`f${i}.bin`, [parts[i]!]);
      }
      return parts;
    };

    it("keeps the newest work, and gives up nothing that the bucket does not have", async () => {
      const other = await upload(5000, 4);
      await name("other.txt", [other]);
      const parts = await saveIn3(29);
      // One of the oldest is here alone, and nobody knows: the message of the Worker that stored it got lost.
      await dropFromBucket(parts[1]!);
      const used = await own.used();

      // Not while the bucket refuses, and not on the second half of a free day.
      refuseAll();
      await advance(HOUR_MS);
      accept();
      await spend(50);
      await advance(HOUR_MS);
      expect(await own.used()).toBe(used);
      await advance(DAY);
      const here = await Promise.all(parts.map(inOwn));
      const first = here.indexOf(true);
      expect(here).toEqual(parts.map((_, i) => i >= first));
      const kept = (parts.length - first) * SIZE;
      expect([first > 1, kept > 0.4 * SHARE, kept <= 0.5 * SHARE]).toEqual([true, true, true]);
      for (const p of parts) expect(await inBucket(p)).toBe(true);
      // An object with room keeps what is even older.
      expect(await inOwn(other)).toBe(true);
      await readAll();
    });

    it("gives up only what the bucket took, not what came back for here alone in the same moment", async () => {
      const [p] = await saveIn3(29);
      // The oldest leaves both while its turn comes. Then a writer sends it again, and the bucket refuses that one call.
      const open = between(p!, "read", async (send) => {
        open();
        await own.delete([blobKey(p!.sha)]);
        await dropFromBucket(p!);
        const nothing = await send();
        refuseAll();
        await ok(put(p!), 201);
        accept();
        return nothing;
      });
      await advance(HOUR_MS);
      expect([await inOwn(p!), await meta("home")]).toEqual([true, "both"]);
      await until(moved);
      expect(await inBucket(p!)).toBe(true);
      await readAll();
    });

    it("leaves to the bucket alone what does not fit here", async () => {
      const parts = await saveIn3(40);
      const here = await Promise.all(parts.map(inOwn));
      const full = here.indexOf(false);
      expect([full > 25, full <= 32]).toEqual([true, true]);
      expect(here).toEqual(parts.map((_, i) => i < full));
      for (const p of parts) expect(await inBucket(p)).toBe(true);
      await readAll();
      // A full room and a bucket that refuses: the hub is full.
      refuseAll();
      expect((await fails(put(await piece(SIZE, 3)), 507, "insufficient_storage")).details.limitName).toBe("doStorage");
      await ok(put(await piece(SIZE, 4)), 201);
    });
  });

  it("counts a file that it keeps in the free day", async () => {
    await spend(0);
    const before = await used();
    await upload(4 * MIB);
    expect((await used()).rows - before.rows).toBeGreaterThanOrEqual(4);
  });
});
