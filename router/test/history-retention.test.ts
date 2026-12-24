// History across the retention time (state.md §7.1 to §7.4, config.md §6), under a fake clock: a deployment from its
// second month on. The hourly prune has dropped the log records of everything that was last changed more than
// historyRetentionDays ago, which is most files of a real install. The cases check that what the owner was promised
// is still listed and comes back: a deleted file, a deleted folder, the version a file had before its oldest retained
// change, the bytes of a replaced version until its time is over, and that the setting itself takes no history away
// without a question.
import { runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex } from "../../contracts/ts/src/files-service.ts";
import { DAY_MS, HOUR_MS, setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, cookieOf, fails, key, ok, stepUp, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";
import { inStore } from "./helpers/store.ts";

const clock = { t: Date.now() };
const enc = new TextEncoder();
const KEEP = DEFAULTS.historyRetentionDays;
let dep: Deployment;
let web: Web;
let laptop: Who;
let ns: string;
let t0 = 0;
let k = 120_000;
let ticks = 0;
const nextKey = () => key(++k);

interface Put {
  seq: number;
  sha: string;
  contentId: string;
}

async function advance(ms: number): Promise<void> {
  clock.t += ms;
  await runDurableObjectAlarm(env.CONTROL.getByName("control"));
}

const commit = (changes: Json[]) => call("POST", `/v1/ns/${ns}/commit`, laptop, { idempotencyKey: nextKey(), changes, options: { autoParents: true } });

/** One commit by the laptop that writes `text` to `path`. */
async function put(path: string, text: string): Promise<Put> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  expect([200, 201]).toContain((await call("PUT", `/v1/blobs/${sha}`, laptop, bytes)).status);
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  const contentId = await contentIdOf(chunks);
  const change = { op: "put", path, base: { any: true }, kind: "file", mtimeMs: clock.t, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId };
  return { seq: (await ok(commit([change]))).seq as number, sha, contentId };
}

const remove = async (...paths: string[]) => (await ok(commit(paths.map((path) => ({ op: "delete", path, base: { any: true }, recursive: true }))))).seq as number;

/** `days` days of a deployment in use: one commit a day, and the alarm (prune, blob GC, checkpoint) once a day. */
async function age(days: number): Promise<void> {
  for (let d = 0; d < days; d++) {
    await put("tick.txt", `tick ${++ticks}`);
    await advance(DAY_MS);
  }
}

/** A fresh web session of the owner: the earlier ones end while the clock moves by weeks. */
async function owner(steppedUp = false): Promise<Who> {
  const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) });
  const cookie = cookieOf(res);
  await ok(res);
  const session: Web = { cookie: cookie!, auth: web.auth };
  if (steppedUp) await stepUp(session);
  return { cookie: session.cookie };
}

async function read(path: string, atSeq?: number): Promise<string> {
  const res = await call("GET", `/v1/ns/${ns}/file?path=${encodeURIComponent(path)}${atSeq === undefined ? "" : `&atSeq=${atSeq}`}`, laptop);
  const text = await res.text();
  if (res.status !== 200) throw new Error(`GET file ${path}${atSeq === undefined ? "" : ` at ${atSeq}`}: ${res.status} ${text}`);
  return text;
}

const absent = (path: string) => fails(call("GET", `/v1/ns/${ns}/entry?path=${encodeURIComponent(path)}`, laptop), 404, "not_found");
const stored = async (sha: string) => (await inStore.head(`blobs/${sha}`)) !== null;
const restore = (who: Who, body: Json) => call("POST", `/v1/ns/${ns}/restore`, who, { idempotencyKey: nextKey(), ...body });
const history = (who: Who, path: string, q = "") => ok(call("GET", `/v1/ns/${ns}/history?path=${encodeURIComponent(path)}${q}`, who));

async function deleted(who: Who, prefix: string): Promise<Json[]> {
  return (await ok(call("GET", `/v1/ns/${ns}/deleted?prefix=${encodeURIComponent(prefix)}`, who))).items as Json[];
}

/** The request the web page sends for one row of Recently deleted (router/web/src/ui/files/DeletedScreen.tsx). */
const pageRestore = (who: Who, item: Json) => restore(who, { path: item.path, seq: item.lastEntry.version, base: { absent: true }, recursive: item.lastEntry.kind === "dir" });

