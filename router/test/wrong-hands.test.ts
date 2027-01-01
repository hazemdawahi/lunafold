// A hostile walk through the doors of an honest hub with a signed list (contracts/auth.md §13.2 and §13.4): a page that somebody
// else sits at, an admin token, a server's token, an open join and the token of a computer that was removed. Each test says what
// the contract says. A red one is a finding.
import { env } from "cloudflare:workers";
import { reset } from "cloudflare:test";
import { afterAll, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS, joinedDeviceId, type MachineList, type Signed } from "../../contracts/ts/src/index.ts";
import { MESSAGES } from "../src/control/background.ts";
import { WITH_LIST } from "../src/control/doors.ts";
import type { Route } from "../src/control/http.ts";
import { base64url, randomBytes, sha256Hex } from "../src/lib/crypto.ts";
import { SoftAuthenticator } from "./helpers/authenticator.ts";
import { bootstrap, BOOTSTRAP_TOKEN, call, cookieOf, device, fails, ok, ORIGIN, stepUp, upgrade, viewer, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { JOINS, proveAccount, setSecret } from "./helpers/join.ts";
import { Chain, newCode, newId, newMachine, type M } from "./helpers/lists.ts";
import { inApp } from "./helpers/push.ts";
import { expectFits } from "./helpers/schema.ts";

const vars = env as { LUNAFOLD_SESSIONS?: string | undefined; LUNAFOLD_AWAKE?: string | undefined; LUNAFOLD_BIG_FILES?: string | undefined; LUNAFOLD_PLAN?: string | undefined };
const given = { ...vars };
const HOST = new URL(ORIGIN).host;
let dep: Deployment;
let chain: Chain;
let mac: M;
let gpu: M;
let tokens: Record<string, string>;
let clock = 0;

const tokenOf = async (m: M, c = chain, ip = "192.0.2.77"): Promise<Response> => {
  clock = Math.max(clock + 1, Date.now());
  const text = JSON.stringify({ host: HOST, at: clock, nonce: "AAAAAAAAAAAAAAAAAAAAAA" });
  return call("POST", "/v1/trust/token", { ip }, await c.sign("token", c.last.list, text, m));
};
const comes = async (m: M): Promise<void> => void (tokens[m.id] = (await ok(tokenOf(m), 201)).token);
const who = (m: M): Who => ({ token: tokens[m.id]! });
const put = (s: Signed, w: Who = who(mac)): Promise<Response> => call("PUT", `/v1/trust/${s.list}`, w, s);
const change = async (by: M, f: (l: MachineList) => void): Promise<void> => {
  const s = await chain.next(by, "yes", f);
  await ok(put(s, who(by)), 204);
  chain.lists.push(s);
};
const adds = async (...ms: M[]): Promise<void> => {
  await change(mac, (l) => void l.machines.push(...ms.map((m) => m.line)));
  for (const m of ms) await comes(m);
};
const without = (id: string) => (l: MachineList) => void (l.machines = l.machines.filter((m) => m.id !== id));
/** The page of a browser that a computer opened. */
const pageBy = async (m: M, token = tokens[m.id]!): Promise<Web> => {
  const { code } = await ok(call("POST", "/v1/setup-codes", { token }, {}), 201);
  const { ceremonyId, optionsJSON } = await ok(call("POST", "/v1/auth/register/options", {}, { setupCode: code }));
  const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
  const res = await call("POST", "/v1/auth/register/verify", {}, { ceremonyId, response: await auth.register(optionsJSON), name: "Browser" });
  const cookie = cookieOf(res);
  await ok(res, 201);
  return { cookie: cookie!, auth };
};
const rows = (but: string[] = []): Promise<Json> =>
  inApp((app) => Object.fromEntries(app.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE '\\_cf%' ESCAPE '\\' AND name NOT LIKE 'sqlite%'").filter(({ name }) => !but.includes(name)).map(({ name }) => [name, app.db.all(`SELECT * FROM "${name}"`)])));
const differ = (a: Json, b: Json): string[] => Object.keys(b).filter((k) => JSON.stringify(a[k]) !== JSON.stringify(b[k]));
const routes = () => inApp((app) => (app as unknown as { routes: Route[] }).routes.map((r) => ({ method: r.method, path: `/${r.pattern.join("/")}`, open: r.allow.some((a) => a === "none" || a === "bootstrap") })));
const fill = (path: string, id: string): string => path.replace("{ns}", dep.space.spaceId).replace("{sha256}", "a".repeat(64)).replace("/devices/{id}", `/devices/${id}`).replace("{deviceId}", id).replace("{n}", "3").replace(/\{\w+\}/g, "x0000000-0000-4000-8000-000000000001");

const begin = async (plan: string | undefined): Promise<void> => {
  Object.assign(vars, { LUNAFOLD_SESSIONS: undefined, LUNAFOLD_AWAKE: undefined, LUNAFOLD_BIG_FILES: undefined, LUNAFOLD_PLAN: plan });
  await reset();
  dep = await bootstrap("none");
  await setSecret(undefined);
  tokens = {};
  mac = await newMachine("computer", "Mac", dep.laptop.device.deviceId);
  gpu = await newMachine("server", "gpu-box");
  tokens[mac.id] = dep.laptop.token;
  chain = new Chain(dep.deploymentId, [{ id: dep.space.spaceId, name: dep.space.name }], await newCode());
  chain.lists.push(await chain.first(mac, gpu));
  await ok(put(chain.last), 204);
  await comes(gpu);
};
beforeEach(() => begin(given.LUNAFOLD_PLAN));
afterAll(() => void Object.assign(vars, given));

/** A computer that came by a join, so that it still has the claim of its request. */
async function joined(name: string): Promise<{ pc: M; claim: string; requestId: string }> {
  const claim = base64url(randomBytes(32));
  const { requestId } = await ok(call("POST", JOINS, {}, { os: "linux", arch: "amd64", appVersion: "0.2.0", claimSha256: await sha256Hex(claim), accountProof: await proveAccount(Date.now()) }), 201);
  const pc = await newMachine("computer", name, joinedDeviceId(requestId));
  await ok(call("PUT", `${JOINS}/${requestId}/steps/commit`, {}, { name, day: pc.line.day, seal: pc.line.seal, commit: "ab".repeat(32) }, { "Lunafold-Claim": claim }), 204);
  await adds(pc);
  return { pc, claim, requestId };
}

describe("a computer that was removed", () => {
  it("opens no route with its token, changes no row, and its page, codes, lines and half-made passkeys end with it", async () => {
    const { pc } = await joined("My-PC");
    const page = await pageBy(pc);
    const { code } = await ok(call("POST", "/v1/setup-codes", who(pc), {}), 201);
    const half = await ok(call("POST", "/v1/auth/register/options", {}, { setupCode: code }));
    const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
    const answer = await auth.register(half.optionsJSON);
    const [line, view] = [await device(tokens[pc.id]!, "laptop"), await viewer(page.cookie, ["status"])];
    await stepUp(page);
    // A second passkey that this page let in goes with the computer too.
    const second = await ok(call("POST", "/v1/setup-codes", page, {}), 201);
    await change(mac, without(pc.id));
    expect(await line.peer.waitClosed()).toMatchObject({ code: 4401 });
    expect(await view.peer.waitClosed()).toMatchObject({ code: 4401 });
    await fails(call("GET", "/v1/status", page), 401, "unauthorized");
    await fails(call("POST", "/v1/auth/register/verify", {}, { ceremonyId: half.ceremonyId, response: answer }), 401, "code_invalid");
    for (const c of [code, second.code]) await fails(call("POST", "/v1/auth/register/options", {}, { setupCode: c }), 401, "code_invalid");
    expect((await upgrade("/v1/ws/device", who(pc))).status).toBe(401);
    const all = await routes();
    const but = ["meta", "ceremony", "rate"]; // counts of failures
    const before = await rows(but);
    for (const r of all.filter((x) => !x.open)) {
      const res = await call(r.method, fill(r.path, gpu.id), who(pc), r.method === "GET" || r.method === "DELETE" ? undefined : {});
      expect([r.method, r.path, res.status]).toEqual([r.method, r.path, 401]);
      await res.text();
    }
    expect(differ(before, await rows(but))).toEqual([]);
  });

  it("reads no lists and hears of nobody who is on, with the claim of the join that is over", async () => {
    const { pc, claim, requestId } = await joined("My-PC");
    const line = await device(tokens[mac.id]!, "laptop");
    const open = await ok(call("GET", `${JOINS}/${requestId}`, {}, undefined, { "Lunafold-Claim": claim }));
    expect([open.state, open.on]).toEqual(["in", ["Mac"]]); // while it is on the list
    await change(mac, without(pc.id));
    const other = await newMachine("computer", "Work-Laptop");
    await adds(other);
    const by = { "Lunafold-Claim": claim };
    const state = await ok(call("GET", `${JOINS}/${requestId}`, {}, undefined, by));
    expectFits(state, "JoinView", "trust.json");
    expect(state.steps).toEqual({});
    const lists = await call("GET", `${JOINS}/${requestId}/trust?after=0`, {}, undefined, by);
    const step = await call("PUT", `${JOINS}/${requestId}/steps/open`, {}, { nonce: "A".repeat(43) }, by);
    const byCode = await call("PUT", `${JOINS}/${requestId}/trust/${chain.last.list + 1}`, {}, await chain.next("code", "yes", () => {}), by);
    expect([step.status, byCode.status].every((x) => x >= 400)).toBe(true);
    line.peer.close();
    expect([state.state, state.on, lists.status]).toEqual(["ended", [], 410]);
  });

  it("keeps no sign-in of the page that was under way when the list came", async () => {
    let left = 0;
    const how: Json[] = [];
    for (let i = 0; i < 8; i++) {
      const pc = await newMachine("computer", `Pc-${i}`);
      await adds(pc);
      const page = await pageBy(pc);
      const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
      const response = await page.auth.assert(o.optionsJSON);
      const next = await chain.next(mac, "yes", without(pc.id));
      const [signIn, list] = await Promise.all([call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response }), put(next)]);
      expect(list.status).toBe(204);
      chain.lists.push(next);
      const cookie = cookieOf(signIn);
      const after = cookie === null ? 0 : (await call("GET", `/v1/ns/${dep.space.spaceId}/entries?path=`, { cookie })).status;
      how.push([signIn.status, after]);
      if (after === 200) left += 1;
    }
    expect(left).toBe(0);
  });

  it("keeps no sign-in of a passkey that was being made when the list came", async () => {
    const how: Json[] = [];
    for (let i = 0; i < 8; i++) {
      const pc = await newMachine("computer", `Pc-${i}`);
      await adds(pc);
      const { code } = await ok(call("POST", "/v1/setup-codes", who(pc), {}), 201);
      const o = await ok(call("POST", "/v1/auth/register/options", {}, { setupCode: code }));
      const response = await new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID).register(o.optionsJSON);
      const next = await chain.next(mac, "yes", without(pc.id));
      const [made] = await Promise.all([call("POST", "/v1/auth/register/verify", {}, { ceremonyId: o.ceremonyId, response }), put(next)]);
      chain.lists.push(next);
      const cookie = cookieOf(made);
      how.push([made.status, cookie === null ? 0 : (await call("GET", "/v1/status", { cookie })).status]);
    }
    expect(how.filter(([, after]) => after === 200)).toEqual([]);
  });

  it("ends the admin tokens that were made for it, also one that is being changed", async () => {
    const pc = await newMachine("computer", "My-PC");
    await adds(pc);
    const next = await chain.next(pc, "yes", without(mac.id));
    const [rotated, list] = await Promise.all([call("POST", "/v1/admin/rotate-token", { token: dep.admin.token }, {}), put(next, who(pc))]);
    expect(list.status).toBe(204);
    const token = rotated.status === 200 ? ((await rotated.json()) as Json).token : dep.admin.token;
    const after = (await call("GET", "/v1/status", { token })).status;
    expect(after).toBe(401);
  });
});

