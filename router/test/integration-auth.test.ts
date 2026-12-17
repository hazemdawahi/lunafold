// Integration phase 2 (docs/integration/router.md): app-password touch interval (R1), admin-token request views (R2,
// R3), the recovery admin token deleting passkeys (R4, sec-supply S-1) and recovery revoking pending codes and
// ceremonies (sec-router F6). Fake clock; recovery through the real bootstrap route.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import type { Env } from "../src/env.ts";
import { setClock } from "../src/lib/clock.ts";
import { normalizeAppPassword, sha256Hex } from "../src/lib/crypto.ts";
import { SoftAuthenticator } from "./helpers/authenticator.ts";
import { ORIGIN, bootstrap, call, cookieOf, fails, ok, stepUp, webLogin, type Deployment, type Json, type Web } from "./helpers/client.ts";

const LAPTOP = { name: "Recovered MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" };
const USER_CODE = /^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$/;
const clock = { t: Date.now() };
let dep: Deployment;
let web: Web;
let original: Env | null = null;

const stub = () => env.CONTROL.getByName("control");

async function withApp<T>(fn: (app: App) => T | Promise<T>): Promise<T> {
  return runInDurableObject(stub(), async (instance: Control) => fn((instance as unknown as { app: App }).app));
}

/** Stands in for setup writing a new LUNAFOLD_BOOTSTRAP_SHA256 secret before `init --recover`. */
async function recover(name: string): Promise<Json> {
  const token = "lfb_" + name.padEnd(43, "0");
  const hash = await sha256Hex(token);
  await withApp((app) => {
    original ??= app.env;
    (app as unknown as { env: Env }).env = { ...original, LUNAFOLD_BOOTSTRAP_SHA256: hash } as Env;
  });
  return ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: LAPTOP }), 201);
}

/** Registers one more passkey, on another authenticator, from a stepped-up web session (auth.md §2). */
async function addPasskey(owner: Web, name: string): Promise<string> {
  await stepUp(owner);
  const opts = await ok(call("POST", "/v1/auth/register/options", { cookie: owner.cookie }, {}));
  const response = await new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID).register(opts.optionsJSON);
  const res = await ok(call("POST", "/v1/auth/register/verify", { cookie: owner.cookie }, { ceremonyId: opts.ceremonyId, response, name }), 201);
  return res.passkey.passkeyId as string;
}

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
});

afterAll(async () => {
  setClock(null);
  const saved = original;
  if (saved !== null) await withApp((app) => void ((app as unknown as { env: Env }).env = saved));
});

