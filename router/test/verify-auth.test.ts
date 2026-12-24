// Verification edge cases of auth.md §3, §6, §10 and files-api.md §14–§15 (B1-verify): a presented credential is checked
// before the per-IP failure limit (valid bootstrap tokens, setup codes, passkey assertions and user codes pass from an
// IP that used up its failures; wrong ones keep getting 429), malformed settings bodies, and the last-passkey rule.
import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { SoftAuthenticator } from "./helpers/authenticator.ts";
import { BOOTSTRAP_TOKEN, ORIGIN, call, cookieOf, fails, ok, stepUp, type Deployment, type Web } from "./helpers/client.ts";
import { addPasskey } from "./helpers/second-passkey.ts";

const SETUP = { laptop: { name: "Test MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" }, space: { name: "Files" }, machine: { provider: "none" } };
const WRONG_BOOTSTRAP = "lfb_" + "x".repeat(43);
let dep: Deployment;
let web: Web;

describe("credentials are checked before the failure limit (auth.md §10)", () => {
  it("lets the valid bootstrap token through from an IP that used up codeFailuresMax", async () => {
    const ip = "198.51.100.77";
    for (let i = 0; i < DEFAULTS.codeFailuresMax; i++) await fails(call("POST", "/v1/bootstrap", { token: WRONG_BOOTSTRAP, ip }, SETUP), 401, "code_invalid");
    const limited = await call("POST", "/v1/bootstrap", { token: WRONG_BOOTSTRAP, ip }, SETUP);
    expect(Number(limited.headers.get("Retry-After"))).toBeGreaterThan(0);
    await fails(limited, 429, "rate_limited");
    dep = await ok(call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN, ip }, SETUP), 201);
    expect(dep.admin.token).toMatch(/^lfa_/);
    await fails(call("POST", "/v1/bootstrap", { token: WRONG_BOOTSTRAP, ip }, SETUP), 429, "rate_limited");
  });

  it("lets a valid setup code through from a limited IP while wrong codes keep getting 429", async () => {
    const ip = "198.51.100.78";
    const wrong = { setupCode: "lfs_" + "q".repeat(43) };
    for (let i = 0; i < DEFAULTS.codeFailuresMax; i++) await fails(call("POST", "/v1/auth/register/options", { ip }, wrong), 401, "code_invalid");
    await fails(call("POST", "/v1/auth/register/options", { ip }, wrong), 429, "rate_limited");
    const sc = await ok(call("POST", "/v1/setup-codes", { token: dep.admin.token }, {}), 201);
    const opts = await ok(call("POST", "/v1/auth/register/options", { ip }, { setupCode: sc.code }));
    const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
    const res = await call("POST", "/v1/auth/register/verify", { ip }, { ceremonyId: opts.ceremonyId, response: await auth.register(opts.optionsJSON), name: "Test key" });
    const cookie = cookieOf(res);
    await ok(res, 201);
    expect(cookie).not.toBeNull();
    web = { cookie: cookie!, auth };
    await fails(call("POST", "/v1/auth/register/options", { ip }, wrong), 429, "rate_limited");
  });

  it("limits failing passkey sign-ins per IP at loginFailuresMax, but a valid assertion still signs in", async () => {
    const ip = "198.51.100.79";
    const attempt = async (valid: boolean) => {
      const o = await ok(call("POST", "/v1/auth/login/options", { ip }, {}));
      // A wrong challenge makes the assertion fail verification.
      const response = await web.auth.assert(o.optionsJSON, valid ? {} : { challenge: "AAAAAAAAAAAAAAAAAAAAAA" });
      return call("POST", "/v1/auth/login/verify", { ip }, { ceremonyId: o.ceremonyId, response });
    };
    for (let i = 0; i < DEFAULTS.loginFailuresMax; i++) await fails(attempt(false), 401, "unauthorized");
    await fails(attempt(false), 429, "rate_limited");
    const res = await attempt(true);
    const cookie = cookieOf(res);
    await ok(res);
    await ok(call("GET", "/v1/auth/me", { cookie: cookie! }));
    await fails(attempt(false), 429, "rate_limited");
  });

  it("approves an admin-token request with the right user code from an IP over codeFailuresMax", async () => {
    const r = await ok(call("POST", "/v1/admin-token-requests", { token: dep.laptop.token }, { purpose: "lunafold admin" }), 201);
    await stepUp(web);
    const ip = "198.51.100.80";
    const approve = (userCode: string) => call("POST", `/v1/admin-token-requests/${r.requestId}/approve`, { cookie: web.cookie, ip }, { userCode });
    // I, O, 0 and 1 are outside the user-code alphabet, so this code never matches.
    for (let i = 0; i < DEFAULTS.codeFailuresMax; i++) await fails(approve("IIII-0000"), 401, "code_invalid");
    await fails(approve("IIII-0000"), 429, "rate_limited");
    expect((await ok(approve(r.userCode))).state).toBe("approved");
    const delivered = await ok(call("GET", `/v1/admin-token-requests/${r.requestId}`, { token: dep.laptop.token }));
    expect(delivered.token).toMatch(/^lfa_/);
  });
});

