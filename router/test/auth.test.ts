// auth.md and files-api.md §15: bootstrap, passkeys and web sessions, CSRF and Origin, step-up, tokens, app
// passwords, rate limits and the scope matrix (auth.md §12) of every route kind.
import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { normalizeAppPassword } from "../src/lib/crypto.ts";
import { BOOTSTRAP_TOKEN, call, cookieOf, fails, ok, stepUp, webLogin, type Deployment, type Json, type Web } from "./helpers/client.ts";

let dep: Deployment;
let web: Web;
let machineToken: string;

const stub = () => env.CONTROL.getByName("control");

beforeAll(async () => {
  await fails(call("POST", "/v1/bootstrap", {}, {}), 401, "unauthorized");
  await fails(call("POST", "/v1/bootstrap", { token: "lfb_" + "x".repeat(43), ip: "198.51.100.1" }, {}), 401, "code_invalid");
  const before = await call("GET", "/v1/status", { token: "lfd_" + "y".repeat(43) });
  expect(before.status).toBe(401);
  const { bootstrap } = await import("./helpers/client.ts");
  dep = await bootstrap("fly");
  machineToken = dep.machine.token;
  web = await webLogin(dep.admin.token);
});

describe("bootstrap", () => {
  it("returns the secrets once and refuses a second run", async () => {
    expect(dep.laptop.token).toMatch(/^lfd_[A-Za-z0-9_-]{43}$/);
    expect(dep.admin.token).toMatch(/^lfa_[A-Za-z0-9_-]{43}$/);
    expect(dep.machine.token).toMatch(/^lfd_/);
    expect(dep.machine.device.kind).toBe("machine");
    expect(dep.laptop.device.primary).toBe(true);
    expect(dep.space.spaceId).toMatch(/^spc_/);
    await fails(
      call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, { laptop: { name: "x", appVersion: "1", os: "darwin", arch: "arm64" }, space: { name: "F" }, machine: { provider: "none" } }),
      409,
      "already_bootstrapped",
    );
  });

  it("refuses recovery with the token that was already used", async () => {
    await fails(
      call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN, ip: "198.51.100.2" }, { recover: true, laptop: { name: "x", appVersion: "1", os: "darwin", arch: "arm64" } }),
      401,
      "code_invalid",
    );
  });

  it("answers health with details only for valid credentials", async () => {
    expect(await ok(call("GET", "/v1/health"))).toEqual({ ok: true });
    expect(await ok(call("GET", "/v1/health", { token: dep.laptop.token }))).toEqual({ ok: true, version: expect.any(String), durableObject: "ok" });
    expect(await ok(call("GET", "/v1/health", { token: "lfd_" + "z".repeat(43) }))).toEqual({ ok: true });
  });
});