describe("an admin token", () => {
  it("is one after it was changed, also by two calls at once", async () => {
    const both = await Promise.all([1, 2].map(() => call("POST", "/v1/admin/rotate-token", { token: dep.admin.token }, {})));
    const made = await Promise.all(both.map(async (r) => (r.status === 200 ? ((await r.json()) as Json).token : null)));
    const good = await Promise.all(made.filter((t) => t !== null).map(async (token) => (await call("GET", "/v1/status", { token })).status));
    expect(good.filter((s) => s === 200)).toHaveLength(1);
  });

  it("begins the lists anew once, after a recovery", async () => {
    await inApp((app) => app.db.setMeta("bootstrap_used", []));
    const rec = await ok(call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, { recover: true, passkeys: "delete", laptop: { name: "New Mac", appVersion: "0.2.0", os: "darwin", arch: "arm64" } }), 201);
    const admin = { token: rec.admin.token };
    const mine = new Chain(dep.deploymentId, chain.spaces, await newCode());
    const me = await newMachine("computer", "New-Mac", rec.laptop.device.deviceId);
    mine.lists.push(await mine.first(me));
    await ok(call("POST", "/v1/trust/new", admin, mine.last), 204);
    await ok(call("POST", "/v1/trust/new", admin, mine.last), 204); // the answer was lost
    const myToken = (await ok(tokenOf(me, mine), 201)).token;
    await ok(call("GET", "/v1/status", { token: myToken }));
    // Whoever has that admin token in his hands afterwards, also when he gets another one for it.
    const his = new Chain(dep.deploymentId, chain.spaces, await newCode());
    his.lists.push(await his.first(await newMachine("computer", "Thief")));
    const { passkeyId } = (await ok(call("GET", "/v1/passkeys", (await pageBy(me, myToken))))).passkeys[0];
    const refused = async (token: string): Promise<void> => {
      expect((await fails(call("POST", "/v1/trust/new", { token }, his.last), 403, "forbidden")).details).toEqual({ reason: "recovery" });
      await fails(call("DELETE", `/v1/passkeys/${passkeyId}?force=1`, { token }), 403, "forbidden");
    };
    await refused(admin.token);
    await refused((await ok(call("POST", "/v1/admin/rotate-token", admin, {}))).token);
    expect((await ok(call("GET", "/v1/trust?after=0", { token: myToken }))).lists).toEqual([mine.last]);
  });
});

