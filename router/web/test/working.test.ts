import { describe, expect, it } from "vitest";
import type { SessionSummary, TerminalAsk } from "../src/contract.ts";
import { buildChat, type ViewBlock } from "../src/state/chatView.ts";
import { Timeline } from "../src/state/timeline.ts";
import { asItRuns } from "../src/state/openSession.ts";
import { workingNow, workingText } from "../src/state/working.ts";
import { acp, agentChunk, chunkEph, eph, turnStarted } from "./helpers/events.ts";

// The working line: what the agent is doing now, from the session's state, the newest live
// update and the chat's blocks.

type S = Pick<SessionSummary, "state" | "kind" | "terminalAsk"> & Partial<Pick<SessionSummary, "moveAtTurnEnd" | "switchAtTurnEnd" | "pendingInputs">>;
const running: S = { state: "running", kind: "acp" };
const prompt = turnStarted(1, "trn_1", "viewer", [{ type: "text", text: "Fix the tests" }], "prm_1");

/** The working line of a session after these canonical and live events. */
function line(session: S | null, t: Timeline) {
  const live = t.getLive();
  return workingNow(asItRuns(session as SessionSummary | null), buildChat(t.items(), live), live.last);
}

function timeline(...events: Parameters<Timeline["add"]>[0]): Timeline {
  const t = new Timeline();
  t.add(events);
  return t;
}

