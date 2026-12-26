// A new computer joins (auth.md §4.7, D-720 to D-727): the line and the proof, the number, the owner's yes, the device;
// what a stranger learns; two at the same instant; names; the end of every time; a recovery; and a flood. Real requests
// and sockets under a fake clock, and every test has a deployment of its own.
import { evictDurableObject, reset, runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS, parseJoin } from "../../contracts/ts/src/index.ts";
import { placeOf } from "../src/control/joins.ts";
import { setClock } from "../src/lib/clock.ts";
import { base64url, randomBytes, sha256Hex } from "../src/lib/crypto.ts";
import { SoftAuthenticator } from "./helpers/authenticator.ts";
import { BOOTSTRAP_TOKEN, ORIGIN, bootstrap, call, connect, cookieOf, device, fails, ok, stepUp, viewer, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";
import { JOINS, NewComputer, fits, joinComputer, openDoor, proveAccount, sayYes, setSecret, signed, typed } from "./helpers/join.ts";
import { inApp } from "./helpers/push.ts";

const MIN = 60_000;
const TTL = DEFAULTS.joinRequestTtlMs;
const REFUSED = { code: "code_invalid", message: "the code is unknown, used or expired", retryable: false };
const stub = () => env.CONTROL.getByName("control");
const clock = { t: 0 };
let dep: Deployment;
let web: Web;

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000; // ahead, so that no alarm comes by itself
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  await setSecret(undefined);
});
afterAll(() => setClock(null));

const status = (): Promise<Json> => ok(call("GET", "/v1/status", { cookie: web.cookie }));
const joins = async (): Promise<Json[]> => {
  const list: Json[] = (await status()).joins ?? [];
  for (const j of list) fits(j, "JoinRequest");
  return list;
};
const events = async (): Promise<string[]> => (await status()).warnings.filter((w: Json) => w.code === "security_event").map((w: Json) => w.details.event).filter((e: string) => e.startsWith("join"));
/** Their names, in no order: here several come in one millisecond. */
const laptops = async (): Promise<string[]> => (await status()).devices.filter((d: Json) => d.kind === "laptop").map((d: Json) => d.name).sort();
const rings = (id: string): Promise<boolean> => inApp((app) => app.notify.isOpen(`join:${id}`));
const later = async (ms: number): Promise<void> => {
  clock.t += ms;
  await runDurableObjectAlarm(stub());
};
const works = async (token: string): Promise<number> => (await call("GET", "/v1/status", { token })).status;
/** Every row of every table. */
const dump = (): Promise<string> =>
  inApp((app) => {
    const tables = app.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE '\\_cf%' ESCAPE '\\'");
    return tables.map((t) => `${t.name} ${JSON.stringify(app.db.all(`SELECT * FROM ${t.name}`))}`).join("\n");
  });
const asked = async (name?: string, who?: Who): Promise<NewComputer> => new NewComputer(name, who).asks({ door: await openDoor(web) });

describe("the whole way", () => {
  it("by the page's line: the card comes by itself, the number, the yes, the device, and its hello takes the card away", async () => {
    const page = (await viewer(web.cookie, ["status"])).peer;
    const shown = async () => (await page.wait((m) => m.type === "status.changed" && m.status.joins !== undefined, "a card")).status.joins;
    const code = await openDoor(web);
    const mac = await new NewComputer().asks({ door: code });
    expect(await shown()).toEqual([{ requestId: mac.id, via: "line", state: "asks", name: "MacBook-Air", os: "darwin", arch: "arm64", createdAt: clock.t, expiresAt: clock.t + TTL }]);
    expect(await mac.stands()).toEqual({ state: "asks", expiresAt: clock.t + TTL });
    expect(await rings(mac.id)).toBe(true);
    clock.t += 9 * MIN;
    expect(await sayYes(web, mac.id, mac.number)).toMatchObject({ state: "approved", expiresAt: clock.t + TTL });
    expect(await rings(mac.id)).toBe(false);
    expect((await shown())[0].state).toBe("approved");
    clock.t += 9 * MIN; // a yes counts ten minutes of its own
    const got = await mac.comesIn();
    expect(got).toMatchObject({ deploymentId: dep.deploymentId, place: null, plan: "paid", madeOn: "Test MacBook", device: { name: "MacBook-Air", kind: "laptop", primary: false, appVersion: "0.2.0" } });
    expect(got.space.spaceId).toBe(dep.space.spaceId);
    expect((await shown())[0]).toMatchObject({ state: "joined", deviceId: got.device.deviceId });
    const { peer, welcome } = await device(got.token, "laptop");
    expect(welcome).toMatchObject({ deviceId: got.device.deviceId, deviceName: "MacBook-Air" });
    await page.wait((m) => m.type === "status.changed" && m.status.joins === undefined, "no card");
    expect(await mac.stands()).toMatchObject({ state: "ended" });
    await fails(mac.come(), 410, "expired");
    expect(await works(got.token)).toBe(200);
    expect(await events()).toEqual(["join_door_created", "join_device_created"]);
    peer.close();
    page.close();
  });

  it("by the proof of the Cloudflare account, once", async () => {
    const accountProof = await proveAccount(clock.t);
    const mac = await new NewComputer().asks({ accountProof });
    expect(await joins()).toMatchObject([{ via: "account", state: "asks" }]);
    expect(await fails(new NewComputer("Other").tries({ accountProof }), 401, "code_invalid")).toEqual(REFUSED);
    await sayYes(web, mac.id, mac.number);
    await mac.comesIn();
    expect(await fails(new NewComputer().tries({ accountProof }), 401, "code_invalid")).toEqual(REFUSED);
  });

  it("the hub says that it takes a computer while it has a passkey, and makes no line without one", async () => {
    expect((await status()).connects).toEqual(["computer"]);
    const accountProof = await proveAccount(clock.t);
    const door = await openDoor(web);
    await inApp((app) => void app.db.run("DELETE FROM passkey"));
    expect((await status()).connects).toEqual([]);
    expect((await fails(call("POST", "/v1/join-doors", { cookie: web.cookie }, {}), 409, "invalid_state")).details).toEqual({ state: "no_passkey" });
    for (const by of [{ door }, { accountProof }]) expect((await fails(new NewComputer().tries(by), 409, "invalid_state")).details).toEqual({ state: "no_passkey" });
  });

  it("the passkey of the page that asks signs, not the oldest one", async () => {
    await stepUp(web);
    const o = await ok(call("POST", "/v1/auth/register/options", { cookie: web.cookie }, {}));
    const second = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
    await ok(call("POST", "/v1/auth/register/verify", { cookie: web.cookie }, { ceremonyId: o.ceremonyId, response: await second.register(o.optionsJSON) }), 201);
    const l = await ok(call("POST", "/v1/auth/login/options", {}, {}));
    const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: l.ceremonyId, response: await second.assert(l.optionsJSON) });
    const phone: Web = { cookie: cookieOf(res)!, auth: second };
    const mac = await asked();
    const options = await ok(typed(phone, mac.id, mac.number));
    fits(options, "LoginOptionsResponse");
    expect(options.optionsJSON.allowCredentials.map((c: Json) => c.id)).toEqual([second.id]);
    // The other page asks too: the first passkey's answer to the phone's question counts nowhere.
    await fails(signed(web, mac.id, options), 401, "unauthorized");
    await sayYes(phone, mac.id, mac.number);
    await mac.comesIn();
  });
});

