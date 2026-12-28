import { describe, expect, it } from "vitest";
import { DEFAULTS, TOKEN_PREFIXES } from "../../src/contract.ts";
import { ApiError, SetupError } from "../../src/errors.ts";
import { CF, cloudflareApi } from "../../src/io/cloudflare-api.ts";
import { flyProvider } from "../../src/io/fly.ts";
import { routerClient } from "../../src/io/router-client.ts";

interface Call {
  method: string;
  url: string;
  headers: Record<string, string>;
  body: unknown;
}
type Reply = { status?: number; json?: unknown; text?: string; headers?: Record<string, string> } | Error;

function fakeFetch(handler: (c: Call) => Reply) {
  const calls: Call[] = [];
  const fetchFn = async (url: string, init: RequestInit): Promise<Response> => {
    const c: Call = {
      method: init.method ?? "GET",
      url,
      headers: { ...(init.headers as Record<string, string>) },
      body: init.body === undefined ? undefined : JSON.parse(String(init.body)),
    };
    calls.push(c);
    const r = handler(c);
    if (r instanceof Error) throw r;
    const text = r.text ?? (r.json === undefined ? "" : JSON.stringify(r.json));
    return new Response(text === "" ? null : text, { status: r.status ?? 200, headers: r.headers ?? {} });
  };
  return { fetchFn, calls };
}

const ok = (result: unknown): Reply => ({ json: { success: true, errors: [], result } });
const cfErr = (status: number, code: number, message = "nope"): Reply => ({
  status,
  json: { success: false, errors: [{ code, message }], result: null },
});
const ACCT = "0123456789abcdef0123456789abcdef";
const CF_TOKEN = "cf-test-token-not-real";

