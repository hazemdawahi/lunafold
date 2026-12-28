import { afterEach, describe, expect, it } from "vitest";
import welcomeExample from "../../../contracts/examples/stream/ViewerWelcomeMsg.json";
import { CLOSE_CODES, D, WS_SUBPROTOCOL, type ErrorMsg, type SessionSubscribeResult } from "../src/contract.ts";
import { PING_FRAME, ViewerClient, type ConnState, type Env, type SessionSubscription } from "../src/api/viewer.ts";
import { serverClock } from "../src/lib/clock.ts";
import { FakeSocket, type Frame } from "./helpers/socket.ts";
import { FakeTimers, flush } from "./helpers/timers.ts";

// Viewer WebSocket client against a scripted router (stream.md §1, §3, §4, §6, §9).

function setup(opts: { random?: number; probe?: "ok" | "unauthorized" | "unknown" } = {}) {
  const timers = new FakeTimers();
  const sockets: FakeSocket[] = [];
  const states: ConnState[] = [];
  const messages: unknown[] = [];
  const counts = { unauthorized: 0, probes: 0, pongs: 0 };
  const env: Env = {
    createSocket: (url, protocols) => {
      const s = new FakeSocket(url, protocols);
      sockets.push(s);
      return s;
    },
    setTimeout: timers.setTimeout,
    clearTimeout: timers.clearTimeout,
    now: () => timers.now,
    random: () => opts.random ?? 0.5,
    probeAuth: async () => {
      counts.probes++;
      return opts.probe ?? "ok";
    },
  };
  const client = new ViewerClient(
    "wss://router.test/v1/ws/view",
    { onMessage: (m) => messages.push(m), onPong: () => counts.pongs++, onState: (s) => states.push(s), onUnauthorized: () => counts.unauthorized++ },
    env,
  );
  const socket = () => sockets[sockets.length - 1]!;
  const state = () => client.getState();
  return { client, timers, sockets, states, messages, counts, socket, state };
}

type T = ReturnType<typeof setup>;

/** Opens the newest socket and answers its hello with a welcome. */
function connect(t: T): FakeSocket {
  const s = t.socket();
  s.open();
  const hello = s.lastOf("hello");
  s.receive({ ...welcomeExample, replyTo: hello.id, serverTime: t.timers.now + 5000 });
  return s;
}

function waitDelay(t: T): number {
  const st = t.state();
  if (st.kind !== "waiting") throw new Error(`expected waiting, got ${st.kind}`);
  return st.retryAt - t.timers.now;
}

function fakeSub(sessionId: string, since: number) {
  const calls = { subscribed: [] as SessionSubscribeResult[], tooLarge: 0, errors: [] as ErrorMsg[] };
  const sub: SessionSubscription = {
    sessionId,
    sinceSeq: () => since,
    onSubscribed: (r) => calls.subscribed.push(r),
    onReplayTooLarge: () => calls.tooLarge++,
    onError: (e) => calls.errors.push(e),
  };
  return { sub, calls };
}

afterEach(() => serverClock.reset());

describe("handshake", () => {
  it("opens with the lunafold.v1 subprotocol and sends hello first", () => {
    const t = setup();
    t.client.start();
    expect(t.sockets).toHaveLength(1);
    expect(t.socket().url).toBe("wss://router.test/v1/ws/view");
    expect(t.socket().protocols).toEqual([WS_SUBPROTOCOL]);
    expect(t.state().kind).toBe("connecting");
    t.socket().open();
    const first = JSON.parse(t.socket().sent[0]!) as Frame;
    expect(first).toEqual({ v: 1, type: "hello", appVersion: "0.1.0", id: "v-1", ts: t.timers.now });
  });

  it("is open after welcome and syncs the router clock", () => {
    const t = setup();
    t.client.start();
    connect(t);
    const st = t.state();
    expect(st.kind).toBe("open");
    if (st.kind === "open") expect(st.welcome.deploymentId).toBe(welcomeExample.deploymentId);
    expect(serverClock.offset()).toBe(5000);
  });

  it("gives every request a fresh id and the sender's clock as an integer ts", async () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    t.timers.now += 0.7;
    void t.client.request({ type: "subscribe", topics: ["status"] }).catch(() => undefined);
    void t.client.request({ type: "unsubscribe", topics: ["status"] }).catch(() => undefined);
    const [a, b] = [s.lastOf("subscribe"), s.lastOf("unsubscribe")];
    expect(a.id).not.toBe(b.id);
    expect(a.v).toBe(1);
    expect(a.ts).toBe(Math.floor(t.timers.now));
    expect(Number.isInteger(a.ts)).toBe(true);
  });

  it("rejects requests while not connected", async () => {
    const t = setup();
    await expect(t.client.request({ type: "subscribe", topics: ["status"] })).rejects.toThrow("not connected");
  });
});