describe("the door and the proof", () => {
  it("whatever is wrong with one gets the same answer", async () => {
    const at = clock.t;
    let n = 0;
    const wrong = async (by: { door: string } | { accountProof: string }) =>
      expect(await fails(new NewComputer("Stranger", { ip: `198.51.100.${++n}` }).tries(by), 401, "code_invalid"), JSON.stringify(by)).toEqual(REFUSED);
    await wrong({ door: "ABCD-EFGH" }); // no door is open
    const older = await openDoor(web);
    const newer = await openDoor(web);
    await wrong({ door: older });
    await wrong({ door: "what is this" });
    await new NewComputer().asks({ door: newer });
    await wrong({ door: newer });
    const old = await openDoor(web);
    clock.t += DEFAULTS.joinDoorTtlMs;
    await wrong({ door: old });
    clock.t = at;
    await wrong({ accountProof: await proveAccount(at, false) }); // the hub has no secret
    await setSecret("");
    await wrong({ accountProof: await proveAccount(at, false) });
    await proveAccount(at);
    await wrong({ accountProof: await proveAccount(at, false) }); // the secret is another one's
    await wrong({ accountProof: "lfj_1_x" });
    await wrong({ accountProof: await proveAccount(at - 11 * MIN) });
    await wrong({ accountProof: await proveAccount(at + 11 * MIN) });
    await setSecret(await sha256Hex("lfj_x"));
    await wrong({ accountProof: "lfj_x" });
    expect(await joins()).toHaveLength(1);
    await new NewComputer("Slow").asks({ accountProof: await proveAccount(at - 9 * MIN) });
    await new NewComputer("Fast").asks({ accountProof: await proveAccount(at + 9 * MIN) });
  });

  it("five wrong codes close a door, four do not, and it takes the code as somebody types it", async () => {
    const guess = async (times: number, from: number) => {
      for (let i = 0; i < times; i++) await fails(new NewComputer("Guess", { ip: `198.51.100.${from + i}` }).tries({ door: "AAAA-AAAA" }), 401, "code_invalid");
    };
    let code = await openDoor(web);
    await guess(DEFAULTS.joinDoorMaxTries - 1, 0);
    await new NewComputer().asks({ door: code.toLowerCase().replace("-", " ") });
    code = await openDoor(web);
    await guess(DEFAULTS.joinDoorMaxTries, 20);
    await fails(new NewComputer("Mac").tries({ door: code }), 401, "code_invalid");
  });

  it("an address over its limit closes no more lines", async () => {
    const guess = () => new NewComputer("Guess", { ip: "198.51.100.7" }).tries({ door: "AAAA-AAAA" });
    for (let line = 0; line < DEFAULTS.codeFailuresMax / DEFAULTS.joinDoorMaxTries; line++) {
      const door = await openDoor(web);
      for (let i = 0; i < DEFAULTS.joinDoorMaxTries; i++) await fails(guess(), 401, "code_invalid");
      await fails(new NewComputer().tries({ door }), 401, "code_invalid");
    }
    const door = await openDoor(web);
    for (let i = 0; i < 4 * DEFAULTS.joinDoorMaxTries; i++) await fails(guess(), 429, "rate_limited");
    await new NewComputer().asks({ door });
  });

  it("a second computer shows the line that the first one used: the owner's card says so, and the second learns nothing", async () => {
    const page = (await viewer(web.cookie, ["status"])).peer;
    const door = await openDoor(web);
    const accountProof = await proveAccount(clock.t);
    await new NewComputer("First").asks({ door });
    expect((await joins())[0]).not.toHaveProperty("lineUsedTwice");
    for (let i = 0; i < 2; i++) expect(await fails(new NewComputer("Second", { ip: "192.0.2.51" }).tries({ door }), 401, "code_invalid")).toEqual(REFUSED);
    await page.wait((m) => m.type === "status.changed" && m.status.joins?.[0].lineUsedTwice === true, "a card that says so");
    // Only a line can be read from a screen by somebody else.
    clock.t += 1;
    await new NewComputer("Account").asks({ accountProof });
    await fails(new NewComputer("Second").tries({ accountProof }), 401, "code_invalid");
    expect((await joins()).map((j) => [j.name, j.lineUsedTwice])).toEqual([["Account", undefined], ["First", true]]);
    page.close();
  });

  it("two computers use one door at the same instant: one gets in, and only that one hears its answer again", async () => {
    const door = await openDoor(web);
    const [a, b] = [new NewComputer("A"), new NewComputer("B", { ip: "192.0.2.51" })];
    const bodies = [a.body(await a.pick(), { door }), b.body(await b.pick(), { door })];
    const ask = (i: number) => call("POST", JOINS, {}, bodies[i]);
    const both = await Promise.all([ask(0), ask(1)]);
    expect(both.map((r) => r.status).sort()).toEqual([201, 401]);
    const first = both.findIndex((r) => r.status === 201);
    const { requestId } = await ok(both[first]!, 201);
    // The answer was lost on its way.
    expect((await ok(ask(first), 201)).requestId).toBe(requestId);
    await fails(ask(1 - first), 401, "code_invalid");
    expect(await joins()).toHaveLength(1);
  });

  it("three may wait at one time, and an answer that is not a 201 uses up nothing", async () => {
    const waiting = [await asked("One")];
    clock.t += MIN;
    waiting.push(await asked("Two"));
    clock.t += 1;
    await asked("Three");
    expect((await joins()).map((j) => j.name)).toEqual(["Three", "Two", "One"]);
    const door = await openDoor(web);
    const accountProof = await proveAccount(clock.t);
    const full = async (by: { door: string } | { accountProof: string }) => {
      const res = await new NewComputer("Four").tries(by);
      expect(res.headers.get("Retry-After")).toBe(String(9 * 60));
      expect((await fails(res, 429, "rate_limited")).retryAfterMs).toBe(9 * MIN - 1);
    };
    await full({ door });
    await full({ accountProof });
    await ok(call("POST", `${JOINS}/${waiting[0]!.id}/deny`, { cookie: web.cookie }, {}), 204);
    await inApp((app) => void app.db.run("UPDATE ns SET total_bytes = 5000 WHERE kind = 'space'"));
    const small = await fails(new NewComputer("Four", {}, { roomBytes: 4999 }).tries({ door }), 409, "invalid_state");
    expect(small).toEqual({ code: "invalid_state", message: expect.any(String), retryable: false, details: { state: "disk_too_small" } });
    await new NewComputer("Four", {}, { roomBytes: 5000 }).asks({ door });
    await ok(call("POST", `${JOINS}/${waiting[1]!.id}/deny`, { cookie: web.cookie }, {}), 204);
    await new NewComputer("Five").asks({ accountProof });
  });
});

