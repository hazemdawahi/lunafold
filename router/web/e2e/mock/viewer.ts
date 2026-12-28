import type { IncomingMessage } from "node:http";
import type { Duplex } from "node:stream";
import { WebSocketServer, type WebSocket } from "ws";
import { D, type CanonicalEvent, type DeploymentStatus, type SessionDetail } from "../../src/contract.ts";
import { keptOf } from "./keep.ts";
import { projectsOf, stampProject } from "./projects.ts";
import type { State, WebSessionRec } from "./state.ts";
import { currentStatus } from "./status.ts";

// The viewer WebSocket of the mock router (stream.md §1, §3, §6, §9).

const PING = '{"v":1,"type":"ping"}';
const PAGE = 200;

interface Conn {
  ws: WebSocket;
  topics: Set<string>;
  sessions: Set<string>;
  webSessionId: string;
  welcomed: boolean;
}

type Frame = Record<string, unknown> & { type?: unknown; id?: unknown };

export class Viewers {
  private readonly wss = new WebSocketServer({
    noServer: true,
    handleProtocols: (protocols) => (protocols.has("lunafold.v1") ? "lunafold.v1" : false),
  });
  readonly conns = new Set<Conn>();
  private readonly state: () => State;
  private readonly authenticate: (req: IncomingMessage) => WebSessionRec | null;
  /**
   * The recent live frames of each session, as the router keeps them (its ring, stream.md §8.1, router/src/control/
   * sessions/sessions.ts `relayEphemeral`): at most `ephemeralBufferMaxEvents` events for `ephemeralEventTtlMs`, also
   * after their turn ended, sent again after every `session.subscribe`. Kept per state, so a reset starts without any.
   */
  private readonly rings = new WeakMap<State, Map<string, Array<{ at: number; count: number; frame: Record<string, unknown> }>>>();

  // No parameter properties: Node runs this file with type stripping only.
  constructor(state: () => State, authenticate: (req: IncomingMessage) => WebSessionRec | null) {
    this.state = state;
    this.authenticate = authenticate;
  }

  /** Upgrade with cookie and Origin (auth.md §8); a refused upgrade is an HTTP error the page cannot read. */
  upgrade(req: IncomingMessage, socket: Duplex, head: Buffer): void {
    const host = req.headers.host ?? "";
    const origin = req.headers.origin;
    const ws = this.authenticate(req);
    const refuse = (status: string) => {
      socket.write(`HTTP/1.1 ${status}\r\nConnection: close\r\nContent-Length: 0\r\n\r\n`);
      socket.destroy();
    };
    if (origin !== `http://${host}`) return refuse("403 Forbidden");
    if (!ws) return refuse("401 Unauthorized");
    const protocols = String(req.headers["sec-websocket-protocol"] ?? "").split(",").map((s) => s.trim());
    if (!protocols.includes("lunafold.v1")) return refuse("400 Bad Request");
    this.wss.handleUpgrade(req, socket, head, (sock) => this.attach(sock, ws.webSessionId));
  }

  private attach(ws: WebSocket, webSessionId: string): void {
    const conn: Conn = { ws, topics: new Set(), sessions: new Set(), webSessionId, welcomed: false };
    this.conns.add(conn);
    ws.on("close", () => this.conns.delete(conn));
    ws.on("message", (data, isBinary) => {
      if (isBinary) return ws.close(4000, "binary");
      const text = data.toString();
      if (text === PING) return ws.send('{"v":1,"type":"pong"}');
      let msg: Frame;
      try {
        msg = JSON.parse(text) as Frame;
      } catch {
        return ws.close(4000, "invalid_message");
      }
      this.state().viewerFrames.push(msg);
      this.onMessage(conn, msg);
    });
  }

  private send(conn: Conn, msg: Record<string, unknown>): void {
    if (conn.ws.readyState === conn.ws.OPEN) conn.ws.send(JSON.stringify({ v: 1, ts: Date.now(), ...msg }));
  }

  private ack(conn: Conn, id: unknown, result?: unknown): void {
    this.send(conn, { type: "ack", replyTo: id, ...(result === undefined ? {} : { result }) });
  }

  private error(conn: Conn, id: unknown, code: string, message = code): void {
    this.send(conn, { type: "error", replyTo: id, code, message, retryable: false });
  }

