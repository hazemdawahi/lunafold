import { describe, expect, it } from "vitest";
import type { CanonicalEvent } from "../src/contract.ts";
import { buildChat, type BlockOf, type ViewBlock } from "../src/state/chatView.ts";
import { passagesOf, type Passage, type Shown } from "../src/state/passages.ts";
import { stepOf, stepWords } from "../src/state/steps.ts";
import { Timeline } from "../src/state/timeline.ts";
import { acp, agentChunk, chunkEph, eph, ev, handoff, interruptNotice, turnEnded, turnStarted } from "./helpers/events.ts";

// A conversation as passages (src/state/passages.ts): what stands together, what is left out because another line says
// it, and that only what changed is a new object, so that the page draws only that.

const tool = (seq: number, id: string, kind: string, title: string, done = true): CanonicalEvent[] => [
  acp(seq, `tool:${id}`, { sessionUpdate: "tool_call", toolCallId: id, title, kind, status: "pending" }),
  ...(done ? [acp(seq + 1, `tool:${id}:result`, { sessionUpdate: "tool_call_update", toolCallId: id, status: "completed" })] : []),
];
const user = (seq: number, id: string, text = "Go on") => turnStarted(seq, id, "viewer", [{ type: "text", text }], `prm_${id}`);
const timeline = (...list: CanonicalEvent[]) => {
  const t = new Timeline();
  t.add(list);
  return t;
};
const passages = (t: Timeline, before?: { blocks: ViewBlock[]; passages: Passage[] }, options?: Parameters<typeof passagesOf>[2]) => {
  const blocks = buildChat(t.items(), t.getLive(), before?.blocks);
  return { blocks, passages: passagesOf(blocks, before?.passages, options) };
};
const shape = (list: Passage[]) => list.map((p) => p.items.map((x: Shown) => (x.kind === "steps" ? `${x.group}×${x.tools.length}` : x.kind)));

