// @vitest-environment happy-dom
import type { ReactNode } from "react";
import { afterEach, beforeAll, describe, expect, it } from "vitest";
import type { CanonicalEvent, HandoffData, PermissionRequestedData, PermissionResolvedData, SessionSummary, TurnEndedData } from "../src/contract.ts";
import { LinkResolver } from "../src/render/Markdown.tsx";
import { machinesOf } from "../src/state/machines.ts";
import { buildChat, type BlockOf, type ViewBlock } from "../src/state/chatView.ts";
import { passagesOf, type Shown } from "../src/state/passages.ts";
import { Timeline } from "../src/state/timeline.ts";
import { preloadCards } from "../src/ui/sessions/cards.tsx";
import { ChatBlock, Passage, speaksIn } from "../src/ui/sessions/ChatBlock.tsx";
import { Here } from "../src/ui/sessions/context.ts";
import { StepDetails } from "../src/ui/sessions/Steps.tsx";
import { acp, agentChunk, handoff, interruptNotice, turnStarted } from "./helpers/events.ts";
import { session, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// How the blocks of a conversation read: a move between two machines (handoff.md §2.1, §11; stream.md §8.3), and what
// the agent did as quiet lines that open.

beforeAll(async () => {
  StepDetails.preload();
  preloadCards();
  await Promise.all([import("../src/ui/sessions/StepDetails.tsx"), import("../src/ui/sessions/openCards.ts")]);
  await flush();
});

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
});

const machines = machinesOf(status());
function mount(node: ReactNode, s: SessionSummary | null = session()): HTMLElement {
  if (root) {
    render(null, root);
    root.remove();
  }
  root = document.body.appendChild(document.createElement("div"));
  render(
    <Here.Provider value={{ sessionId: "ses_1", session: s, machines }}>
      <LinkResolver.Provider value={(path) => (path.startsWith("shop/") ? `#/open/${path}` : null)}>{node}</LinkResolver.Provider>
    </Here.Provider>,
    root,
  );
  return root;
}
const show = (b: Shown, s?: SessionSummary): HTMLElement => mount(<ChatBlock b={b} />, s);

const RESUME =
  "Lunafold stopped your last turn before it ended, and now continues this session on the cloud machine. Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly.";

const turnEnd = (stopReason: string): BlockOf<"turn_end"> => ({ kind: "turn_end", key: "turn:t1:end", ts: 1, data: { turnId: "t1", stopReason, error: null } as unknown as TurnEndedData });
const moved = (e: CanonicalEvent): BlockOf<"handoff"> => ({ kind: "handoff", key: e.eventKey, ts: e.ts, data: e.data as HandoffData });

it("says in one line that another agent goes on, whose name is only text", () => {
  expect(show({ kind: "goes_on", key: "b:goes-on", agent: "goose" }).querySelector('[data-slot="goes-on"]')!.textContent).toBe("Goose goes on from here.");
  expect(speaksIn([{ key: "x", whole: true, items: [{ kind: "goes_on", key: "x", agent: "goose" }] }], 0, "goose")).toBeNull();
});

it("names the agent that could not answer, and never blames the hub for it", () => {
  const failed = (code: string, agent = "goose"): string => {
    const b = turnEnd("error");
    return show({ ...b, data: { ...b.data, error: { code, message: "x", retryable: true } } as TurnEndedData }, session({ agent })).textContent!;
  };
  expect(["internal", "unavailable"].map((code) => failed(code))).toEqual(Array(2).fill("Goose could not answer. Look at its account, or go on with another agent."));
  expect(failed("unavailable", "claude")).toMatch(/^Claude could not answer\. /);
  expect(failed("agent_crashed")).toBe("Goose crashed in the middle of its reply.");
});

it("names a mode as the box under the conversation does, never by another agent's id", () => {
  const line = (mode: string, s: SessionSummary) => {
    const t = new Timeline();
    t.add([acp(1, "mode:1", { sessionUpdate: "current_mode_update", currentModeId: mode })]);
    return show(buildChat(t.items(), null)[0] as BlockOf<"info">, s).textContent;
  };
  expect(line("approve", session({ agent: "goose", agentModes: { currentModeId: "approve", availableModes: [{ id: "approve", name: "Ask me" }] } }))).toBe("Mode: Ask me");
  expect(line("acceptEdits", session())).toBe("Mode: Accept edits");
});