describe("the page that somebody else sits at", () => {
  it("changes no setting without the passkey, but for the two that need none (auth.md §4.4)", async () => {
    const page = await pageBy(mac);
    const before = await ok(call("GET", "/v1/settings", page));
    const got: Json = {};
    for (const [field, value] of Object.entries(before)) {
      if (field === "newSessionModes" || field === "olderWork") continue;
      const res = await call("PATCH", "/v1/settings", page, { [field]: value });
      got[field] = [res.status, ((await res.json()) as Json).error?.code];
    }
    for (const mode of ["default", "plan", "acceptEdits"]) {
      const res = await call("PATCH", "/v1/settings", page, { newSessionModes: { claude: mode } });
      got[`newSessionModes ${mode}`] = [res.status, ((await res.json()) as Json).error?.code];
    }
    expect(Object.keys(got).length).toBeGreaterThan(10);
    expect(Object.keys(got).filter((k) => got[k][0] === 200)).toEqual(["newSessionModes default", "newSessionModes plan"]);
  });

  it("does nothing by a word on its line, whatever word", async () => {
    const page = await pageBy(mac);
    const { peer } = await viewer(page.cookie, ["status"]);
    const said = await everyWord(peer);
    expect(said).toEqual({});
  });

  it("makes no owner's key", async () => {
    const page = await pageBy(mac);
    const before = await rows();
    const o = await call("POST", "/v1/auth/login/options", page, { stepUp: true, ownerKey: "B".padEnd(87, "A") });
    const body = (await o.json()) as Json;
    const open = await call("POST", "/v1/auth/login/options", page, { stepUp: true, openOwnerKey: true });
    expect(differ(before, await rows()).filter((t) => t !== "ceremony" && t !== "meta")).toEqual([]);
  });
});

