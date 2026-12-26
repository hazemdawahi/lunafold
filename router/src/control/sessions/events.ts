// Canonical session events (stream.md §8–§9): idempotent insert, retraction, replay pages, retention.
import {
  CANONICAL_SESSION_UPDATES,
  DEFAULTS,
  EVENT_TYPES,
  type CanonicalEvent,
  type CanonicalEventInput,
} from "../../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { DAY_MS } from "../../lib/clock.ts";
import { addHashes, BLOB_URI, canonicalJson, CHUNK_SHA, isRecord } from "../../lib/json.ts";
import type { Db } from "../db.ts";
import type { SessionRec } from "./model.ts";

const KEY = /^[a-z]+:[^\s]{1,250}$/;
const HEX64 = /^[0-9a-f]{64}$/;
const TYPES = new Set<string>(EVENT_TYPES);
const CANONICAL_UPDATES = new Set<string>(CANONICAL_SESSION_UPDATES);
const ENDS_INPUT = new Set<string>(["permission.resolved", "elicitation.resolved"]);

/** Validates one CanonicalEventInput; throws `invalid_message`-style FilesErrors (`too_large` over the payload cap). */
export function parseEventInput(v: unknown): CanonicalEventInput {
  if (!isRecord(v)) throw new FilesError("invalid_request", "event must be an object", { field: "events", reason: "type" });
  const key = v["eventKey"];
  if (typeof key !== "string" || key.length > 256 || !KEY.test(key)) throw new FilesError("invalid_request", "bad eventKey", { field: "eventKey", reason: "format" });
  if (typeof v["type"] !== "string" || !TYPES.has(v["type"])) throw new FilesError("invalid_request", "unknown event type", { field: "type", reason: "enum" });
  if (!Number.isSafeInteger(v["ts"])) throw new FilesError("invalid_request", "bad ts", { field: "ts", reason: "integer" });
  if (typeof v["contentHash"] !== "string" || !HEX64.test(v["contentHash"])) throw new FilesError("invalid_request", "bad contentHash", { field: "contentHash", reason: "format" });
  const data = v["data"];
  if (!isRecord(data)) throw new FilesError("invalid_request", "data must be an object", { field: "data", reason: "type" });
  if (JSON.stringify(data).length > DEFAULTS.eventPayloadMaxBytes) {
    throw new FilesError("too_large", "event data is over eventPayloadMaxBytes", { limitName: "eventPayloadMaxBytes", limit: DEFAULTS.eventPayloadMaxBytes });
  }
  if (v["type"] === "acp.update") {
    const u = data["update"];
    if (!isRecord(u) || typeof u["sessionUpdate"] !== "string" || !CANONICAL_UPDATES.has(u["sessionUpdate"])) {
      throw new FilesError("invalid_request", "update variant not allowed in canonical events", { field: "data.update", reason: "enum" });
    }
  }
  return { eventKey: key, type: v["type"], ts: v["ts"] as number, contentHash: v["contentHash"], data } as unknown as CanonicalEventInput;
}

/**
 * Only the device that delivered a prompt can set `promptId` on its transcript copy (IM-20). A later holder re-sending
 * that record (its reconcile after a handoff) leaves it null; replacing the event would unlink the prompt, and the page
 * would show it twice.
 */
function dropsOnlyPromptId(storedEvent: string, input: CanonicalEventInput): boolean {
  if (input.type !== "acp.update" || !isRecord(input.data) || input.data["promptId"] != null) return false;
  const stored = (JSON.parse(storedEvent) as { data?: unknown }).data;
  if (!isRecord(stored) || typeof stored["promptId"] !== "string") return false;
  return canonicalJson({ ...stored, promptId: null }) === canonicalJson({ ...input.data, promptId: null });
}

/**
 * The events of all sessions. A lookup by key names its index (`INDEXED BY ev_key`): SQLite else takes the primary key
 * `(sid, seq)` for the newest one, and reads the whole session when the key is new, as most are.
 */
export class Events {
  constructor(private readonly db: Db) {}