describe("ChatBlock for a move", () => {
  it("shows Lunafold's continuation prompt as a closed note that opens to the full text, not as the owner's message", () => {
    const el = show({ kind: "user", key: "turn:t2:start", ts: 1, blocks: [{ type: "text", text: RESUME }], source: "continuation", truncated: false });
    expect(el.querySelector('[data-slot="msg-user"]')).toBeNull();
    const note = el.querySelector('details[data-slot="sys-note"]') as HTMLDetailsElement;
    expect(note.open).toBe(false);
    expect(note.querySelector("summary")!.textContent).toBe("Lunafold asked the agent to continue");
    expect(note.querySelector('[data-slot="sys-note-body"]')!.textContent).toBe(RESUME);
  });

  it("still shows the owner's prompts as their messages", () => {
    const el = show({ kind: "user", key: "turn:t1:start", ts: 1, blocks: [{ type: "text", text: "fix the tests" }], source: "viewer", truncated: false });
    expect(el.querySelector('[data-slot="msg-user"]')!.textContent).toBe("fix the tests");
    expect(el.querySelector("details")).toBeNull();
  });

  it("says that a cut turn stopped and that a reply goes on, and names no move: a sleep cuts one too", () => {
    expect(show(turnEnd("handoff")).textContent).toBe("Stopped");
    expect(show({ kind: "turn_start", key: "turn:t2:start", ts: 1 } as Shown).textContent).toBe("Going on");
    expect(show(turnEnd("handoff"), session({ wantedAgentModeId: "bypassPermissions" })).textContent).toBe("Stopped to change the mode");
  });

  it("shows a tool call that the cut stopped as not finished, not as failed, and a question the runner cancelled as cancelled", () => {
    const result = { sessionUpdate: "tool_call_update", toolCallId: "tc1", title: "make migrate", status: "failed" };
    const tool = { kind: "tool", key: "tool:tc1", ts: 1, toolCallId: "tc1", call: null, result, live: null, truncated: false } as const;
    const line = (b: ViewBlock) => mount(<Passage p={passagesOf([b])[0]!} who={null} working={false} comes={false} />).querySelector('[data-slot="tool-row"] summary')!.textContent;
    expect(line(tool)).toMatch(/failed$/);
    expect(line({ ...tool, stopped: true })).toMatch(/not finished$/);
    const requested = { requestId: "per_1", toolCall: { toolCallId: "tc1", title: "make migrate" }, options: [], source: "acp" } as unknown as PermissionRequestedData;
    const resolved = { requestId: "per_1", outcome: { outcome: "cancelled" }, by: "runner", principal: null } as unknown as PermissionResolvedData;
    expect(show({ kind: "permission", key: "perm:per_1", ts: 1, requested, resolved }).textContent).toMatch(/Answer: Cancelled$/);
  });

  it("does not call an answer cancelled that was given in the terminal: nobody tells whether it was a yes or a no", () => {
    const requested = { requestId: "per_1", toolCall: { toolCallId: "tc1", title: "Write moon.md", kind: "edit" }, options: [], source: "hook" } as unknown as PermissionRequestedData;
    const resolved = { requestId: "per_1", outcome: { outcome: "cancelled" }, by: "terminal", principal: null } as unknown as PermissionResolvedData;
    const el = show({ kind: "permission", key: "perm:per_1", ts: 1, requested, resolved });
    expect(el.textContent).toMatch(/Answer: Given in the terminal$/);
    expect(el.querySelector(".lucide-shield-x")).toBeNull();
  });

  it("says where the session went, once, by the machine's own name", () => {
    expect(show(moved(handoff(7, 5, "laptop", "cloud", true))).textContent).toBe("Now on build-box");
    expect(show(moved(handoff(9, 6, "cloud", "laptop", false))).textContent).toBe("Now on Studio MacBook");
    // Granted back to the laptop that released it (handoff.md §9): the session did not leave.
    expect(show(moved(handoff(11, 7, "laptop", "laptop", true))).textContent).toBe("Resumed on Studio MacBook");
    // Its first lease ever: no machine had it before.
    expect(show(moved(handoff(1, 1, null, "laptop", false))).textContent).toBe("Resumed on Studio MacBook");
  });

  it("still shows an interrupt by the owner as it was", () => {
    const t = new Timeline();
    t.add([interruptNotice(1, "u1")]);
    const [b] = buildChat(t.items(), null);
    expect(show(b as BlockOf<"notice">).textContent).toBe("Interrupted [Request interrupted by user]");
  });

  it("has a tick at a project that is ready, and at no other note", () => {
    const note = (title: string, key = "notice:ready:t1", severity = "info"): BlockOf<"notice"> => ({ kind: "notice", key, ts: 0, severity, title, description: "" });
    const sign = (b: BlockOf<"notice">) => ["circle-check", "circle-dashed", "circle-stop", "triangle-alert"].filter((name) => show(b).querySelector(`.lucide-${name}`) !== null).join();
    expect(sign(note("Getting shop ready"))).toBe("circle-dashed");
    expect(sign(note("shop is ready"))).toBe("circle-check");
    expect(sign(note("shop is ready, but for one thing"))).toBe("circle-dashed");
    expect(sign(note("shop is still getting ready"))).toBe("circle-dashed");
    expect(sign(note("shop is ready", "notice:ready:t1", "error"))).toBe("triangle-alert");
    expect(sign(note("shop is ready", "notice:trust:0a1b"))).toBe("circle-stop");
  });
});

