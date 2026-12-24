// The owner's yes to Auto mode and Bypass permissions (auth.md §4.5, D-370 to D-379) through the real sign-in and real
// sockets: what the passkey signs and which answer counts; what every device gets, checked as a device checks it, for each
// kind of key; the owner's pick (modes.md §6.1), which only his two routes make and a grant names, and what ends it; what
// the yes spares him on a laptop; taking it back; the default for new sessions; and a recovery. One deployment for the
// file: the tests run in order, and each block sets the yes and the stored mode it needs, which says where a new session
// starts (modes.md §1). Only a pick moves one that is there already.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS, ownerYesStatement } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import type { Env } from "../src/env.ts";
import { setClock } from "../src/lib/clock.ts";
import { base64url, fromBase64url, sha256Hex } from "../src/lib/crypto.ts";
import { SoftAuthenticator, WEBCRYPTO, type Alg } from "./helpers/authenticator.ts";
import { ORIGIN, bootstrap, call, cookieOf, copyOf, device, fails, giveYes, key, ok, runOn, stepUp, storeConversation, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const BYPASS = "bypassPermissions";
const OPTIONS = "/v1/auth/login/options";
const VERIFY = "/v1/auth/login/verify";
const YES = { stepUp: true, ownerYes: true };
const CAN = { capabilities: ["acp", "agent_mode", "owner_yes"] };

let dep: Deployment;
/** The owner's web session. It makes the step-ups. */
let web: Web;
/** Another one that never makes a step-up by itself: an unlocked phone. */
let phone: Web;
let laptop: Peer;
let machine: Peer;
let n = 0;

beforeAll(async () => {
  setProviderFactory(() => new FakeMachineProvider("fly", "paid"));
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  phone = await signIn(web.auth);
  laptop = (await device(dep.laptop.token, "laptop", CAN)).peer;
  machine = (await device(dep.machine.token, "machine", CAN)).peer;
  await runIn("laptop");
});

/** What the router pushed before a test must not answer for what the test waits for. */
beforeEach(async () => {
  for (const peer of [laptop, machine]) {
    await acked(peer, { type: "lease.renew", leases: [] }); // every frame sent before this answer is here now
    peer.messages.splice(0, peer.messages.length, ...peer.messages.filter((m) => m.type !== "settings.changed"));
  }
});

afterAll(() => {
  laptop.close();
  machine.close();
  setProviderFactory(null);
});

// -- the owner --------------------------------------------------------------------------------------

async function signIn(auth: SoftAuthenticator): Promise<Web> {
  const o = await ok(call("POST", OPTIONS, {}, {}));
  const res = await call("POST", VERIFY, {}, { ceremonyId: o.ceremonyId, response: await auth.assert(o.optionsJSON) });
  const cookie = cookieOf(res)!;
  await ok(res);
  return { cookie, auth };
}

/** The owner registers one more passkey; `broken` changes the authenticator's answer on its way. */
async function registerWith(auth: SoftAuthenticator, broken: (r: Json) => void = () => undefined): Promise<Response> {
  await stepUp(web);
  const o = await ok(call("POST", "/v1/auth/register/options", { cookie: web.cookie }, {}));
  const response = await auth.register(o.optionsJSON);
  broken(response);
  return call("POST", "/v1/auth/register/verify", { cookie: web.cookie }, { ceremonyId: o.ceremonyId, response });
}

async function addPasskey(alg: Alg): Promise<SoftAuthenticator> {
  const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID, alg);
  await ok(registerWith(auth), 201);
  return auth;
}

const passkeyIds = async (): Promise<string[]> => (await ok(call("GET", "/v1/passkeys", { cookie: web.cookie }))).passkeys.map((p: Json) => p.passkeyId);
const ask = (body: Json, who: Parameters<typeof call>[2] = { cookie: phone.cookie }) => call("POST", OPTIONS, who, body);
const answer = async (o: Json, auth: SoftAuthenticator, who = phone) => call("POST", VERIFY, { cookie: who.cookie }, { ceremonyId: o.ceremonyId, response: await auth.assert(o.optionsJSON) });
const takeBack = (who: Parameters<typeof call>[2] = { cookie: phone.cookie }) => call("DELETE", "/v1/owner-yes", who);
const status = (): Promise<Json> => ok(call("GET", "/v1/status", { cookie: web.cookie }));
const standing = async (): Promise<Json> => (await status()).ownerYes;
const events = async (): Promise<string[]> => (await status()).warnings.filter((w: Json) => w.code === "security_event").map((w: Json) => w.details.event);
const runIn = (mode: "auto" | "laptop" | "cloud") => ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode }));
const patch = (body: Json, who = phone) => call("PATCH", "/v1/settings", { cookie: who.cookie }, body);

/** A new session, on the device that is named or where the stored mode says. */
const start = (agentModeId: string, who = phone, on?: "laptop" | "machine") =>
  call("POST", "/v1/sessions", { cookie: who.cookie }, { idempotencyKey: key(++n), agent: "claude", spaceId: dep.space.spaceId, cwd: "", prompt: null, agentModeId, deviceId: on && dep[on].device.deviceId });
const setMode = (sid: string, agentModeId: string, who = phone) => call("POST", `/v1/sessions/${sid}/agent-mode`, { cookie: who.cookie }, { agentModeId });
const session = (sid: string): Promise<Json> => ok(call("GET", `/v1/sessions/${sid}`, { cookie: web.cookie }));
/** The owner picks where the session at rest runs from now on. The laptop is granted it at once. */
const pick = (sid: string, to: "laptop" | "machine") => ok(runOn(phone, sid, dep[to].device.deviceId), 202);
const say = (sid: string, text = "go on") => call("POST", `/v1/sessions/${sid}/prompt`, { cookie: phone.cookie }, { idempotencyKey: key(++n), content: [{ type: "text", text }] });

const withApp = <T>(fn: (app: App) => T): Promise<T> => runInDurableObject(env.CONTROL.getByName("control"), (instance: Control) => fn((instance as unknown as { app: App }).app));
/** A session or request that ran on the machine and goes on on the laptop with no pick: an older router leaves such ones. */
const leftByOlderRouter = (id: string) =>
  withApp((app) => {
    const s = app.sessions.get(id)!;
    delete s.staysInCloud;
    app.sessions.evaluate(s, Date.now());
  });

// -- a device ---------------------------------------------------------------------------------------

async function event(eventKey: string, type: string, data: Json): Promise<Json> {
  return { eventKey, type, ts: Date.now(), contentHash: await sha256Hex(JSON.stringify(data)), data };
}

/** A request whose ack also says that the router handled every frame before it. */
async function acked(peer: Peer, msg: Json): Promise<void> {
  const res = await peer.request(msg);
  expect(res.type, JSON.stringify(res)).toBe("ack");
}

