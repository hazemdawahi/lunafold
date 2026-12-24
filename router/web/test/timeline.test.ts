import { describe, expect, it } from "vitest";
import agentMessage from "../../../contracts/examples/stream/CanonicalEvent.agent-message.json";
import elicRequested from "../../../contracts/examples/stream/CanonicalEvent.elicitation-requested.json";
import elicResolved from "../../../contracts/examples/stream/CanonicalEvent.elicitation-resolved.json";
import permRequested from "../../../contracts/examples/stream/CanonicalEvent.permission-requested.json";
import permResolved from "../../../contracts/examples/stream/CanonicalEvent.permission-resolved.json";
import retractEvent from "../../../contracts/examples/stream/CanonicalEvent.retract.json";
import toolCall from "../../../contracts/examples/stream/CanonicalEvent.tool-call.json";
import turnEndedEx from "../../../contracts/examples/stream/CanonicalEvent.turn-ended.json";
import turnStartedEx from "../../../contracts/examples/stream/CanonicalEvent.turn-started.json";
import ephemeralMsg from "../../../contracts/examples/stream/SessionEphemeralViewerMsg.json";
import type { CanonicalEvent, EphemeralEvent } from "../src/contract.ts";
import { buildChat, type ViewBlock } from "../src/state/chatView.ts";
import { Timeline } from "../src/state/timeline.ts";
import { acp, agentChunk, chunkEph, eph, ev, handoff, interruptNotice, turnEnded, turnStarted, userChunk } from "./helpers/events.ts";

const asEvent = (x: unknown) => x as CanonicalEvent;
const kinds = (blocks: ViewBlock[]) => blocks.map((b) => b.kind);

describe("Timeline (stream.md §8.5, §8.8)", () => {
  it("orders items by the first insert of each key and replaces same-key events in place", () => {
    const t = new Timeline();
    t.add([agentChunk(1, "m1", 0, "a"), agentChunk(2, "m2", 0, "b")]);
    t.add([{ ...agentChunk(3, "m1", 0, "a, edited") }]);
    const items = t.items();
    expect(items.map((i) => i.event.eventKey)).toEqual(["msg:m1:0", "msg:m2:0"]);
    expect(items[0]!.order).toBe(1);
    expect((items[0]!.event.data as unknown as { update: { content: { text: string } } }).update.content.text).toBe("a, edited");
  });

  it("is idempotent per seq and reports no change for duplicates", () => {
    const t = new Timeline();
    expect(t.add([agentChunk(1, "m1", 0, "a")]).changed).toBe(true);
    const v = t.version;
    expect(t.add([agentChunk(1, "m1", 0, "other")])).toEqual({ gap: false, changed: false });
    expect(t.version).toBe(v);
    expect(t.size).toBe(1);
  });

  it("drops events with invalid seqs", () => {
    const t = new Timeline();
    t.add([agentChunk(0, "m", 0, "x"), agentChunk(-3, "m", 1, "x"), { ...agentChunk(2, "m", 2, "x"), seq: 2.5 } as CanonicalEvent]);
    expect(t.size).toBe(0);
  });

  it("detects a gap after the contiguous tail and closes it when the missing seqs arrive", () => {
    const t = new Timeline();
    t.add([agentChunk(10, "m", 0, "a"), agentChunk(11, "m", 1, "b")]);
    expect(t.lastContiguous).toBe(11);
    const r = t.add([agentChunk(14, "m", 4, "e")]);
    expect(r.gap).toBe(true);
    expect(t.lastContiguous).toBe(11);
    const r2 = t.add([agentChunk(13, "m", 3, "d"), agentChunk(12, "m", 2, "c")]);
    expect(r2.gap).toBe(false);
    expect(t.lastContiguous).toBe(14);
    expect(t.newestSeq).toBe(14);
    expect(t.oldestSeq).toBe(10);
  });

  it("rebuilds in seq order when an older page arrives after newer events", () => {
    const t = new Timeline();
    t.add([agentChunk(20, "m2", 0, "new")]);
    t.add([agentChunk(5, "m1", 0, "old")]);
    expect(t.items().map((i) => i.event.seq)).toEqual([5, 20]);
    expect(t.oldestSeq).toBe(5);
  });

  it("retract removes the listed keys, also when the retract comes from a page", () => {
    const t = new Timeline();
    t.add([asEvent(agentMessage), asEvent(toolCall)]);
    t.add([asEvent(retractEvent)]);
    expect(t.items().map((i) => i.event.eventKey)).toEqual([toolCall.eventKey]);
    const t2 = new Timeline();
    t2.add([asEvent(retractEvent)]);
    t2.add([asEvent(agentMessage), asEvent(toolCall)]); // older seqs: rebuilt in order, retract still applies
    expect(t2.items().map((i) => i.event.eventKey)).toEqual([toolCall.eventKey]);
  });

  it("reset forgets everything", () => {
    const t = new Timeline();
    t.add([agentChunk(1, "m", 0, "a")]);
    t.addEphemeral([chunkEph(1, "x", "live")]);
    t.reset();
    expect(t.size).toBe(0);
    expect(t.lastContiguous).toBe(0);
    expect(t.getLive().texts).toEqual([]);
  });
});