/** Every retained record of the space, oldest first. */
async function feed(): Promise<Json[]> {
  const expired = await fails(call("GET", `/v1/ns/${ns}/changes?since=0`, laptop), 410, "feed_expired");
  const out: Json[] = [];
  let since = (expired.details.oldestSeq as number) - 1;
  for (;;) {
    const page = await ok(call("GET", `/v1/ns/${ns}/changes?since=${since}`, laptop));
    out.push(...(page.changes as Json[]));
    if (!page.hasMore) return out;
    since = page.nextSince as number;
  }
}

// Written on day 0 and not changed again before day KEEP + 1.
const day0: { a: Put; b: Put; c: Put; aged: number; good: Put; one: Put; z: Put; twice: Put } = {} as never;
let two: Put;
// Written on day 5.
let z2: Put;
let twiceAgain: Put;

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  ns = dep.space.spaceId;
  t0 = clock.t;
  day0.a = await put("old/a.txt", "a v1");
  day0.b = await put("old/b.txt", "b v1");
  day0.c = await put("old/c.txt", "c v1");
  // A folder made in one commit and filled in later ones.
  day0.aged = (await ok(commit([{ op: "mkdir", path: "aged", base: { absent: true }, mtimeMs: clock.t }]))).seq as number;
  await put("aged/a.txt", "aged a");
  await put("aged/b.txt", "aged b");
  // A file written on day 0 and again on day 5, and a folder that is made and deleted on day 0 and made again on day 5:
  // from day KEEP + 6 on no retained record shows what they were before day 5.
  day0.z = await put("z.txt", "z v1");
  day0.twice = await put("twice/a.txt", "twice a");
  await remove("twice");
  day0.good = await put("notes/plan.md", "good");
  day0.one = await put("x.txt", "one");
  await age(5);
  z2 = await put("z.txt", "z v2");
  twiceAgain = await put("twice/b.txt", "twice b");
  await age(5);
  two = await put("x.txt", "two");
  await age(KEEP + 1 - 10);
}, 120_000);

afterAll(() => setClock(null));