describe("web sessions and passkeys", () => {
  it("sets a __Host- cookie and answers /v1/auth/me", async () => {
    expect(web.cookie.startsWith("__Host-lf_session=")).toBe(true);
    const me = await ok(call("GET", "/v1/auth/me", { cookie: web.cookie }));
    expect(me.webSession.webSessionId).toMatch(/^wss_/);
    expect(me.passkeyId).toMatch(/^pk_|^pky_|^[A-Za-z0-9_-]+$/);
  });

  it("enforces Origin and the CSRF header on cookie writes", async () => {
    await fails(call("POST", "/v1/setup-codes", { cookie: web.cookie, csrf: false }, {}), 403, "csrf_required");
    await fails(call("POST", "/v1/setup-codes", { cookie: web.cookie, origin: "https://evil.example" }, {}), 403, "origin_mismatch");
    await fails(call("POST", "/v1/setup-codes", { cookie: web.cookie, origin: null }, {}), 403, "origin_mismatch");
    await fails(call("GET", "/v1/status", { cookie: web.cookie, origin: "https://evil.example" }), 403, "origin_mismatch");
    await fails(call("GET", "/v1/status", { token: dep.laptop.token, origin: "https://evil.example" }), 403, "origin_mismatch");
  });

  it("needs a fresh step-up for settings changes and refuses admin", async () => {
    await fails(call("PATCH", "/v1/settings", { cookie: web.cookie }, { historyRetentionDays: 20 }), 403, "step_up_required");
    await fails(call("PATCH", "/v1/settings", { token: dep.admin.token }, { historyRetentionDays: 20 }), 403, "forbidden");
    await stepUp(web);
    const s = await ok(call("PATCH", "/v1/settings", { cookie: web.cookie }, { historyRetentionDays: 20 }));
    expect(s.historyRetentionDays).toBe(20);
    await fails(call("PATCH", "/v1/settings", { cookie: web.cookie }, { mode: "cloud" }), 422, "invalid_request");
  });

  it("lets admin mint setup codes only while no passkey exists", async () => {
    await fails(call("POST", "/v1/setup-codes", { token: dep.admin.token }, {}), 403, "forbidden");
  });

  it("logs in with the passkey and logs out", async () => {
    const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
    const response = await web.auth.assert(o.optionsJSON);
    const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response });
    const cookie = cookieOf(res);
    await ok(res);
    expect(cookie).not.toBeNull();
    await ok(call("GET", "/v1/auth/me", { cookie: cookie! }));
    const out = await call("POST", "/v1/auth/logout", { cookie: cookie! }, {});
    // A file that was shown in the page does not stay in the browser's cache.
    expect([out.status, out.headers.get("Clear-Site-Data")]).toEqual([204, '"cache"']);
    await fails(call("GET", "/v1/auth/me", { cookie: cookie! }), 401, "unauthorized");
    // A replayed assertion (same ceremony) fails.
    await fails(call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response }), 401, "unauthorized");
  });

  it("rejects an assertion without user verification", async () => {
    const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
    const response = await web.auth.assert(o.optionsJSON, { userVerified: false });
    const res = await call("POST", "/v1/auth/login/verify", { ip: "203.0.113.50" }, { ceremonyId: o.ceremonyId, response });
    expect(res.status).toBe(401);
  });
});

describe("tokens", () => {
  it("rotates the admin token and revokes the old one at once", async () => {
    const r = await ok(call("POST", "/v1/admin/rotate-token", { token: dep.admin.token }, {}));
    expect(r.token).toMatch(/^lfa_/);
    await fails(call("GET", "/v1/status", { token: dep.admin.token }), 401, "unauthorized");
    dep.admin.token = r.token;
    await ok(call("GET", "/v1/status", { token: dep.admin.token }));
  });

  it("rotates a device's own token; only admin rotates a machine's token", async () => {
    const me = dep.laptop.device.deviceId;
    const r = await ok(call("POST", `/v1/devices/${me}/rotate-token`, { token: dep.laptop.token }, {}));
    // files-api.md §12: the old token stays valid until the new one is first used.
    await ok(call("GET", "/v1/status", { token: dep.laptop.token }));
    await ok(call("GET", "/v1/status", { token: r.token }));
    await fails(call("GET", "/v1/status", { token: dep.laptop.token }), 401, "unauthorized");
    dep.laptop.token = r.token;
    const machine = dep.machine.device.deviceId;
    await fails(call("POST", `/v1/devices/${machine}/rotate-token`, { token: dep.laptop.token }, {}), 403, "forbidden");
    await fails(call("POST", `/v1/devices/${machine}/rotate-token`, { cookie: web.cookie }, {}), 403, "forbidden");
    const m = await ok(call("POST", `/v1/devices/${machine}/rotate-token`, { token: dep.admin.token }, {}));
    machineToken = m.token;
    await ok(call("GET", "/v1/status", { token: machineToken }));
  });

  it("creates, renames and revokes devices", async () => {
    const created = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Second laptop" }), 201);
    expect(created.device.kind).toBe("laptop");
    const token = created.token as string;
    await ok(call("GET", "/v1/status", { token }));
    await ok(call("PATCH", `/v1/devices/${created.device.deviceId}`, { token: dep.admin.token }, { name: "Renamed" }));
    await fails(call("DELETE", `/v1/devices/${created.device.deviceId}`, { token }), 403, "forbidden");
    await ok(call("DELETE", `/v1/devices/${created.device.deviceId}`, { token: dep.admin.token }), 204);
    expect((await fails(call("GET", "/v1/status", { token }), 401, "unauthorized")).details).toEqual({ reason: "revoked" });
  });
});

