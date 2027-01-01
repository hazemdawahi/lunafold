// What meets at the hub: a recovery and the computer of before, a yes and a no at once, a used-up day and the recovery
// code, a removed computer and a passkey that it had a copy of.
import { env } from "cloudflare:workers";
import { reset } from "cloudflare:test";
import { afterAll, beforeEach, describe, expect, it } from "vitest";
import { joinedDeviceId, type Machine, type Signed } from "../../contracts/ts/src/index.ts";
import { base64url, randomBytes, sha256Hex } from "../src/lib/crypto.ts";
import { SoftAuthenticator } from "./helpers/authenticator.ts";
import { bootstrap, BOOTSTRAP_TOKEN, call, cookieOf, device, fails, key, ok, ORIGIN, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";
import { JOINS, proveAccount, setSecret } from "./helpers/join.ts";
import { Chain, newCode, newMachine, type M } from "./helpers/lists.ts";
import { inApp } from "./helpers/push.ts";
import { deleteOf, fileOf, folderOf, Signer } from "./helpers/signed-changes.ts";

const vars = env as { LUNAFOLD_SESSIONS?: string | undefined; LUNAFOLD_AWAKE?: string | undefined; LUNAFOLD_BIG_FILES?: string | undefined; LUNAFOLD_PLAN?: string | undefined };
const given = { ...vars };
let dep: Deployment;
let chain: Chain;
let mac: M;
let signer: Signer;
let clock = 0;

const tokenOf = async (m: M, c: Chain): Promise<Response> => {
  clock = Math.max(clock + 1, Date.now());
  const text = JSON.stringify({ host: new URL(ORIGIN).host, at: clock, nonce: "AAAAAAAAAAAAAAAAAAAAAA" });
  return call("POST", "/v1/trust/token", { ip: "192.0.2.77" }, await c.sign("token", c.last.list, text, m));
};
const codeOf = async (token: string): Promise<string> => (await ok(call("POST", "/v1/setup-codes", { token }, {}), 201)).code;
/** A browser with the link of a setup code. */
const opens = async (setupCode: string): Promise<{ status: number; page: Web }> => {
  const o = await call("POST", "/v1/auth/register/options", {}, { setupCode });
  if (!o.ok) return { status: o.status, page: {} as Web };
  const { ceremonyId, optionsJSON } = (await o.json()) as Json;
  const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
  const res = await call("POST", "/v1/auth/register/verify", {}, { ceremonyId, response: await auth.register(optionsJSON), name: "Browser" });
  const cookie = cookieOf(res);
  await res.text();
  return { status: res.status, page: { cookie: cookie!, auth } };
};
const signsIn = async (auth: SoftAuthenticator): Promise<Who> => {
  const asked = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: asked.ceremonyId, response: await auth.assert(asked.optionsJSON) });
  const there = { cookie: cookieOf(res)! };
  await ok(res);
  return there;
};
/** What the files answer to somebody. */
const reads = async (w: Who): Promise<number> => {
  const res = await call("GET", `/v1/ns/${dep.space.spaceId}/entries?path=`, w);
  await res.text();
  return res.status;
};