describe("Timeline ephemeral (stream.md §8.6)", () => {
  it("appends live chunks per message and deduplicates replays by n, ts and variant", () => {
    const t = new Timeline();
    const events = ephemeralMsg.events as unknown as EphemeralEvent[];
    expect(t.addEphemeral(events)).toBe(true);
    expect(t.addEphemeral(events)).toBe(false);
    t.addEphemeral([chunkEph(2, "msg_01Hx3kP7vQwB2nR9tL5yZ8cD", " on every event")]);
    expect(t.getLive().texts).toEqual([{ messageId: "msg_01Hx3kP7vQwB2nR9tL5yZ8cD", variant: "agent_message_chunk", text: "The debounce timer resets on every event" }]);
  });

  it("a canonical event supersedes the live buffer of the same message and later chunks of it", () => {
    const t = new Timeline();
    t.addEphemeral(ephemeralMsg.events as unknown as EphemeralEvent[]);
    t.add([asEvent(agentMessage)]);
    expect(t.getLive().texts).toEqual([]);
    expect(t.addEphemeral([chunkEph(9, "msg_01Hx3kP7vQwB2nR9tL5yZ8cD", "late")])).toBe(false);
  });

  it("merges live tool updates and drops them once the canonical result exists", () => {
    const t = new Timeline();
    t.addEphemeral([eph(1, { sessionUpdate: "tool_call", toolCallId: "tc1", title: "Run", status: "pending" })]);
    t.addEphemeral([eph(2, { sessionUpdate: "tool_call_update", toolCallId: "tc1", status: "in_progress", title: null })]);
    expect(t.getLive().tools.get("tc1")).toMatchObject({ title: "Run", status: "in_progress" });
    t.add([acp(1, "tool:tc1:result", { sessionUpdate: "tool_call_update", toolCallId: "tc1", status: "completed" })]);
    expect(t.getLive().tools.has("tc1")).toBe(false);
    expect(t.addEphemeral([eph(3, { sessionUpdate: "tool_call_update", toolCallId: "tc1", status: "in_progress" })])).toBe(false);
  });

  it("remembers the newest live update until a canonical event takes its place (the working line reads it)", () => {
    const t = new Timeline();
    expect(t.getLive().last).toBeNull();
    t.addEphemeral([eph(1, { sessionUpdate: "agent_thought_chunk", content: { type: "text", text: "hm" }, messageId: "m1" })]);
    expect(t.getLive().last).toEqual({ kind: "thought" });
    t.addEphemeral([chunkEph(2, "m1", "Let me run it.")]);
    expect(t.getLive().last).toEqual({ kind: "message" });
    t.addEphemeral([eph(3, { sessionUpdate: "tool_call", toolCallId: "tc1", title: "Run", status: "pending" })]);
    expect(t.getLive().last).toEqual({ kind: "tool", toolCallId: "tc1" });
    // The canonical thought and message do not touch a newer tool call.
    t.add([agentChunk(1, "m1", 0, "hm", true), agentChunk(2, "m1", 1, "Let me run it.")]);
    expect(t.getLive().last).toEqual({ kind: "tool", toolCallId: "tc1" });
    // The canonical call (and later its result) takes the live tool's place.
    t.add([acp(3, "tool:tc1", { sessionUpdate: "tool_call", toolCallId: "tc1", title: "Run", status: "pending" })]);
    expect(t.getLive().last).toBeNull();
    // A message is superseded only when no live text of its kind is left.
    t.addEphemeral([chunkEph(4, "m2", "First"), chunkEph(5, "m3", "Second")]);
    t.add([agentChunk(4, "m2", 0, "First.")]);
    expect(t.getLive().last).toEqual({ kind: "message" });
    t.add([agentChunk(5, "m3", 0, "Second.")]);
    expect(t.getLive().last).toBeNull();
    t.addEphemeral([chunkEph(6, "m4", "x")]);
    t.clearLive();
    expect(t.getLive().last).toBeNull();
    // Updates that are no activity leave it alone.
    t.addEphemeral([eph(7, { sessionUpdate: "usage_update", used: 1, size: 2 }), eph(8, { sessionUpdate: "plan", entries: [] })]);
    expect(t.getLive().last).toBeNull();
  });

  it("ignores ephemeral events without a sessionUpdate or with non-text content", () => {
    const t = new Timeline();
    expect(t.addEphemeral([{ n: 1, ts: 1 } as unknown as EphemeralEvent, eph(2, { sessionUpdate: "agent_message_chunk", content: { type: "image" } })])).toBe(false);
    expect(t.addEphemeral([eph(3, { sessionUpdate: "available_commands_update" })])).toBe(false);
  });

  it("ignores live frames the router relayed before the newest turn.ended: their turn is over", () => {
    // The router replays its ring for an hour, also after the turn ended. A reply cut by Stop left a partial message
    // no transcript record ever took the place of: replayed after a reload it must not come back as live text.
    const t = new Timeline();
    t.add([turnStarted(1, "t1", "viewer", [{ type: "text", text: "go" }], "p1"), turnEnded(2, "t1", "cancelled")]);
    expect(t.addEphemeral([chunkEph(1, "m_cut", "Half a sen")], 1)).toBe(false);
    expect(t.getLive().texts).toEqual([]);
    // A frame of the next turn comes after its start, so after the end before it.
    t.add([turnStarted(3, "t2", "viewer", [{ type: "text", text: "again" }], "p2")]);
    expect(t.addEphemeral([chunkEph(2, "m_next", "Starting over")], 3)).toBe(true);
    expect(t.getLive().texts.map((x) => x.text)).toEqual(["Starting over"]);
    // A frame without the router's seq is taken as it comes.
    expect(t.addEphemeral([chunkEph(3, "m_next", ".")])).toBe(true);
  });

  it("shows a terminal's live lines as the message being written until its canonical message is in (D-145)", () => {
    const term = (n: number, messageId: string, text: string) => eph(n, { sessionUpdate: "terminal_message_chunk", messageId, content: { type: "text", text } });
    const end = (n: number, messageId: string, canonicalMessageId: string) => eph(n, { sessionUpdate: "terminal_message_end", messageId, canonicalMessageId });
    const t = new Timeline();
    t.add([turnStarted(1, "t1", "terminal", null)]);
    t.addEphemeral([term(1, "hook_1", "Reading the gateway.\n"), term(2, "hook_1", "The limiter is in.\n")]);
    expect(t.getLive().texts).toEqual([{ messageId: "hook_1", variant: "agent_message_chunk", text: "Reading the gateway.\nThe limiter is in.\n", terminal: true }]);
    expect(t.getLive()).toMatchObject({ last: { kind: "message" }, terminalLines: true });
    expect(buildChat(t.items(), t.getLive()).at(-1)).toMatchObject({ kind: "assistant", live: true });
    // The end names the transcript's message: from then on the buffer is that message's, and a late chunk is ignored.
    expect(t.addEphemeral([end(3, "hook_1", "msg_01T")])).toBe(true);
    expect(t.addEphemeral([term(4, "hook_1", "late")])).toBe(false);
    expect(t.getLive().texts).toEqual([{ messageId: "msg_01T", variant: "agent_message_chunk", text: "Reading the gateway.\nThe limiter is in.\n" }]);
    t.add([agentChunk(2, "msg_01T", 0, "Reading the gateway.\nThe limiter is in.")]);
    expect(t.getLive().texts).toEqual([]);
    expect(kinds(buildChat(t.items(), t.getLive()))).toEqual(["assistant"]);
    // An end whose canonical message is already in drops the live message at once.
    t.addEphemeral([term(5, "hook_2", "Tests pass.")]);
    t.add([agentChunk(3, "msg_02T", 0, "Tests pass.")]);
    expect(t.getLive().texts).toHaveLength(1);
    t.addEphemeral([end(6, "hook_2", "msg_02T")]);
    expect(t.getLive().texts).toEqual([]);
    expect(t.getLive().last).toBeNull();
    expect(t.getLive().terminalLines).toBe(true);
    t.clearLive();
    expect(t.getLive().terminalLines).toBe(false);
  });

  it("keeps the latest plan, usage and notice and clears them with clearLive", () => {
    const t = new Timeline();
    t.addEphemeral([eph(1, { sessionUpdate: "plan", entries: [] }), eph(2, { sessionUpdate: "usage_update", used: 5, size: 10 }), eph(3, { sessionUpdate: "notice", title: "n" })]);
    expect(t.getLive().plan).not.toBeNull();
    expect(t.getLive().usage).toMatchObject({ used: 5 });
    t.clearLive();
    expect(t.getLive()).toMatchObject({ plan: null, usage: null, notice: null });
    // After a clear the same frames count as new (the router replays its ring after every subscribe).
    expect(t.addEphemeral([eph(1, { sessionUpdate: "plan", entries: [] })])).toBe(true);
  });
});

