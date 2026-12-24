import { afterEach, describe, expect, it } from "vitest";
import conflictBody from "../../../contracts/examples/common/ErrorResponse.conflict.json";
import rateLimitedBody from "../../../contracts/examples/common/ErrorResponse.rate-limited.json";
import { ApiError, describeError, isApiError } from "../src/api/errors.ts";
import { buildQuery, http, json as jsonCall, onUnauthorized, send, setFetch, setSleep } from "../src/api/http.ts";
import { filesApi, sessionsApi } from "../src/api/routes.ts";
import { downloadZip } from "../src/files/download.ts";
import { formatTime, nextFreeDay } from "../src/lib/format.ts";
import { apiError, json, type Recorded } from "./helpers/fakeRouter.ts";

// The HTTP layer (files-api.md §1–§3, auth.md §8).

function scripted(responses: Array<Response | Error | ((r: Recorded) => Response)>) {
  const calls: Recorded[] = [];
  const sleeps: number[] = [];
  setSleep(async (ms) => {
    sleeps.push(ms);
  });
  setFetch(async (input, init) => {
    const u = new URL(input, "https://router.test");
    const r: Recorded = {
      method: init.method ?? "GET",
      path: u.pathname,
      query: u.searchParams,
      headers: { ...(init.headers as Record<string, string>) },
      body: typeof init.body === "string" ? JSON.parse(init.body) : undefined,
      raw: null,
    };
    calls.push(r);
    const next = responses.shift();
    if (!next) throw new Error("no scripted response left");
    if (next instanceof Error) throw next;
    return typeof next === "function" ? next(r) : next;
  });
  return { calls, sleeps };
}

afterEach(() => onUnauthorized(null));

describe("requests", () => {
  it("adds Lunafold-Request: 1 to every non-GET and never to GET", async () => {
    const { calls } = scripted([json(200, {}), json(200, {}), json(200, {}), json(200, {}), new Response(null, { status: 204 })]);
    await http.get("/v1/status");
    await http.post("/v1/mode", {});
    await http.put("/v1/mode", { mode: "auto" });
    await http.patch("/v1/settings", {});
    await http.del("/v1/devices/dev_1");
    expect(calls.map((c) => [c.method, c.headers["Lunafold-Request"]])).toEqual([
      ["GET", undefined],
      ["POST", "1"],
      ["PUT", "1"],
      ["PATCH", "1"],
      ["DELETE", "1"],
    ]);
    expect(calls[1]!.headers["Content-Type"]).toBe("application/json");
  });

  it("sends same-origin credentials, no cache and refuses redirects", async () => {
    let seen: RequestInit | null = null;
    setFetch(async (_i, init) => {
      seen = init;
      return json(200, {});
    });
    await http.post("/v1/auth/logout", {});
    expect(seen).toMatchObject({ credentials: "same-origin", cache: "no-store", redirect: "error", method: "POST" });
  });

  it("encodes queries as UTF-8 with booleans as 0/1 and skips empty values", () => {
    expect(buildQuery({ path: "Fotos/Ünï & co.txt", recursive: true, force: false, cursor: null, limit: undefined })).toBe(
      "?path=Fotos%2F%C3%9Cn%C3%AF%20%26%20co.txt&recursive=1&force=0",
    );
    expect(buildQuery({})).toBe("");
    expect(filesApi.fileUrl("spc_1", "a b.pdf", { inline: true })).toBe("/v1/ns/spc_1/file?path=a%20b.pdf&disposition=inline");
    expect(filesApi.zipUrl("spc_1", "docs", "docs")).toBe("/v1/ns/spc_1/zip?path=docs&name=docs");
  });

  it("returns undefined for 204 and empty bodies", async () => {
    scripted([new Response(null, { status: 204 }), new Response("", { status: 200 })]);
    expect(await jsonCall("DELETE", "/v1/x")).toBeUndefined();
    expect(await jsonCall("GET", "/v1/y")).toBeUndefined();
  });

  it("keeps the same idempotency key when a prompt is retried", async () => {
    const { calls } = scripted([apiError(503, "unavailable", { retryable: true }), json(200, { promptId: "prm_1", queued: true })]);
    await sessionsApi.prompt("s1", "01m9zm4tq2c7x1v0k8s3a6dpwn", [{ type: "text", text: "hi" }]);
    expect(calls).toHaveLength(2);
    expect((calls[0]!.body as { idempotencyKey: string }).idempotencyKey).toBe("01m9zm4tq2c7x1v0k8s3a6dpwn");
    expect(calls[1]!.body).toEqual(calls[0]!.body);
  });
});

