import { describe, expect, it } from "vitest";
import detailExample from "../../../contracts/examples/stream/SessionDetail.json";
import { D, type CanonicalEvent, type EventsPage, type RouterToViewerMsg, type SessionDetail } from "../src/contract.ts";
import { ApiError } from "../src/api/errors.ts";
import type { SessionSubscription } from "../src/api/viewer.ts";
import { isCanonicalEvent, SessionController, type SessionDeps } from "../src/state/sessionController.ts";
import { TURN_END_EPHEMERAL_GRACE_MS } from "../src/state/timeline.ts";
import { agentChunk, chunkEph, eph, turnEnded, turnStarted } from "./helpers/events.ts";
import { FakeTimers, flush } from "./helpers/timers.ts";

// One open session over HTTP pages and the viewer socket (stream.md §6, §8.8, §9; files-api.md §10.4).

const SID = detailExample.sessionId;
const detail = detailExample as unknown as SessionDetail;

function page(events: CanonicalEvent[], hasMoreBefore: boolean): EventsPage {
  return {
    events,
    firstSeq: events[0]?.seq ?? null,
    lastSeq: events[events.length - 1]?.seq ?? null,
    hasMoreBefore,
    hasMoreAfter: false,
  } as unknown as EventsPage;
}

const chunks = (from: number, to: number, messageId = "m") => {
  const out: CanonicalEvent[] = [];
  for (let s = from; s <= to; s++) out.push(agentChunk(s, `${messageId}${s}`, 0, `text ${s}`));
  return out;
};

interface Harness {
  ctrl: SessionController;
  timers: FakeTimers;
  sub: () => SessionSubscription;
  /** sinceSeq values the viewer sent (each subscribe or resubscribe). */
  subscribes: number[];
  eventCalls: Array<{ beforeSeq?: number; limit?: number }>;
  unsubscribed: number;
  send(m: unknown): void;
  /** The router's ack for the last session.subscribe. */
  ack(result?: { lastSeq: number; reset?: boolean }): void;
}

function harness(opts: {
  pages?: Array<EventsPage | ApiError>;
  detail?: SessionDetail | ApiError | (() => Promise<SessionDetail>);
  schedule?: SessionDeps["schedule"];
}): Harness {
  const timers = new FakeTimers();
  const pages = [...(opts.pages ?? [page([], false)])];
  let current: SessionSubscription | null = null;
  let listener: ((m: RouterToViewerMsg) => void) | null = null;
  const h: Partial<Harness> & { subscribes: number[]; eventCalls: Harness["eventCalls"]; unsubscribed: number } = {
    subscribes: [],
    eventCalls: [],
    unsubscribed: 0,
  };
  const deps: SessionDeps = {
    getDetail: async () => {
      const d = opts.detail ?? detail;
      if (typeof d === "function") return d();
      if (d instanceof ApiError) throw d;
      return d;
    },
    getEvents: async (_id, q) => {
      h.eventCalls.push(q);
      const next = pages.shift() ?? page([], false);
      if (next instanceof ApiError) throw next;
      return next;
    },
    subscribe: (sub) => {
      current = sub;
      h.subscribes.push(sub.sinceSeq());
      return () => {
        h.unsubscribed++;
        current = null;
      };
    },
    resubscribe: () => {
      if (current) h.subscribes.push(current.sinceSeq());
    },
    onMessage: (fn) => {
      listener = fn;
      return () => {
        listener = null;
      };
    },
    setTimeout: timers.setTimeout,
    clearTimeout: timers.clearTimeout,
    schedule: opts.schedule ?? ((fn) => fn()),
  };
  const ctrl = new SessionController(SID, deps);
  return Object.assign(h, {
    ctrl,
    timers,
    sub: () => current!,
    send: (m: unknown) => listener?.(m as RouterToViewerMsg),
    ack: (result = { lastSeq: 0 }) => current?.onSubscribed(result),
  }) as Harness;
}

const eventsMsg = (events: unknown[], replay: { done: boolean } | null = null) => ({ v: 1, type: "session.events", ts: 1, sessionId: SID, events, replay });
const texts = (h: Harness) =>
  h.ctrl.store
    .get()
    .blocks.filter((b) => b.kind === "assistant")
    .map((b) => (b.kind === "assistant" ? b.parts.map((p) => (p.block as { text?: string }).text).join("") : ""));