describe("Cloudflare API client", () => {
  it("sends the token as Bearer and unwraps the result envelope", async () => {
    const f = fakeFetch(() => ok({ subdomain: "owner" }));
    expect(await cloudflareApi(f.fetchFn, CF_TOKEN).getWorkersSubdomain(ACCT)).toBe("owner");
    expect(f.calls[0]).toMatchObject({
      method: "GET",
      url: `https://api.cloudflare.com/client/v4/accounts/${ACCT}/workers/subdomain`,
      headers: { authorization: `Bearer ${CF_TOKEN}` },
    });
  });

  it("maps the error codes setup switches on", async () => {
    const replies = new Map<string, Reply>([
      ["/workers/subdomain", cfErr(404, 10007)],
      ["/workers/subdomains/free", cfErr(400, 10032)],
      ["/workers/subdomains/taken", cfErr(409, 10031)],
      ["/workers/services/gone", cfErr(404, 10090)],
      // An upload that was cut: the service is there, and its script has no version.
      ["/workers/scripts/cut/settings", cfErr(404, 10222)],
      ["/workers/scripts/odd/settings", cfErr(404, 10007)],
      ["/workers/scripts/busy/settings", cfErr(503, 10013)],
      ["/workers/scripts/out/settings", cfErr(401, 10000)],
      ["/r2/buckets", cfErr(409, 10073)],
      ["/r2/buckets/missing", cfErr(404, 10006)],
    ]);
    const f = fakeFetch((c) => replies.get(c.url.replace(`https://api.cloudflare.com/client/v4/accounts/${ACCT}`, "")) ?? ok({}));
    const api = cloudflareApi(f.fetchFn, CF_TOKEN);
    expect(await api.getWorkersSubdomain(ACCT)).toBeNull();
    expect(await api.subdomainAvailable(ACCT, "free")).toBe(true);
    expect(await api.subdomainAvailable(ACCT, "taken")).toBe(false);
    expect(await api.workerExists(ACCT, "gone")).toBe(false);
    expect(await api.workerExists(ACCT, "hub")).toBe(true);
    expect(await api.workerExists(ACCT, "cut")).toBe(false);
    // Only that one answer says that a name is empty.
    expect(await api.workerExists(ACCT, "odd")).toBe(true);
    await expect(api.workerExists(ACCT, "busy")).rejects.toMatchObject({ status: 503, retryable: true });
    await expect(api.workerExists(ACCT, "out")).rejects.toMatchObject({ status: 401 });
    expect(await api.createBucket(ACCT, "lunafold-abc123")).toBe("exists");
    expect(f.calls.at(-1)?.body).toEqual({ name: "lunafold-abc123" });
    expect(await api.getBucket(ACCT, "missing")).toBeNull();
  });

  it("lists the account's buckets; an account without R2 is an error with its code", async () => {
    const replies = [ok({ buckets: [{ name: "one", creation_date: "2026-12-01" }, { name: "two" }, {}] }), ok({ buckets: [] }), ok({}), cfErr(403, 10042)];
    const f = fakeFetch(() => replies.shift() as Reply);
    const api = cloudflareApi(f.fetchFn, CF_TOKEN);
    expect(await api.listBuckets(ACCT)).toEqual([{ name: "one" }, { name: "two" }]);
    expect(f.calls[0]).toMatchObject({ method: "GET", url: `https://api.cloudflare.com/client/v4/accounts/${ACCT}/r2/buckets` });
    expect(await api.listBuckets(ACCT)).toEqual([]);
    expect(await api.listBuckets(ACCT)).toEqual([]);
    await expect(api.listBuckets(ACCT)).rejects.toMatchObject({ code: CF.r2NotEntitled, retryable: false });
  });

  it("reads a hub's storage from its settings: its word, its bucket, and whether it has its own storage", async () => {
    const text = (name: string, value: string) => ({ type: "plain_text", name, text: value });
    const origin = text("LUNAFOLD_ORIGIN", "https://hub.owner.workers.dev");
    const blobs = { type: "durable_object_namespace", name: "BLOBS", class_name: "Blobs" };
    const bucket = { type: "r2_bucket", name: "BUCKET", bucket_name: "lunafold-abc123" };
    const replies: Record<string, Reply> = {
      r2: ok({ bindings: [origin, text("LUNAFOLD_STORAGE", "r2"), { type: "r2_bucket", name: "LOGS", bucket_name: "logs" }, bucket] }),
      s3: ok({ bindings: [origin, text("LUNAFOLD_STORAGE", "s3"), text("S3_BUCKET", "lunafold-def456")] }),
      do: ok({ bindings: [origin, text("LUNAFOLD_STORAGE", "do"), blobs] }),
      both: ok({ bindings: [origin, text("LUNAFOLD_STORAGE", "r2"), bucket, blobs] }),
      // From before the variable.
      old: ok({ bindings: [origin, bucket] }),
      "old-s3": ok({ bindings: [origin, text("S3_BUCKET", "lunafold-def456")] }),
      nameless: ok({ bindings: [origin, text("LUNAFOLD_STORAGE", "r2"), { type: "r2_bucket", name: "BUCKET" }, text("BLOBS", "x")] }),
      later: ok({ bindings: [origin, text("LUNAFOLD_STORAGE", "tape"), bucket] }),
      other: ok({ bindings: [text("BUCKET", "x"), { type: "secret_text", name: "S3_BUCKET" }] }),
      // Not a hub.
      foreign: ok({ bindings: [text("LUNAFOLD_STORAGE", "r2"), bucket] }),
      empty: ok({}),
      gone: cfErr(404, 10007),
      "no-route": cfErr(400, 7003),
      denied: cfErr(403, 10000),
      down: { status: 503, json: {} },
    };
    const path = `https://api.cloudflare.com/client/v4/accounts/${ACCT}/workers/scripts/`;
    const f = fakeFetch((c) => replies[c.url.replace(path, "").replace(/\/settings$/, "")] ?? ok({}));
    const storageOf = (worker: string) => cloudflareApi(f.fetchFn, CF_TOKEN).workerStorage(ACCT, worker);
    expect(await storageOf("r2")).toEqual({ kind: "r2", bucket: "lunafold-abc123", own: false });
    expect(f.calls[0]).toMatchObject({ method: "GET", url: `${path}r2/settings` });
    expect(await storageOf("s3")).toEqual({ kind: "s3", bucket: "lunafold-def456", own: false });
    expect(await storageOf("do")).toEqual({ kind: "do", bucket: null, own: true });
    expect(await storageOf("both")).toEqual({ kind: "r2", bucket: "lunafold-abc123", own: true });
    expect(await storageOf("old")).toEqual({ kind: "r2", bucket: "lunafold-abc123", own: false });
    expect(await storageOf("old-s3")).toEqual({ kind: "s3", bucket: "lunafold-def456", own: false });
    expect(await storageOf("nameless")).toEqual({ kind: "r2", bucket: null, own: false });
    for (const silent of ["later", "other", "foreign", "empty", "gone", "no-route"]) expect(await storageOf(silent), silent).toBeNull();
    await expect(storageOf("denied")).rejects.toMatchObject({ status: 403 });
    await expect(storageOf("down")).rejects.toMatchObject({ status: 503, retryable: true });
  });

  it("reads a Worker's variables and its other bindings, and tells no such Worker from a refusal", async () => {
    const path = `https://api.cloudflare.com/client/v4/accounts/${ACCT}/workers/scripts/`;
    const replies: Record<string, Reply> = {
      hub: ok({
        bindings: [
          { type: "plain_text", name: "LUNAFOLD_ORIGIN", text: "https://hub.owner.workers.dev" },
          { type: "secret_text", name: "SIGNING_KEY" },
          { type: "r2_bucket", name: "BUCKET", bucket_name: "lunafold-abc123" },
          { type: "durable_object_namespace", name: "SPACE", class_name: "Space" },
          { name: "NO_TYPE" },
          { type: "plain_text" },
        ],
      }),
      empty: ok({}),
      gone: cfErr(404, 10007),
      denied: cfErr(403, 10000),
      out: cfErr(401, 10000),
      down: { status: 502, json: {} },
    };
    const f = fakeFetch((c) => replies[c.url.replace(path, "").replace(/\/settings$/, "")] ?? ok({}));
    const settings = (worker: string) => cloudflareApi(f.fetchFn, CF_TOKEN).workerSettings(ACCT, worker);
    expect(await settings("hub")).toEqual({
      vars: { LUNAFOLD_ORIGIN: "https://hub.owner.workers.dev" },
      bindings: [
        { name: "SIGNING_KEY", type: "secret_text" },
        { name: "BUCKET", type: "r2_bucket", bucket: "lunafold-abc123" },
        { name: "SPACE", type: "durable_object_namespace" },
      ],
    });
    expect(await settings("empty")).toEqual({ vars: {}, bindings: [] });
    expect(await settings("gone")).toBeNull();
    // "I may not ask" is never read as "there is none".
    for (const [worker, status] of [["denied", 403], ["out", 401], ["down", 502]] as const) await expect(settings(worker)).rejects.toMatchObject({ status });
  });

  it("lists every Worker of an account, the oldest first, 100 on a page", async () => {
    const all = Array.from({ length: 205 }, (_, i) => ({ name: `worker-${i}`, created_on: new Date(1_700_000_000_000 + i * 1000).toISOString() }));
    const pageOf = (c: Call) => {
      const q = new URL(c.url).searchParams;
      const [page, size] = [Number(q.get("page")), Number(q.get("per_page"))];
      return { page, size, workers: all.slice((page - 1) * size, page * size) };
    };
    for (const withInfo of [true, false]) {
      const f = fakeFetch((c) => {
        const { size, workers } = pageOf(c);
        return { json: { success: true, errors: [], result: workers, ...(withInfo ? { result_info: { total_pages: Math.ceil(all.length / size) } } : {}) } };
      });
      const listed = await cloudflareApi(f.fetchFn, CF_TOKEN).listWorkers(ACCT);
      expect(listed).toEqual(all.map((w) => ({ name: w.name, createdAt: Date.parse(w.created_on) })));
      expect(f.calls.map((c) => c.url)).toEqual(
        [1, 2, 3].map((page) => `https://api.cloudflare.com/client/v4/accounts/${ACCT}/workers/workers?order_by=created_on&order=asc&per_page=100&page=${page}`),
      );
    }
    // An account without a Worker takes one call, and a time that is no time is none.
    const empty = fakeFetch(() => ok([]));
    expect(await cloudflareApi(empty.fetchFn, CF_TOKEN).listWorkers(ACCT)).toEqual([]);
    expect(empty.calls).toHaveLength(1);
    const odd = fakeFetch(() => ok([{ name: "a", created_on: "soon" }, { created_on: "2026-01-01T00:00:00Z" }, { name: "b" }]));
    expect(await cloudflareApi(odd.fetchFn, CF_TOKEN).listWorkers(ACCT)).toEqual([{ name: "a", createdAt: null }, { name: "b", createdAt: null }]);
    await expect(cloudflareApi(fakeFetch(() => cfErr(403, 10000)).fetchFn, CF_TOKEN).listWorkers(ACCT)).rejects.toMatchObject({ status: 403, code: "10000" });
  });

  it("an error keeps Cloudflare's own words, so setup can tell an email that is not confirmed yet", async () => {
    const f = fakeFetch(() => cfErr(403, 10034, "workers.api.error.email_verification_required"));
    const e = await cloudflareApi(f.fetchFn, CF_TOKEN).createWorkersSubdomain(ACCT, "owner").catch((x: unknown) => x);
    expect(e).toBeInstanceOf(ApiError);
    expect((e as ApiError).message).toContain("workers.api.error.email_verification_required");
    expect((e as ApiError).message).not.toContain(CF_TOKEN);
  });

  it("R2 not enabled surfaces as code 10042; 429 and 5xx are retryable with Retry-After", async () => {
    const f = fakeFetch((c) =>
      c.method === "POST" ? cfErr(403, 10042, "Please enable R2") : { status: 429, json: {}, headers: { "retry-after": "3" } },
    );
    const api = cloudflareApi(f.fetchFn, CF_TOKEN);
    await expect(api.createBucket(ACCT, "b")).rejects.toMatchObject({ code: "10042", status: 403, retryable: false });
    await expect(api.getBucket(ACCT, "b")).rejects.toMatchObject({ status: 429, retryable: true, retryAfterMs: 3000 });
    const down = fakeFetch(() => ({ status: 502, text: "<html>bad gateway</html>" }));
    await expect(cloudflareApi(down.fetchFn, CF_TOKEN).getBucket(ACCT, "b")).rejects.toMatchObject({ status: 502, code: null, retryable: true });
    const net = fakeFetch(() => new TypeError("fetch failed"));
    const e = await cloudflareApi(net.fetchFn, CF_TOKEN).getBucket(ACCT, "b").catch((x: unknown) => x);
    expect(e).toBeInstanceOf(ApiError);
    expect(e).toMatchObject({ status: 0, retryable: true });
  });

  it("finds the zone by walking up the host's labels within the account", async () => {
    const f = fakeFetch((c) => {
      const name = new URL(c.url).searchParams.get("name");
      return ok(name === "example.com" ? [{ id: "zone1", name: "example.com" }] : []);
    });
    const api = cloudflareApi(f.fetchFn, CF_TOKEN);
    expect(await api.findZone(ACCT, "Files.Sub.Example.com")).toEqual({ id: "zone1", name: "example.com" });
    expect(f.calls.map((c) => new URL(c.url).searchParams.get("name"))).toEqual(["files.sub.example.com", "sub.example.com", "example.com"]);
    expect(new URL(f.calls[0]?.url ?? "").searchParams.get("account.id")).toBe(ACCT);
    const none = fakeFetch(() => ok([]));
    expect(await cloudflareApi(none.fetchFn, CF_TOKEN).findZone(ACCT, "a.b.c")).toBeNull();
  });

  it("R2 public access and Always Use HTTPS endpoints", async () => {
    const f = fakeFetch((c) => {
      if (c.url.endsWith("/domains/managed") && c.method === "GET") return ok({ enabled: true, domain: "pub-x.r2.dev" });
      if (c.url.endsWith("/domains/custom")) return ok({ domains: [{ domain: "cdn.example.com" }] });
      if (c.url.endsWith("/always_use_https") && c.method === "GET") return ok({ id: "always_use_https", value: "off" });
      return ok({});
    });
    const api = cloudflareApi(f.fetchFn, CF_TOKEN);
    expect(await api.getManagedDomain(ACCT, "b")).toEqual({ enabled: true, domain: "pub-x.r2.dev" });
    await api.setManagedDomain(ACCT, "b", false);
    expect(f.calls.at(-1)).toMatchObject({ method: "PUT", body: { enabled: false } });
    expect(await api.listBucketCustomDomains(ACCT, "b")).toEqual(["cdn.example.com"]);
    expect(await api.getAlwaysUseHttps("zone1")).toBe(false);
    await api.setAlwaysUseHttps("zone1");
    expect(f.calls.at(-1)).toMatchObject({
      method: "PATCH",
      url: "https://api.cloudflare.com/client/v4/zones/zone1/settings/always_use_https",
      body: { value: "on" },
    });
  });
});

