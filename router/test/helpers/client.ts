// Test client: requests through the real Worker entry (exports.default), the real bootstrap, passkey and token
// flows, and WebSocket peers speaking stream.md. No auth bypass exists anywhere.
import { runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { expect } from "vitest";
import { contentIdOf, crc32, crc32Hex, sha256Hex } from "../../../contracts/ts/src/files-service.ts";
import { TUNNEL_SUBPROTOCOL } from "../../../contracts/ts/src/index.ts";
import type { App } from "../../src/control/app.ts";
import { SoftAuthenticator } from "./authenticator.ts";

export const ORIGIN = env.LUNAFOLD_ORIGIN;
export const BOOTSTRAP_TOKEN = "lfb_" + "test-bootstrap-token-".padEnd(43, "0");

export interface Who {
  token?: string;
  cookie?: string;
  /** Send `Lunafold-Request: 1` on cookie writes (default true). */
  csrf?: boolean;
  /** Origin header; default ORIGIN for cookie requests, none otherwise; null = none. */
  origin?: string | null;
  ip?: string;
  /** What Cloudflare says of the connection: the network's operator and the country (`request.cf`); default nothing. */
  cf?: { asn?: number; country?: string };
  basic?: string;
}

export async function call(method: string, path: string, who: Who = {}, body?: unknown, headers: Record<string, string> = {}): Promise<Response> {
  const h = new Headers(headers);
  if (who.token !== undefined) h.set("Authorization", `Bearer ${who.token}`);
  if (who.basic !== undefined) h.set("Authorization", `Basic ${btoa(who.basic)}`);
  if (who.cookie !== undefined) {
    h.set("Cookie", who.cookie);
    if (method !== "GET" && method !== "HEAD" && who.csrf !== false) h.set("Lunafold-Request", "1");
  }
  const origin = who.origin === undefined ? (who.cookie !== undefined ? ORIGIN : null) : who.origin;
  if (origin !== null) h.set("Origin", origin);
  h.set("CF-Connecting-IP", who.ip ?? "192.0.2.10");
  let b: BodyInit | undefined;
  if (body instanceof Uint8Array) {
    b = body;
    h.set("Content-Length", String(body.byteLength));
  } else if (body !== undefined) {
    const text = JSON.stringify(body);
    b = text;
    if (!h.has("Content-Type")) h.set("Content-Type", "application/json");
    h.set("Content-Length", String(new TextEncoder().encode(text).byteLength));
  }
  const res = await exports.default.fetch(new Request(ORIGIN + path, { method, headers: h, ...(b !== undefined ? { body: b } : {}), ...(who.cf === undefined ? {} : { cf: who.cf }) }));
  if (yes.given && method === "POST" && res.status === 201 && /^\/v1\/(enroll|devices|bootstrap)$/.test(path)) await hasTheYes(await res.clone().json());
  return res;
}

/**
 * A server of a test has the person's yes to the whole folder from its first moment on, as one that `npx lunafold add` brought
 * (whole-folder.md §1). Only the tests about the yes itself turn that off.
 */
export const yes = { given: true };
const hasTheYes = ({ device, machine }: Json): Promise<void> =>
  runInDurableObject(env.CONTROL.getByName("control"), (i) => {
    const { devices } = (i as unknown as { app: App }).app;
    const d = devices.get((device ?? machine?.device ?? machine)?.deviceId ?? "");
    if (d?.kind === "machine" && d.wholeFolder === undefined) devices.save({ ...d, wholeFolder: { at: d.createdAt, by: "" } });
  });

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type Json = any;

export async function ok(res: Response | Promise<Response>, status = 200): Promise<Json> {
  const r = await res;
  const text = await r.text();
  if (r.status !== status) throw new Error(`expected ${status}, got ${r.status}: ${text}`);
  return text === "" ? null : JSON.parse(text);
}

export async function fails(res: Response | Promise<Response>, status: number, code: string): Promise<Json> {
  const r = await res;
  const text = await r.text();
  if (r.status !== status) throw new Error(`expected ${status} ${code}, got ${r.status}: ${text}`);
  const body = JSON.parse(text);
  expect(body.error.code).toBe(code);
  return body.error;
}

export function cookieOf(res: Response): string | null {
  for (const [k, v] of res.headers) {
    if (k.toLowerCase() === "set-cookie") {
      const pair = v.split(";")[0]!;
      if (!pair.endsWith("=")) return pair;
    }
  }
  return null;
}

export interface Deployment {
  deploymentId: string;
  laptop: { device: Json; token: string };
  admin: { token: string };
  machine: Json;
  space: Json;
}

export async function bootstrap(provider: "fly" | "own" | "none" = "fly"): Promise<Deployment> {
  return ok(
    call(
      "POST",
      "/v1/bootstrap",
      { token: BOOTSTRAP_TOKEN },
      { laptop: { name: "Test MacBook", appVersion: "0.1.0", os: "darwin", arch: "arm64" }, space: { name: "Files" }, machine: { provider, name: "cloud" } },
    ),
    201,
  );
}

/** The person's yes to the whole folder on a server, from the computer of the deployment (whole-folder.md §1). */
export const saysYes = (dep: Deployment, deviceId: string): Promise<Json> => ok(call("POST", `/v1/devices/${deviceId}/whole-folder`, { token: dep.laptop.token }), 204);

export interface Web {
  cookie: string;
  auth: SoftAuthenticator;
}

/** Registers a passkey with a setup code minted by the admin token (auth.md §6) and returns the web session. */
export async function webLogin(adminToken: string): Promise<Web> {
  const sc = await ok(call("POST", "/v1/setup-codes", { token: adminToken }, {}), 201);
  const opts = await ok(call("POST", "/v1/auth/register/options", {}, { setupCode: sc.code }));
  const auth = new SoftAuthenticator(ORIGIN, env.LUNAFOLD_RP_ID);
  const response = await auth.register(opts.optionsJSON);
  const res = await call("POST", "/v1/auth/register/verify", {}, { ceremonyId: opts.ceremonyId, response, name: "Test key" });
  const cookie = cookieOf(res);
  await ok(res, 201);
  if (cookie === null) throw new Error("no session cookie");
  return { cookie, auth };
}

/** Passkey step-up (auth.md §4.4) of an existing web session; with `ownerYes` the owner's yes too. Returns the options. */
export async function stepUp(web: Web, ownerYes?: true): Promise<Json> {
  const o = await ok(call("POST", "/v1/auth/login/options", { cookie: web.cookie }, { stepUp: true, ownerYes }));
  const response = await web.auth.assert(o.optionsJSON);
  const res = await call("POST", "/v1/auth/login/verify", { cookie: web.cookie }, { ceremonyId: o.ceremonyId, response });
  const c = cookieOf(res);
  await ok(res);
  if (c !== null) web.cookie = c;
  return o;
}

/** The owner's yes to Auto mode and Bypass permissions (auth.md §4.5). Returns the statement it signed. */
export const giveYes = async (web: Web): Promise<string> => (await stepUp(web, true)).statement;

/** The owner picks the device a session runs on (files-api.md §10.7, D-452): "Continue on build-box", "Move here". */
export const runOn = (web: Web, id: string, deviceId: string, when?: "now" | "turn_end"): Promise<Response> =>
  call("POST", `/v1/sessions/${id}/run-on`, { cookie: web.cookie }, { deviceId, ...(when === undefined ? {} : { when }) });

export const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

let instanceCounter = 0;
/** A 26-character instance id (stream.md hello). */
export function instanceId(): string {
  instanceCounter += 1;
  return ("INSTANCE" + String(instanceCounter)).padEnd(26, "0");
}

let msgCounter = 0;

/** A WebSocket peer that records every frame and close. */
export class Peer {
  readonly messages: Json[] = [];
  closed: { code: number; reason: string } | null = null;

  constructor(
    readonly ws: WebSocket,
    readonly who: Who = {},
  ) {
    ws.binaryType = "arraybuffer";
    ws.addEventListener("message", (e) => {
      this.messages.push(typeof e.data === "string" ? JSON.parse(e.data) : e.data);
    });
    ws.addEventListener("close", (e) => {
      this.closed = { code: e.code, reason: e.reason };
    });
  }

  send(msg: Record<string, unknown>): string {
    msgCounter += 1;
    const id = (msg["id"] as string | undefined) ?? `m${msgCounter}`;
    this.ws.send(JSON.stringify({ v: 1, ts: Date.now(), id, ...msg }));
    return id;
  }

  async wait<T = Json>(pred: (m: Json) => boolean, what = "message", timeoutMs = 3000): Promise<T> {
    const start = Date.now();
    for (;;) {
      const i = this.messages.findIndex(pred);
      if (i >= 0) return this.messages.splice(i, 1)[0] as T;
      if (this.closed !== null) throw new Error(`socket closed (${this.closed.code} ${this.closed.reason}) while waiting for ${what}`);
      if (Date.now() - start > timeoutMs) throw new Error(`timed out waiting for ${what}; got ${JSON.stringify(this.messages.map((m) => m.type))}`);
      await sleep(5);
    }
  }

  next<T = Json>(type: string, timeoutMs?: number): Promise<T> {
    return this.wait((m) => m.type === type, type, timeoutMs);
  }

  reply<T = Json>(id: string, timeoutMs?: number): Promise<T> {
    return this.wait((m) => m.replyTo === id, `reply to ${id}`, timeoutMs);
  }

  /** Sends and waits for the ack (or error) frame. */
  async request<T = Json>(msg: Record<string, unknown>): Promise<T> {
    return this.reply<T>(this.send(msg));
  }

  async waitClosed(timeoutMs = 3000): Promise<{ code: number; reason: string }> {
    const start = Date.now();
    while (this.closed === null) {
      if (Date.now() - start > timeoutMs) throw new Error("socket not closed");
      await sleep(5);
    }
    return this.closed;
  }

  close(): void {
    try {
      this.ws.close(1000, "done");
    } catch {
      // already closed
    }
  }
}

export async function upgrade(path: string, who: Who, protocol = "lunafold.v1"): Promise<Response> {
  const h = new Headers({ Upgrade: "websocket", "Sec-WebSocket-Protocol": protocol });
  if (who.token !== undefined) h.set("Authorization", `Bearer ${who.token}`);
  if (who.cookie !== undefined) h.set("Cookie", who.cookie);
  const origin = who.origin === undefined ? (who.cookie !== undefined ? ORIGIN : null) : who.origin;
  if (origin !== null) h.set("Origin", origin);
  return exports.default.fetch(new Request(ORIGIN + path, { headers: h, ...(who.cf === undefined ? {} : { cf: who.cf }) }));
}

export async function connect(path: "/v1/ws/device" | "/v1/ws/view" | `/v1/ws/tunnel?peer=${string}`, who: Who, protocol?: string): Promise<Peer> {
  const res = await upgrade(path, who, protocol);
  if (res.status !== 101 || res.webSocket === null) throw new Error(`upgrade failed: ${res.status} ${await res.text()}`);
  res.webSocket.accept();
  return new Peer(res.webSocket, who);
}

/** One side of a tunnel (stream.md §12.2), before `tunnel.ready`. Its binary messages are ArrayBuffers. */
export const tunnel = (token: string, peer: string): Promise<Peer> => connect(`/v1/ws/tunnel?peer=${peer}`, { token }, TUNNEL_SUBPROTOCOL);

/** A machine's `device.status` with these listening ports (stream.md §7.6, §7.8). */
export function portReport(ports: unknown): Record<string, unknown> & { type: string } {
  return { type: "device.status", status: { sync: { state: "idle", namespaces: [], guards: [] }, agents: [], diskFreeBytes: null, uptimeS: 1, warnings: [], ports } };
}

export const node = (port: number) => ({ port, program: "node", spaceId: null, cwd: null });

/** Takes every message of a type the router has sent so far: the answered probe proves that none is still on its way. */
export async function received(peer: Peer, type: string): Promise<Json[]> {
  await peer.request({ type: "test.probe" });
  const all = peer.messages.splice(0);
  peer.messages.push(...all.filter((m) => m.type !== type));
  return all.filter((m) => m.type === type);
}

/** A device socket after hello/welcome. */
export async function device(token: string, role: "laptop" | "machine", extra: Record<string, unknown> = {}, cf?: Who["cf"]): Promise<{ peer: Peer; welcome: Json; instanceId: string }> {
  const peer = await connect("/v1/ws/device", { token, ...(cf === undefined ? {} : { cf }) });
  const id = instanceId();
  const welcome = await peer.request({ type: "hello", role, instanceId: id, appVersion: "0.1.0", os: "darwin", arch: "arm64", agents: [{ agent: "claude", auth: "subscription", version: "2.1.0" }], ...extra });
  expect(welcome.type).toBe("welcome");
  return { peer, welcome, instanceId: id };
}

/** A device stores the conversation of a session, as its sync does (state.md §13.3): a first one, or over `version`. */
export async function storeConversation(p: Peer, sessionId: string, text = "{}\n", version?: number, agent = "claude"): Promise<void> {
  const bytes = new TextEncoder().encode(text);
  const sha256 = await sha256Hex(bytes);
  await (await call("PUT", `/v1/blobs/${sha256}`, p.who, bytes, { "Content-Type": "application/octet-stream" })).text();
  const chunks = [{ sha256, size: bytes.byteLength }];
  const path = `sessions/${sessionId}/transcript.jsonl`;
  const change = { op: "put", path, base: version === undefined ? { absent: true } : { version }, kind: "file", mtimeMs: 1, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
  const epoch = Number(((await (await call("GET", `/v1/sessions/${sessionId}`, p.who)).json()) as Json).epoch ?? 0);
  conversations += 1;
  const res = await call("POST", `/v1/ns/agt_${agent}/commit`, p.who, { idempotencyKey: `conversation${String(conversations).padStart(12, "0")}`, changes: [change], epochs: { [sessionId]: epoch }, options: { autoParents: true } });
  if (res.status !== 200 && res.status !== 409) throw new Error(`the conversation was not stored: ${res.status} ${await res.text()}`);
  await res.text(); // 409: it is stored already, or another device has the session
}
let conversations = 0;

/** The data of the owner's message in the conversation, which a device sends once it stored that (stream.md §8.5). */
export const copyOf = (promptId: string): Json => ({
  update: { sessionUpdate: "user_message_chunk", messageId: promptId, content: { type: "text", text: "x" } },
  source: "transcript",
  promptId,
  recordUuid: null,
  parentToolUseId: null,
});

/** `session.register` as a device sends it: one that says it uploaded the conversation did (modes.md §4, D-605). */
export async function registers<T = Json>(p: Peer, session: Json): Promise<T> {
  if (session.stateSync !== "metadata") await storeConversation(p, session.sessionId);
  return p.request<T>({ type: "session.register", session });
}

/** A viewer socket after hello/welcome. */
export async function viewer(cookie: string, topics: string[] = []): Promise<{ peer: Peer; welcome: Json }> {
  const peer = await connect("/v1/ws/view", { cookie });
  const welcome = await peer.request({ type: "hello", ...(topics.length > 0 ? { topics } : {}) });
  expect(welcome.type).toBe("welcome");
  return { peer, welcome };
}

export function ulidLike(seed: number): string {
  return ("01J" + String(seed)).padEnd(26, "0").slice(0, 26).toUpperCase();
}

export const key = (n: number) => `test${String(n).padStart(12, "0")}xyz`;
