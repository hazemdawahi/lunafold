// The routes of push notifications (push.md §7): who may call them, what they take and answer, what ends an address (a
// logout, a revocation, its passkey, a recovery, too long without a visit) and what does not (an expired sign-in).
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { DAY_MS, HOUR_MS } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { call, cookieOf, fails, ok, type Json, type Web } from "./helpers/client.ts";
import { SoftAuthenticator } from "./helpers/authenticator.ts";
import { expectFits, inApp, PushBed, type Browser } from "./helpers/push.ts";

const bed = new PushBed();
const web = () => ({ cookie: bed.web.cookie });
const ids = async (): Promise<string[]> => (await bed.status()).addresses.map((a: Json) => a.pushId);
const add = (b: unknown, who: Json = web(), headers: Record<string, string> = {}) => call("POST", "/v1/push/addresses", who, b, headers);

/** A new sign-in with the bed's passkey, or with another one. */
async function login(auth = bed.web.auth): Promise<Web> {
  const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response: await auth.assert(o.optionsJSON) });
  const cookie = cookieOf(res)!;
  await ok(res);
  return { cookie, auth };
}

async function steppedUp(w: Web): Promise<Web> {
  const o = await ok(call("POST", "/v1/auth/login/options", { cookie: w.cookie }, { stepUp: true }));
  await ok(call("POST", "/v1/auth/login/verify", { cookie: w.cookie }, { ceremonyId: o.ceremonyId, response: await w.auth.assert(o.optionsJSON) }));
  return w;
}

beforeAll(() => bed.open());
beforeEach(async () => {
  bed.web = await login(); // the clock moves by months here
  await inApp((app) => app.run(() => void app.notify.sender.drop(() => true)));
});
afterAll(() => bed.close());

describe("who may (auth.md §12)", () => {
  it("only a web session, with the page's Origin and header", async () => {
    const browser = await bed.push.browser();
    const id = await bed.turnOn(browser);
    const routes: [string, string, unknown][] = [
      ["GET", "/v1/push", undefined],
      ["PATCH", "/v1/push", { waits: false }],
      ["POST", "/v1/push/addresses", browser],
      ["DELETE", `/v1/push/addresses/${id}`, undefined],
      ["POST", "/v1/push/test", { pushId: id }],
    ];
    for (const [method, path, body] of routes) {
      await fails(call(method, path, {}, body), 401, "unauthorized");
      for (const token of [bed.dep.laptop.token, bed.dep.machine.token, bed.dep.admin.token]) await fails(call(method, path, { token }, body), 403, "forbidden");
      await fails(call(method, path, { ...web(), origin: "https://evil.example" }, body), 403, "origin_mismatch");
      if (method !== "GET") await fails(call(method, path, { ...web(), csrf: false }, body), 403, "csrf_required");
    }
    expect(await bed.status()).toMatchObject({ waits: true, addresses: [{ pushId: id }] });
    expect(bed.push.got).toEqual([]);
  });
});

describe("the key", () => {
  it("is made once, also when two pages ask for the first one together, and stays", async () => {
    const keys = await inApp(async (app) => {
      app.db.deleteMeta("push_key");
      return Promise.all([app.notify.sender.publicKey(), app.notify.sender.publicKey(), app.notify.sender.publicKey()]);
    });
    expect(new Set(keys).size).toBe(1);
    await bed.restart();
    expect((await bed.status()).publicKey).toBe(keys[0]);
    bed.push.publicKey = keys[0]!;
  });
});