describe("buildChat", () => {
  const chat = (events: CanonicalEvent[], live: Parameters<typeof buildChat>[1] = null) => {
    const t = new Timeline();
    t.add(events);
    return buildChat(t.items(), live);
  };

  it("renders the contract examples as one conversation", () => {
    const blocks = chat([
      asEvent(turnStartedEx),
      asEvent(agentMessage),
      asEvent(toolCall),
      asEvent(permRequested),
      asEvent(permResolved),
      asEvent(elicRequested),
      asEvent(elicResolved),
      asEvent(turnEndedEx),
    ]);
    expect(kinds(blocks)).toEqual(["user", "assistant", "tool", "permission", "elicitation", "turn_end"]);
    const perm = blocks[3] as Extract<ViewBlock, { kind: "permission" }>;
    expect(perm.resolved?.outcome).toEqual({ outcome: "selected", optionId: "allow_once" });
    const elic = blocks[4] as Extract<ViewBlock, { kind: "elicitation" }>;
    expect(elic.resolved?.response).toEqual({ action: "accept", content: { branch: "main" } });
    expect((blocks[0] as Extract<ViewBlock, { kind: "user" }>).source).toBe("viewer");
  });

  it("hides the transcript copy of a prompt the viewer sent (same promptId)", () => {
    const prompt = [{ type: "text", text: "hello" }];
    const blocks = chat([turnStarted(1, "t1", "viewer", prompt, "prm_1"), userChunk(2, "u1", "hello", "prm_1"), userChunk(3, "u2", "typed in terminal", null)]);
    expect(kinds(blocks)).toEqual(["user", "user"]);
    expect((blocks[1] as Extract<ViewBlock, { kind: "user" }>).blocks).toEqual([{ type: "text", text: "typed in terminal" }]);
  });

  it("hides the transcript copy of a continuation prompt (same text, once)", () => {
    const text = "Lunafold stopped your last turn before it ended, and now continues this session on your laptop.";
    const blocks = chat([turnStarted(1, "t1", "continuation", [{ type: "text", text }]), userChunk(2, "u1", text, null), userChunk(3, "u2", text, null)]);
    expect(kinds(blocks)).toEqual(["user", "user"]);
    expect((blocks[0] as Extract<ViewBlock, { kind: "user" }>).source).toBe("continuation");
    expect((blocks[1] as Extract<ViewBlock, { kind: "user" }>).source).toBe("transcript");
  });

  it("puts a record that comes late at the time at which the agent wrote it: before the end of its turn and before the next message", () => {
    const at = (e: CanonicalEvent, ts: number): CanonicalEvent => ({ ...e, ts });
    const t = new Timeline();
    t.add([
      at(turnStarted(1, "t1", "viewer", [{ type: "text", text: "one?" }], "p1"), 100),
      at(turnEnded(2, "t1", "cancelled"), 200),
      at(turnStarted(3, "t2", "viewer", [{ type: "text", text: "two?" }], "p2"), 201),
      at(ev(4, "perm:per_1", "permission.requested", { requestId: "per_1", toolCall: {}, options: [], source: "acp" }), 210),
      at(userChunk(5, "u1", "one?", "p1"), 101),
      at(agentChunk(6, "m1", 0, "One."), 150),
      at(acp(7, "tool:tc1", { sessionUpdate: "tool_call", toolCallId: "tc1", title: "Run" }), 160),
      at(userChunk(8, "u2", "two?", "p2"), 202),
      at(agentChunk(9, "m2", 0, "Two."), 220),
      at(acp(10, "tool:tc1:result", { sessionUpdate: "tool_call_update", toolCallId: "tc1", status: "completed" }), 170),
    ]);
    expect(buildChat(t.items(), null).map((b) => b.key)).toEqual(["turn:t1:start", "msg:m1:0", "tool:tc1", "turn:t1:end", "turn:t2:start", "perm:per_1", "msg:m2:0"]);
    // The clock of another machine says nothing: what the server recorded stays where it came.
    t.add([{ ...at(agentChunk(11, "m3", 0, "From a machine whose clock is behind."), 50), deviceId: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d" } as CanonicalEvent]);
    expect(buildChat(t.items(), null).at(-1)).toMatchObject({ key: "msg:m3:0" });
  });

  describe("a move that cuts a turn (handoff.md §2.1)", () => {
    const prompt = [{ type: "text", text: "write the notes, then sleep" }];
    const resume = "Lunafold stopped your last turn before it ended, and now continues this session on the cloud machine.";
    const keys = (blocks: ViewBlock[]) => blocks.map((b) => `${b.kind}:${b.kind === "turn_end" ? b.data.stopReason : b.key}`);

    it("ends the cut turn once after its last record, hides the cut's interrupt marker and marks the move once", () => {
      // The demo's order: turn.ended {handoff} right after the cancel (R2), the turn's records from the final flush (R4),
      // the router's handoff at the grant, then the continuation on the machine.
      const blocks = chat([
        turnStarted(1, "t1", "viewer", prompt, "p1"),
        userChunk(2, "u1", "write the notes, then sleep", "p1"),
        turnEnded(3, "t1", "handoff"),
        acp(4, "tool:tc1", { sessionUpdate: "tool_call", toolCallId: "tc1", title: "Write notes/a.md" }),
        acp(5, "tool:tc1:result", { sessionUpdate: "tool_call_update", toolCallId: "tc1", status: "completed" }),
        interruptNotice(6, "u2"),
        handoff(7, 5, "laptop", "cloud", true),
        turnStarted(8, "t2", "continuation", [{ type: "text", text: resume }]),
        userChunk(9, "u3", resume, null),
        agentChunk(10, "m1", 0, "Done."),
      ]);
      expect(keys(blocks)).toEqual(["user:turn:t1:start", "tool:tool:tc1", "turn_end:handoff", "handoff:handoff:5", "user:turn:t2:start", "assistant:msg:m1:0"]);
      expect((blocks[4] as Extract<ViewBlock, { kind: "user" }>).source).toBe("continuation");
    });

    it("hides the cut's interrupt marker also when it came before turn.ended", () => {
      const blocks = chat([turnStarted(1, "t1", "viewer", prompt, "p1"), interruptNotice(2, "u2"), turnEnded(3, "t1", "handoff"), handoff(4, 5, "laptop", "cloud", true)]);
      expect(keys(blocks)).toEqual(["user:turn:t1:start", "turn_end:handoff", "handoff:handoff:5"]);
    });

    it("keeps the end of the cut turn last while the move is under way", () => {
      const blocks = chat([turnStarted(1, "t1", "viewer", prompt, "p1"), turnEnded(2, "t1", "handoff"), acp(3, "tool:tc1", { sessionUpdate: "tool_call", toolCallId: "tc1", title: "Edit" }), interruptNotice(4, "u2")]);
      expect(keys(blocks)).toEqual(["user:turn:t1:start", "tool:tool:tc1", "turn_end:handoff"]);
    });

    it("still shows an interrupt by the owner, also one of an earlier turn that arrives inside the cut turn", () => {
      const blocks = chat([
        turnStarted(1, "t0", "viewer", prompt, "p0"),
        turnEnded(2, "t0", "cancelled"),
        turnStarted(3, "t1", "viewer", prompt, "p1"),
        interruptNotice(4, "u0"), // t0's, read late by the tailer
        turnEnded(5, "t1", "handoff"),
        interruptNotice(6, "u1"),
        handoff(7, 5, "laptop", "cloud", true),
      ]);
      expect(keys(blocks)).toEqual(["user:turn:t0:start", "turn_end:cancelled", "user:turn:t1:start", "notice:sys:u0", "turn_end:handoff", "handoff:handoff:5"]);
      expect(kinds(chat([turnStarted(1, "t0", "viewer", prompt, "p0"), interruptNotice(2, "u0"), turnEnded(3, "t0", "cancelled")]))).toEqual(["user", "notice", "turn_end"]);
    });

    it("reads as a change of the mode, not as a move or a failure, when the owner's pick cut the reply (modes.md §6.1)", () => {
      const call = (seq: number, id: string) => acp(seq, `tool:${id}`, { sessionUpdate: "tool_call", toolCallId: id, title: id });
      const result = (seq: number, id: string, status: string) => acp(seq, `tool:${id}:result`, { sessionUpdate: "tool_call_update", toolCallId: id, status });
      const mode = acp(12, "mode:m1", { sessionUpdate: "current_mode_update", currentModeId: "bypassPermissions" }, { source: "runner" });
      const cut = [
        turnStarted(1, "t1", "viewer", prompt, "p1"),
        call(2, "tests"),
        result(3, "tests", "failed"), // it did fail, and the agent went on
        agentChunk(4, "m1", 0, "I fix it."),
        call(5, "build"),
        call(6, "lint"),
        result(7, "lint", "failed"), // the question it waited for was cancelled; `build` has no result
        turnEnded(8, "t1", "handoff"),
        interruptNotice(9, "u1"),
      ];
      const stopped = (blocks: ViewBlock[]) => blocks.flatMap((b) => (b.kind === "tool" && b.stopped ? [b.toolCallId] : []));
      const goesOn = [turnStarted(11, "t2", "continuation", [{ type: "text", text: resume }])];
      const picked = chat([...cut, handoff(10, 5, "cloud", "cloud", true), ...goesOn, mode]);
      expect(keys(picked).slice(-3)).toEqual(["tool:tool:lint", "user:turn:t2:start", "info:mode:m1"]);
      expect(stopped(picked)).toEqual(["build", "lint"]);
      // Nor without that record, which the next lease takes back, and after a sleep: the same device goes on.
      expect(keys(chat([...cut, handoff(10, 5, "laptop", "laptop", true), ...goesOn])).slice(-2)).toEqual(["tool:tool:lint", "user:turn:t2:start"]);
      // A real move is one, also into another mode.
      expect(keys(chat([...cut, handoff(10, 5, "cloud", "laptop", true), ...goesOn, mode])).slice(-4)).toEqual(["turn_end:handoff", "handoff:handoff:5", "user:turn:t2:start", "info:mode:m1"]);
    });
  });

  it("shows nothing for a terminal turn start and a marker for a continuation", () => {
    expect(chat([turnStarted(1, "t1", "terminal", null)])).toEqual([]);
    expect(kinds(chat([turnStarted(1, "t1", "continuation", null)]))).toEqual(["turn_start"]);
  });

  it("joins chunks of one message in ordinal order and keeps thoughts apart", () => {
    const blocks = chat([agentChunk(1, "m", 1, "second"), agentChunk(2, "m", 0, "first"), agentChunk(3, "m", 2, "thinking", true)]);
    // seq 1 has ordinal 1 and arrives first; the block holds all parts sorted by ordinal
    const a = blocks[0] as Extract<ViewBlock, { kind: "assistant" }>;
    expect(blocks).toHaveLength(1);
    expect(a.parts.map((p) => [p.n, p.thought])).toEqual([
      [0, false],
      [1, false],
      [2, true],
    ]);
  });

  it("joins a tool call and its result into one block", () => {
    const blocks = chat([
      acp(1, "tool:tc1", { sessionUpdate: "tool_call", toolCallId: "tc1", title: "Edit" }),
      acp(2, "tool:tc1:result", { sessionUpdate: "tool_call_update", toolCallId: "tc1", status: "completed" }),
    ]);
    expect(blocks).toHaveLength(1);
    const tool = blocks[0] as Extract<ViewBlock, { kind: "tool" }>;
    expect(tool.call).toMatchObject({ title: "Edit" });
    expect(tool.result).toMatchObject({ status: "completed" });
  });

  it("marks truncated content and renders unknown types as nothing", () => {
    const blocks = chat([
      acp(1, "msg:m:0", { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "x" }, messageId: "m" }, { truncated: { originalBytes: 99, keptBytes: 1 } }),
      ev(2, "future:1", "future.type", { anything: true }),
      acp(3, "x:1", { sessionUpdate: "future_variant" }),
    ]);
    expect(kinds(blocks)).toEqual(["assistant"]);
    expect((blocks[0] as Extract<ViewBlock, { kind: "assistant" }>).truncated).toBe(true);
  });

  it("adds live text, tools and plan after the canonical blocks", () => {
    const t = new Timeline();
    t.add([acp(1, "tool:tc1", { sessionUpdate: "tool_call", toolCallId: "tc1", title: "Run" })]);
    t.addEphemeral([
      eph(1, { sessionUpdate: "tool_call_update", toolCallId: "tc1", status: "in_progress" }),
      eph(2, { sessionUpdate: "tool_call", toolCallId: "tc2", title: "Read" }),
      eph(3, { sessionUpdate: "plan", entries: [{ content: "step", status: "pending", priority: "high" }] }),
      chunkEph(4, "m9", "typing…"),
    ]);
    const blocks = buildChat(t.items(), t.getLive());
    expect(kinds(blocks)).toEqual(["tool", "tool", "plan", "assistant"]);
    expect((blocks[0] as Extract<ViewBlock, { kind: "tool" }>).live).toMatchObject({ status: "in_progress" });
    expect((blocks[2] as Extract<ViewBlock, { kind: "plan" }>).entries).toEqual([{ content: "step", status: "pending", priority: "high" }]);
    expect((blocks[3] as Extract<ViewBlock, { kind: "assistant" }>).live).toBe(true);
  });

  it("does not crash on malformed data", () => {
    const blocks = chat([
      acp(1, "msg:m:0", { sessionUpdate: "agent_message_chunk", content: "not a block", messageId: "m" }),
      acp(2, "plan:1", { sessionUpdate: "plan", entries: "nope" }),
      ev(3, "perm:x:resolved", "permission.resolved", { requestId: "unknown", outcome: { outcome: "cancelled" }, by: "router" }),
    ]);
    expect(kinds(blocks)).toEqual(["plan"]);
    expect((blocks[0] as Extract<ViewBlock, { kind: "plan" }>).entries).toEqual([]);
  });

  it("drops turn live state when told to (endTurn)", () => {
    const t = new Timeline();
    t.add([turnStarted(1, "t1", "viewer", [{ type: "text", text: "go" }], "p1"), turnEnded(2, "t1")]);
    t.addEphemeral([chunkEph(1, "m", "partial")]);
    t.endTurn();
    expect(kinds(buildChat(t.items(), t.getLive()))).toEqual(["user", "turn_end"]);
  });
});
