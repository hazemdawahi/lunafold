import {
  APP_VERSION,
  CLOSE_CODES,
  D,
  PROTOCOL_VERSION,
  WS_SUBPROTOCOL,
  type AckMsg,
  type ErrorMsg,
  type RouterToViewerMsg,
  type SessionSubscribeResult,
  type Topic,
  type ViewerScreenMsg,
  type ViewerWelcomeMsg,
} from "../contract.ts";
import { backoffDelay } from "../lib/backoff.ts";
import { serverClock } from "../lib/clock.ts";

// Viewer WebSocket client (stream.md §1, §3, §4.2–§4.3, §6, §8.8, §9).

/** The exact heartbeat bytes (stream.md §3): no spaces, no ts, no id. */
export const PING_FRAME = '{"v":1,"type":"ping"}';

export interface SocketLike {
  readonly readyState: number;
  send(data: string): void;
  close(code?: number, reason?: string): void;
  onopen: ((ev: unknown) => void) | null;
  onmessage: ((ev: { data: unknown }) => void) | null;
  onclose: ((ev: { code: number; reason: string }) => void) | null;
  onerror: ((ev: unknown) => void) | null;
}
export type SocketFactory = (url: string, protocols: string[]) => SocketLike;

export interface Env {
  createSocket: SocketFactory;
  setTimeout(fn: () => void, ms: number): unknown;
  clearTimeout(handle: unknown): void;
  now(): number;
  random(): number;
  /** After a failed upgrade (close 1006 before open) the page asks `GET /v1/auth/me`. */
  probeAuth(): Promise<"ok" | "unauthorized" | "unknown">;
}

export type ConnState =
  | { kind: "idle" }
  | { kind: "connecting" }
  | { kind: "open"; welcome: ViewerWelcomeMsg }
  | { kind: "waiting"; retryAt: number; attempt: number; lastCode: number | null }
  | { kind: "signed_out" }
  | { kind: "upgrade_required" }
  | { kind: "forbidden" }
  | { kind: "replaced" };

export interface SessionSubscription {
  readonly sessionId: string;
  /** Last contiguous seq rendered (0 = nothing). */
  sinceSeq(): number;
  onSubscribed(result: SessionSubscribeResult): void;
  /** `replay_too_large`: load the newest page over HTTP, then call `resubscribe` (stream.md §6, §9). */
  onReplayTooLarge(): void;
  onError(err: ErrorMsg): void;
}

/** What the page shows, and when it was last touched (push.md §4). */
export interface PageScreen {
  /** The session on the screen, or null. */
  sessionId: string | null;
  visible: boolean;
  touchedAt: number;
}

export interface ViewerHandlers {
  onMessage(msg: RouterToViewerMsg): void;
  /** The router has answered a heartbeat: it is there, and has no news. */
  onPong(): void;
  onState(state: ConnState): void;
  onUnauthorized(): void;
}

interface Pending {
  resolve(ack: AckMsg): void;
  reject(err: ErrorMsg | Error): void;
  timer: unknown;
}

const OPEN = 1;
/** A socket that is on its way for less than this is left alone when the network is back. */
const YOUNG_MS = 1000;

export class ViewerClient {
  private socket: SocketLike | null = null;
  private state: ConnState = { kind: "idle" };
  private running = false;
  private attempt = 0;
  private replaced = 0;
  private openedAt = 0;
  private lastFrameAt = 0;
  private welcomed = false;
  private nextId = 1;
  private pending = new Map<string, Pending>();
  private topics = new Set<Topic>();
  private sessions = new Map<string, SessionSubscription>();
  private heartbeatTimer: unknown = null;
  private watchdogTimer: unknown = null;
  private reconnectTimer: unknown = null;
  private openTimer: unknown = null;
  private connectingAt = 0;
  private lastRetryAfterMs = 0;
  private screen: PageScreen | null = null;
  private screenSentAt = -Infinity;
  private screenTimer: unknown = null;

  constructor(
    private readonly url: string,
    private readonly handlers: ViewerHandlers,
    private readonly env: Env,
  ) {}

  getState(): ConnState {
    return this.state;
  }

  start(): void {
    if (this.running) return;
    this.running = true;
    this.connect();
  }

  stop(): void {
    this.running = false;
    this.clearTimers();
    this.failPending(new Error("stopped"));
    const s = this.socket;
    this.socket = null;
    if (s) {
      s.onclose = s.onmessage = s.onerror = s.onopen = null;
      try {
        s.close(CLOSE_CODES.normal, "normal");
      } catch {
        // already closed
      }
    }
    this.setState({ kind: "idle" });
  }

