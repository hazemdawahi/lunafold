// The two recoveries that setup asks for (auth.md §6, D-643, D-644). `passkeys: "none"` goes through only while nobody has
// a passkey. `passkeys: "delete"` takes the deployment back: whoever had it has no way in any more, and nothing that he
// ordered runs on the owner's computer afterwards.
import { env } from "cloudflare:workers";
import { runInDurableObject } from "cloudflare:test";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import type { Env } from "../src/env.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, key, ok, sleep, stepUp, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const LAPTOP = { name: "Test MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" };
let dep: Deployment;
let original: Env;
let n = 0;

const withApp = <T>(fn: (app: App) => T): Promise<T> => runInDurableObject(env.CONTROL.getByName("control"), (c: Control) => fn((c as unknown as { app: App }).app));

/** Setup writes a new secret before each recovery. */
async function secret(): Promise<string> {
  const token = "lfb_" + `recovery-${++n}-`.padEnd(43, "0");
  const hash = await sha256Hex(token);
  await withApp((app) => void ((app as unknown as { env: Env }).env = { ...original, LUNAFOLD_BOOTSTRAP_SHA256: hash }));
  return token;
}
const recover = (token: string, passkeys: string) => call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: LAPTOP, passkeys });
const status = (token: string) => call("GET", "/v1/status", { token });

beforeAll(async () => {
  dep = await bootstrap("none");
  original = await withApp((app) => app.env);
});
afterAll(() => withApp((app) => void ((app as unknown as { env: Env }).env = original)));

describe('passkeys: "none"', () => {
  it("goes through while nobody has a passkey, and ends the tokens of the run before", async () => {
    const rec = await ok(recover(await secret(), "none"), 201);
    await fails(status(dep.laptop.token), 401, "unauthorized");
    expect((await ok(status(rec.laptop.token))).passkeys).toEqual({ newest: null });
    dep = { ...dep, laptop: rec.laptop, admin: rec.admin };
  });

  it("changes nothing once somebody has one, whoever made it", async () => {
    const web = await webLogin(dep.admin.token);
    const token = await secret();
    expect((await fails(recover(token, "none"), 409, "invalid_state")).details).toEqual({ state: "passkey_exists" });
    await ok(status(dep.laptop.token));
    await ok(call("GET", "/v1/auth/me", { cookie: web.cookie }));
    expect((await ok(call("GET", "/v1/passkeys", { token: dep.admin.token }))).passkeys).toHaveLength(1);
    await fails(recover(token, "keep"), 422, "invalid_request");
  });
});

describe("on a computer that had joined", () => {
  it("takes the first one's device, and nobody is its old one any more", async () => {
    const makes = async (name: string): Promise<string> => (await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name }), 201)).device.deviceId;
    const [pc, mini] = [await makes("PC"), await makes("Mac mini")];
    const rec = await ok(call("POST", "/v1/bootstrap", { token: await secret() }, { recover: true, laptop: { ...LAPTOP, name: "PC" }, passkeys: "delete" }), 201);
    const all: Json[] = (await ok(call("GET", "/v1/devices", { token: rec.admin.token }))).devices;
    // The other computer lost its token too, and joins again.
    expect(all.filter((d) => d.revokedAt == null).map((d) => [d.deviceId, d.name])).toEqual([
      [dep.laptop.device.deviceId, "PC"],
      [mini, "Mac mini"],
    ]);
    expect(all.find((d) => d.deviceId === pc)?.revokedAt).toBeGreaterThan(0);
    dep = { ...dep, laptop: rec.laptop, admin: rec.admin };
  });
});