describe("addresses", () => {
  it("takes a browser's address, updates it when it comes again, and never shows it", async () => {
    const browser = await bed.push.browser();
    const headers = { "User-Agent": "Mozilla/5.0 (iPhone)" + "x".repeat(300) };
    // `PushSubscription.toJSON()` has an expirationTime too: a field the hub does not know is ignored.
    const first = await ok(add({ ...browser, expirationTime: null }, web(), headers), 201);
    expectFits(first, "PushAddress");
    expect(first).toEqual({ pushId: first.pushId, userAgent: headers["User-Agent"].slice(0, 200), seenAt: bed.clock.t });
    const status = await bed.status();
    expectFits(status, "PushStatus");
    expect(status.addresses).toEqual([first]);
    // Again on the same day: nothing changed, so no row is written. A day later it was seen again.
    const written = () => inApp((app) => app.db.takeRowsWritten());
    await written();
    bed.clock.t += DAY_MS - HOUR_MS;
    bed.web = await login();
    await ok(add(browser, web(), headers));
    await written();
    expect(await ok(add(browser, web(), headers))).toEqual(first);
    expect(await written()).toBe(0);
    bed.clock.t += HOUR_MS;
    expect(await ok(add(browser, web(), headers))).toEqual({ ...first, seenAt: bed.clock.t });
    // New keys at the same endpoint belong to the same browser.
    const { keys } = await bed.push.browser();
    expect((await ok(add({ endpoint: browser.endpoint, keys }, web(), headers))).pushId).toBe(first.pushId);
    expect(await inApp((app) => app.notify.sender.get(first.pushId)?.p256dh)).toBe(keys.p256dh);
    // A new address can outlive the sign-in that added it, so the owner is told of it, once.
    const told = await inApp((app) => app.warnings.list(bed.clock.t).filter((w) => w.details?.["pushId"] === first.pushId));
    expect(told).toEqual([{ code: "security_event", message: "Security event: push_address_added", details: { event: "push_address_added", pushId: first.pushId }, deviceId: null }]);
  });

  it("turned off from another browser it gets nothing more, and its id waits there until that browser has come for it", async () => {
    const phone = await bed.push.browser();
    const id = await bed.turnOn(phone);
    const here = await bed.turnOn(await bed.push.browser());
    const off = (pushId: string) => call("DELETE", `/v1/push/addresses/${pushId}?off=1`, web());
    expect((await off(id)).status).toBe(204);
    const status = await bed.status();
    expectFits(status, "PushStatus");
    expect([status.addresses.map((a: Json) => a.pushId), status.removed]).toEqual([[here], [id]]);
    await fails(call("POST", "/v1/push/test", web(), { pushId: id }), 404, "not_found");
    await fails(off(id), 404, "not_found");
    await fails(off("psh_unknown"), 404, "not_found");
    // That browser opens Lunafold, finds its id, turns itself off and takes the id away.
    expect((await call("DELETE", `/v1/push/addresses/${id}`, web())).status).toBe(204);
    expect((await bed.status()).removed).toEqual([]);
    // One that no browser comes for goes like an address that nobody opens.
    expect((await off(here)).status).toBe(204);
    bed.clock.t += (DEFAULTS.pushAddressIdleDays - 1) * DAY_MS;
    await bed.alarm();
    bed.web = await login();
    expect((await bed.status()).removed).toEqual([here]);
    bed.clock.t += DAY_MS + HOUR_MS;
    await bed.alarm();
    expect(await bed.status()).toMatchObject({ addresses: [], removed: [] });
  });

  it("refuses an unknown push host and keys that are none", async () => {
    const good = await bed.push.browser();
    const field = async (b: unknown) => (await fails(add(b), 422, "invalid_request")).details.field;
    for (const endpoint of ["https://evil.example/x", "https://web.push.apple.com.evil.example/x", "http://fcm.googleapis.com/x", "https://169.254.169.254/x", "", 7, undefined]) expect(await field({ ...good, endpoint })).toBe("endpoint");
    expect(await field({ endpoint: good.endpoint })).toBe("keys");
    const off = "B" + "A".repeat(86); // 65 bytes, but no point on the curve
    for (const p256dh of [off, "BAAA", good.keys.p256dh + "=", "", undefined]) expect(await field({ ...good, keys: { ...good.keys, p256dh } })).toBe("p256dh");
    for (const auth of ["short", good.keys.auth + "AA", "", undefined]) expect(await field({ ...good, keys: { ...good.keys, auth } })).toBe("auth");
    expect(await ids()).toEqual([]);
    expect(bed.push.got).toEqual([]);
  });

  it("keeps at most pushAddressesMax: one more takes the place of the one seen the longest ago", async () => {
    const browsers: Browser[] = [];
    const known: string[] = [];
    for (let i = 0; i < DEFAULTS.pushAddressesMax; i++) {
      browsers.push(await bed.push.browser());
      known.push(await bed.turnOn(browsers[i]!));
      bed.clock.t += 1000;
    }
    bed.clock.t += DAY_MS;
    bed.web = await login();
    await bed.turnOn(browsers[0]!); // opened again today, so the second one is the oldest now
    const extra = await bed.turnOn(await bed.push.browser());
    expect(await ids()).toEqual([known[0], ...known.slice(2), extra]);
  });

  it("goes with its DELETE", async () => {
    const id = await bed.turnOn(await bed.push.browser());
    const other = await bed.turnOn(await bed.push.browser());
    expect((await call("DELETE", `/v1/push/addresses/${id}`, web())).status).toBe(204);
    expect(await ids()).toEqual([other]);
    await fails(call("DELETE", `/v1/push/addresses/${id}`, web()), 404, "not_found");
  });

  it("goes after pushAddressIdleDays without a visit", async () => {
    const old = await bed.push.browser();
    await bed.turnOn(old);
    bed.clock.t += DAY_MS;
    bed.web = await login();
    const recent = await bed.turnOn(await bed.push.browser());
    bed.clock.t += (DEFAULTS.pushAddressIdleDays - 1) * DAY_MS;
    await bed.alarm();
    bed.web = await login();
    expect((await ids()).length).toBe(2);
    bed.clock.t += HOUR_MS;
    await bed.alarm();
    expect(await ids()).toEqual([recent]);
  });
});

