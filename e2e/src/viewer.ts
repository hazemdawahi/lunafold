// The phone's viewer socket (stream.md §1, §4.2, §6): web session cookie + Origin, subprotocol lunafold.v1, hello
// → welcome, topic subscriptions, session replay and live events. Every frame is kept so tests can wait on any.
import WebSocket from "ws";
import { ulid } from "./http.ts";
import { SESSION_COOKIE } from "./phone.ts";
import { waitFor } from "./wait.ts";

export interface Frame {
  v: number;
  type: string;
  id?: string;
  replyTo?: string;
  ts?: number;
  [k: string]: unknown;
}

const PING = '{"v":1,"type":"ping"}';
/** viewerHeartbeatIntervalMs (config.md §9). */
const HEARTBEAT_MS = 25_000;

export class Viewer {
  readonly frames: Frame[] = [];
  welcome: Frame | null = null;
  closed: { code: number; reason: string } | null = null;
  /** When the last frame (pongs included) arrived: a page closes a socket silent for offlineAfterMs (stream.md §3). */
  lastFrameAt = 0;
  private ws: WebSocket | null = null;
  private heartbeat: NodeJS.Timeout | undefined;
  private readonly pending = new Map<string, { resolve: (f: Frame) => void; reject: (e: Error) => void }>();
  /** Canonical events per session in seq order, deduplicated (replay and live). */
  readonly events = new Map<string, Map<number, Record<string, unknown>>>();

  readonly url: string;
  readonly origin: string;
  readonly cookie: string;
  readonly ca: string;

  constructor(url: string, origin: string, cookie: string, ca: string) {
    this.url = url;
    this.origin = origin;
    this.cookie = cookie;
    this.ca = ca;
  }

  /** Opens the socket and says hello; resolves with the welcome. Rejects with the HTTP status on a refused upgrade. */
  async connect(topics: string[] = []): Promise<Frame> {
    const wsUrl = `${this.url.replace(/^http/, "ws")}/v1/ws/view`;
    const ws = new WebSocket(wsUrl, "lunafold.v1", {
      headers: { cookie: `${SESSION_COOKIE}=${this.cookie}` },
      origin: this.origin,
      ca: this.ca,
      handshakeTimeout: 15_000,
    });
    this.ws = ws;
    await new Promise<void>((resolve, reject) => {
      ws.once("open", () => resolve());
      ws.once("unexpected-response", (_req, res) => {
        let body = "";
        res.on("data", (c: Buffer) => (body += c.toString("utf8")));
        res.on("end", () => reject(new UpgradeRefused(res.statusCode ?? 0, body)));
      });
      ws.once("error", reject);
    });
    ws.on("message", (data, isBinary) => this.onMessage(data.toString(), isBinary));
    ws.on("close", (code, reason) => {
      this.closed = { code, reason: reason.toString() };
      clearInterval(this.heartbeat);
      for (const p of this.pending.values()) p.reject(new Error(`viewer socket closed ${code} ${reason.toString()}`));
      this.pending.clear();
    });
    this.heartbeat = setInterval(() => {
      if (ws.readyState === WebSocket.OPEN) ws.send(PING);
    }, HEARTBEAT_MS);
    this.welcome = await this.request({ type: "hello", appVersion: "0.0.0-e2e", ...(topics.length > 0 ? { topics } : {}) });
    if (this.welcome.type !== "welcome") throw new Error(`viewer hello answered ${JSON.stringify(this.welcome)}`);
    return this.welcome;
  }

  /** Sends a request message (with id) and resolves with its ack, error or welcome. */
  request(msg: Record<string, unknown>): Promise<Frame> {
    const ws = this.ws;
    if (ws === null || ws.readyState !== WebSocket.OPEN) return Promise.reject(new Error("viewer socket is not open"));
    const id = ulid();
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      ws.send(JSON.stringify({ v: 1, id, ts: Date.now(), ...msg }));
    });
  }

  async subscribe(topics: string[]): Promise<Frame> {
    return expectAck(await this.request({ type: "subscribe", topics }));
  }

  async subscribeSession(sessionId: string, sinceSeq = 0): Promise<Frame> {
    return expectAck(await this.request({ type: "session.subscribe", sessionId, sinceSeq }));
  }

  /** Waits for a frame matching `pred` (frames already received count). */
  waitForFrame(what: string, pred: (f: Frame) => boolean, timeoutMs = 30_000): Promise<Frame> {
    return waitFor(what, () => this.frames.find(pred), { timeoutMs, intervalMs: 50 });
  }

  /** The session's canonical events received so far, in seq order. */
  sessionEvents(sessionId: string): Record<string, unknown>[] {
    const m = this.events.get(sessionId);
    if (m === undefined) return [];
    return [...m.entries()].sort((a, b) => a[0] - b[0]).map(([, e]) => e);
  }

  async close(): Promise<void> {
    clearInterval(this.heartbeat);
    const ws = this.ws;
    if (ws === null || ws.readyState === WebSocket.CLOSED) return;
    await new Promise<void>((resolve) => {
      const t = setTimeout(() => {
        ws.terminate();
        resolve();
      }, 3_000);
      ws.once("close", () => {
        clearTimeout(t);
        resolve();
      });
      ws.close(1000, "normal");
    });
  }

  private onMessage(text: string, isBinary: boolean): void {
    this.lastFrameAt = Date.now();
    if (isBinary) throw new Error("the router sent a binary frame (stream.md §2 forbids them)");
    if (text === '{"v":1,"type":"pong"}') return;
    const f = JSON.parse(text) as Frame;
    this.frames.push(f);
    if (typeof f.replyTo === "string") {
      const p = this.pending.get(f.replyTo);
      if (p !== undefined) {
        this.pending.delete(f.replyTo);
        p.resolve(f);
      }
    }
    if (f.type === "session.events" && typeof f.sessionId === "string" && Array.isArray(f.events)) {
      let m = this.events.get(f.sessionId);
      if (m === undefined) {
        m = new Map();
        this.events.set(f.sessionId, m);
      }
      for (const e of f.events as Record<string, unknown>[]) {
        if (typeof e.seq === "number") m.set(e.seq, e);
      }
    }
  }
}

export class UpgradeRefused extends Error {
  readonly status: number;
  readonly body: string;

  constructor(status: number, body: string) {
    super(`viewer upgrade refused: ${status} ${body.slice(0, 200)}`);
    this.status = status;
    this.body = body;
  }
}

function expectAck(f: Frame): Frame {
  if (f.type !== "ack") throw new Error(`expected ack, got ${JSON.stringify(f)}`);
  return f;
}