describe("passagesOf", () => {
  it("begins a passage with each message and folds runs of the same kind", () => {
    const { passages: list } = passages(
      timeline(user(1, "t1"), agentChunk(2, "m1", 0, "Looking."), ...tool(3, "a", "read", "Read a"), ...tool(5, "b", "search", "foo"), ...tool(7, "c", "edit", "Edit a"), ...tool(9, "d", "edit", "Edit b"), ...tool(11, "e", "execute", "npm test"), agentChunk(13, "m2", 0, "Done."), turnEnded(14, "t1")),
    );
    expect(shape(list)).toEqual([["user"], ["assistant", "look×2", "edit×2", "run×1"], ["assistant"]]);
    expect(list.map((p) => [p.key, p.whole])).toEqual([["turn:t1:start", true], ["msg:m1:0", true], ["msg:m2:0", true]]);
  });

  it("keeps a passage whole when its beginning is on the page before, and says so", () => {
    const t = timeline(...tool(20, "a", "read", "Read a"), agentChunk(22, "m2", 0, "Done."));
    const first = passages(t);
    expect(first.passages.map((p) => p.whole)).toEqual([false, true]);
    t.add([user(18, "t1"), agentChunk(19, "m1", 0, "Looking.")]);
    const all = passages(t, first);
    expect(shape(all.passages)).toEqual([["user"], ["assistant", "look×1"], ["assistant"]]);
    // The message after it is the very same one.
    expect(all.passages[2]).toBe(first.passages[1]);
  });

  it("leaves the row of a call out while its request asks, and puts it after the answer", () => {
    const ask = ev(4, "perm:p1", "permission.requested", { requestId: "p1", toolCall: { toolCallId: "a", title: "npm test", kind: "execute" }, options: [], source: "acp" });
    const t = timeline(user(1, "t1"), agentChunk(2, "m1", 0, "Testing."), ...tool(3, "a", "execute", "npm test", false), ask);
    const asking = passages(t);
    expect(shape(asking.passages)).toEqual([["user"], ["assistant", "permission"]]);
    t.add([ev(5, "perm:p1:resolved", "permission.resolved", { requestId: "p1", outcome: { outcome: "selected", optionId: "allow_once" }, by: "viewer", principal: null }), acp(6, "tool:a:result", { sessionUpdate: "tool_call_update", toolCallId: "a", status: "completed" })]);
    expect(shape(passages(t, asking).passages)).toEqual([["user"], ["assistant", "permission", "run×1"]]);
    // A request whose event is not on the page: the session names its call.
    const without = timeline(agentChunk(2, "m1", 0, "Testing."), ...tool(3, "a", "execute", "npm test", false));
    expect(shape(passages(without, undefined, { asking: new Set(["a"]) }).passages)).toEqual([["assistant"]]);
  });

  it("says of a call that the owner refused that it was not done", () => {
    const options = [{ optionId: "yes", name: "Yes", kind: "allow_once" }, { optionId: "no", name: "No", kind: "reject_once" }];
    const row = (outcome: Record<string, unknown>, status: string | null) => {
      const t = timeline(
        user(1, "t1"),
        ...tool(2, "a", "execute", "npm test", false),
        ev(4, "perm:p1", "permission.requested", { requestId: "p1", toolCall: { toolCallId: "a", title: "npm test", kind: "execute" }, options, source: "acp" }),
        ev(5, "perm:p1:resolved", "permission.resolved", { requestId: "p1", outcome, by: "viewer", principal: null }),
        ...(status ? [acp(6, "tool:a:result", { sessionUpdate: "tool_call_update", toolCallId: "a", status, content: [{ type: "content", content: { type: "text", text: "The user doesn't want to proceed with this tool use. STOP." } }] })] : []),
      );
      const steps = passages(t).passages[0]!.items.find((i) => i.kind === "steps") as Extract<Passage["items"][number], { kind: "steps" }>;
      const step = stepOf(steps.tools[0]!);
      const { verb, what, failed } = stepWords([step]);
      return [`${verb} ${what}`, step.status, step.output, failed];
    };
    expect(row({ outcome: "selected", optionId: "no" }, "failed")).toEqual(["Did not run npm test", "refused", "", 0]);
    expect(row({ outcome: "selected", optionId: "no" }, null)).toEqual(["Did not run npm test", "refused", "", 0]);
    expect(row({ outcome: "cancelled" }, null)).toEqual(["Did not run npm test", "refused", "", 0]);
    // Refused in a terminal, whose question the page never saw: the record says it.
    expect(row({ outcome: "selected", optionId: "yes" }, "failed")).toEqual(["Did not run npm test", "refused", "", 0]);
    expect(row({ outcome: "selected", optionId: "yes" }, "completed")[0]).toBe("Ran npm test");
  });

  it("has one plan for each turn, where it first stood, with what it says now, and no row for writing it", () => {
    const plan = (seq: number, id: string, ...states: string[]) => acp(seq, `plan:${id}`, { sessionUpdate: "plan", entries: states.map((status, i) => ({ content: `step ${i + 1}`, status, priority: "medium" })) });
    const t = timeline(user(1, "t1"), agentChunk(2, "m1", 0, "A plan."), acp(3, "tool:w1", { sessionUpdate: "tool_call", toolCallId: "w1", title: "Update plan", kind: "other", rawInput: { todos: [] } }), plan(4, "w1", "in_progress", "pending"), agentChunk(5, "m2", 0, "First."));
    const first = passages(t);
    expect(shape(first.passages)).toEqual([["user"], ["assistant", "plan"], ["assistant"]]);
    t.add([plan(6, "w2", "completed", "in_progress")]);
    const next = passages(t, first);
    expect(shape(next.passages)).toEqual([["user"], ["assistant", "plan"], ["assistant"]]);
    const card = (p: Passage[]) => p[1]!.items[1] as BlockOf<"plan">;
    expect(card(next.passages).entries.map((e) => e.status)).toEqual(["completed", "in_progress"]);
    expect(card(next.passages).key).toBe(card(first.passages).key);
    t.add([turnEnded(7, "t1"), user(8, "t2"), plan(9, "w3", "pending")]);
    expect(shape(passages(t, next).passages)).toEqual([["user"], ["assistant", "plan"], ["assistant"], ["user", "plan"]]);
  });

  it("reads Claude's task list as the plan: made and changed by its tools, it has no rows of its own", () => {
    const said = (words: string) => ({ status: "completed", content: [{ type: "content", content: { type: "text", text: words } }] });
    const call = (seq: number, id: string, title: string, rawInput: Record<string, unknown>, words: string) => [
      acp(seq, `tool:${id}`, { sessionUpdate: "tool_call", toolCallId: id, title, kind: "think", status: "in_progress", rawInput, content: [] }),
      acp(seq + 1, `tool:${id}:result`, { sessionUpdate: "tool_call_update", toolCallId: id, ...said(words) }),
    ];
    const t = timeline(
      user(1, "t1"),
      agentChunk(2, "m1", 0, "In three steps."),
      ...call(3, "a", "TaskCreate", { subject: "Read the cart", description: "x", activeForm: "Reading the cart" }, "Task #1 created successfully: Read the cart"),
      ...call(5, "b", "TaskCreate", { subject: "Fix the sum", description: "x", activeForm: "Fixing the sum" }, "Task #2 created successfully: Fix the sum"),
      ...call(7, "c", "TaskUpdate", { taskId: "1", status: "in_progress" }, "Updated task #1 status"),
      agentChunk(9, "m2", 0, "Reading."),
    );
    const plan = (p: Passage[], at = 1) => (p[at]!.items.find((i) => i.kind === "plan") as BlockOf<"plan">).entries.map((e) => [e.content, e.status]);
    const first = passages(t);
    expect(shape(first.passages)).toEqual([["user"], ["assistant", "plan"], ["assistant"]]);
    expect(plan(first.passages)).toEqual([["Reading the cart", "in_progress"], ["Fix the sum", "pending"]]);
    // While it runs the agent sends the same list as a live plan: it is the same card, and no other one when that goes.
    t.addEphemeral([eph(1, { sessionUpdate: "plan", entries: [{ content: "Read the cart", status: "completed", priority: "medium" }, { content: "Fixing the sum", status: "in_progress", priority: "medium" }] })]);
    const live = passages(t, first);
    expect(plan(live.passages)).toEqual([["Read the cart", "completed"], ["Fixing the sum", "in_progress"]]);
    t.add([...call(10, "d", "TaskUpdate", { taskId: "1", status: "completed" }, "Updated task #1 status"), ...call(12, "e", "TaskUpdate", { taskId: "2", status: "in_progress" }, "Updated task #2 status"), turnEnded(14, "t1")]);
    t.endTurn();
    const ended = passages(t, live);
    expect(shape(ended.passages)).toEqual([["user"], ["assistant", "plan"], ["assistant"]]);
    expect(plan(ended.passages)).toEqual(plan(live.passages));
    // One that was made before the part that is loaded has no words here; one that is gone is no line any more.
    t.add([user(15, "t2"), ...call(16, "f", "TaskUpdate", { taskId: "9", status: "completed" }, "Updated task #9 status"), ...call(18, "g", "TaskUpdate", { taskId: "1", status: "deleted" }, "Updated task #1 deleted")]);
    expect(plan(passages(t, ended).passages, 3)).toEqual([["Fixing the sum", "in_progress"]]);
  });

  it("leaves a question to its card: the call that asked it has no row", () => {
    const ask = { toolCallId: "q", title: "AskUserQuestion", kind: "other", rawInput: { questions: [{ question: "Which library?", options: [] }] } };
    const t = timeline(
      user(1, "t1"),
      agentChunk(2, "m1", 0, "One question."),
      acp(3, "tool:q", { sessionUpdate: "tool_call", status: "in_progress", content: [], ...ask }),
      ev(4, "elic:e1", "elicitation.requested", { requestId: "e1", message: "Which library?", requestedSchema: { type: "object", properties: {} }, toolCallId: "q" }),
    );
    expect(shape(passages(t).passages)).toEqual([["user"], ["assistant", "elicitation"]]);
    t.add([ev(5, "elic:e1:resolved", "elicitation.resolved", { requestId: "e1", response: { action: "decline" }, by: "viewer", principal: null }), acp(6, "tool:q:result", { sessionUpdate: "tool_call_update", toolCallId: "q", status: "completed" })]);
    expect(shape(passages(t).passages)).toEqual([["user"], ["assistant", "elicitation"]]);
    // Asked in a terminal there is no card: the row has its words.
    const terminal = timeline(agentChunk(2, "m1", 0, "One question."), acp(3, "tool:q", { sessionUpdate: "tool_call", status: "in_progress", content: [], ...ask }));
    expect(shape(passages(terminal).passages)).toEqual([["assistant", "other×1"]]);
  });

  it("says once that a reply was stopped, and nothing for one that simply ended", () => {
    expect(shape(passages(timeline(user(1, "t1"), agentChunk(2, "m1", 0, "x"), interruptNotice(3, "u1"), turnEnded(4, "t1", "cancelled"))).passages)).toEqual([["user"], ["assistant", "turn_end"]]);
    expect(shape(passages(timeline(user(1, "t1"), agentChunk(2, "m1", 0, "x"), turnEnded(3, "t1"))).passages)).toEqual([["user"], ["assistant"]]);
    expect(shape(passages(timeline(user(1, "t1"), interruptNotice(2, "u1"))).passages)).toEqual([["user", "notice"]]);
  });

  it("keeps a message one passage from its first live piece to its record, also one that a terminal first named", () => {
    const t = timeline(user(1, "t1"));
    t.addEphemeral([chunkEph(1, "m1", "The tes")]);
    const live = passages(t);
    t.addEphemeral([eph(2, { sessionUpdate: "tool_call", toolCallId: "a", title: "npm test", kind: "execute", status: "in_progress" })]);
    t.add([agentChunk(2, "m1", 0, "The tests run.")]);
    const record = passages(t, live);
    expect(record.passages.map((p) => p.key)).toEqual(live.passages.map((p) => p.key));
    expect(shape(record.passages)).toEqual([["user"], ["assistant", "run×1"]]);
    // A second text of the same message, after a call, is a passage of its own.
    t.add([...tool(3, "a", "execute", "npm test"), agentChunk(5, "m1", 2, "They pass.")]);
    expect(passages(t, record).passages.map((p) => p.key)).toEqual(["turn:t1:start", "msg:m1:0", "msg:m1:0#2"]);

    const terminal = timeline(turnStarted(1, "t1", "terminal", null));
    terminal.addEphemeral([eph(1, { sessionUpdate: "terminal_message_chunk", messageId: "hook_1", content: { type: "text", text: "Reading." } })]);
    const written = passages(terminal);
    // Its record comes before the terminal says which one it is: it is there once.
    terminal.add([agentChunk(2, "msg_1", 0, "Reading.")]);
    expect(shape(passages(terminal, written).passages)).toEqual([["assistant"]]);
    terminal.addEphemeral([eph(2, { sessionUpdate: "terminal_message_end", messageId: "hook_1", canonicalMessageId: "msg_1" })]);
    expect(passages(terminal, written).passages.map((p) => p.key)).toEqual(written.passages.map((p) => p.key));
  });

  it("in a session of 5,000 records one live piece changes one passage, and a record of another turn none", () => {
    const list: CanonicalEvent[] = [];
    for (let seq = 1; seq + 8 < 5000; ) {
      const n = list.length;
      list.push(user(seq, `t${n}`), agentChunk(seq + 1, `m${n}`, 0, `Part ${n}`), ...tool(seq + 2, `a${n}`, "read", "Read a"), ...tool(seq + 4, `b${n}`, "edit", "Edit a"), agentChunk(seq + 6, `n${n}`, 0, "Done."), turnEnded(seq + 7, `t${n}`));
      seq += 8;
    }
    const t = timeline(...list, user(5000, "now"));
    t.addEphemeral([chunkEph(1, "live", "The")]);
    const before = passages(t);
    expect(before.passages.length).toBeGreaterThan(1800);
    t.addEphemeral([chunkEph(2, "live", " reply")]);
    const after = passages(t, before);
    const changed = after.passages.filter((p, i) => p !== before.passages[i]);
    expect(changed.map((p) => p.key)).toEqual(["msg:live:0"]);
    // Nothing new to say: the very same list, so nothing is drawn at all.
    expect(passages(t, after).passages).toBe(after.passages);
    t.add([agentChunk(5001, "live", 0, "The reply")]);
    const record = passages(t, after);
    expect(record.passages.filter((p, i) => p !== after.passages[i]).map((p) => p.key)).toEqual(["msg:live:0"]);
  });
});