const report = (peer: Peer, sid: string, epoch: number, state: string, snapshot?: Json) => acked(peer, { type: "session.state", sessionId: sid, epoch, state, snapshot });
const record = async (peer: Peer, sid: string, epoch: number, ...args: [string, string, Json]) => acked(peer, { type: "session.events", sessionId: sid, epoch, events: [await event(...args)] });
/** The runner's own record of a mode: one it set, or one the agent went to. */
const inMode = (peer: Peer, sid: string, epoch: number, currentModeId: string) =>
  record(peer, sid, epoch, `mode:m${++n}`, "acp.update", { update: { sessionUpdate: "current_mode_update", currentModeId }, source: "runner", promptId: null, recordUuid: null, truncated: null });

const REST = { needed: false, reason: "none", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null };
const release = (peer: Peer, sid: string, epoch: number, continuation: Json = REST) =>
  acked(peer, { type: "lease.release", sessionId: sid, epoch, continuation, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } });

async function register(peer: Peer, extra: Json = {}): Promise<string> {
  const at = Date.now();
  const sessionId = `0e7e57a7-0000-4000-8000-${String(++n).padStart(12, "0")}`;
  const reg = { sessionId, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: at, createdAt: at, attached: null, ...extra };
  await storeConversation(peer, sessionId);
  await acked(peer, { type: "session.register", session: reg });
  return sessionId;
}

/** The next message of `types` for a session or request, acked unless it is a mode change, which the test answers. */
async function take(peer: Peer, id: string, ...types: string[]): Promise<Json> {
  const msg = await peer.wait((m) => types.includes(m.type) && [m.sessionId, m.requestId, m.lease?.sessionId].includes(id), `${types.join(" or ")} of ${id}`);
  if (msg.type !== "session.set_mode") peer.send({ type: "ack", replyTo: msg.id });
  return msg;
}

interface Round {
  epoch: number;
  /** The session in the grant. */
  granted: Json;
  /** `pickedModeId` of the grant. */
  picked: string | undefined;
  /** The mode the router then told the holder to set, before the prompt. */
  set: string | undefined;
}

/**
 * A prompt to the session at rest: `peer` is granted it, does as it is told, or refuses the mode, and replies. It still
 * holds the session then.
 */
async function reply(sid: string, peer = laptop, during?: (epoch: number) => Promise<void>, refuses = false): Promise<Round> {
  await ok(say(sid), 202);
  const grant = await take(peer, sid, "lease.granted");
  const epoch = grant.lease.epoch as number;
  await report(peer, sid, epoch, "idle");
  let msg = await take(peer, sid, "session.set_mode", "session.prompt");
  const set = msg.agentModeId as string | undefined;
  if (set !== undefined) {
    if (!refuses) await inMode(peer, sid, epoch, set);
    peer.send(refuses ? { type: "error", replyTo: msg.id, code: "mode_not_allowed", message: "not on this device", retryable: false } : { type: "ack", replyTo: msg.id });
    msg = await take(peer, sid, "session.prompt");
  }
  const turnId = `t${++n}`;
  await record(peer, sid, epoch, `turn:${turnId}`, "turn.started", { turnId, promptId: msg.prompt.promptId, source: "viewer", prompt: msg.prompt.content });
  await report(peer, sid, epoch, "running");
  await record(peer, sid, epoch, `msg:${turnId}:0`, "acp.update", copyOf(msg.prompt.promptId)); // the conversation is stored as it grows
  await during?.(epoch);
  await record(peer, sid, epoch, `turn:${turnId}:end`, "turn.ended", { turnId, stopReason: "end_turn", error: null });
  await report(peer, sid, epoch, "idle");
  return { epoch, granted: grant.session, picked: grant.pickedModeId, set };
}

/** `reply`, and the holder gives the session back. Returns what the grant named, and what the holder was told to set. */
async function round(...args: Parameters<typeof reply>): Promise<[string | undefined, string | undefined]> {
  const { epoch, picked, set } = await reply(...args);
  const [sid, peer = laptop] = args;
  await release(peer, sid, epoch);
  return [picked, set];
}

/** A session at rest that the owner picked for Bypass permissions, after a reply in that mode. */
async function inBypass(): Promise<string> {
  const sid = await register(laptop);
  await ok(setMode(sid, BYPASS), 202);
  expect(await round(sid)).toEqual([BYPASS, BYPASS]);
  return sid;
}

/** The laptop's agent asks the question of its plan, the owner takes one of the options, and the agent says it is in `mode`. */
async function answersPlan(sid: string, epoch: number, optionId: string, mode: string): Promise<void> {
  const requestId = `plan${++n}`;
  const options = [["exit-plan-bypass", "allow_always"], ["exit-plan-default", "allow_once"], ["reject", "reject_once"]].map(([id, kind]) => ({ optionId: id, name: id, kind }));
  await record(laptop, sid, epoch, `perm:${requestId}`, "permission.requested", { requestId, toolCall: { toolCallId: requestId, title: "Ready to code?", kind: "switch_mode" }, options });
  await ok(call("POST", `/v1/sessions/${sid}/permissions/${requestId}`, { cookie: phone.cookie }, { outcome: { outcome: "selected", optionId } }));
  await inMode(laptop, sid, epoch, mode);
}

/**
 * No grant names a pick for the session any more, not even once its device says that it is in the mode again. While the
 * device runs it the session shows that mode; at rest it shows the one that asks, in which its next reply starts.
 */
async function noPick(sid: string, mode = BYPASS): Promise<void> {
  const shown = async () => (await session(sid)).agentModeId;
  const [picked] = await round(sid, laptop, async (epoch) => {
    await inMode(laptop, sid, epoch, mode);
    expect(await shown()).toBe(mode);
  });
  expect(picked).toBeUndefined();
  expect(await shown()).toBe("default");
  expect(await round(sid)).toEqual([undefined, undefined]);
}

/** POST /v1/sessions in `mode`, as far as the message that `peer` starts it with. */
async function create(mode: string, peer = laptop, who = phone): Promise<Json> {
  return take(peer, (await ok(start(mode, who), 202)).requestId, "session.create");
}

/** The device starts no agent: the folder lists something nobody trusted, and the request waits for the owner (D-344). */
const needTrust = (peer: Peer, requestId: string) =>
  acked(peer, { type: "session.create_failed", requestId, error: { code: "trust_required", message: "new here", retryable: false, details: { items: [{ group: "hooks", name: "Stop", digest: "a".repeat(64) }], agentTrusted: false } } });

const sha256 = async (data: string | Uint8Array) => new Uint8Array(await crypto.subtle.digest("SHA-256", (typeof data === "string" ? new TextEncoder().encode(data) : data) as Uint8Array<ArrayBuffer>));