describe("who may call what", () => {
  it("each route takes its own callers", async () => {
    const mac = await asked();
    const other = await asked("Second");
    const { password } = (await stepUp(web), await ok(call("POST", "/v1/app-passwords", { cookie: web.cookie }, { name: "Files" }), 201));
    const machine = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "machine", name: "box" }), 201);
    const callers: Record<string, Who> = {
      nobody: {}, laptop: { token: dep.laptop.token }, machine: { token: machine.token }, admin: { token: dep.admin.token },
      stranger: { token: `lfd_${base64url(randomBytes(32))}` }, app: { basic: `x:${password}` }, web: { cookie: web.cookie }, noCsrf: { cookie: web.cookie, csrf: false },
    };
    const codes = async (method: string, path: string, body?: unknown) => {
      const out: Record<string, string> = {};
      for (const [who, as] of Object.entries(callers)) {
        const res = await call(method, path, { ...as, ip: "203.0.113.9" }, body);
        out[who] = `${res.status} ${((await res.json().catch(() => null)) as Json)?.error?.code ?? "ok"}`;
      }
      return out;
    };
    const onlyWeb = (web: string) => ({
      nobody: "401 unauthorized", laptop: "403 forbidden", machine: "403 forbidden", admin: "403 forbidden", stranger: "401 unauthorized", app: "401 unauthorized", web, noCsrf: "403 csrf_required",
    });
    const all = (code: string) => Object.fromEntries(Object.keys(callers).map((who) => [who, code]));
    expect(await codes("POST", "/v1/join-doors", {})).toEqual(onlyWeb("201 ok"));
    expect(await codes("POST", `${JOINS}/${mac.id}/yes/options`, { number: "123" })).toEqual(onlyWeb("200 ok"));
    expect(await codes("POST", `${JOINS}/${mac.id}/yes`, { ceremonyId: "cer_x", response: { id: "x" } })).toEqual(onlyWeb("409 invalid_state"));
    expect(await codes("POST", `${JOINS}/${other.id}/deny`, {})).toEqual(onlyWeb("204 ok"));
    expect(await codes("GET", `${JOINS}/${mac.id}`)).toEqual(all("200 ok"));
    // Whoever calls these, only what is in the body counts.
    const { claim } = mac;
    expect(await codes("POST", `${JOINS}/${mac.id}/device`, { claim })).toEqual(all("409 invalid_state"));
    await setSecret(undefined);
    const wrong = async (path: string, body: Json) => {
      await inApp((app) => void app.db.run("DELETE FROM rate"));
      expect(await codes("POST", path, body), path).toEqual(all("401 code_invalid"));
    };
    const hashes = { claimSha256: "a".repeat(64), numberSha256: "b".repeat(64) };
    const stranger = base64url(randomBytes(32));
    await wrong(JOINS, new NewComputer().body(hashes, { accountProof: "lfj_x" }));
    for (const id of [mac.id, "jrq_unknown"]) {
      await wrong(`${JOINS}/${id}/device`, { claim: stranger });
      await wrong(`${JOINS}/${id}/withdraw`, { claim: stranger });
      await wrong(`${JOINS}/${id}/again`, { claim: stranger, ...hashes });
    }
    await fails(call("GET", `${JOINS}/jrq_unknown`), 404, "not_found");
    for (const path of ["yes/options", "deny"]) await fails(call("POST", `${JOINS}/jrq_unknown/${path}`, { cookie: web.cookie }, { number: "123" }), 404, "not_found");
    // A line needs a fresh touch of the passkey; the yes and the no do not.
    clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
    await fails(call("POST", "/v1/join-doors", { cookie: web.cookie }, {}), 403, "step_up_required");
    await ok(typed(web, mac.id, mac.number));
  });

  it("refuses a body that does not fit, also a name with letters that do not show", async () => {
    const door = await openDoor(web);
    const mac = new NewComputer();
    const good: Json = mac.body(await mac.pick(), { door });
    const bad: Json[] = [
      ...["", "Mac\u0000", "Mac\nBook", "Mac\u202eriA", "\u200fMac", "\u2066Mac\u2069", "Mac\u200bBook", "Männer", "<b>Mac</b>", "x".repeat(33), 7].map((name) => ({ name })),
      ...["Your Mac. Type 482", " Mac", "Mac ", "Mac\u00a0Book", "Mac."].map((name) => ({ name })), // none that reads like a sentence of the page
      { os: "freebsd" }, { os: "Windows" }, { arch: "riscv" }, { appVersion: "new" }, { claimSha256: "A".repeat(64) }, { numberSha256: "482" }, { roomBytes: -1 }, { roomBytes: "1" }, { door: 5 },
      { accountProof: "lfj_x" }, { door: undefined },
    ];
    for (const change of bad) await fails(call("POST", JOINS, {}, { ...good, ...change }), 422, "invalid_request");
    expect(await joins()).toEqual([]);
    const { requestId } = await ok(call("POST", JOINS, {}, good), 201);
    for (const number of ["12", "1234", "12a", 123, " 12", undefined, "١٢٣"]) await fails(call("POST", `${JOINS}/${requestId}/yes/options`, { cookie: web.cookie }, { number }), 422, "invalid_request");
  });

  it("takes a Windows PC like any other computer", async () => {
    const pc = await new NewComputer("Desk-PC", undefined, { os: "windows", arch: "amd64" }).asks({ door: await openDoor(web) });
    expect(await joins()).toMatchObject([{ name: "Desk-PC", os: "windows", arch: "amd64" }]);
    await sayYes(web, pc.id, pc.number);
    const { device: d } = await pc.comesIn();
    expect((await status()).devices.find((x: Json) => x.deviceId === d.deviceId)).toMatchObject({ kind: "laptop", os: "windows", arch: "amd64" });
  });

  it("keeps and shows no code, proof, claim or token, and no hash in the status", async () => {
    const said: string[] = [];
    const real = { log: console.log, warn: console.warn, error: console.error };
    for (const k of ["log", "warn", "error"] as const) console[k] = (...a: unknown[]) => void said.push(a.map(String).join(" "));
    try {
      const door = await openDoor(web);
      const accountProof = await proveAccount(clock.t);
      const byLine = await new NewComputer("Line").asks({ door });
      const byProof = await new NewComputer("Proof").asks({ accountProof });
      const wrong = byProof.number === "111" ? "222" : "111";
      await sayYes(web, byProof.id, wrong);
      const claims = [byLine.claim, byProof.claim];
      await ok(byProof.again());
      await sayYes(web, byLine.id, byLine.number);
      const { token } = await byLine.comesIn();
      const secrets = [door, door.replace("-", ""), accountProof, ...claims, byProof.claim, token];
      const [stored, shown] = [await dump(), JSON.stringify(await status())];
      const hashes = await Promise.all(secrets.map((s) => sha256Hex(s)));
      for (const s of secrets) for (const text of [stored, shown, said.join("\n")]) expect(text).not.toContain(s);
      for (const h of hashes) expect(shown).not.toContain(h);
      // Of the number on a screen the hub has nothing but the hash with its claim, before somebody types it.
      expect(await inApp((app) => JSON.parse(app.db.one<{ data: string }>("SELECT data FROM joins WHERE id = ?", byProof.id)!.data))).toEqual({
        requestId: byProof.id, via: "account", name: "Proof", os: "darwin", arch: "arm64", appVersion: "0.2.0", key: await sha256Hex(accountProof), numbers: 2, wrong: 1,
        createdAt: clock.t, after: 1, expiresAt: clock.t + TTL, before: await sha256Hex(claims[1]!), claimSha256: await sha256Hex(byProof.claim), numberSha256: await sha256Hex(`${byProof.claim}:${byProof.number}`),
      });
      await joins();
    } finally {
      Object.assign(console, real);
    }
  });
});