describe("app passwords (auth.md §7)", () => {
  let password: string;
  let id: string;

  it("creates one (shown once) and verifies it through the DO lookup", async () => {
    const r = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
    password = r.password;
    id = r.appPassword.appPasswordId;
    expect(password).toMatch(/^lfp-/);
    const list = await ok(call("GET", "/v1/app-passwords", { cookie: web.cookie }));
    expect(list.appPasswords.map((a: Json) => a.appPasswordId)).toContain(id);
    expect(JSON.stringify(list)).not.toContain(password);
    const hash = await sha256Hex(normalizeAppPassword(password)!);
    const v = await stub().verifyAppPassword(hash, "192.0.2.77");
    expect(v).toEqual({ ok: true, value: { kind: "app_password", id, name: "Finder", spaces: null, readOnly: false } });
  });

  it("counts unknown passwords per IP and answers rate_limited above appPasswordFailuresMax", async () => {
    const ip = "192.0.2.200";
    for (let i = 0; i < DEFAULTS.appPasswordFailuresMax; i++) expect(await stub().verifyAppPassword("0".repeat(64), ip)).toEqual({ ok: true, value: null });
    const limited = await stub().verifyAppPassword("0".repeat(64), ip);
    expect(limited.ok).toBe(false);
    expect((limited as unknown as { error: { code: string } }).error.code).toBe("rate_limited");
    // auth.md §10: the credential is checked first; a valid one always passes, even from the limited IP.
    const hash = await sha256Hex(normalizeAppPassword(password)!);
    expect(await stub().verifyAppPassword(hash, ip)).toEqual({ ok: true, value: { kind: "app_password", id, name: "Finder", spaces: null, readOnly: false } });
    expect((await stub().verifyAppPassword("1".repeat(64), ip)).ok).toBe(false);
    expect((await stub().verifyAppPassword(hash, "192.0.2.201")).ok).toBe(true);
  });

  it("revokes an exposed password and raises app_password_exposed", async () => {
    expect(await stub().revokeExposedAppPassword(id)).toEqual({ ok: true, value: null });
    const hash = await sha256Hex(normalizeAppPassword(password)!);
    expect(await stub().verifyAppPassword(hash, "192.0.2.78")).toEqual({ ok: true, value: null });
    const status = await ok(call("GET", "/v1/status", { cookie: web.cookie }));
    expect(status.warnings.map((w: Json) => w.code)).toContain("app_password_exposed");
  });

  it("needs a step-up for web creation", async () => {
    const fresh = await webLogin2();
    await fails(call("POST", "/v1/app-passwords", { cookie: fresh }, { name: "x", spaces: null }), 403, "step_up_required");
  });
});

/** A second web session through passkey login (no step-up yet). */
async function webLogin2(): Promise<string> {
  const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const response = await web.auth.assert(o.optionsJSON);
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response });
  const cookie = cookieOf(res)!;
  await ok(res);
  // The login itself counts as a step-up (auth.md §4.4); age it out by asking for a route that needs a younger one is
  // not possible without a clock, so this session is used right away only where no step-up is checked.
  return cookie;
}

describe("rate limits (auth.md §10)", () => {
  it("limits wrong one-time codes per IP", async () => {
    const ip = "203.0.113.9";
    for (let i = 0; i < 10; i++) await fails(call("POST", "/v1/auth/register/options", { ip }, { setupCode: "lfs_" + "q".repeat(43) }), 401, "code_invalid");
    const e = await fails(call("POST", "/v1/auth/register/options", { ip }, { setupCode: "lfs_" + "q".repeat(43) }), 429, "rate_limited");
    expect(e.retryAfterMs).toBeGreaterThan(0);
  });
});