  /**
   * stream.md §8.5: a non-retracted latest event with the same key and hash, or the same content but for a null
   * promptId where the latest has one, is a duplicate (its seq is returned); anything else is appended with the next seq.
   * So is a device's end of a question that has one: only the router writes an end again (D-607).
   */
  insert(s: SessionRec, input: CanonicalEventInput, deviceId: string, epoch: number, at: number): { seq: number; event: CanonicalEvent | null } {
    const latest = this.db.one<{ seq: number; hash: string; retracted: number; data: string }>(
      "SELECT seq, hash, retracted, data FROM ev INDEXED BY ev_key WHERE sid = ? AND key = ? ORDER BY seq DESC LIMIT 1",
      s.sessionId,
      input.eventKey,
    );
    if (latest !== null && latest.retracted === 0 && (latest.hash === input.contentHash || (deviceId !== "router" && ENDS_INPUT.has(input.type)) || dropsOnlyPromptId(latest.data, input))) {
      return { seq: latest.seq, event: null };
    }
    const seq = s.lastSeq + 1;
    const event = { ...input, seq, deviceId, epoch } as CanonicalEvent;
    const json = JSON.stringify(event);
    this.db.run(
      "INSERT INTO ev (sid, seq, key, hash, retracted, bytes, at, data) VALUES (?, ?, ?, ?, 0, ?, ?, ?)",
      s.sessionId,
      seq,
      input.eventKey,
      input.contentHash,
      json.length,
      at,
      json,
    );
    s.lastSeq = seq;
    s.eventBytes += json.length;
    if (s.oldestSeq < 1) s.oldestSeq = 1;
    if (input.type === "retract") {
      const keys = (input.data as { eventKeys?: unknown }).eventKeys;
      if (Array.isArray(keys)) {
        for (const k of keys.slice(0, 1000)) {
          if (typeof k === "string") this.db.run("UPDATE ev INDEXED BY ev_key SET retracted = 1 WHERE sid = ? AND key = ? AND seq < ?", s.sessionId, k, seq);
        }
      }
    }
    return { seq, event };
  }

  private rows(q: string, ...args: (string | number)[]): CanonicalEvent[] {
    return this.db.all<{ data: string }>(q, ...args).map((r) => JSON.parse(r.data) as CanonicalEvent);
  }

  /** The newest event under `key` that was not taken back. */
  latest(sid: string, key: string): CanonicalEvent | null {
    return this.rows("SELECT data FROM ev INDEXED BY ev_key WHERE sid = ? AND key = ? AND retracted = 0 ORDER BY seq DESC LIMIT 1", sid, key)[0] ?? null;
  }

  /** The conversation has the owner's message `promptId`: its copy came from there. */
  hasMessage(sid: string, promptId: string): boolean {
    return this.names(sid, "acp.update", promptId);
  }

  /** The agent had the message `promptId`. A reply that only waited for its project names it as `waits` (D-789). */
  hadReply(sid: string, promptId: string): boolean {
    return this.names(sid, "turn.started", promptId);
  }

  private names(sid: string, type: string, promptId: string): boolean {
    return this.db.one("SELECT 1 AS x FROM ev WHERE sid = ? AND retracted = 0 AND data LIKE ? AND instr(data, ?) > 0 LIMIT 1", sid, `%"type":"${type}"%`, `"promptId":"${promptId}"`) !== null;
  }

  /** The reply that began last, by its turn. */
  lastTurn(sid: string): string | null {
    const start = this.rows(`SELECT data FROM ev WHERE sid = ? AND retracted = 0 AND instr(data, '"type":"turn.started"') > 0 ORDER BY seq DESC LIMIT 1`, sid)[0];
    return start?.type === "turn.started" ? start.data.turnId : null;
  }

  /** When the newest event under `key` that was not taken back came, by this router's clock; 0 without one. */
  cameAt(sid: string, key: string): number {
    return this.db.one<{ at: number }>("SELECT at FROM ev INDEXED BY ev_key WHERE sid = ? AND key = ? AND retracted = 0 ORDER BY seq DESC LIMIT 1", sid, key)?.at ?? 0;
  }

  /** HTTP history pages (files-api.md §10.4). */
  page(s: SessionRec, afterSeq: number | undefined, beforeSeq: number | undefined, limit: number) {
    const oldest = s.oldestSeq;
    if (afterSeq !== undefined && afterSeq + 1 < oldest && afterSeq < s.lastSeq) throw purged(oldest);
    if (beforeSeq !== undefined && beforeSeq <= oldest && oldest > 1) throw purged(oldest);
    let events: CanonicalEvent[];
    if (afterSeq !== undefined) events = this.rows("SELECT data FROM ev WHERE sid = ? AND seq > ? ORDER BY seq LIMIT ?", s.sessionId, afterSeq, limit);
    else {
      const before = beforeSeq ?? Number.MAX_SAFE_INTEGER;
      events = this.rows("SELECT data FROM ev WHERE sid = ? AND seq < ? ORDER BY seq DESC LIMIT ?", s.sessionId, before, limit).reverse();
    }
    events = capBytes(events, DEFAULTS.replayPageMaxBytes, afterSeq === undefined);
    const firstSeq = events[0]?.seq ?? 0;
    const lastSeq = events[events.length - 1]?.seq ?? 0;
    return {
      events,
      firstSeq,
      lastSeq,
      hasMoreBefore: events.length > 0 ? firstSeq > oldest : afterSeq !== undefined && s.lastSeq >= oldest && Math.min(afterSeq, s.lastSeq) >= oldest,
      hasMoreAfter: events.length > 0 ? lastSeq < s.lastSeq : afterSeq !== undefined && afterSeq < s.lastSeq,
    };
  }