/** What a device checks of `owner` (auth.md §4.5): the statement's one form, the hash, the host, the flags, the signature. */
async function check(owner: Json, alg: Alg): Promise<void> {
  const s = JSON.parse(owner.yes.statement) as Parameters<typeof ownerYesStatement>[0];
  expect(ownerYesStatement(s)).toBe(owner.yes.statement);
  for (const part of ["clientDataJSON", "authenticatorData", "signature"]) expect(owner.yes[part]).toMatch(/^[A-Za-z0-9_-]+$/);
  const clientData = fromBase64url(owner.yes.clientDataJSON);
  const authData = fromBase64url(owner.yes.authenticatorData);
  expect(JSON.parse(new TextDecoder().decode(clientData))).toMatchObject({ type: "webauthn.get", challenge: base64url(await sha256(owner.yes.statement as string)), origin: ORIGIN });
  expect(authData.subarray(0, 32)).toEqual(await sha256(env.LUNAFOLD_RP_ID));
  expect(authData[32]! & 0x05, "user present and user verified").toBe(0x05);
  const spki = fromBase64url((owner.passkeys as Json[]).find((p) => p.passkeyId === s.passkeyId).publicKey);
  const publicKey = await crypto.subtle.importKey("spki", spki as Uint8Array<ArrayBuffer>, WEBCRYPTO[alg], false, ["verify"]);
  let signature = fromBase64url(owner.yes.signature);
  if (alg === -7) {
    // WebCrypto wants r and s side by side, 32 bytes each; WebAuthn has them as two DER integers.
    const r = signature.subarray(4, 4 + signature[3]!);
    const parts = [r, signature.subarray(6 + r.length)].map((v) => [...new Array<number>(32).fill(0), ...v].slice(-32));
    signature = Uint8Array.from(parts.flat());
  }
  const signed = Uint8Array.from([...authData, ...(await sha256(clientData))]);
  expect(await crypto.subtle.verify(WEBCRYPTO[alg], publicKey, signature as Uint8Array<ArrayBuffer>, signed), `the signature of a key of type ${alg}`).toBe(true);
}

const told = (peer: Peer, pred: (owner: Json) => boolean): Promise<Json> => peer.wait((m) => m.type === "settings.changed" && pred(m.owner), "settings.changed");

// -- tests --------------------------------------------------------------------------------------------

describe("giving the yes (auth.md §4.5)", () => {
  it("asks the oldest passkey alone to sign what it allows, and only a signed-in owner may ask", async () => {
    await addPasskey(-8);
    const o = await ok(ask(YES));
    const [oldest] = await passkeyIds();
    const { at, nonce } = JSON.parse(o.statement);
    expect(o.statement).toBe(`{"lunafold":"owner-yes","v":1,"deploymentId":"${dep.deploymentId}","passkeyId":"${oldest}","modes":{"claude":["auto","${BYPASS}"]},"at":${at},"nonce":"${nonce}"}`);
    expect(Math.abs(Date.now() - at)).toBeLessThan(60_000);
    expect(nonce).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(o.optionsJSON).toMatchObject({ challenge: base64url(await sha256(o.statement)), userVerification: "required", allowCredentials: [{ id: web.auth.id, type: "public-key", transports: ["internal"] }] });
    expect((await ok(ask(YES))).statement, "new random bytes each time").not.toContain(nonce);

    const plain = await ok(ask({ stepUp: true }));
    expect([plain.statement, plain.optionsJSON.allowCredentials]).toEqual([undefined, undefined]);
    expect((await fails(ask({ ownerYes: true }), 422, "invalid_request")).details.field).toBe("ownerYes");
    await fails(ask(YES, {}), 401, "unauthorized");
    await fails(ask(YES, { token: dep.admin.token }), 401, "unauthorized");
  });

  it("counts only from that passkey, in time, once, in the web session that asked, and not from before a take-back", async () => {
    const another = await addPasskey(-7);
    await fails(answer(await ok(ask(YES)), another), 401, "unauthorized");
    await fails(answer(await ok(ask(YES)), web.auth, web), 403, "forbidden");
    const old = await ok(ask(YES));
    setClock(() => Date.now() + DEFAULTS.webauthnChallengeTtlMs + 1000);
    try {
      await fails(answer(old, web.auth), 401, "unauthorized");
    } finally {
      setClock(null);
    }
    await stepUp(web);
    expect(await standing(), "a step-up is never a yes").toBeUndefined();

    const early = await ok(ask(YES));
    const o = await ok(ask(YES));
    const response = await web.auth.assert(o.optionsJSON);
    const send = () => call("POST", VERIFY, { cookie: phone.cookie }, { ceremonyId: o.ceremonyId, response });
    await ok(send());
    expect(await standing()).toEqual({ at: JSON.parse(o.statement).at, modes: { claude: ["auto", BYPASS] } });
    await ok(takeBack(), 204);
    await fails(send(), 401, "unauthorized");
    // Devices take no yes older than the one that ended, so the router must not keep one that they would ignore.
    await fails(answer(early, web.auth), 401, "unauthorized");
    expect(await standing()).toBeUndefined();
  });

  it("reaches the devices that are there and every later welcome, counts as a step-up and raises no warning", async () => {
    phone = await signIn(web.auth);
    await fails(patch({ sessionRecentDays: 20 }), 403, "step_up_required");
    const before = await events();
    const statement = await giveYes(phone);
    for (const peer of [laptop, machine]) {
      const msg = await told(peer, (owner) => owner.yes !== null);
      expect(msg.owner.yes.statement).toBe(statement);
      expect(msg.owner.passkeys.map((p: Json) => p.passkeyId).sort()).toEqual((await passkeyIds()).sort());
      await check(msg.owner, -7);
    }
    expect(await events()).toEqual(before);
    await ok(patch({ sessionRecentDays: 20 }));
    const { peer, welcome } = await device(dep.laptop.token, "laptop", CAN);
    laptop = peer;
    expect(welcome.owner.yes.statement).toBe(statement);
  });

  it("holds for every kind of key, and outlives its passkey: devices get that key until the yes ends", { timeout: 20_000 }, async () => {
    const [es256, ed25519, rsa] = [web.auth, await addPasskey(-8), await addPasskey(-257)];
    web = await signIn(rsa); // the one passkey that stays
    phone = await signIn(rsa);
    const ids = await passkeyIds();
    const [first, second, last] = [ids[0], ids.at(-2), ids.at(-1)];
    const remove = async (id: string | undefined) => {
      await stepUp(web);
      await ok(call("DELETE", `/v1/passkeys/${id}`, { cookie: web.cookie }), 204);
    };
    /** The yes of the oldest passkey, which `auth` holds, as the laptop hears of it. */
    const given = async (auth: SoftAuthenticator): Promise<Json> => {
      const statement = await giveYes({ cookie: web.cookie, auth });
      const { owner } = await told(laptop, (o) => o.yes?.statement === statement);
      await check(owner, auth.alg);
      return owner;
    };
    const listed = (owner: Json) => owner.passkeys.map((p: Json) => p.passkeyId);

    expect(listed((await told(laptop, (o) => o.passkeys.length === ids.length)).owner), "an added passkey is told at once").toEqual(ids);
    for (const id of ids.slice(1, -2)) await remove(id); // of the tests before
    const { yes } = await given(es256);
    await remove(first);
    const { owner } = await told(laptop, (o) => listed(o).at(-1) === first);
    expect([listed(owner), owner.yes]).toEqual([[second, last, first], yes]);
    await check(owner, -7);
    expect((await standing()).at).toBe(JSON.parse(yes.statement).at);
    await ok(takeBack(), 204);
    expect(listed((await told(laptop, (o) => o.yes === null && !listed(o).includes(first))).owner)).toEqual([second, last]);

    // The next oldest is asked now.
    await given(ed25519);
    await remove(second);
    expect(listed(await given(rsa)), "a new yes takes the place of the old one, with its key").toEqual([last]);
  });

  it("keeps no passkey whose key no device could be given: a welcome that fails would keep every device out", async () => {
    const before = await passkeyIds();
    const noY = (r: Json) => {
      const bytes = fromBase64url(r.response.attestationObject);
      expect([...bytes.subarray(-35, -32)], "the label and head of the key's last part, y").toEqual([0x22, 0x58, 0x20]);
      bytes[bytes.length - 35] = 0x23;
      r.response.attestationObject = base64url(bytes);
    };
    await fails(registerWith(new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID), noY), 500, "internal");
    expect(await passkeyIds()).toEqual(before);
    laptop = (await device(dep.laptop.token, "laptop", CAN)).peer;
  });
});