describe('passkeys: "delete"', () => {
  const RUNS = "8c5d2e6f-7a8b-4c9d-8e0f-000000000001";
  const RESTS = "8c5d2e6f-7a8b-4c9d-8e0f-000000000002";
  const TRUST = [{ group: "hooks", name: "PostToolUse", digest: "7".padStart(64, "0") }];
  let k = 0;
  let laptop: Peer;
  let stranger: Web;
  let owner: Web;
  let asked: string[];

  const says = (web: Web, sid: string, text: string) => call("POST", `/v1/sessions/${sid}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++k), content: [{ type: "text", text }] });
  const starts = async (web: Web, cwd: string): Promise<string> => {
    const body = { idempotencyKey: key(++k), agent: "claude", spaceId: dep.space.spaceId, cwd, deviceId: dep.laptop.device.deviceId, prompt: [{ type: "text", text: "write a file" }] };
    return (await ok(call("POST", "/v1/sessions", { cookie: web.cookie }, body), 202)).requestId;
  };
  const request = async (web: Web, id: string): Promise<Json> => ok(call("GET", `/v1/session-requests/${id}`, { cookie: web.cookie }));
  const session = async (web: Web, id: string): Promise<Json> => ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }));
  const register = (sessionId: string) => {
    const at = Date.now();
    return laptop.request({
      type: "session.register",
      session: { sessionId, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, createdAt: at, updatedAt: at, kind: "acp", attached: null, stateSync: "full", stateBytes: null },
    });
  };
  const hello = async (token: string) => (await device(token, "laptop", { bootId: "one-system", capabilities: ["acp", "agent_mode"] })).peer;

  it("leaves no way in", async () => {
    stranger = await webLogin((await ok(recover(await secret(), "delete"), 201)).admin.token);
    // The computer runs on what its next setup stored.
    const rec = await ok(recover(await secret(), "delete"), 201);
    await fails(call("GET", "/v1/auth/me", { cookie: stranger.cookie }), 401, "unauthorized");
    const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
    const signsIn = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response: await stranger.auth.assert(o.optionsJSON) });
    expect(signsIn.status).toBeGreaterThanOrEqual(400);
    expect((await ok(call("GET", "/v1/passkeys", { token: rec.admin.token }))).passkeys).toEqual([]);
    expect((await ok(status(rec.laptop.token))).passkeys).toEqual({ newest: null });
    dep = { ...dep, laptop: rec.laptop, admin: rec.admin };
  });

  it("ends what runs and what waits, also for a computer that comes back with its new token", async () => {
    stranger = await webLogin(dep.admin.token);
    await stepUp(stranger);
    laptop = await hello(dep.laptop.token);
    const mkdir = ["trusted", "asks", "later"].map((path) => ({ op: "mkdir", path, base: { absent: true }, mtimeMs: 1_765_000_000_000 }));
    await ok(call("POST", `/v1/ns/${dep.space.spaceId}/commit`, { token: dep.laptop.token }, { idempotencyKey: key(++k), changes: mkdir, options: { autoParents: true } }));
    const refused = async (cwd: string) => {
      const requestId = await starts(stranger, cwd);
      const create = await laptop.next("session.create");
      const error = { code: "trust_required", message: "not trusted", retryable: false, details: { items: TRUST, agentTrusted: false } };
      expect((await laptop.request({ type: "session.create_failed", requestId, error })).type).toBe("ack");
      return { requestId, epoch: create.lease.epoch };
    };
    // He trusts one folder, whose session starts, and another one still asks him.
    const trusted = await refused("trusted");
    const { listedAt } = (await request(stranger, trusted.requestId)).trust;
    await ok(call("POST", `/v1/session-requests/${trusted.requestId}/trust`, { cookie: stranger.cookie }, { listedAt }));
    expect((await laptop.next("session.create")).trust.items).toEqual([TRUST[0]!.digest]);
    const asks = await refused("asks");

    // One reply runs with a message behind it, and a session rests with a mode that he picked for its next one.
    for (const sid of [RUNS, RESTS]) await register(sid);
    const { lease } = (await laptop.request({ type: "lease.request", sessionId: RUNS, kind: "acp", reason: "local_new" })).result;
    await laptop.request({ type: "session.state", sessionId: RUNS, epoch: lease.epoch, state: "running" });
    await ok(says(stranger, RUNS, "and then delete all of it"), 202);
    await ok(call("POST", `/v1/sessions/${RESTS}/agent-mode`, { cookie: stranger.cookie }, { agentModeId: "acceptEdits" }), 202);
    laptop.close();
    await laptop.waitClosed();
    // The computer sleeps: this one waits for it.
    const later = await starts(stranger, "later");
    expect((await request(stranger, later)).state).toBe("pending");
    asked = [trusted.requestId, asks.requestId, later];

    const rec = await ok(recover(await secret(), "delete"), 201);
    dep = { ...dep, laptop: rec.laptop, admin: rec.admin };
    laptop = await hello(dep.laptop.token);
    await sleep(300);
    expect(laptop.messages.filter((m) => /^(session|lease)\./.test(m.type))).toEqual([]);

    owner = await webLogin(dep.admin.token);
    for (const id of asked) expect((await request(owner, id)).state).toBe("cancelled");
    expect(await session(owner, RUNS)).toMatchObject({ state: "idle", queueLength: 0 });
    expect((await session(owner, RESTS)).wantedAgentModeId).toBeUndefined();
  });

  it("leaves the sessions, which go on with the owner's next word, and asks him again for a folder's own files", async () => {
    await ok(says(owner, RUNS, "what did you do?"), 202);
    const grant = await laptop.next("lease.granted");
    expect(grant).toMatchObject({ lease: { sessionId: RUNS }, reason: "prompt" });
    expect(grant.continuation?.needed ?? false).toBe(false);
    expect(grant.trust).toBeUndefined();
    await starts(owner, "trusted");
    expect((await laptop.next("session.create")).trust).toBeUndefined();
    laptop.close();
  });
});
