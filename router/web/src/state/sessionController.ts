import { D, type CanonicalEvent, type EventsPage, type RouterToViewerMsg, type SessionDetail } from "../contract.ts";
import { describeError, isApiError } from "../api/errors.ts";
import type { SessionSubscription } from "../api/viewer.ts";
import { buildChat, type ViewBlock } from "./chatView.ts";
import { createStore, type Store } from "./store.ts";
import { Timeline, TURN_END_EPHEMERAL_GRACE_MS, type LiveActivity } from "./timeline.ts";

// One open session: newest page over HTTP, then `session.subscribe` with the newest seq (stream.md §9); live and
// replayed events, gaps (§8.8), `replay_too_large` and `reset` (§6), older pages and `events_purged` (files-api §10.4).

export interface SessionView {
  detail: SessionDetail | null;
  blocks: ViewBlock[];
  /** The newest live update, set with `blocks` (the working line reads both). */
  activity: LiveActivity | null;
  /** A terminal sent live lines in this turn (stream.md §8.6): its messages show while they are written. */
  terminalLines: boolean;
  phase: "loading" | "ready" | "not_found" | "failed";
  error: string | null;
  /** Older history: more to load, loading, none older, or removed by retention. */
  older: "more" | "loading" | "start" | "purged";
  subscribed: boolean;
}

export interface SessionDeps {
  getDetail(id: string): Promise<SessionDetail>;
  getEvents(id: string, q: { beforeSeq?: number; limit?: number }): Promise<EventsPage>;
  subscribe(sub: SessionSubscription): () => void;
  resubscribe(id: string): void;
  onMessage(fn: (m: RouterToViewerMsg) => void): () => void;
  setTimeout(fn: () => void, ms: number): unknown;
  clearTimeout(h: unknown): void;
  /** Coalesces re-renders (one per animation frame in the browser). */
  schedule(fn: () => void): void;
}

export function isCanonicalEvent(e: unknown): e is CanonicalEvent {
  if (!e || typeof e !== "object") return false;
  const o = e as Record<string, unknown>;
  return (
    Number.isInteger(o.seq) &&
    (o.seq as number) > 0 &&
    typeof o.eventKey === "string" &&
    typeof o.type === "string" &&
    typeof o.ts === "number" &&
    !!o.data &&
    typeof o.data === "object"
  );
}

export class SessionController {
  readonly store: Store<SessionView>;
  readonly timeline = new Timeline();
  private unsubscribe: (() => void) | null = null;
  private offMessages: (() => void) | null = null;
  private turnTimer: unknown = null;
  /** A turn has started since the last one ended. */
  private inTurn = false;
  /** Of what waits for its records: the first of them are in. */
  private recordsCame = false;
  private renderQueued = false;
  /** Loaded, and the messages wait for the next frame: the phase changes with them, so nothing shows in between. */
  private readyAtRender = false;
  /** A `session.subscribe` is out (gap or recovery): further gaps wait for its ack. */
  private resubscribing = false;
  private recovering = false;
  private stopped = true;
  /** Counts the starts: an answer that a start before this one asked for is dropped. */
  private run = 0;
  private starting: Promise<void> | null = null;
  /** Counts `session.changed` messages, so an HTTP read never overwrites a newer pushed detail. */
  private detailChanges = 0;
  /** Why the first messages, or the session itself, did not come. Neither is news any more once it is there after all. */
  private readonly failed: { messages: string | null; detail: string | null } = { messages: null, detail: null };

  constructor(
    readonly sessionId: string,
    private readonly deps: SessionDeps,
  ) {
    this.store = createStore<SessionView>({ detail: null, blocks: [], activity: null, terminalLines: false, phase: "loading", error: null, older: "more", subscribed: false });
  }

  get running(): boolean {
    return !this.stopped;
  }

  /**
   * Opens the session. One that was open before shows at once what it held, asks for its detail again and lets the
   * socket send what came meanwhile. The promise ends when its messages are in and the socket has been asked for the rest.
   */
  start(): Promise<void> {
    if (this.stopped) this.starting = this.open();
    return this.starting ?? Promise.resolve();
  }

  private async open(): Promise<void> {
    this.stopped = false;
    const run = ++this.run;
    const over = () => this.stopped || run !== this.run;
    this.resubscribing = this.recovering = false;
    this.offMessages = this.deps.onMessage((m) => this.onMessage(m));
    const seen = this.detailChanges;
    const held = this.timeline.size > 0;
    const detail = this.deps.getDetail(this.sessionId).then(
      (d) => {
        if (!over() && seen === this.detailChanges) this.store.set({ detail: d });
        return true;
      },
      (e: unknown) => {
        if (over()) return false;
        if (isApiError(e, "session_not_found", "not_found")) {
          this.store.set({ phase: "not_found" });
          return false;
        }
        this.failed.detail = describeError(e);
        this.store.set({ error: this.failed.detail });
        return true;
      },
    );
    try {
      if (!held) await this.loadNewest(over);
    } catch (e) {
      if (over()) return;
      if (isApiError(e, "session_not_found", "not_found")) {
        this.store.set({ phase: "not_found" });
        return;
      }
      this.failed.messages = describeError(e);
      this.store.set({ phase: "failed", error: this.failed.messages });
      // Still subscribe: the socket replays what HTTP could not give.
    }
    const exists = await detail;
    if (over() || !exists) return;
    if (this.renderQueued) this.readyAtRender = true;
    else if (this.store.get().phase === "loading") this.store.set({ phase: "ready" });
    // An earlier part of a conversation: nothing comes here any more (state/earlier.ts).
    if (this.store.get().detail?.continuedBy) return;
    this.unsubscribe = this.deps.subscribe(this.subscription());
  }