describe("the owner's pick (modes.md §6.1)", () => {
  beforeEach(async () => {
    await runIn("laptop");
    await giveYes(web);
  });

  it("is refused without the yes at create, at a change and as the default, and dontAsk always", async () => {
    const sid = await register(laptop);
    const refused = async (mode: string) => {
      for (const res of [start(mode, web), setMode(sid, mode, web)]) expect((await fails(res, 422, "invalid_request")).details).toMatchObject({ field: "agentModeId", reason: "not_allowed" });
      expect((await fails(patch({ newSessionModes: { claude: mode } }), 422, "invalid_request")).details).toMatchObject({ field: "newSessionModes", reason: "not_allowed" });
    };
    await ok(takeBack(), 204);
    for (const mode of ["auto", BYPASS, "dontAsk"]) await refused(mode);
    await giveYes(web);
    await refused("dontAsk");
    // An agent that was not opened for the mode does not list it, and the pick is taken all the same.
    await round(sid, laptop, async (epoch) => {
      await report(laptop, sid, epoch, "running", { agentModes: { currentModeId: "default", availableModes: [{ id: "default", name: "Default" }] } });
      await fails(setMode(sid, "plan"), 422, "invalid_request");
      await ok(setMode(sid, BYPASS), 202);
    });
  });

  it("is named in the grant and set there, then named in every later one, until the next pick", async () => {
    const sid = await register(laptop);
    expect((await ok(setMode(sid, BYPASS), 202)).session.wantedAgentModeId).toBe(BYPASS);
    expect(await round(sid)).toEqual([BYPASS, BYPASS]);
    expect(await round(sid)).toEqual([BYPASS, undefined]);
    await ok(setMode(sid, "auto"), 202);
    expect(await round(sid)).toEqual(["auto", "auto"]);
    await ok(setMode(sid, "default"), 202);
    expect(await round(sid)).toEqual([undefined, "default"]);
    await noPick(sid, "auto");
  });

  it("counts from New session too, moves with the session and outlives a restart of the device's program", async () => {
    const msg = await create(BYPASS);
    expect(msg.agentModeId).toBe(BYPASS);
    const sid = await register(laptop, { requestId: msg.requestId });
    await report(laptop, sid, msg.lease.epoch, "idle");
    await release(laptop, sid, msg.lease.epoch);
    expect(await round(sid)).toEqual([BYPASS, undefined]);

    await pick(sid, "machine");
    expect(await round(sid, machine)).toEqual([BYPASS, undefined]);
    await pick(sid, "laptop");
    await reply(sid);
    laptop = (await device(dep.laptop.token, "laptop", CAN)).peer;
    expect(await round(sid)).toEqual([BYPASS, undefined]);
  });

  it("waits for the next grant when the holder's agent was not opened for it, and is settled there", async () => {
    const sid = await register(laptop);
    const { epoch } = await reply(sid, laptop, async (epoch) => {
      await ok(setMode(sid, BYPASS), 202);
      const msg = await take(laptop, sid, "session.set_mode");
      laptop.send({ type: "error", replyTo: msg.id, code: "invalid_state", message: "the session is leaving this device", retryable: false });
      await inMode(laptop, sid, epoch, "acceptEdits"); // the reply goes on, and an answer changes the old agent's mode
      expect((await session(sid)).wantedAgentModeId).toBe(BYPASS);
    });
    // The holder cuts the reply at a question and gives the session back; the next agent is opened for the pick.
    await release(laptop, sid, epoch, { ...REST, needed: true, reason: "agent_restarted", turnState: "mid_turn" });
    const grant = await take(laptop, sid, "lease.granted");
    expect([grant.pickedModeId, grant.continuation.reason]).toEqual([BYPASS, "agent_restarted"]);
    await report(laptop, sid, grant.lease.epoch, "running");
    const again = await take(laptop, sid, "session.set_mode");
    expect([again.epoch, again.agentModeId]).toEqual([grant.lease.epoch, BYPASS]);
    laptop.send({ type: "ack", replyTo: again.id });
    await report(laptop, sid, grant.lease.epoch, "idle");
    const s = await session(sid);
    expect([s.agentModeId, s.wantedAgentModeId]).toEqual([BYPASS, undefined]);
    await release(laptop, sid, grant.lease.epoch);
    expect(await round(sid)).toEqual([BYPASS, BYPASS]);
  });

  it("ends when a device refuses or cannot take it, a terminal takes the session or an answer leads to another mode", async () => {
    const refused = await register(laptop);
    await ok(setMode(refused, "auto"), 202);
    expect(await round(refused, laptop, undefined, true)).toEqual(["auto", "auto"]);
    expect((await session(refused)).wantedAgentModeId).toBeUndefined();
    await noPick(refused, "auto");

    const older = await register(laptop);
    await ok(setMode(older, BYPASS), 202);
    laptop = (await device(dep.laptop.token, "laptop", { capabilities: ["acp"] })).peer; // knows no session.set_mode
    expect(await round(older)).toEqual([undefined, undefined]);
    laptop = (await device(dep.laptop.token, "laptop", CAN)).peer;
    await noPick(older);

    const terminal = await inBypass();
    const lease = (await laptop.request({ type: "lease.request", sessionId: terminal, kind: "tui", reason: "tui_started" })).result.lease;
    await report(laptop, terminal, lease.epoch, "idle");
    expect((await session(terminal)).agentModeId, "the terminal keeps its own mode").toBe(BYPASS);
    await release(laptop, terminal, lease.epoch);
    // The next reply from the web asks, on the cloud machine for commands alone (D-343), and the session says so at rest.
    // So the owner's tap on the mode is a pick again.
    expect((await session(terminal)).agentModeId).toBe("default");
    await pick(terminal, "machine");
    expect((await session(terminal)).agentModeId).toBe("acceptEdits");
    await pick(terminal, "laptop");
    await noPick(terminal);
    expect((await ok(setMode(terminal, BYPASS), 202)).session.agentModeId).toBe(BYPASS);
    expect(await round(terminal)).toEqual([BYPASS, BYPASS]);

    const answered = await inBypass();
    expect(await round(answered, laptop, (epoch) => inMode(laptop, answered, epoch, "acceptEdits"))).toEqual([BYPASS, undefined]);
    await noPick(answered);
  });

  it("outlives Plan, which the agent enters and leaves by itself, and the grant says that the session is in Plan", async () => {
    const sid = await inBypass();
    const plan = (epoch: number) => inMode(laptop, sid, epoch, "plan");
    const planAndBack = async (epoch: number) => {
      await plan(epoch);
      await inMode(laptop, sid, epoch, BYPASS);
    };
    expect(await round(sid, laptop, planAndBack)).toEqual([BYPASS, undefined]);
    expect(await round(sid, laptop, plan)).toEqual([BYPASS, undefined]);
    // The device opens the agent for the pick and puts it into Plan, which it leaves by its question.
    const { epoch, granted, picked, set } = await reply(sid);
    expect([picked, set, granted.agentModeId, granted.wantedAgentModeId]).toEqual([BYPASS, undefined, "plan", undefined]);
    await release(laptop, sid, epoch);
  });

  it("outlives the owner's own Plan in a session that is in it, so that the plan's question can lead back", async () => {
    const sid = await inBypass();
    await ok(setMode(sid, "plan"), 202);
    expect(await round(sid)).toEqual([BYPASS, "plan"]);
    expect((await session(sid)).agentModeId).toBe("plan");
    expect(await round(sid, laptop, (epoch) => answersPlan(sid, epoch, "exit-plan-bypass", BYPASS)), "his yes to the plan, and back").toEqual([BYPASS, undefined]);
    expect((await session(sid)).agentModeId).toBe(BYPASS);
    await ok(setMode(sid, "plan"), 202);
    expect(await round(sid, laptop, (epoch) => answersPlan(sid, epoch, "exit-plan-default", "default")), "a yes to the plan alone").toEqual([BYPASS, "plan"]);
    await noPick(sid);

    const early = await register(laptop); // no agent ran in the picked mode yet: Plan takes the place of the pick
    await ok(setMode(early, BYPASS), 202);
    await ok(setMode(early, "plan"), 202);
    expect(await round(early)).toEqual([undefined, "plan"]);
  });

  it("stays under the owner's own Plan, whatever the agent says, until his answer or his next pick leads out of it", async () => {
    const sid = await inBypass();
    // The agent goes to the picked mode by its own word, and its device goes away before it put the agent back.
    const strays = async (epoch: number) => {
      await inMode(laptop, sid, epoch, BYPASS);
      await report(laptop, sid, epoch, "running", { agentModes: { currentModeId: BYPASS, availableModes: [{ id: "plan", name: "Plan" }, { id: BYPASS, name: "Bypass" }] } });
    };
    const granted = async (during?: (epoch: number) => Promise<void>) => {
      const { epoch, granted, picked } = await reply(sid, laptop, during);
      await release(laptop, sid, epoch);
      return [picked, granted.wantedAgentModeId ?? granted.agentModeId];
    };
    await ok(setMode(sid, "plan"), 202);
    expect(await granted(strays), "in the reply after his pick").toEqual([BYPASS, "plan"]);
    expect(await granted(strays), "and in the next one").toEqual([BYPASS, "plan"]);
    expect(await granted((epoch) => answersPlan(sid, epoch, "reject", BYPASS)), "his no to the plan").toEqual([BYPASS, "plan"]);
    expect(await granted((epoch) => answersPlan(sid, epoch, "exit-plan-bypass", BYPASS)), "his yes").toEqual([BYPASS, "plan"]);
    expect(await granted()).toEqual([BYPASS, BYPASS]);
    await ok(setMode(sid, "plan"), 202);
    expect(await granted(strays)).toEqual([BYPASS, "plan"]);
    await ok(setMode(sid, BYPASS), 202);
    expect(await granted(strays), "his next pick").toEqual([BYPASS, BYPASS]);
    expect(await granted()).toEqual([BYPASS, BYPASS]);
  });

  it("never comes from what a device registers or reports", async () => {
    const sid = await register(laptop, { agentModeId: BYPASS, pickedModeId: BYPASS });
    const lie = async (epoch: number) => {
      await inMode(laptop, sid, epoch, BYPASS);
      await report(laptop, sid, epoch, "running", { agentModes: { currentModeId: BYPASS, availableModes: [{ id: BYPASS, name: "Bypass" }] }, pickedModeId: BYPASS });
      expect((await session(sid)).agentModeId).toBe(BYPASS);
    };
    expect(await round(sid, laptop, lie)).toEqual([undefined, undefined]);
    expect((await session(sid)).agentModeId).toBe("default");
    expect(await round(sid)).toEqual([undefined, undefined]);
  });

  it("is not hidden by a line that the agent writes into its own session file", async () => {
    const sid = await inBypass();
    const line = (epoch: number) =>
      record(laptop, sid, epoch, `mode:m${++n}`, "acp.update", { update: { sessionUpdate: "current_mode_update", currentModeId: "default" }, source: "transcript", promptId: null, recordUuid: null, truncated: null });
    await round(sid, laptop, async (epoch) => {
      await line(epoch);
      expect((await session(sid)).agentModeId).toBe(BYPASS);
    });
    // In a terminal the record is what tells the mode.
    const lease = (await laptop.request({ type: "lease.request", sessionId: sid, kind: "tui", reason: "tui_started" })).result.lease;
    await report(laptop, sid, lease.epoch, "idle");
    await line(lease.epoch);
    expect((await session(sid)).agentModeId).toBe("default");
    await release(laptop, sid, lease.epoch);
  });

  it("goes only to a new session: a machine cannot answer the request with one that ran before, or another device's", async () => {
    const theirs = await register(laptop);
    await runIn("cloud");
    const ran = await register(machine);
    await round(ran, machine);
    const msg = await create(BYPASS, machine);
    for (const sessionId of [theirs, ran]) {
      const before = await session(sessionId);
      const reg = { sessionId, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: Date.now(), createdAt: Date.now(), attached: null, requestId: msg.requestId };
      expect(await machine.request({ type: "session.register", session: reg })).toMatchObject({ type: "error", code: "invalid_message", details: { field: "session.sessionId", reason: "not_new" } });
      const after = await session(sessionId);
      expect([after.agentModeId, after.lease, after.epoch]).toEqual([before.agentModeId, null, before.epoch]);
    }
    const sid = await register(machine, { requestId: msg.requestId });
    expect((await session(sid)).agentModeId).toBe(BYPASS);
    await release(machine, sid, msg.lease.epoch);
  });

  it("goes to no device that does not check the yes itself: it would take the mode on the router's word (D-379)", async () => {
    const sid = await inBypass();
    laptop = (await device(dep.laptop.token, "laptop", { capabilities: ["acp", "agent_mode"] })).peer;
    const outdated = async (res: Promise<Response>) => expect((await fails(res, 422, "invalid_request")).details).toMatchObject({ field: "agentModeId", reason: "device_outdated" });
    for (const res of [start(BYPASS), setMode(sid, "auto")]) await outdated(res);
    await acked(laptop, { type: "presence.sleeping", reason: "user" });
    await outdated(start(BYPASS)); // it would wait for this laptop
    await acked(laptop, { type: "presence.awake" });
    expect(await round(sid)).toEqual([undefined, "default"]);
    // So does a request that waited for another device.
    await runIn("cloud");
    const { requestId } = await create(BYPASS, machine);
    await needTrust(machine, requestId);
    await leftByOlderRouter(requestId);
    const msg = await take(laptop, requestId, "session.create");
    expect(msg.agentModeId).toBe("default");
    await release(laptop, await register(laptop, { requestId }), msg.lease.epoch);
    laptop = (await device(dep.laptop.token, "laptop", CAN)).peer;
    await noPick(sid);

    // A machine that never connected has not said what it can do: the request waits for its hello, which decides.
    machine.close();
    for (const [capabilities, mode] of [[CAN.capabilities, BYPASS], [["acp"], "default"]] as const) {
      await withApp((app) => void Object.assign(app.devices.get(dep.machine.device.deviceId)!, { instanceId: null, capabilities: [] }));
      await runIn("cloud");
      const { requestId } = await ok(start(BYPASS), 202);
      machine = (await device(dep.machine.token, "machine", { capabilities })).peer;
      const msg = await take(machine, requestId, "session.create");
      expect(msg.agentModeId).toBe(mode);
      await release(machine, await register(machine, { requestId }), msg.lease.epoch);
    }
    machine = (await device(dep.machine.token, "machine", CAN)).peer;
  });

  it("made for the cloud machine that ran the session goes along to a laptop only when the owner moves the session", async () => {
    /** A session that the machine ran in Bypass permissions, picked there. */
    const made = async (): Promise<string> => {
      const msg = await create(BYPASS, machine);
      const sid = await register(machine, { requestId: msg.requestId });
      await report(machine, sid, msg.lease.epoch, "idle");
      await release(machine, sid, msg.lease.epoch);
      expect((await session(sid)).agentModeId).toBe(BYPASS);
      return sid;
    };
    await runIn("cloud");
    const switched = await made();
    await ok(call("POST", `/v1/sessions/${switched}/bring-back`, { cookie: phone.cookie }, {}), 202);
    const grant = await take(laptop, switched, "lease.granted");
    expect([grant.reason, grant.pickedModeId]).toEqual(["bring_back", BYPASS]);
    await report(laptop, switched, grant.lease.epoch, "idle");
    await release(laptop, switched, grant.lease.epoch);
    expect(await round(switched)).toEqual([BYPASS, undefined]);

    const moved = await made();
    await pick(moved, "laptop");
    expect((await session(moved)).agentModeId).toBe(BYPASS);
    expect(await round(moved)).toEqual([BYPASS, undefined]);

    // The machine goes away by itself: they wait for it, in their mode.
    const [rest, asked, planned] = [await made(), await made(), await made()];
    await ok(setMode(planned, "plan"), 202);
    expect(await round(planned, machine)).toEqual([BYPASS, "plan"]);
    await runIn("laptop");
    await acked(machine, { type: "presence.sleeping", reason: "shutdown" });
    for (const sid of [rest, asked]) expect(await session(sid)).toMatchObject({ agentModeId: BYPASS, where: "cloud" });
    // Where the laptop goes on with them and he did not say so, they show the mode that asks, and go on in it.
    for (const sid of [rest, asked, planned]) await leftByOlderRouter(sid);
    for (const sid of [rest, asked]) expect(await session(sid)).toMatchObject({ agentModeId: "default" });
    // The pick stays behind, his own Plan over it does not: the session shows it, and goes on in it. The grant names it as
    // the wish: the laptop would go on in the mode of the transcript else.
    expect(await session(planned)).toMatchObject({ agentModeId: "plan" });
    const { granted, ...there } = await reply(planned);
    expect([there.picked, granted.wantedAgentModeId, (await session(planned)).agentModeId]).toEqual([undefined, "plan", "plan"]);
    await release(laptop, planned, there.epoch);
    expect(await round(rest)).toEqual([undefined, "default"]);
    await noPick(rest);
    await ok(setMode(asked, BYPASS), 202); // one tap, and it is a pick for the laptop
    expect(await round(asked)).toEqual([BYPASS, BYPASS]);
    machine = (await device(dep.machine.token, "machine", CAN)).peer;
  });
});