describe("errors and retries (files-api.md §3)", () => {
  it("parses the error envelope", async () => {
    scripted([json(409, conflictBody)]);
    const e = await http.post("/v1/ns/spc_1/commit", {}).catch((x: unknown) => x);
    expect(isApiError(e, "conflict")).toBe(true);
    expect((e as ApiError).status).toBe(409);
    expect((e as ApiError).details).toEqual(conflictBody.error.details);
  });

  it("retries retryable errors, honouring retryAfterMs", async () => {
    const { calls, sleeps } = scripted([json(429, rateLimitedBody), json(200, { ok: true })]);
    expect(await http.get("/v1/status")).toEqual({ ok: true });
    expect(calls).toHaveLength(2);
    expect(sleeps).toEqual([900000]);
  });

  it("does not retry non-retryable errors, nor what lasts until the next day", async () => {
    const a = scripted([apiError(409, "conflict"), json(200, {})]);
    await expect(http.get("/v1/x")).rejects.toMatchObject({ code: "conflict" });
    expect(a.calls).toHaveLength(1);
    for (const [status, code] of [[429, "upload_budget_exceeded"], [503, "platform_quota_exceeded"]] as const) {
      const b = scripted([json(status, { error: { code, message: "x", retryable: true, retryAfterMs: 36_000_000 } }), json(200, {})]);
      await expect(http.get("/v1/x")).rejects.toMatchObject({ code });
      expect([b.calls.length, b.sleeps]).toEqual([1, []]);
    }
  });

  it("does not retry non-GET calls unless asked", async () => {
    const { calls } = scripted([apiError(503, "unavailable", { retryable: true }), json(200, {})]);
    await expect(http.post("/v1/sessions/s/cancel", {})).rejects.toMatchObject({ code: "unavailable" });
    expect(calls).toHaveLength(1);
  });

  it("turns network failures into a retryable unavailable error after the retries", async () => {
    const { calls, sleeps } = scripted([new TypeError("offline"), new TypeError("offline"), new TypeError("offline")]);
    const e = (await http.get("/v1/status").catch((x: unknown) => x)) as ApiError;
    expect(calls).toHaveLength(3);
    expect(sleeps).toHaveLength(2);
    expect(e).toBeInstanceOf(ApiError);
    expect(e).toMatchObject({ status: 0, code: "unavailable", retryable: true });
    expect(describeError(e)).toMatch(/^Your hub did not answer\./);
  });

  it("does not retry an aborted request", async () => {
    const ctrl = new AbortController();
    ctrl.abort();
    const { calls } = scripted([new DOMException("Aborted", "AbortError"), json(200, {})]);
    await expect(send("GET", "/v1/x", { signal: ctrl.signal, retries: 3 })).rejects.toMatchObject({ name: "AbortError" });
    expect(calls).toHaveLength(1);
  });

  it("waits Retry-After or details.retryAfterMs when the error body has no retryAfterMs", async () => {
    const a = scripted([
      json(429, { error: { code: "rate_limited", message: "x", retryable: true } }, { "Retry-After": "3" }),
      json(429, { error: { code: "rate_limited", message: "x", retryable: true, details: { retryAfterMs: 2500 } } }, { "Retry-After": "9" }),
      json(200, { ok: true }),
    ]);
    expect(await http.get("/v1/status")).toEqual({ ok: true });
    expect(a.calls).toHaveLength(3);
    expect(a.sleeps).toEqual([3000, 2500]);
  });

  it("maps bodies that are not the contract's JSON by status and Retry-After", async () => {
    scripted([new Response("<html>bad gateway</html>", { status: 503, headers: { "Retry-After": "7" } }), new Response("nope", { status: 404 })]);
    const e = (await send("GET", "/v1/x").catch((x: unknown) => x)) as ApiError;
    expect(e).toMatchObject({ code: "unavailable", status: 503, retryable: true, retryAfterMs: 7000 });
    const e2 = (await send("GET", "/v1/y").catch((x: unknown) => x)) as ApiError;
    expect(e2).toMatchObject({ code: "not_found", status: 404 });
  });

  it("signs out only on 401 unauthorized, not on a wrong code (401 code_invalid)", async () => {
    let signedOut = 0;
    onUnauthorized(() => signedOut++);
    scripted([apiError(401, "code_invalid"), apiError(401, "unauthorized")]);
    await expect(http.post("/v1/admin-token-requests/atr_1/approve", { userCode: "ABCD-EFGH" })).rejects.toMatchObject({ code: "code_invalid" });
    expect(signedOut).toBe(0);
    await expect(http.post("/v1/mode", {})).rejects.toMatchObject({ code: "unauthorized" });
    expect(signedOut).toBe(1);
  });

  it("surfaces 413 zip_too_large before any download starts", async () => {
    scripted([apiError(413, "zip_too_large", { details: { limitName: "zipMaxEntries", limit: 10000 } })]);
    const e = await downloadZip("spc_1", "photos", "photos").catch((x: unknown) => x);
    expect(isApiError(e, "zip_too_large")).toBe(true);
    expect(describeError(e)).toBe("This folder is too large to zip (zipMaxEntries 10000).");
  });
});