/** Every kind of message with plausible names in it: which tables each one changes. */
async function everyWord(peer: Peer): Promise<Json> {
  const out: Json = {};
  const but = ["meta"];
  for (const type of new Set(Object.values(MESSAGES).flat())) {
    if (type === "ping" || type === "pong" || type === "hello") continue;
    const before = await rows(but);
    peer.send({
      type, sessionId: null, visible: true, touchedAgoMs: 0, topics: ["status"], deviceId: mac.id, id: `m${type.replace(/\W/g, "")}`, jobId: "01JAAAAAAAAAAAAAAAAAAAAAAA", spaceId: dep.space.spaceId, path: "a", root: "a",
      state: "off", result: {}, status: {}, reason: "user", active: true, kind: "tui", n: 99, held: [], endedAt: 1, exit: 0, replyTo: "x", settings: {}, capabilities: [], signed: {},
    });
    await peer.request({ type: "test.probe" }).catch(() => undefined);
    const changed = differ(before, await rows(but));
    if (changed.length > 0) out[type] = changed;
    if (peer.closed !== null) return { ...out, closed: [type, peer.closed] };
  }
  return out;
}

describe("two calls at once", () => {
  it("never meet inside a call that checks somebody and then gives him something", async () => {
    const names = ["POST /v1/auth/login/verify", "POST /v1/auth/register/verify", "POST /v1/admin/rotate-token", "POST /v1/trust/token", "PUT /v1/trust/{n}", "POST /v1/ns/{ns}/commit"];
    const met: Json = {};
    const control = await inApp(async (app) => {
      for (const r of (app as unknown as { routes: Route[] }).routes) {
        const name = `${r.method} /${r.pattern.join("/")}`;
        if (!names.includes(name)) continue;
        const orig = r.handler;
        r.handler = async (req) => {
          let other = false;
          setTimeout(() => void (other = true), 0);
          try {
            return await orig(req);
          } finally {
            met[name] = (met[name] ?? false) || other;
          }
        };
      }
      let other = false;
      setTimeout(() => void (other = true), 0);
      await new Promise((r) => setTimeout(r, 1));
      return other;
    });
    const page = await pageBy(mac);
    const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
    await ok(call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response: await page.auth.assert(o.optionsJSON) }));
    await ok(call("POST", "/v1/admin/rotate-token", { token: dep.admin.token }, {}));
    await adds(await newMachine("computer", "My-PC"));
    await (await call("POST", `/v1/ns/${dep.space.spaceId}/commit`, who(mac), { idempotencyKey: "00000000-0000-4000-8000-000000000001", items: [] })).text();
    expect(control).toBe(true);
    expect(Object.keys(met).sort()).toEqual([...names].sort());
    expect(Object.entries(met).filter(([, v]) => v)).toEqual([]);
  });
});