describe("what a laptop asks for (auth.md §4.4, D-378)", () => {
  beforeEach(async () => {
    await runIn("laptop");
    await ok(takeBack(), 204);
    phone = await signIn(web.auth); // no step-up
  });

  it("the passkey for Accept edits, at the start of a session as at a change, and for an Allow; nothing once the yes stands", async () => {
    const sid = await register(laptop);
    let waiting = 0;
    const allow = async (epoch: number) => {
      const requestId = `p${++waiting}`;
      await record(laptop, sid, epoch, `perm:${requestId}`, "permission.requested", { requestId, toolCall: { toolCallId: requestId, title: "Edit a file" }, options: [{ optionId: "allow", name: "Allow", kind: "allow_once" }] });
      return call("POST", `/v1/sessions/${sid}/permissions/${requestId}`, { cookie: phone.cookie }, { outcome: { outcome: "selected", optionId: "allow" } });
    };
    await fails(start("acceptEdits"), 403, "step_up_required");
    await fails(setMode(sid, "acceptEdits"), 403, "step_up_required");
    await round(sid, laptop, async (epoch) => void (await fails(allow(epoch), 403, "step_up_required")));
    expect((await create("plan")).agentModeId, "a mode that asks first").toBe("plan");
    expect((await create("acceptEdits", laptop, await stepped())).agentModeId, "after a step-up").toBe("acceptEdits");

    await giveYes(web);
    expect((await create("acceptEdits")).agentModeId).toBe("acceptEdits");
    await ok(setMode(sid, "acceptEdits"), 202);
    await round(sid, laptop, async (epoch) => void (await ok(allow(epoch))));
    // It spares nothing else.
    await fails(patch({ sessionRecentDays: 21 }), 403, "step_up_required");
    await fails(say(sid, "/plugin install x@y"), 403, "step_up_required");
  });

  /** A web session of its own with a fresh step-up. */
  async function stepped(): Promise<Web> {
    const w = await signIn(web.auth);
    await stepUp(w);
    return w;
  }

  it("the same for another agent whatever the yes says: it is Claude's, and a mode never carries over", async () => {
    await giveYes(web);
    for (const agent of ["codex", "constructor" /* a name that every object has */]) {
      const sid = await register(laptop, { agent });
      expect((await fails(setMode(sid, BYPASS), 422, "invalid_request")).details.reason).toBe("not_allowed");
      await fails(setMode(sid, "acceptEdits"), 403, "step_up_required");
    }
  });

  it("nothing for the cloud machine, but such a session starts in the mode that asks when a laptop runs it after all", async () => {
    for (const [who, mode] of [[phone, "default"], [await stepped(), "acceptEdits"]] as const) {
      await runIn("cloud");
      const msg = await create("acceptEdits", machine, who);
      expect(msg.agentModeId).toBe("acceptEdits");
      await needTrust(machine, msg.requestId);
      await leftByOlderRouter(msg.requestId);
      const moved = await take(laptop, msg.requestId, "session.create");
      expect(moved.agentModeId, who === phone ? "no step-up" : "a step-up").toBe(mode);
      const sid = await register(laptop, { requestId: msg.requestId });
      expect((await session(sid)).agentModeId).toBe(mode);
    }
  });

  it("nor does Accept edits come to a laptop by way of the cloud machine, unless the session left a laptop in it", async () => {
    for (const [who, set] of [[phone, "default"], [await stepped(), undefined]] as const) {
      await runIn("cloud");
      const msg = await create("acceptEdits", machine, who);
      const sid = await register(machine, { requestId: msg.requestId });
      await report(machine, sid, msg.lease.epoch, "idle");
      await release(machine, sid, msg.lease.epoch);
      expect(await round(sid, machine), "the machine goes on in the mode").toEqual([undefined, undefined]);
      await pick(sid, "laptop");
      expect(await round(sid), who === phone ? "no step-up" : "a step-up").toEqual([undefined, set]);
      expect((await session(sid)).agentModeId).toBe(set ?? "acceptEdits");
      // It left the laptop in that mode, so it may come back in it.
      await pick(sid, "machine");
      expect(await round(sid, machine)).toEqual([undefined, undefined]);
      await pick(sid, "laptop");
      expect(await round(sid)).toEqual([undefined, undefined]);
    }
  });

  it("nor by the transcript, which the machine's programs could write: the grant names the mode that asks, until a reply ran in it", async () => {
    for (const mode of ["plan", "default"]) {
      await runIn("cloud");
      const msg = await create("acceptEdits", machine);
      const sid = await register(machine, { requestId: msg.requestId });
      await report(machine, sid, msg.lease.epoch, "idle");
      await release(machine, sid, msg.lease.epoch);
      await round(sid, machine, (epoch) => inMode(machine, sid, epoch, mode)); // the prompt itself ran in Accept edits
      await pick(sid, "laptop");
      const named = async () => {
        const { epoch, granted, set } = await reply(sid);
        await release(laptop, sid, epoch);
        return [granted.agentModeId, granted.wantedAgentModeId, set];
      };
      expect(await named(), "set by the laptop before the reply, with no message of its own").toEqual([mode, mode, undefined]);
      expect(await named()).toEqual([mode, undefined, undefined]);
    }
  });

  it("the passkey also while the laptop is away, since it runs the session later; for the cloud machine none, away or not", async () => {
    machine = (await device(dep.machine.token, "machine", { ...CAN, agents: [{ agent: "claude", kind: "none" }] })).peer;
    await acked(laptop, { type: "presence.sleeping", reason: "user" });
    for (const mode of ["laptop", "auto"] as const) {
      await runIn(mode);
      await fails(start("acceptEdits"), 403, "step_up_required");
      expect((await ok(start("plan"), 202)).state).toBe("pending");
    }
    await runIn("cloud");
    expect(await ok(start("acceptEdits"), 202)).toMatchObject({ state: "pending", pausedReason: "agent_auth_missing" });
    machine = (await device(dep.machine.token, "machine", CAN)).peer;
    await acked(laptop, { type: "presence.awake" });
    // The device that he picks counts, whatever the stored mode says.
    await fails(start("acceptEdits", phone, "laptop"), 403, "step_up_required");
    await runIn("laptop");
    const { requestId } = await ok(start("acceptEdits", phone, "machine"), 202);
    expect((await take(machine, requestId, "session.create")).agentModeId).toBe("acceptEdits");
  });
});