describe("a prompt", () => {
  it("shows the pictures and files that came with it beside its words, and no line that names them", () => {
    const el = show({ kind: "user", key: "u", ts: 1, blocks: [{ type: "text", text: 'Why is the sum wrong?\n\n@shop/orders.csv\n@"notes of May.md"' }], source: "viewer", truncated: false });
    expect(el.querySelector(".you-words")!.textContent).toBe("Why is the sum wrong?");
    const files = [...el.querySelectorAll(".you-files > *")].map((f) => [f.tagName, f.textContent, f.getAttribute("href")]);
    expect(files).toEqual([
      ["A", "orders.csv", "#/open/shop/orders.csv"],
      ["SPAN", "notes of May.md", null],
    ]);
  });

  it("that is a whole page shows its beginning, and all of it after a tap", async () => {
    const text = Array.from({ length: 60 }, (_, i) => `line ${i + 1}`).join("\n");
    const el = show({ kind: "user", key: "u", ts: 1, blocks: [{ type: "text", text }], source: "viewer", truncated: false });
    expect(el.textContent).toContain("line 14");
    expect(el.textContent).not.toContain("line 15");
    [...el.querySelectorAll("button")].find((b) => b.textContent === "Show all of it")!.click();
    await flush();
    expect(el.querySelector(".you-words")!.textContent).toBe(text);
  });
});

const tool = (seq: number, id: string, call: Record<string, unknown>, result: Record<string, unknown> | null = { status: "completed" }) => [
  acp(seq, `tool:${id}`, { sessionUpdate: "tool_call", toolCallId: id, status: "pending", ...call }),
  ...(result ? [acp(seq + 1, `tool:${id}:result`, { sessionUpdate: "tool_call_update", toolCallId: id, ...result })] : []),
];
const output = (text: string) => [{ type: "content", content: { type: "text", text } }];

