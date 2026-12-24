import type { CanonicalEvent, EphemeralEvent } from "../contract.ts";

// The viewer's copy of one session's history (stream.md §8.5, §8.6, §8.8, §9).

export interface RenderItem {
  /** Seq of the first insert of this key (screen order). */
  order: number;
  /** Latest event with this key (a same-key event with another hash replaces the earlier one). */
  event: CanonicalEvent;
}

export interface LiveText {
  messageId: string;
  variant: "agent_message_chunk" | "agent_thought_chunk";
  text: string;
  /** A terminal's live message under the hook's id, until its end names the canonical message (stream.md §8.6). */
  terminal?: true;
}

/** What the newest live update was: text being written, a thought, or a tool call. */
export type LiveActivity = { kind: "message" | "thought" } | { kind: "tool"; toolCallId: string };

export interface LiveState {
  texts: LiveText[];
  tools: Map<string, Record<string, unknown>>;
  plan: Record<string, unknown> | null;
  usage: Record<string, unknown> | null;
  notice: Record<string, unknown> | null;
  /** The newest live text or tool update, for the working line; null once a canonical event took its place. */
  last: LiveActivity | null;
  /** A terminal sent live lines in this turn: its messages show while they are written. */
  terminalLines: boolean;
  /** When each live message (`msg:<id>`), tool call (`tool:<id>`) and plan (`plan`) was first seen, in that order. */
  since: Map<string, number>;
  /** By a canonical message's id, the id its live text had in a terminal: the message keeps its place on the page. */
  names: ReadonlyMap<string, string>;
}

export interface AddResult {
  /** A seq jump after the contiguous tail: re-send `session.subscribe` with `lastContiguous` (stream.md §8.8). */
  gap: boolean;
  changed: boolean;
}

/** Delay after `turn.ended` before all live (ephemeral) state of the turn is dropped (stream.md §8.6). */
export const TURN_END_EPHEMERAL_GRACE_MS = 2000;

export class Timeline {
  private bySeq = new Map<number, CanonicalEvent>();
  private keys = new Map<string, RenderItem>();
  private ordered: RenderItem[] | null = null;
  private maxSeq = 0;
  private minSeq = 0;
  /** Highest seq up to which the tail is gapless. */
  lastContiguous = 0;
  /** True when no older events exist (first page reached or purged). */
  reachedStart = false;
  version = 0;

  private names = new Map<string, string>();
  private live: LiveState = emptyLive(this.names);
  private seenEphemeral = new Set<string>();
  private canonicalMessages = new Set<string>();
  /** Hook ids of terminal messages that ended: a chunk that still comes is ignored. */
  private endedTerminal = new Set<string>();
  /** Seq of the newest `turn.ended`: a live frame sent before it belongs to a turn that is over. */
  private lastTurnEnd = 0;

  get size(): number {
    return this.bySeq.size;
  }
  get newestSeq(): number {
    return this.maxSeq;
  }
  get oldestSeq(): number {
    return this.minSeq;
  }

  reset(): void {
    this.bySeq.clear();
    this.keys.clear();
    this.canonicalMessages.clear();
    this.ordered = null;
    this.maxSeq = this.minSeq = this.lastContiguous = this.lastTurnEnd = 0;
    this.reachedStart = false;
    this.names.clear();
    this.clearLive();
    this.version++;
  }

  /** Adds canonical events from any source (HTTP page, replay page, live). Idempotent per seq. */
  add(events: CanonicalEvent[]): AddResult {
    const fresh = events.filter((e) => Number.isInteger(e.seq) && e.seq > 0 && !this.bySeq.has(e.seq)).sort((a, b) => a.seq - b.seq);
    if (fresh.length === 0) return { gap: false, changed: false };
    const wasEmpty = this.bySeq.size === 0;
    const appendOnly = fresh[0]!.seq > this.maxSeq;
    for (const e of fresh) this.bySeq.set(e.seq, e);
    if (wasEmpty) {
      this.minSeq = fresh[0]!.seq;
      this.lastContiguous = this.minSeq - 1;
    }
    this.minSeq = Math.min(this.minSeq || Infinity, fresh[0]!.seq);
    if (appendOnly) {
      for (const e of fresh) this.apply(e);
    } else {
      this.rebuild();
    }
    this.maxSeq = Math.max(this.maxSeq, fresh[fresh.length - 1]!.seq);
    while (this.bySeq.has(this.lastContiguous + 1)) this.lastContiguous++;
    for (const e of fresh) this.supersedeLive(e);
    this.ordered = null;
    this.version++;
    return { gap: this.maxSeq > this.lastContiguous, changed: true };
  }

