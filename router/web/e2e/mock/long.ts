import { later } from "./clock.ts";
import type { State } from "./state.ts";
import { devicesOf, sessionOf, Story } from "./story.ts";

// A session that has gone on for days, and a reply that is written while you watch. No Node here.

/** The session `POST /__mock/long` adds. */
export const S_STEPS = "b2d1e4f3-2c8f-4d66-8b21-7a3c9e5f1d02";

const CODE = `export function total(lines: Line[]): number {
  // One pass, no copies.
  return lines.reduce((sum, l) => sum + l.price * l.count, 0);
}`;

/** A picture of the seeded files, by the hash of its blob: a picture in a session is one, too. */
function pictures(st: State): string[] {
  const out: string[] = [];
  for (const ns of st.ns.values()) {
    for (const { entry } of ns.files.values()) if (entry.path.endsWith(".png") && entry.chunks?.length === 1) out.push(entry.chunks[0]!.sha256);
  }
  return out;
}

/** Turns with text, code, steps, diffs and pictures, until there are `count` records. The last turn has ended. */
export function longSession(st: State, count: number): string {
  const { server } = devicesOf(st);
  const spaceId = st.status.spaces[0]!.spaceId;
  const images = pictures(st);
  const story = new Story(S_STEPS, server, spaceId, Date.now() - count * 5000);
  // A turn is about 14 records: the last one is cut short by the count, never in the middle of a tool call.
  for (let n = 1; story.events.length + 16 < count; n++) {
    const file = `shop/src/part-${n}.ts`;
    story.ask(`Part ${n}: go through ${file} and make it simpler.`, n % 9 === 0 ? images.slice(0, 1) : []);
    if (n % 3 === 0) story.think(`Part ${n} looks like the one before it, so the same change fits.`);
    story.say(`I'll read part ${n} and its test first.`);
    story.did({ title: `Read ${file}`, kind: "read", files: [file], output: CODE });
    story.did({ title: `Read shop/test/part-${n}.test.ts`, kind: "read", files: [`shop/test/part-${n}.test.ts`], output: `it("adds up part ${n}", () => {});` });
    story.did({ title: `Edit ${file}`, kind: "edit", files: [file], diff: { path: file, oldText: "let sum = 0;\nfor (const l of lines) sum += l.price * l.count;\nreturn sum;\n", newText: `${CODE}\n` } });
    story.did({ title: `npm test -- part-${n}`, kind: "execute", input: { command: `npm test -- part-${n}`, description: `Test part ${n}` }, output: `1 passed (part ${n})`, ...(n % 7 === 0 ? { failed: true } : {}) });
    if (n % 5 === 0 && images.length > 0) story.did({ title: `Draw the chart of part ${n}`, kind: "other", image: images[n % images.length]! });
    story.say(`Part ${n} is one function now:\n\n\`\`\`ts\n${CODE}\n\`\`\`\n\n| Part ${n} | Lines |\n|---|---|\n| before | ${20 + (n % 30)} |\n| after | 4 |`);
    story.end();
  }
  while (story.events.length < count) story.say(`Note ${story.events.length + 1}: nothing else to change here.`);
  const s = sessionOf(story, "Go through every part of the shop", "shop", { lastActivityAt: story.at, updatedAt: story.at });
  st.sessions.set(s.sessionId, s);
  st.events.set(s.sessionId, story.events);
  return s.sessionId;
}

export interface Reply {
  /** Appends a record to the session and sends it. */
  emit(type: string, eventKey: string, data: Record<string, unknown>): void;
  /** Sends pieces that no record holds yet. */
  live(events: unknown[]): void;
  /** Changes fields of the session. */
  change(patch: Record<string, unknown>): void;
}

const PIECE = 24;

/**
 * A reply in live pieces, then its record, then the end of the turn: what a page gets while an agent writes. A session
 * at rest gets a turn for it first. `everyMs` is the time between two pieces.
 */
export function streamReply(st: State, sessionId: string, text: string, to: Reply, everyMs = 40): void {
  const s = st.sessions.get(sessionId);
  if (!s) return;
  const id = `${sessionId.slice(0, 8)}${(st.events.get(sessionId) ?? []).length}`;
  const messageId = `msg_live${id}`;
  const turnId = s.currentTurn?.turnId ?? `trn_live${id}`;
  if (!s.currentTurn) {
    const promptId = `prm_live${id}`;
    to.change({ state: "running", currentTurn: { turnId, startedAt: Date.now(), promptId }, lastActivityAt: Date.now() });
    to.emit("turn.started", `turn:${turnId}:start`, { turnId, promptId, source: "viewer", prompt: [{ type: "text", text: "Go on." }] });
  }
  let from = 0;
  let n = 0;
  const step = () => {
    if (st.sessions.get(sessionId)?.currentTurn?.turnId !== turnId) return;
    if (from < text.length) {
      n += 1;
      to.live([{ n, ts: Date.now(), update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: text.slice(from, from + PIECE) }, messageId } }]);
      from += PIECE;
      return later(everyMs, step);
    }
    to.emit("acp.update", `msg:${messageId}:0`, { update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text }, messageId }, source: "transcript", promptId: null, recordUuid: null, truncated: null });
    to.emit("turn.ended", `turn:${turnId}:end`, { turnId, stopReason: "end_turn", error: null });
    to.change({ state: "idle", currentTurn: null, lastActivityAt: Date.now() });
  };
  later(everyMs, step);
}