describe("admin-token requests (R2, R3, auth.md §4.1)", () => {
  const laptop = () => ({ token: dep.laptop.token });

  it("gives the user code only to the requesting laptop; approve and deny answers carry none", async () => {
    const created = await ok(call("POST", "/v1/admin-token-requests", laptop(), { purpose: "lunafold admin" }), 201);
    expect(created.userCode).toMatch(USER_CODE);
    expect((await ok(call("GET", `/v1/admin-token-requests/${created.requestId}`, laptop()))).userCode).toBe(created.userCode);

    await stepUp(web);
    const approved = await ok(call("POST", `/v1/admin-token-requests/${created.requestId}/approve`, { cookie: web.cookie }, { userCode: created.userCode }));
    expect(approved.state).toBe("approved");
    expect("userCode" in approved).toBe(false);

    const other = await ok(call("POST", "/v1/admin-token-requests", laptop(), { purpose: "to deny" }), 201);
    const denied = await ok(call("POST", `/v1/admin-token-requests/${other.requestId}/deny`, { cookie: web.cookie }, {}));
    expect(denied.state).toBe("denied");
    expect("userCode" in denied).toBe(false);
  });

  it("lets the web page read a request without the code, the token or a delivery", async () => {
    const created = await ok(call("POST", "/v1/admin-token-requests", laptop(), { purpose: "lunafold machine rotate-token" }), 201);
    const read = await ok(call("GET", `/v1/admin-token-requests/${created.requestId}`, { cookie: web.cookie }));
    expect(read).toEqual({
      requestId: created.requestId,
      deviceId: dep.laptop.device.deviceId,
      purpose: "lunafold machine rotate-token",
      verifyUrl: created.verifyUrl,
      state: "pending",
      createdAt: created.createdAt,
      expiresAt: created.expiresAt,
    });

    await stepUp(web);
    await ok(call("POST", `/v1/admin-token-requests/${created.requestId}/approve`, { cookie: web.cookie }, { userCode: created.userCode }));
    const webRead = await ok(call("GET", `/v1/admin-token-requests/${created.requestId}`, { cookie: web.cookie }));
    expect(webRead.state).toBe("approved");
    expect(webRead.token).toBeUndefined();
    expect(webRead.userCode).toBeUndefined();

    const delivered = await ok(call("GET", `/v1/admin-token-requests/${created.requestId}`, laptop()));
    expect(delivered.state).toBe("delivered");
    expect(delivered.token).toMatch(/^lfa_/);
    const after = await ok(call("GET", `/v1/admin-token-requests/${created.requestId}`, { cookie: web.cookie }));
    expect(after.state).toBe("delivered");
    expect(after.token).toBeUndefined();
    expect(after.tokenExpiresAt).toBeUndefined();
  });

  it("still answers 404 to a laptop that did not make the request", async () => {
    const created = await ok(call("POST", "/v1/admin-token-requests", laptop(), { purpose: "mine" }), 201);
    const other = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Other Mac" }), 201);
    await fails(call("GET", `/v1/admin-token-requests/${created.requestId}`, { token: other.token }), 404, "not_found");
    await fails(call("GET", `/v1/admin-token-requests/${created.requestId}`, { token: dep.machine.token }), 403, "forbidden");
  });
});