describe("a server's token", () => {
  it("gets nothing more by the name of another machine", async () => {
    const other = await newMachine("server", "db-box");
    await adds(other);
    const odd: Json[] = [];
    const q = ["deviceId", "device", "id", "by", "machine", "for", "kind"].map((k) => `${k}=${mac.id}`).join("&");
    for (const [name, by] of WITH_LIST) {
      const [method, pattern] = name.split(" ") as [string, string];
      if (method !== "GET" || !by.includes("server" as never)) continue;
      const plain = `${fill(pattern, mac.id)}?path=`;
      const [a, b] = [await call("GET", plain, who(gpu)), await call("GET", `${plain}&${q}`, who(gpu), undefined, { "X-Device-Id": mac.id, "Lunafold-Device": mac.id })];
      const [x, y] = [await a.text(), await b.text()];
      const cut = (t: string) => t.replace(/"requestId":"[^"]*"/g, "").replace(/:\d+(\.\d+)?/g, ":0"); // times and counts go on between two calls
      if (a.status !== b.status || cut(x) !== cut(y)) odd.push([name, a.status, b.status]);
    }
    expect(odd).toEqual([]);
  });

  it("says nothing on its line that changes more than its own row", async () => {
    const { peer } = await device(tokens[gpu.id]!, "machine");
    const said = await everyWord(peer);
    const mine = await inApp((app) => app.devices.get(mac.id));
    expect(mine).toMatchObject({ name: "Mac", revokedAt: null });
    expect(Object.values(said).flat().filter((t) => t !== "device")).toEqual([]);
  });

  it("opens the lists also when it does not have the files", async () => {
    const box = await newMachine("server", "box");
    delete (box.line as Json).files;
    await adds(box);
    const got = Object.fromEntries(await Promise.all(["trust?after=0", "status", "devices", "settings", "projects", "spaces", "guards", "mode", "jobs", "values/mine"].map(async (p) => [p, (await call("GET", `/v1/${p}`, who(box))).status])));
    const line = await device(tokens[box.id]!, "machine");
    await adds(await newMachine("computer", "Late"));
    await line.peer.request({ type: "test.probe" });
    expect(line.peer.messages.map((m) => m.type)).toContain("trust.changed");
    for (const p of [`ns/${dep.space.spaceId}/entries?path=`, `ns/${dep.space.spaceId}/changes`, "values/mine"]) expect([p, (await call("GET", `/v1/${p}`, who(box))).status]).toEqual([p, 403]);
    expect(got["trust?after=0"]).toBe(200);
  });

  it("loses the files with the list that takes them, at once", async () => {
    const files = `/v1/ns/${dep.space.spaceId}/entries?path=`;
    await ok(call("GET", files, who(gpu)));
    await change(mac, (l) => void delete (l.machines.find((m) => m.id === gpu.id) as Json).files);
    await fails(call("GET", files, who(gpu)), 403, "forbidden");
  });
});

