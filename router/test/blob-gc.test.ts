// Which blob the cleanup (GC) takes, and when (state.md §2.1, §2.2, §7.4, D-351 to D-354), under the test clock. A piece
// that history released goes at the next run, however young its upload is. A piece that a stored version, a conversation,
// a held commit or a write in progress needs stays, also at the edges of 3 and 7 days and when GC runs in the middle of a
// check or an upload. No commit names a piece that GC took, however late a writer or a deletion is. Real limits (no
// lowered copy). The bucket is the local one; the tests give its uploads the test clock's time and can stop it in the
// middle of an operation.
import { evictDurableObject, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import { DEFAULTS, type CommitRequest } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex, FilesError, type FilesPrincipal } from "../../contracts/ts/src/files-service.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { Db } from "../src/control/db.ts";
import { newSessionRec } from "../src/control/sessions/model.ts";
import { DAY_MS, HOUR_MS, setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { blobKey, blobStore, KeptObjects, setBlobStoreForTests, type StoredObject } from "../src/lib/store.ts";
import { bootstrap, call, fails, key, ok, ORIGIN, sleep, type Deployment, type Json, type Who } from "./helpers/client.ts";
import { inStore } from "./helpers/store.ts";

// A test makes 500 to 1,000 commits: a quarter of a second, and much more on a busy computer.
vi.setConfig({ testTimeout: 60_000 });

const N = DEFAULTS.historyMaxVersionsPerPath;
const GRACE = DEFAULTS.gcGraceDays * DAY_MS;
const TOUCH_AFTER = DEFAULTS.blobTouchAfterDays * DAY_MS;
const RECHECK = DEFAULTS.blobRecheckAfterMs;

/** Ahead of the real time, so that no alarm of the object comes by itself beside those that the tests run. */
const clock = { t: Date.now() + 365 * DAY_MS };
const enc = new TextEncoder();
let dep: Deployment;
let laptop: Who;
let ns: string;
let appPassword: string;
let k = 340_000;
const nextKey = () => key(++k);

const stub = () => env.CONTROL.getByName("control");
const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), async (c: Control) => fn((c as unknown as { app: App }).app));

// -- the bucket ------------------------------------------------------------------------------------

type Op = "head" | "putBlob" | "put" | "delete" | "deleted";
const uploads = new Map<string, number>();
const holds = new Map<Op, { here: boolean; open: boolean }>();
/** Pages of pieces that GC listed, looks at a single object, and index copies that were finished. */
let pages = 0;
let looks = 0;
let copies = 0;
/** The most keys that the bucket lists at once: GC asks for 1,000. */
let pageSize = 1000;
/** Every page also lists these, which no request can delete: with gcStepBlobs of them GC takes one page a step. */
let crowd: StoredObject[] = [];
/** The bucket answers every delete with an error and deletes nothing. */
let refuseDeletes = false;
/** The bucket keeps this object when it is asked to delete it, and says so. */
let keeps: string | null = null;

/**
 * Stops the bucket's next `op`: a look or an upload before it answers, a delete before it deletes ("delete") or before
 * it answers ("deleted"). Both sides ask again and again, each on its own timers: a promise of the test may not wake a
 * request of the Worker.
 */
function hold(op: Op): { reached: () => Promise<void>; go: () => void } {
  const h = { here: false, open: false };
  holds.set(op, h);
  return {
    reached: async () => {
      while (!h.here) await sleep(1);
    },
    go: () => {
      h.open = true;
    },
  };
}

async function stop(op: Op): Promise<void> {
  const h = holds.get(op);
  if (h === undefined) return;
  holds.delete(op);
  h.here = true;
  while (!h.open) await sleep(1);
}

function useClockedBucket(): void {
  const real = blobStore(env);
  const clocked = (o: StoredObject): StoredObject => ({ ...o, uploaded: uploads.get(o.key) ?? o.uploaded });
  setBlobStoreForTests({
    head: async (key) => {
      looks += 1;
      const o = await real.head(key);
      await stop("head");
      return o === null ? null : clocked(o);
    },
    get: (key, range) => real.get(key, range),
    getText: (key) => real.getText(key),
    putBlob: async (sha, bytes) => {
      const put = await real.putBlob(sha, bytes);
      if (!put.existed) uploads.set(blobKey(sha), clock.t);
      await stop("putBlob");
      return put;
    },
    put: async (key, body) => {
      await stop("put");
      await real.put(key, body);
      if (key.endsWith("/manifest.json")) copies += 1;
    },
    list: async (prefix, cursor, limit) => {
      if (prefix !== "blobs/") return real.list(prefix, cursor, limit);
      pages += 1;
      const page = await real.list(prefix, cursor, Math.min(limit, pageSize));
      return { ...page, objects: [...page.objects.map(clocked), ...crowd] };
    },
    delete: async (keys) => {
      await stop("delete");
      if (refuseDeletes) throw new Error("the bucket answered 500");
      await real.delete(keys.filter((x) => x !== keeps));
      if (keys.includes(keeps!)) throw new KeptObjects("InternalError", [keeps!]);
      await stop("deleted");
    },
  });
}

// -- pieces, writers and the cleanup ---------------------------------------------------------------

interface Piece {
  sha: string;
  bytes: Uint8Array<ArrayBuffer>;
}

async function piece(text: string): Promise<Piece> {
  const bytes = enc.encode(text);
  return { sha: await sha256Hex(bytes), bytes };
}

const stored = async (p: Piece) => (await inStore.head(blobKey(p.sha))) !== null;
const keysUnder = async (prefix: string) => (await inStore.list({ prefix })).objects.map((o) => o.key);
const upload = (p: Piece) => call("PUT", `/v1/blobs/${p.sha}`, laptop, p.bytes);
/** The missing check of a device; what it lists as missing. */
const check = async (...pieces: Piece[]) => (await ok(call("POST", "/v1/blobs/missing", laptop, { sha256s: pieces.map((p) => p.sha) }))).missing as string[];

async function putChange(path: string, p: Piece): Promise<Json> {
  const chunks = [{ sha256: p.sha, size: p.bytes.byteLength }];
  return { op: "put", path, base: { any: true }, kind: "file", mtimeMs: clock.t, size: p.bytes.byteLength, chunks, crc32: crc32Hex(crc32(p.bytes)), exec: false, contentId: await contentIdOf(chunks) };
}

const commit = (change: Json, options: Json = {}) =>
  call("POST", `/v1/ns/${ns}/commit`, laptop, { idempotencyKey: nextKey(), changes: [change], options: { autoParents: true, ...options } });
/** One commit that names `p` as the content of `path`, a moment after what came before it; its seq. */
async function name(path: string, p: Piece): Promise<number> {
  clock.t += 1;
  return (await ok(commit(await putChange(path, p)))).seq as number;
}
const remove = (path: string) => ok(commit({ op: "delete", path, base: { any: true } }));

/** What a device does: check, upload what is missing, commit. */
async function save(path: string, p: Piece): Promise<number> {
  if ((await check(p)).length > 0) await ok(upload(p), 201);
  return name(path, p);
}

const read = async (path: string) => (await call("GET", `/v1/ns/${ns}/file?path=${encodeURIComponent(path)}`, laptop)).text();

/** `n` newer versions of `path`. With N of them history releases every version the path has now. */
async function newer(path: string, n: number = N): Promise<void> {
  const change = await putChange(path, await piece("a newer version"));
  const p = { kind: "device", id: dep.laptop.device.deviceId, name: "Test MacBook", deviceKind: "laptop" } as FilesPrincipal & { deviceKind: "laptop" };
  await withApp(async (app) => {
    for (let i = 0; i < n; i++) await app.commit(p, ns, { idempotencyKey: nextKey(), changes: [change] } as unknown as CommitRequest, "test", { hash: `newer ${k}` });
  });
}