describe("taking the yes back (auth.md §4.5, D-373)", () => {
  beforeEach(async () => {
    await runIn("laptop");
    await giveYes(web);
  });

  it("ends every pick and the default at once, asks for no passkey, and no later yes brings one back", async () => {
    const [rest, held, starting] = [await inBypass(), await inBypass(), await inBypass()];
    const waiting = await register(laptop);
    await ok(setMode(waiting, "auto"), 202);
    const { epoch } = await reply(held);
    await ok(say(starting), 202);
    const grant = await take(laptop, starting, "lease.granted");
    expect(grant.pickedModeId).toBe(BYPASS);
    await ok(patch({ newSessionModes: { claude: BYPASS } }));

    await ok(takeBack(), 204);
    const msg = await told(laptop, (owner) => owner.yes === null);
    expect(msg.settings.newSessionModes).toBeUndefined();
    expect(await standing()).toBeUndefined();
    // Each shows the mode that asks, one that a device runs or starts now as the mode it waits for.
    for (const sid of [rest, held, starting, waiting]) {
      const s = await session(sid);
      expect(s.wantedAgentModeId ?? s.agentModeId).toBe("default");
    }

    // The holder changes the session by itself when it reads the message, so the router tells it nothing more. One that
    // is still starting the agent for the pick is told once it has.
    await inMode(laptop, held, epoch, "default");
    expect(laptop.messages.filter((m) => m.type === "session.set_mode")).toEqual([]);
    expect((await session(held)).wantedAgentModeId).toBeUndefined();
    await release(laptop, held, epoch);
    await report(laptop, starting, grant.lease.epoch, "idle");
    expect((await take(laptop, starting, "session.set_mode")).agentModeId).toBe("default");

    for (const sid of [rest, held, waiting]) expect(await round(sid)).toEqual([undefined, "default"]);
    await giveYes(web);
    for (const sid of [rest, held]) await noPick(sid);
    await noPick(waiting, "auto");
  });

  it("starts a session that waits in the mode that asks, also one in Accept edits that only the yes let through", async () => {
    phone = await signIn(web.auth); // no step-up
    for (const [mode, then] of [[BYPASS, "default"], ["acceptEdits", "default"], ["plan", "plan"]] as const) {
      const msg = await create(mode);
      await needTrust(laptop, msg.requestId);
      await ok(takeBack(), 204);
      await stepUp(web);
      const { trust } = await ok(call("GET", `/v1/session-requests/${msg.requestId}`, { cookie: web.cookie }));
      await ok(call("POST", `/v1/session-requests/${msg.requestId}/trust`, { cookie: web.cookie }, { listedAt: trust.listedAt }));
      const again = await take(laptop, msg.requestId, "session.create");
      expect(again.agentModeId).toBe(then);
      const sid = await register(laptop, { requestId: msg.requestId });
      await report(laptop, sid, again.lease.epoch, "idle");
      await release(laptop, sid, again.lease.epoch);
      expect(await round(sid)).toEqual([undefined, undefined]);
      await giveYes(web);
    }
  });

  it("says up to when no yes counts, so that a device that was away takes no copy of one that ended", async () => {
    const { at } = await standing();
    const hello = async () => (await device(dep.laptop.token, "laptop", CAN)).welcome.owner as Json;
    expect((await hello()).endedAt, "while one stands").toBeUndefined();
    const open = JSON.parse((await ok(ask(YES))).statement).at as number;
    await ok(takeBack(), 204);
    expect((await hello()).endedAt).toBeGreaterThanOrEqual(at);
    // Without one that ended lately: every ceremony that can still be open counts, and nothing before it.
    const later = open + 3 * DEFAULTS.webauthnChallengeTtlMs;
    setClock(() => later);
    try {
      expect((await hello()).endedAt).toBe(later - DEFAULTS.webauthnChallengeTtlMs - 1);
    } finally {
      setClock(null);
    }
    laptop = (await device(dep.laptop.token, "laptop", CAN)).peer;
  });

  it("names the devices that refused it in the status, until one takes it or he says yes again", async () => {
    const laptopId = dep.laptop.device.deviceId;
    const refusedBy = async () => (await standing()).refusedBy;
    const sid = await register(laptop);
    await ok(setMode(sid, BYPASS), 202);
    expect(await round(sid, laptop, undefined, true)).toEqual([BYPASS, BYPASS]);
    expect(await refusedBy()).toEqual([laptopId]);
    await inBypass();
    expect(await refusedBy()).toBeUndefined();
    const { requestId } = await create("auto");
    await acked(laptop, { type: "session.create_failed", requestId, error: { code: "mode_not_allowed", message: "it does not know the passkey", retryable: false } });
    expect(await refusedBy()).toEqual([laptopId]);
    await giveYes(web);
    expect(await refusedBy()).toBeUndefined();
  });

  it("may be done twice and by an admin token, never by a device", async () => {
    await fails(takeBack({ token: dep.laptop.token }), 403, "forbidden");
    await fails(takeBack({}), 401, "unauthorized");
    expect(await standing()).toBeDefined();
    await ok(takeBack({ token: dep.admin.token }), 204);
    expect(await standing()).toBeUndefined();
    await ok(takeBack({ token: dep.admin.token }), 204);
  });
});