  /** Events with seq > sinceSeq in pages for WS replay (stream.md §6 session.subscribe). */
  since(s: SessionRec, sinceSeq: number, limit: number): CanonicalEvent[] {
    return capBytes(this.rows("SELECT data FROM ev WHERE sid = ? AND seq > ? ORDER BY seq LIMIT ?", s.sessionId, sinceSeq, limit), DEFAULTS.replayPageMaxBytes, false);
  }

  keys(sid: string, prefix: string, cursor: string | null, limit: number) {
    const rows = this.db.all<{ key: string; seq: number; hash: string; retracted: number }>(
      "SELECT key, max(seq) AS seq, hash, retracted FROM ev WHERE sid = ? AND key >= ? AND key > ? GROUP BY key ORDER BY key LIMIT ?",
      sid,
      prefix,
      cursor ?? "",
      limit + 1,
    );
    const filtered = rows.filter((r) => r.key.startsWith(prefix));
    const page = filtered.slice(0, limit);
    return {
      keys: page.map((r) => ({ eventKey: r.key, seq: r.seq, contentHash: r.hash, retracted: r.retracted === 1 })),
      nextCursor: filtered.length > limit ? page[page.length - 1]!.key : null,
    };
  }

  /** push.md §1: the newest agent message since the reply `turnId` began (null: none is in), and whether a schedule began it. */
  endOfReply(sid: string, turnId: string): { text: string | null; scheduled: boolean } {
    const start = this.rows("SELECT data FROM ev INDEXED BY ev_key WHERE sid = ? AND key = ? ORDER BY seq DESC LIMIT 1", sid, `turn:${turnId}:start`)[0];
    const message = this.rows(
      `SELECT data FROM ev WHERE sid = ? AND seq > ? AND retracted = 0 AND instr(data, '"sessionUpdate":"agent_message_chunk"') > 0 ORDER BY seq DESC LIMIT 1`,
      sid,
      start?.seq ?? 0,
    )[0];
    const u = message?.type === "acp.update" ? message.data.update : undefined;
    const content = u?.sessionUpdate === "agent_message_chunk" ? u.content : undefined;
    const text = isRecord(content) && typeof content["text"] === "string" ? content["text"] : null;
    return { text, scheduled: start?.type === "turn.started" && start.data.scheduled === true };
  }

  referencesBlob(sid: string, sha256: string): boolean {
    return this.db.one("SELECT 1 AS x FROM ev WHERE sid = ? AND instr(data, ?) > 0 LIMIT 1", sid, sha256) !== null;
  }

  /** sessionEventRetentionDays after the last activity of its conversation, and sessionEventsMaxBytes per session (oldest first). */
  retain(s: SessionRec, at: number, lastActivityAt = s.lastActivityAt): boolean {
    let changed = false;
    // Once: every alarm asks for every session, and each yes writes a row.
    if (s.eventBytes > 0 && at - lastActivityAt > DEFAULTS.sessionEventRetentionDays * DAY_MS) {
      this.db.run("DELETE FROM ev WHERE sid = ?", s.sessionId);
      s.oldestSeq = s.lastSeq + 1;
      s.eventBytes = 0;
      return true;
    }
    while (s.eventBytes > DEFAULTS.sessionEventsMaxBytes) {
      const rows = this.db.all<{ seq: number; bytes: number }>("SELECT seq, bytes FROM ev WHERE sid = ? ORDER BY seq LIMIT 500", s.sessionId);
      if (rows.length === 0) break;
      let cut = 0;
      let freed = 0;
      for (const r of rows) {
        cut = r.seq;
        freed += r.bytes;
        if (s.eventBytes - freed <= DEFAULTS.sessionEventsMaxBytes) break;
      }
      this.db.run("DELETE FROM ev WHERE sid = ? AND seq <= ?", s.sessionId, cut);
      s.eventBytes -= freed;
      s.oldestSeq = cut + 1;
      changed = true;
    }
    return changed;
  }

  deleteSession(sid: string): void {
    this.db.run("DELETE FROM ev WHERE sid = ?", sid);
  }

  /** Blob hashes referenced by retained events (`truncated.ref` and `lunafold-blob:` URIs), for GC. */
  blobRefs(into: Set<string>): void {
    for (const r of this.db.each<{ data: string }>("SELECT data FROM ev WHERE instr(data, 'lunafold-blob:') > 0 OR instr(data, '\"truncated\":{') > 0")) {
      addHashes(into, r.data, BLOB_URI);
      addHashes(into, r.data, CHUNK_SHA);
    }
  }
}

function purged(oldestSeq: number): FilesError {
  return new FilesError("events_purged", "those events were purged", { oldestSeq });
}

function capBytes(events: CanonicalEvent[], maxBytes: number, keepNewest: boolean): CanonicalEvent[] {
  let total = 0;
  const out: CanonicalEvent[] = [];
  const ordered = keepNewest ? [...events].reverse() : events;
  for (const e of ordered) {
    const n = JSON.stringify(e).length;
    if (out.length > 0 && total + n > maxBytes) break;
    out.push(e);
    total += n;
  }
  return keepNewest ? out.reverse() : out;
}