  /** Asks for everything again, after a load that failed. */
  again(): Promise<void> {
    this.stop();
    this.store.set({ phase: "loading" });
    return this.start();
  }

  stop(): void {
    this.stopped = true;
    // Live text belongs to the connection: the router sends it again after the next subscribe.
    this.store.set({ subscribed: false, error: null });
    this.unsubscribe?.();
    this.offMessages?.();
    this.unsubscribe = this.offMessages = null;
    if (this.turnTimer !== null) this.deps.clearTimeout(this.turnTimer);
    this.turnTimer = null;
  }

  /** Loads the page before the oldest event shown. `calm` ends when the page may put it above what is read right now. */
  async loadOlder(calm?: () => Promise<void>): Promise<void> {
    if (this.store.get().older !== "more") return;
    const before = this.timeline.oldestSeq;
    if (before <= 1) {
      this.timeline.reachedStart = true;
      this.store.set({ older: "start" });
      return;
    }
    this.store.set({ older: "loading" });
    try {
      const page = await this.deps.getEvents(this.sessionId, { beforeSeq: before, limit: D.eventsPageMax });
      const events = Array.isArray(page.events) ? page.events.filter(isCanonicalEvent) : [];
      await calm?.();
      this.timeline.add(events);
      const done = !page.hasMoreBefore || events.length === 0;
      this.timeline.reachedStart = done;
      this.store.set({ older: done ? "start" : "more" });
      this.render();
    } catch (e) {
      if (isApiError(e, "events_purged")) {
        this.timeline.reachedStart = true;
        this.store.set({ older: "purged" });
        return;
      }
      this.store.set({ older: "more", error: describeError(e) });
    }
  }

  clearError(): void {
    this.store.set({ error: null });
  }

  /** Request ids of the `*.requested` events in the loaded history, also those the next frame's render brings in. */
  loadedRequestIds(): Set<string> {
    const ids = new Set<string>();
    for (const { event: e } of this.timeline.items()) {
      if (e.type === "permission.requested" || e.type === "elicitation.requested") ids.add(e.data.requestId);
    }
    return ids;
  }

  /** Newest page over HTTP; replaces the local copy (start, `replay_too_large`). */
  private async loadNewest(over: () => boolean = () => this.stopped): Promise<void> {
    let page: EventsPage;
    try {
      page = await this.deps.getEvents(this.sessionId, { limit: D.eventsPageMax });
      if (over()) return;
    } catch (e) {
      if (over()) return;
      if (!isApiError(e, "events_purged")) throw e;
      this.timeline.reset();
      this.timeline.reachedStart = true;
      this.store.set({ older: "purged" });
      this.render();
      return;
    }
    this.timeline.reset();
    this.timeline.add(Array.isArray(page.events) ? page.events.filter(isCanonicalEvent) : []);
    this.timeline.reachedStart = !page.hasMoreBefore;
    this.store.set({ older: page.hasMoreBefore ? "more" : "start" });
    this.render();
  }

  private subscription(): SessionSubscription {
    return {
      sessionId: this.sessionId,
      sinceSeq: () => {
        // The live state stays as it is while the subscribe is on its way: live frames the router sent before it
        // read the subscribe still arrive, and they belong after what is already shown.
        this.resubscribing = true;
        return this.timeline.lastContiguous;
      },
      onSubscribed: (r) => {
        this.resubscribing = false;
        // After the ack the router replays its recent live frames in order, from the first one it still holds
        // (stream.md §8.1): live state starts afresh here. Cleared when the subscribe was sent, a frame that was
        // still on its way stood alone and the replayed frames before it were added behind it.
        this.timeline.clearLive();
        // Subscribed before (a reconnect or a gap): registry changes made meanwhile sent no `session.changed` to this
        // page, so the queue, pending inputs and state are read again. The same where the first read failed.
        if (this.store.get().subscribed || !this.store.get().detail) void this.refreshDetail();
        if (r.reset) {
          // The router replays from its oldest retained event (stream.md §6, CR-27).
          this.timeline.reset();
          this.timeline.reachedStart = true;
          this.store.set({ older: "start" });
        }
        this.store.set({ subscribed: true });
        this.render();
      },
      onReplayTooLarge: () => void this.recover(),
      onError: (err) => {
        this.resubscribing = false;
        this.store.set({ error: err.message || err.code });
      },
    };
  }