describe("topics", () => {
  it("subscribes after welcome and later sends only the difference", () => {
    const t = setup();
    t.client.setTopics(["sessions", "status"]);
    t.client.start();
    const s = connect(t);
    expect(s.framesOf("subscribe").map((f) => f.topics)).toEqual([["sessions", "status"]]);

    t.client.setTopics(["sessions", "files:spc_01m4ct3ve8hmpcbsmmqz5y9jyz"]);
    expect(s.lastOf("unsubscribe").topics).toEqual(["status"]);
    expect(s.lastOf("subscribe").topics).toEqual(["files:spc_01m4ct3ve8hmpcbsmmqz5y9jyz"]);

    const before = s.sent.length;
    t.client.setTopics(["files:spc_01m4ct3ve8hmpcbsmmqz5y9jyz", "sessions"]);
    expect(s.sent.length).toBe(before);
  });

  it("re-subscribes every topic after a reconnect", () => {
    const t = setup();
    t.client.setTopics(["sessions", "status"]);
    t.client.start();
    connect(t).serverClose(CLOSE_CODES.going_away);
    t.timers.advance(waitDelay(t));
    const s2 = connect(t);
    expect(s2.framesOf("subscribe").map((f) => f.topics)).toEqual([["sessions", "status"]]);
  });
});

describe("session.subscribe", () => {
  const SID = "5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73";

  it("waits for welcome, sends sinceSeq and reports the ack", async () => {
    const t = setup();
    const { sub, calls } = fakeSub(SID, 112);
    t.client.subscribeSession(sub);
    t.client.start();
    t.socket().open();
    expect(t.socket().framesOf("session.subscribe")).toHaveLength(0);
    const hello = t.socket().lastOf("hello");
    t.socket().receive({ ...welcomeExample, replyTo: hello.id });
    const f = t.socket().lastOf("session.subscribe");
    expect(f).toMatchObject({ sessionId: SID, sinceSeq: 112 });
    t.socket().ack(f, { lastSeq: 118 });
    await flush();
    expect(calls.subscribed).toEqual([{ lastSeq: 118 }]);
  });

  it("passes reset: true and recovers from replay_too_large and other errors", async () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    const { sub, calls } = fakeSub(SID, 0);
    t.client.subscribeSession(sub);
    s.ack(s.lastOf("session.subscribe"), { lastSeq: 118, reset: true });
    await flush();
    expect(calls.subscribed).toEqual([{ lastSeq: 118, reset: true }]);

    t.client.resubscribe(SID);
    s.error(s.lastOf("session.subscribe"), "replay_too_large");
    await flush();
    expect(calls.tooLarge).toBe(1);

    t.client.resubscribe(SID);
    s.error(s.lastOf("session.subscribe"), "session_not_found");
    await flush();
    expect(calls.errors.map((e) => e.code)).toEqual(["session_not_found"]);
    expect(s.framesOf("session.subscribe")).toHaveLength(3);
  });

  it("clamps sinceSeq to a non-negative integer", () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    t.client.subscribeSession(fakeSub(SID, -4.5).sub);
    expect(s.lastOf("session.subscribe").sinceSeq).toBe(0);
  });

  it("unsubscribes and ignores late answers for a dropped subscription", async () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    const { sub, calls } = fakeSub(SID, 5);
    const off = t.client.subscribeSession(sub);
    const f = s.lastOf("session.subscribe");
    off();
    expect(s.lastOf("session.unsubscribe").sessionId).toBe(SID);
    s.ack(f, { lastSeq: 9 });
    await flush();
    expect(calls.subscribed).toEqual([]);
  });

  it("subscribes again with the current sinceSeq after a reconnect", () => {
    const t = setup();
    let since = 3;
    const sub: SessionSubscription = { sessionId: SID, sinceSeq: () => since, onSubscribed: () => {}, onReplayTooLarge: () => {}, onError: () => {} };
    t.client.subscribeSession(sub);
    t.client.start();
    connect(t);
    since = 40;
    t.socket().serverClose(CLOSE_CODES.going_away);
    t.timers.advance(waitDelay(t));
    const s2 = connect(t);
    expect(s2.lastOf("session.subscribe").sinceSeq).toBe(40);
  });
});