describe("Fly through providers/ FlyProvider (io/fly.ts)", () => {
  it("builds the provider with the org token, app, machine and fetch, with its setup members", async () => {
    const image = `ghcr.io/hazemdawahi/lunafold-machine:1.2.3@sha256:${"d".repeat(64)}`;
    const seen: { url: string; auth: string | null }[] = [];
    const fetchFn = (async (input: string | URL | Request, init?: RequestInit) => {
      seen.push({ url: String(input), auth: new Headers(init?.headers).get("authorization") });
      const machines = [{ id: "m1", name: "lunafold-runner", state: "stopped", region: "fra", config: { image, mounts: [{ volume: "vol_1", path: "/data" }] } }];
      return new Response(JSON.stringify(machines), { status: 200, headers: { "content-type": "application/json" } });
    }) as typeof fetch;
    const fly = flyProvider({ token: "FlyV1 fm2_test_not_real", plan: "free", app: "lunafold-abc123", machineId: "m1" }, fetchFn);
    expect(await fly.findMachine()).toEqual({ machineId: "m1", region: "fra", image, volumeId: "vol_1", state: "stopped" });
    expect(seen).toHaveLength(1);
    expect(seen[0]?.url).toMatch(/^https:\/\/api\.machines\.dev\/v1\/apps\/lunafold-abc123\/machines(\?|$)/);
    expect(seen[0]?.auth).toBe("FlyV1 fm2_test_not_real");
    for (const m of ["orgs", "regions", "findApps", "createApp", "createVolume", "deleteVolume", "createMachine", "updateImage", "setSecrets", "updateForSecrets", "mintDeployToken", "destroy"] as const) {
      expect(typeof fly[m]).toBe("function");
    }
  });
});