describe("the number", () => {
  const other = (n: string) => String((Number(n) + 1) % 1000).padStart(3, "0");

  it("a wrong one makes no device; the next one is in the same request; the third wrong one is the last", async () => {
    const mac = await asked();
    for (const wrongNumbers of [1, 2]) {
      await sayYes(web, mac.id, other(mac.number));
      expect(await mac.checks()).toBe(false);
      expect((await ok(mac.again())).requestId).toBe(mac.id);
      expect(await joins()).toMatchObject([{ state: "asks", wrongNumbers }]);
      expect(await mac.stands()).toEqual({ state: "asks", expiresAt: clock.t + TTL });
    }
    await sayYes(web, mac.id, other(mac.number));
    await fails(mac.again(), 410, "expired");
    expect(await joins()).toMatchObject([{ state: "wrong_number", wrongNumbers: 3 }]);
    expect((await mac.stands()).state).toBe("ended");
    expect((await fails(typed(web, mac.id, "123"), 409, "invalid_state")).details).toEqual({ state: "wrong_number" });
    expect(await laptops()).toEqual(["Test MacBook"]);
    expect((await events()).filter((e) => e === "join_wrong_number")).toHaveLength(1); // one instant, one line in the list
    await later(TTL);
    expect(await joins()).toEqual([]);
  });

  it("after a wrong one the right one lets it in", async () => {
    const mac = await asked();
    await sayYes(web, mac.id, other(mac.number));
    await ok(mac.again());
    await sayYes(web, mac.id, mac.number);
    expect((await fails(mac.again(), 409, "invalid_state")).details).toEqual({ state: "approved" });
  });

  it("a computer that shows its claim after a wrong number gets nothing, and its request is over", async () => {
    const mac = await asked();
    expect((await fails(mac.come(), 409, "invalid_state")).details).toEqual({ state: "asks" });
    await sayYes(web, mac.id, other(mac.number));
    for (let i = 0; i < 2; i++) expect((await fails(mac.come(), 409, "invalid_state")).details).toEqual({ state: "wrong_number" });
    expect(await joins()).toMatchObject([{ state: "wrong_number", wrongNumbers: 1 }]);
    await fails(mac.again(), 410, "expired");
    expect(await laptops()).toEqual(["Test MacBook"]);
  });

  it("the answer to a number was lost: the same words again get the same answer, and count once", async () => {
    const mac = await asked();
    await sayYes(web, mac.id, other(mac.number));
    const body = { claim: mac.claim, ...(await mac.pick()) };
    const again = () => call("POST", `${JOINS}/${mac.id}/again`, {}, body);
    expect(await ok(again())).toEqual(await ok(again()));
    expect(await joins()).toMatchObject([{ state: "asks", wrongNumbers: 1 }]);
  });

  it("while it asks the number stays: another one is refused", async () => {
    const mac = await asked();
    for (let i = 0; i < 2; i++) expect((await fails(mac.again(), 409, "invalid_state")).details).toEqual({ state: "asks" });
    await sayYes(web, mac.id, mac.number);
    await mac.comesIn();
  });

  it("a yes for the number before does not count for the new one, and the page may ask for that one at once", async () => {
    const mac = await asked();
    clock.t += TTL - MIN;
    const late = await ok(typed(web, mac.id, mac.number));
    const kept = await inApp((app) => app.db.one<{ data: string; created_at: number }>("SELECT * FROM ceremony WHERE id = ?", late.ceremonyId)!);
    clock.t += MIN;
    await ok(mac.again()); // nobody had answered, and his face comes now
    const before = await dump();
    expect((await fails(signed(web, mac.id, late), 409, "invalid_state")).details).toEqual({ state: "asks" });
    expect(await dump()).toBe(before); // and it is no failed sign-in
    // Also when it was on its way already: here the ceremony is still there, as if the page had been faster.
    await inApp((app) => void app.db.run("INSERT INTO ceremony (id, created_at, data) VALUES (?, ?, ?)", late.ceremonyId, kept.created_at, kept.data));
    expect((await fails(signed(web, mac.id, late), 409, "invalid_state")).details).toEqual({ state: "asks" });
    expect((await mac.stands()).state).toBe("asks");
    await sayYes(web, mac.id, mac.number);
    await mac.comesIn();
  });

  it("a number that somebody learned from his own request opens nothing, and the computer that made it comes in with it", async () => {
    // A stranger was first with the owner's line. The owner takes the stranger's card for the one of his own computer.
    const stranger = await asked("MacBook-Air", { ip: "203.0.113.66" });
    clock.t += MIN;
    const mine = await asked();
    await sayYes(web, stranger.id, mine.number);
    const learned = parseJoin((await stranger.stands()).yes.statement)!.number;
    expect(learned).toBe(mine.number);
    await ok(stranger.again(learned));
    await sayYes(web, stranger.id, mine.number); // the owner's computer still shows it, so he types it once more
    expect((await fails(stranger.come(), 409, "invalid_state")).details).toEqual({ state: "wrong_number" });
    // Nor does a new request with it.
    const another = await new NewComputer("MacBook-Air", { ip: "203.0.113.66" }).asks({ door: await openDoor(web) }, learned);
    await sayYes(web, another.id, mine.number);
    expect((await fails(another.come(), 409, "invalid_state")).details).toEqual({ state: "wrong_number" });
    expect(await laptops()).toEqual(["Test MacBook"]);
    await sayYes(web, mine.id, mine.number);
    await mine.comesIn();
    expect(await laptops()).toEqual(["MacBook-Air", "Test MacBook"]);
    // Long after it left every screen it is a number like any other.
    clock.t += 2 * DEFAULTS.joinNumbersMax * TTL;
    const pc = await new NewComputer("PC").asks({ door: await openDoor(web) }, learned);
    await sayYes(web, pc.id, learned);
    await pc.comesIn();
  });

  it("a yes counts for its own request alone, and no sign-in is one", async () => {
    const [mac, pc] = [await asked("Mac"), await asked("PC")];
    const options = await ok(typed(web, mac.id, mac.number));
    await fails(signed(web, pc.id, options), 422, "invalid_request");
    const o = await ok(call("POST", "/v1/auth/login/options", { cookie: web.cookie }, { stepUp: true }));
    expect((await fails(signed(web, mac.id, o), 409, "invalid_state")).details).toEqual({ state: "asks" });
    const join = await ok(typed(web, mac.id, mac.number));
    await fails(call("POST", "/v1/auth/login/verify", { cookie: web.cookie }, { ceremonyId: join.ceremonyId, response: await web.auth.assert(join.optionsJSON) }), 401, "unauthorized");
    expect((await joins()).map((j) => j.state)).toEqual(["asks", "asks"]);
  });
});

