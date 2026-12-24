// auth.md §4.1, §5, §6 and §10 under a fake clock: web-session lifetime, admin-token requests, bootstrap_disabled,
// recovery revoking every credential (SEC-5), IPv6 /64 rate-limit keys, auth_failures_high and the ceremony cap.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import type { Env } from "../src/env.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import type { SoftAuthenticator } from "./helpers/authenticator.ts";
import { BOOTSTRAP_TOKEN, bootstrap, call, cookieOf, device, fails, ok, stepUp, webLogin, type Deployment, type Json, type Web } from "./helpers/client.ts";

const DAY = 86_400_000;
const LAPTOP = { name: "Recovered MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" };
const clock = { t: Date.now() };
let dep: Deployment;
let web: Web;

async function withApp<T>(fn: (app: App) => T | Promise<T>): Promise<T> {
  return runInDurableObject(env.CONTROL.getByName("control"), async (instance: Control) => fn((instance as unknown as { app: App }).app));
}

/** A new web session from the registered passkey (auth.md §3 sign-in). */
async function login(auth: SoftAuthenticator): Promise<string> {
  const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const response = await auth.assert(o.optionsJSON);
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response });
  const cookie = cookieOf(res);
  await ok(res);
  if (cookie === null) throw new Error("no session cookie");
  return cookie;
}

const hasWarning = (status: Json, pred: (w: Json) => boolean) => (status.warnings as Json[]).some(pred);

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
});

afterAll(() => setClock(null));

describe("web-session lifetime (auth.md §5)", () => {
  it("ends a session after webSessionTtlDays without use", async () => {
    const cookie = await login(web.auth);
    await ok(call("GET", "/v1/auth/me", { cookie }));
    clock.t += DEFAULTS.webSessionTtlDays * DAY;
    const e = await fails(call("GET", "/v1/auth/me", { cookie }), 401, "unauthorized");
    expect(e.details).toEqual({ reason: "expired" });
  });

  it("slides with use and refreshes the cookie, but ends webSessionMaxAgeDays after sign-in", async () => {
    const cookie = await login(web.auth);
    const start = clock.t;
    for (let day = 6; day < DEFAULTS.webSessionMaxAgeDays; day += 6) {
      clock.t = start + day * DAY;
      const res = await call("GET", "/v1/auth/me", { cookie });
      expect(res.status).toBe(200);
      expect(res.headers.get("Set-Cookie")).toContain("Max-Age=");
      await res.text();
    }
    clock.t = start + DEFAULTS.webSessionMaxAgeDays * DAY;
    const e = await fails(call("GET", "/v1/auth/me", { cookie }), 401, "unauthorized");
    expect(e.details).toEqual({ reason: "expired" });
  });
});

describe("admin-token requests (auth.md §4.1)", () => {
  const laptop = () => ({ token: dep.laptop.token });

  it("delivers one admin token after a stepped-up approval with the user code", async () => {
    const owner: Web = { cookie: await login(web.auth), auth: web.auth };
    const r = await ok(call("POST", "/v1/admin-token-requests", laptop(), { purpose: "lunafold admin" }), 201);
    expect(r.state).toBe("pending");
    expect(r.userCode).toMatch(/^[A-Z2-9]{4}-[A-Z2-9]{4}$/);
    expect(r.verifyUrl).toContain(r.requestId);
    await fails(call("POST", "/v1/admin-token-requests", { token: dep.machine.token }, { purpose: "x" }), 403, "forbidden");
    expect((await ok(call("GET", `/v1/admin-token-requests/${r.requestId}`, laptop()))).token).toBeUndefined();

    const approve = (userCode: string) => call("POST", `/v1/admin-token-requests/${r.requestId}/approve`, { cookie: owner.cookie }, { userCode });
    clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
    await fails(approve(r.userCode), 403, "step_up_required");
    await stepUp(owner);
    // I, O, 0 and 1 are not in the user-code alphabet, so this code never matches.
    await fails(approve("IIII-0000"), 401, "code_invalid");
    const approved = await ok(approve(r.userCode.toLowerCase().replace("-", " ")));
    expect(approved.state).toBe("approved");
    await fails(call("POST", `/v1/admin-token-requests/${r.requestId}/deny`, { cookie: owner.cookie }, {}), 409, "already_resolved");

    const delivered = await ok(call("GET", `/v1/admin-token-requests/${r.requestId}`, laptop()));
    expect(delivered.state).toBe("delivered");
    expect(delivered.token).toMatch(/^lfa_/);
    expect(delivered.tokenExpiresAt).toBe(clock.t + DEFAULTS.adminTokenTtlMs);
    const again = await ok(call("GET", `/v1/admin-token-requests/${r.requestId}`, laptop()));
    expect(again.state).toBe("delivered");
    expect(again.token).toBeUndefined();
    await ok(call("GET", "/v1/status", { token: delivered.token }));
    clock.t += DEFAULTS.adminTokenTtlMs;
    const e = await fails(call("GET", "/v1/status", { token: delivered.token }), 401, "unauthorized");
    expect(e.details).toEqual({ reason: "expired" });
  });

  it("allows three open requests per laptop and expires unanswered ones", async () => {
    const ids: string[] = [];
    for (let i = 0; i < 3; i++) ids.push((await ok(call("POST", "/v1/admin-token-requests", laptop(), { purpose: `p${i}` }), 201)).requestId);
    const limited = await fails(call("POST", "/v1/admin-token-requests", laptop(), { purpose: "p3" }), 429, "rate_limited");
    expect(limited.retryAfterMs).toBeGreaterThan(0);
    clock.t += DEFAULTS.setupCodeTtlMs;
    expect((await ok(call("GET", `/v1/admin-token-requests/${ids[0]}`, laptop()))).state).toBe("expired");
    await fails(call("POST", `/v1/admin-token-requests/${ids[1]}/deny`, { cookie: await login(web.auth) }, {}), 410, "expired");
    await ok(call("POST", "/v1/admin-token-requests", laptop(), { purpose: "after expiry" }), 201);
  });
});