  private onMessage(conn: Conn, m: Frame): void {
    const st = this.state();
    if (m.v !== 1) return conn.ws.close(4001, "unsupported_version");
    if (!conn.welcomed && m.type !== "hello") return this.error(conn, m.id, "invalid_message", "hello first");
    switch (m.type) {
      case "hello":
        conn.welcomed = true;
        return this.send(conn, {
          type: "welcome",
          replyTo: m.id,
          serverTime: Date.now(),
          protocol: 1,
          routerVersion: st.status.routerVersion,
          deploymentId: st.status.deploymentId,
          webSessionId: conn.webSessionId,
          caps: st.status.caps,
        });
      case "subscribe":
      case "unsubscribe": {
        const topics = Array.isArray(m.topics) ? (m.topics as unknown[]).filter((t): t is string => typeof t === "string") : [];
        if (topics.some((t) => !(t === "sessions" || t === "status" || /^files:spc_[0-9a-z]{26}$/.test(t)))) return this.error(conn, m.id, "invalid_message", "unknown topic");
        if (m.type === "unsubscribe") {
          for (const t of topics) conn.topics.delete(t);
          return this.ack(conn, m.id);
        }
        // Like the router (ws.ts `subscribe`): the current snapshot of each newly subscribed topic, then the ack.
        for (const t of topics.filter((x) => !conn.topics.has(x))) {
          conn.topics.add(t);
          this.snapshot(conn, t);
        }
        return this.ack(conn, m.id);
      }
      case "session.subscribe":
        return this.sessionSubscribe(conn, m);
      case "session.unsubscribe":
        conn.sessions.delete(String(m.sessionId));
        return this.ack(conn, m.id);
      case "viewer.screen":
        return; // no answer (push.md §4); a test reads it in the frames
      default:
        return this.error(conn, m.id, "unknown_request");
    }
  }

  private sessionSubscribe(conn: Conn, m: Frame): void {
    const st = this.state();
    const id = String(m.sessionId);
    const since = typeof m.sinceSeq === "number" && Number.isInteger(m.sinceSeq) && m.sinceSeq >= 0 ? m.sinceSeq : -1;
    if (since < 0) return this.error(conn, m.id, "invalid_message", "sinceSeq");
    if (!st.status.agentSessions) return this.error(conn, m.id, "forbidden");
    if (!st.sessions.has(id)) return this.error(conn, m.id, "session_not_found");
    const events = st.events.get(id) ?? [];
    const lastSeq = events[events.length - 1]?.seq ?? 0;
    const oldest = events[0]?.seq ?? 0;
    const reset = since > lastSeq || (since > 0 && since < oldest - 1);
    const replay = events.filter((e) => reset || e.seq > since);
    if (replay.length > 1000) return this.error(conn, m.id, "replay_too_large");
    conn.sessions.add(id);
    this.ack(conn, m.id, reset ? { lastSeq, reset: true } : { lastSeq });
    for (let i = 0; i < replay.length || i === 0; i += PAGE) {
      const page = replay.slice(i, i + PAGE);
      this.send(conn, { type: "session.events", sessionId: id, events: page, replay: { done: i + PAGE >= replay.length } });
    }
    // Like the router (ws.ts `sessionSubscribe`): the session as it is now, then the live frames it still holds, so a
    // page that subscribes in the middle of a reply shows what was written so far.
    const s = st.sessions.get(id);
    if (s) this.send(conn, { type: "session.changed", session: s });
    const now = Date.now();
    for (const r of this.ring().get(id) ?? []) if (now - r.at <= D.ephemeralEventTtlMs) this.send(conn, r.frame);
  }

  private ring(): Map<string, Array<{ at: number; count: number; frame: Record<string, unknown> }>> {
    const st = this.state();
    let ring = this.rings.get(st);
    if (!ring) this.rings.set(st, (ring = new Map()));
    return ring;
  }

  /**
   * stream.md §6: `sessions` = the projects of every space, then every non-archived session in pages of
   * sessionsChangedPageMax, `snapshot: {done}` on each. A hub without sessions of its own sends one page, and it is empty.
   */
  private snapshot(conn: Conn, topic: string): void {
    const st = this.state();
    if (topic === "status") return this.send(conn, { type: "status.changed", status: currentStatus(st) });
    if (topic.startsWith("files:")) {
      const namespace = topic.slice("files:".length);
      return this.send(conn, { type: "files.changed", namespace, seq: st.ns.get(namespace)?.seq ?? 0 });
    }
    for (const { spaceId } of st.spaces) this.send(conn, { type: "projects.changed", spaceId, projects: projectsOf(st, spaceId), kept: keptOf(st, spaceId) });
    const list = [...(st.status.agentSessions ? st.sessions.values() : [])].filter((s) => !s.archived).sort((a, b) => b.lastActivityAt - a.lastActivityAt);
    for (let i = 0; i < Math.max(list.length, 1); i += D.sessionsChangedPageMax) {
      const done = i + D.sessionsChangedPageMax >= list.length;
      this.send(conn, { type: "sessions.changed", sessions: list.slice(i, i + D.sessionsChangedPageMax).map(summary), removed: [], snapshot: { done }, ...(done ? { requests: waitingRequests(st) } : {}) });
    }
  }