describe("liveness", () => {
  it("sends the exact ping frame every viewerHeartbeatIntervalMs, and its pong is a sign of life and no message", () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    t.timers.advance(D.viewerHeartbeatIntervalMs - 1);
    expect(s.pings()).toBe(0);
    t.timers.advance(1);
    expect(s.pings()).toBe(1);
    expect(s.sent).toContain(PING_FRAME);
    expect(PING_FRAME).toBe('{"v":1,"type":"ping"}');
    s.receive({ v: 1, type: "pong" });
    expect(t.messages).toEqual([]);
    expect(t.counts.pongs).toBe(1);
    t.timers.advance(D.viewerHeartbeatIntervalMs);
    expect(s.pings()).toBe(2);
  });

  it("drops a connection that has been silent for offlineAfterMs and reconnects", () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    t.timers.advance(D.offlineAfterMs + 1000);
    expect(s.closed?.code).toBe(4000);
    expect(t.state().kind).toBe("waiting");
    t.timers.advance(waitDelay(t));
    expect(t.sockets).toHaveLength(2);
  });

  it("drops the connection when an ack does not come within ackTimeoutMs", async () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    const p = t.client.request({ type: "subscribe", topics: ["status"] });
    const settled = p.then(
      () => "resolved",
      (e: Error) => e.message,
    );
    t.timers.advance(D.ackTimeoutMs);
    expect(await settled).toBe("ack timeout");
    expect(s.closed).toEqual({ code: 4000, reason: "ack_timeout" });
    expect(t.state().kind).toBe("waiting");
  });

  it("checkHealth reconnects at once while waiting, pings when fresh and drops when stale", () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    t.client.checkHealth();
    expect(s.pings()).toBe(1);
    t.timers.now += D.offlineAfterMs + 1; // a suspended tab: no timers ran
    t.client.checkHealth();
    expect(s.closed?.code).toBe(4000);
    expect(t.state().kind).toBe("waiting");
    t.client.checkHealth();
    expect(t.sockets).toHaveLength(2);
  });

  it("gives up a socket that does not open after webRequestTimeoutMs, and tries again", () => {
    const t = setup();
    t.client.start();
    t.timers.advance(D.webRequestTimeoutMs - 1);
    expect([t.sockets.length, t.state().kind]).toEqual([1, "connecting"]);
    t.timers.advance(1);
    expect(t.state().kind).toBe("waiting");
    // Nobody answered: there is nothing to ask about who is signed in.
    expect(t.counts.probes).toBe(0);
    t.timers.advance(waitDelay(t));
    expect(t.sockets).toHaveLength(2);
    // What the first one says now is nobody's, and one that opens in time stays.
    t.sockets[0]!.onclose?.({ code: 1006, reason: "" });
    connect(t);
    t.timers.advance(D.webRequestTimeoutMs);
    expect(t.state().kind).toBe("open");
    expect(t.sockets).toHaveLength(2);
  });

  it("opens a new socket at once when the network is back while the old one never opens, and leaves a young one alone", () => {
    const t = setup();
    t.client.start();
    t.client.checkHealth();
    expect(t.sockets).toHaveLength(1);
    t.timers.advance(5000);
    t.client.checkHealth();
    expect(t.sockets).toHaveLength(2);
    expect(t.sockets[0]!.closed).not.toBeNull();
    connect(t);
    expect(t.state().kind).toBe("open");
  });

  it("hears that the network is back at any moment of a long outage: it tries at once, and its waits start over", async () => {
    const t = setup({ random: 1 });
    t.client.start();
    const fails = async () => {
      t.socket().serverClose(1006);
      await flush();
    };
    for (let i = 0; i < 6; i++) {
      await fails();
      t.timers.advance(waitDelay(t));
    }
    const tries = t.sockets.length;
    // This one fails, and the page asks who is signed in: without a network that can take seconds.
    t.socket().serverClose(1006);
    expect(t.state().kind).toBe("connecting");
    t.client.checkHealth();
    expect(t.sockets).toHaveLength(tries + 1);
    await flush();
    expect(t.state().kind).toBe("connecting");
    // The browser said so a moment too early.
    await fails();
    expect(waitDelay(t)).toBe(D.reconnectBaseMs);
    t.timers.advance(D.reconnectBaseMs);
    connect(t);
    expect([t.state().kind, t.sockets.length]).toEqual(["open", tries + 2]);
  });

  it("stop closes with 1000, fails pending requests and never reconnects", async () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    const p = t.client.request({ type: "subscribe", topics: ["status"] }).catch((e: Error) => e.message);
    t.client.stop();
    expect(await p).toBe("stopped");
    expect(s.closed?.code).toBe(1000);
    expect(t.state().kind).toBe("idle");
    t.timers.advance(120_000);
    expect(t.sockets).toHaveLength(1);
  });
});