describe("history across the retention time (state.md §7.2, §7.3)", () => {
  it("prunes the records older than historyRetentionDays and keeps the current files", async () => {
    expect(clock.t).toBe(t0 + (KEEP + 1) * DAY_MS);
    const records = await feed();
    expect(records[0].seq).toBeGreaterThan(day0.one.seq + 1);
    expect(records.every((r) => r.committedAt >= clock.t - KEEP * DAY_MS)).toBe(true);
    expect(await read("old/a.txt")).toBe("a v1");
    expect(await read("notes/plan.md")).toBe("good");
    expect(await read("aged/b.txt")).toBe("aged b");
  });

  it("restores a deleted file whose last version is older than historyRetentionDays, with the request the web page sends", async () => {
    const gone = await remove("old/a.txt", "old/b.txt", "old/c.txt");
    const o = await owner();
    const items = await deleted(o, "old");
    expect(items.map((i) => [i.path, i.deletedSeq, i.lastEntry.version])).toEqual([
      ["old/a.txt", gone, day0.a.seq],
      ["old/b.txt", gone, day0.b.seq],
      ["old/c.txt", gone, day0.c.seq],
    ]);
    // The delete record still holds the version it removed: it comes back, though the record of the commit that wrote
    // it was pruned weeks ago.
    const back = await ok(pageRestore(o, items[0]));
    expect((back.results as Json[]).map((r) => [r.op, r.path, r.entry.contentId])).toEqual([["put", "old/a.txt", day0.a.contentId]]);
    expect(await read("old/a.txt")).toBe("a v1");
    // The seq right before the delete names the same version (state.md §7.3).
    await ok(restore(o, { path: "old/b.txt", seq: items[1].deletedSeq - 1, base: { absent: true } }));
    expect(await read("old/b.txt")).toBe("b v1");
    expect((await deleted(o, "old")).map((i) => i.path)).toEqual(["old/c.txt"]);
    // A read at the seq of the row answers too (files-api.md §7.3, §9).
    expect(await read("old/c.txt", day0.c.seq)).toBe("c v1");
  });

  it("restores a deleted folder as it was right before its delete, with the request the web page sends", async () => {
    // A young folder: one file was added and one changed after the commit that made the folder.
    const made = await put("young/a.txt", "a v1");
    await put("young/b.txt", "b v1");
    await put("young/a.txt", "a v2");
    const gone = await remove("young");
    const o = await owner();
    const young = (await deleted(o, "young")).find((i) => i.path === "young");
    expect(young).toMatchObject({ deletedSeq: gone, lastEntry: { kind: "dir", version: made.seq } });

    const backYoung = await ok(pageRestore(o, young));
    // The answer lists what came back, one item for each entry.
    expect((backYoung.results as Json[]).map((r) => [r.op, r.path])).toEqual([
      ["mkdir", "young"],
      ["put", "young/a.txt"],
      ["put", "young/b.txt"],
    ]);
    expect(await read("young/a.txt")).toBe("a v2");
    expect(await read("young/b.txt")).toBe("b v1");
    expect(await deleted(o, "young")).toEqual([]);

    // The seq right before the delete names the same state.
    const again = await remove("young");
    await ok(restore(o, { path: "young", seq: again - 1, base: { absent: true }, recursive: true }));
    expect([await read("young/a.txt"), await read("young/b.txt")]).toEqual(["a v2", "b v1"]);

    // A folder that exists is rolled back to the commit that is named: only a folder that is gone comes back as its
    // delete found it. Files added after that commit stay (a restore adds, it never deletes).
    await ok(restore(o, { path: "young", seq: made.seq, recursive: true }));
    expect([await read("young/a.txt"), await read("young/b.txt")]).toEqual(["a v1", "b v1"]);
  });

  it("restores a deleted folder that was made more than historyRetentionDays ago, with what was changed and added in it since", async () => {
    // The folder entry of `aged` was written on day 0: its own record is long pruned. Today one of its files is
    // changed and one is added, then the folder is deleted.
    await put("aged/a.txt", "aged a v2");
    await put("aged/c.txt", "aged c");
    const gone = await remove("aged");
    const o = await owner();
    const aged = (await deleted(o, "aged")).find((i) => i.path === "aged");
    expect(aged).toMatchObject({ deletedSeq: gone, lastEntry: { kind: "dir", version: day0.aged } });

    const back = await ok(pageRestore(o, aged));
    expect((back.results as Json[]).map((r) => [r.op, r.path])).toEqual([
      ["mkdir", "aged"],
      ["put", "aged/a.txt"],
      ["put", "aged/b.txt"],
      ["put", "aged/c.txt"],
    ]);
    expect([await read("aged/a.txt"), await read("aged/b.txt"), await read("aged/c.txt")]).toEqual(["aged a v2", "aged b", "aged c"]);
    expect(await deleted(o, "aged")).toEqual([]);
  });

  it("brings a folder back as its own delete found it: a file deleted from it earlier stays a row of its own", async () => {
    await put("piece/a.txt", "piece a");
    await put("piece/b.txt", "piece b");
    const first = await remove("piece/a.txt");
    const second = await remove("piece");
    const o = await owner();
    const rows = await deleted(o, "piece");
    expect(rows.map((i) => [i.path, i.deletedSeq])).toEqual([
      ["piece", second],
      ["piece/b.txt", second],
      ["piece/a.txt", first],
    ]);
    const back = await ok(pageRestore(o, rows[0]));
    // The answer says what came back: the folder and the one file it held when it was deleted.
    expect((back.results as Json[]).map((r) => [r.op, r.path])).toEqual([
      ["mkdir", "piece"],
      ["put", "piece/b.txt"],
    ]);
    await absent("piece/a.txt");
    const left = await deleted(o, "piece");
    expect(left.map((i) => i.path)).toEqual(["piece/a.txt"]);
    await ok(pageRestore(o, left[0]));
    expect(await read("piece/a.txt")).toBe("piece a");
  });

  it("lists and restores the version a file had before its oldest retained change", async () => {
    const bad = await put("notes/plan.md", "bad");
    const o = await owner();
    const hist = await history(o, "notes/plan.md");
    expect((hist.versions as Json[]).map((v) => [v.seq, v.op, v.entry.contentId])).toEqual([
      [bad.seq, "put", bad.contentId],
      [day0.good.seq, "put", day0.good.contentId],
    ]);
    expect(hist.nextBeforeSeq).toBeNull();
    const earlier = hist.versions[1];
    expect(earlier).toMatchObject({ deviceId: dep.laptop.device.deviceId, deviceName: "Test MacBook", committedAt: t0, message: null });
    expect(earlier.entry.chunks).toBeUndefined();

    // It is the last row of the last page.
    const p1 = await history(o, "notes/plan.md", "&limit=1");
    expect([(p1.versions as Json[]).map((v) => v.seq), p1.nextBeforeSeq]).toEqual([[bad.seq], bad.seq]);
    const p2 = await history(o, "notes/plan.md", `&limit=1&beforeSeq=${p1.nextBeforeSeq}`);
    expect([(p2.versions as Json[]).map((v) => v.seq), p2.nextBeforeSeq]).toEqual([[day0.good.seq], null]);
    // It obeys beforeSeq like every row: nothing is older than it.
    expect(await history(o, "notes/plan.md", `&beforeSeq=${day0.good.seq}`)).toEqual({ versions: [], nextBeforeSeq: null });
    // The question a laptop asks before `lunafold review reject` puts its last version back (app/internal/sync/review.go):
    // one row below version + 1, which must be that version with its entry.
    const asked = await history(laptop, "notes/plan.md", `&limit=1&beforeSeq=${day0.good.seq + 1}`);
    expect((asked.versions as Json[]).map((v) => [v.seq, v.entry?.contentId ?? null])).toEqual([[day0.good.seq, day0.good.contentId]]);

    // What the History screen does with a row: Get reads the file at the row's seq, Restore sends {path, seq}.
    expect(await read("notes/plan.md", earlier.seq)).toBe("good");
    await ok(restore(o, { path: "notes/plan.md", seq: earlier.seq }));
    expect(await read("notes/plan.md")).toBe("good");

    // A deleted file lists the version its delete removed.
    const gone = await history(o, "old/c.txt");
    expect((gone.versions as Json[]).map((v) => [v.op, v.entry?.contentId ?? null])).toEqual([
      ["delete", null],
      ["put", day0.c.contentId],
    ]);
  });

  it("keeps the bytes of a version for historyRetentionDays after it was replaced, then collects them", async () => {
    // Day KEEP + 1: "one" was replaced on day 10, and that change is still in the log.
    expect(await read("x.txt")).toBe("two");
    expect(await read("x.txt", two.seq - 1)).toBe("one");
    expect(await stored(day0.one.sha)).toBe(true);

    await age(10);
    // Day KEEP + 11: the change of day 10 is pruned, and the blob GC of the same alarm took the bytes of "one".
    expect(await stored(day0.one.sha)).toBe(false);
    expect(await stored(two.sha)).toBe(true);
    expect(await read("x.txt")).toBe("two");
    await fails(call("GET", `/v1/ns/${ns}/file?path=x.txt&atSeq=${two.seq - 1}`, laptop), 404, "not_found");
  });

  it("answers 404, and never with another version, when the retained records cannot tell what stood at a seq", async () => {
    // Day KEEP + 11: z.txt was written on day 0 and again on day 5, and both records are pruned. Today's change
    // replaced the version of day 5, so that one is still shown by a retained record.
    const z3 = await put("z.txt", "z v3");
    const o = await owner();
    expect(((await history(o, "z.txt")).versions as Json[]).map((v) => [v.seq, v.entry.contentId])).toEqual([
      [z3.seq, z3.contentId],
      [z2.seq, z2.contentId],
    ]);
    expect([await read("z.txt", z2.seq), await read("z.txt", z3.seq - 1)]).toEqual(["z v2", "z v2"]);
    // The version of day 0 was replaced by a record that is gone. Nothing shows it any more, and the version of day 5
    // is not handed out in its place: not for a read, not for a restore.
    for (const seq of [day0.z.seq, z2.seq - 1]) {
      await fails(call("GET", `/v1/ns/${ns}/file?path=z.txt&atSeq=${seq}`, laptop), 404, "not_found");
      await fails(call("GET", `/v1/ns/${ns}/entry?path=z.txt&atSeq=${seq}`, laptop), 404, "not_found");
      await fails(restore(o, { path: "z.txt", seq }), 404, "not_found");
    }
    expect(await read("z.txt")).toBe("z v3");

    // The same for a folder. `twice` was made and deleted on day 0 and made again on day 5; today it is deleted.
    const gone = await remove("twice");
    const row = (await deleted(o, "twice")).find((i) => i.path === "twice");
    expect(row).toMatchObject({ deletedSeq: gone, lastEntry: { kind: "dir", version: twiceAgain.seq } });
    // A seq of the first folder names an entry whose own delete is pruned: the second folder does not come back for it.
    await fails(restore(o, { path: "twice", seq: day0.twice.seq, base: { absent: true }, recursive: true }), 404, "not_found");
    await absent("twice");
    // The row's own request brings back the folder its delete removed.
    const back = await ok(pageRestore(o, row));
    expect((back.results as Json[]).map((r) => [r.op, r.path])).toEqual([
      ["mkdir", "twice"],
      ["put", "twice/b.txt"],
    ]);
    expect(await read("twice/b.txt")).toBe("twice b");
    await absent("twice/a.txt");

    // While the record of the first delete is retained, a seq of the first folder brings that folder back, as its own
    // delete found it.
    const made = await put("again/a.txt", "again a");
    await remove("again");
    await put("again/b.txt", "again b");
    await remove("again");
    const firstBack = await ok(restore(o, { path: "again", seq: made.seq, base: { absent: true }, recursive: true }));
    expect((firstBack.results as Json[]).map((r) => [r.op, r.path])).toEqual([
      ["mkdir", "again"],
      ["put", "again/a.txt"],
    ]);
    await absent("again/b.txt");
  });
});