/** A piece that was the content of `path` and that history released a moment ago. */
async function released(path: string, text = path): Promise<Piece> {
  const p = await piece(text);
  await save(path, p);
  await newer(path);
  return p;
}

/** The owner purges `path`: it goes with all its versions, and the next GC takes its pieces without a grace. */
const purge = (path: string) => withApp((app) => app.purge({ kind: "web_session", id: "wss_test", name: "Owner" }, ns, [path], nextKey(), path));

const touchedAt = (p: Piece) => withApp((app) => app.db.one<{ at: number }>("SELECT at FROM blob_touch WHERE sha = ?", p.sha)?.at ?? null);
interface Maint {
  nextGc: number;
  gcRunning: boolean;
  nextCheckpoint: number;
  nextGive?: number;
  releaseFrom?: number;
}
const maint = () => withApp((app) => app.db.getMeta<Maint>("maint")!);
const alarm = async () => expect(await runDurableObjectAlarm(stub())).toBe(true);

const setMaint = (patch: Partial<Maint>) => withApp((app) => app.db.setMeta("maint", { ...app.db.getMeta<Maint>("maint"), ...patch }));

/** The cleanup is due now and runs to its end. */
async function gc(): Promise<void> {
  await setMaint({ nextGc: clock.t });
  do await alarm();
  while ((await maint()).gcRunning);
}