describe("another spelling", () => {
  it("of a path or a method opens nothing that the plain one does not", async () => {
    const page = await pageBy(mac);
    const kinds: Record<string, Who> = { page, admin: { token: dep.admin.token }, server: who(gpu), computer: who(mac), join: {} };
    const spell: ((p: string) => string)[] = [
      (p) => `/${p}`,
      (p) => p.replaceAll("/", "//"),
      (p) => `${p}/`,
      (p) => p.replace(/[a-z]([a-z]*)$/, (w) => `%${w.charCodeAt(0).toString(16)}${w.slice(1)}`),
      (p) => p.replace("/v1/", "/v1/./"),
      (p) => p.replace("/v1/", "/v1/x/../"),
      (p) => p.replace("/v1/", "/V1/"),
    ];
    const odd: Json[] = [];
    const before = await rows(["meta", "rate"]);
    for (const [name, by] of WITH_LIST) {
      const [method, pattern] = name.split(" ") as [string, string];
      for (const [kind, w] of Object.entries(kinds)) {
        if (by.includes(kind as never)) continue;
        const plain = fill(pattern, gpu.id);
        const body = method === "GET" || method === "DELETE" ? undefined : {};
        for (const s of spell) {
          const res = await call(method, s(plain), w, body, { "X-HTTP-Method-Override": method, "X-Original-URL": plain });
          await res.text();
          if (res.status < 400 && !res.headers.get("Content-Type")?.startsWith("text/html")) odd.push([kind, method, s(plain), res.status]);
        }
        if (method === "GET") {
          const head = await call("HEAD", plain, w);
          if (head.status < 400) odd.push([kind, "HEAD", plain, head.status]);
        }
      }
    }
    expect(odd).toEqual([]);
    const after = await rows(["meta", "rate"]);
    const cred = (after["cred"] as Json[]).flatMap((c, i) => Object.keys(c).filter((k) => JSON.stringify(c[k]) !== JSON.stringify((before["cred"] as Json[])[i]?.[k])).map((k) => `${i}.${k}`));
    expect(differ(before, after).filter((t) => t !== "cred")).toEqual([]);
  });

  it("of a line opens none for another", async () => {
    const page = await pageBy(mac);
    const kinds: Record<string, Who> = { page, admin: { token: dep.admin.token }, server: who(gpu), computer: who(mac), join: { origin: ORIGIN } };
    const got: Json = {};
    for (const path of ["/v1/ws/device", "/v1/ws/view", "/v1/ws/tunnel", "/v1/ws/device/", "/v1/ws//device"]) {
      for (const [kind, w] of Object.entries(kinds)) {
        const res = await upgrade(path, path.endsWith("view") ? { ...w, origin: ORIGIN } : w, path.includes("tunnel") ? "lunafold.tunnel.v1" : "lunafold.v1");
        res.webSocket?.accept();
        res.webSocket?.close();
        got[`${path} ${kind}`] = res.status;
      }
    }
    expect(Object.entries(got).filter(([, s]) => s === 101).map(([k]) => k).sort()).toEqual(["/v1/ws/device computer", "/v1/ws/device server", "/v1/ws/view page"]);
  });
});

