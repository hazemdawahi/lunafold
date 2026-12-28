import { afterEach, describe, expect, it, vi } from "vitest";
import conflictBody from "../../../contracts/examples/common/ErrorResponse.conflict.json";
import rateLimitedBody from "../../../contracts/examples/common/ErrorResponse.rate-limited.json";
import { D } from "../src/contract.ts";
import { ApiError, describeError, isApiError } from "../src/api/errors.ts";
import { buildQuery, http, json as jsonCall, onReached, onUnauthorized, send, setFetch, setSleep } from "../src/api/http.ts";
import { filesApi, sessionsApi } from "../src/api/routes.ts";
import { downloadZip } from "../src/files/download.ts";
import { freeDayWords } from "../src/lib/format.ts";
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

  it("tries a tap once: state/sending.ts sends it again, and a Stop names its reply", async () => {
    const { calls } = scripted([apiError(503, "unavailable", { retryable: true }), json(200, { sent: true }), json(200, { sent: true })]);
    await expect(sessionsApi.prompt("s1", "01m9zm4tq2c7x1v0k8s3a6dpwn", [{ type: "text", text: "hi" }])).rejects.toMatchObject({ code: "unavailable" });
    expect(calls).toHaveLength(1);
    await sessionsApi.cancel("s1", "trn_1");
    await sessionsApi.cancel("s1");
    expect(calls.slice(1).map((c) => c.body)).toEqual([{ turnId: "trn_1" }, {}]);
  });

  it("gives up an answer that stops coming, and waits for a slow one", async () => {
    vi.useFakeTimers();
    try {
      let more!: ReadableStreamDefaultController<Uint8Array>;
      setFetch(async () => new Response(new ReadableStream<Uint8Array>({ start: (c) => void (more = c) }), { headers: { "Content-Type": "application/json" } }));
      const slow = http.get("/v1/me");
      for (const part of ['{"name":', '"caf', 'é"', "}"]) {
        await vi.advanceTimersByTimeAsync(D.webRequestTimeoutMs - 1);
        more.enqueue(new TextEncoder().encode(part));
      }
      more.close();
      expect(await slow).toEqual({ name: "café" });
      let failed: unknown = null;
      http.post("/v1/mode", {}).catch((e: unknown) => (failed = e));
      await vi.advanceTimersByTimeAsync(1);
      more.enqueue(new TextEncoder().encode("{"));
      await vi.advanceTimersByTimeAsync(D.webRequestTimeoutMs - 1);
      expect(failed).toBeNull();
      await vi.advanceTimersByTimeAsync(1);
      expect(failed).toMatchObject({ status: 0, code: "unavailable", retryable: true });
    } finally {
      vi.useRealTimers();
    }
  });

  it("gives up a request that nobody answers after webRequestTimeoutMs, and never the bytes of a file", async () => {
    vi.useFakeTimers();
    try {
      const signals: Array<AbortSignal | undefined> = [];
      setFetch((_input, init) => {
        signals.push(init.signal ?? undefined);
        return new Promise<Response>(() => undefined);
      });
      let failed: unknown = null;
      let file: unknown = null;
      http.post("/v1/mode", {}).catch((e: unknown) => (failed = e));
      send("GET", "/v1/ns/spc_1/file").catch((e: unknown) => (file = e));
      await vi.advanceTimersByTimeAsync(D.webRequestTimeoutMs - 1);
      expect(failed).toBeNull();
      await vi.advanceTimersByTimeAsync(1);
      expect(failed).toMatchObject({ status: 0, code: "unavailable", retryable: true });
      expect(signals[0]!.aborted).toBe(true);
      await vi.advanceTimersByTimeAsync(20 * D.webRequestTimeoutMs);
      expect(file).toBeNull();
    } finally {
      vi.useRealTimers();
    }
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
    const html = (status: number, headers: Record<string, string> = {}) => new Response("<html>bad gateway</html>", { status, headers });
    scripted([html(503, { "Retry-After": "7" }), html(502), html(429), html(413)]);
    const refusal = () => send("GET", "/v1/x").catch((x: unknown) => x);
    expect(await refusal()).toMatchObject({ code: "unavailable", status: 503, retryable: true, retryAfterMs: 7000 });
    expect(await refusal()).toMatchObject({ code: "internal", status: 502 });
    expect(await refusal()).toMatchObject({ code: "rate_limited", status: 429, retryable: true });
    expect(await refusal()).toMatchObject({ code: "too_large", status: 413, retryable: false });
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

  it("the sign-in page of a network signs nobody out, and is no answer of the hub's", async () => {
    let signedOut = 0;
    const reached: boolean[] = [];
    onUnauthorized(() => signedOut++);
    onReached((there) => reached.push(there));
    const page = (status: number) => new Response("<html>login</html>", { status, headers: { "Content-Type": "text/html" } });
    try {
      for (const status of [400, 401, 403, 404, 407, 451, 511, 200]) {
        scripted([page(status)]);
        await expect(http.post("/v1/mode", {})).rejects.toMatchObject({ status: 0, code: "unavailable", retryable: true });
        expect(reached.at(-1)).toBe(false);
      }
      expect(signedOut).toBe(0);
      // It may say yes to everything: a tap counts only by the field that the hub's answer to it always has.
      for (const answer of [json(200, {}), new Response(null, { status: 204 }), json(200, "ok")]) {
        scripted([answer]);
        await expect(sessionsApi.answerPermission("s1", "per_1", "allow_once")).rejects.toMatchObject({ status: 0, code: "unavailable", retryable: true });
        expect(reached.at(-1)).toBe(false);
      }
      scripted([apiError(401, "unauthorized")]);
      await expect(http.post("/v1/mode", {})).rejects.toMatchObject({ code: "unauthorized" });
      expect([signedOut, reached.at(-1)]).toEqual([1, true]);
    } finally {
      onReached(null);
    }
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
    const now = Date.now();
    const clock = vi.spyOn(Date, "now").mockReturnValue(now);
    try {
      const resetAt = now + 3_600_000;
      expect(day({ quota: "doRowsWrittenPerDay", resetAt })).toBe(`Cloudflare's limit for today is reached. It goes on ${freeDayWords(resetAt, now)}.`);
      expect(day({ quota: "doRequestsPerDay" })).toBe(`Cloudflare's limit for today is reached. It goes on ${freeDayWords(null, now)}.`);
    } finally {
      clock.mockRestore();
    }
    expect(day({ quota: "spendingCap" })).toBe("The spending limit that you set at Cloudflare is reached.");
  });

  it("uses the contract's retryable flag unless the body says otherwise", () => {
    expect(new ApiError(503, { code: "unavailable" }).retryable).toBe(true);
    expect(new ApiError(409, { code: "conflict" }).retryable).toBe(false);
    expect(new ApiError(409, { code: "conflict", retryable: true }).retryable).toBe(true);
    expect(new ApiError(400, { code: "brand_new" }).retryable).toBe(false);
  });
});