describe("SessionController", () => {
  it("loads the newest page, then subscribes from its last seq", async () => {
    const h = harness({ pages: [page(chunks(101, 103), true)] });
    await h.ctrl.start();
    expect(h.eventCalls).toEqual([{ limit: 200 }]);
    expect(h.subscribes).toEqual([103]);
    const v = h.ctrl.store.get();
    expect(v.phase).toBe("ready");
    expect(v.detail?.sessionId).toBe(SID);
    expect(v.older).toBe("more");
    expect(texts(h)).toEqual(["text 101", "text 102", "text 103"]);
    h.ack({ lastSeq: 103 });
    expect(h.ctrl.store.get().subscribed).toBe(true);
  });

  it("reads a session that another agent goes on with, and never asks for more of it", async () => {
    const h = harness({ detail: { ...detail, continuedBy: "ses_next" } as SessionDetail, pages: [page(chunks(1, 2), false)] });
    await h.ctrl.start();
    expect([h.subscribes, h.ctrl.store.get().phase, texts(h)]).toEqual([[], "ready", ["text 1", "text 2"]]);
  });

  it("is loaded in the very step that shows the messages, never a frame before them", async () => {
    const frames: Array<() => void> = [];
    const h = harness({ pages: [page(chunks(1, 2), false)], schedule: (fn) => void frames.push(fn) });
    const steps: Array<[string, number]> = [];
    h.ctrl.store.subscribe((v) => steps.push([v.phase, v.blocks.length]));
    await h.ctrl.start();
    // The wait goes on until the next frame draws them.
    expect(h.ctrl.store.get()).toMatchObject({ phase: "loading", blocks: [] });
    frames.shift()!();
    expect(steps.filter(([phase, blocks]) => phase === "ready" && blocks === 0)).toEqual([]);
    expect(steps.at(-1)).toEqual(["ready", 2]);
  });

  it("shows not found and does not subscribe for an unknown session", async () => {
    const h = harness({ detail: new ApiError(404, { code: "session_not_found" }), pages: [new ApiError(404, { code: "session_not_found" })] });
    await h.ctrl.start();
    expect(h.ctrl.store.get().phase).toBe("not_found");
    expect(h.subscribes).toEqual([]);
  });

  it("still subscribes when the first page fails (the socket replays it)", async () => {
    const h = harness({ pages: [new ApiError(503, { code: "unavailable" })] });
    await h.ctrl.start();
    expect(h.ctrl.store.get().phase).toBe("failed");
    expect(h.subscribes).toEqual([0]);
  });

  it("shows what the socket brings after a first page that failed, and the failure is no news any more", async () => {
    const h = harness({ pages: [new ApiError(500, { code: "internal" })] });
    await h.ctrl.start();
    h.ack({ lastSeq: 2 });
    expect(h.ctrl.store.get()).toMatchObject({ phase: "failed", blocks: [] });
    expect(h.ctrl.store.get().error).not.toBeNull();
    h.send(eventsMsg(chunks(1, 2), { done: true }));
    expect(texts(h)).toEqual(["text 1", "text 2"]);
    // From its first message on: there is nothing older to ask for.
    expect(h.ctrl.store.get()).toMatchObject({ phase: "ready", error: null, older: "start" });
  });

  it("reads the session itself again once the socket is there, when the first read failed", async () => {
    let asked = 0;
    const h = harness({ detail: async () => (asked++ === 0 ? Promise.reject(new ApiError(500, { code: "internal" })) : detail), pages: [page(chunks(1, 2), false)] });
    await h.ctrl.start();
    expect(h.ctrl.store.get()).toMatchObject({ phase: "ready", detail: null });
    expect(h.ctrl.store.get().error).not.toBeNull();
    h.ack({ lastSeq: 2 });
    await flush();
    expect(h.ctrl.store.get()).toMatchObject({ detail: { sessionId: SID }, error: null });
  });

  it("loads everything anew when it is asked to try again", async () => {
    const h = harness({ pages: [new ApiError(500, { code: "internal" }), page(chunks(1, 2), false)] });
    await h.ctrl.start();
    const again = h.ctrl.again();
    expect(h.ctrl.store.get()).toMatchObject({ phase: "loading", error: null });
    await again;
    expect(h.ctrl.store.get()).toMatchObject({ phase: "ready", error: null, older: "start" });
    expect(texts(h)).toEqual(["text 1", "text 2"]);
    expect(h.eventCalls).toEqual([{ limit: 200 }, { limit: 200 }]);
    expect(h.subscribes).toEqual([0, 2]);
  });

  it("marks history purged when the newest page is gone (events_purged)", async () => {
    const h = harness({ pages: [new ApiError(410, { code: "events_purged" })] });
    await h.ctrl.start();
    expect(h.ctrl.store.get()).toMatchObject({ phase: "ready", older: "purged" });
  });

  it("appends live events and ignores other sessions and malformed events", async () => {
    const h = harness({ pages: [page(chunks(1, 2), false)] });
    await h.ctrl.start();
    h.ack({ lastSeq: 2 });
    h.send(eventsMsg([agentChunk(3, "m3", 0, "live 3"), { seq: 4, type: "acp.update" }, { seq: 0, eventKey: "x", type: "t", ts: 1, data: {} }, null]));
    h.send({ ...eventsMsg([agentChunk(5, "other", 0, "elsewhere")]), sessionId: "another-session" });
    h.send({ v: 1, type: "session.events", ts: 1, sessionId: SID, events: "garbage" });
    expect(texts(h)).toEqual(["text 1", "text 2", "live 3"]);
    expect(h.subscribes).toEqual([2]);
  });

  it("re-subscribes once from the last contiguous seq on a gap and waits for its ack", async () => {
    const h = harness({ pages: [page(chunks(1, 5), false)] });
    await h.ctrl.start();
    h.ack({ lastSeq: 5 });
    h.send(eventsMsg([agentChunk(8, "m8", 0, "eight")]));
    expect(h.subscribes).toEqual([5, 5]);
    h.send(eventsMsg([agentChunk(9, "m9", 0, "nine")]));
    expect(h.subscribes).toEqual([5, 5]); // still waiting for the ack of the re-subscribe
    h.send(eventsMsg([agentChunk(6, "m6", 0, "six"), agentChunk(7, "m7", 0, "seven")], { done: true }));
    h.ack({ lastSeq: 9 });
    expect(h.ctrl.timeline.lastContiguous).toBe(9);
    expect(texts(h)).toEqual(["text 1", "text 2", "text 3", "text 4", "text 5", "six", "seven", "eight", "nine"]);
    h.send(eventsMsg([agentChunk(11, "m11", 0, "eleven")]));
    expect(h.subscribes).toEqual([5, 5, 9]);
  });

  it("drops its copy on reset: true and takes the router's replay", async () => {
    const h = harness({ pages: [page(chunks(50, 52), true)] });
    await h.ctrl.start();
    h.ack({ lastSeq: 52, reset: true });
    expect(h.ctrl.timeline.size).toBe(0);
    expect(h.ctrl.store.get().older).toBe("start");
    h.send(eventsMsg(chunks(10, 11), { done: true }));
    expect(texts(h)).toEqual(["text 10", "text 11"]);
  });

  it("recovers from replay_too_large with the newest page and a new subscribe", async () => {
    const h = harness({ pages: [page(chunks(1, 2), false), page(chunks(400, 401), true)] });
    await h.ctrl.start();
    h.sub().onReplayTooLarge();
    await flush();
    expect(h.eventCalls).toEqual([{ limit: 200 }, { limit: 200 }]);
    expect(h.subscribes).toEqual([2, 401]);
    expect(texts(h)).toEqual(["text 400", "text 401"]);
    expect(h.ctrl.store.get().older).toBe("more");
  });

  it("loads older pages before the oldest seq and stops at the start", async () => {
    const h = harness({ pages: [page(chunks(201, 202), true), page(chunks(199, 200), true), page(chunks(1, 2), false)] });
    await h.ctrl.start();
    await h.ctrl.loadOlder();
    expect(h.eventCalls[1]).toEqual({ beforeSeq: 201, limit: 200 });
    expect(h.ctrl.store.get().older).toBe("more");
    await h.ctrl.loadOlder();
    expect(h.eventCalls[2]).toEqual({ beforeSeq: 199, limit: 200 });
    expect(h.ctrl.store.get().older).toBe("start");
    await h.ctrl.loadOlder();
    expect(h.eventCalls).toHaveLength(3);
    expect(texts(h)[0]).toBe("text 1");
  });

  it("shows purged history when an older page is gone", async () => {
    const h = harness({ pages: [page(chunks(301, 302), true), new ApiError(410, { code: "events_purged" })] });
    await h.ctrl.start();
    await h.ctrl.loadOlder();
    expect(h.ctrl.store.get().older).toBe("purged");
  });

  it("keeps older = more and reports the error when a page fails", async () => {
    const h = harness({ pages: [page(chunks(301, 302), true), new ApiError(503, { code: "unavailable" })] });
    await h.ctrl.start();
    await h.ctrl.loadOlder();
    expect(h.ctrl.store.get().older).toBe("more");
    expect(h.ctrl.store.get().error).toBeTruthy();
    h.ctrl.clearError();
    expect(h.ctrl.store.get().error).toBeNull();
  });

  /** One frame of live updates, as the router relays it (after its newest event) and as it replays it from its ring. */
  const liveFrame = (h: Harness, ...events: unknown[]) => h.send({ v: 1, type: "session.ephemeral", ts: 1, sessionId: SID, afterSeq: h.ctrl.timeline.newestSeq, events });
  const liveTexts = (h: Harness) => h.ctrl.timeline.getLive().texts.map((t) => t.text);

  it("starts live state afresh at the ack of every subscribe, not when the subscribe is sent (the router replays its ring after the ack)", async () => {
    const h = harness({ pages: [page(chunks(1, 1), false)] });
    await h.ctrl.start();
    h.ack({ lastSeq: 1 });
    liveFrame(h, chunkEph(1, "mx", "partial"));
    expect(liveTexts(h)).toEqual(["partial"]);
    // The page sends a subscribe (the socket came back, or a gap): what is shown stays until the router answers.
    h.sub().sinceSeq();
    expect(liveTexts(h)).toEqual(["partial"]);
    h.ack({ lastSeq: 1 });
    expect(liveTexts(h)).toEqual([]);
    // The replay of the ring is taken as new, although the page saw the same frame before.
    liveFrame(h, chunkEph(1, "mx", "partial"));
    expect(liveTexts(h)).toEqual(["partial"]);
  });

  it("keeps live text in order over a re-subscribe in the middle of a reply", async () => {
    const h = harness({ pages: [page(chunks(1, 5), false)] });
    await h.ctrl.start();
    h.ack({ lastSeq: 5 });
    liveFrame(h, chunkEph(1, "mx", "One, "));
    liveFrame(h, chunkEph(2, "mx", "two, "));
    expect(liveTexts(h)).toEqual(["One, two, "]);
    // A gap in the canonical events: the page subscribes again from seq 5.
    h.send(eventsMsg([agentChunk(8, "m8", 0, "eight")]));
    expect(h.subscribes).toEqual([5, 5]);
    // The router sent this frame before it read the subscribe. It arrives before the ack and continues the text.
    liveFrame(h, chunkEph(3, "mx", "three"));
    expect(liveTexts(h)).toEqual(["One, two, three"]);
    // The ack, the missing events, then the ring from its first frame, then what the agent writes next.
    h.ack({ lastSeq: 8 });
    h.send(eventsMsg([agentChunk(6, "m6", 0, "six"), agentChunk(7, "m7", 0, "seven")], { done: true }));
    liveFrame(h, chunkEph(1, "mx", "One, "), chunkEph(2, "mx", "two, "));
    liveFrame(h, chunkEph(3, "mx", "three"));
    liveFrame(h, chunkEph(4, "mx", ", four"));
    expect(liveTexts(h)).toEqual(["One, two, three, four"]);
    // The chat shows it as one live message after the canonical ones.
    expect(texts(h).slice(-2)).toEqual(["eight", "One, two, three, four"]);
    expect(h.ctrl.store.get().blocks.at(-1)).toMatchObject({ kind: "assistant", live: true });
  });

  it("does not let the 2 s timer of an ended turn empty the live text of the next turn when its start arrives in a replay", async () => {
    const h = harness({ pages: [page([turnStarted(1, "t1", "viewer", [{ type: "text", text: "go" }], "p1")], false)] });
    await h.ctrl.start();
    h.ack({ lastSeq: 1 });
    h.send(eventsMsg([turnEnded(2, "t1")]));
    expect(h.timers.pending).toBe(1);
    // The socket comes back within the 2 s: the next turn's start is part of the replay, its live text follows.
    h.sub().sinceSeq();
    h.ack({ lastSeq: 3 });
    h.send(eventsMsg([turnStarted(3, "t2", "viewer", [{ type: "text", text: "next" }], "p2")], { done: true }));
    liveFrame(h, chunkEph(1, "my", "Working on it"));
    expect(h.timers.pending).toBe(0);
    h.timers.advance(TURN_END_EPHEMERAL_GRACE_MS);
    expect(liveTexts(h)).toEqual(["Working on it"]);
  });

  describe("a reply that has ended before its records are there (stream.md §8.6)", () => {
    const at = (e: CanonicalEvent, ts: number): CanonicalEvent => ({ ...e, ts });
    /** The chat in one line: a message of the owner as "> text", one of the agent as its text. */
    const lines = (h: Harness) =>
      h.ctrl.store.get().blocks.flatMap((b) => {
        if (b.kind === "user") return [`> ${(b.blocks[0] as { text: string }).text}`];
        return b.kind === "assistant" ? [b.parts.map((p) => (p.thought ? `(${(p.block as { text: string }).text})` : (p.block as { text: string }).text)).join("") + (b.live ? " …" : "")] : [];
      });
    /** `go` was asked and answered with `One.`, live: the reply has ended, and no record of it is there. */
    const answered = async () => {
      const h = harness({ pages: [page([at(turnStarted(1, "t1", "viewer", [{ type: "text", text: "go" }], "p1"), 1000)], false)] });
      await h.ctrl.start();
      h.ack({ lastSeq: 1 });
      liveFrame(h, chunkEph(1, "m1", "One."));
      expect(lines(h)).toEqual(["> go", "One. …"]);
      h.send(eventsMsg([at(turnEnded(2, "t1"), 2000)]));
      return h;
    };
    const record = (seq: number) => at(agentChunk(seq, "m1", 0, "One."), 1900);

    it("stays until they come, and what they do not hold goes 2 s later", async () => {
      const h = await answered();
      h.timers.advance(D.webRecordsWaitMs - 1);
      expect(lines(h)).toEqual(["> go", "One."]);
      liveFrame(h, chunkEph(2, "m0", "Never recorded."));
      h.send(eventsMsg([record(3)]));
      expect(lines(h)).toEqual(["> go", "One.", "Never recorded."]);
      h.timers.advance(TURN_END_EPHEMERAL_GRACE_MS);
      expect(lines(h)).toEqual(["> go", "One."]);
      expect(h.timers.pending).toBe(0);
    });

    it("goes 30 s after its end when they do not come, and after 2 s when only a thought is left", async () => {
      const h = await answered();
      h.timers.advance(D.webRecordsWaitMs);
      expect(lines(h)).toEqual(["> go"]);
      h.send(eventsMsg([at(turnStarted(3, "t2", "viewer", [{ type: "text", text: "next" }], "p2"), 40_000)]));
      liveFrame(h, eph(2, { sessionUpdate: "agent_thought_chunk", content: { type: "text", text: "Hm" }, messageId: "m2" }));
      h.send(eventsMsg([at(turnEnded(4, "t2"), 41_000)]));
      expect(lines(h)).toEqual(["> go", "> next", "(Hm)"]);
      h.timers.advance(TURN_END_EPHEMERAL_GRACE_MS);
      expect(lines(h)).toEqual(["> go", "> next"]);
    });

    it("stands above a message that waited and starts at once, first as it was written and then as its records", async () => {
      const h = await answered();
      h.send(eventsMsg([at(turnStarted(3, "t2", "viewer", [{ type: "text", text: "next" }], "p2"), 2001)]));
      expect(lines(h)).toEqual(["> go", "One.", "> next"]);
      liveFrame(h, chunkEph(2, "m2", "Two"));
      expect(lines(h)).toEqual(["> go", "One.", "> next", "Two …"]);
      // The records of the first reply: one message comes, and one that was never shown.
      h.send(eventsMsg([record(4), at(agentChunk(5, "m1b", 0, "And more."), 1950)]));
      expect(lines(h)).toEqual(["> go", "One.", "And more.", "> next", "Two …"]);
      h.timers.advance(TURN_END_EPHEMERAL_GRACE_MS);
      expect(liveTexts(h)).toEqual(["Two"]);
      h.send(eventsMsg([at(turnEnded(6, "t2"), 9000), at(agentChunk(7, "m2", 0, "Two."), 8000)]));
      expect(lines(h)).toEqual(["> go", "One.", "And more.", "> next", "Two."]);
    });

    it("does not take the live words of the turn that runs along when it goes", async () => {
      const h = await answered();
      h.send(eventsMsg([at(turnStarted(3, "t2", "viewer", [{ type: "text", text: "next" }], "p2"), 2001)]));
      liveFrame(h, chunkEph(2, "m2", "Two"));
      h.timers.advance(D.webRecordsWaitMs);
      expect(lines(h)).toEqual(["> go", "> next", "Two …"]);
      expect(h.timers.pending).toBe(0);
    });
  });

  it("updates the detail from session.changed for this session only", async () => {
    const h = harness({});
    await h.ctrl.start();
    h.send({ v: 1, type: "session.changed", ts: 1, session: { ...detail, state: "idle", title: "Renamed" } });
    h.send({ v: 1, type: "session.changed", ts: 1, session: { ...detail, sessionId: "other", title: "Other" } });
    expect(h.ctrl.store.get().detail?.title).toBe("Renamed");
  });

  it("reads the detail again after a re-subscribe (changes made while offline sent no session.changed)", async () => {
    const reads: Array<(d: SessionDetail) => void> = [];
    const h = harness({ detail: () => new Promise<SessionDetail>((resolve) => reads.push(resolve)) });
    const started = h.ctrl.start();
    await flush();
    reads.shift()!({ ...detail, state: "running", queueLength: 1 } as SessionDetail);
    await started;
    h.ack({ lastSeq: 0 });
    expect(reads).toHaveLength(0); // the first subscribe needs no second read

    // The socket came back: the viewer subscribes again and the router acks.
    h.sub().sinceSeq();
    h.ack({ lastSeq: 0 });
    expect(reads).toHaveLength(1);
    reads.shift()!({ ...detail, state: "idle", queueLength: 0 } as SessionDetail);
    await flush();
    expect(h.ctrl.store.get().detail).toMatchObject({ state: "idle", queueLength: 0 });

    // A pushed change that lands while a read is in flight wins over the read.
    h.sub().sinceSeq();
    h.ack({ lastSeq: 0 });
    h.send({ v: 1, type: "session.changed", ts: 1, session: { ...detail, state: "awaiting_permission", title: "Pushed" } });
    reads.shift()!({ ...detail, state: "idle", title: "Stale read" } as SessionDetail);
    await flush();
    expect(h.ctrl.store.get().detail).toMatchObject({ state: "awaiting_permission", title: "Pushed" });
  });

  it("stop unsubscribes and ignores later messages", async () => {
    const h = harness({ pages: [page(chunks(1, 1), false)] });
    await h.ctrl.start();
    h.ctrl.stop();
    expect(h.unsubscribed).toBe(1);
    h.send(eventsMsg([agentChunk(2, "m2", 0, "late")]));
    expect(texts(h)).toEqual(["text 1"]);
  });
});

describe("isCanonicalEvent", () => {
  it("accepts the contract shape and rejects broken ones", () => {
    expect(isCanonicalEvent(agentChunk(1, "m", 0, "x"))).toBe(true);
    for (const bad of [null, 1, "x", {}, { seq: 1, eventKey: "k", type: "t", ts: 1 }, { seq: 1.5, eventKey: "k", type: "t", ts: 1, data: {} }, { seq: 1, eventKey: 3, type: "t", ts: 1, data: {} }]) {
      expect(isCanonicalEvent(bad)).toBe(false);
    }
  });
});