describe("describeError", () => {
  it("gives owner-facing text for codes, bare error bodies and other values", () => {
    expect(describeError(new ApiError(409, { code: "queue_full", details: { limit: 20 } }))).toBe("The queue is full (20 messages).");
    expect(describeError(new ApiError(403, { code: "protected_path", details: { path: ".claude/settings.json" } }))).toContain(".claude/settings.json");
    expect(describeError({ code: "machine_busy", message: "x", retryable: true })).toBe("Sessions are working on this server.");
    expect(describeError(new ApiError(500, { code: "something_new", message: "Router says hi" }))).toBe("Router says hi");
    expect(describeError(new ApiError(500, { code: "internal", message: "unexpected router error" }))).toBe("Something went wrong at your hub. Try again in a moment.");
    expect(describeError(new Error("plain"))).toBe("plain");
    expect(describeError("text")).toBe("text");
  });

  it("says whether the hub is full or a machine's disk is, and when a used-up day goes on", () => {
    const full = (details?: Record<string, unknown>) => describeError(new ApiError(507, { code: "insufficient_storage", ...(details ? { details } : {}) }));
    for (const limitName of ["storageBudgetBytes", "doStorage"]) expect(full({ limitName })).toBe("Your hub is full, so this was not added. Your hub's page under Machines shows what helps.");
    for (const other of [full({ limitName: "machineSpaceMaxPercent" }), full()]) expect(other).toBe("The disk of that machine has no room for this.");
    const day = (details: Record<string, unknown>) => describeError(new ApiError(503, { code: "platform_quota_exceeded", details }));
    const resetAt = 1_797_465_600_000;
    expect(day({ quota: "doRowsWrittenPerDay", resetAt })).toBe(`Cloudflare's limit for today is reached. It goes on at ${formatTime(resetAt)}.`);
    expect(day({ quota: "doRequestsPerDay" })).toBe(`Cloudflare's limit for today is reached. It goes on at ${formatTime(nextFreeDay(Date.now()))}.`);
    expect(day({ quota: "spendingCap" })).toBe("The spending limit that you set at Cloudflare is reached.");
  });

  it("uses the contract's retryable flag unless the body says otherwise", () => {
    expect(new ApiError(503, { code: "unavailable" }).retryable).toBe(true);
    expect(new ApiError(409, { code: "conflict" }).retryable).toBe(false);
    expect(new ApiError(409, { code: "conflict", retryable: true }).retryable).toBe(true);
    expect(new ApiError(400, { code: "brand_new" }).retryable).toBe(false);
  });
});