/** The hub's own day is used up, on the Free plan. */
const dayIsOver = (): Promise<void> => inApp((app) => void (app.quota.percent(Date.now()), Object.assign(app.quota, { used: 10_000_000, woken: null, ended: false })));

describe("the end of the hub's day", () => {
  it("gives a machine of the list its token, and counts no stranger", async () => {
    await begin("free");
    await dayIsOver();
    await fails(call("POST", "/v1/setup-codes", who(mac), {}), 503, "platform_quota_exceeded");
    tokens[gpu.id] = (await ok(tokenOf(gpu), 201)).token;
    await ok(call("GET", `/v1/ns/${dep.space.spaceId}/entries?path=`, who(gpu)));
    const before = await rows();
    const stranger = await newMachine("server", "gpu-box");
    await fails(tokenOf(stranger), 503, "platform_quota_exceeded");
    await fails(tokenOf({ ...stranger, id: gpu.id } as M), 503, "platform_quota_exceeded"); // the name of one, and another key
    expect(differ(before, await rows()).filter((t) => t !== "meta")).toEqual([]);
  });

  it("does not stop a recovery in its middle", async () => {
    await begin("free");
    await inApp((app) => app.db.setMeta("bootstrap_used", []));
    await dayIsOver();
    const rec = await call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, { recover: true, passkeys: "delete", laptop: { name: "New Mac", appVersion: "0.2.0", os: "darwin", arch: "arm64" } });
    const body = (await rec.json()) as Json;
    const mine = new Chain(dep.deploymentId, chain.spaces, await newCode());
    const me = await newMachine("computer", "New-Mac", body.laptop?.device.deviceId);
    mine.lists.push(await mine.first(me));
    const list = await call("POST", "/v1/trust/new", { token: body.admin?.token }, mine.last);
    expect([rec.status, list.status]).toEqual([201, 204]);
    // That computer goes on reading, and gets a token with its key.
    const reads = (token: string): Promise<Json> => ok(call("GET", `/v1/ns/${dep.space.spaceId}/entries?path=`, { token }));
    await reads(body.laptop.token);
    const { token } = await ok(tokenOf(me, mine), 201);
    await reads(token);
    await fails(call("POST", "/v1/setup-codes", { token }, {}), 503, "platform_quota_exceeded"); // the day is over all the same
  });
});