describe("the sign-in behind an address (auth.md §5)", () => {
  it("takes it along when it ends by a logout or by a revocation, and only its own", async () => {
    const kept = await bed.turnOn(await bed.push.browser());
    const phone = await login();
    await bed.turnOn(await bed.push.browser(), phone);
    expect((await call("POST", "/v1/auth/logout", { cookie: phone.cookie }, {})).status).toBe(204);
    expect(await ids()).toEqual([kept]);
    const tablet = await login();
    await bed.turnOn(await bed.push.browser(), tablet);
    const { webSession } = await ok(call("GET", "/v1/auth/me", { cookie: tablet.cookie }));
    await steppedUp(bed.web);
    expect((await call("DELETE", `/v1/web-sessions/${webSession.webSessionId}`, web())).status).toBe(204);
    expect(await ids()).toEqual([kept]);
  });

  it("leaves it when it only expires, so that the phone goes on ringing; the next sign-in there takes it over", async () => {
    const browser = await bed.push.browser();
    const id = await bed.turnOn(browser);
    bed.clock.t += (DEFAULTS.webSessionTtlDays + 1) * DAY_MS;
    await bed.alarm(); // the hourly cleanup deletes the web session
    await fails(call("GET", "/v1/auth/me", web()), 401, "unauthorized");
    bed.web = await login();
    expect(await ids()).toEqual([id]);
    bed.push.got.length = 0;
    await bed.connect("laptop");
    await (await bed.session()).ask();
    expect((await bed.later(DEFAULTS.notifyDelayMs)).map((g) => g.endpoint)).toEqual([browser.endpoint]);
    expect(await bed.turnOn(browser)).toBe(id);
    expect((await call("POST", "/v1/auth/logout", web(), {})).status).toBe(204);
    bed.web = await login();
    expect(await ids()).toEqual([]);
    await bed.clean();
  });

  it("takes it along with its passkey, also when the session that sent it expired before", async () => {
    await steppedUp(bed.web);
    const options = await ok(call("POST", "/v1/auth/register/options", web(), {}));
    const auth = new SoftAuthenticator(env.LUNAFOLD_ORIGIN, env.LUNAFOLD_RP_ID);
    const { passkey } = await ok(call("POST", "/v1/auth/register/verify", web(), { ceremonyId: options.ceremonyId, response: await auth.register(options.optionsJSON), name: "Phone" }), 201);
    await bed.turnOn(await bed.push.browser(), await login(auth));
    bed.clock.t += (DEFAULTS.webSessionTtlDays + 1) * DAY_MS;
    await bed.alarm();
    bed.web = await steppedUp(await login());
    const kept = await bed.turnOn(await bed.push.browser());
    expect((await ids()).length).toBe(2);
    expect((await call("DELETE", `/v1/passkeys/${passkey.passkeyId}`, web())).status).toBe(204);
    expect(await ids()).toEqual([kept]);
  });
});