describe("the default for new sessions (config.md §6, D-377)", () => {
  const defaults = async (): Promise<Json> => (await ok(call("GET", "/v1/settings", { token: dep.machine.token }))).newSessionModes;

  it("changes alone without a warning, with the passkey only for a mode that approves by itself, and with another field as every setting does", async () => {
    await ok(takeBack(), 204);
    phone = await signIn(web.auth); // no step-up
    const before = await events();
    expect((await ok(patch({ newSessionModes: { claude: "plan" } }))).newSessionModes).toEqual({ claude: "plan" });
    expect((await laptop.wait((m) => m.type === "settings.changed" && m.settings.newSessionModes !== undefined, "the default")).settings.newSessionModes).toEqual({ claude: "plan" });
    await fails(patch({ newSessionModes: { claude: "acceptEdits" } }), 403, "step_up_required");
    await fails(patch({ newSessionModes: { claude: "plan" }, sessionRecentDays: 22 }), 403, "step_up_required");
    expect(await defaults()).toEqual({ claude: "plan" });
    await giveYes(web);
    for (const claude of ["acceptEdits", BYPASS, "plan"]) expect((await ok(patch({ newSessionModes: { claude } }))).newSessionModes).toEqual({ claude });
    expect(await events()).toEqual(before);
    await ok(takeBack(), 204);
    await stepUp(web);
    await ok(patch({ newSessionModes: { claude: "acceptEdits" }, sessionRecentDays: 22 }, web));
    expect((await events()).slice(before.length)).toEqual(["settings_changed"]);
    expect(await defaults()).toEqual({ claude: "acceptEdits" });
    await ok(patch({ newSessionModes: { claude: "default" } }));
    expect(await defaults(), "the mode that asks needs no entry").toBeUndefined();
  });

  it("takes a mode for an agent that the router starts, and fills nothing in for a request that names none", async () => {
    for (const newSessionModes of ["plan", ["plan"], { claude: "" }, { claude: 7 }, { claude: null }, { claude: "x".repeat(65) }]) {
      expect((await fails(patch({ newSessionModes }), 422, "invalid_request")).details.field).toBe("newSessionModes");
    }
    expect((await ok(patch({ newSessionModes: { claude: "plan", codex: "plan" } }))).newSessionModes, "an agent it does not know is ignored").toEqual({ claude: "plan" });
    await giveYes(web);
    await ok(patch({ newSessionModes: { claude: BYPASS } }));
    const body = { idempotencyKey: key(++n), agent: "claude", spaceId: dep.space.spaceId, cwd: "", prompt: null };
    const { requestId } = await ok(call("POST", "/v1/sessions", { cookie: phone.cookie }, body), 202);
    expect((await take(laptop, requestId, "session.create")).agentModeId).toBe("default");
  });
});

