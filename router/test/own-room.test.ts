// The hub around its own storage (state.md §2.4, files-api.md §3.3): a room that ends for every writer, the rows of the
// contents in the free day, a deploy that names another storage than the one the files are in, and the calls that a large
// download takes there.
import { evictDurableObject, runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { nextUtcMidnight } from "../src/lib/clock.ts";
import { platformLimit } from "../src/lib/platform.ts";
import { errorResponse } from "../src/lib/http.ts";
import { blobKey } from "../src/lib/store.ts";
import { unreachable } from "../src/worker/rpc.ts";
import { call, device, fails, ok, stepUp, webLogin, type Json } from "./helpers/client.ts";
import {
  MIB, advance, bucketKeys, commit, controlRuns, deploy, hub, inOwn, laptop, meta, name, own, piece, put, readAll, restart, moved, save, spend, status, until, upload, used, useOwnHub, vars, withApp, type Piece,
} from "./helpers/own-hub.ts";

useOwnHub();
const ns = () => hub.dep.space.spaceId as string;
const fill = (bytes: number) => withApp((app) => app.db.setMeta("storage_bytes", bytes));

async function batchBody(p: Piece): Promise<Uint8Array<ArrayBuffer>> {
  const manifest = new TextEncoder().encode(JSON.stringify({ items: [{ sha256: p.sha, size: p.bytes.byteLength }] }));
  const head = new Uint8Array(4);
  new DataView(head.buffer).setUint32(0, manifest.byteLength, false);
  return new Uint8Array(await new Blob([head, manifest, p.bytes as Uint8Array<ArrayBuffer>]).arrayBuffer());
}
const batch = async (p: Piece) => call("POST", "/v1/blobs/batch", laptop(), await batchBody(p), { "Content-Type": "application/vnd.lunafold.blob-batch" });

async function appPassword(): Promise<(method: string, path: string, body?: Uint8Array) => Promise<Response>> {
  const { password } = await ok(call("POST", "/v1/app-passwords", { token: hub.dep.admin.token }, { name: "Finder", spaces: null }), 201);
  return (method, path, body) =>
    exports.default.fetch(
      new Request(`https://router.test/dav/${hub.dep.space.davName}/${path}`, {
        method,
        headers: { Authorization: `Basic ${btoa(`luna:${password}`)}`, ...(method === "PROPFIND" ? { Depth: "1" } : {}) },
        ...(body === undefined ? {} : { body: body as Uint8Array<ArrayBuffer> }),
      }),
    );
}

it("is full at 100 % for a laptop too, and then reads, deletes and commits of what is stored go on", async () => {
  await save("a.txt", 5000);
  const stored = await upload(700);
  const { settings } = await status();
  expect(settings.storageBudgetBytes).toBe(DEFAULTS.doRoomBytes);
  await fill(DEFAULTS.doRoomBytes);
  const p = await piece(500);
  for (const res of [put(p), batch(p)]) expect((await fails(res, 507, "insufficient_storage")).details.limitName).toBe("storageBudgetBytes");
  expect((await (await appPassword())("PUT", "b.txt", p.bytes)).status).toBe(507);
  expect(await inOwn(p)).toBe(false);
  await readAll();
  await name("b.txt", [stored]);
  await ok(commit([{ op: "delete", path: "a.txt", base: { any: true } }]));
  hub.files.delete("a.txt");
  await readAll();
});

it("has a budget of at most its room, and the bucket's once the files leave it", async () => {
  const web = await webLogin(hub.dep.admin.token);
  await stepUp(web);
  const budget = async () => (await status()).settings.storageBudgetBytes;
  const patch = (storageBudgetBytes: number) => call("PATCH", "/v1/settings", { cookie: web.cookie }, { storageBudgetBytes });
  expect((await fails(patch(DEFAULTS.doRoomBytes + 1), 422, "invalid_request")).details).toEqual({ field: "storageBudgetBytes", reason: "range" });
  expect((await ok(patch(2_000_000_000))).storageBudgetBytes).toBe(2_000_000_000);
  await fill(2_000_000_000);
  await fails(put(await piece(500)), 507, "insufficient_storage");
  await withApp((app) => void app.settingsStore.update({ historyRetentionDays: 20 }));
  expect(await budget()).toBe(2_000_000_000);
  // A higher number that the settings hold counts as the room.
  await withApp((app) => (app.db.setMeta("settings", { storageBudgetBytes: 50_000_000_000 }), app.settingsStore.reset()));
  expect(await budget()).toBe(DEFAULTS.doRoomBytes);
  await ok(call("PATCH", "/v1/settings", { cookie: web.cookie }, { historyRetentionDays: 21 }));
  deploy("r2");
  await restart();
  expect(await budget()).toBe(DEFAULTS.doRoomBytes);
  await until(moved);
  expect(await budget()).toBe(DEFAULTS.storageBudgetBytes);
});

it("counts the rows of contents: one for each started piece, stored or deleted", async () => {
  await spend(0);
  const rows = async () => (await used()).rows;
  /** The rows of an upload of `size`: the least of three, since the hub writes a row of its own now and then. */
  const cost = async (size: number) => {
    let least = Infinity;
    for (let i = 0; i < 3; i++) {
      const from = await rows();
      await upload(size);
      least = Math.min(least, (await rows()) - from);
    }
    return least;
  };
  const one = await cost(10);
  for (const [size, more] of [[MIB, 0], [MIB + 1, 1], [4 * MIB, 3]] as const) expect((await cost(size)) - one).toBe(more);
  const from = await rows();
  await withApp((app) => (app.blobsDeleted([10, 3 * MIB + 1]), app.quota.record(hub.t)));
  expect((await rows()) - from).toBeGreaterThanOrEqual(5);
});

it("leaves the last part of the free day to everything that is no upload", async () => {
  const [kept] = await save("a.txt", 5000);
  const dav = await appPassword();
  const web = await webLogin(hub.dep.admin.token);
  const now = async () => {
    const q = await piece(500);
    return call("PUT", `/v1/blobs/${q.sha}`, laptop(), q.bytes);
  };
  await spend(59);
  await upload(500);
  await spend(89);
  expect((await dav("PUT", "c.txt", (await piece(500)).bytes)).status).toBe(201);
  await spend(90);
  await ok(now(), 201);
  await spend(95);
  await fails(now(), 503, "platform_quota_exceeded");
  const p = await piece(500);
  for (const res of [put(p), batch(p)]) {
    const err = await fails(res, 503, "platform_quota_exceeded");
    expect(err.details).toMatchObject({ quota: "doRowsWrittenPerDay", resetAt: nextUtcMidnight(hub.t) });
  }
  expect((await dav("PUT", "b.txt", p.bytes)).status).toBe(503);
  expect(await inOwn(p)).toBe(false);
  await name("b.txt", [kept!]);
  await stepUp(web);
  (await device(hub.dep.laptop.token, "laptop")).peer.close();
  await ok(call("PUT", "/v1/mode", laptop(), { mode: "auto" }));
  await readAll();
});

describe("a deploy that names another storage", () => {
  const p = "0".repeat(64);
  /** Every route that reads or writes contents. */
  const routes = async (): Promise<Record<string, Promise<Response>>> => ({
    missing: call("POST", "/v1/blobs/missing", laptop(), { sha256s: [p] }),
    put: put(await piece(500)),
    batch: batch(await piece(500)),
    get: call("GET", `/v1/blobs/${p}`, laptop()),
    "batch-get": call("POST", "/v1/blobs/batch-get", laptop(), { sha256s: [p] }),
    file: call("GET", `/v1/ns/${ns()}/file?path=a.txt`, laptop()),
    zip: call("GET", `/v1/ns/${ns()}/zip?path=`, laptop()),
  });

  /** No route touches the wrong storage, the rest of the hub works, and the status says what is wrong. */
  async function refusesAll(where: string): Promise<void> {
    for (const [route, res] of Object.entries(await routes())) expect((await fails(res, 503, "unavailable")).message, route).toContain(`in ${where}`);
    const dav = await appPassword();
    expect((await dav("PUT", "b.txt", (await piece(500)).bytes)).status).toBe(503);
    expect((await dav("GET", "a.txt")).status).toBe(503);
    expect((await dav("PROPFIND", "")).status).toBe(207);
    expect((await ok(call("GET", `/v1/ns/${ns()}/entries?path=`, laptop()))).entries.map((e: Json) => e.path)).toEqual(["a.txt"]);
    await ok(call("PUT", "/v1/mode", laptop(), { mode: "auto" }));
    // The cleanup does not run there either.
    await advance(DEFAULTS.gcIntervalHours * 3_600_000 + 1);
    await advance(60_000);
    await advance(120_000);
    expect(((await status()).warnings as Json[]).find((w) => w.code === "cleanup_failing")?.details.error).toContain(`in ${where}`);
  }

  it("is refused for a hub with its own storage, when the deploy has a bucket only", async () => {
    await save("a.txt", 5000);
    const { BLOBS } = vars;
    deploy("r2");
    vars.BLOBS = undefined;
    await refusesAll("its own storage");
    expect(await bucketKeys()).toEqual([]);
    deploy("do");
    vars.BLOBS = BLOBS;
    await readAll();
    await upload(500);
  });

  it("is refused while `Control` still runs the deploy from before, so that a way back finds every file", async () => {
    await save("a.txt", 5000);
    await controlRuns("do");
    deploy("r2");
    for (const [route, res] of Object.entries(await routes())) expect((await fails(res, 503, "unavailable")).message, route).toContain("another version");
    const dav = await appPassword();
    expect([(await dav("PUT", "b.txt", (await piece(500)).bytes)).status, (await dav("GET", "a.txt")).status]).toEqual([503, 503]);
    expect([await bucketKeys(), await meta("home")]).toEqual([[], "own"]);
    deploy("do");
    await readAll();
    await upload(500);
  });

  it("fits a hub that is not set up yet", async () => {
    const fresh = env.CONTROL.getByName("fresh");
    const home = () => runInDurableObject(fresh, (c: Control) => (c as unknown as { app: App }).app.db.getMeta("home"));
    expect(await home()).toBe("own");
    deploy("r2");
    await evictDurableObject(fresh);
    expect(await home()).toBe("bucket");
  });

  it("is refused for a hub with a bucket, also for one from before there was a record", async () => {
    await withApp((app) => (app.db.deleteMeta("home"), app.resetCaches()));
    const before = (await own.list("", null, 10)).objects;
    const { BLOBS } = vars;
    vars.BLOBS = undefined;
    deploy("r2");
    await save("a.txt", 5000);
    vars.BLOBS = BLOBS;
    deploy("do");
    await refusesAll("a bucket");
    expect((await own.list("", null, 10)).objects).toEqual(before);
    deploy("r2");
    await readAll();
  });
});

it("counts the calls of a large file in what one download may read on the Free plan", async () => {
  await spend(0);
  expect((await status()).caps).toMatchObject({ downloadMaxChunkReads: 225, zipMaxChunkReads: 900 });
  const large = await upload(4 * MIB);
  const small = await upload(1000);
  /** A file that is one stored piece again and again. */
  const repeat = async (path: string, p: Piece, n: number) => {
    const chunks = Array.from({ length: n }, () => ({ sha256: p.sha, size: p.bytes.byteLength }));
    const { contentIdOf } = await import("../../contracts/ts/src/files-service.ts");
    await ok(commit([{ op: "put", path, base: { any: true }, kind: "file", mtimeMs: hub.t, size: n * p.bytes.byteLength, chunks, crc32: "00000000", exec: false, contentId: await contentIdOf(chunks) }]));
  };
  await repeat("s/225.bin", small, 225);
  await repeat("s/226.bin", small, 226);
  await repeat("l/225.bin", large, 225);
  await repeat("l/226.bin", large, 226);
  const file = (path: string, range = "bytes=0-9") => call("GET", `/v1/ns/${ns()}/file?path=${path}`, laptop(), undefined, { Range: range });
  expect((await file("l/225.bin")).status).toBe(206);
  expect((await fails(file("l/226.bin"), 413, "too_large")).details).toMatchObject({ limitName: "downloadMaxChunkReads", limit: 225, actual: 226 });
  const zip = (path: string) => call("GET", `/v1/ns/${ns()}/zip?path=${path}`, laptop());
  // 451 small chunks are 451 calls. 451 large ones are 1,804.
  const got = await zip("s");
  expect(got.status).toBe(200);
  await got.arrayBuffer();
  expect((await fails(zip("l"), 413, "zip_too_large")).details).toMatchObject({ limitName: "zipMaxChunkReads", limit: 900, actual: 1804 });
  // While the files move, the bucket is asked for each one first.
  deploy("r2");
  expect((await fails(zip("s"), 413, "zip_too_large")).details).toMatchObject({ actual: 902 });
});

it("knows the messages of the platform", () => {
  for (const [what, quota] of [["rows read or written", "doRowsWrittenPerDay"], ["rows written", "doRowsWrittenPerDay"], ["volume of requests", "doRequestsPerDay"], ["duration", "doRowsWrittenPerDay"], ["rows read", "doRowsWrittenPerDay"]] as const) {
    expect(platformLimit(new Error(`Exceeded allowed ${what} in Durable Objects free tier.`))).toMatchObject({ code: "platform_quota_exceeded", details: { quota } });
  }
  // A new version cannot make its tables on such a day, so the object does not start: every call gets the message alone.
  const { message } = platformLimit(new Error("Exceeded allowed rows written in Durable Objects free tier."))!;
  expect(unreachable(new Error(message))).toMatchObject({ code: "platform_quota_exceeded", details: { quota: "doRowsWrittenPerDay", resetAt: expect.any(Number) } });
  // A paid account's own limit has no time at which it ends, and nobody asks again in a second.
  const capped = platformLimit(new Error("Exceeded the account's spending cap for Durable Objects"))!;
  expect([capped.code, capped.details]).toEqual(["platform_quota_exceeded", { quota: "spendingCap", retryAfterMs: DEFAULTS.uploadHoldRetryMs }]);
  for (const text of ["Exceeded the account's spending cap for Durable Objects.", capped.message]) expect(errorResponse(unreachable(new Error(text))).headers.get("Retry-After")).toBe("600");
  expect(platformLimit(new Error("database or disk is full: SQLITE_FULL"))!.code).toBe("insufficient_storage");
  expect(platformLimit(new Error("network connection lost"))).toBeNull();
  expect(blobKey("x")).toBe("blobs/x");
});
