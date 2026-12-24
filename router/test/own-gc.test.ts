// The cleanup (state.md §7.4) and the index copies (§7.5) of a hub that keeps its files itself: what a purge or the grace
// lets go leaves with the next run, in few calls, and gives its room back. Beside a bucket each storage is cleaned by its
// own list, and the own one also while the bucket refuses.
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { MovingStore } from "../src/blobs/moving.ts";
import { DAY_MS, HOUR_MS } from "../src/lib/clock.ts";
import { blobKey, setBlobStoreForTests } from "../src/lib/store.ts";
import { call, device, fails, ok, stepUp, webLogin, type Json } from "./helpers/client.ts";
import {
  accept, advance, between, bucketKeys, but, change, cleanupWarnings, commit, deploy, dropFromBucket, hub, inBucket, inOwn, laptop, meta, moved, name, nextKey, own, piece, plainBucket, put, readAll, refuseAll, save, saveMany, status, until,
  upload, useOwnHub, vars, withApp,
} from "./helpers/own-hub.ts";

/** Records the calls about blobs that the hub makes to its objects, as `<object> <method>`. */
function countCalls(): string[] {
  const calls: string[] = [];
  const objects = vars.BLOBS!;
  const door = {
    getByName: (name: string) =>
      new Proxy(objects.getByName(name), {
        get: (stub, method: "remove") => (...args: Parameters<typeof stub.remove>) => {
          if (args[0]?.[0]?.startsWith?.("blobs/")) calls.push(`${name} ${method}`);
          return stub[method](...args);
        },
      }),
  };
  (vars as { BLOBS: unknown }).BLOBS = door;
  return calls;
}

const running = async () => (await meta("maint")).gcRunning as boolean;
/** The next daily run of the cleanup, to its end. */
async function clean(): Promise<void> {
  await advance(DEFAULTS.gcIntervalHours * HOUR_MS + 1);
  await until(async () => !(await running()));
}

async function purge(paths: string[]): Promise<void> {
  const web = await webLogin(hub.dep.admin.token);
  await stepUp(web);
  await ok(call("POST", `/v1/ns/${hub.dep.space.spaceId}/purge`, { cookie: web.cookie }, { idempotencyKey: nextKey(), paths }));
  for (const path of hub.files.keys()) if (paths.some((p) => path === p || path.startsWith(`${p}/`))) hub.files.delete(path);
}