describe("the switches", () => {
  it("are on at first, change one at a time, and stay", async () => {
    expect(await bed.status()).toMatchObject({ waits: true, finished: true });
    expect(await ok(call("PATCH", "/v1/push", web(), { finished: false }))).toMatchObject({ waits: true, finished: false });
    await bed.restart();
    const both = await ok(call("PATCH", "/v1/push", web(), { waits: false }));
    expectFits(both, "PushStatus");
    expect(both).toMatchObject({ waits: false, finished: false });
    await ok(call("PATCH", "/v1/push", web(), { waits: true, finished: true }));
    for (const bad of [{}, { waits: "yes" }, { finished: null }, { other: true }]) await fails(call("PATCH", "/v1/push", web(), bad), 422, "invalid_request");
  });
});

describe("a test push", () => {
  it("goes out at once and once, and says how the push service answered", async () => {
    const browser = await bed.push.browser();
    const id = await bed.turnOn(browser);
    await bed.turnOn(await bed.push.browser());
    const test = () => ok(call("POST", "/v1/push/test", web(), { pushId: id }));
    const refused = async () => (await bed.status()).addresses.find((a: Json) => a.pushId === id).refused;
    bed.push.got.length = 0;
    const { last } = await bed.status();
    const answers: Json[] = [];
    for (const answer of [201, 503, 429, 400, 201, 410]) {
      bed.push.answer = () => new Response(null, { status: answer });
      answers.push(await test());
      expectFits(answers.at(-1), "PushTestResponse");
      if (answer === 400) expect(await refused()).toBe(true);
      if (answer === 201) expect(await refused()).toBeUndefined();
    }
    bed.push.answer = () => new Response(null, { status: 201 });
    expect(answers.map((a) => a.result)).toEqual(["sent", "unreachable", "unreachable", "refused", "sent", "gone"]);
    expect(bed.push.got.map((g) => [g.endpoint, g.title, g.says, g.navigate])).toEqual(answers.map(() => [browser.endpoint, "Lunafold", "Notifications work on this device.", "http://localhost:8787/#/"]));
    expect((await ids()).length).toBe(1);
    await fails(call("POST", "/v1/push/test", web(), { pushId: id }), 404, "not_found");
    await fails(call("POST", "/v1/push/test", web(), {}), 422, "invalid_request");
    expect((await bed.status()).last).toEqual(last); // a test is no ring
  });

  it("without an answer did not reach its push service", async () => {
    const id = await bed.turnOn(await bed.push.browser());
    bed.push.answer = () => Promise.reject(new DOMException("timed out", "TimeoutError"));
    expect(await ok(call("POST", "/v1/push/test", web(), { pushId: id }))).toEqual({ result: "unreachable" });
    bed.push.answer = () => new Response(null, { status: 201 });
  });
});

describe("a recovery (auth.md §6)", () => {
  it("deletes the key, the tokens and every address, and what the app would show", async () => {
    await bed.connect("laptop");
    await bed.turnOn(await bed.push.browser());
    await ok(call("POST", "/v1/admin-token-requests", { token: bed.dep.laptop.token }, { purpose: "x" }), 201);
    expect((await bed.later(DEFAULTS.notifyDelayMs)).length).toBe(1);
    const before = await bed.status();
    expect(before.last).not.toBeNull();
    const token = "lfb_" + "recovery-token-".padEnd(43, "0");
    await runInDurableObject(env.CONTROL.getByName("control"), async (instance) => {
      Object.assign((instance as unknown as { app: { env: Json } }).app.env, { LUNAFOLD_BOOTSTRAP_SHA256: await sha256Hex(token) });
    });
    const recovered = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: { name: "Test MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" } }), 201);
    expect(await bed.rings()).toEqual({});
    expect(await inApp((app) => ["push_key", "push_tokens", "push_last"].map((k) => app.db.getMeta(k)))).toEqual([null, null, null]);
    bed.web = await login();
    const after = await bed.status();
    expect(after).toMatchObject({ addresses: [], last: null });
    expect(after.publicKey).not.toBe(before.publicKey);
    expect(recovered.laptop.token).not.toBe(bed.dep.laptop.token);
  });
});
