// The cap of 9 GB (config.md §6, files-api.md §3.3, D-807): whose budget is the default, a hub that is over it on the day it
// is updated, more only with the owner's passkey, and what changes when the files leave the hub's own storage.
import { describe, expect, it } from "vitest";
import { DEFAULTS, UPLOAD_HEADER, UPLOAD_HEADER_WAIT } from "../../contracts/ts/src/index.ts";
import { capsOf } from "../src/lib/caps.ts";
import { call, device, fails, ok, stepUp, webLogin, type Json } from "./helpers/client.ts";
import { advance, but, controlRuns, deploy, hub, laptop, meta, moved, piece, readAll, restart, save, spend, status, until, useOwnHub, withApp } from "./helpers/own-hub.ts";

const BUDGET = DEFAULTS.storageBudgetBytes;
const OLD = DEFAULTS.storageBudgetOldBytes;
const KEPT = DEFAULTS.doRoomReserveBytes;
const fill = (bytes: number) => withApp((app) => app.db.setMeta("storage_bytes", bytes));
const budget = async () => (await status()).settings.storageBudgetBytes as number;
const patch = (who: Json, body: Json) => call("PATCH", "/v1/settings", { cookie: who.cookie }, body);
/** `now`: it cannot wait, so it has no header, like every upload of a device from before the cap. */
const put = async (now = false) => {
  const p = await piece(300);
  return call("PUT", `/v1/blobs/${p.sha}`, laptop(), p.bytes, now ? {} : { [UPLOAD_HEADER]: UPLOAD_HEADER_WAIT });
};
/** The hub as the version before the cap left it: all settings stored by some PATCH, and no word of what this version keeps. */
const updated = async (stored: number, storageBudgetBytes: number = OLD) => {
  await withApp((app) => {
    app.db.setMeta("settings", { ...app.settings(), storageBudgetBytes });
    for (const k of ["budget_held", "budget_set", "bucket_kind", "history_from"]) app.db.deleteMeta(k);
    app.db.setMeta("storage_bytes", stored);
  });
  await restart();
};

describe("a hub with a bucket", () => {
  useOwnHub("r2");

  it("takes the stored default of before for no choice, and more only from the owner with his passkey", async () => {
    await updated(0);
    expect(await budget()).toBe(BUDGET);
    const web = await webLogin(hub.dep.admin.token);
    await fails(patch(web, { storageBudgetBytes: BUDGET + 1 }), 403, "step_up_required");
    await fails(patch(web, { olderWork: "machines", storageBudgetBytes: BUDGET + 1 }), 403, "step_up_required");
    await fails(call("PATCH", "/v1/settings", laptop(), { storageBudgetBytes: BUDGET + 1 }), 403, "forbidden");
    await stepUp(web);
    // Another setting says nothing about this one.
    expect((await ok(patch(web, { historyRetentionDays: 40 }))).storageBudgetBytes).toBe(BUDGET);
    await restart();
    expect(await budget()).toBe(BUDGET);
    // The same number, chosen now, is a choice.
    expect((await ok(patch(web, { storageBudgetBytes: OLD }))).storageBudgetBytes).toBe(OLD);
    await restart();
    expect(await budget()).toBe(OLD);
    await fill(OLD - 1);
    await ok(put(), 201);
  });

  it("keeps any other number that was stored before", async () => {
    await updated(0, 50_000_000_000);
    expect(await budget()).toBe(50_000_000_000);
  });

  it.each([OLD, 5_000_000_000])("takes live edits after the update although it holds more than its budget (stored: %d)", async (before) => {
    await save("a.txt", 5000);
    const held = 40_000_000_000;
    await updated(held, before);
    await fails(put(), 507, "insufficient_storage");
    await fill(held + KEPT - 1);
    await ok(put(true), 201);
    await fill(held + KEPT);
    await fails(put(true), 507, "insufficient_storage");
    // The mark is of the first start, not of the last one.
    await fill(held + 3 * KEPT);
    await restart();
    await fails(put(true), 507, "insufficient_storage");
    await readAll();
    // It goes once the hub is under its budget, for good.
    await withApp((app) => app.blobsDeleted([held]));
    const limit = (await budget()) + KEPT;
    await fill(limit - 1);
    await ok(put(true), 201);
    await fill(limit);
    await fails(put(true), 507, "insufficient_storage");
  });

  it("goes by the owner's number once he sets one", async () => {
    await updated(40_000_000_000);
    const web = await webLogin(hub.dep.admin.token);
    await stepUp(web);
    await ok(patch(web, { storageBudgetBytes: 20_000_000_000 }));
    await fails(put(true), 507, "insufficient_storage");
    await fill(20_000_000_000 + KEPT - 1);
    await ok(put(true), 201);
  });

  it("marks nothing in a hub that is not over its budget", async () => {
    await updated(BUDGET);
    expect(await meta("budget_held")).toBe(0);
    await fill(BUDGET + KEPT);
    await restart();
    await fails(put(true), 507, "insufficient_storage");
  });
});