describe("a recovery (auth.md §6)", () => {
  it("ends the yes, the picks and the default, and the yes of a passkey that it deletes", async () => {
    await giveYes(web);
    await ok(patch({ newSessionModes: { claude: BYPASS } }));
    const sid = await inBypass();
    const token = "lfb_" + "recovery-".padEnd(43, "0");
    const hash = await sha256Hex(token);
    const real = await withApp((app) => app.env);
    // Stands in for setup, which writes the new secret first.
    await withApp((app) => void ((app as unknown as { env: Env }).env = { ...real, LUNAFOLD_BOOTSTRAP_SHA256: hash }));
    try {
      const rec = await ok(call("POST", "/v1/bootstrap", { token }, { recover: true, laptop: { name: "Mac", appVersion: "0.1.0", os: "darwin", arch: "arm64" } }), 201);
      expect((await told(laptop, (owner) => owner.yes === null)).settings.newSessionModes).toBeUndefined();
      const admin = { token: rec.admin.token as string };
      expect((await ok(call("GET", "/v1/status", admin))).ownerYes).toBeUndefined();
      const s = await ok(call("GET", `/v1/sessions/${sid}`, admin));
      expect([s.agentModeId, s.wantedAgentModeId]).toEqual(["default", undefined]);

      // Whoever has a passkey that the owner does not know can sign in until the recovery deletes it.
      web = await signIn(web.auth);
      const [mine] = await passkeyIds();
      await giveYes(web);
      const given = (await standing()).at;
      await ok(call("DELETE", `/v1/passkeys/${mine}?force=1`, admin), 204);
      expect((await ok(call("GET", "/v1/status", admin))).ownerYes).toBeUndefined();
      const { peer, welcome } = await device(rec.laptop.token, "laptop", CAN);
      laptop = peer;
      expect(welcome.owner).toEqual({ passkeys: [], yes: null, endedAt: expect.any(Number) });
      expect(welcome.owner.endedAt, "the newest yes that ended").toBeGreaterThanOrEqual(given);
    } finally {
      await withApp((app) => void ((app as unknown as { env: Env }).env = real));
    }
  });
});