describe("what the table allows", () => {
  it("works for whom it names", async () => {
    const page = await pageBy(mac);
    const more = await pageBy(mac);
    const admin = { token: dep.admin.token };
    const ns = dep.space.spaceId;
    const got: Json = {};
    const say = async (what: string, res: Promise<Response>): Promise<Json> => {
      const r = await res;
      const body = await r.json().catch(() => null);
      got[what] = r.status < 300 ? r.status : [r.status, (body as Json)?.error?.code, (body as Json)?.error?.details];
      return body;
    };
    for (const [k, w] of Object.entries({ computer: who(mac), server: who(gpu), page, admin })) {
      for (const p of ["status", "settings", "mode", "devices", "machine", "spaces", "projects", "guards", "trust"]) await say(`${k} ${p}`, call("GET", `/v1/${p}`, w));
      if (k === "admin") continue;
      for (const p of ["entries?path=", "entry?path=", "changes", "deleted", "locks", "conflicts", "zip?path="]) await say(`${k} ${p}`, call("GET", `/v1/ns/${ns}/${p}`, w));
      await say(`${k} jobs`, call("GET", "/v1/jobs", w));
    }
    const kept = `/v1/ns/${ns}/keep/kep_01JAAAAAAAAAAAAAAAAAAAAAAA`.toLowerCase();
    await say("computer keeps", call("PUT", kept, who(mac), { path: "secret", seenSeq: 0 }));
    await say("computer opens it", call("DELETE", kept, who(mac)));
    await say("page renames a passkey", call("PATCH", `/v1/passkeys/${(await ok(call("GET", "/v1/passkeys", page))).passkeys[0].passkeyId}`, page, { name: "Phone" }));
    await say("page ends a yes of before", call("DELETE", "/v1/owner-yes", page));
    const other = (await ok(call("GET", "/v1/auth/me", more))).webSession.webSessionId;
    await say("page without the passkey ends another sign-in", call("DELETE", `/v1/web-sessions/${other}`, page));
    await stepUp(page);
    await say("page changes a setting", call("PATCH", "/v1/settings", page, { historyRetentionDays: 60 }));
    await say("page makes a setup code", call("POST", "/v1/setup-codes", page, {}));
    await say("admin ends a sign-in", call("DELETE", `/v1/web-sessions/${other}`, admin));
    await say("admin lists passkeys", call("GET", "/v1/passkeys", admin));
    await say("computer lists values", call("GET", "/v1/values", who(mac)));
    await say("page lists values", call("GET", "/v1/values", page));
    await say("server its values", call("GET", "/v1/values/mine", who(gpu)));
    await say("computer the code's values", call("GET", "/v1/values/recovery", who(mac)));
    await say("page logs out", call("POST", "/v1/auth/logout", page, {}));
    expect(Object.entries(got).filter(([what, v]) => Array.isArray(v) && what !== "page without the passkey ends another sign-in")).toEqual([]);
  });

  it("two lists at once: one counts, and the other computer is told", async () => {
    const pc = await newMachine("computer", "My-PC");
    await adds(pc);
    const [a, b] = [await chain.next(mac, "yes", without(pc.id)), await chain.next(pc, "yes", without(mac.id))];
    const got = (await Promise.all([put(a), put(b, who(pc))])).map((r) => r.status);
    expect(got.filter((s) => s === 204)).toHaveLength(1);
    expect((await ok(call("GET", "/v1/trust?after=2", who(got[0] === 204 ? mac : pc)))).lists).toEqual([got[0] === 204 ? a : b]);
  });
});