  /** Render items in screen order (seq of the first insert of each key). */
  items(): RenderItem[] {
    if (!this.ordered) this.ordered = [...this.keys.values()].sort((a, b) => a.order - b.order);
    return this.ordered;
  }

  getLive(): LiveState {
    return this.live;
  }

  /** Clears live buffers; done at the ack of every (re)subscribe because the router then replays its ephemeral ring. */
  clearLive(): void {
    this.live = emptyLive(this.names);
    this.seenEphemeral.clear();
    this.endedTerminal.clear();
    this.version++;
  }

  /**
   * Adds one `session.ephemeral` frame. `afterSeq` is the router's newest seq when it relayed the frame: a frame from
   * before the newest `turn.ended` is of a turn that is over (the router replays its ring for an hour, also after the
   * turn), and its live state is gone (stream.md §8.6).
   */
  addEphemeral(events: EphemeralEvent[], afterSeq?: number): boolean {
    if (typeof afterSeq === "number" && afterSeq < this.lastTurnEnd) return false;
    let changed = false;
    for (const ev of events) {
      const u = ev.update as Record<string, unknown> & { sessionUpdate: string };
      if (!u || typeof u.sessionUpdate !== "string") continue;
      const dedupe = `${ev.n}:${ev.ts}:${u.sessionUpdate}`;
      if (this.seenEphemeral.has(dedupe)) continue;
      this.seenEphemeral.add(dedupe);
      changed = this.applyEphemeral(u) || changed;
    }
    if (changed) this.version++;
    return changed;
  }

  private seen(key: string): void {
    if (!this.live.since.has(key)) this.live.since.set(key, Date.now());
  }

  private applyEphemeral(u: Record<string, unknown> & { sessionUpdate: string }): boolean {
    switch (u.sessionUpdate) {
      case "agent_message_chunk":
      case "agent_thought_chunk": {
        const content = u.content as { type?: string; text?: unknown } | undefined;
        if (!content || content.type !== "text" || typeof content.text !== "string") return false;
        const messageId = typeof u.messageId === "string" ? u.messageId : "";
        const variant = u.sessionUpdate;
        if (messageId && this.hasCanonicalMessage(messageId, variant)) return false;
        const buf = this.live.texts.find((t) => t.messageId === messageId && t.variant === variant);
        if (buf) buf.text += content.text;
        else this.live.texts.push({ messageId, variant, text: content.text });
        this.seen(`msg:${messageId}`);
        this.live.last = { kind: variant === "agent_thought_chunk" ? "thought" : "message" };
        return true;
      }
      case "tool_call":
      case "tool_call_update": {
        const id = u.toolCallId;
        if (typeof id !== "string") return false;
        if (this.keys.has(`tool:${id}:result`)) return false;
        const prev = this.live.tools.get(id) ?? {};
        const merged: Record<string, unknown> = { ...prev };
        for (const [k, v] of Object.entries(u)) if (v !== undefined && v !== null) merged[k] = v;
        this.live.tools.set(id, merged);
        this.seen(`tool:${id}`);
        this.live.last = { kind: "tool", toolCallId: id };
        return true;
      }
      // A terminal's live lines under the hook's own message id (stream.md §8.6, D-145).
      case "terminal_message_chunk": {
        const content = u.content as { type?: string; text?: unknown } | undefined;
        const id = u.messageId;
        if (typeof id !== "string" || !content || content.type !== "text" || typeof content.text !== "string") return false;
        if (this.endedTerminal.has(id)) return false;
        const buf = this.live.texts.find((t) => t.terminal && t.messageId === id);
        if (buf) buf.text += content.text;
        else this.live.texts.push({ messageId: id, variant: "agent_message_chunk", text: content.text, terminal: true });
        this.seen(`msg:${id}`);
        this.live.last = { kind: "message" };
        this.live.terminalLines = true;
        return true;
      }
      // From its end on the live message counts as the canonical one's: that message drops it, at once when it is in.
      case "terminal_message_end": {
        const id = u.messageId;
        const canonical = u.canonicalMessageId;
        if (typeof id !== "string" || typeof canonical !== "string") return false;
        this.endedTerminal.add(id);
        const i = this.live.texts.findIndex((t) => t.terminal && t.messageId === id);
        if (i < 0) return false;
        const text = this.live.texts[i]!.text;
        this.names.set(canonical, id);
        if (this.hasCanonicalMessage(canonical, "agent_message_chunk")) {
          this.live.texts.splice(i, 1);
          if (this.live.last?.kind === "message" && !this.live.texts.some((t) => t.variant === "agent_message_chunk")) this.live.last = null;
        } else {
          this.live.texts[i] = { messageId: canonical, variant: "agent_message_chunk", text };
        }
        return true;
      }
      case "plan":
        this.live.plan = u;
        this.seen("plan");
        return true;
      case "usage_update":
        this.live.usage = u;
        return true;
      case "notice":
        this.live.notice = u;
        return true;
      default:
        return false; // shown through canonical events or the session snapshot
    }
  }

