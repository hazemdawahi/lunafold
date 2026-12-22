// Push notifications in tests (push.md §9). `FakePush` stands where the makers' push services and the browsers behind
// them are: it takes the place of `fetch`, so nothing leaves this machine, and has the browsers' private keys. Every
// request the hub makes has to pass here: an allowed host, only the contract's headers, a token that verifies, a text
// that decrypts and that contracts/schema/push.json allows. `pushBed` is a deployment under a fake clock around it.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { expect } from "vitest";
import common from "../../../contracts/schema/common.json";
import schema from "../../../contracts/schema/push.json";
import { FakeMachineProvider } from "../../../contracts/ts/src/machine-provider.ts";
import type { App } from "../../src/control/app.ts";
import type { Control } from "../../src/control/control.ts";
import { setProviderFactory } from "../../src/control/provider.ts";
import { setClock } from "../../src/lib/clock.ts";
import { base64url, fromBase64url, randomBytes, sha256Hex } from "../../src/lib/crypto.ts";
import { newId } from "../../src/lib/ids.ts";
import { bootstrap, call, device, ok, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./client.ts";

export const MIN = 60_000;
const enc = new TextEncoder();
const bytes = (s: string) => fromBase64url(s) as Uint8Array<ArrayBuffer>;

// -- the contract's schema -----------------------------------------------------------------------------------

const DEFS: Record<string, Json> = { "": schema.$defs, "common.json": common.$defs };
const KNOWN = new Set(["$ref", "description", "const", "enum", "anyOf", "type", "pattern", "minLength", "maxLength", "minimum", "maximum", "items", "required", "properties", "minProperties", "unevaluatedProperties"]);

/** What of `v` does not fit; only the words of JSON Schema that push.json uses, and any other word fails. */
function problems(v: Json, s: Json, at: string): string[] {
  const out: string[] = [];
  const bad = (what: string) => out.push(`${at}: ${what} (${JSON.stringify(v)})`);
  for (const word of Object.keys(s)) if (!KNOWN.has(word)) throw new Error(`the test does not know the schema word ${word}`);
  if (s.$ref !== undefined) {
    const [file, name] = s.$ref.split("#/$defs/");
    out.push(...problems(v, DEFS[file][name], at));
  }
  const type = v === null ? "null" : Array.isArray(v) ? "array" : Number.isInteger(v) ? "integer" : typeof v;
  if (s.type !== undefined && ![s.type].flat().includes(type)) bad(`is ${type}`);
  if (s.const !== undefined && v !== s.const) bad(`is not ${s.const}`);
  if (s.enum !== undefined && !s.enum.includes(v)) bad("is not in the list");
  if (s.anyOf !== undefined && !s.anyOf.some((one: Json) => problems(v, one, at).length === 0)) bad("fits none of the forms");
  if (typeof v === "string") {
    if (s.pattern !== undefined && !new RegExp(s.pattern, "u").test(v)) bad("does not match");
    if (Array.from(v).length < (s.minLength ?? 0) || Array.from(v).length > (s.maxLength ?? Infinity)) bad("has a wrong length");
  }
  if (typeof v === "number" && (v < (s.minimum ?? -Infinity) || v > (s.maximum ?? Infinity))) bad("is out of range");
  if (type === "array" && s.items !== undefined) v.forEach((x: Json, i: number) => out.push(...problems(x, s.items, `${at}[${i}]`)));
  if (type === "object") {
    for (const k of s.required ?? []) if (!(k in v)) bad(`has no ${k}`);
    if (Object.keys(v).length < (s.minProperties ?? 0)) bad("is empty");
    for (const [k, x] of Object.entries(v)) {
      if (s.properties?.[k] !== undefined) out.push(...problems(x, s.properties[k], `${at}.${k}`));
      else if (s.unevaluatedProperties === false) bad(`has ${k}`);
    }
  }
  return out;
}

export function expectFits(v: Json, def: string): void {
  expect(problems(v, DEFS[""]![def], def)).toEqual([]);
}

// -- the push services and the browsers ------------------------------------------------------------------------

export interface Browser {
  endpoint: string;
  keys: { p256dh: string; auth: string };
}

export interface Got {
  endpoint: string;
  headers: Record<string, string>;
  body: Uint8Array;
  text: string;
  title: string;
  says: string;
  navigate: string;
  tag: string;
}

async function hkdf(salt: Uint8Array, ikm: Uint8Array, info: Uint8Array, length: number): Promise<Uint8Array<ArrayBuffer>> {
  const hmac = async (key: Uint8Array, data: Uint8Array) => {
    const k = await crypto.subtle.importKey("raw", key as Uint8Array<ArrayBuffer>, { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
    return new Uint8Array(await crypto.subtle.sign("HMAC", k, data as Uint8Array<ArrayBuffer>));
  };
  // RFC 5869, written out here, so that the hub's use of the runtime's HKDF has something to be checked against.
  return (await hmac(await hmac(salt, ikm), new Uint8Array([...info, 1]))).slice(0, length);
}

/** The browser's side of RFC 8291: the text of a push for its key pair. */
export async function decrypt(body: Uint8Array, browser: { pair: CryptoKeyPair; keys: Browser["keys"] }): Promise<string> {
  const salt = body.slice(0, 16);
  expect([...body.slice(16, 21)]).toEqual([0, 0, 16, 0, 65]);
  const sender = body.slice(21, 86);
  const senderKey = await crypto.subtle.importKey("raw", sender, { name: "ECDH", namedCurve: "P-256" }, false, []);
  const shared = new Uint8Array(await crypto.subtle.deriveBits({ name: "ECDH", public: senderKey } as unknown as SubtleCryptoDeriveKeyAlgorithm, browser.pair.privateKey, 256));
  const ikm = await hkdf(bytes(browser.keys.auth), shared, new Uint8Array([...enc.encode("WebPush: info\0"), ...bytes(browser.keys.p256dh), ...sender]), 32);
  const key = await crypto.subtle.importKey("raw", await hkdf(salt, ikm, enc.encode("Content-Encoding: aes128gcm\0"), 16), "AES-GCM", false, ["decrypt"]);
  const iv = await hkdf(salt, ikm, enc.encode("Content-Encoding: nonce\0"), 12);
  const record = new Uint8Array(await crypto.subtle.decrypt({ name: "AES-GCM", iv }, key, body.slice(86)));
  const end = record.findLastIndex((b) => b !== 0);
  expect(record[end]).toBe(2);
  return new TextDecoder().decode(record.slice(0, end));
}

export async function newBrowserKeys(): Promise<{ pair: CryptoKeyPair; keys: Browser["keys"] }> {
  const pair = (await crypto.subtle.generateKey({ name: "ECDH", namedCurve: "P-256" }, true, ["deriveBits"])) as CryptoKeyPair;
  const p256dh = base64url(new Uint8Array((await crypto.subtle.exportKey("raw", pair.publicKey)) as ArrayBuffer));
  return { pair, keys: { p256dh, auth: base64url(randomBytes(16)) } };
}

export class FakePush {
  /** Every request, in the order they came. */
  readonly got: Got[] = [];
  /** What was wrong with a request. */
  readonly wrong: unknown[] = [];
  /** What a service answers; a test puts its own here. */
  answer: (endpoint: string) => Response | Promise<Response> = () => new Response(null, { status: 201 });
  /** `publicKey` of `GET /v1/push`. */
  publicKey = "";
  private readonly browsers = new Map<string, { pair: CryptoKeyPair; keys: Browser["keys"] }>();
  private readonly real = globalThis.fetch;

  constructor(private readonly now: () => number) {}

  start(): void {
    globalThis.fetch = ((input: RequestInfo | URL, init?: RequestInit) => this.take(String(input), init ?? {})) as typeof fetch;
  }

  stop(): void {
    globalThis.fetch = this.real;
  }

  async browser(host = "web.push.apple.com"): Promise<Browser> {
    const made = await newBrowserKeys();
    const endpoint = `https://${host}/${base64url(randomBytes(12))}`;
    this.browsers.set(endpoint, made);
    return { endpoint, keys: made.keys };
  }

  private async take(endpoint: string, init: RequestInit): Promise<Response> {
    try {
      this.got.push(await this.read(endpoint, init));
    } catch (err) {
      this.wrong.push(err); // the hub takes any fault for a service that does not answer, so it is kept for the test
      throw err;
    }
    return this.answer(endpoint);
  }

  private async read(endpoint: string, init: RequestInit): Promise<Got> {
    const browser = this.browsers.get(endpoint);
    if (browser === undefined) throw new Error(`a request to ${endpoint}, which is no browser of this test`);
    const headers = Object.fromEntries(new Headers(init.headers));
    expect([init.method, init.redirect, init.signal instanceof AbortSignal]).toEqual(["POST", "manual", true]);
    expect(Object.keys(headers).sort()).toEqual(["authorization", "content-encoding", "content-type", "topic", "ttl", "urgency"]);
    expect([headers["content-type"], headers["content-encoding"]]).toEqual(["application/octet-stream", "aes128gcm"]);
    await this.checkToken(headers["authorization"]!, new URL(endpoint).origin);
    const body = init.body as Uint8Array;
    const text = await decrypt(body, browser);
    const message = JSON.parse(text) as Json;
    expectFits(message, "PushMessage");
    const { title, body: says, navigate, tag } = message.notification;
    expect(headers["topic"]).toBe(tag);
    return { endpoint, headers, body, text, title, says, navigate, tag };
  }

  private async checkToken(authorization: string, aud: string): Promise<void> {
    const [, t, k] = /^vapid t=([\w.-]+), k=([\w-]{87})$/.exec(authorization)!;
    expect(k).toBe(this.publicKey);
    const [head, claims, sig] = t!.split(".") as [string, string, string];
    const key = await crypto.subtle.importKey("raw", bytes(k!), { name: "ECDSA", namedCurve: "P-256" }, false, ["verify"]);
    expect(await crypto.subtle.verify({ name: "ECDSA", hash: "SHA-256" }, key, bytes(sig), enc.encode(`${head}.${claims}`))).toBe(true);
    expect(JSON.parse(atob(head))).toEqual({ typ: "JWT", alg: "ES256" });
    const { exp, ...rest } = JSON.parse(new TextDecoder().decode(bytes(claims)));
    expect(rest).toEqual({ aud, sub: "https://github.com/hazemdawahi/lunafold" });
    // RFC 8292 §2: at most 24 hours ahead.
    expect(exp).toBeGreaterThan(this.now() / 1000);
    expect(exp).toBeLessThanOrEqual(this.now() / 1000 + 86_400);
  }
}

// -- a deployment -------------------------------------------------------------------------------------------------

const stub = () => env.CONTROL.getByName("control");

export function inApp<T>(fn: (app: App, state: DurableObjectState) => T | Promise<T>): Promise<T> {
  return runInDurableObject(stub(), (instance: Control, state) => fn((instance as unknown as { app: App }).app, state));
}

/** A session that a device holds. */
export class Held {
  turnId = "";

  constructor(
    readonly bed: PushBed,
    readonly peer: Peer,
    readonly id: string,
    readonly epoch: number,
  ) {}

  async state(state: "idle" | "running" | "awaiting_permission", extra: Json = {}): Promise<void> {
    expect((await this.peer.request({ type: "session.state", sessionId: this.id, epoch: this.epoch, state, turnId: null, snapshot: null, ...extra })).type).toBe("ack");
  }

  async event(eventKey: string, type: string, data: Json, ts = this.bed.clock.t): Promise<void> {
    const events = [{ eventKey, type, ts, contentHash: await sha256Hex(JSON.stringify(data)), data }];
    expect((await this.peer.request({ type: "session.events", sessionId: this.id, epoch: this.epoch, events })).type).toBe("ack");
  }

  /** A reply starts; `agoMs` makes it one that already ran for so long. */
  async start(agoMs = 0, extra: Json = {}): Promise<void> {
    this.turnId = newId("trn_", this.bed.clock.t);
    await this.event(`turn:${this.turnId}:start`, "turn.started", { turnId: this.turnId, promptId: null, source: "terminal", prompt: null, ...extra }, this.bed.clock.t - agoMs);
    await this.state("running");
  }

  /** The agent says `text`; returns the event's key. */
  async text(text: string): Promise<string> {
    const messageId = newId("m", this.bed.clock.t);
    const eventKey = `msg:${messageId}:0`;
    await this.event(eventKey, "acp.update", { update: { sessionUpdate: "agent_message_chunk", messageId, content: { type: "text", text } }, source: "transcript", promptId: null, recordUuid: null, truncated: null });
    return eventKey;
  }

  async end(stopReason = "end_turn", code: string | null = null): Promise<void> {
    await this.event(`turn:${this.turnId}:end`, "turn.ended", { turnId: this.turnId, stopReason, error: code === null ? null : { code, message: "it broke", retryable: false } });
    await this.state("idle");
  }

  async reply(text: string, agoMs = 0, extra: Json = {}): Promise<void> {
    await this.start(agoMs, extra);
    await this.text(text);
    await this.end();
  }

  /** The agent asks for permission to use a tool of this ACP kind. */
  async ask(kind: string | null = "execute", more: Json = {}): Promise<string> {
    const requestId = newId("per_", this.bed.clock.t);
    const options = [{ optionId: "yes", name: "Allow", kind: "allow_once" }, { optionId: "no", name: "Reject", kind: "reject_once" }];
    await this.event(`perm:${requestId}`, "permission.requested", { requestId, toolCall: { toolCallId: requestId, ...(kind === null ? {} : { kind }), ...more }, options, source: "acp" });
    await this.state("awaiting_permission");
    return requestId;
  }

  /** The agent asks a question as a form. */
  async form(message = "Which one?"): Promise<string> {
    const requestId = newId("eli_", this.bed.clock.t);
    await this.event(`elic:${requestId}`, "elicitation.requested", { requestId, message, requestedSchema: { type: "object", properties: {} }, toolCallId: null });
    await this.state("awaiting_permission");
    return requestId;
  }

  async release(continuation: Json = {}): Promise<void> {
    const c = { needed: false, reason: "none", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null, ...continuation };
    expect((await this.peer.request({ type: "lease.release", sessionId: this.id, epoch: this.epoch, continuation: c, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } })).type).toBe("ack");
  }

  view(): Promise<Json> {
    return ok(call("GET", `/v1/sessions/${this.id}`, { cookie: this.bed.web.cookie }));
  }
}

export class PushBed {
  readonly clock = { t: Date.now() + 3_600_000 };
  readonly push = new FakePush(() => this.clock.t);
  readonly provider = new FakeMachineProvider("fly", "paid");
  dep!: Deployment;
  web!: Web;
  laptop!: Peer;
  phone!: Browser;
  phoneId = "";
  private pages: Peer[] = [];
  private others: Peer[] = [];
  private readonly background: Promise<unknown>[] = [];
  private n = 0;

  /** A computer that is connected, the owner's web session, and one browser that gets pushes. */
  async open(): Promise<this> {
    setClock(() => this.clock.t);
    this.provider.now = () => this.clock.t;
    setProviderFactory(() => this.provider);
    this.push.start();
    this.dep = await bootstrap("fly");
    this.web = await webLogin(this.dep.admin.token);
    await this.mode("laptop");
    await this.restart();
    this.laptop = await this.connect("laptop");
    this.push.publicKey = (await this.status()).publicKey;
    this.phone = await this.push.browser();
    this.phoneId = await this.turnOn(this.phone);
    return this;
  }

  async close(): Promise<void> {
    for (const p of [this.laptop, ...this.pages, ...this.others]) p?.close();
    this.push.stop();
    setClock(null);
    setProviderFactory(null);
  }

  /** Between two tests: no session, no ring, nothing on its way, and the computer awake with a new connection. */
  async clean(): Promise<void> {
    for (const p of [...this.pages, ...this.others]) p.close();
    this.pages = [];
    this.others = [];
    await inApp((app) =>
      app.run(() => {
        for (const s of app.sessions.store.list()) app.sessions.remove(s.sessionId);
        for (const table of ["push_ring", "outbox", "atr"]) app.db.run(`DELETE FROM ${table}`);
        app.db.deleteMeta("machine");
        app.resetCaches();
      }),
    );
    await this.mode("laptop");
    await this.connect("laptop");
  }

  /** The object's memory is gone, as after an eviction. What it runs in the background from now on is kept to wait for. */
  async restart(): Promise<void> {
    await inApp((app) => {
      app.resetCaches();
      app.waitUntil = (p) => void this.background.push(p.catch((err: unknown) => expect.fail(`a background task failed: ${String(err)}`)));
    });
  }

  mode(mode: "laptop" | "auto" | "cloud"): Promise<Json> {
    return ok(call("PUT", "/v1/mode", { cookie: this.web.cookie }, { mode }));
  }

  status(): Promise<Json> {
    return ok(call("GET", "/v1/push", { cookie: this.web.cookie }));
  }

  async turnOn(b: Browser, web = this.web): Promise<string> {
    const res = await call("POST", "/v1/push/addresses", { cookie: web.cookie }, b);
    expect([200, 201]).toContain(res.status);
    return ((await res.json()) as Json).pushId;
  }

  async connect(role: "laptop" | "machine", extra: Json = {}): Promise<Peer> {
    const { peer } = await device(role === "laptop" ? this.dep.laptop.token : this.dep.machine.token, role, extra);
    if (role === "laptop") this.laptop = peer;
    else this.others.push(peer);
    return peer;
  }

  /** A session that `peer` holds, idle. Its project is `shop`; `attached` opens it in a terminal there. */
  async session(o: { agent?: string; cwd?: string; peer?: Peer; attached?: Json } = {}): Promise<Held> {
    const peer = o.peer ?? this.laptop;
    const id = `5e550000-0000-4000-8000-${String(++this.n).padStart(12, "0")}`;
    await this.register(peer, id, o);
    const terminal = o.attached !== undefined;
    const lease = (await peer.request({ type: "lease.request", sessionId: id, kind: terminal ? "tui" : "acp", reason: terminal ? "tui_started" : "local_resume" })).result.lease;
    const held = new Held(this, peer, id, lease.epoch);
    await held.state("idle");
    return held;
  }

  async register(peer: Peer, id: string, o: { agent?: string; cwd?: string; attached?: Json; requestId?: string } = {}): Promise<void> {
    const at = this.clock.t;
    const attached = o.attached ?? null;
    const session = { sessionId: id, agent: o.agent ?? "claude", spaceId: this.dep.space.spaceId, cwd: o.cwd ?? "clients/shop", title: null, kind: attached === null ? "acp" : "tui", stateSync: "full", stateBytes: null, updatedAt: at, createdAt: at, attached, ...(o.requestId === undefined ? {} : { requestId: o.requestId }) };
    expect((await peer.request({ type: "session.register", session })).type).toBe("ack");
  }

  /** A page of the owner; `look` tells what it shows. */
  async page(): Promise<{ peer: Peer; look: (sessionId: string | null, touchedAgoMs?: number, visible?: boolean) => Promise<void> }> {
    const { peer } = await viewer(this.web.cookie);
    this.pages.push(peer);
    const look = async (sessionId: string | null, touchedAgoMs = 0, visible = true): Promise<void> => {
      peer.ws.send(JSON.stringify({ v: 1, ts: this.clock.t, type: "viewer.screen", sessionId, visible, touchedAgoMs }));
      expect((await peer.request({ type: "unsubscribe", topics: [] })).type).toBe("ack"); // it has no answer of its own
    };
    return { peer, look };
  }

  async owner(active: boolean): Promise<void> {
    expect((await this.laptop.request({ type: "presence.owner", active })).type).toBe("ack");
  }

  /**
   * `ms` later the object's alarm comes; returns the pushes that went out. The devices renew their leases and the pages
   * give a sign of life first, as they do all the time, but for those that `silent` names.
   */
  async later(ms: number, silent: Peer[] = []): Promise<Got[]> {
    this.clock.t += ms;
    const leases = await inApp((app) => app.sessions.store.list().flatMap((s) => (s.lease === null ? [] : [{ sessionId: s.sessionId, epoch: s.lease.epoch, holder: s.lease.holderDeviceId }])));
    for (const p of [this.laptop, ...this.others]) {
      if (silent.includes(p) || p.closed !== null || p.ws.readyState !== WebSocket.OPEN) continue;
      const mine = p === this.laptop ? this.dep.laptop.device.deviceId : this.dep.machine.device.deviceId;
      await p.request({ type: "lease.renew", leases: leases.filter((l) => l.holder === mine).map(({ sessionId, epoch }) => ({ sessionId, epoch })) });
    }
    for (const p of this.pages) if (!silent.includes(p) && p.closed === null && p.ws.readyState === WebSocket.OPEN) await p.request({ type: "unsubscribe", topics: [] });
    return this.alarm();
  }

  /** The alarm comes now. */
  async alarm(): Promise<Got[]> {
    const before = this.push.got.length;
    await this.fire();
    await this.settled();
    return this.push.got.slice(before);
  }

  /** The alarm alone: what it sends is still on its way. */
  async fire(): Promise<void> {
    await runDurableObjectAlarm(stub());
  }

  /** What runs in the background is done, and nothing was wrong with it. */
  async settled(): Promise<void> {
    await inApp(async () => {
      while (this.background.length > 0) await this.background.shift();
    });
    if (this.push.wrong.length > 0) throw this.push.wrong[0];
  }

  /** The rings in the database, by key. */
  rings(): Promise<Record<string, Json>> {
    return inApp((_app, state) => Object.fromEntries(state.storage.sql.exec("SELECT k, data FROM push_ring").toArray().map((r) => [r["k"], JSON.parse(r["data"] as string)])));
  }
}