describe("stepWords", () => {
  const block = (kind: string, title: string, more: Record<string, unknown> = {}, result: Record<string, unknown> | null = { status: "completed" }): BlockOf<"tool"> => ({
    kind: "tool",
    key: `tool:${title}`,
    ts: 1,
    toolCallId: title,
    call: { title, kind, ...more },
    result,
    live: null,
    truncated: false,
  });
  const read = (path: string) => block("read", `Read ${path}`, { locations: [{ path }] });
  const say = (blocks: Array<BlockOf<"tool">>, working = false) => {
    const { verb, what, failed, running } = stepWords(blocks.map(stepOf), working);
    return [[verb, what].filter(Boolean).join(" "), failed, running];
  };

  it("names the one file or command, and counts several", () => {
    expect(say([read("shop/src/cart.ts")])).toEqual(["Read cart.ts", 0, false]);
    expect(say([read("a.ts"), read("b.ts"), read("a.ts")])).toEqual(["Read 2 files", 0, false]);
    expect(say([block("execute", "Run the tests", { rawInput: { command: "npm test\nnpm run lint" } })])).toEqual(["Ran npm test", 0, false]);
    expect(say([block("execute", "a"), block("execute", "b", {}, { status: "failed" })])).toEqual(["Ran 2 commands", 1, false]);
    expect(say([block("search", "discount"), block("search", "cart"), block("fetch", "https://example.com/a")])).toEqual(["Searched 2 times, opened 1 page", 0, false]);
    expect(say([block("other", "mcp__github__create_issue")])).toEqual(["Used github: create issue", 0, false]);
    expect(say([block("think", "Look through the auth code")])).toEqual(["Look through the auth code", 0, false]);
    expect(say([block("edit", "Write a.ts", {}, { status: "completed", content: [{ type: "diff", path: "src/a.ts", oldText: null, newText: "x" }] })])).toEqual(["Wrote a.ts", 0, false]);
  });

  it("is about the one that runs while one does", () => {
    const now = { ...block("edit", "Edit cart.ts", { locations: [{ path: "src/cart.ts" }] }, null), live: { status: "in_progress" } };
    expect(say([block("edit", "Edit a.ts", { locations: [{ path: "a.ts" }] }), now])).toEqual(["Editing cart.ts", 0, true]);
    // A terminal says nothing before a call has ended: while its turn goes on, the last one runs.
    expect(say([read("a.ts"), block("read", "Read b.ts", { locations: [{ path: "b.ts" }] }, null)], true)).toEqual(["Reading b.ts", 0, true]);
  });

  it("says the agent's own tools, a search of the web and a skill in words", () => {
    expect(say([block("fetch", "bar chart two series", { rawInput: { query: "bar chart two series" } })])).toEqual(["Searched the web for bar chart two series", 0, false]);
    expect(say([block("fetch", "Fetch https://example.com/a", { rawInput: { url: "https://example.com/a", prompt: "How?" } })])).toEqual(["Opened https://example.com/a", 0, false]);
    // A running agent names a search by a command line; what it looks for says more.
    expect(say([block("search", 'grep -n "discount" src', { rawInput: { pattern: "discount", path: "src" } })])).toEqual(["Searched for discount", 0, false]);
    expect(say([block("other", "AskUserQuestion", { rawInput: { questions: [{ question: "Which library?" }] } })])).toEqual(["Asked: Which library?", 0, false]);
    expect(say([block("other", "ExitPlanMode", { rawInput: { plan: "# Fast\n1. Measure" } })])).toEqual(["The plan", 0, false]);
    expect(say([block("other", "Skill", { rawInput: { skill: "review" } })])).toEqual(["Used the skill review", 0, false]);
    expect(say([block("search", "a"), block("fetch", "b", { rawInput: { query: "b" } })])).toEqual(["Searched 2 times", 0, false]);
  });
});