describe("a hub that keeps its files itself", () => {
  useOwnHub();

  it("takes what a purge names with the next run, touched or not, in one call for each object", async () => {
    await saveMany(300, (i) => `dir/f${i}.txt`);
    const gone = [...hub.files.values()].flat();
    await save("kept.txt", 5000);
    await withApp((app) => {
      for (const p of gone.slice(0, 20)) app.db.run("INSERT INTO blob_touch (sha, at) VALUES (?, ?)", p.sha, hub.t);
    });
    await purge(["dir"]);
    const calls = countCalls();
    await clean();
    expect(calls.sort()).toEqual(Array.from({ length: DEFAULTS.doShards }, (_, i) => `${i} remove`));
    expect(await own.heads(gone.map((p) => blobKey(p.sha)))).toEqual(gone.map(() => null));
    expect(await withApp((app) => app.db.all("SELECT * FROM gc_queue"))).toEqual([]);
    await readAll();
  });

  it("gives the room of what it deletes back, and counts exactly at the end of a run", async () => {
    await save("kept.txt", 5000);
    const orphan = await upload(3_000_000);
    // The first day also writes an index copy, after the count.
    await clean();
    await clean();
    expect(await inOwn(orphan)).toBe(true);
    const before = (await status()).storage.usedBytes;
    expect(before).toBe(await own.used());
    hub.t += DEFAULTS.gcGraceDays * DAY_MS;
    await clean();
    expect(await inOwn(orphan)).toBe(false);
    const after = (await status()).storage.usedBytes;
    expect(after).toBe(await own.used());
    expect(before - after).toBeGreaterThan(2_900_000);
    await readAll();
  });

  it("keeps what a writer sends again while a deletion that failed may still be on its way", async () => {
    const p = await upload(5000);
    hub.t += (DEFAULTS.gcGraceDays + 1) * DAY_MS;
    let sent = 0;
    let land = async () => {};
    const open = between(p, "remove", async (send) => {
      sent++;
      land = async () => void (await send());
      throw new Error("Network connection lost.");
    });
    await advance(DEFAULTS.gcIntervalHours * HOUR_MS + 1);
    open();
    expect([sent, await inOwn(p)]).toEqual([1, true]);
    // It counts as gone for a minute, so nobody names it.
    expect((await ok(call("POST", "/v1/blobs/missing", laptop(), { sha256s: [p.sha] }))).missing).toEqual([p.sha]);
    await fails(put(p), 503, "unavailable");
    await land();
    hub.t += 60_001;
    await ok(put(p), 201);
    await name("again.txt", [p]);
    await until(async () => !(await running()));
    await readAll();
  });

  it("keeps the newest versions of a conversation, which only grows, and every version of a file", async () => {
    const sessionId = "0b1c2d3e-4f50-4617-8293-a4b5c6d7e8f9";
    const session = { sessionId, agent: "claude", spaceId: hub.dep.space.spaceId, cwd: "", title: null, kind: "tui", stateSync: "full", stateBytes: null, updatedAt: hub.t, createdAt: hub.t, attached: null, requestId: null };
    const { peer } = await device(hub.dep.laptop.token, "laptop");
    expect((await peer.request({ type: "session.register", session })).type).toBe("ack");
    peer.close();
    const transcript = `sessions/${sessionId}/transcript.jsonl`;
    const parts = [];
    for (let i = 0; i < 5; i++) {
      hub.t += 1000;
      parts.push(await upload(1000 + i));
      const changes = [await change(transcript, [parts[i]!])];
      await ok(call("POST", "/v1/ns/agt_claude/commit", laptop(), { idempotencyKey: nextKey(), changes, epochs: { [sessionId]: 0 }, options: { autoParents: true } }));
      await save("notes.txt", 100 + i);
    }
    const versions = async (ns: string, path: string) => ((await ok(call("GET", `/v1/ns/${ns}/history?path=${path}`, laptop()))).versions as Json[]).length;
    expect([await versions("agt_claude", transcript), await versions(hub.dep.space.spaceId, "notes.txt")]).toEqual([DEFAULTS.doSessionVersionsMax, 5]);
    hub.t += (DEFAULTS.gcGraceDays + 1) * DAY_MS;
    await clean();
    expect(await Promise.all(parts.map(inOwn))).toEqual(parts.map((_, i) => i >= 5 - DEFAULTS.doSessionVersionsMax));
    await readAll();
  });

  it("ends a run that a deploy with a bucket cut", async () => {
    await saveMany(1100, (i) => `src/f${i % 11}/f${i}.txt`);
    // The last key of all, so the run finds it on its second page.
    const orphans = [];
    while (orphans.length < 40) orphans.push(await upload(300 + orphans.length));
    hub.t += (DEFAULTS.gcGraceDays + 1) * DAY_MS;
    const defaults = DEFAULTS as { gcStepBlobs: number };
    const { gcStepBlobs } = defaults;
    defaults.gcStepBlobs = 1000;
    await advance(1);
    defaults.gcStepBlobs = gcStepBlobs;
    expect(await running()).toBe(true);
    const { gcCursor } = await meta("maint");
    expect(gcCursor).toMatch(/^blobs\//);
    expect((await Promise.all(orphans.map(inOwn))).includes(true)).toBe(true);
    deploy("r2");
    await until(async () => (await moved()) && !(await running()));
    expect((await meta("maint")).failures).toBe(0);
    expect((await Promise.all(orphans.map(inOwn))).includes(true)).toBe(false);
    await readAll();
  });

  it("keeps the newest three index copies, and a held commit of more than 1 MiB until it is confirmed", async () => {
    const web = await webLogin(hub.dep.admin.token);
    const seqs = async () => [...new Set((await own.list("checkpoints/", null, 1000)).objects.map((o) => o.key.split("/").slice(1, 3).join("/")))].filter((k) => k.startsWith(hub.dep.space.spaceId));
    for (let day = 0; day < 5; day++) {
      await save(`day${day}.txt`, 100);
      await advance(DEFAULTS.indexCheckpointIntervalHours * HOUR_MS + 1);
    }
    expect((await seqs()).length).toBe(3);

    const long = Array.from({ length: 4 }, (_, i) => String(i).repeat(250)).join("/");
    await saveMany(1000, (i) => `${long}/f${i}.txt`);
    hub.t += HOUR_MS; // what a device made a moment ago it may delete
    const changes = [...hub.files.keys()].filter((path) => path.startsWith(long)).map((path) => ({ op: "delete", path, base: { any: true } }));
    const held = await fails(commit(changes), 409, "mass_delete_guard");
    const id = held.details.confirmationId as string;
    expect((await own.list("guards/", null, 10)).objects.map((o) => o.key)).toEqual([`guards/${id}.json`]);
    await stepUp(web);
    await ok(call("POST", `/v1/guards/${id}/confirm`, { cookie: web.cookie }, {}));
    for (const c of changes) hub.files.delete(c.path);
    expect((await own.list("guards/", null, 10)).objects).toEqual([]);
    expect(await bucketKeys()).toEqual([]);
    await readAll();
  });
});

describe("a hub with a bucket beside its own storage", () => {
  useOwnHub("r2");

  it("cleans each by its own list: what is old here can be new in the bucket", async () => {
    await save("kept.txt", 5000);
    const old = await upload(5000);
    hub.t += DEFAULTS.gcGraceDays * DAY_MS - HOUR_MS;
    // A device sends it again, and the bucket, which had lost it, stores it anew. It is not in a commit yet.
    await dropFromBucket(old);
    await ok(put(old), 201);
    await clean();
    expect([await inOwn(old), await inBucket(old)]).toEqual([false, true]);
    hub.t += DEFAULTS.gcGraceDays * DAY_MS;
    await clean();
    expect(await inBucket(old)).toBe(false);
    await readAll();
  });

  it("leaves in the bucket what is here still, so that all that is here is there too", async () => {
    const p = await piece(5000);
    await ok(put(p), 201);
    hub.t += DAY_MS;
    await ok(put(p), 200); // noted as met
    // It made room here, and somebody sends it again: a younger copy than the bucket's, and no new note so soon.
    await own.delete([blobKey(p.sha)]);
    hub.t += 2.9 * DAY_MS;
    await ok(put(p), 200);
    hub.t += (DEFAULTS.gcGraceDays - 3) * DAY_MS;
    await clean();
    expect([await inOwn(p), await inBucket(p)]).toEqual([true, true]);
    hub.t += DEFAULTS.gcGraceDays * DAY_MS;
    await clean();
    expect([await inOwn(p), await inBucket(p)]).toEqual([false, false]);
  });

  it("tells a writer to send a piece again that left the bucket right after the writer met it there", async () => {
    const p = await piece(5000);
    await ok(put(p), 201);
    await own.delete([blobKey(p.sha)]); // it made room here
    hub.t += (DEFAULTS.gcGraceDays + 1) * DAY_MS;
    const late = but(own, { putBlobs: async (blobs) => (await clean(), own.putBlobs(blobs)) });
    setBlobStoreForTests(new MovingStore(plainBucket(), late, async () => undefined));
    expect((await fails(put(p), 503, "unavailable")).message).toContain("cleanup removed");
    expect([await inOwn(p), await inBucket(p)]).toEqual([true, false]);
    setBlobStoreForTests(null);
    await ok(put(p), 201);
    expect([await inOwn(p), await inBucket(p)]).toEqual([true, true]);
  });

  it("tells a writer that a piece is gone that was here alone, unknown to anybody, and went right after the writer met it", async () => {
    const p = await upload(5000);
    await dropFromBucket(p);
    hub.t += (DEFAULTS.gcGraceDays + 1) * DAY_MS;
    let met = false;
    const early = but(own, {
      heads: async (keys) => {
        const found = await own.heads(keys);
        if (!met) await ((met = true), clean());
        return found;
      },
    });
    setBlobStoreForTests(new MovingStore(plainBucket(), early, async () => undefined));
    expect((await ok(call("POST", "/v1/blobs/missing", laptop(), { sha256s: [p.sha] }))).missing).toEqual([p.sha]);
    expect([met, await inOwn(p)]).toEqual([true, false]);
  });

  it("counts at the end of a run what the bucket took although nobody told the hub, and never less than it knows", async () => {
    await save("a.txt", 5000);
    await clean();
    const lost = await piece(3_000_000);
    await withApp((app) => void (app.blobsReported = () => Promise.reject(new Error("the connection broke"))));
    expect((await put(lost)).status).toBeGreaterThanOrEqual(500);
    await withApp((app) => void delete (app as { blobsReported?: unknown }).blobsReported);
    await ok(put(lost), 200); // it is there already, so nobody counts it
    await name("lost.bin", [lost]);
    const usedBytes = async () => (await status()).storage.usedBytes as number;
    const before = await usedBytes();
    await clean();
    const after = await usedBytes();
    expect(after).toBe(3_005_000);
    expect(after).toBeGreaterThan(before);
    await withApp((app) => app.db.setMeta("storage_bytes", 4_000_000));
    await clean();
    expect(await usedBytes()).toBe(4_000_000);
  });

  it("signs the bucket alone: no other hub can use the own storage, and a full one would refuse the signature", async () => {
    await save("kept.txt", 5000);
    const orphan = await upload(5000);
    hub.t += (DEFAULTS.gcGraceDays + 1) * DAY_MS;
    const defaults = DEFAULTS as { doRoomBytes: number };
    const { doRoomBytes } = defaults;
    defaults.doRoomBytes = 1;
    try {
      await clean();
    } finally {
      defaults.doRoomBytes = doRoomBytes;
    }
    expect([await inOwn(orphan), await inBucket(orphan), (await meta("maint")).failures]).toEqual([false, false, 0]);
    expect([(await own.list("hubs/", null, 10)).objects, (await bucketKeys("hubs/")).length]).toEqual([[], 1]);
    await readAll();
  });

  it("goes on in the own storage while the bucket refuses, day after day", async () => {
    await save("kept.txt", 5000);
    refuseAll();
    for (let round = 0; round < 2; round++) {
      const orphan = await upload(5000 + round);
      hub.t += (DEFAULTS.gcGraceDays + 1) * DAY_MS;
      await advance(HOUR_MS);
      expect(await inOwn(orphan)).toBe(false);
      await advance(HOUR_MS);
    }
    expect((await cleanupWarnings()).map((w: Json) => w.details.part)).toEqual(["gc"]);
    await readAll();
    accept();
    await advance(HOUR_MS);
    await until(async () => (await moved()) && !(await running()));
    expect(await cleanupWarnings()).toEqual([]);
    await readAll();
  });

  it("takes what a purge names from both, as soon as the bucket answers", async () => {
    const [secret] = await save("secret.txt", 5000);
    await save("kept.txt", 5000);
    await purge(["secret.txt"]);
    refuseAll();
    await advance(DEFAULTS.gcIntervalHours * HOUR_MS + 1);
    await advance(1500);
    expect([await inOwn(secret!), await inBucket(secret!)]).toEqual([false, true]);
    accept();
    await advance(HOUR_MS);
    await until(async () => !(await running()));
    expect(await inBucket(secret!)).toBe(false);
    expect(await withApp((app) => app.db.all("SELECT * FROM gc_queue"))).toEqual([]);
    await readAll();
  });

  it("takes what a purge names from both also in a run that has left the own storage", async () => {
    const [secret] = await save("secret.txt", 5000);
    await save("kept.txt", 5000);
    await purge(["secret.txt"]);
    await withApp((app) => app.db.setMeta("maint", { ...app.db.getMeta<Json>("maint"), gcRunning: true, gcStore: "r2", gcCursor: null }));
    await advance(1500);
    expect([await running(), await inOwn(secret!), await inBucket(secret!)]).toEqual([false, false, false]);
    await clean(); // it began after the purge, so it lets go of the list
    expect(await withApp((app) => app.db.all("SELECT * FROM gc_queue"))).toEqual([]);
    await readAll();
  });

  it("leaves a piece alone that a writer met and is about to name", async () => {
    const p = await piece(5000);
    await ok(put(p), 201);
    hub.t += (DEFAULTS.gcGraceDays - 0.5) * DAY_MS;
    await ok(put(p), 200);
    hub.t += DAY_MS;
    await clean();
    expect([await inOwn(p), await inBucket(p)]).toEqual([true, true]);
  });
});