describe("viewer.screen (push.md §4)", () => {
  const SID = "5c8e2f1a-9b3d-4e7f-a6c2-0d1e4b8f9a73";
  const said = (s: FakeSocket) => s.framesOf("viewer.screen").map((f) => [f.sessionId, f.visible, f.touchedAgoMs]);
  /** Time passes on a connection that lives. */
  const pass = (t: T, seconds: number) => {
    for (let i = 0; i < seconds; i++) {
      t.timers.advance(1000);
      t.socket().receive({ v: 1, type: "pong" });
    }
  };

  it("goes out after every welcome, with the age of the touch and without an id", () => {
    const t = setup();
    t.client.start();
    t.client.setScreen({ sessionId: SID, visible: true, touchedAt: t.timers.now - 1500.4 });
    t.socket().open();
    expect(said(t.socket())).toEqual([]);
    const s = connect(t);
    expect(s.lastOf("viewer.screen")).toEqual({ v: 1, type: "viewer.screen", ts: t.timers.now, sessionId: SID, visible: true, touchedAgoMs: 1500 });
    pass(t, 4);
    s.serverClose(CLOSE_CODES.going_away);
    const waited = waitDelay(t);
    t.timers.advance(waited);
    expect(said(connect(t))).toEqual([[SID, true, 5500 + waited]]);
  });

  it("tells another session and another visibility at once", () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    const touchedAt = t.timers.now;
    t.client.setScreen({ sessionId: null, visible: true, touchedAt });
    t.client.setScreen({ sessionId: SID, visible: true, touchedAt });
    pass(t, 2);
    t.client.setScreen({ sessionId: SID, visible: false, touchedAt });
    // Nothing new is not said again.
    t.client.setScreen({ sessionId: SID, visible: false, touchedAt });
    pass(t, 60);
    expect(said(s)).toEqual([
      [null, true, 0],
      [SID, true, 0],
      [SID, false, 2000],
    ]);
  });

  it("tells touches at most once per viewerScreenIntervalMs, the last one of that time at its end", () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    const touch = () => t.client.setScreen({ sessionId: SID, visible: true, touchedAt: t.timers.now });
    touch();
    for (let i = 0; i < 12; i++) {
      pass(t, 1);
      touch();
    }
    expect(said(s)).toEqual([[SID, true, 0]]);
    pass(t, D.viewerScreenIntervalMs / 1000 - 12);
    // The touch was 18 s ago: a late message does not make it look like a new one.
    expect(said(s)).toEqual([[SID, true, 0], [SID, true, D.viewerScreenIntervalMs - 12_000]]);
    // Nothing more without a touch; the next one after a pause goes out at once.
    pass(t, 60);
    touch();
    expect(said(s).slice(2)).toEqual([[SID, true, 0]]);
  });
});

