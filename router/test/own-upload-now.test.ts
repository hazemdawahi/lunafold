// Who may upload up to where (files-api.md §3.3, D-805, D-807): each limit one byte before and after it, for every kind of
// caller, on the hub's own storage, beside a bucket and in a bucket alone.
import { exports } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { DEFAULTS, UPLOAD_HEADER, UPLOAD_HEADER_WAIT } from "../../contracts/ts/src/index.ts";
import { nextUtcMidnight } from "../src/lib/clock.ts";
import { call, fails, ok, webLogin, type Who } from "./helpers/client.ts";
import { change, deploy, hub, laptop, moved, nextKey, piece, restart, save, spend, status, until, upload, useOwnHub, vars, withApp, type Piece } from "./helpers/own-hub.ts";

useOwnHub();
const BUDGET = DEFAULTS.storageBudgetBytes;
const ROOM = DEFAULTS.doRoomBytes;
const KEPT = DEFAULTS.doRoomReserveBytes;
const WAIT = { [UPLOAD_HEADER]: UPLOAD_HEADER_WAIT };
const fill = (bytes: number) => withApp((app) => app.db.setMeta("storage_bytes", bytes));

type Send = (p: Piece) => Promise<Response>;
const single = (who: Who, headers: Record<string, string> = {}): Send => (p) => call("PUT", `/v1/blobs/${p.sha}`, who, p.bytes, headers);
const batch = (who: Who, headers: Record<string, string> = {}): Send => async (p) => {
  const manifest = new TextEncoder().encode(JSON.stringify({ items: [{ sha256: p.sha, size: p.bytes.byteLength }] }));
  const head = new Uint8Array(4);
  new DataView(head.buffer).setUint32(0, manifest.byteLength, false);
  const body = new Uint8Array(await new Blob([head, manifest, p.bytes as Uint8Array<ArrayBuffer>]).arrayBuffer());
  return call("POST", "/v1/blobs/batch", who, body, { "Content-Type": "application/vnd.lunafold.blob-batch", ...headers });
};

/** The three ways in which a hub can keep its files. */
const STORES = ["own", "both", "bucket"] as const;
type Store = (typeof STORES)[number];
async function becomes(store: Store): Promise<void> {
  if (store === "own") return;
  deploy("r2");
  await restart();
  await until(moved);
  if (store === "both") return;
  vars.BLOBS = undefined;
  await restart();
}

const server = async (): Promise<Who> => ({ token: (await ok(call("POST", "/v1/devices", { token: hub.dep.admin.token }, { kind: "machine", name: "gpu-box" }), 201)).token });

type Caller = "wait" | "now" | "page";
async function callers(): Promise<[string, Caller, Send][]> {
  const web = { cookie: (await webLogin(hub.dep.admin.token)).cookie };
  const gpu = await server();
  const { password } = await ok(call("POST", "/v1/app-passwords", { token: hub.dep.admin.token }, { name: "Finder", spaces: null }), 201);
  const dav = (headers: Record<string, string>): Send => (p) =>
    exports.default.fetch(new Request(`https://router.test/dav/${hub.dep.space.davName}/${p.sha}.bin`, { method: "PUT", body: p.bytes as Uint8Array<ArrayBuffer>, headers: { Authorization: `Basic ${btoa(`luna:${password}`)}`, ...headers } }));
  return [
    ["a computer that can wait", "wait", single(laptop(), WAIT)],
    ["a computer's batch that can wait", "wait", batch(laptop(), WAIT)],
    ["a server that can wait", "wait", single(gpu, WAIT)],
    // Without the header, as from every version before it: such a device goes on beside a newer hub.
    ["a computer", "now", single(laptop())],
    ["a computer's batch", "now", batch(laptop())],
    ["a computer with another word in the header", "now", single(laptop(), { [UPLOAD_HEADER]: "soon" })],
    ["a server", "now", single(gpu)],
    ["the page", "page", single(web)],
    ["the page with the header", "page", single(web, WAIT)],
    ["a file app", "page", dav({})],
    ["a file app with the header", "page", dav(WAIT)],
  ];
}

const LIMITS: Record<Store, Record<Caller, number>> = {
  own: { wait: ROOM - KEPT, now: ROOM, page: ROOM },
  both: { wait: BUDGET, now: BUDGET + KEPT, page: BUDGET },
  bucket: { wait: BUDGET, now: BUDGET + KEPT, page: BUDGET },
};