describe("router client", () => {
  const UA = "lunafold/1.2.3 (darwin; arm64; laptop)";
  const device = (prefix: string, id: string) => ({ device: { deviceId: id, name: "x" }, token: `${prefix}abc` });
  const bootstrapAnswer = {
    deploymentId: "dep_01j00000000000000000000001",
    admin: { token: `${TOKEN_PREFIXES.admin}secret` },
    space: { spaceId: "spc_01j00000000000000000000003", name: "notes" },
    laptop: device(TOKEN_PREFIXES.device, "dev_01j00000000000000000000002"),
    machine: { enrollmentCode: `${TOKEN_PREFIXES.enrollmentCode}code`, expiresAt: 1 },
  };

  it("bootstrap sends the bootstrap token and User-Agent and checks the answer", async () => {
    const f = fakeFetch(() => ({ json: bootstrapAnswer }));
    const r = await routerClient(f.fetchFn, "https://r.example.com", UA).bootstrap("lfb_test", {} as never);
    expect(r.deploymentId).toBe(bootstrapAnswer.deploymentId);
    expect(f.calls[0]).toMatchObject({
      method: "POST",
      url: "https://r.example.com/v1/bootstrap",
      headers: { authorization: "Bearer lfb_test", "user-agent": UA },
    });
    for (const bad of [
      { ...bootstrapAnswer, admin: { token: "wrong" } },
      { ...bootstrapAnswer, laptop: { device: {}, token: "lfd_x" } },
      { ...bootstrapAnswer, machine: { enrollmentCode: "x" } },
      { ...bootstrapAnswer, machine: { device: { deviceId: "d" }, token: "nope" } },
    ]) {
      const g = fakeFetch(() => ({ json: bad }));
      await expect(routerClient(g.fetchFn, "https://r.example.com", UA).bootstrap("t", {} as never)).rejects.toMatchObject({
        code: "invalid_response",
      });
    }
  });

  it("maps the error body and its retry hints", async () => {
    const f = fakeFetch((c) =>
      c.url.endsWith("/v1/bootstrap")
        ? { status: 409, json: { error: { code: "already_bootstrapped", message: "done", retryable: false } } }
        : { status: 503, json: { error: { code: "unavailable", message: "busy", retryable: true, retryAfterMs: 1500 } } },
    );
    const r = routerClient(f.fetchFn, "https://r.example.com", UA);
    await expect(r.bootstrap("t", {} as never)).rejects.toMatchObject({ status: 409, code: "already_bootstrapped", retryable: false });
    await expect(r.listPasskeys("lfa_x")).rejects.toMatchObject({ status: 503, retryable: true, retryAfterMs: 1500 });
  });

  it("health version, device list and machine token rotation go with the admin token and are shape-checked", async () => {
    const f = fakeFetch((c) => {
      if (c.url.endsWith("/v1/health")) return { json: { ok: true, version: "1.2.3", durableObject: "ok" } };
      if (c.url.endsWith("/v1/devices")) return { json: { devices: [{ deviceId: "dev_1", kind: "machine", revokedAt: null }] } };
      return { json: { token: `${TOKEN_PREFIXES.device}rotated` } };
    });
    const r = routerClient(f.fetchFn, "https://r", UA);
    expect(await r.version("lfa_x")).toBe("1.2.3");
    expect(f.calls.at(-1)).toMatchObject({ method: "GET", url: "https://r/v1/health", headers: { authorization: "Bearer lfa_x" } });
    expect(await r.listDevices("lfa_x")).toEqual([{ deviceId: "dev_1", kind: "machine", revokedAt: null }]);
    expect(await r.rotateDeviceToken("lfa_x", "dev_1")).toBe(`${TOKEN_PREFIXES.device}rotated`);
    expect(f.calls.at(-1)).toMatchObject({ method: "POST", url: "https://r/v1/devices/dev_1/rotate-token", headers: { authorization: "Bearer lfa_x" } });
    const bad = routerClient(fakeFetch(() => ({ json: { token: "nope", devices: "x" } })).fetchFn, "https://r", UA);
    await expect(bad.rotateDeviceToken("lfa_x", "dev_1")).rejects.toMatchObject({ code: "invalid_response" });
    await expect(bad.listDevices("lfa_x")).rejects.toMatchObject({ code: "invalid_response" });
    expect(await bad.version("lfa_x")).toBeNull();
  });

  it("the machine as the router sees it goes with the admin token and is shape-checked (D-339)", async () => {
    const f = fakeFetch(() => ({ json: { provider: "own", state: "offline", deviceId: "dev_1", alwaysOn: true } }));
    expect(await routerClient(f.fetchFn, "https://r", UA).machine("lfa_x")).toMatchObject({ provider: "own", state: "offline" });
    expect(f.calls.at(-1)).toMatchObject({ method: "GET", url: "https://r/v1/machine", headers: { authorization: "Bearer lfa_x" } });
    const bad = routerClient(fakeFetch(() => ({ json: { state: 3 } })).fetchFn, "https://r", UA);
    await expect(bad.machine("lfa_x")).rejects.toMatchObject({ code: "invalid_response" });
  });

  it("health is false on any failure", async () => {
    expect(await routerClient(fakeFetch(() => ({ json: { ok: true } })).fetchFn, "https://r", UA).health()).toBe(true);
    expect(await routerClient(fakeFetch(() => new TypeError("dns")).fetchFn, "https://r", UA).health()).toBe(false);
    expect(await routerClient(fakeFetch(() => ({ status: 404, text: "" })).fetchFn, "https://r", UA).health()).toBe(false);
    const says = (code: string) => fakeFetch(() => ({ status: 503, json: { error: { code, message: "no", retryable: true, details: { resetAt: 5 } } } })).fetchFn;
    expect(await routerClient(says("internal"), "https://r", UA).health()).toBe(false);
    // But a used-up day is not the hub's silence.
    await expect(routerClient(says("platform_quota_exceeded"), "https://r", UA).health()).rejects.toMatchObject({ code: "platform_quota_exceeded", details: { resetAt: 5 } });
  });

  it("the first look at a hub keeps what its error says: a used-up day is no silence", async () => {
    const error = { code: "platform_quota_exceeded", message: "used up", retryable: true, details: { resetAt: 5 } };
    const f = fakeFetch(() => ({ status: 503, json: { error } }));
    await expect(routerClient(f.fetchFn, "https://r", UA).clock()).rejects.toMatchObject({ status: 503, code: error.code, details: error.details, retryable: true });
  });

  it("codes are shape-checked", async () => {
    const f = fakeFetch((c) => {
      if (c.url.includes("/v1/setup-codes")) return { json: { code: "abc", url: "https://r/#setup=abc" } };
      return { json: { code: `${TOKEN_PREFIXES.enrollmentCode}x`, expiresAt: 5 } };
    });
    const r = routerClient(f.fetchFn, "https://r", UA);
    await expect(r.createSetupCode("lfa_x")).rejects.toMatchObject({ code: "invalid_response" });
    expect(await r.createEnrollmentCode("lfa_x", {} as never)).toEqual({ code: `${TOKEN_PREFIXES.enrollmentCode}x`, expiresAt: 5 });
  });
});