  private async refreshDetail(): Promise<void> {
    const seen = this.detailChanges;
    try {
      const d = await this.deps.getDetail(this.sessionId);
      if (this.stopped) return;
      // A `session.changed` that arrived meanwhile is newer than this read.
      if (seen === this.detailChanges) this.store.set({ detail: d });
      if (this.failed.detail !== null && this.store.get().error === this.failed.detail) this.store.set({ error: null });
    } catch {
      // The next `session.changed` brings the detail.
    }
  }

  /** `replay_too_large`: the newest page over HTTP, then subscribe again from its last seq. */
  private async recover(): Promise<void> {
    if (this.recovering || this.stopped) return;
    this.recovering = true;
    try {
      await this.loadNewest();
      if (!this.stopped) this.deps.resubscribe(this.sessionId);
    } catch (e) {
      this.store.set({ error: describeError(e) });
    } finally {
      this.recovering = false;
    }
  }

  private onMessage(m: RouterToViewerMsg): void {
    if (this.stopped) return;
    switch (m.type) {
      case "session.changed":
        if (m.session && m.session.sessionId === this.sessionId) {
          this.detailChanges++;
          this.store.set({ detail: m.session });
        }
        return;
      case "session.events":
        if (m.sessionId === this.sessionId) this.onEvents(m.events, m.replay !== null && m.replay !== undefined);
        return;
      case "session.ephemeral":
        if (m.sessionId === this.sessionId && Array.isArray(m.events) && this.timeline.addEphemeral(m.events, m.afterSeq)) this.render();
        return;
      default:
        return;
    }
  }

  private onEvents(raw: unknown, replay: boolean): void {
    const events = Array.isArray(raw) ? raw.filter(isCanonicalEvent) : [];
    const res = this.timeline.add(events);
    if (res.gap && !this.resubscribing && !this.recovering) {
      // A seq jump: subscribe again from the last contiguous seq (stream.md §8.8).
      this.deps.resubscribe(this.sessionId);
    }
    this.turnBoundaries(events, replay);
    if (res.changed) this.render();
  }

  /**
   * What is live of a reply that has ended stays until its records are there (stream.md §8.6): `TURN_END_EPHEMERAL_GRACE_MS`
   * after the first of them, `webRecordsWaitMs` after the end at the latest. When the next turn starts before that, it stays
   * above that one's message. `turnTimer` runs while something waits like this.
   */
  private turnBoundaries(events: CanonicalEvent[], replay: boolean): void {
    for (const e of events) {
      if (e.type === "turn.ended") {
        this.inTurn = false;
        this.recordsCame = !this.timeline.waitsForRecords();
        this.dropLiveIn(this.recordsCame ? TURN_END_EPHEMERAL_GRACE_MS : D.webRecordsWaitMs);
      } else if (e.type === "turn.started") {
        this.inTurn = true;
        if (this.turnTimer === null) continue;
        // A replayed start: the live state was emptied at the ack, and what the router replays after these events is the
        // new turn's. The timer of the ended turn must not fire into it.
        if (replay || !this.timeline.leaveTurn(e.eventKey)) this.dropLiveIn(null);
      } else if (e.type === "acp.update" && e.data.source === "transcript" && this.turnTimer !== null && !this.recordsCame) {
        this.recordsCame = true;
        this.dropLiveIn(TURN_END_EPHEMERAL_GRACE_MS);
      }
    }
  }

  /** Drops what is live of the replies that are over, in `ms`; null: never. */
  private dropLiveIn(ms: number | null): void {
    if (this.turnTimer !== null) this.deps.clearTimeout(this.turnTimer);
    this.turnTimer = null;
    if (ms === null) return;
    this.turnTimer = this.deps.setTimeout(() => {
      this.turnTimer = null;
      if (this.inTurn) this.timeline.dropLeft();
      else this.timeline.endTurn();
      this.render();
    }, ms);
  }

  private render(): void {
    if (this.renderQueued) return;
    this.renderQueued = true;
    this.deps.schedule(() => {
      this.renderQueued = false;
      if (this.stopped) return;
      const live = this.timeline.getLive();
      const { phase, error, older } = this.store.get();
      const blocks = buildChat(this.timeline.items(), live, this.store.get().blocks);
      const came = phase === "failed" && this.timeline.size > 0;
      const ready = came || (this.readyAtRender && phase === "loading");
      this.readyAtRender = false;
      this.store.set({
        blocks,
        activity: live.last,
        terminalLines: live.terminalLines,
        phase: ready ? "ready" : phase,
        // The socket has brought what the first request did not: from the first message on, or as far back as the hub has it.
        ...(came ? { error: error === this.failed.messages ? null : error, older: this.timeline.oldestSeq <= 1 ? ("start" as const) : older } : {}),
      });
    });
  }
}
