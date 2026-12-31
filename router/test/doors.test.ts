// The doors of a hub with a signed list of machines, as people get it (contracts/auth.md §13.2): each route is asked by a
// computer, a server, the page, an admin token and an open join, and only those of the contract's own table come through.
import { reset } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS, type Machine } from "../../contracts/ts/src/index.ts";
import { WITH_LIST, type Who as Kind } from "../src/control/doors.ts";
import type { Route } from "../src/control/http.ts";
import { ASLEEP, HERE, PAGE_WRITES } from "../src/control/launch.ts";
import { setClock } from "../src/lib/clock.ts";
import { base64url, randomBytes, sha256Hex } from "../src/lib/crypto.ts";
import { SoftAuthenticator } from "./helpers/authenticator.ts";
import { bootstrap, call, cookieOf, fails, key, ok, ORIGIN, stepUp, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";
import { JOINS, proveAccount, setSecret } from "./helpers/join.ts";
import { Chain, newCode, newId, newMachine, type M } from "./helpers/lists.ts";
import { inApp } from "./helpers/push.ts";
import { deleteOf, fileOf, folderOf, Signer } from "./helpers/signed-changes.ts";

declare global {
  interface ImportMeta {
    glob<T>(pattern: string, options: { eager: true; query: "?raw"; import: "default" }): Record<string, T>;
  }
}

const vars = env as { LUNAFOLD_SESSIONS?: string | undefined; LUNAFOLD_AWAKE?: string | undefined; LUNAFOLD_BIG_FILES?: string | undefined };
const given = { ...vars };
const KINDS: readonly Kind[] = ["computer", "server", "page", "admin", "join"];
const clock = { t: Date.now() + 365 * 86_400_000 };
let dep: Deployment;
let web: Web;
let chain: Chain;
let mac: M;
let gpu: M;
let signer: Record<"mac" | "gpu", Signer>;
let joinId: string;
let who: Record<Kind, Who>;
let claim: Record<string, string>;
let n = 0;

beforeAll(async () => {
  Object.assign(vars, { LUNAFOLD_SESSIONS: undefined, LUNAFOLD_AWAKE: undefined, LUNAFOLD_BIG_FILES: undefined });
  await reset(); // the hub starts without what is awake in the other tests
  setClock(() => clock.t);
  dep = await bootstrap("none");
  await setSecret(undefined);
  web = await webLogin(dep.admin.token);
  [mac, gpu] = [await newMachine("computer", "Mac", dep.laptop.device.deviceId), await newMachine("server", "gpu-box", newId())];
  // Their changes are signed by a key that signs changes, and the list names it.
  signer = { mac: await Signer.make(mac.id, dep.deploymentId), gpu: await Signer.make(gpu.id, dep.deploymentId) };
  const line = (m: M, s: Signer): Machine => ({ ...m.line, day: s.day });
  chain = new Chain(dep.deploymentId, [{ id: dep.space.spaceId, name: dep.space.name }], await newCode());
  chain.lists.push(await chain.first({ ...mac, line: line(mac, signer.mac) }, { ...gpu, line: line(gpu, signer.gpu) }));
  await ok(call("PUT", "/v1/trust/1", { token: dep.laptop.token }, chain.last), 204);
  const secret = base64url(randomBytes(32));
  const asked = await ok(call("POST", JOINS, {}, { os: "linux", arch: "amd64", appVersion: "0.2.0", claimSha256: await sha256Hex(secret), accountProof: await proveAccount(clock.t) }), 201);
  joinId = asked.requestId;
  claim = { "Lunafold-Claim": secret };
  who = {
    computer: { token: dep.laptop.token },
    server: { token: await inApp((app) => app.auth.issueDeviceToken(gpu.id, clock.t)) },
    page: web,
    admin: { token: dep.admin.token },
    join: { ip: "192.0.2.44" },
  };
});
afterAll(() => {
  Object.assign(vars, given);
  setClock(null);
});

const ask = (name: string, kind: Kind, body: Json = {}): Promise<Response> => {
  const [method, pattern] = name.split(" ") as [string, string];
  const path = pattern.replace("{ns}", dep.space.spaceId).replace("{sha256}", "a".repeat(64)).replace("/join-requests/{id}", `/join-requests/${joinId}`).replace("/devices/{id}", `/devices/${gpu.id}`).replace("{deviceId}", gpu.id).replace(/\{\w+\}/g, "x0000000-0000-4000-8000-000000000001");
  return call(method, path, who[kind], method === "GET" || method === "DELETE" ? undefined : body, kind === "join" ? claim : {});
};
/** Everything that the hub has written down. */
const rows = (): Promise<Json> =>
  inApp((app) => Object.fromEntries(app.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE '\\_cf%' ESCAPE '\\' AND name NOT LIKE 'sqlite%'").map(({ name }) => [name, app.db.all(`SELECT * FROM "${name}"`)])));
const table = () => inApp((app) => (app as unknown as { routes: Route[] }).routes.map((r) => ({ name: `${r.method} /${r.pattern.join("/")}`, open: r.allow.some((a) => a === "none" || a === "bootstrap") })));

describe("the table", () => {
  it("of the contract is the hub's own, with each route of this version once", async () => {
    const [text] = Object.values(import.meta.glob<string>("../../contracts/auth.md", { eager: true, query: "?raw", import: "default" }));
    const part = /\n#### The routes\n([^]*?)\n### /.exec(text!)![1]!;
    const said = [...part.matchAll(/^\| ([a-z, ]+) \| (`.*`) \|$/gm)].flatMap(([, by, routes]) => [...routes!.matchAll(/`([^`]+)`/g)].map((m): [string, string] => [m[1]!, by!]));
    expect(said.length).toBe(new Set(said.map(([name]) => name)).size);
    expect(said.toSorted()).toEqual([...WITH_LIST].map(([name, by]) => [name, by.join(", ") || "nobody"]).toSorted());
    expect([...WITH_LIST.keys()].sort()).toEqual([...HERE, ...PAGE_WRITES].sort());
  });

  it("holds for whoever asks: a closed door changes nothing and says that it is the list, and an open one is none", async () => {
    const routes = await table();
    const open = new Map(routes.map((r) => [r.name, r.open]));
    for (const kind of KINDS) await (await ask("GET /v1/status", kind)).text(); // the first use of a token is written down
    const before = await rows();
    for (const [name, by] of WITH_LIST) {
      for (const kind of KINDS.filter((k) => !by.includes(k))) {
        const res = await ask(name, kind);
        const { error } = (await res.json()) as Json;
        // A claim is no credential at a route of others, so nobody is asked there what he may (auth.md §13.2). A page that changes
        // a file does what sleeps in this version (launch.md §6).
        if (kind === "page" && PAGE_WRITES.includes(name)) expect([name, res.status, error.details]).toEqual([name, 501, { reason: "not_in_this_version", feature: "page_files" }]);
        else if (kind === "join" && !open.get(name)) expect([name, kind, res.status, error.details]).toEqual([name, kind, 401, { reason: "missing" }]);
        else expect([name, kind, res.status, error.code, error.details]).toEqual([name, kind, 403, "forbidden", { reason: "list" }]);
      }
    }
    expect(await rows()).toEqual(before);
    const ends = "POST /v1/auth/logout";
    for (const [name, by] of [...WITH_LIST].toSorted(([a], [b]) => Number(a === ends) - Number(b === ends))) {
      for (const kind of by) {
        const res = await ask(name, kind);
        const text = await res.text();
        expect([name, kind, res.status, text.includes('"reason":"list"')]).toEqual([name, kind, res.status, false]);
        if (kind !== "join") expect([name, kind, res.status === 401]).toEqual([name, kind, false]);
        if (name === "POST /v1/admin/rotate-token") who.admin = { token: JSON.parse(text).token };
      }
    }
    web = await signIn();
    who.page = web;
  });

  it("leaves what sleeps to its own answer", async () => {
    for (const [feature, names] of Object.entries(ASLEEP)) {
      for (const name of feature === "sessions" ? [] : names) {
        expect(WITH_LIST.has(name)).toBe(false);
        for (const kind of KINDS) expect([name, kind, [401, 403, 501].includes((await ask(name, kind)).status)]).toEqual([name, kind, true]);
      }
    }
  });
});

/** In a browser with the link of a setup code that a computer asked for (auth.md §13.1). */
async function signIn(): Promise<Web> {
  const { code } = await ok(ask("POST /v1/setup-codes", "computer"), 201);
  const { ceremonyId, optionsJSON } = await ok(call("POST", "/v1/auth/register/options", {}, { setupCode: code }));
  const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
  const res = await call("POST", "/v1/auth/register/verify", {}, { ceremonyId, response: await auth.register(optionsJSON), name: "Browser" });
  const cookie = cookieOf(res);
  await ok(res, 201);
  return { cookie: cookie!, auth };
}

describe("a computer of the list", () => {
  it("opens the page for a browser, and ends its sign-in", async () => {
    const page = await signIn();
    const { status, passkeys } = { status: await ok(call("GET", "/v1/status", page)), passkeys: await ok(ask("GET /v1/passkeys", "computer")) };
    expect(status.list).toBe(1);
    expect(status.connects).not.toContain("line");
    const { webSessions } = await ok(ask("GET /v1/web-sessions", "computer"));
    const id = (await ok(call("GET", "/v1/auth/me", page))).webSession.webSessionId;
    expect(webSessions.map((s: Json) => s.webSessionId)).toContain(id);
    await ok(call("DELETE", `/v1/web-sessions/${id}`, who.computer), 204);
    await fails(call("GET", "/v1/status", page), 401, "unauthorized");
    for (const p of passkeys.passkeys) await ok(call("DELETE", `/v1/passkeys/${p.passkeyId}?force=1`, who.computer), 204);
    await fails(call("GET", "/v1/status", who.page), 401, "unauthorized");
    who.page = web = await signIn();
  });

  it("answers for the many deletes of a server, and nobody else does", async () => {
    const count = DEFAULTS.massDeleteMinFiles + 30;
    const space = dep.space.spaceId;
    const commit = (by: Who, changes: Json[]) => call("POST", `/v1/ns/${space}/commit`, by, { idempotencyKey: key(++n), changes });
    const there = async (dir: string): Promise<number> => (await ok(call("GET", `/v1/ns/${space}/entries?path=${dir}&limit=1000`, who.page))).entries.length;
    const held = async (dir: string): Promise<string> => {
      const at = Date.now();
      await ok(commit(who.computer, [await signer.mac.change(space, folderOf(dir), 0, at)]));
      const files = await Promise.all(Array.from({ length: count }, async (_, i) => signer.mac.change(space, await fileOf(who.computer, `${dir}/${i}`, "same"), 0, at)));
      const { seq } = await ok(commit(who.computer, files));
      const deletes = await Promise.all(Array.from({ length: count }, (_, i) => signer.gpu.change(space, deleteOf(`${dir}/${i}`, seq), at)));
      return (await fails(commit(who.server, deletes), 409, "mass_delete_guard")).details.confirmationId;
    };
    await stepUp(web);
    const [back, gone] = [await held("back"), await held("gone")];
    for (const kind of ["page", "admin", "server"] as const) {
      for (const [id, does] of [[back, "reject"], [gone, "confirm"]]) expect((await fails(call("POST", `/v1/guards/${id}/${does}`, who[kind], {}), 403, "forbidden")).details).toEqual({ reason: "list" });
    }
    expect((await ok(call("GET", "/v1/guards", who.page))).guards).toHaveLength(2);
    expect((await ok(call("POST", `/v1/guards/${back}/reject`, who.computer, {}))).guard.state).toBe("rejected");
    expect((await ok(call("POST", `/v1/guards/${gone}/confirm`, who.computer, {}))).guard.state).toBe("confirmed");
    expect([await there("back"), await there("gone")]).toEqual([count, 0]);
  });
});