describe("scope matrix (auth.md §12)", () => {
  type Kind = "laptop" | "machine" | "web" | "admin";
  const ALL: Kind[] = ["laptop", "machine", "web", "admin"];
  const DEV: Kind[] = ["laptop", "machine"];
  const OWNER: Kind[] = ["web", "admin"];
  const rows: [string, string, Kind[]][] = [
    ["GET", "/v1/status", ALL],
    ["GET", "/v1/settings", ALL],
    ["GET", "/v1/mode", ALL],
    ["PUT", "/v1/mode", ["laptop", "web", "admin"]],
    ["GET", "/v1/devices", ALL],
    ["POST", "/v1/devices", ["admin"]],
    ["POST", "/v1/enrollment-codes", ["admin"]], // without `for`; add-routes.test.ts has the codes for a new server
    ["POST", "/v1/adds/add_x/answer", ["web"]],
    ["DELETE", "/v1/adds/add_x", OWNER],
    ["GET", "/v1/machine", ALL],
    ["POST", "/v1/machine/start", OWNER],
    ["POST", "/v1/machine/stop", OWNER],
    ["POST", "/v1/machines/dev_x/stop", ["laptop", "web", "admin"]],
    ["POST", "/v1/machines/dev_x/start", ["laptop", "web", "admin"]],
    ["POST", "/v1/machines/dev_x/restart", OWNER],
    ["POST", "/v1/machines/dev_x/start-key", OWNER],
    ["PUT", "/v1/devices/dev_x/start-key", ["laptop", "admin"]],
    ["GET", "/v1/spaces", ALL],
    ["POST", "/v1/spaces", OWNER],
    ["GET", "/v1/ns/spc_x/index", DEV],
    ["GET", "/v1/ns/spc_x/entries", [...DEV, "web"]],
    ["POST", "/v1/ns/spc_x/commit", [...DEV, "web"]],
    ["GET", "/v1/ns/spc_x/zip", [...DEV, "web"]],
    ["POST", "/v1/ns/spc_x/purge", ["web"]],
    ["POST", "/v1/blobs/missing", [...DEV, "web"]],
    ["POST", "/v1/blobs/batch-get", DEV],
    ["GET", "/v1/guards", ALL],
    ["POST", "/v1/guards/grd_x/confirm", OWNER],
    ["GET", "/v1/sessions", ALL],
    ["POST", "/v1/sessions", OWNER],
    ["PATCH", "/v1/sessions/ses_x", OWNER],
    ["DELETE", "/v1/sessions/ses_x", ["web"]],
    ["GET", "/v1/sessions/ses_x/events", ALL],
    ["GET", "/v1/sessions/ses_x/event-keys", DEV],
    ["POST", "/v1/sessions/ses_x/prompt", OWNER],
    ["POST", "/v1/sessions/ses_x/cancel", OWNER],
    ["POST", "/v1/sessions/ses_x/bring-back", ["laptop", "web", "admin"]],
    ["POST", "/v1/sessions/ses_x/run-on", OWNER],
    ["GET", "/v1/passkeys", OWNER],
    ["DELETE", "/v1/passkeys/pk_x", ["web"]],
    ["DELETE", "/v1/owner-yes", OWNER],
    ["GET", "/v1/web-sessions", OWNER],
    ["GET", "/v1/app-passwords", OWNER],
    ["POST", "/v1/admin-token-requests", ["laptop"]],
    ["POST", "/v1/admin-token-requests/atr_x/approve", ["web"]],
    ["POST", "/v1/admin/rotate-token", ["admin"]],
    ["POST", "/v1/auth/logout", ["web"]],
  ];

  it("answers 401 without credentials and 403 {required} for kinds outside the matrix", async () => {
    const who = (k: Kind) => (k === "web" ? { cookie: web.cookie } : { token: k === "laptop" ? dep.laptop.token : k === "machine" ? machineToken : dep.admin.token });
    for (const [method, path, allowed] of rows) {
      if (path === "/v1/admin/rotate-token" || path === "/v1/auth/logout") continue;
      const none = await call(method, path, {}, method === "GET" ? undefined : {});
      expect([401], `${method} ${path} without credentials`).toContain(none.status);
      for (const k of ALL) {
        const res = await call(method, path, who(k), method === "GET" ? undefined : {});
        const body = res.status === 204 ? null : ((await res.json()) as Json);
        const refused = res.status === 401 || (res.status === 403 && body?.error?.details?.required !== undefined);
        expect(refused, `${k} ${method} ${path} → ${res.status} ${JSON.stringify(body)}`).toBe(!allowed.includes(k));
      }
    }
  });
});