describe("lowering historyRetentionDays (config.md §6)", () => {
  const to = 7;
  let o: Who;
  let records: Json[] = [];

  it("is refused while history older than the new value exists, until the request repeats the new value; the answer says what goes", async () => {
    o = await owner(true);
    const before = await ok(call("GET", "/v1/settings", o));
    expect(before.historyRetentionDays).toBe(KEEP);
    const cutoffAt = clock.t - to * DAY_MS;
    records = await feed();
    const going = records.filter((r) => r.committedAt < cutoffAt);
    const versions = going.reduce((n, r) => n + (r.items as Json[]).length, 0);
    expect(versions).toBeGreaterThan(going.length);
    const rows = (await deleted(o, "")).filter((i) => i.deletedAt < cutoffAt);
    expect(rows.map((i) => i.path)).toEqual(["old/c.txt"]);

    // Another setting in the same request is not saved either.
    const refused = await fails(call("PATCH", "/v1/settings", o, { historyRetentionDays: to, sessionRecentDays: 5 }), 422, "invalid_request");
    expect(refused.details).toEqual({
      field: "historyRetentionDays",
      reason: "confirmation_required",
      from: KEEP,
      to,
      cutoffAt,
      versions,
      deletedPaths: 1,
      oldestAt: going[0].committedAt,
    });
    expect(refused.message).toContain(`${versions} earlier versions`);
    // A confirmation of another value does not count.
    await fails(call("PATCH", `/v1/settings?confirmHistoryRetentionDays=${to + 1}`, o, { historyRetentionDays: to }), 422, "invalid_request");
    expect(await ok(call("GET", "/v1/settings", o))).toEqual(before);
    // Raising the value takes nothing away and asks nothing.
    expect((await ok(call("PATCH", "/v1/settings", o, { historyRetentionDays: KEEP + 5 }))).historyRetentionDays).toBe(KEEP + 5);
    expect((await fails(call("PATCH", "/v1/settings", o, { historyRetentionDays: to }), 422, "invalid_request")).details).toMatchObject({ from: KEEP + 5, to, versions });

    const saved = await ok(call("PATCH", `/v1/settings?confirmHistoryRetentionDays=${to}`, o, { historyRetentionDays: to }));
    expect(saved.historyRetentionDays).toBe(to);
  });

  it("a lowered historyRetentionDays prunes at the next hourly pass", async () => {
    // Nothing went with the save itself.
    expect((await deleted(o, "old")).map((i) => i.path)).toEqual(["old/c.txt"]);
    await advance(HOUR_MS + 1);
    // The pass drops what is older than the new value at its own time.
    const firstKept = records.find((r) => r.committedAt >= clock.t - to * DAY_MS)!.seq as number;
    const expired = await fails(call("GET", `/v1/ns/${ns}/changes?since=0`, laptop), 410, "feed_expired");
    expect(expired.details).toEqual({ oldestSeq: firstKept });
    expect(await deleted(o, "old")).toEqual([]);
    expect(await read("old/a.txt")).toBe("a v1");

    // With nothing older than the new value left, the next lowering has nothing to take and asks nothing.
    const fresh = await owner(true);
    await ok(call("PATCH", "/v1/settings", fresh, { historyRetentionDays: to + 3 }));
    expect((await ok(call("PATCH", "/v1/settings", fresh, { historyRetentionDays: to }))).historyRetentionDays).toBe(to);
  });
});
