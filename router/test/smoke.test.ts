import { runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { sha256Hex } from "../../contracts/ts/src/files-service.ts";
import { capsOf } from "../src/lib/caps.ts";
import { Control } from "../src/index.ts";

describe("router entry", () => {
  it("runs Control as a SQLite-backed Durable Object", async () => {
    const stub = env.CONTROL.getByName("control");
    const rows = await runInDurableObject(stub, (instance, state) => {
      expect(instance).toBeInstanceOf(Control);
      state.storage.sql.exec("CREATE TABLE smoke (k TEXT PRIMARY KEY, v INTEGER NOT NULL)");
      state.storage.sql.exec("INSERT INTO smoke (k, v) VALUES (?, ?)", "a", 1);
      return state.storage.sql.exec<{ k: string; v: number }>("SELECT k, v FROM smoke").toArray();
    });
    expect(rows).toEqual([{ k: "a", v: 1 }]);
  });

  it("stores blobs create-only in R2 with a sha256 check", async () => {
    const bucket = env.BUCKET;
    if (bucket === undefined) throw new Error("wrangler.json must bind BUCKET");
    const bytes = new TextEncoder().encode("hello lunafold");
    const sha = await sha256Hex(bytes);
    const key = `blobs/${sha}`;
    const createOnly = { sha256: sha, onlyIf: new Headers({ "If-None-Match": "*" }) };
    const first = await bucket.put(key, bytes, createOnly);
    expect(first?.size).toBe(bytes.byteLength);
    expect(await bucket.put(key, bytes, createOnly)).toBeNull();
    await expect(bucket.put("blobs/bad", bytes, { sha256: "0".repeat(64) })).rejects.toThrow();
  });

  it("answers health without credentials and the error body on unknown routes", async () => {
    const health = await exports.default.fetch("https://router.test/v1/health");
    expect(health.status).toBe(200);
    expect(await health.json()).toEqual({ ok: true });
    expect(health.headers.get("Cache-Control")).toBe("no-store");
    expect(health.headers.get("X-Frame-Options")).toBe("DENY");
    expect(health.headers.get("Access-Control-Allow-Origin")).toBeNull();

    const missing = await exports.default.fetch("https://router.test/v1/unknown");
    expect(missing.status).toBe(404);
    expect(await missing.json()).toEqual({ error: { code: "not_found", message: "no such route", retryable: false } });

    const preflight = await exports.default.fetch("https://router.test/v1/status", { method: "OPTIONS" });
    expect(preflight.status).toBe(403);
  });

  it("bounces the share target without a service worker", async () => {
    const res = await exports.default.fetch("https://router.test/share-target", { method: "POST", body: "x".repeat(1000), redirect: "manual" });
    expect(res.status).toBe(303);
    expect(res.headers.get("Location")).toBe("/#/share?error=no_service_worker");
  });

  it("sees the wrangler.json vars, the test overrides and the test secret", () => {
    expect(env.LUNAFOLD_STORAGE).toBe("r2");
    expect(env.LUNAFOLD_PLAN).toBe("paid");
    expect(env.LUNAFOLD_MACHINE_PROVIDER).toBe("fly");
    expect(capsOf(env).webdavPutMaxBytes).toBe(100_000_000);
    expect(capsOf({ LUNAFOLD_PLAN: "paid", LUNAFOLD_WEBDAV_PUT_MAX_BYTES: "500000000" }).webdavPutMaxBytes).toBe(100_000_000);
    expect(capsOf({ LUNAFOLD_PLAN: "free" }).webdavPutMaxBytes).toBe(8_388_608);
    expect(env.LUNAFOLD_BOOTSTRAP_SHA256).toMatch(/^[0-9a-f]{64}$/);
  });
});