describe("two at the same instant", () => {
  it("two yeses: one counts", async () => {
    const mac = await asked();
    const both = [await ok(typed(web, mac.id, mac.number)), await ok(typed(web, mac.id, "000"))];
    const answers = await Promise.all(both.map((o) => signed(web, mac.id, o)));
    expect(answers.filter((r) => r.status === 200)).toHaveLength(1);
    const second = answers.find((r) => r.status !== 200)!;
    expect([401, 409]).toContain(second.status); // its ceremony ended, or it came to a request that is answered
    expect(await joins()).toMatchObject([{ state: "approved" }]);
  });

  it("a yes and a no: whichever is first, a no stays a no until the device is made", async () => {
    for (const order of ["yes first", "no first"]) {
      const mac = await asked();
      const o = await ok(typed(web, mac.id, mac.number));
      const no = () => call("POST", `${JOINS}/${mac.id}/deny`, { cookie: web.cookie }, {});
      const [a, b] = order === "yes first" ? await Promise.all([signed(web, mac.id, o), no()]) : (await Promise.all([no(), signed(web, mac.id, o)])).reverse();
      expect(b!.status).toBe(204);
      expect([200, 401, 409]).toContain(a!.status);
      expect((await mac.stands()).state).toBe("denied");
      expect((await fails(mac.come(), 409, "invalid_state")).details).toEqual({ state: "denied" });
      expect((await fails(mac.again(), 409, "invalid_state")).details).toEqual({ state: "denied" });
      expect(await joins()).toEqual([]);
      expect(await rings(mac.id)).toBe(false);
      await ok(no(), 204);
    }
    expect(await laptops()).toEqual(["Test MacBook"]);
  });

  it("a no and the claim: the device is made, or it never is", async () => {
    const mac = await asked();
    await sayYes(web, mac.id, mac.number);
    const [come, no] = await Promise.all([mac.come(), call("POST", `${JOINS}/${mac.id}/deny`, { cookie: web.cookie }, {})]);
    expect([`${come.status} ${no.status}`]).toEqual([come.status === 201 ? "201 409" : "409 204"]);
    expect(await laptops()).toHaveLength(come.status === 201 ? 2 : 1);
  });

  it("the end of the ten minutes and a yes", async () => {
    const mac = await asked();
    clock.t += TTL - 1;
    const o = await ok(typed(web, mac.id, mac.number));
    clock.t += 1;
    await fails(signed(web, mac.id, o), 410, "expired");
    await fails(typed(web, mac.id, mac.number), 410, "expired");
    await fails(mac.come(), 410, "expired");
    expect((await mac.stands()).state).toBe("ended");
    expect(await joins()).toEqual([]);
    const quick = await asked("Quick");
    clock.t += TTL - 1;
    await sayYes(web, quick.id, quick.number);
    clock.t += TTL - 1;
    await quick.comesIn();
    const slow = await asked("Slow");
    await sayYes(web, slow.id, slow.number);
    clock.t += TTL;
    await fails(slow.come(), 410, "expired");
    expect(await laptops()).toEqual(["Quick", "Test MacBook"]);
  });

  it("the same claim twice is one device; the newer token ends the one before; the hello ends the claim", async () => {
    const mac = await asked();
    await sayYes(web, mac.id, mac.number);
    const both = await Promise.all([mac.come(), mac.come()]);
    const [a, b] = [await ok(both[0]!, 201), await ok(both[1]!, 201)];
    expect(a.device.deviceId).toBe(b.device.deviceId);
    expect([await works(a.token), await works(b.token)].sort()).toEqual([200, 401]);
    const c = await mac.comesIn(); // the yes is still there for a run that starts again
    expect([await works(a.token), await works(b.token), await works(c.token)]).toEqual([401, 401, 200]);
    expect((await fails(mac.again(), 409, "invalid_state")).details).toEqual({ state: "joined" });
    (await device(c.token, "laptop")).peer.close();
    await fails(mac.come(), 410, "expired");
    expect(await works(c.token)).toBe(200);
    expect(await laptops()).toEqual(["MacBook-Air", "Test MacBook"]);
    expect((await events()).filter((e) => e === "join_device_created")).toHaveLength(1);
  });

  it("two computers stop asking for the same request: nothing is left, and one that is in stays", async () => {
    const mac = await asked();
    const stop = (claim = mac.claim) => call("POST", `${JOINS}/${mac.id}/withdraw`, {}, { claim });
    expect((await Promise.all([stop(), stop()])).map((r) => r.status).sort()).toEqual([204, 401]);
    expect(await joins()).toEqual([]);
    expect(await rings(mac.id)).toBe(false);
    await fails(typed(web, mac.id, mac.number), 404, "not_found");
    const pc = await asked("PC");
    await sayYes(web, pc.id, pc.number);
    const { token } = await pc.comesIn();
    expect((await fails(call("POST", `${JOINS}/${pc.id}/withdraw`, {}, { claim: pc.claim }), 409, "invalid_state")).details).toEqual({ state: "joined" });
    expect(await works(token)).toBe(200);
  });
});