  /** Called when the page becomes visible or the network returns: reconnect now or prove liveness. */
  checkHealth(): void {
    if (!this.running) return;
    // A browser can say so a moment before anything gets through: the waits start over.
    this.attempt = 0;
    // One that was opened without a network never opens. One that is only young may still.
    if (this.state.kind === "connecting" && this.socket && this.socket.readyState !== OPEN) {
      if (this.env.now() - this.connectingAt >= YOUNG_MS) this.connect();
      return;
    }
    // Between two tries, or while the page asks who is signed in after one that failed.
    if (this.state.kind === "waiting" || !this.socket) {
      this.connect();
      return;
    }
    if (this.socket.readyState === OPEN) {
      if (this.env.now() - this.lastFrameAt > D.offlineAfterMs) this.drop(4000, "offline");
      else this.sendRaw(PING_FRAME);
    }
  }

  setTopics(topics: Topic[]): void {
    const next = new Set(topics);
    const add = [...next].filter((t) => !this.topics.has(t));
    const remove = [...this.topics].filter((t) => !next.has(t));
    this.topics = next;
    if (!this.isReady()) return;
    if (remove.length) this.request({ type: "unsubscribe", topics: remove }).catch(() => undefined);
    if (add.length) this.request({ type: "subscribe", topics: add }).catch(() => undefined);
  }

  subscribeSession(sub: SessionSubscription): () => void {
    this.sessions.set(sub.sessionId, sub);
    if (this.isReady()) this.sendSessionSubscribe(sub);
    return () => {
      if (this.sessions.get(sub.sessionId) !== sub) return;
      this.sessions.delete(sub.sessionId);
      if (this.isReady()) this.request({ type: "session.unsubscribe", sessionId: sub.sessionId }).catch(() => undefined);
    };
  }

  /** Re-sends `session.subscribe` with the subscription's current `sinceSeq` (gap, stream.md §8.8; after HTTP pages). */
  resubscribe(sessionId: string): void {
    const sub = this.sessions.get(sessionId);
    if (sub && this.isReady()) this.sendSessionSubscribe(sub);
  }

  /**
   * Tells the router what the page shows (push.md §4): another session or visibility at once, a new touch at most once
   * per viewerScreenIntervalMs, the last one of that time at its end.
   */
  setScreen(next: PageScreen): void {
    const was = this.screen;
    this.screen = next;
    if (was?.sessionId !== next.sessionId || was.visible !== next.visible) return this.sendScreen();
    if (was.touchedAt === next.touchedAt || this.screenTimer !== null) return;
    const wait = this.screenSentAt + D.viewerScreenIntervalMs - this.env.now();
    if (wait > 0) this.screenTimer = this.env.setTimeout(() => this.sendScreen(), wait);
    else this.sendScreen();
  }

  private sendScreen(): void {
    this.env.clearTimeout(this.screenTimer);
    this.screenTimer = null;
    if (!this.screen || !this.isReady()) return;
    const { sessionId, visible, touchedAt } = this.screen;
    this.screenSentAt = this.env.now();
    const touchedAgoMs = Math.max(0, Math.floor(this.screenSentAt - touchedAt));
    this.sendRaw(JSON.stringify({ v: PROTOCOL_VERSION, type: "viewer.screen", ts: Math.floor(this.screenSentAt), sessionId, visible, touchedAgoMs } satisfies ViewerScreenMsg));
  }

  private isReady(): boolean {
    return this.welcomed && this.socket !== null && this.socket.readyState === OPEN;
  }

  private setState(s: ConnState): void {
    this.state = s;
    this.handlers.onState(s);
  }

  private connect(): void {
    if (!this.running) return;
    this.clearTimers();
    this.leaveSocket();
    this.welcomed = false;
    this.connectingAt = this.env.now();
    this.setState({ kind: "connecting" });
    let socket: SocketLike;
    try {
      socket = this.env.createSocket(this.url, [WS_SUBPROTOCOL]);
    } catch {
      this.scheduleReconnect(null, backoffDelay(this.attempt, this.env.random));
      return;
    }
    this.socket = socket;
    let opened = false;
    this.openTimer = this.env.setTimeout(() => {
      // No signal: the browser itself would wait for minutes. Nobody answered, so there is nothing to ask the hub either.
      this.leaveSocket();
      this.scheduleReconnect(null, this.nextBackoff());
    }, D.webRequestTimeoutMs);
    socket.onopen = () => {
      opened = true;
      this.env.clearTimeout(this.openTimer);
      this.openTimer = null;
      this.openedAt = this.env.now();
      this.lastFrameAt = this.openedAt;
      this.request({ type: "hello", appVersion: APP_VERSION })
        .then(() => undefined)
        .catch(() => undefined);
      this.startHeartbeat();
    };
    socket.onmessage = (ev) => this.onFrame(ev.data);
    socket.onerror = () => undefined;
    socket.onclose = (ev) => {
      if (this.socket !== socket) return;
      this.socket = null;
      this.welcomed = false;
      this.clearTimers();
      this.failPending(new Error(`closed ${ev.code}`));
      void this.afterClose(ev.code, opened);
    };
  }