describe("stepOf", () => {
  const text = (words: string) => ({ type: "content", content: { type: "text", text: words } });
  /** A call as the transcript has it (agents.md §3.3): what was asked in the call, and in the result what came back. */
  const step = (kind: string, title: string, rawInput: Record<string, unknown>, content: unknown[], result: string | null, status = "completed", live: Record<string, unknown> | null = null) => {
    const path = rawInput.file_path;
    return stepOf({
      kind: "tool",
      key: "tool:x",
      ts: 1,
      toolCallId: "x",
      call: { title, kind, status: "in_progress", rawInput, content, locations: path ? [{ path }] : [] },
      result: result === null ? null : { status, content: [text(result)] },
      live,
      truncated: false,
    });
  };

  it("has the change from the call, and leaves out the word that it was made", () => {
    const diff = { type: "diff", path: "/a/total.ts", oldText: "a - b", newText: "a" };
    const done = step("edit", "Edit /a/total.ts", { file_path: "/a/total.ts", old_string: "a - b", new_string: "a", replace_all: false }, [diff], "The file /a/total.ts has been updated successfully. (file state is current in your context)");
    expect(done).toMatchObject({ status: "done", output: "", rest: [], diffs: [{ path: "/a/total.ts", oldText: "a - b", newText: "a" }] });
    const made = step("edit", "Write /a/new.ts", { file_path: "/a/new.ts", content: "x" }, [{ type: "diff", path: "/a/new.ts", oldText: null, newText: "x" }], "File created successfully at: /a/new.ts");
    expect(made).toMatchObject({ output: "", rest: [], diffs: [{ oldText: null, newText: "x" }] });
    // One that was not made says why.
    const not = step("edit", "Edit /a/total.ts", { file_path: "/a/total.ts", old_string: "z", new_string: "a", replace_all: true }, [{ ...diff, oldText: "z" }], "String to replace not found in file.", "failed");
    expect(not).toMatchObject({ status: "failed", output: "String to replace not found in file.", rest: [{ name: "replace_all", value: "true" }] });
  });

  it("reads the numbers before the lines of a file, whatever stands between, and keeps what comes after them", () => {
    const read = step("read", "Read /a/total.ts", { file_path: "/a/total.ts", offset: 41 }, [], "41\texport const a = 1;\n42\t\n43\t}\n\n[File truncated: showing 3 of 90 lines]");
    expect(read).toMatchObject({ read: { from: 41, text: "export const a = 1;\n\n}" }, output: "[File truncated: showing 3 of 90 lines]", rest: [] });
    expect(step("read", "Read /a/b.ts", { file_path: "/a/b.ts" }, [], "    1→x\n    2→y").read).toEqual({ from: 1, text: "x\ny" });
    expect(step("read", "Read /a/b.ts", { file_path: "/a/b.ts" }, [], "File does not exist.", "failed")).toMatchObject({ read: null, output: "File does not exist." });
    // A running agent puts what it read into a fence.
    expect(step("read", "Read /a/b.ts", { file_path: "/a/b.ts" }, [], null, "", { status: "completed", content: [text("```\n1\tx\n```")] }).read).toEqual({ from: 1, text: "x" });
  });

  it("knows a command's end by its number, and takes no word of its input for an answer while it runs", () => {
    expect(step("execute", "npm test", { command: "npm test" }, [], "Exit code 1\n1 failed", "failed")).toMatchObject({ exit: 1, output: "1 failed", status: "failed" });
    expect(step("execute", "npm test", { command: "npm test" }, [], "Exit code 130", "failed")).toMatchObject({ exit: 130, output: "" });
    const running = { status: "in_progress", content: [text("Run the tests")] };
    expect(step("execute", "npm test", { command: "npm test", description: "Run the tests" }, [], null, "", running)).toMatchObject({ status: "running", output: "" });
    expect(step("execute", "npm test", { command: "npm test", description: "Run the tests" }, [], null, "", { ...running, content: [text("12 passed")] }).output).toBe("12 passed");
  });

  it("reads output as a terminal shows it: no colours, and only the last state of a line that wrote over itself", () => {
    expect(step("execute", "x", {}, [], "\u001b[1;32mok\u001b[0m 1\r\n10%\r50%\r100%\n\u001b]0;title\u0007done\n\n").output).toBe("ok 1\n100%\ndone");
  });

  describe("a server that gets the project ready (contracts/environment.md §10.3)", () => {
    const says = (seq: number, id: string, step: "begin" | "end", title: string, description: string) => acp(seq, `notice:ready:${id}:${step}`, { sessionUpdate: "notice", severity: "info", title, description }, { source: "runner" });
    const begins = (seq: number, id: string) => says(seq, id, "begin", "Getting shop ready", "Node 22, packages (npm), Postgres");
    const lines = (list: Passage[]) => list.flatMap((p) => p.items.flatMap((x: Shown) => (x.kind === "notice" ? [`${x.title}${x.making ? ":" : "."} ${x.description}`] : [])));

    it("has one line, under the message that waits: its end takes the place of its beginning", () => {
      const t = timeline(user(1, "t1"), begins(2, "t1"));
      const first = passages(t);
      expect(shape(first.passages)).toEqual([["user", "notice"]]);
      expect(lines(first.passages)).toEqual(["Getting shop ready: Node 22, packages (npm), Postgres"]);
      t.add([says(3, "t1", "end", "shop is ready", "It took 41 s."), agentChunk(4, "m1", 0, "Hello.")]);
      const then = passages(t, first);
      expect(lines(then.passages)).toEqual(["shop is ready. Node 22, packages (npm), Postgres. It took 41 s."]);
      expect(then.passages[0]!.items[1]!.key, "the same line on the page").toBe(first.passages[0]!.items[1]!.key);
    });

    it("says only what went wrong, or that it goes on, and each wait has a line of its own", () => {
      const t = timeline(user(1, "t1"), begins(2, "t1"), says(3, "t1", "end", "shop is ready, but for one thing", "Postgres: not enough room. The agent knows."), turnEnded(4, "t1"));
      t.add([user(5, "t2"), begins(6, "t2"), says(7, "t2", "end", "shop is still getting ready", "It goes on beside the reply."), turnEnded(8, "t2")]);
      // A short wait that failed has no beginning.
      t.add([user(9, "t3"), says(10, "t3", "end", "shop is ready, but for one thing", "Postgres: port 5432 is taken. The agent knows.")]);
      expect(lines(passages(t).passages)).toEqual([
        "shop is ready, but for one thing. Postgres: not enough room. The agent knows.",
        "shop is still getting ready. It goes on beside the reply.",
        "shop is ready, but for one thing. Postgres: port 5432 is taken. The agent knows.",
      ]);
    });

    it("goes with the turn when a Stop ended the wait, and with the machine when the session moved", () => {
      const stopped = timeline(user(1, "t1"), begins(2, "t1"), turnEnded(3, "t1", "cancelled"));
      expect(lines(passages(stopped).passages)).toEqual([]);
      const moved = timeline(user(1, "t1"), begins(2, "t1"), handoff(3, 7, "cloud", "laptop", true), begins(4, "e7"));
      expect(lines(passages(moved).passages)).toEqual(["Getting shop ready: Node 22, packages (npm), Postgres"]);
    });

    // The message is in the hub's queue until the agent gets it: until then its turn only names it (contracts/stream.md §8.5).
    const waits = (seq: number, id: string, promptId: string) =>
      ev(seq, `turn:${id}:start`, "turn.started", { turnId: id, promptId: null, source: "viewer", prompt: [{ type: "text", text: "Go on" }], waits: promptId });
    const gets = (seq: number, id: string, promptId: string, since: number) => ({ ...turnStarted(seq, id, "viewer", [{ type: "text", text: "Go on" }], promptId), ts: waits(since, id, promptId).ts });
    const copy = (seq: number, promptId: string) => acp(seq, "msg:u1:0", { sessionUpdate: "user_message_chunk", content: { type: "text", text: "Go on" } }, { promptId });

    it("shows the words of a message that waits, and the same ones once its agent has it", () => {
      const t = timeline(waits(1, "t1", "prm_t1"), begins(2, "t1"));
      const first = passages(t);
      expect(first.blocks[0]).toMatchObject({ kind: "user", promptId: "prm_t1" });
      t.add([says(3, "t1", "end", "shop is ready", "It took 41 s."), gets(4, "t1", "prm_t1", 1), copy(5, "prm_t1"), agentChunk(6, "m1", 0, "Hello.")]);
      const then = passages(t, first);
      expect(shape(then.passages)).toEqual([["user", "notice"], ["assistant"]]);
      expect(then.blocks[0], "nothing of it is drawn anew").toEqual({ ...first.blocks[0], waited: undefined });
    });

    it("shows them once when the message goes to another machine, and that nothing was stopped", () => {
      const t = timeline(waits(1, "t1", "prm_t1"), begins(2, "t1"), turnEnded(3, "t1", "handoff"), handoff(4, 7, "cloud", "laptop", false), waits(5, "t2", "prm_t1"), begins(6, "t2"));
      expect(shape(passages(t).passages)).toEqual([["user", "handoff", "notice"]]);
      t.add([says(7, "t2", "end", "shop is ready", "It took 9 s."), gets(8, "t2", "prm_t1", 5), copy(9, "prm_t1"), agentChunk(10, "m1", 0, "Hello.")]);
      expect(shape(passages(t).passages)).toEqual([["user", "handoff", "notice"], ["assistant"]]);
      // A message that its agent had, and gets again after a sign-in, stands twice as before.
      const again = timeline(user(1, "t1"), turnEnded(2, "t1", "error"), turnStarted(3, "t2", "viewer", [{ type: "text", text: "Go on" }], "prm_t1"));
      expect(passages(again).blocks.filter((b) => b.kind === "user")).toHaveLength(2);
    });
  });
});