describe("close codes", () => {
  it("4401 signs out without reconnecting", () => {
    const t = setup();
    t.client.start();
    connect(t).serverClose(CLOSE_CODES.unauthorized);
    expect(t.state().kind).toBe("signed_out");
    expect(t.counts.unauthorized).toBe(1);
    t.timers.advance(120_000);
    expect(t.sockets).toHaveLength(1);
  });

  it("4001 asks for an upgrade and 4403 is final", () => {
    const a = setup();
    a.client.start();
    connect(a).serverClose(CLOSE_CODES.unsupported_version);
    expect(a.state().kind).toBe("upgrade_required");
    const b = setup();
    b.client.start();
    connect(b).serverClose(CLOSE_CODES.forbidden);
    expect(b.state().kind).toBe("forbidden");
    a.timers.advance(120_000);
    b.timers.advance(120_000);
    expect(a.sockets.length + b.sockets.length).toBe(2);
  });

  it("1001 reconnects within reconnectBaseMs", () => {
    const t = setup({ random: 0.999 });
    t.client.start();
    connect(t).serverClose(CLOSE_CODES.going_away);
    expect(waitDelay(t)).toBe(Math.floor(0.999 * D.reconnectBaseMs));
  });

  it("4503 waits at least 60 s", () => {
    const t = setup();
    t.client.start();
    connect(t).serverClose(CLOSE_CODES.unavailable);
    expect(waitDelay(t)).toBe(60_000);
  });

  it("4429 waits the retryAfterMs the router sent", () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    s.receive({ v: 1, type: "error", ts: 1, code: "rate_limited", message: "slow down", retryable: true, retryAfterMs: 7000 });
    s.serverClose(CLOSE_CODES.rate_limited);
    expect(waitDelay(t)).toBe(7000);
  });

  it("4409 waits reconnectMaxMs and gives up after three in a row", () => {
    const t = setup();
    t.client.start();
    connect(t).serverClose(CLOSE_CODES.replaced);
    expect(waitDelay(t)).toBe(D.reconnectMaxMs);
    t.timers.advance(D.reconnectMaxMs);
    t.socket().open();
    t.socket().serverClose(CLOSE_CODES.replaced);
    expect(t.state().kind).toBe("waiting");
    t.timers.advance(D.reconnectMaxMs);
    t.socket().open();
    t.socket().serverClose(CLOSE_CODES.replaced);
    expect(t.state().kind).toBe("replaced");
    t.timers.advance(120_000);
    expect(t.sockets).toHaveLength(3);
  });

  it("a failed upgrade asks /v1/auth/me and signs out on 401", async () => {
    const t = setup({ probe: "unauthorized" });
    t.client.start();
    t.socket().serverClose(1006);
    await flush();
    expect(t.counts.probes).toBe(1);
    expect(t.state().kind).toBe("signed_out");
    expect(t.counts.unauthorized).toBe(1);
  });

  it("backs off with full jitter, caps at reconnectMaxMs and resets after a long-lived connection", async () => {
    const t = setup({ random: 0.5, probe: "ok" });
    t.client.start();
    const delays: number[] = [];
    for (let i = 0; i < 7; i++) {
      t.socket().serverClose(1006);
      await flush();
      delays.push(waitDelay(t));
      t.timers.advance(waitDelay(t));
    }
    expect(delays).toEqual([500, 1000, 2000, 4000, 8000, 15000, 15000]);
    const s = connect(t);
    for (let i = 0; i < 7; i++) {
      t.timers.advance(10_000);
      s.receive({ v: 1, type: "pong" });
    }
    s.serverClose(1006);
    await flush();
    expect(waitDelay(t)).toBe(500);
  });
});

describe("frames", () => {
  it("ignores malformed frames and forwards valid ones", () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    for (const bad of ["not json", "null", "[]", "42", '{"v":2,"type":"files.changed"}', '{"v":1}', '{"v":1,"type":5}']) s.receive(bad);
    s.receiveRaw(new ArrayBuffer(4));
    s.receive({ v: 1, type: "ack", ts: 1, replyTo: "v-999" });
    s.receive({ v: 1, type: "error", ts: 1, code: "internal", message: "x", retryable: false });
    expect(t.messages).toEqual([]);
    const changed = { v: 1, type: "files.changed", ts: 1, namespace: "spc_01m4ct3ve8hmpcbsmmqz5y9jyz", seq: 44 };
    s.receive(changed);
    expect(t.messages).toEqual([changed]);
    expect(t.state().kind).toBe("open");
  });

  it("answers a router message that carries an id with exactly one bare ack (stream.md §2)", () => {
    const t = setup();
    t.client.start();
    const s = connect(t);
    s.receive({ v: 1, type: "viewer.future_request", id: "r-7", ts: 1, payload: { x: 1 } });
    s.receive({ v: 1, type: "files.changed", id: "r-8", ts: 1, namespace: "spc_01m4ct3ve8hmpcbsmmqz5y9jyz", seq: 45 });
    const acks = s.framesOf("ack");
    expect(acks).toEqual([
      { v: 1, type: "ack", ts: Math.floor(t.timers.now), replyTo: "r-7" },
      { v: 1, type: "ack", ts: Math.floor(t.timers.now), replyTo: "r-8" },
    ]);
    // Replies of the router (ack, error, welcome) and messages without an id are never acked.
    s.receive({ v: 1, type: "ack", ts: 1, replyTo: "v-1", id: "odd" });
    s.receive({ v: 1, type: "sessions.changed", ts: 1, sessions: [], removed: [] });
    expect(s.framesOf("ack")).toHaveLength(2);
    expect(t.messages.map((m) => (m as { type: string }).type)).toEqual(["viewer.future_request", "files.changed", "sessions.changed"]);
  });
});