  private async afterClose(code: number, opened: boolean): Promise<void> {
    if (!this.running) return;
    const lived = opened ? this.env.now() - this.openedAt : 0;
    if (lived >= D.reconnectResetAfterMs) this.attempt = 0;
    if (code !== CLOSE_CODES.replaced) this.replaced = 0;
    switch (code) {
      case CLOSE_CODES.unauthorized:
        return this.signOut();
      case CLOSE_CODES.unsupported_version:
        this.running = false;
        return this.setState({ kind: "upgrade_required" });
      case CLOSE_CODES.forbidden:
        this.running = false;
        return this.setState({ kind: "forbidden" });
      case CLOSE_CODES.replaced:
        this.replaced += 1;
        if (this.replaced >= 3) {
          this.running = false;
          return this.setState({ kind: "replaced" });
        }
        return this.scheduleReconnect(code, D.reconnectMaxMs);
      case CLOSE_CODES.going_away:
        return this.scheduleReconnect(code, Math.floor(this.env.random() * D.reconnectBaseMs));
      case CLOSE_CODES.rate_limited:
        return this.scheduleReconnect(code, Math.max(this.nextBackoff(), this.lastRetryAfterMs));
      case CLOSE_CODES.unavailable:
        return this.scheduleReconnect(code, Math.max(this.nextBackoff(), 60000));
      default:
        break;
    }
    if (!opened) {
      // The upgrade failed: the HTTP status is not visible to scripts (stream.md §1), so ask the API.
      const was = this.state;
      const auth = await this.env.probeAuth().catch(() => "unknown" as const);
      if (!this.running) return;
      if (auth === "unauthorized") return this.signOut();
      // The network came back meanwhile, and the next try is on its way.
      if (this.state !== was) return;
    }
    this.scheduleReconnect(code, this.nextBackoff());
  }

  private nextBackoff(): number {
    return backoffDelay(this.attempt, this.env.random);
  }

  private signOut(): void {
    this.running = false;
    this.setState({ kind: "signed_out" });
    this.handlers.onUnauthorized();
  }

  private scheduleReconnect(code: number | null, delayMs: number): void {
    if (!this.running) return;
    const attempt = this.attempt;
    this.attempt += 1;
    this.setState({ kind: "waiting", retryAt: this.env.now() + delayMs, attempt, lastCode: code });
    this.reconnectTimer = this.env.setTimeout(() => this.connect(), delayMs);
  }

  private onFrame(data: unknown): void {
    this.lastFrameAt = this.env.now();
    if (typeof data !== "string") return; // the router never sends binary frames to viewers
    let msg: unknown;
    try {
      msg = JSON.parse(data);
    } catch {
      return;
    }
    if (!msg || typeof msg !== "object") return;
    const m = msg as { v?: unknown; type?: unknown; replyTo?: unknown; id?: unknown };
    if (m.v !== PROTOCOL_VERSION || typeof m.type !== "string") return;
    // A router request this page does not know is answered with a bare ack, so the router never waits on it (stream.md §2).
    if (typeof m.id === "string" && m.type !== "ack" && m.type !== "error" && m.type !== "welcome") {
      this.sendRaw(JSON.stringify({ v: PROTOCOL_VERSION, type: "ack", ts: Math.floor(this.env.now()), replyTo: m.id }));
    }
    switch (m.type) {
      case "pong":
        return this.handlers.onPong();
      case "welcome":
        return this.onWelcome(msg as ViewerWelcomeMsg);
      case "ack":
        return this.settle(msg as AckMsg, null);
      case "error": {
        const err = msg as ErrorMsg;
        if (typeof err.retryAfterMs === "number") this.lastRetryAfterMs = err.retryAfterMs;
        if (typeof err.replyTo === "string") return this.settle(null, err);
        return;
      }
      default:
        this.handlers.onMessage(msg as RouterToViewerMsg);
    }
  }

  private onWelcome(msg: ViewerWelcomeMsg): void {
    const p = typeof msg.replyTo === "string" ? this.pending.get(msg.replyTo) : undefined;
    if (p) {
      this.env.clearTimeout(p.timer);
      this.pending.delete(msg.replyTo);
    }
    if (typeof msg.serverTime === "number") serverClock.sync(msg.serverTime, this.env.now());
    this.welcomed = true;
    this.replaced = 0;
    this.setState({ kind: "open", welcome: msg });
    this.sendScreen();
    if (this.topics.size) this.request({ type: "subscribe", topics: [...this.topics] }).catch(() => undefined);
    for (const sub of this.sessions.values()) this.sendSessionSubscribe(sub);
  }