describe("a hub with storage of its own", () => {
  useOwnHub();

  it("takes `olderWork` alone without a passkey and without a warning, and cannot take it back", async () => {
    const web = await webLogin(hub.dep.admin.token);
    const news = async () => ((await status()).warnings as Json[]).filter((w) => w.details?.event === "settings_changed").length;
    const before = await news();
    expect((await status()).settings.olderWork).toBeUndefined();
    expect((await ok(patch(web, { olderWork: "machines" }))).olderWork).toBe("machines");
    expect((await ok(patch(web, { olderWork: "machines", newSessionModes: {} }))).olderWork).toBe("machines");
    expect(await news()).toBe(before);
    for (const olderWork of [null, "", "router", true]) expect((await fails(patch(web, { olderWork }), 422, "invalid_request")).details).toEqual({ field: "olderWork", reason: "enum" });
    await fails(patch(web, { olderWork: "machines", historyRetentionDays: 40 }), 403, "step_up_required");
    await fails(patch(web, {}), 403, "step_up_required");
    await fails(call("PATCH", "/v1/settings", laptop(), { olderWork: "machines" }), 403, "forbidden");
    await restart();
    expect((await status()).settings.olderWork).toBe("machines");
  });

  it("gets the bucket's budget, and no `olderWork`, in the moment in which the files may leave it", async () => {
    const web = await webLogin(hub.dep.admin.token);
    await stepUp(web);
    await ok(patch(web, { olderWork: "machines", storageBudgetBytes: 2_000_000_000 }));
    await save("a.txt", 5000);
    expect(await status()).toMatchObject({ settings: { olderWork: "machines", storageBudgetBytes: 2_000_000_000 }, storage: { kind: "do" } });
    expect((await status()).storage.own).toBeUndefined();
    deploy("r2");
    await restart();
    expect(await status()).toMatchObject({ settings: { olderWork: "machines", storageBudgetBytes: 2_000_000_000 }, storage: { kind: "do", own: true } });
    const { peer } = await device(hub.dep.laptop.token, "laptop");

    // A failure in the middle leaves the record and the settings as they were.
    await withApp((app) => {
      Object.assign(app, { settingsStore: but(app.settingsStore, { leftOwn: () => { throw new Error("cut"); } }) });
      expect(() => app.filesApart()).toThrow("cut");
    });
    expect([await meta("home"), (await meta("settings")).olderWork, (await meta("settings")).storageBudgetBytes]).toEqual(["own", "machines", 2_000_000_000]);
    await withApp((app) => void delete (app as unknown as { settingsStore: { leftOwn?: unknown } }).settingsStore.leftOwn);

    await ok(put(), 201);
    expect(await meta("home")).toBe("both");
    const told = await peer.next("settings.changed");
    expect(told.settings.storageBudgetBytes).toBe(BUDGET);
    expect(told.settings.olderWork).toBeUndefined();
    const { settings, storage } = await status();
    expect([settings.storageBudgetBytes, settings.olderWork, storage.kind, storage.own]).toEqual([BUDGET, undefined, "r2", true]);
    peer.close();
    await until(moved);
    await readAll();
    // Chosen beside the bucket, it stays.
    await ok(patch(web, { olderWork: "machines" }));
    await advance(1500);
    expect((await status()).settings.olderWork).toBe("machines");
  });

  it("says where the files are, also when an older version was put back", async () => {
    await save("a.txt", 5000);
    const { storage } = await status();
    expect([storage.kind, storage.wrongDeploy]).toEqual(["do", undefined]);
    for (const kind of ["r2", "s3"] as const) {
      await withApp((app) => (app.db.setMeta("home", "both"), app.db.setMeta("bucket_kind", kind), app.resetCaches()));
      await controlRuns("do");
      expect((await status()).storage).toMatchObject({ kind, own: true, wrongDeploy: true }); // setup then puts the newer one back
    }
    await controlRuns("r2");
    expect((await status()).storage.wrongDeploy).toBeUndefined();
  });

  it("lets a download take fewer pieces while the files move, and says so", async () => {
    await save("a.txt", 5000);
    await spend(0);
    const chunks = async () => (await status()).caps.downloadMaxChunkReads as number;
    expect(await chunks()).toBe(225);
    deploy("r2");
    await restart();
    // One look into the bucket and four calls for a piece: 180 of them are the 900 that a request may take.
    expect(await chunks()).toBe(180);
    const { peer, welcome } = await device(hub.dep.laptop.token, "laptop");
    expect(welcome.caps.downloadMaxChunkReads).toBe(180);
    const one = await piece(1000);
    await ok(call("PUT", `/v1/blobs/${one.sha}`, laptop(), one.bytes), 201);
    const { contentIdOf } = await import("../../contracts/ts/src/files-service.ts");
    const file = async (n: number) => {
      const chunks = Array.from({ length: n }, () => ({ sha256: one.sha, size: 1000 }));
      const change = { op: "put", path: `${n}.bin`, base: { any: true }, kind: "file", mtimeMs: hub.t, size: n * 1000, chunks, crc32: "00000000", exec: false, contentId: await contentIdOf(chunks) };
      await ok(call("POST", `/v1/ns/${hub.dep.space.spaceId}/commit`, laptop(), { idempotencyKey: `test-moving-${n}-0000000`, changes: [change] }));
      return call("GET", `/v1/ns/${hub.dep.space.spaceId}/file?path=${n}.bin`, laptop());
    };
    const whole = await file(180);
    expect([whole.status, (await whole.arrayBuffer()).byteLength]).toEqual([200, 180_000]);
    expect((await fails(file(181), 413, "too_large")).details).toMatchObject({ limitName: "downloadMaxChunkReads", limit: 180, actual: 181 });
    await until(moved);
    expect(await chunks()).toBe(900);
    let told: Json;
    do told = await peer.next("settings.changed");
    while (told.caps.downloadMaxChunkReads !== 900);
    peer.close();
    const caps = { LUNAFOLD_PLAN: "paid", LUNAFOLD_STORAGE: "r2" } as const;
    expect([capsOf(caps).downloadMaxChunkReads, capsOf(caps, true).downloadMaxChunkReads]).toEqual([45_000, 9000]);
  });
});