describe.each(STORES)("with its files in: %s", (store) => {
  it("takes an upload one byte below its caller's limit, and none at it", async () => {
    const all = await callers();
    await becomes(store);
    for (const [name, caller, send] of all) {
      // A file app's PUT is an upload and its commit, which finds the bytes of the upload stored.
      const limit = LIMITS[store][caller] - (name.includes("file app") ? 300 : 0);
      await fill(limit - 1);
      expect((await send(await piece(300))).status, name).toBeLessThan(300);
      await fill(limit);
      const res = await send(await piece(300));
      expect(res.status, name).toBe(507);
      if (!name.includes("file app")) expect((await fails(res, 507, "insufficient_storage")).details, name).toEqual({ limitName: "storageBudgetBytes" });
    }
  });

  it("counts two uploads at the same moment, and one blob once", async () => {
    await becomes(store);
    const limit = LIMITS[store].wait;
    await fill(limit - 1);
    const [a, b] = [await piece(300), await piece(400)];
    // What is refused is the next upload after the limit: these two are both under way before one is stored, or one of them is that.
    const both = await Promise.all([single(laptop(), WAIT)(a), single(laptop(), WAIT)(b)]);
    const taken = both.filter((r) => r.status === 201).length;
    expect(taken).toBeGreaterThan(0);
    expect(both.every((r) => r.status === 201 || r.status === 507)).toBe(true);
    await fails(single(laptop(), WAIT)(await piece(300)), 507, "insufficient_storage");
    await fill(1000);
    const c = await piece(500);
    await Promise.all([single(laptop(), WAIT)(c), single(laptop())(c)]);
    expect(await withApp((app) => app.storageBytes())).toBe(1500);
  });

  it("never refuses a device the commit of what is stored, however full it is", async () => {
    const [before] = await save("a.txt", 5000);
    const [mine, theirs] = [await upload(700), await upload(800)];
    const gpu = await server();
    await becomes(store);
    await fill(20_000_000_000);
    const send = async (who: Who, path: string, p: Piece) => call("POST", `/v1/ns/${hub.dep.space.spaceId}/commit`, who, { idempotencyKey: nextKey(), changes: [await change(path, [p])] });
    await ok(send(laptop(), "mine.txt", mine));
    await ok(send(gpu, "theirs.txt", theirs));
    const web = { cookie: (await webLogin(hub.dep.admin.token)).cookie };
    expect((await fails(send(web, "web.txt", before!), 507, "insufficient_storage")).details).toEqual({ limitName: "storageBudgetBytes" });
  });

  it("tells a device how much room is left for what can wait and for what cannot, and nobody else", async () => {
    const web = { cookie: (await webLogin(hub.dep.admin.token)).cookie };
    await becomes(store);
    const absent = "f".repeat(64);
    const ask = (who: Who, headers = {}) => ok(call("POST", "/v1/blobs/missing", who, { sha256s: [absent] }, headers));
    const { wait, now, page } = LIMITS[store];
    // Big files stay under half of the budget, whoever stored the rest.
    const big = (stored: number) => Math.max(0, page / 2 - stored);
    for (const [stored, room, roomNow] of [[0, wait, now], [page / 2 - 1, wait - page / 2 + 1, now - page / 2 + 1], [wait - 1, 1, KEPT + 1], [wait, 0, KEPT], [now - 1, 0, 1], [now, 0, 0], [now + 5, 0, 0]] as const) {
      await fill(stored);
      expect(await ask(laptop())).toEqual({ missing: [absent], room, roomNow, roomBig: big(stored) });
      expect(await ask(laptop(), WAIT)).toEqual({ missing: [absent], room, roomNow, roomBig: big(stored) });
      // Full is a hub that takes nothing more from a device.
      expect((await status()).storage.full).toBe(roomNow === 0 ? true : undefined);
    }
    expect(await ask(web)).toEqual({ missing: [absent] });
  });

  it("asks again before each further piece of a file app's file", async () => {
    const all = await callers();
    await becomes(store);
    const [, , send] = all.find(([name]) => name === "a file app")!;
    const limit = LIMITS[store].page;
    const large = await piece(2 * DEFAULTS.workerChunkBytes + 300);
    await fill(limit - 1);
    expect((await send(large)).status).toBe(507);
    // Its first piece was under way when the room ended, and nothing after it is stored.
    expect(await withApp((app) => app.storageBytes())).toBe(limit - 1 + DEFAULTS.workerChunkBytes);
    await fill(0);
    expect((await send(large)).status).toBeLessThan(300);
    expect(await withApp((app) => app.storageBytes())).toBeGreaterThanOrEqual(DEFAULTS.workerChunkBytes + 300);
  });
});

it("knows the bucket's room from the first request after the deploy, before a file moved", async () => {
  await fill(ROOM);
  await fails(single(laptop())(await piece(300)), 507, "insufficient_storage");
  deploy("r2");
  await restart();
  expect((await ok(call("POST", "/v1/blobs/missing", laptop(), { sha256s: ["f".repeat(64)] }))).room).toBe(BUDGET - ROOM);
  await ok(single(laptop(), WAIT)(await piece(300)), 201);
});

it("keeps the last part of the free day for what cannot wait", async () => {
  const all = await callers();
  const share: Record<Caller, number> = { wait: DEFAULTS.doWaitReservePercent, now: DEFAULTS.doNowReservePercent, page: DEFAULTS.doRowsReservePercent };
  for (const [name, caller, send] of all) {
    for (const what of ["used", "requests"] as const) {
      await spend(100 - share[caller] - 0.5, what);
      expect((await send(await piece(300))).status, `${name}, ${what}`).toBeLessThan(300);
      await spend(100 - share[caller], what);
      const res = await send(await piece(300));
      expect(res.status, `${name}, ${what}`).toBe(503);
      if (!name.includes("file app")) {
        const quota = what === "used" ? "doRowsWrittenPerDay" : "doRequestsPerDay";
        expect((await fails(res, 503, "platform_quota_exceeded")).details).toMatchObject({ quota, resetAt: nextUtcMidnight(hub.t) });
      }
      await spend(0, what);
    }
  }
});

it("has no such part of the day where the contents are in a bucket", async () => {
  await becomes("both");
  await spend(96);
  await ok(single(laptop(), WAIT)(await piece(300)), 201);
  vars.BLOBS = undefined;
  await restart();
  await spend(96);
  await ok(single(laptop(), WAIT)(await piece(300)), 201);
});