describe("workingNow", () => {
  it("says nothing without a session or outside a turn: idle, paused, error and a move have their own banners", () => {
    const t = timeline(prompt);
    expect(line(null, t)).toBeNull();
    for (const state of ["idle", "paused", "error", "handoff"] as const) expect(line({ state, kind: "acp" }, t)).toBeNull();
  });

  it("goes on while a move waits for the reply to end, also with a question open", () => {
    const t = timeline(prompt);
    t.addEphemeral([eph(1, { sessionUpdate: "tool_call", toolCallId: "toolu_1", title: "go test ./...", status: "pending" })]);
    expect(line({ state: "handoff", kind: "acp", moveAtTurnEnd: "dev_1" }, t)).toEqual({ kind: "tool", title: "go test ./..." });
    expect(line({ state: "handoff", kind: "acp", switchAtTurnEnd: true, pendingInputs: 1 }, t)).toEqual({ kind: "waiting" });
    // The one that only its terminal answers, too.
    const terminalAsk = "question" as const;
    expect(line({ state: "handoff", kind: "tui", moveAtTurnEnd: "dev_1", terminalAsk }, timeline(prompt))).toEqual({ kind: "waiting_in_terminal" });
  });

  it("is thinking from the prompt until the first live update", () => {
    expect(line(running, timeline(prompt))).toEqual({ kind: "thinking" });
  });

  it("is writing while message chunks arrive and thinking while thought chunks do", () => {
    const t = timeline(prompt);
    t.addEphemeral([eph(1, { sessionUpdate: "agent_thought_chunk", content: { type: "text", text: "Let me look" }, messageId: "msg_1" })]);
    expect(line(running, t)).toEqual({ kind: "thinking" });
    t.addEphemeral([chunkEph(2, "msg_1", "I will")]);
    expect(line(running, t)).toEqual({ kind: "writing" });
    t.addEphemeral([chunkEph(3, "msg_1", " fix them.")]);
    expect(line(running, t)).toEqual({ kind: "writing" });
  });

  it("names the tool that runs, from its live call, and goes back to thinking once the tool is done", () => {
    const t = timeline(prompt);
    t.addEphemeral([chunkEph(1, "msg_1", "Running the tests.")]);
    t.addEphemeral([eph(2, { sessionUpdate: "tool_call", toolCallId: "toolu_1", title: "go test ./...", kind: "execute", status: "pending" })]);
    expect(line(running, t)).toEqual({ kind: "tool", title: "go test ./..." });
    // A later update of the call without a title keeps the title.
    t.addEphemeral([eph(3, { sessionUpdate: "tool_call_update", toolCallId: "toolu_1", status: "in_progress" })]);
    expect(line(running, t)).toEqual({ kind: "tool", title: "go test ./..." });
    t.addEphemeral([eph(4, { sessionUpdate: "tool_call_update", toolCallId: "toolu_1", status: "completed" })]);
    expect(line(running, t)).toEqual({ kind: "thinking" });
  });

  it("follows the newest live update when text and tools alternate", () => {
    const t = timeline(prompt);
    t.addEphemeral([eph(1, { sessionUpdate: "tool_call", toolCallId: "toolu_1", title: "Read main.go", status: "in_progress" })]);
    t.addEphemeral([chunkEph(2, "msg_2", "It reads")]);
    expect(line(running, t)).toEqual({ kind: "writing" });
    t.addEphemeral([eph(3, { sessionUpdate: "tool_call", toolCallId: "toolu_2", title: "Edit main.go", status: "in_progress" })]);
    expect(line(running, t)).toEqual({ kind: "tool", title: "Edit main.go" });
  });

  it("reads a running tool from the history when there are no live updates (a turn in a terminal)", () => {
    const t = timeline(prompt, acp(2, "tool:toolu_1", { sessionUpdate: "tool_call", toolCallId: "toolu_1", title: "Bash: make test", kind: "execute", status: "pending" }));
    const terminal: S = { state: "running", kind: "tui" };
    expect(line(terminal, t)).toEqual({ kind: "tool", title: "Bash: make test" });
    t.add([acp(3, "tool:toolu_1:result", { sessionUpdate: "tool_call_update", toolCallId: "toolu_1", status: "completed" })]);
    // Between tools a terminal sends nothing live: the line says why no text streams.
    expect(line(terminal, t)).toEqual({ kind: "terminal" });
    expect(line(running, t)).toEqual({ kind: "thinking" });
    t.add([agentChunk(4, "msg_1", 0, "All tests pass.")]);
    expect(line(terminal, t)).toEqual({ kind: "terminal" });
  });

  it("does not take an older unfinished tool for the current one once a newer message exists", () => {
    const t = timeline(prompt, acp(2, "tool:toolu_old", { sessionUpdate: "tool_call", toolCallId: "toolu_old", title: "Read a.go", status: "pending" }), agentChunk(3, "msg_1", 0, "Done reading."));
    expect(line(running, t)).toEqual({ kind: "thinking" });
  });

  it("waits for the owner while a permission or a question is open, whatever is live", () => {
    const t = timeline(prompt);
    t.addEphemeral([eph(1, { sessionUpdate: "tool_call", toolCallId: "toolu_1", title: "rm -rf build", status: "pending" })]);
    expect(line({ state: "awaiting_permission", kind: "acp" }, t)).toEqual({ kind: "waiting" });
  });

  it("says so when only the session's terminal takes the answer, whatever it asks (push.md §4)", () => {
    for (const terminalAsk of ["permission", "question", "plan", "brand_new"] as TerminalAsk[]) {
      expect(line({ state: "awaiting_permission", kind: "tui", terminalAsk }, timeline(prompt))).toEqual({ kind: "waiting_in_terminal" });
    }
  });

  it("goes back to thinking when the canonical message replaces the live text", () => {
    const t = timeline(prompt);
    t.addEphemeral([chunkEph(1, "msg_1", "All done")]);
    expect(line(running, t)).toEqual({ kind: "writing" });
    t.add([agentChunk(2, "msg_1", 0, "All done.")]);
    expect(t.getLive().last).toBeNull();
    expect(line(running, t)).toEqual({ kind: "thinking" });
  });

  it("in a terminal turn says each message shows when complete, until the terminal's live lines arrive", () => {
    const tui: S = { state: "running", kind: "tui" };
    const t = timeline(turnStarted(1, "trn_t", "terminal", null));
    const live = () => workingNow(tui, buildChat(t.items(), t.getLive()), t.getLive().last, t.getLive().terminalLines);
    expect(live()).toEqual({ kind: "terminal" });
    t.addEphemeral([eph(1, { sessionUpdate: "terminal_message_chunk", messageId: "hook_1", content: { type: "text", text: "Reading.\n" } })]);
    expect(live()).toEqual({ kind: "writing" });
    t.addEphemeral([eph(2, { sessionUpdate: "terminal_message_end", messageId: "hook_1", canonicalMessageId: "msg_1" })]);
    t.add([agentChunk(2, "msg_1", 0, "Reading.")]);
    // The message is complete; the next one will also show while it is written, so the line promises nothing else.
    expect(live()).toEqual({ kind: "terminal_live" });
    expect(workingText("terminal_live", "claude")).toBe("Claude is working in your terminal");
  });

  it("has words for every state, none of them a promise", () => {
    const kinds: Array<NonNullable<ReturnType<typeof workingNow>>["kind"]> = ["waiting", "waiting_in_terminal", "tool", "writing", "thinking", "terminal", "terminal_live"];
    for (const k of kinds) expect(workingText(k, "claude")).toMatch(/^Claude is /);
    // The one that works is the one that is named, and while the hub has not said which it is, nobody is.
    for (const k of kinds) expect(workingText(k, "codex")).toMatch(/^Codex is /);
    expect(workingText("writing", null)).toBe("The agent is writing");
  });

  it("uses a tool's title from the call, the live state or the result, newest first", () => {
    const tool = (over: Partial<Extract<ViewBlock, { kind: "tool" }>>): ViewBlock => ({ kind: "tool", key: "tool:t", ts: 1, toolCallId: "t", call: null, result: null, live: null, truncated: false, ...over });
    expect(workingNow(running, [tool({ call: { title: "Call" } })], null)).toEqual({ kind: "tool", title: "Call" });
    expect(workingNow(running, [tool({ call: { title: "Call" }, live: { title: "Live", status: "in_progress" } })], null)).toEqual({ kind: "tool", title: "Live" });
    expect(workingNow(running, [tool({ call: {} })], null)).toEqual({ kind: "tool", title: "Tool" });
    expect(workingNow(running, [tool({ call: { title: "Call" }, live: { status: "failed" } })], null)).toEqual({ kind: "thinking" });
  });
});