describe("names", () => {
  it("two computers never have one name", async () => {
    const long = "x".repeat(32);
    await ok(call("PATCH", `/v1/devices/${dep.laptop.device.deviceId}`, { cookie: web.cookie }, { name: "First-Mac" }));
    const names: string[] = [];
    for (const name of ["MacBook-Air", "MacBook-Air", "MacBook-Air", long, long, "First-Mac"]) names.push((await joinComputer(web, name)).device.name);
    expect(names).toEqual(["MacBook-Air", "MacBook-Air 2", "MacBook-Air 3", long, `${"x".repeat(30)} 2`, "First-Mac 2"]);
    expect(new Set(await laptops()).size).toBe(7);
  });

  it("a computer that shows the key it had before is in the list once: the device that it was goes with the yes", async () => {
    const first = await joinComputer(web);
    (await device(first.token, "laptop")).peer.close();
    const pc = await joinComputer(web, "PC");
    const mac = await asked();
    await fails(mac.come(mac.claim, first.token), 409, "invalid_state"); // no yes yet
    await sayYes(web, mac.id, mac.number);
    await fails(mac.come("somebody else's", pc.token), 401, "code_invalid");
    expect(await works(first.token)).toBe(200);
    const got = await ok(mac.come(mac.claim, first.token), 201);
    expect(got.device.name).toBe("MacBook-Air");
    expect(got.device.deviceId).not.toBe(first.device.deviceId);
    expect((await fails(call("GET", "/v1/status", { token: first.token }), 401, "unauthorized")).details).toEqual({ reason: "revoked" });
    // The answer was lost, and the run that starts again shows the key that it just got. A key of nobody changes nothing.
    const twice = await ok(mac.come(mac.claim, got.token), 201);
    expect((await ok(mac.come(mac.claim, "lfd_nobody"), 201)).device.deviceId).toBe(twice.device.deviceId);
    expect(twice.device.deviceId).toBe(got.device.deviceId);
    expect(await laptops()).toEqual(["MacBook-Air", "PC", "Test MacBook"]);
    expect(await works(pc.token)).toBe(200);
  });

  it("a device that never said hello goes ten minutes later, when one with its name comes in", async () => {
    const lost = await joinComputer(web);
    clock.t += TTL - 1;
    expect((await joinComputer(web)).device.name).toBe("MacBook-Air 2"); // it may still be on its way
    clock.t += 1;
    const next = await joinComputer(web);
    expect(next.device.name).toBe("MacBook-Air");
    expect((await fails(call("GET", "/v1/status", { token: lost.token }), 401, "unauthorized")).details).toEqual({ reason: "revoked" });
    (await device(next.token, "laptop")).peer.close();
    clock.t += 2 * TTL;
    // The one that said hello stays, however long it is away, and so does one of another name.
    const other = await joinComputer(web, "PC");
    expect((await joinComputer(web)).device.name).toBe("MacBook-Air 2");
    expect(await laptops()).toEqual(["MacBook-Air", "MacBook-Air 2", "PC", "Test MacBook"]);
    expect(await works(other.token)).toBe(200);
  });

  it("a computer that was removed comes back as a new device, and its old token goes on answering revoked", async () => {
    const first = await joinComputer(web);
    (await device(first.token, "laptop")).peer.close();
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${first.device.deviceId}`, { cookie: web.cookie }), 204);
    const second = await joinComputer(web);
    expect(second.device).toMatchObject({ name: "MacBook-Air" });
    expect(second.device.deviceId).not.toBe(first.device.deviceId);
    expect((await fails(call("GET", "/v1/status", { token: first.token }), 401, "unauthorized")).details).toEqual({ reason: "revoked" });
  });

  it("one that is removed before its hello gets no other token with its claim", async () => {
    const mac = await asked();
    await sayYes(web, mac.id, mac.number);
    const { device: d } = await mac.comesIn();
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${d.deviceId}`, { cookie: web.cookie }), 204);
    await fails(mac.come(), 410, "expired");
    expect((await mac.stands()).state).toBe("ended");
    expect(await joins()).toEqual([]);
  });
});

