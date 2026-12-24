// Invariants the network scenarios check after recovery: events once and in order, turns that never overlap (one
// runner), prompts run once, the phone's view equal to the router's log and to the transcript.
import { expect } from "vitest";
import type { CanonicalEvent } from "../../src/phone.ts";
import { eventRecords, messageCopies, renderMap, transcriptRecords, unmatchedViewerPrompts } from "../../src/scenario.ts";
import type { Viewer } from "../../src/viewer.ts";

export interface TurnSpan {
  turnId: string;
  deviceId: string | null;
  source: unknown;
  promptId: unknown;
  startSeq: number;
  endSeq: number | null;
  stopReason: unknown;
  endedBy: string | null;
}

/** The router's seqs are 1, 2, 3, … with no gap and no repeat. */
export function expectContiguousSeqs(events: CanonicalEvent[]): void {
  const seqs = events.map((e) => e.seq);
  expect(seqs, "router seqs").toEqual(seqs.map((_, i) => i + 1));
}

/**
 * The router stored no event twice (stream.md §8.5 rule 1): an insert whose key's latest event, not retracted, has the
 * same `contentHash` is a duplicate and gets no seq, so an event a device re-sends after a reconnect shows up once.
 */
export function expectNoDuplicateInserts(events: CanonicalEvent[]): void {
  const latest = new Map<string, unknown>();
  const dupes: string[] = [];
  for (const e of events) {
    if (e.type === "retract") {
      for (const k of (e.data.eventKeys as string[] | undefined) ?? []) latest.delete(k);
      continue;
    }
    if (latest.has(e.eventKey) && latest.get(e.eventKey) === e.contentHash) dupes.push(`${e.eventKey} (${e.type}, seq ${e.seq})`);
    latest.set(e.eventKey, e.contentHash);
  }
  expect(dupes, "events stored twice under one eventKey and contentHash").toEqual([]);
}

/**
 * One runner: in seq order, every `turn.started` is followed by its own `turn.ended` before the next `turn.started`
 * (stream.md §8.5 `currentTurn`; the router ends a cut turn with `lease_lost` or `handoff` before another holder
 * starts one). Returns the turns.
 */
export function turnSpans(events: CanonicalEvent[]): TurnSpan[] {
  const spans: TurnSpan[] = [];
  let open: TurnSpan | null = null;
  for (const e of events) {
    if (e.type === "turn.started") {
      if (open !== null) {
        throw new Error(`turn ${String(e.data.turnId)} (device ${String(e.deviceId)}, seq ${e.seq}) started while turn ${open.turnId} (device ${String(open.deviceId)}, seq ${open.startSeq}) had not ended`);
      }
      open = { turnId: String(e.data.turnId), deviceId: e.deviceId ?? null, source: e.data.source, promptId: e.data.promptId, startSeq: e.seq, endSeq: null, stopReason: null, endedBy: null };
      spans.push(open);
    } else if (e.type === "turn.ended") {
      if (open === null || open.turnId !== e.data.turnId) {
        // A late `turn.ended` of a turn that already ended (a duplicate) is a bug too.
        throw new Error(`turn.ended for ${String(e.data.turnId)} at seq ${e.seq} does not end the open turn ${open?.turnId ?? "(none)"}`);
      }
      open.endSeq = e.seq;
      open.stopReason = e.data.stopReason;
      open.endedBy = e.deviceId ?? null;
      open = null;
    }
  }
  return spans;
}

/**
 * Each viewer prompt ran once, by what the agent did: its conversation has the message once. A reply to it starts again
 * only where a move, a sleep or a crash cut the one before, and says so (`source: continuation`, D-604).
 */
export function expectPromptsRanOnce(events: CanonicalEvent[], promptIds: string[]): void {
  const rendered = renderMap(events);
  for (const id of promptIds) {
    expect(messageCopies(rendered, id).length, `copies of the message ${id} in the conversation`).toBe(1);
    const starts = events.filter((e) => e.type === "turn.started" && e.data.promptId === id);
    expect(starts[0]?.data.source, `the first reply to ${id}`).toBe("viewer");
    for (const [i, again] of starts.slice(1).entries()) {
      const cut = events.find((e) => e.type === "turn.ended" && e.data.turnId === starts[i]?.data.turnId && e.seq < again.seq);
      expect([again.data.source, String(cut?.data.stopReason)], `reply ${i + 2} to ${id} goes on with one that was cut`).toEqual(["continuation", expect.stringMatching(/^(handoff|lease_lost)$/)]);
    }
  }
}

/** Seqs of the session's events in the order this viewer received them, across all its connections. */
export function deliveredSeqs(v: Viewer, sessionId: string): number[] {
  const out: number[] = [];
  for (const f of v.frames) {
    if (f.type !== "session.events" || f.sessionId !== sessionId || !Array.isArray(f.events)) continue;
    for (const e of f.events as { seq?: unknown }[]) if (typeof e.seq === "number") out.push(e.seq);
  }
  return out;
}

/**
 * The phone's view: the viewer got every event the router holds, each once, in seq order (also across reconnects),
 * and what it renders shows each viewer prompt once.
 */
export function expectViewerSawLogOnce(v: Viewer, sessionId: string, routerEvents: CanonicalEvent[]): void {
  const seqs = deliveredSeqs(v, sessionId);
  const dupes = seqs.filter((s, i) => seqs.indexOf(s) !== i);
  expect(dupes, "seqs the viewer received twice").toEqual([]);
  // The log can grow after routerEvents was read: what the viewer got since then has to go on in order, too.
  const last = routerEvents.at(-1)?.seq ?? 0;
  const later = seqs.filter((s) => s > last).map((_, i) => last + 1 + i);
  expect(seqs, "seqs the viewer received, in order").toEqual([...routerEvents.map((e) => e.seq), ...later]);
  const got = (v.sessionEvents(sessionId) as CanonicalEvent[]).filter((e) => e.seq <= last);
  expect(got.map((e) => [e.seq, e.eventKey, e.contentHash]), "viewer events").toEqual(routerEvents.map((e) => [e.seq, e.eventKey, e.contentHash]));
  expect(unmatchedViewerPrompts(renderMap(got)), "viewer prompts shown twice or not at all").toEqual([]);
}

/** What the phone renders is the transcript: one event per record, in record order. */
export function expectRenderIsTranscript(events: CanonicalEvent[], transcriptPath: string): void {
  const seen = eventRecords(renderMap(events)).map((r) => r.uuid);
  const records = transcriptRecords(transcriptPath).map((r) => r.uuid);
  expect(seen, "rendered records vs the transcript").toEqual(records);
}