beforeAll(async () => {
  setClock(() => clock.t);
  useClockedBucket();
  dep = await bootstrap("none");
  laptop = { token: dep.laptop.token };
  ns = dep.space.spaceId;
  appPassword = (await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Files app", spaces: null }), 201)).password;
  await save("newer.txt", await piece("a newer version")); // what `newer` commits is stored
  await alarm(); // the maintenance has a state from here on
});

afterAll(() => {
  setClock(null);
  setBlobStoreForTests(null);
});

describe("what GC takes", () => {
  it("a released piece goes at the next GC, a moment after its upload", async () => {
    const p = await piece("the first version");
    await save("released.txt", p);
    await newer("released.txt", N - 1);
    await gc();
    expect(await stored(p)).toBe(true); // still the oldest of the newest N versions
    await newer("released.txt", 1);
    await gc();
    expect(await stored(p)).toBe(false);
    expect(clock.t - uploads.get(blobKey(p.sha))!).toBe(1);
  });

  it("an upload that no commit named yet keeps 7 days", async () => {
    const p = await piece("never committed");
    await ok(upload(p), 201);
    clock.t += GRACE - 1;
    await gc();
    expect(await stored(p)).toBe(true);
    clock.t += 1;
    await gc();
    expect(await stored(p)).toBe(false);
  });

  it("a released piece that is uploaded again keeps 7 days too, until a commit names it", async () => {
    const p = await released("again.txt");
    await gc();
    expect(await stored(p)).toBe(false);
    // The retained log still names it in a released version, at this very moment. The writer did not commit yet.
    await ok(upload(p), 201);
    await gc();
    expect(await stored(p)).toBe(true);
    clock.t += RECHECK;
    await gc();
    expect(await stored(p)).toBe(true);
    await name("again.txt", p);
    clock.t += GRACE;
    await gc();
    expect(await read("again.txt")).toBe("again.txt");
  });

  it("a piece shared by two files stays while either names it", async () => {
    const p = await released("shared-a.txt", "shared");
    await save("shared-b.txt", p);
    clock.t += GRACE + DAY_MS; // the touch of the second save is over
    await gc();
    expect(await stored(p)).toBe(true);
    // Deleted, the second file is still a version that can be restored.
    await remove("shared-b.txt");
    await gc();
    expect(await stored(p)).toBe(true);
    await newer("shared-b.txt");
    await gc();
    expect(await stored(p)).toBe(false);
  });

  it("a piece that a conversation or a held commit names stays, though file history released it", async () => {
    const image = await released("image.png");
    const held = await released("held.txt");
    await withApp((app) => {
      app.db.run("INSERT INTO ev (sid, seq, key, hash, retracted, bytes, at, data) VALUES ('s', 1, 'k:1', 'h', 0, 1, ?, ?)", clock.t, JSON.stringify({ uri: `lunafold-blob:${image.sha}` }));
      const row = { guard: { confirmationId: "cnf_test", state: "pending", expiresAt: clock.t + 30 * DAY_MS }, principal: {}, route: "", hash: "h" };
      const body = JSON.stringify({ idempotencyKey: "x", changes: [{ op: "put", path: "held.txt", chunks: [{ sha256: held.sha, size: held.bytes.byteLength }] }] });
      app.db.run("INSERT INTO guard (id, ns, state, req_hash, data, body) VALUES ('cnf_test', ?, 'pending', 'h', ?, ?)", ns, JSON.stringify(row), body);
    });
    await gc();
    expect([await stored(image), await stored(held)]).toEqual([true, true]);
    await withApp((app) => app.db.run("DELETE FROM ev WHERE sid = 's'"));
    await withApp((app) => app.db.run("DELETE FROM guard WHERE id = 'cnf_test'"));
    await gc();
    expect([await stored(image), await stored(held)]).toEqual([false, false]);
  });

  it("an image of a prompt stays while the turn that the prompt started runs", async () => {
    const image = await released("prompt.png");
    const sid = "0b5f6b4e-1111-4222-8333-444455556677";
    const content = [{ type: "image", mimeType: "image/png", data: "", uri: `lunafold-blob:${image.sha}` }];
    const prompt = { promptId: "p1", content, from: { kind: "web_session", id: "w" }, state: "queued", createdAt: 1 } as never;
    await withApp((app) => app.sessions.store.save(newSessionRec(sid, clock.t, { turnPrompts: { t1: prompt } })));
    await gc();
    expect(await stored(image)).toBe(true);
    // The turn was cut, and its prompt waits for the next device (modes.md §7).
    const cut = { needed: true, reason: "sleep", turnState: "mid_turn", turnId: "t1", cutAt: 1, fromDeviceId: null, prompt } as never;
    await withApp((app) => app.sessions.store.save(newSessionRec(sid, clock.t, { pendingContinuation: cut })));
    await gc();
    expect(await stored(image)).toBe(true);
    await withApp((app) => app.sessions.store.delete(sid));
    await gc();
    expect(await stored(image)).toBe(false);
  });

  it("a run ends with a new index copy, so the newest copy names no piece that the run deleted", async () => {
    /** The pieces that the newest index copy names and the bucket does not have. */
    const broken = async (): Promise<string[]> => {
      const copies = (await inStore.list({ prefix: `checkpoints/${ns}/` })).objects.map((o) => o.key);
      const newest = Math.max(...copies.map((key) => Number(key.split("/")[2])));
      const shas = new Set<string>();
      for (const key of copies.filter((x) => x.startsWith(`checkpoints/${ns}/${newest}/index-`))) {
        for (const m of (await (await inStore.get(key))!.text()).matchAll(/"sha256":"([0-9a-f]{64})"/g)) shas.add(m[1]!);
      }
      expect(shas.size).toBeGreaterThan(0);
      const out: string[] = [];
      for (const sha of shas) if ((await inStore.head(blobKey(sha))) === null) out.push(sha);
      return out;
    };
    const hot = await piece("in the index when it is copied");
    await save("copied.txt", hot);
    await gc();
    expect(await broken()).toEqual([]);
    // Half a day and N versions later GC runs early. The next daily copy would be 12 hours away.
    clock.t += DAY_MS / 2;
    await newer("copied.txt");
    await gc();
    expect(await stored(hot)).toBe(false);
    expect(await broken()).toEqual([]);
  });

  it("an index copy shows one commit, also when another lands while it is written, and an object that dies there waits an hour", async () => {
    const [before, after] = [await piece("before the copy"), await piece("during the copy")];
    await gc(); // every other index has its copy
    await save("zz/last.txt", before);
    await save("zz/日本語 ñ 🚀.txt", before);
    await save("zz-after.txt", after);
    // More than one part: the copy waits for the bucket between them, and zz comes last.
    const pad = JSON.stringify({ f: { kind: "file", pad: "x".repeat(500_000) } });
    await withApp((app) => {
      for (let i = 0; i < 9; i++) app.db.run("INSERT INTO dirent (ns, dir, shard, nshards, data) VALUES (?, ?, 0, 1, ?)", ns, `big/${i}`, pad);
    });
    const writing = hold("put");
    await setMaint({ nextCheckpoint: clock.t });
    const run = alarm();
    await writing.reached();
    const { nextCheckpoint, gcRunning } = await maint();
    expect([nextCheckpoint - clock.t, gcRunning]).toEqual([HOUR_MS, false]);
    const seq = (await ok(call("GET", `/v1/ns/${ns}/entry?path=zz-after.txt`, laptop))).version as number;
    await name("zz/last.txt", after);
    writing.go();
    await run;
    expect((await maint()).nextCheckpoint).toBe(clock.t + DAY_MS - 1);
    const parts = await keysUnder(`checkpoints/${ns}/${seq}/index-`);
    expect(parts.length).toBe(2);
    const lines = (await (await inStore.get(parts[1]!))!.text()).split("\n").filter((l) => l.includes('"path":"zz/'));
    expect(lines.map((l) => JSON.parse(l) as Json).map((e) => [e.path, e.chunks[0].sha256])).toEqual([["zz/last.txt", before.sha], ["zz/日本語 ñ 🚀.txt", before.sha]]);
    await withApp((app) => app.db.run("DELETE FROM dirent WHERE dir LIKE 'big/%'"));
  });

  it("an index copy has the number of the commit that it shows, also when that one landed while another index was copied", async () => {
    const late = await piece("while another index is copied");
    await upload(late);
    const writing = hold("put"); // the first copy is the one of the agent's namespace
    await withApp((app) => app.db.setMeta("maint", { ...app.db.getMeta<Maint>("maint"), nextCheckpoint: clock.t, checkpoints: {} }));
    const run = alarm();
    await writing.reached();
    const seq = await name("landed-meanwhile.txt", late);
    writing.go();
    await run;
    const parts = await keysUnder(`checkpoints/${ns}/${seq}/index-`);
    expect(parts.length).toBe(1);
    expect(await (await inStore.get(parts[0]!))!.text()).toContain(late.sha);
  });

  it("counts what a deletion took when the bucket kept one piece of it, and takes that one with the next try", async () => {
    clock.t += GRACE;
    await gc(); // nothing else is left to take
    const counted = () => withApp((app) => app.storageBytes());
    const rest = await counted();
    const pieces = [await piece("goes with the first try"), await piece("kept once"), await piece("goes with the first try too")];
    for (const p of pieces) await ok(upload(p), 201);
    clock.t += GRACE;
    const bytes = pieces.map((p) => p.bytes.byteLength);
    expect(await counted()).toBe(rest + bytes[0]! + bytes[1]! + bytes[2]!);
    keeps = blobKey(pieces[1]!.sha);
    await setMaint({ nextGc: clock.t });
    await alarm();
    expect([await stored(pieces[0]!), await stored(pieces[1]!), await stored(pieces[2]!)]).toEqual([false, true, false]);
    expect([await counted(), (await maint()).gcRunning]).toEqual([rest + bytes[1]!, true]);
    keeps = null;
    clock.t += 60_000;
    await alarm();
    expect([await stored(pieces[1]!), await counted()]).toEqual([false, rest]);
  });

  it("the purge rule is unchanged: a purged piece goes at the next GC, touched or not, unless another file names it", async () => {
    const alone = await piece("purged alone");
    const both = await piece("purged here, kept there");
    await save("purge/a.txt", alone);
    await save("purge/b.txt", both);
    await save("kept/b.txt", both);
    expect(await check(alone, both)).toEqual([]);
    expect(await touchedAt(alone)).toBe(clock.t);
    await purge("purge");
    const before = looks;
    await gc();
    expect([await stored(alone), await stored(both)]).toEqual([false, true]);
    expect(await read("kept/b.txt")).toBe("purged here, kept there");
    // The listing brings every purged piece. To look each one up would end a run after 1,000 of them on the Free plan.
    expect(looks).toBe(before);
  });

  it("the stored bytes that the hub counts follow what the bucket deleted, also when a run ends in the middle of it", async () => {
    const used = () => withApp((app) => app.storageBytes());
    await withApp((app) => app.db.setMeta("storage_bytes", 10_000));
    // 1,500 old pieces that nobody names. The bucket takes them 1,000 at a time and refuses the second request.
    crowd = Array.from({ length: 1500 }, (_, i) => ({ key: blobKey(i.toString(16).padStart(64, "e")), size: 2, uploaded: clock.t - GRACE }));
    const second = hold("deleted");
    await setMaint({ nextGc: clock.t });
    const run = alarm();
    await second.reached();
    refuseDeletes = true;
    second.go();
    await run;
    [refuseDeletes, crowd] = [false, []];
    expect(await used()).toBe(8000);
    clock.t += 60_000;
    await alarm();
    await withApp((app) => app.db.setMeta("storage_bytes", 0));
  });
});

describe("when GC runs", () => {
  /** Whether the next alarm, `ms` from now, runs a GC step. */
  async function runs(ms: number): Promise<boolean> {
    clock.t += ms;
    const before = pages;
    await alarm();
    return pages > before;
  }

  it("near the storage budget GC runs at the next alarm, not at its daily time, and again only for 5 % of the budget in new bytes", async () => {
    const budget = await withApp((app) => app.settings().storageBudgetBytes);
    const fill = (percent: number) => withApp((app) => app.db.setMeta("storage_bytes", (budget / 100) * percent));
    const near = DEFAULTS.gcEarlyPercent;
    await gc();
    const p = await released("early.txt");
    // From historyGivePercent on earlier versions may give way, and that begins with a run too (D-808).
    await fill(DEFAULTS.historyGivePercent - 1);
    expect(await runs(2 * HOUR_MS)).toBe(false);
    await fill(near);
    expect(await runs(1000)).toBe(true);
    expect(await stored(p)).toBe(false);
    // Everything that is left is in use: another run would read the whole index for nothing.
    expect(await runs(2 * HOUR_MS)).toBe(false);
    await fill(near + 4);
    expect(await runs(HOUR_MS)).toBe(false);
    await fill(near + 5);
    expect(await runs(HOUR_MS)).toBe(true);
    // An hour lies between two runs, also when the hub is full.
    await fill(101);
    expect(await runs(HOUR_MS - 1)).toBe(false);
    expect(await runs(1)).toBe(true);
    expect(await runs(2 * HOUR_MS)).toBe(false);
    await fill(0);
    expect(await runs(DEFAULTS.gcIntervalHours * HOUR_MS)).toBe(true);
  });

  it("GC decides about gcStepBlobs pieces with one reading of the index, on however many pages the bucket lists them", async () => {
    for (let i = 0; i < 30; i++) await ok(upload(await piece(`one of many pieces, number ${i}`)), 201);
    let read = 0;
    await withApp((app) => {
      const real = app.maintenance.liveRefs.bind(app.maintenance);
      app.maintenance.liveRefs = (...args) => ((read += 1), real(...args));
    });
    const before = pages;
    pageSize = 5;
    await gc();
    pageSize = 1000;
    expect(pages - before).toBeGreaterThan(5);
    expect(read).toBe(1);
    await withApp((app) => delete (app.maintenance as unknown as { liveRefs?: unknown }).liveRefs);
  });

  it("a daily run makes one index copy, at its end, however many steps it has and whoever saves between them", async () => {
    for (let i = 0; i < 15; i++) await ok(upload(await piece(`listed on more than one page, number ${i}`)), 201);
    await gc();
    clock.t = (await maint()).nextGc;
    expect((await maint()).nextCheckpoint).toBe(clock.t); // the last run set both: they are due together
    pageSize = 5;
    crowd = Array.from({ length: DEFAULTS.gcStepBlobs }, () => ({ key: blobKey("0".repeat(64)), size: 1, uploaded: clock.t + DAY_MS }));
    const before = copies;
    let steps = 0;
    do {
      await save("saved-meanwhile.txt", await piece(`saved before step ${steps}`));
      await alarm();
      steps += 1;
      const { gcRunning } = await maint();
      expect(copies - before).toBe(gcRunning ? 0 : 1);
      // A step leaves a second for whatever else the hub has to do.
      if (gcRunning) expect((await withApp((app) => app.maintenance.nextDeadline(clock.t))) - clock.t).toBe(1000);
      clock.t += 1000;
    } while ((await maint()).gcRunning);
    [pageSize, crowd] = [1000, []];
    expect(steps).toBeGreaterThan(2);
  });

  it("an object that dies while its cleanup waits for the bucket has an alarm a minute later at most", async () => {
    const listing = hold("deleted");
    const p = await released("dies-in-the-middle.txt");
    await setMaint({ nextGc: clock.t });
    const run = alarm();
    await listing.reached();
    const stored = () => runInDurableObject(stub(), (_c: Control, state) => state.storage.getAlarm());
    await expect.poll(stored, { timeout: 20_000 }).not.toBeNull();
    expect((await stored())! - clock.t).toBeLessThanOrEqual(60_000);
    listing.go();
    await run;
    expect(await check(p)).toEqual([p.sha]);
  });

  it("a hub that stays over its budget runs GC a few times a day, not every hour", async () => {
    const budget = await withApp((app) => app.settings().storageBudgetBytes);
    const fill = (percent: number) => withApp((app) => app.db.setMeta("storage_bytes", (budget / 100) * percent));
    await fill(110);
    // The history has nothing left to give: a run that begins because it gave something is own-history-room's.
    await setMaint({ nextGive: clock.t + 5 * DAY_MS });
    expect(await runs(DEFAULTS.gcIntervalHours * HOUR_MS)).toBe(true);
    // The hub stores another 1 % of the budget every hour, and nothing of it is released.
    let day = 0;
    for (let h = 1; h <= 24; h++) {
      await fill(110 + h);
      if (await runs(HOUR_MS)) day += 1;
    }
    expect(day).toBe(4);
    // Nothing new: the daily run is left.
    let quiet = 0;
    for (let h = 1; h <= 24; h++) if (await runs(HOUR_MS)) quiet += 1;
    expect(quiet).toBe(1);
    await fill(0);
  });

  it("in a hub that was updated GC takes a young released piece only when the writers of before the update are done", async () => {
    const p = await released("updated.txt");
    // The version before D-351 left no such time, and no touch when a writer met a young piece.
    await withApp((app) => {
      const { releaseFrom: _, ...before } = app.db.getMeta<Maint>("maint")!;
      app.db.setMeta("maint", before);
    });
    await gc();
    clock.t += RECHECK - 1;
    await gc();
    expect(await stored(p)).toBe(true);
    clock.t += 1;
    await gc();
    expect(await stored(p)).toBe(false);
  });
});

describe("a writer that is about to name a released piece", () => {
  it("a released piece that a writer checked stays until its commit, and the commit keeps it", async () => {
    const p = await released("writer.txt");
    expect(await check(p)).toEqual([]);
    for (let d = 0; d < 3; d++) {
      clock.t += DAY_MS;
      await gc();
      expect(await stored(p)).toBe(true);
    }
    // blobRecheckAfterMs after its check the writer commits for the last time without a new one.
    await name("writer.txt", p);
    clock.t += GRACE + DAY_MS;
    await gc();
    expect(await read("writer.txt")).toBe("writer.txt");
    // Released once more, it goes like any other.
    await newer("writer.txt");
    await gc();
    expect(await stored(p)).toBe(false);
  });

  it("a released piece that a writer uploads without a check, as the web app does, stays too", async () => {
    const p = await released("web.txt");
    expect((await ok(upload(p))).existed).toBe(true);
    clock.t += RECHECK;
    await gc();
    expect(await stored(p)).toBe(true);
  });

  it("a piece whose version comes back before GC stays: an undo and a restore", async () => {
    const undone = await released("undo.txt");
    await save("undo.txt", undone);
    const restored = await piece("restore.txt");
    const seq = await save("restore.txt", restored);
    await newer("restore.txt", N - 1);
    // The restore names the piece without a check. Its first version is beyond the newest N from now on.
    await ok(call("POST", `/v1/ns/${ns}/restore`, laptop, { idempotencyKey: nextKey(), path: "restore.txt", seq }));
    expect(await touchedAt(restored)).toBe(null);
    clock.t += GRACE + DAY_MS;
    await gc();
    expect([await read("undo.txt"), await read("restore.txt")]).toEqual(["undo.txt", "restore.txt"]);
  });

  it("3 days after the last touch: a check leaves it, and the piece stays until the writer's last moment to commit", async () => {
    const p = await released("edge-check.txt");
    const first = clock.t;
    expect(await check(p)).toEqual([]);
    expect(await touchedAt(p)).toBe(first);
    // Exactly blobTouchAfterDays later the touch still stands, and it covers the 3 days the writer has from here.
    clock.t = first + TOUCH_AFTER;
    expect(await check(p)).toEqual([]);
    expect(await touchedAt(p)).toBe(first);
    clock.t += RECHECK;
    await gc();
    expect(await stored(p)).toBe(true);
    await name("edge-check.txt", p);
    clock.t = first + GRACE;
    await gc();
    expect(await read("edge-check.txt")).toBe("edge-check.txt");
  });

  it("a moment past 3 days: a check renews the touch, once, and GC takes the piece 7 days after that", async () => {
    const p = await released("edge-touch.txt");
    const first = clock.t;
    await check(p);
    clock.t = first + TOUCH_AFTER + 1;
    const second = clock.t;
    await check(p);
    await check(p);
    expect(await touchedAt(p)).toBe(second);
    clock.t = second + GRACE - 1;
    await gc();
    expect(await stored(p)).toBe(true);
    clock.t += 1;
    await gc();
    expect(await stored(p)).toBe(false);
  });

  it("7 days after the last touch: a check just before keeps the piece, and one just after finds it missing", async () => {
    const before = await released("edge-before.txt");
    const after = await released("edge-after.txt");
    const first = clock.t;
    await check(before, after);
    clock.t = first + GRACE - 1;
    await gc();
    expect(await check(before)).toEqual([]);
    clock.t += 1;
    await gc();
    expect(await check(before, after)).toEqual([after.sha]);
    await save("edge-after.txt", after);
    await name("edge-before.txt", before);
    clock.t += GRACE;
    await gc();
    expect([await read("edge-before.txt"), await read("edge-after.txt")]).toEqual(["edge-before.txt", "edge-after.txt"]);
  });

  it("a piece that a writer meets is touched whatever its upload time, once in 3 days", async () => {
    const p = await piece("a full chunk of a growing file");
    await ok(upload(p), 201);
    expect(await touchedAt(p)).toBe(null);
    const first = clock.t;
    for (let h = 0; h < 72; h += 12) {
      expect(await check(p)).toEqual([]);
      clock.t += 12 * HOUR_MS;
    }
    expect(await touchedAt(p)).toBe(first);
    // Enough for the writer: a check at any time leaves more than the time it has to commit.
    expect(GRACE - TOUCH_AFTER).toBeGreaterThan(RECHECK);
  });
});

describe("GC in the middle of a check or an upload", () => {
  it("a check whose piece GC took between the look and the touch says that it is missing", async () => {
    const p = await released("race-check.txt");
    const other = await released("race-other.txt");
    expect(await check(other)).toEqual([]);
    const look = hold("head");
    const answer = check(p, other);
    await look.reached();
    await gc();
    look.go();
    expect(await answer).toEqual([p.sha]);
    await save("race-check.txt", p);
    expect(await read("race-check.txt")).toBe("race-check.txt");
  });

  it("a check that meets a piece while GC deletes it waits for the end and says that it is missing", async () => {
    const p = await released("race-delete.txt");
    const deleting = hold("delete");
    const run = gc();
    await deleting.reached();
    let answered = false;
    const answer = check(p).finally(() => (answered = true));
    await sleep(50);
    expect([await stored(p), answered]).toEqual([true, false]);
    deleting.go();
    await run;
    expect(await answer).toEqual([p.sha]);
  });

  it("a check that started before the hub's object did hears of what the last object deleted", async () => {
    const p = await released("race-restart.txt");
    const kept = await released("race-restart-kept.txt");
    expect(await check(kept)).toEqual([]);
    const look = hold("head");
    const answer = check(p, kept);
    await look.reached();
    await gc();
    clock.t += 1;
    await evictDurableObject(stub());
    look.go();
    expect(await answer).toEqual([p.sha]);
  });

  it("an upload that met a piece GC then took is refused as unavailable, and the next try stores it", async () => {
    const p = await released("race-upload.txt");
    const put = hold("putBlob");
    const answer = upload(p);
    await put.reached();
    await gc();
    put.go();
    await fails(answer, 503, "unavailable");
    expect((await ok(upload(p), 201)).existed).toBe(false);
  });

  it("an upload that stores a piece anew while GC still deletes the old one waits, and says so when both are gone", async () => {
    const p = await released("race-anew.txt");
    const deleting = hold("delete");
    const run = gc();
    await deleting.reached();
    // The old piece is gone already, but the bucket's answer is late, and the deletion is sent once more.
    await inStore.delete(blobKey(p.sha));
    const answer = upload(p);
    await sleep(50);
    expect(await stored(p)).toBe(true);
    deleting.go();
    await run;
    await fails(answer, 503, "unavailable");
    await ok(upload(p), 201);
  });

  it("a purge that comes while GC deletes is not forgotten: the next GC takes its piece", async () => {
    await released("race-purge-first.txt");
    const secret = await piece("a secret");
    await save("race-purge.txt", secret);
    const deleting = hold("delete");
    const run = gc();
    await deleting.reached();
    await withApp((app) => app.purge({ kind: "web_session", id: "wss_test", name: "Owner" }, ns, ["race-purge.txt"], nextKey(), "race purge"));
    deleting.go();
    await run;
    await gc();
    expect(await stored(secret)).toBe(false);
  });

  it("a second purge of a piece that the running GC has in its list is not forgotten either", async () => {
    const secret = await piece("a secret in two files");
    await save("race-twice-a.txt", secret);
    await save("race-twice-b.txt", secret);
    await released("race-twice-other.txt");
    await purge("race-twice-a.txt");
    const deleting = hold("delete");
    const run = gc(); // the other file still names the secret, so this run leaves it
    await deleting.reached();
    await purge("race-twice-b.txt");
    deleting.go();
    await run;
    expect(await stored(secret)).toBe(true);
    clock.t += 1000;
    await gc();
    expect(await stored(secret)).toBe(false);
    expect(await withApp((app) => app.db.all("SELECT sha FROM gc_queue"))).toEqual([]);
  });

  it("a purge of a piece that the running GC has passed already is not forgotten either", async () => {
    // Pages come in the order of the hashes: a piece of the first page, out of many texts.
    pageSize = 5;
    const first = (await keysUnder("blobs/")).slice(0, pageSize - 1).at(-1)!;
    let secret = await piece("a secret 0");
    for (let i = 1; blobKey(secret.sha) >= first; i++) secret = await piece(`a secret ${i}`);
    await save("race-passed.txt", secret);
    const live = await piece("a newer version");
    crowd = Array.from({ length: DEFAULTS.gcStepBlobs }, () => ({ key: blobKey(live.sha), size: 1, uploaded: clock.t }));
    await setMaint({ nextGc: clock.t });
    await alarm();
    expect((await maint()).gcRunning).toBe(true); // the first page is done
    clock.t += 1000;
    await purge("race-passed.txt");
    do await alarm();
    while ((await maint()).gcRunning);
    [pageSize, crowd] = [1000, []];
    expect(await stored(secret)).toBe(true);
    clock.t += 1000;
    await gc();
    expect(await stored(secret)).toBe(false);
  });

  it("a WebDAV save that met a piece GC then took is refused, and nothing is committed", async () => {
    const p = await released("race-dav.txt");
    const dav = () =>
      exports.default.fetch(
        new Request(`https://router.test/dav/${dep.space.davName}/race-dav-copy.txt`, { method: "PUT", headers: { Authorization: `Basic ${btoa(`lunafold:${appPassword}`)}` }, body: p.bytes }),
      );
    const put = hold("putBlob");
    const answer = dav();
    await put.reached();
    await gc();
    put.go();
    expect((await answer).status).toBe(503);
    await fails(call("GET", `/v1/ns/${ns}/entry?path=race-dav-copy.txt`, laptop), 404, "not_found");
    expect((await dav()).status).toBe(201);
    expect(await read("race-dav-copy.txt")).toBe("race-dav.txt");
  });

  it("a piece whose report fails does not count as stored: neither one that the writer met nor one that it stored", async () => {
    const p = await released("race-report.txt");
    const refuseTouches = (on: boolean) =>
      withApp((app) => {
        const a = app as unknown as { touchBlobs?: () => void };
        if (!on) delete a.touchBlobs;
        else {
          a.touchBlobs = () => {
            throw new FilesError("platform_quota_exceeded", "a Cloudflare daily quota is used up");
          };
        }
      });
    await refuseTouches(true);
    try {
      await fails(call("POST", "/v1/blobs/missing", laptop, { sha256s: [p.sha] }), 503, "platform_quota_exceeded");
      await fails(upload(p), 503, "platform_quota_exceeded");
      // An older deletion may still take the new bytes, and only the report tells: an event that named them would lose them.
      await fails(upload(await piece("new bytes")), 503, "platform_quota_exceeded");
    } finally {
      await refuseTouches(false);
    }
    expect(await check(p)).toEqual([]);
    expect((await ok(upload(await piece("new bytes")))).existed).toBe(true);
  });
});

describe("a commit that names a piece GC took", () => {
  const LATE = 60_000;
  const refused = async (path: string, p: Piece, options: Json = {}) => expect((await fails(commit(await putChange(path, p), options), 500, "blob_missing")).details).toEqual({ sha256: p.sha });

  it("is refused, and the writer repairs it with a check and a new upload", async () => {
    const p = await piece("stored once, named twice");
    await ok(upload(p), 201);
    await name("gone-a.txt", p);
    await newer("gone-a.txt");
    await gc();
    expect(await stored(p)).toBe(false);
    await refused("gone-b.txt", p);
    // One chunk of one file is enough, and nothing of that commit is applied.
    const fine = await piece("stored all along");
    await ok(upload(fine), 201);
    const chunks = [fine, p].map((x) => ({ sha256: x.sha, size: x.bytes.byteLength }));
    const two = { ...(await putChange("gone-b.txt", p)), size: fine.bytes.byteLength + p.bytes.byteLength, chunks, contentId: await contentIdOf(chunks) };
    await fails(call("POST", `/v1/ns/${ns}/commit`, laptop, { idempotencyKey: nextKey(), changes: [await putChange("gone-fine.txt", fine), two] }), 500, "blob_missing");
    for (const path of ["gone-fine.txt", "gone-b.txt"]) await fails(call("GET", `/v1/ns/${ns}/entry?path=${path}`, laptop), 404, "not_found");
    await save("gone-b.txt", p);
    // Stored again it is a piece like any other, also for the next object of the hub: a commit needs no check.
    await evictDurableObject(stub());
    await name("gone-c.txt", p);
    expect([await read("gone-b.txt"), await read("gone-c.txt")]).toEqual(["stored once, named twice", "stored once, named twice"]);
  });

  it("is refused before it would wait for the owner; one that the hub took keeps its answer", async () => {
    const p = await piece("taken in time");
    await ok(upload(p), 201);
    const request = { idempotencyKey: nextKey(), changes: [await putChange("gone-taken.txt", p)] };
    const send = () => call("POST", `/v1/ns/${ns}/commit`, laptop, request);
    clock.t += 1;
    const answer = await ok(send());
    await newer("gone-taken.txt");
    await gc();
    expect(await stored(p)).toBe(false);
    // The writer never got the answer and sends its request again.
    expect(await ok(send())).toEqual(answer);
    await refused("gone-held.txt", p, { clientGuard: { reason: "batch_threshold" } });
  });

  it("a purge takes a piece from a writer that met it: its commit is refused, and it stores the piece again", async () => {
    const p = await piece("the same text in two places");
    await save("gone-purge.txt", p);
    expect(await check(p)).toEqual([]);
    await purge("gone-purge.txt");
    await gc();
    expect(await stored(p)).toBe(false);
    await refused("gone-purge-copy.txt", p);
    await save("gone-purge-copy.txt", p);
    expect(await read("gone-purge-copy.txt")).toBe("the same text in two places");
  });

  it("a restore of a version that a purge lists again is refused, and the file stays as it is", async () => {
    const first = await piece("the first report");
    const seq = await save("gone-report.txt", first);
    await remove("gone-report.txt");
    await save("gone-draft.txt", await piece("a draft"));
    await ok(commit({ op: "move", from: "gone-draft.txt", to: "gone-report.txt", base: { any: true }, toBase: { any: true } }));
    await newer("gone-report.txt", N - 2);
    const restore = () => call("POST", `/v1/ns/${ns}/restore`, laptop, { idempotencyKey: nextKey(), path: "gone-report.txt", seq });
    await fails(restore(), 404, "not_found"); // N newer versions: hidden
    await gc();
    expect(await stored(first)).toBe(false);
    // The purge of the draft takes the version that the move brought, so the report has one version less.
    await purge("gone-draft.txt");
    expect((await fails(restore(), 500, "blob_missing")).details).toEqual({ sha256: first.sha });
    expect(await read("gone-report.txt")).toBe("a newer version");
  });

  it("a restore of a folder brings back every file but the one whose chunk is gone", async () => {
    const [first, fine] = [await piece("the first plan"), await piece("a list that nobody lost")];
    await save("gone-folder/plan.txt", first);
    const seq = await save("gone-folder/list.txt", fine);
    await remove("gone-folder/plan.txt");
    await save("gone-plan-draft.txt", await piece("a draft of the plan"));
    await ok(commit({ op: "move", from: "gone-plan-draft.txt", to: "gone-folder/plan.txt", base: { any: true }, toBase: { any: true } }));
    await newer("gone-folder/plan.txt", N - 2);
    await gc();
    expect(await stored(first)).toBe(false);
    await purge("gone-plan-draft.txt"); // the first plan is listed again
    await save("gone-folder/list.txt", await piece("a list that broke"));
    const restore = () => call("POST", `/v1/ns/${ns}/restore`, laptop, { idempotencyKey: nextKey(), path: "gone-folder", seq, recursive: true });
    expect((await ok(restore())).results.map((r: Json) => r.path)).toEqual(["gone-folder", "gone-folder/list.txt"]);
    expect([await read("gone-folder/list.txt"), await read("gone-folder/plan.txt")]).toEqual(["a list that nobody lost", "a newer version"]);
  });

  it("an undo works when the list names a chunk that is stored: the router looks before it says that the chunk is gone", async () => {
    const p = await released("undone/config.json", "the settings of the main branch");
    await gc();
    expect(await stored(p)).toBe(false);
    // The version before D-352 runs again for a day: it stores the chunk and takes its commit, and knows no list.
    await inStore.put(blobKey(p.sha), p.bytes);
    await withApp((app) => Object.assign(app.maintenance, { isGone: () => false }));
    const seq = await name("undone/config.json", p);
    await withApp((app) => delete (app.maintenance as unknown as { isGone?: unknown }).isGone);
    await ok(commit({ op: "delete", path: "undone", base: { any: true }, recursive: true }));
    await refused("elsewhere.json", p); // a computer checks, and is told what to do
    // The web page cannot check. "Restore" works, of the folder and of the file.
    const restore = (path: string, recursive: boolean) => ok(call("POST", `/v1/ns/${ns}/restore`, laptop, { idempotencyKey: nextKey(), path, seq, recursive }));
    await restore("undone", true);
    expect(await read("undone/config.json")).toBe("the settings of the main branch");
    await remove("undone/config.json");
    await restore("undone/config.json", false);
    clock.t += GRACE + DAY_MS;
    await gc();
    expect(await read("undone/config.json")).toBe("the settings of the main branch");
  });

  it("a held commit whose piece a purge took while the hub stored its body is refused when the owner confirms it", async () => {
    const p = await piece("in a commit of more than 1 MiB");
    await save("gone-guard.txt", p);
    const size = p.bytes.byteLength;
    const chunks = Array.from({ length: 12_000 }, () => ({ sha256: p.sha, size }));
    const change = { op: "put", path: "gone-guard-big.txt", base: { any: true }, kind: "file", mtimeMs: clock.t, size: chunks.length * size, chunks, crc32: "00000000", exec: false, contentId: await contentIdOf(chunks) };
    const storing = hold("put");
    const answer = commit(change, { clientGuard: { reason: "batch_threshold" } });
    await storing.reached(); // checked, but nothing in the database says yet that the commit waits
    await purge("gone-guard.txt");
    await gc();
    expect(await stored(p)).toBe(false);
    storing.go();
    const id = (await fails(answer, 409, "mass_delete_guard")).details.confirmationId as string;
    const confirmed = await withApp((app) => app.confirmGuard(id, clock.t).catch((err: FilesError) => err.code));
    expect(confirmed).toBe("blob_missing");
    expect(await withApp((app) => app.guards.get(id, clock.t)!.guard.state)).toBe("failed");
  });

  it("a deletion that failed may still come: for a minute its pieces count as gone, then a look settles it", async () => {
    const p = await released("late-failed.txt");
    refuseDeletes = true;
    await setMaint({ nextGc: clock.t });
    await alarm();
    refuseDeletes = false;
    expect(await stored(p)).toBe(true);
    expect(await check(p)).toEqual([p.sha]);
    await fails(upload(p), 503, "unavailable");
    await refused("late-failed.txt", p);
    clock.t += LATE - 1;
    await fails(upload(p), 503, "unavailable");
    clock.t += 1;
    expect(await check(p)).toEqual([]);
    await name("late-failed.txt", p);
    clock.t += GRACE + DAY_MS;
    await gc();
    expect(await read("late-failed.txt")).toBe("late-failed.txt");
  });

  it("a bucket that refuses for days: the list names a piece once or twice, not once for each try", async () => {
    clock.t += 2 * HOUR_MS;
    const p = await released("late-refused.txt");
    refuseDeletes = true;
    await setMaint({ nextGc: clock.t });
    const listed = () => withApp((app) => app.db.one<{ n: number }>("SELECT sum(length(shas)) / 8 AS n FROM blob_gone")!.n);
    const tries = async (n: number) => {
      for (let i = 0; i < n; i++) {
        await alarm();
        clock.t = ((await maint()) as { retryAt?: number }).retryAt!;
      }
    };
    await tries(3);
    const before = await listed();
    await tries(10); // the last ones come an hour apart
    expect(await listed()).toBeLessThanOrEqual(before);
    await evictDurableObject(stub()); // the next object knows of the failed try from the row alone
    await tries(3);
    expect(await listed()).toBeLessThanOrEqual(before);
    refuseDeletes = false;
    await alarm();
    expect(await stored(p)).toBe(false);
    expect((await ok(upload(p), 201)).existed).toBe(false);
  });

  it("a deletion that failed may still come after the next try has worked", async () => {
    const p = await released("late-twice.txt");
    const failing = hold("delete");
    refuseDeletes = true;
    await setMaint({ nextGc: clock.t });
    const run = alarm();
    await failing.reached();
    clock.t += LATE / 2; // the bucket takes its time to say no
    failing.go();
    await run;
    refuseDeletes = false;
    clock.t += LATE / 2; // the hub tries again, a minute after the run began
    await alarm();
    expect(await stored(p)).toBe(false);
    await fails(upload(p), 503, "unavailable");
    clock.t += LATE / 2;
    expect((await ok(upload(p))).existed).toBe(true);
    await name("late-twice.txt", p);
    expect(await read("late-twice.txt")).toBe("late-twice.txt");
  });

  it("the hub's object is replaced while its deletion runs: the next one knows the pieces from the first moment", async () => {
    const p = await released("late-replaced.txt");
    const deleting = hold("delete");
    const run = gc();
    await deleting.reached();
    // A busy object cannot be replaced here. This one forgets what it did, so it knows what the next one reads.
    await withApp((app) => Object.assign(app.maintenance, { deletions: null }));
    // The bucket still has the piece, and only the last object would hear when it is gone.
    expect(await stored(p)).toBe(true);
    expect(await check(p)).toEqual([p.sha]);
    deleting.go();
    await run;
    expect(await stored(p)).toBe(false);
    await fails(upload(p), 503, "unavailable"); // stored anew, but the deletion could still take it
    await refused("late-replaced.txt", p);
    clock.t += LATE;
    expect((await ok(upload(p))).existed).toBe(true);
    await name("late-replaced.txt", p);
    clock.t += GRACE + DAY_MS;
    await gc();
    expect(await read("late-replaced.txt")).toBe("late-replaced.txt");
  });

  it("a new object waits a minute for a deletion that failed just before the last one went", async () => {
    const p = await released("late-slow.txt");
    const failing = hold("delete");
    refuseDeletes = true;
    await setMaint({ nextGc: clock.t });
    const run = alarm();
    await failing.reached();
    clock.t += LATE - 1;
    failing.go();
    await run;
    refuseDeletes = false;
    await evictDurableObject(stub());
    clock.t += 1; // a minute after the hub sent it, a moment after it failed
    await fails(upload(p), 503, "unavailable");
    clock.t += LATE;
    expect((await ok(upload(p))).existed).toBe(true);
    await name("late-slow.txt", p);
    expect(await read("late-slow.txt")).toBe("late-slow.txt");
  });

  it("a new object waits for a deletion that hung until the platform ended the alarm, and for no older one", async () => {
    const p = await released("late-hung.txt");
    const hung = hold("delete");
    refuseDeletes = true;
    await setMaint({ nextGc: clock.t });
    const run = alarm();
    await hung.reached();
    // An alarm runs 15 minutes at most. The next object starts, and the request of the last one may still arrive.
    const next = () => withApp((app) => Object.assign(app.maintenance, { deletions: null }));
    clock.t += 15 * LATE + 1000;
    await next();
    expect(await check(p)).toEqual([p.sha]);
    await fails(upload(p), 503, "unavailable");
    clock.t += LATE;
    await next();
    expect(await check(p)).toEqual([]);
    hung.go();
    await run;
    refuseDeletes = false;
    await name("late-hung.txt", p);
    expect(await read("late-hung.txt")).toBe("late-hung.txt");
  });

  it("a new object does not wait for a deletion that the bucket answered: the hub's object sleeps and wakes all day", async () => {
    const p = await released("late-over.txt");
    await gc();
    expect(await stored(p)).toBe(false);
    await evictDurableObject(stub());
    expect((await ok(upload(p), 201)).existed).toBe(false);
    await name("late-over.txt", p);
    expect(await read("late-over.txt")).toBe("late-over.txt");
  });

  it("a piece that is stored anew before the old deletion has answered counts as stored after the answer", async () => {
    const p = await released("late-answer.txt");
    const answering = hold("deleted");
    const run = gc();
    await answering.reached();
    expect(await stored(p)).toBe(false);
    const answer = upload(p);
    while (!(await stored(p))) await sleep(1);
    answering.go();
    await run;
    expect((await ok(answer, 201)).existed).toBe(false);
    await name("late-answer.txt", p);
    clock.t += GRACE + DAY_MS;
    await gc();
    expect(await read("late-answer.txt")).toBe("late-answer.txt");
  });

  it("two writers that store the piece again at the same time both hear that it is stored", async () => {
    const p = await released("two-writers.txt");
    await gc();
    const look = hold("head");
    const first = upload(p);
    await look.reached(); // the hub looks for the first writer
    expect((await ok(upload(p))).existed).toBe(true);
    look.go();
    expect((await ok(first, 201)).existed).toBe(false);
    await name("two-writers-a.txt", p);
    await name("two-writers-b.txt", p);
    expect([await read("two-writers-a.txt"), await read("two-writers-b.txt")]).toEqual(["two-writers.txt", "two-writers.txt"]);
  });

  it("a look from before the next deletion does not count: the writer hears that the new piece is gone too", async () => {
    const p = await released("look-old.txt");
    await gc();
    const look = hold("head");
    const answer = upload(p);
    await look.reached(); // the hub saw the new piece
    await purge("look-old.txt");
    await gc();
    expect(await stored(p)).toBe(false);
    look.go();
    await fails(answer, 503, "unavailable");
    await refused("look-old.txt", p);
    await save("look-old.txt", p);
    expect(await read("look-old.txt")).toBe("look-old.txt");
  });

  it("a run is one row, however many steps it has and pieces it takes, and stays as long as history can bring one of them back", async () => {
    const live = blobKey((await piece("a newer version")).sha);
    const keep = (days: number) => withApp((app) => void app.settingsStore.update({ historyRetentionDays: days }));
    const known = (p: Piece) => withApp((app) => app.maintenance.isGone(p.sha));
    const rows = () => withApp((app) => app.db.all<{ at: number; n: number }>("SELECT at, length(shas) / 8 AS n FROM blob_gone WHERE at >= ?", at));
    const lastRun = () => withApp((app) => app.db.one<{ at: number | null }>("SELECT max(at) AS at FROM blob_gone WHERE at < ?", at)!.at);
    let at = 0;
    // A shorter history than the default does not shorten the list: a writer can sleep that long.
    for (const [days, held] of [[7, DEFAULTS.historyRetentionDays], [60, 60]] as const) {
      const orphans = await Promise.all(Array.from({ length: 30 }, (_, i) => piece(`orphan ${i} of ${days} days`)));
      for (const p of orphans) await ok(upload(p), 201);
      clock.t += GRACE;
      at = clock.t;
      const last = await lastRun();
      pageSize = 20;
      crowd = Array.from({ length: DEFAULTS.gcStepBlobs }, () => ({ key: live, size: 1, uploaded: clock.t }));
      let steps = 0;
      await setMaint({ nextGc: clock.t });
      do {
        await alarm();
        steps += 1;
      } while ((await maint()).gcRunning);
      [pageSize, crowd] = [1000, []];
      expect(steps).toBeGreaterThan(2);
      expect((await rows()).map((r) => r.n >= orphans.length)).toEqual([true]);
      expect(await lastRun()).toBe(last); // the row of the run before stays as it is
      expect(await Promise.all(orphans.map(known))).toEqual(orphans.map(() => true));
      await keep(days);
      clock.t = at + held * DAY_MS;
      await withApp((app) => app.maintenance.prune(clock.t));
      expect([(await rows()).length, await known(orphans[0]!)]).toEqual([1, true]);
      clock.t += 1;
      await withApp((app) => app.maintenance.prune(clock.t));
      expect([(await rows()).length, await known(orphans[0]!)]).toEqual([0, false]);
    }
    await keep(DEFAULTS.historyRetentionDays);
  });

  it("during a deploy a Worker and an object of two versions work together", async () => {
    const p = await released("deploy.txt");
    // The object of the version before answers a report with null.
    await withApp((app) => Object.assign(app, { blobsReported: async () => ({ ok: true, value: null }) }));
    try {
      expect(await check(p)).toEqual([]);
      expect((await ok(upload(p))).existed).toBe(true);
    } finally {
      await withApp((app) => delete (app as unknown as { blobsReported?: unknown }).blobsReported);
    }
    await gc();
    expect(await stored(p)).toBe(false);
    // The Worker of the version before sends the upload time too, and does not read the answer: the commit tells its writer.
    const write = { sha256: p.sha, size: p.bytes.byteLength, existed: true, uploadedAt: clock.t };
    expect(await withApp((app) => app.blobsReported(null, [write]))).toEqual({ ok: true, value: [p.sha] });
    await refused("deploy.txt", p);
  });

  it("the rows that GC reads one at a time name a platform limit like every other query", async () => {
    const seen = await withApp((app) => {
      const sql = {
        exec: function* () {
          yield { n: 1 };
          throw new Error("exceeded the rows read allowed for the day");
        },
      };
      const out: unknown[] = [];
      try {
        for (const r of new Db(app.ctx.storage, sql as never).each("SELECT n FROM t")) out.push(r);
      } catch (err) {
        out.push((err as FilesError).code);
      }
      return out;
    });
    expect(seen).toEqual([{ n: 1 }, "platform_quota_exceeded"]);
  });
});

// Last in this file: the second hub stays in the bucket.
describe("two hubs on one bucket", () => {
  const OTHER = { deploymentId: "dep_01kc0other000000000000000a", origin: "https://two.lunafold.test" };
  const other = env.CONTROL.getByName("another hub");
  const withOther = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(other, async (c: Control) => fn((c as unknown as { app: App }).app));
  const says = (name: string) =>
    `The router's cleanup keeps failing while removing unused data: another hub (${name}) uses this bucket too. Give one of the two its own bucket, with a copy of blobs/. Once that hub has left, delete hubs/ and checkpoints/ here`;
  const warning = (app: App) => app.warnings.list(clock.t).find((w) => w.code === "cleanup_failing")?.message ?? null;
  const warnings = async () => [await withApp(warning), await withOther(warning)];
  /** The hubs' alarms, every hour. */
  async function hours(n: number, both = true): Promise<void> {
    for (let h = 0; h < n; h++) {
      clock.t += HOUR_MS;
      await alarm();
      if (both) await withOther((app) => app.alarm());
    }
  }
  /** What the sentence asks the owner to do once the other hub has left. */
  const release = async () => {
    for (const key of [...(await keysUnder("hubs/")), ...(await keysUnder("checkpoints/"))]) await inStore.delete(key);
  };
  let orphan: Piece;
  let photo: Piece;

  it("neither deletes anything while the other one is there, and each status says what to do", async () => {
    await gc();
    expect(await keysUnder("hubs/")).toEqual([`hubs/${dep.deploymentId}.json`]);
    // The second hub's Worker is connected to this bucket by mistake. A phone stores a photo there that nobody else has.
    photo = await piece("a photo of the second hub");
    await withOther(async (app) => {
      await app.alarm(); // before its setup an object is no hub: it has no files and cleans nothing
      Object.assign(app, { origin: OTHER.origin });
      app.db.setMeta("deployment", { deploymentId: OTHER.deploymentId, createdAt: clock.t });
      const space = app.files.createSpace({ name: "Other files", caseInsensitive: true }, clock.t).spaceId;
      await blobStore(env).putBlob(photo.sha, photo.bytes);
      const request = { idempotencyKey: nextKey(), changes: [await putChange("photo.jpg", photo)], options: { autoParents: true } } as unknown as CommitRequest;
      await app.commit({ kind: "device", id: "dev_second", name: "Phone", deviceKind: "laptop" } as never, space, request, "test", { hash: "photo" });
    });
    // An upload that the first hub would take after 7 days.
    orphan = await piece("an upload that no commit named");
    await ok(upload(orphan), 201);
    await hours(9 * 24);
    expect(await warnings()).toEqual([says(OTHER.origin), says(ORIGIN)]);
    expect([await stored(photo), await stored(orphan)]).toEqual([true, true]);
  });

  it("the owner took a hub for gone that is not: it signs again before the first one deletes anything", async () => {
    await release();
    await hours(1, false);
    expect(await withApp(warning)).toBe(null);
    await hours(3 * 24);
    expect(await warnings()).toEqual([says(OTHER.origin), says(ORIGIN)]);
    expect([await stored(photo), await stored(orphan)]).toEqual([true, true]);
  });

  it("a hub from before the signatures shows by its index copies", async () => {
    await release();
    const space = await withOther((app) => app.files.firstSpace()!.spaceId);
    await inStore.put(`checkpoints/${space}/1/manifest.json`, "{}");
    await hours(3 * 24, false);
    expect(await withApp(warning)).toBe(says(space));
    expect([await stored(photo), await stored(orphan)]).toEqual([true, true]);
  });

  it("two days after the owner deleted what a hub that is gone had left, the other one cleans the bucket, with a new signature and new copies", async () => {
    await release();
    await hours(2 * 24, false);
    expect([await withApp(warning), await stored(orphan)]).toEqual([null, true]);
    await hours(24, false);
    expect([await stored(photo), await stored(orphan)]).toEqual([false, false]);
    expect(await keysUnder("hubs/")).toEqual([`hubs/${dep.deploymentId}.json`]);
    expect((await keysUnder(`checkpoints/${ns}/`)).length).toBeGreaterThan(0);
  });

  it("an object that is no hub yet cleans nothing", async () => {
    const before = pages;
    await runInDurableObject(env.CONTROL.getByName("not set up"), async (c: Control) => {
      const { app } = c as unknown as { app: App };
      await app.maintenance.run(clock.t);
      await app.maintenance.run(clock.t + DEFAULTS.gcIntervalHours * HOUR_MS);
    });
    expect(pages).toBe(before);
  });
});