describe("settings bodies (files-api.md §1, §14)", () => {
  it("refuses malformed JSON, non-objects and other content types instead of applying an empty patch", async () => {
    await stepUp(web);
    const before = await ok(call("GET", "/v1/settings", { cookie: web.cookie }));
    const raw = (text: string, type = "application/json") =>
      call("PATCH", "/v1/settings", { cookie: web.cookie }, new TextEncoder().encode(text), { "Content-Type": type });
    await fails(raw("{not json"), 400, "bad_request");
    await fails(raw("[1, 2]"), 400, "bad_request");
    await fails(raw(JSON.stringify({ historyRetentionDays: 20 }), "text/plain"), 415, "unsupported_media_type");
    expect(await ok(call("GET", "/v1/settings", { cookie: web.cookie }))).toEqual(before);
    const changed = await ok(raw(JSON.stringify({ historyRetentionDays: before.historyRetentionDays === 20 ? 21 : 20 })));
    expect(changed.historyRetentionDays).not.toBe(before.historyRetentionDays);
  });
});

describe("passkeys (auth.md §11)", () => {
  it("ends the setup codes that it made with a passkey, and those of no other one", async () => {
    const lost = await addPasskey(web, "Lost phone");
    const made = async (by: Web) => (await stepUp(by), (await ok(call("POST", "/v1/setup-codes", { cookie: by.cookie }, {}), 201)).code as string);
    const begin = (setupCode: string) => call("POST", "/v1/auth/register/options", {}, { setupCode });
    const register = async (o: { ceremonyId: string; optionsJSON: never }) => {
      const response = await new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID).register(o.optionsJSON);
      return call("POST", "/v1/auth/register/verify", {}, { ceremonyId: o.ceremonyId, response, name: "New phone" });
    };
    const [his, begun, mine] = [await made(lost), await made(lost), await made(web)];
    const [open, next] = [await ok(begin(begun)), await ok(begin(mine))];
    await ok(call("DELETE", `/v1/passkeys/${lost.passkeyId}`, { cookie: web.cookie }), 204);
    await fails(begin(his), 401, "code_invalid");
    await fails(register(open), 401, "code_invalid");
    // The owner made this one for his next phone before he deleted the lost one.
    const { passkey } = await ok(register(next), 201);
    await ok(call("DELETE", `/v1/passkeys/${passkey.passkeyId}`, { cookie: web.cookie }), 204);
  });

  it("deletes the last passkey only with force=1 and ends its web sessions", async () => {
    await stepUp(web);
    const list = await ok(call("GET", "/v1/passkeys", { cookie: web.cookie }));
    expect(list.passkeys.length).toBe(1);
    const id = list.passkeys[0].passkeyId as string;
    const e = await fails(call("DELETE", `/v1/passkeys/${id}`, { cookie: web.cookie }), 409, "invalid_state");
    expect(e.details).toEqual({ state: "last_passkey" });
    await ok(call("DELETE", `/v1/passkeys/${id}?force=1`, { cookie: web.cookie }), 204);
    await fails(call("GET", "/v1/auth/me", { cookie: web.cookie }), 401, "unauthorized");
    // With no passkey left the admin token may mint setup codes again (auth.md §3).
    await ok(call("POST", "/v1/setup-codes", { token: dep.admin.token }, {}), 201);
  });
});