describe("what the agent did", () => {
  /** The passages of these events, as the page draws them. */
  function chat(list: CanonicalEvent[], working = false): HTMLElement {
    const t = new Timeline();
    t.add(list);
    return mount(passagesOf(buildChat(t.items(), null)).map((p, i, all) => <Passage key={p.key} p={p} who={speaksIn(all, i, "claude")} working={working} comes={false} />));
  }
  const rows = (el: ParentNode) => [...el.querySelectorAll<HTMLElement>('[data-slot="tool-row"]')];
  const words = (el: Element | null) => el!.textContent!.replace(/\s+/g, " ").trim();
  async function open(row: HTMLElement): Promise<void> {
    const details = (row.matches("details") ? row : row.querySelector("details")) as HTMLDetailsElement;
    details.open = true;
    details.dispatchEvent(new Event("toggle"));
    for (let i = 0; i < 4; i++) await flush();
  }

  it("says who speaks where that changes, for one who does not see the sides, and never whose Lunafold's own prompt is", () => {
    const t = new Timeline();
    t.add([
      turnStarted(1, "t1", "viewer", [{ type: "text", text: "Fix the tests" }], "prm_1"),
      agentChunk(2, "m1", 0, "I'll look first."),
      ...tool(3, "a", { title: "npm test", kind: "execute", rawInput: { command: "npm test" } }),
      agentChunk(5, "m2", 0, "They pass now."),
      turnStarted(6, "t2", "continuation", [{ type: "text", text: RESUME }]),
      agentChunk(7, "m3", 0, "I go on."),
      turnStarted(8, "t3", "viewer", [{ type: "text", text: "Thank you" }], "prm_2"),
    ]);
    const all = passagesOf(buildChat(t.items(), null));
    const said = (agent: "claude" | "codex") => all.flatMap((p, i) => (speaksIn(all, i, agent) ? [[speaksIn(all, i, agent), p.items[0]!.kind]] : []));
    expect(said("codex")).toEqual([
      ["You", "user"],
      ["Codex", "assistant"],
      ["Codex", "assistant"],
      ["You", "user"],
    ]);
    const el = mount(all.map((p, i) => <Passage key={p.key} p={p} who={speaksIn(all, i, "claude")} working={false} comes={false} />));
    // Heard, not seen: the box at the right says it to the eye.
    expect([...el.querySelectorAll(".passage > .sr-only")].map((x) => x.textContent)).toEqual(["You:", "Claude:", "Claude:", "You:"]);
  });

  it("is one line for each run of the same kind, and one tap on it shows every call with its file", async () => {
    const el = chat([
      agentChunk(1, "m1", 0, "I'll look first."),
      ...tool(2, "a", { title: "Read shop/a.ts", kind: "read", locations: [{ path: "shop/a.ts" }], rawInput: { file_path: "shop/a.ts" } }, { status: "completed", content: output("const a = 1;") }),
      ...tool(4, "b", { title: "Read shop/b.ts", kind: "read", locations: [{ path: "shop/b.ts" }], rawInput: { file_path: "shop/b.ts", limit: 40 } }),
      ...tool(6, "c", { title: "discount", kind: "search", rawInput: { pattern: "discount" } }),
      ...tool(8, "d", { title: "npm test", kind: "execute", rawInput: { command: "npm test", description: "Run the tests" } }, { status: "failed", content: output("\u001b[31m1 failed\u001b[0m") }),
    ]);
    expect(rows(el).map((r) => words(r.querySelector("summary")))).toEqual(["Read 2 files, searched once", "Ran npm testfailed"]);
    // Closed, a line holds nothing else.
    expect(el.textContent).not.toContain("const a = 1;");
    const [look, run] = rows(el);
    await open(look!);
    const calls = [...look!.querySelectorAll<HTMLElement>('details[data-slot="step"]')];
    expect(calls.map((c) => words(c.querySelector("summary")))).toEqual(["Read a.ts", "Read b.ts", "Searched for discount"]);
    await open(calls[0]!);
    expect([...calls[0]!.querySelectorAll("a")].map((a) => [a.textContent, a.getAttribute("href"), a.getAttribute("aria-label")])).toEqual([["shop/a.ts", "#/open/shop/a.ts", "Open shop/a.ts"]]);
    expect(calls[0]!.textContent).toContain("const a = 1;");
    // A field of the input that nothing else shows stands under its name; what the line says itself is not said again.
    await open(calls[1]!);
    expect(words(calls[1]!.querySelector("dl"))).toBe("limit40");
    await open(calls[2]!);
    expect(calls[2]!.querySelector("dl")).toBeNull();
    // A command and its answer are one frame, under what the agent says of it.
    await open(run!);
    expect([...run!.querySelectorAll('[data-slot="command"]')]).toHaveLength(1);
    expect(run!.querySelector(".command-line pre")!.textContent).toBe("npm test");
    expect(run!.querySelector(".command-output pre")!.textContent).toBe("1 failed");
    expect(words(run!.querySelector(".step-about"))).toBe("Run the tests");
    expect([...run!.querySelectorAll("button")].map((b) => b.getAttribute("aria-label"))).toEqual(["Copy the command", "Copy the output"]);
  });

  it("lists the input of a tool it does not know by its fields, and loses none", async () => {
    const el = chat([
      agentChunk(1, "m1", 0, "I'll file it."),
      ...tool(2, "a", { title: "mcp__github__create_issue", kind: "other", rawInput: { title: "Wrong sum", labels: ["bug", "shop"], where: { line: 4 }, draft: false } }, { status: "completed", content: output("Created issue 214") }),
    ]);
    const [row] = rows(el);
    expect(words(row!.querySelector("summary"))).toBe("Used github: create issue");
    await open(row!);
    expect([...row!.querySelectorAll("dt")].map((t) => [t.textContent, t.nextElementSibling!.textContent])).toEqual([
      ["title", "Wrong sum"],
      ["labels", "bug, shop"],
      ["where", '{"line":4}'],
      ["draft", "false"],
    ]);
    expect(row!.querySelector(".step-text pre")!.textContent).toBe("Created issue 214");
  });

  it("names a file from the session's folder on, and whole where it is outside of it", async () => {
    const space = session().spaceId;
    const inside = `@@LF_SPACE:${space}@@/${session().cwd}/src/cart/total.ts`;
    const read = (seq: number, id: string, path: string) => tool(seq, id, { title: "Read", kind: "read", locations: [{ path }], rawInput: { file_path: path } });
    const el = chat([agentChunk(1, "m1", 0, "I'll look."), ...read(2, "a", inside), ...read(4, "b", "/etc/hosts")]);
    const [row] = rows(el);
    await open(row!);
    for (const c of row!.querySelectorAll<HTMLElement>('details[data-slot="step"]')) await open(c);
    // The folders give way where there is no room; the name does not.
    expect([...row!.querySelectorAll(".step-files > *")].map((f) => [f.querySelector(".file-folder")!.textContent, f.querySelector(".file-own")!.textContent])).toEqual([
      ["src/cart/", "total.ts"],
      ["/etc/", "hosts"],
    ]);
  });

  it("shows a small change open, with the words that went marked, and folds several into one line with their sums", async () => {
    const edit = (seq: number, id: string, path: string, oldText: string | null, newText: string) => tool(seq, id, { title: `Edit ${path}`, kind: "edit", locations: [{ path }] }, { status: "completed", content: [{ type: "diff", path, oldText, newText }] });
    const one = chat([agentChunk(1, "m1", 0, "Found it."), ...edit(2, "a", "shop/checkout.ts", "function toPay(cart) {\n  return cart.total - cart.discount;\n}\n", "function toPay(cart) {\n  return cart.total;\n}\n")]);
    const [change] = rows(one);
    expect(change!.querySelector("details")).toBeNull();
    expect(words(change!.querySelector("figcaption"))).toBe("checkout.ts+1−1");
    expect([...change!.querySelectorAll(".diff-row")].map((r) => [r.getAttribute("data-kind"), r.querySelector("code")!.textContent])).toEqual([
      ["same", "function toPay(cart) {"],
      ["removed", "  return cart.total - cart.discount;"],
      ["added", "  return cart.total;"],
      ["same", "}"],
    ]);
    expect(change!.querySelector("mark")!.textContent).toBe(" - cart.discount");
    const two = chat([agentChunk(1, "m1", 0, "Two files."), ...edit(2, "a", "shop/a.ts", "a\n", "b\n"), ...edit(4, "b", "shop/b.ts", null, "x\ny\n")]);
    expect(rows(two).map((r) => words(r.querySelector("summary")))).toEqual(["Edited 2 files+3−1"]);
  });

  it("says what runs right now, and that a step did not finish once its turn is over", () => {
    const list = [turnStarted(1, "t1", "terminal", null), agentChunk(2, "m1", 0, "Testing."), ...tool(3, "a", { title: "npm test", kind: "execute", rawInput: { command: "npm test" } }, null)];
    expect(words(rows(chat(list, true))[0]!.querySelector("summary"))).toBe("Running npm test");
    expect(words(rows(chat(list))[0]!.querySelector("summary"))).toBe("Ran npm testnot finished");
  });

  it("folds long output, and shows all of it after a tap: of a command its end, of a file its beginning", async () => {
    const text = Array.from({ length: 40 }, (_, i) => `ok ${i + 1}`).join("\n");
    const calls: Array<[Record<string, unknown>, string]> = [
      [{ title: "npm test", kind: "execute", rawInput: { command: "npm test" } }, text.split("\n").slice(-12).join("\n")],
      [{ title: "Read shop/a.ts", kind: "read", locations: [{ path: "shop/a.ts" }], rawInput: { file_path: "shop/a.ts" } }, text.split("\n").slice(0, 12).join("\n")],
    ];
    for (const [call, part] of calls) {
      const el = chat([agentChunk(1, "m1", 0, "One moment."), ...tool(2, "a", call, { status: "completed", content: output(text) })]);
      const [row] = rows(el);
      await open(row!);
      const shown = () => [...row!.querySelectorAll(".step-text pre")].at(-1)!.textContent!;
      expect(shown()).toBe(part);
      [...row!.querySelectorAll("button")].find((b) => b.textContent === "Show all 40 lines")!.click();
      await flush();
      expect(shown()).toBe(text);
    }
  });
});