describe("recovery (F6, R4, auth.md §6)", () => {
  let enrollmentCode: string;
  let setupCode: string;
  let openCeremony: { ceremonyId: string; optionsJSON: Json };
  let secondPasskey: string;

  it("refuses passkey deletion to an admin token that no recovery minted", async () => {
    secondPasskey = await addPasskey(web, "Second key");
    const pk = (await ok(call("GET", "/v1/passkeys", { cookie: web.cookie }))).passkeys as Json[];
    expect(pk).toHaveLength(2);
    const e = await fails(call("DELETE", `/v1/passkeys/${secondPasskey}`, { token: dep.admin.token }), 403, "forbidden");
    expect(e.details).toEqual({ required: ["web"] });

    enrollmentCode = (await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "cloud" }), 201)).code;
    await stepUp(web);
    setupCode = (await ok(call("POST", "/v1/setup-codes", { cookie: web.cookie }, {}), 201)).code;
    const another = (await ok(call("POST", "/v1/setup-codes", { cookie: web.cookie }, {}), 201)).code;
    openCeremony = await ok(call("POST", "/v1/auth/register/options", {}, { setupCode: another }));
  });

  it("revokes pending enrollment and setup codes and open ceremonies", async () => {
    const rec = await recover("recovery-one-");
    expect(rec.admin.token).toMatch(/^lfa_/);
    await fails(call("POST", "/v1/enroll", { ip: "192.0.2.41" }, { code: enrollmentCode, appVersion: "0.1.0", os: "linux", arch: "arm64" }), 401, "code_invalid");
    await fails(call("POST", "/v1/auth/register/options", { ip: "192.0.2.42" }, { setupCode }), 401, "code_invalid");
    const response = await web.auth.register(openCeremony.optionsJSON);
    const e = await fails(call("POST", "/v1/auth/register/verify", { ip: "192.0.2.43" }, { ceremonyId: openCeremony.ceremonyId, response, name: "Late" }), 422, "invalid_request");
    expect(e.details).toEqual({ field: "ceremonyId", reason: "unknown_or_expired" });
    expect((await ok(call("GET", "/v1/passkeys", { token: rec.admin.token }))).passkeys).toHaveLength(2);
    dep.admin.token = rec.admin.token;
  });

  it("lets the recovery admin token delete passkeys, the last one only with force=1, also after rotation", async () => {
    const admin = { token: dep.admin.token };
    const all = (await ok(call("GET", "/v1/passkeys", admin))).passkeys as Json[];
    const first = all.find((p) => p.passkeyId !== secondPasskey)!.passkeyId as string;
    await ok(call("DELETE", `/v1/passkeys/${first}`, admin), 204);
    const err = await fails(call("DELETE", `/v1/passkeys/${secondPasskey}`, admin), 409, "invalid_state");
    expect(err.details).toEqual({ state: "last_passkey" });
    const rotated = await ok(call("POST", "/v1/admin/rotate-token", admin, {}));
    await ok(call("DELETE", `/v1/passkeys/${secondPasskey}?force=1`, { token: rotated.token }), 204);
    expect((await ok(call("GET", "/v1/passkeys", { token: rotated.token }))).passkeys).toEqual([]);
    // With no passkey left the owner gets a new setup link (auth.md §4.2).
    const sc = await ok(call("POST", "/v1/setup-codes", { token: rotated.token }, {}), 201);
    expect(sc.url).toContain("/setup#code=lfs_");
  });

  it("does not give the recovery right to the next bootstrap's or a delivered admin token", async () => {
    const rec = await recover("recovery-two-");
    const sc = await ok(call("POST", "/v1/setup-codes", { token: rec.admin.token }, {}), 201);
    const opts = await ok(call("POST", "/v1/auth/register/options", {}, { setupCode: sc.code }));
    const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
    const response = await auth.register(opts.optionsJSON);
    const res = await call("POST", "/v1/auth/register/verify", {}, { ceremonyId: opts.ceremonyId, response, name: "New key" });
    const cookie = cookieOf(res)!;
    await ok(res, 201);
    const owner: Web = { cookie, auth };
    const req = await ok(call("POST", "/v1/admin-token-requests", { token: rec.laptop.token }, { purpose: "cli" }), 201);
    await stepUp(owner);
    await ok(call("POST", `/v1/admin-token-requests/${req.requestId}/approve`, { cookie: owner.cookie }, { userCode: req.userCode }));
    const delivered = await ok(call("GET", `/v1/admin-token-requests/${req.requestId}`, { token: rec.laptop.token }));
    const pk = (await ok(call("GET", "/v1/passkeys", { cookie: owner.cookie }))).passkeys as Json[];
    await fails(call("DELETE", `/v1/passkeys/${pk[0].passkeyId}?force=1`, { token: delivered.token }), 403, "forbidden");
    web = owner;
  });
});

// Last: it moves the clock past adminTokenTtlMs.
describe("app-password lastUsedAt (R1, auth.md §7)", () => {
  it("is written at most once per appPasswordTouchIntervalMs", async () => {
    await stepUp(web);
    const created = await ok(call("POST", "/v1/app-passwords", { cookie: web.cookie }, { name: "Finder", spaces: null }), 201);
    const id = created.appPassword.appPasswordId as string;
    const hash = await sha256Hex(normalizeAppPassword(created.password)!);
    const lastUsedAt = async () => (await ok(call("GET", "/v1/app-passwords", { cookie: web.cookie }))).appPasswords.find((a: Json) => a.appPasswordId === id).lastUsedAt;

    const t0 = clock.t;
    expect((await stub().verifyAppPassword(hash, "192.0.2.31")).ok).toBe(true);
    expect(await lastUsedAt()).toBe(t0);
    clock.t += 60_000;
    expect((await stub().verifyAppPassword(hash, "192.0.2.31")).ok).toBe(true);
    expect(await lastUsedAt()).toBe(t0);
    clock.t = t0 + DEFAULTS.appPasswordTouchIntervalMs;
    expect((await stub().verifyAppPassword(hash, "192.0.2.31")).ok).toBe(true);
    expect(await lastUsedAt()).toBe(t0 + DEFAULTS.appPasswordTouchIntervalMs);
  });
});