  // Broadcasts

  sessionEvents(sessionId: string, events: CanonicalEvent[]): void {
    for (const c of this.conns) if (c.sessions.has(sessionId)) this.send(c, { type: "session.events", sessionId, events, replay: null });
  }

  sessionEphemeral(sessionId: string, afterSeq: number, events: unknown[]): void {
    const frame = { type: "session.ephemeral", sessionId, afterSeq, events };
    const at = Date.now();
    const ring = [...(this.ring().get(sessionId) ?? []), { at, count: events.length, frame }];
    let total = ring.reduce((n, r) => n + r.count, 0);
    while (ring.length > 0 && (total > D.ephemeralBufferMaxEvents || at - ring[0]!.at > D.ephemeralEventTtlMs)) total -= ring.shift()!.count;
    this.ring().set(sessionId, ring);
    for (const c of this.conns) if (c.sessions.has(sessionId)) this.send(c, frame);
  }

  sessionChanged(detail: SessionDetail): void {
    stampProject(this.state(), detail);
    if (!this.state().status.agentSessions) return;
    for (const c of this.conns) if (c.sessions.has(detail.sessionId)) this.send(c, { type: "session.changed", session: detail });
    this.topic("sessions", { type: "sessions.changed", sessions: [summary(detail)], removed: [] });
  }

  /** The requests that wait, whatever for, or that failed (start.ts), whenever that list changed (stream.md §6). */
  requestsChanged(): void {
    if (!this.state().status.agentSessions) return;
    this.topic("sessions", { type: "sessions.changed", sessions: [], removed: [], requests: waitingRequests(this.state()) });
  }

  /** All projects of a space, whenever one of them changed (stream.md §6). */
  projectsChanged(spaceId: string): void {
    this.topic("sessions", { type: "projects.changed", spaceId, projects: projectsOf(this.state(), spaceId), kept: keptOf(this.state(), spaceId) });
  }

  sessionsRemoved(ids: string[]): void {
    this.topic("sessions", { type: "sessions.changed", sessions: [], removed: ids });
  }

  /** With the time at which it is sent, as the hub does it. */
  statusChanged(status: DeploymentStatus): void {
    this.topic("status", { type: "status.changed", status: { ...status, serverTime: Date.now() } });
  }

  filesChanged(namespace: string, seq: number): void {
    this.topic(`files:${namespace}`, { type: "files.changed", namespace, seq });
  }

  /** `data.view_changed`: the same topic. */
  bigFilesChanged(spaceId: string): void {
    this.topic(`files:${spaceId}`, { type: "data.view_changed", spaceId });
  }

  filesConflict(msg: Record<string, unknown>): void {
    this.topic("status", { type: "files.conflict", ...msg });
  }

  private topic(t: string, msg: Record<string, unknown>): void {
    for (const c of this.conns) if (c.topics.has(t)) this.send(c, msg);
  }

  closeAll(code: number, reason = ""): void {
    for (const c of this.conns) c.ws.close(code, reason);
  }

  /** The network is gone: every socket breaks without a word. */
  dropAll(): void {
    for (const c of this.conns) c.ws.terminate();
  }

  /** Signs out a web session: its sockets close with 4401. */
  closeSession(webSessionId: string): void {
    for (const c of this.conns) if (c.webSessionId === webSessionId) c.ws.close(4401, "unauthorized");
  }
}

const waitingRequests = (st: State) => [...st.requests.values()].filter((r) => r.pausedReason !== null || r.state === "failed");

const DETAIL_ONLY = ["queue", "permissions", "elicitations", "currentTurn", "agentModes", "availableCommands", "configOptions", "trust"];

export function summary(d: SessionDetail): Record<string, unknown> {
  const out: Record<string, unknown> = { ...d };
  for (const k of DETAIL_ONLY) delete out[k];
  return out;
}