  private sendSessionSubscribe(sub: SessionSubscription): void {
    const sinceSeq = Math.max(0, Math.floor(sub.sinceSeq()));
    this.request({ type: "session.subscribe", sessionId: sub.sessionId, sinceSeq }).then(
      (ack) => {
        if (this.sessions.get(sub.sessionId) !== sub) return;
        const r = (ack.result ?? {}) as Partial<SessionSubscribeResult>;
        sub.onSubscribed({ lastSeq: typeof r.lastSeq === "number" ? r.lastSeq : 0, ...(r.reset ? { reset: true } : {}) });
      },
      (err: ErrorMsg | Error) => {
        if (this.sessions.get(sub.sessionId) !== sub || err instanceof Error) return;
        if (err.code === "replay_too_large") sub.onReplayTooLarge();
        else sub.onError(err);
      },
    );
  }

  /** Sends a request message with a fresh `id`; resolves with its `ack`, rejects with its `error`. */
  request(body: { type: string; [k: string]: unknown }): Promise<AckMsg> {
    const socket = this.socket;
    if (!socket || socket.readyState !== OPEN) return Promise.reject(new Error("not connected"));
    const id = `v-${this.nextId++}`;
    return new Promise<AckMsg>((resolve, reject) => {
      const timer = this.env.setTimeout(() => {
        // No answer within ackTimeoutMs: the connection is unusable (stream.md §4.1 IM-23).
        this.pending.delete(id);
        reject(new Error("ack timeout"));
        this.drop(4000, "ack_timeout");
      }, D.ackTimeoutMs);
      this.pending.set(id, { resolve, reject, timer });
      this.sendRaw(JSON.stringify({ v: PROTOCOL_VERSION, ...body, id, ts: Math.floor(this.env.now()) }));
    });
  }

  private settle(ack: AckMsg | null, err: ErrorMsg | null): void {
    const id = (ack ?? err)!.replyTo;
    if (typeof id !== "string") return;
    const p = this.pending.get(id);
    if (!p) return;
    this.pending.delete(id);
    this.env.clearTimeout(p.timer);
    if (ack) p.resolve(ack);
    else p.reject(err!);
  }

  private sendRaw(frame: string): void {
    const s = this.socket;
    if (!s || s.readyState !== OPEN) return;
    try {
      s.send(frame);
    } catch {
      this.drop(4000, "send_failed");
    }
  }

  private startHeartbeat(): void {
    const beat = () => {
      this.sendRaw(PING_FRAME);
      this.heartbeatTimer = this.env.setTimeout(beat, D.viewerHeartbeatIntervalMs);
    };
    this.heartbeatTimer = this.env.setTimeout(beat, D.viewerHeartbeatIntervalMs);
    const watch = () => {
      if (this.env.now() - this.lastFrameAt > D.offlineAfterMs) return this.drop(4000, "offline");
      this.watchdogTimer = this.env.setTimeout(watch, 1000);
    };
    this.watchdogTimer = this.env.setTimeout(watch, 1000);
  }

  /** Lets go of a socket that has not opened: whatever it still says is nobody's. */
  private leaveSocket(): void {
    const s = this.socket;
    this.socket = null;
    if (!s) return;
    s.onclose = s.onmessage = s.onerror = s.onopen = null;
    try {
      s.close();
    } catch {
      // already closed
    }
  }

  /** Closes the current socket from our side and runs the normal reconnect path. */
  private drop(code: number, reason: string): void {
    const s = this.socket;
    if (!s) return;
    try {
      s.close(code, reason);
    } catch {
      // ignore
    }
    // Browsers deliver onclose asynchronously; do not wait for it.
    if (s.onclose) {
      const handler = s.onclose;
      s.onclose = null;
      handler({ code: 1006, reason });
    }
  }

  private clearTimers(): void {
    for (const t of [this.heartbeatTimer, this.watchdogTimer, this.reconnectTimer, this.screenTimer, this.openTimer]) if (t !== null) this.env.clearTimeout(t);
    this.heartbeatTimer = this.watchdogTimer = this.reconnectTimer = this.screenTimer = this.openTimer = null;
  }

  private failPending(err: Error): void {
    for (const p of this.pending.values()) {
      this.env.clearTimeout(p.timer);
      p.reject(err);
    }
    this.pending.clear();
  }
}

/** Browser environment for the client. */
export function browserEnv(probeAuth: Env["probeAuth"]): Env {
  return {
    createSocket: (u, protocols) => new WebSocket(u, protocols) as unknown as SocketLike,
    setTimeout: (fn, ms) => window.setTimeout(fn, ms),
    clearTimeout: (h) => window.clearTimeout(h as number),
    now: () => Date.now(),
    random: () => Math.random(),
    probeAuth,
  };
}

export function viewerUrl(loc: Location = window.location): string {
  return `${loc.protocol === "https:" ? "wss:" : "ws:"}//${loc.host}/v1/ws/view`;
}