const begin = async (plan: string | undefined): Promise<void> => {
  Object.assign(vars, { LUNAFOLD_SESSIONS: undefined, LUNAFOLD_AWAKE: undefined, LUNAFOLD_BIG_FILES: undefined, LUNAFOLD_PLAN: plan });
  await reset();
  dep = await bootstrap("none");
  await setSecret(undefined);
  mac = await newMachine("computer", "Mac", dep.laptop.device.deviceId);
  signer = await Signer.make(mac.id, dep.deploymentId);
  chain = new Chain(dep.deploymentId, [{ id: dep.space.spaceId, name: dep.space.name }], await newCode());
};
const first = async (line: Machine = mac.line, ...more: M[]): Promise<void> => {
  chain.lists.push(await chain.first({ ...mac, line }, ...more));
  await ok(call("PUT", "/v1/trust/1", { token: dep.laptop.token }, chain.last), 204);
};
const recover = async (): Promise<Json> => {
  await inApp((app) => app.db.setMeta("bootstrap_used", []));
  return ok(call("POST", "/v1/bootstrap", { token: BOOTSTRAP_TOKEN }, { recover: true, passkeys: "delete", laptop: { name: "New Mac", appVersion: "0.2.0", os: "darwin", arch: "arm64" } }), 201);
};
/** The new computer's first list, with the id that it got from the recovery. */
const beginsAnew = async (rec: Json): Promise<{ me: M; mine: Chain }> => {
  const mine = new Chain(dep.deploymentId, chain.spaces, await newCode());
  const me = await newMachine("computer", "New-Mac", rec["laptop"].device.deviceId);
  mine.lists.push(await mine.first(me));
  await ok(call("POST", "/v1/trust/new", { token: rec["admin"].token }, mine.last), 204);
  return { me, mine };
};
/** Ends the hub's own day. */
const dayIsOver = (): Promise<void> => inApp((app) => void (app.quota.percent(Date.now()), Object.assign(app.quota, { used: 10_000_000, woken: null, ended: false })));
const rows = (): Promise<string> =>
  inApp((app) => JSON.stringify(app.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name IN ('joinstep', 'joins', 'cred', 'code', 'device', 'trust', 'ceremony')").map(({ name }) => [name, app.db.all(`SELECT * FROM ${name}`)])));

beforeEach(() => begin(given.LUNAFOLD_PLAN));
afterAll(() => void Object.assign(vars, given));

describe("a recovery on a new computer, while the stolen first one is on", () => {
  it("counts no list of before from its beginning on: no token, and no list after it", async () => {
    const pc = await newMachine("computer", "My-PC");
    await first(mac.line, pc);
    const claim = base64url(randomBytes(32));
    const rec = await recover();
    expect(rec["laptop"].device.deviceId).toBe(mac.id); // the new computer has the id of the one of before
    for (const m of [mac, pc]) expect((await fails(tokenOf(m, chain), 401, "unauthorized")).details).toEqual({ reason: "not_on_list", lists: [] });
    // Who has the old code makes no list either, which would take the new computer off.
    const asked = { os: "linux", arch: "amd64", appVersion: "0.2.0", claimSha256: await sha256Hex(claim), accountProof: await proveAccount(Date.now()) };
    const { requestId } = await ok(call("POST", JOINS, {}, asked), 201);
    const his = await newMachine("computer", "Thief", joinedDeviceId(requestId));
    const next = await chain.next("code", "yes", (l) => void (l.machines = [his.line]));
    expect((await fails(call("PUT", `${JOINS}/${requestId}/trust/2`, {}, next, { "Lunafold-Claim": claim }), 403, "forbidden")).details).toEqual({ reason: "recovery" });
    expect(await reads({ token: rec["laptop"].token })).toBe(200);
    const { me, mine } = await beginsAnew(rec);
    expect(await reads({ token: (await ok(tokenOf(me, mine), 201)).token })).toBe(200);
  });

  it("ends all that was made in the name of that computer meanwhile: a page, a code, a token, a line", async () => {
    await first();
    const rec = await recover();
    await new Promise((r) => setTimeout(r, 20));
    // No door gives one now. This one stands for what a door that nobody thought of would give.
    const old = { token: await inApp((app) => app.auth.issueDeviceToken(mac.id, Date.now())) };
    const line = await device(old.token, "laptop");
    const { page } = await opens(await codeOf(old.token));
    const code = await codeOf(old.token);
    expect([await reads(old), await reads(page)]).toEqual([200, 200]);
    const { me, mine } = await beginsAnew(rec);
    await new Promise((r) => setTimeout(r, 50));
    expect([await reads(old), await reads(page), (await opens(code)).status]).toEqual([401, 401, 401]);
    expect(line.peer.closed).not.toBeNull();
    expect((await ok(call("GET", "/v1/passkeys", { token: rec["admin"].token }))).passkeys).toEqual([]);
    // The one that recovers goes on with its own, and gets one with its key.
    expect([await reads({ token: rec["laptop"].token }), await reads({ token: (await ok(tokenOf(me, mine), 201)).token })]).toEqual([200, 200]);
  });

  it("says of a private project of the lost computer that it is there, and not on the new one", async () => {
    await first();
    await ok(call("PUT", `/v1/ns/${dep.space.spaceId}/keep/kep_01jaaaaaaaaaaaaaaaaaaaaaaa`, { token: dep.laptop.token }, { path: "secret", seenSeq: 0 }));
    const was = (await ok(call("GET", "/v1/projects", { token: dep.laptop.token }))).kept;
    expect(was).toMatchObject([{ path: "secret", deviceId: mac.id }]);
    const rec = await recover();
    await beginsAnew(rec);
    const { kept } = await ok(call("GET", "/v1/projects", { token: rec["laptop"].token }));
    expect(kept).toEqual([{ ...was[0], deviceId: expect.stringMatching(/^dev_[0-7][0-9a-hjkmnp-tv-z]{25}$/) }]);
    expect(kept[0].deviceId).not.toBe(mac.id);
  });
});

describe("a yes and a no to the same deletes at once", () => {
  it("never delete what was answered with no", async () => {
    const gpu = await newMachine("server", "gpu-box");
    const its = await Signer.make(gpu.id, dep.deploymentId);
    await first({ ...mac.line, day: signer.day }, { ...gpu, line: { ...gpu.line, day: its.day } });
    const space = dep.space.spaceId;
    const who = { token: dep.laptop.token };
    const server = { token: await inApp((app) => app.auth.issueDeviceToken(gpu.id, Date.now())) };
    let n = 0;
    const commit = (changes: Json[], by: Who = who) => call("POST", `/v1/ns/${space}/commit`, by, { idempotencyKey: key(++n), changes });
    const at = Date.now();
    const long = "a".repeat(200);
    const dirs = [1, 2, 3, 4].map((d) => Array.from({ length: d }, () => long).join("/"));
    await ok(commit(await Promise.all(dirs.map((d) => signer.change(space, folderOf(d), 0, at)))));
    const names = Array.from({ length: 900 }, (_, i) => `${dirs[3]}/${"b".repeat(150)}${i}`);
    const one = await fileOf(who, "x", "same");
    const { seq } = await ok(commit(await Promise.all(names.map((path) => signer.change(space, { ...one, path }, 0, at)))));
    const held = await commit(await Promise.all(names.map((path) => its.change(space, deleteOf(path, seq), at))), server);
    const { error } = (await held.json()) as Json;
    expect([held.status, error.code]).toEqual([409, "mass_delete_guard"]);
    const id = error.details.confirmationId;
    expect(await inApp((app) => app.db.one<{ b: number }>("SELECT body IS NULL AS b FROM guard WHERE id = ?", id)!.b)).toBe(1); // it lies in the store
    // The no comes while the yes still reads that body.
    const said = await inApp((app) => Promise.all([app.confirmGuard(id, at), app.rejectGuard(id, at, null)].map((p: Promise<unknown>) => p.then(() => "done", (e) => e.code))));
    const left = (await ok(call("GET", `/v1/ns/${space}/entries?path=${dirs[3]}&limit=1000`, who))).entries.length;
    expect([...said, left]).toEqual(["already_resolved", "done", 900]);
  });
});

describe("the hub's day is over", () => {
  const ask = async (claim: string, accountProof: string) => call("POST", JOINS, { ip: "192.0.2.78" }, { os: "linux", arch: "amd64", appVersion: "0.2.0", claimSha256: await sha256Hex(claim), accountProof });

  it("and the recovery code still takes a stolen computer off, from its first step on", async () => {
    await begin("free");
    await first();
    await dayIsOver();
    const claim = base64url(randomBytes(32));
    const mine = { "Lunafold-Claim": claim };
    const { requestId } = await ok(ask(claim, await proveAccount(Date.now())), 201);
    const pc = await newMachine("computer", "My-PC", joinedDeviceId(requestId));
    await ok(call("PUT", `${JOINS}/${requestId}/steps/commit`, {}, { name: "My-PC", day: pc.line.day, seal: pc.line.seal, commit: "ab".repeat(32) }, mine), 204);
    expect((await ok(call("GET", `${JOINS}/${requestId}/trust`, {}, undefined, mine))).lists).toEqual([chain.last]);
    const list: Signed = await chain.next("code", "yes", (l) => void (l.machines = [pc.line]));
    expect(await reads({ token: dep.laptop.token })).toBe(200);
    await ok(call("PUT", `${JOINS}/${requestId}/trust/2`, {}, list, mine), 204);
    chain.lists.push(list);
    expect(await reads({ token: dep.laptop.token })).toBe(401);
    expect(await reads({ token: (await ok(tokenOf(pc, chain), 201)).token })).toBe(200);
  });

  it("and a stranger still writes nothing at those doors", async () => {
    await begin("free");
    await first();
    const claim = base64url(randomBytes(32));
    const { requestId } = await ok(ask(claim, await proveAccount(Date.now())), 201);
    await dayIsOver();
    const before = await rows();
    const wrong = { "Lunafold-Claim": base64url(randomBytes(32)) };
    const over = (res: Promise<Response>) => fails(res, 503, "platform_quota_exceeded");
    await over(ask(claim, `lfj_${Date.now()}_${"A".repeat(43)}`));
    await over(call("POST", JOINS, {}, { name: "My-PC", os: "linux", arch: "amd64", appVersion: "0.2.0", claimSha256: "ab".repeat(32), numberSha256: "ab".repeat(32), door: "ABCD-EFGH" }));
    for (const c of [{}, wrong]) {
      await over(call("PUT", `${JOINS}/${requestId}/steps/no`, {}, { why: "person" }, c));
      await over(call("PUT", `${JOINS}/${requestId}/trust/2`, {}, chain.last, c));
    }
    expect(await rows()).toBe(before);
  });
});

describe("a browser on a computer that was removed", () => {
  it("is out also when it signed in with a passkey that another computer made; whoever stays signs in again with his", async () => {
    const pc = await newMachine("computer", "My-PC");
    await first(mac.line, pc);
    const { page } = await opens(await codeOf(dep.laptop.token));
    const there = await signsIn(page.auth!); // the person's password manager brought a copy of it to My-PC
    expect([await reads(page), await reads(there)]).toEqual([200, 200]);
    const list = await chain.next(mac, "yes", (l) => void (l.machines = l.machines.filter((m) => m.id !== pc.id)));
    await ok(call("PUT", "/v1/trust/2", { token: dep.laptop.token }, list), 204);
    expect([await reads(there), await reads(page)]).toEqual([401, 401]);
    expect(await reads(await signsIn(page.auth!))).toBe(200);
  });

  it("ends no sign-in when a server goes", async () => {
    const gpu = await newMachine("server", "gpu-box");
    await first(mac.line, gpu);
    const { page } = await opens(await codeOf(dep.laptop.token));
    const list = await chain.next(mac, "yes", (l) => void (l.machines = l.machines.filter((m) => m.id !== gpu.id)));
    await ok(call("PUT", "/v1/trust/2", { token: dep.laptop.token }, list), 204);
    expect(await reads(page)).toBe(200);
  });
});