describe("the time", () => {
  it("nobody answered: the pages hear it, the ring ends, and it may ask again for as long", async () => {
    const page = (await viewer(web.cookie, ["status"])).peer;
    const mac = await asked();
    await page.wait((m) => m.type === "status.changed" && m.status.joins?.length === 1, "the card");
    await later(TTL);
    await page.wait((m) => m.type === "status.changed" && m.status.joins === undefined, "no card");
    expect(await rings(mac.id)).toBe(false);
    clock.t += TTL - 1;
    await ok(mac.again());
    await page.wait((m) => m.type === "status.changed" && m.status.joins?.length === 1, "the card again");
    expect(await rings(mac.id)).toBe(true);
    expect((await joins())[0]).not.toHaveProperty("wrongNumbers");
    await later(TTL);
    await ok(mac.again());
    await later(TTL);
    await fails(mac.again(), 410, "expired"); // three numbers
    expect((await mac.stands()).state).toBe("ended");
    const slow = await asked("Slow");
    clock.t += 2 * TTL;
    await fails(slow.again(), 410, "expired");
    await runDurableObjectAlarm(stub());
    await fails(call("GET", `${JOINS}/${slow.id}`), 404, "not_found");
    page.close();
  });

  it("asking again after the time needs a free place, as every other request", async () => {
    const mac = await asked();
    clock.t += TTL;
    for (const name of ["One", "Two", "Three"]) await asked(name);
    await fails(mac.again(), 429, "rate_limited");
    expect(await joins()).toHaveLength(3);
  });

  it("the hub starts anew in between: everything goes on", async () => {
    const door = await openDoor(web);
    await evictDurableObject(stub());
    const mac = await new NewComputer().asks({ door });
    await evictDurableObject(stub());
    await sayYes(web, mac.id, mac.number);
    await evictDurableObject(stub());
    await mac.comesIn();
  });
});

describe("what ends everything", () => {
  const recover = async (): Promise<Json> => {
    // The test's bootstrap token was used up by the bootstrap; a recovery needs one that was not.
    await inApp((app) => app.db.setMeta("bootstrap_used", []));
    return ok(call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, { recover: true, laptop: { name: "Rescue", appVersion: "0.2.0", os: "darwin", arch: "arm64" } }), 201);
  };

  it("a recovery ends doors, requests, yeses and proofs, and signs the other computers out", async () => {
    const inside = await joinComputer(web, "Inside");
    (await device(inside.token, "laptop")).peer.close();
    const [asks, approved, joined] = [await asked("Asks"), await asked("Approved"), await asked("Joined")];
    for (const c of [approved, joined]) await sayYes(web, c.id, c.number);
    const { token } = await joined.comesIn();
    const open = await ok(typed(web, asks.id, asks.number));
    const door = await openDoor(web);
    const accountProof = await proveAccount(clock.t);
    await recover();
    for (const c of [asks, approved, joined]) {
      await fails(call("GET", `${JOINS}/${c.id}`), 404, "not_found");
      await fails(c.come(), 401, "code_invalid");
      await fails(call("POST", `${JOINS}/${c.id}/again`, {}, { claim: c.claim, claimSha256: "a".repeat(64), numberSha256: "b".repeat(64) }), 401, "code_invalid");
      expect(await rings(c.id)).toBe(false);
    }
    for (const by of [{ door }, { accountProof }]) await fails(new NewComputer("Late", { ip: "192.0.2.99" }).tries(by), 401, "code_invalid");
    await fails(signed(web, asks.id, open), 401, "unauthorized");
    expect([await works(inside.token), await works(token)]).toEqual([401, 401]);
    expect(await inApp((app) => app.db.all("SELECT id FROM joins"))).toEqual([]);
    // The owner signs in again, and a new proof counts.
    const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
    const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) });
    web = { cookie: cookieOf(res)!, auth: web.auth };
    const back = await new NewComputer("Inside").asks({ accountProof: await proveAccount(clock.t + 1) });
    await sayYes(web, back.id, back.number);
    const again = (await back.comesIn()).device;
    expect(again.deviceId).not.toBe(inside.device.deviceId);
    // The device that the recovery signed out can never come back, so it does not keep its name.
    expect(again.name).toBe("Inside");
    expect((await laptops()).filter((name) => name.startsWith("Inside"))).toEqual(["Inside"]);
  });

  it("the passkey that said yes is deleted: the yes ends, and the computer may ask again", async () => {
    const mac = await asked();
    await sayYes(web, mac.id, mac.number);
    const { passkeyId } = await ok(call("GET", "/v1/auth/me", { cookie: web.cookie }));
    await stepUp(web);
    await ok(call("DELETE", `/v1/passkeys/${passkeyId}?force=1`, { cookie: web.cookie }), 204);
    expect((await mac.stands()).state).toBe("ended");
    await fails(mac.come(), 410, "expired");
    web = await webLogin(dep.admin.token);
    await ok(mac.again());
    await sayYes(web, mac.id, mac.number);
    await mac.comesIn();
  });
});