  private hasCanonicalMessage(messageId: string, variant: string): boolean {
    return this.canonicalMessages.has(`${variant}:${messageId}`);
  }

  /** Canonical events supersede live buffers (stream.md §8.6). */
  private supersedeLive(e: CanonicalEvent): void {
    if (e.type === "acp.update") {
      const up = e.data.update as Record<string, unknown>;
      const variant = up.sessionUpdate;
      if ((variant === "agent_message_chunk" || variant === "agent_thought_chunk") && typeof up.messageId === "string") {
        this.live.texts = this.live.texts.filter((t) => !(t.messageId === up.messageId && t.variant === variant));
        const kind = variant === "agent_thought_chunk" ? "thought" : "message";
        if (this.live.last?.kind === kind && !this.live.texts.some((t) => t.variant === variant)) this.live.last = null;
      }
      if (variant === "plan") this.live.plan = null;
    }
    const m = /^tool:(.+?)(:result)?$/.exec(e.eventKey);
    if (m) {
      this.live.tools.delete(m[1]!);
      if (this.live.last?.kind === "tool" && this.live.last.toolCallId === m[1]) this.live.last = null;
    }
  }

  /** Drops all live state of the turn (after `turn.ended` plus the grace period). */
  endTurn(): void {
    this.clearLive();
  }

  private apply(e: CanonicalEvent): void {
    if (e.type === "retract") {
      for (const k of e.data.eventKeys) this.keys.delete(k);
      return;
    }
    if (e.type === "turn.ended") this.lastTurnEnd = Math.max(this.lastTurnEnd, e.seq);
    if (e.type === "acp.update") {
      const up = e.data.update as Record<string, unknown>;
      if (typeof up.messageId === "string") this.canonicalMessages.add(`${String(up.sessionUpdate)}:${up.messageId}`);
    }
    const existing = this.keys.get(e.eventKey);
    if (existing) existing.event = e;
    else this.keys.set(e.eventKey, { order: e.seq, event: e });
  }

  private rebuild(): void {
    this.keys.clear();
    this.canonicalMessages.clear();
    const seqs = [...this.bySeq.keys()].sort((a, b) => a - b);
    for (const s of seqs) this.apply(this.bySeq.get(s)!);
  }
}

function emptyLive(names: ReadonlyMap<string, string>): LiveState {
  return { texts: [], tools: new Map(), plan: null, usage: null, notice: null, last: null, terminalLines: false, since: new Map(), names };
}