describe("bootstrap and recovery (auth.md §6)", () => {
  let original: Env | null = null;

  /** Stands in for the owner changing the LUNAFOLD_BOOTSTRAP_SHA256 secret. */
  async function configure(hash: string | undefined): Promise<void> {
    await withApp((app) => {
      original ??= app.env;
      (app as unknown as { env: Env }).env = { ...original, LUNAFOLD_BOOTSTRAP_SHA256: hash } as Env;
    });
  }

  afterAll(async () => {
    const saved = original;
    if (saved !== null) await withApp((app) => void ((app as unknown as { env: Env }).env = saved));
  });

  it("answers bootstrap_disabled while no token hash is configured", async () => {
    await configure(undefined);
    await fails(call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, { recover: true, laptop: LAPTOP }), 403, "bootstrap_disabled");
  });

  it("recovers with a new bootstrap token and revokes every credential (SEC-5)", async () => {
    const token = "lfb_" + "test-recovery-token-".padEnd(43, "0");
    await configure(await sha256Hex(token));
    const owner: Web = { cookie: await login(web.auth), auth: web.auth };
    await stepUp(owner);
    await ok(call("POST", "/v1/app-passwords", { cookie: owner.cookie }, { name: "Finder", spaces: null }), 201);
    const socket = await device(dep.laptop.token, "laptop");

    const rec = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: LAPTOP }), 201);
    expect(rec.laptop.device.deviceId).toBe(dep.laptop.device.deviceId);
    expect(rec.laptop.device.name).toBe(LAPTOP.name);
    expect(rec.machine).toBeNull();
    expect((await socket.peer.waitClosed()).code).toBe(4401);
    for (const old of [{ token: dep.laptop.token }, { token: dep.machine.token }, { cookie: owner.cookie }]) {
      await fails(call("GET", "/v1/status", old), 401, "unauthorized");
    }
    const admin = { token: rec.admin.token };
    expect((await ok(call("GET", "/v1/app-passwords", admin))).appPasswords).toEqual([]);
    await ok(call("GET", "/v1/status", { token: rec.laptop.token }));
    const status = await ok(call("GET", "/v1/status", admin));
    expect(hasWarning(status, (w) => w.code === "security_event" && w.details?.event === "recovery")).toBe(true);
    // Each bootstrap token works once.
    await fails(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: LAPTOP }), 401, "code_invalid");
  });
});

describe("rate limits (auth.md §10)", () => {
  const bad = { setupCode: "lfs_" + "x".repeat(43) };

  it("counts failures per IPv6 /64 and answers 429 with Retry-After", async () => {
    for (let i = 0; i < DEFAULTS.codeFailuresMax; i++) {
      await fails(call("POST", "/v1/auth/register/options", { ip: `2001:db8:1:2::${i + 1}` }, bad), 401, "code_invalid");
    }
    const res = await call("POST", "/v1/auth/register/options", { ip: "2001:db8:1:2:ffff:ffff:ffff:ffff" }, bad);
    expect(Number(res.headers.get("Retry-After"))).toBeGreaterThan(0);
    const e = await fails(res, 429, "rate_limited");
    expect(e.retryAfterMs).toBeGreaterThan(0);
    // Another /64 is not affected.
    await fails(call("POST", "/v1/auth/register/options", { ip: "2001:db8:1:3::1" }, bad), 401, "code_invalid");
  });

  it("raises auth_failures_high when all clients together fail too often (SEC-17)", async () => {
    for (let i = 0; i <= DEFAULTS.authFailuresWarnPerWindow; i++) {
      const res = await call("POST", "/v1/auth/register/options", { ip: `10.1.${Math.floor(i / 200)}.${i % 200}` }, bad);
      expect(res.status).toBe(401);
      await res.text();
    }
    const status = await ok(call("GET", "/v1/status", { cookie: await login(web.auth) }));
    const w = (status.warnings as Json[]).find((x) => x.code === "auth_failures_high");
    expect(w?.details).toEqual({ failures: DEFAULTS.authFailuresWarnPerWindow + 1, windowMs: DEFAULTS.rateWindowMs });
  }, 60_000);

  it("caps open WebAuthn ceremonies and drops the oldest first, but none of a page that is signed in", async () => {
    const cookie = await login(web.auth);
    const mine = await ok(call("POST", "/v1/auth/login/options", { cookie }, { stepUp: true }));
    const first = await ok(call("POST", "/v1/auth/login/options", {}, {}));
    clock.t += 1;
    for (let i = 0; i < DEFAULTS.webauthnOpenCeremoniesMax; i++) {
      const res = await call("POST", "/v1/auth/login/options", { ip: `10.2.${i >> 8}.${i & 255}` }, {});
      expect(res.status).toBe(200);
      await res.text();
    }
    const response = await web.auth.assert(first.optionsJSON);
    await fails(call("POST", "/v1/auth/login/verify", {}, { ceremonyId: first.ceremonyId, response }), 401, "unauthorized");
    // A ceremony inside the cap still works.
    await login(web.auth);
    await ok(call("POST", "/v1/auth/login/verify", { cookie }, { ceremonyId: mine.ceremonyId, response: await web.auth.assert(mine.optionsJSON) }));
  }, 120_000);
});