describe("a flood", () => {
  const written = () => inApp((app) => (app.quota as unknown as { used: number }).used);
  const rows = (sql: string) => inApp((app) => app.db.one<{ n: number }>(`SELECT count(*) AS n FROM ${sql}`)!.n);

  it("from one address: it is stopped, costs two rows each until then and nothing after, and the owner at that address still adds his own", async () => {
    const ip = "203.0.113.5";
    const before = await written();
    const answers: number[] = [];
    for (let i = 0; i < 100; i++) answers.push((await new NewComputer("Bot", { ip }).tries(i % 2 === 0 ? { door: "AAAA-AAAA" } : { accountProof: "lfj_x" })).status);
    expect(answers.filter((s) => s === 401)).toHaveLength(DEFAULTS.codeFailuresMax);
    expect(answers.filter((s) => s === 429)).toHaveLength(100 - DEFAULTS.codeFailuresMax);
    expect((await written()) - before).toBeLessThanOrEqual(2 * DEFAULTS.codeFailuresMax + 5);
    expect(await rows("rate")).toBe(2);
    expect(await rows("joins")).toBe(0);
    await fails(call("GET", `${JOINS}/jrq_unknown`, { ip }), 404, "not_found");
    const mac = await new NewComputer("Mine", { ip }).asks({ door: await openDoor(web) });
    await sayYes(web, mac.id, mac.number);
    await mac.comesIn();
  });

  it("from many addresses: every one gets the same answer, the owner hears of it once, and still adds his own", async () => {
    const before = await written();
    const many = 250;
    for (let i = 0; i < many; i += 25) {
      const some = Array.from({ length: 25 }, (_, k) => new NewComputer("Bot", { ip: `198.18.${i}.${k}` }).tries({ door: "AAAA-AAAA" }));
      for (const res of await Promise.all(some)) await fails(res, 401, "code_invalid");
    }
    expect((await written()) - before).toBeLessThanOrEqual(2 * many + 10);
    expect(await rows("joins")).toBe(0);
    expect((await status()).warnings.filter((w: Json) => w.code === "auth_failures_high")).toHaveLength(1);
    expect(await joins()).toEqual([]);
    // They can close a line that is open. The next one works, and the proof of the account cannot be closed.
    const mac = await new NewComputer("Mine").asks({ door: await openDoor(web) });
    await sayYes(web, mac.id, mac.number);
    await mac.comesIn();
    await openDoor(web);
    for (let i = 0; i < 5; i++) await new NewComputer("Bot", { ip: `198.18.99.${i}` }).tries({ door: "AAAA-AAAA" });
    await new NewComputer("Second").asks({ accountProof: await proveAccount(clock.t) });
    // What is over leaves nothing behind.
    await later(DEFAULTS.rateWindowMs + 86_400_000);
    await later(86_400_000);
    expect([await rows("joins"), await rows("rate")]).toEqual([0, 0]);
  });

  it("asking how a request stands writes nothing", async () => {
    const mac = await asked();
    const before = await dump();
    for (let i = 0; i < 50; i++) await mac.stands();
    expect(await dump()).toBe(before);
  });
});

describe("where the folder goes", () => {
  const S = "spc_1";
  const paths = (home: unknown, folder: unknown): Json => ({ home, spaces: { [S]: folder } });

  it("is the place below the home folder of the computer that made the deployment", () => {
    expect(placeOf(paths("/Users/ann", "/Users/ann/dev"), S)).toBe("dev");
    expect(placeOf(paths("/Users/ann/", "/Users/ann//work/./dev/"), S)).toBe("work/dev");
    expect(placeOf(paths("/Users/ann", "/Users/ann/Büro".normalize("NFD")), S)).toBe("Büro".normalize("NFC"));
    for (const [home, folder] of [["/Users/ann", "/Users/ann"], ["/Users/ann", "/Users/anna/dev"], ["/Users/ann", "/Volumes/Work/dev"], ["/Users/ann", "/Users/ann/../bob"], ["/Users/ann", "dev"], [undefined, "/dev"], ["/Users/ann", undefined], [7, {}], ["/Users/ann", "/Users/ann/a\nb"]]) {
      expect(placeOf(paths(home, folder), S), `${String(home)} ${String(folder)}`).toBeNull();
    }
    // From a PC too: its names are the same in any case of letters, and nobody's place lies on another disk.
    expect(placeOf(paths("C:\\Users\\Ann", "c:\\users\\ann\\work\\Dev"), S)).toBe("work/Dev");
    for (const folder of ["C:\\Users\\Ann", "C:\\Users\\Anna\\dev", "D:\\dev", "C:\\Users\\Ann\\..\\bob", "dev", "/Users/Ann/dev"]) {
      expect(placeOf(paths("C:\\Users\\Ann", folder), S), folder).toBeNull();
    }
    expect(placeOf(paths("/Users/ann", "C:\\Users\\ann\\dev"), S)).toBeNull();
    expect(placeOf(null, S)).toBeNull();
    expect(placeOf(paths("/Users/ann", "/Users/ann/dev"), "spc_2")).toBeNull();
    expect(placeOf({} as Json, S)).toBeNull();
  });

  it("comes from that computer's hello, also once it was removed, and nothing else of it is told", async () => {
    const id = dep.space.spaceId;
    const hello = (token: string, home: string, folder: string) => device(token, "laptop", { paths: { home, spaces: { [id]: folder }, claudeConfigDir: `${home}/.claude-secret`, uid: 501 } });
    (await hello(dep.laptop.token, "/Users/ann", "/Users/ann/dev")).peer.close();
    const mac = await asked();
    expect(JSON.stringify([await mac.stands(), await status()])).not.toContain("/Users/ann");
    await sayYes(web, mac.id, mac.number);
    const got = await mac.comesIn();
    expect(got).toMatchObject({ place: "dev", madeOn: "Test MacBook", madeAt: got.space.createdAt });
    expect(JSON.stringify(got)).not.toMatch(/Users|claude-secret/);
    (await hello(got.token, "/home/bob", "/home/bob/dev-2")).peer.close();
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${dep.laptop.device.deviceId}`, { cookie: web.cookie }), 204);
    const third = await asked("Third");
    await sayYes(web, third.id, third.number);
    expect(await third.comesIn()).toMatchObject({ place: "dev", madeOn: "Test MacBook" });
  });

  it("a page in the browser of another site asks nothing here", async () => {
    await fails(call("POST", JOINS, { origin: "https://evil.example" }, {}), 403, "origin_mismatch");
    await fails(connect("/v1/ws/view", { cookie: "x=1", origin: "https://evil.example" }).then(() => Response.json({}), () => Response.json({ error: { code: "refused" } }, { status: 403 })), 403, "refused");
  });
});
