// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import type { CanonicalEvent, HandoffData, PermissionRequestedData, PermissionResolvedData, SessionSummary, TurnEndedData } from "../src/contract.ts";
import { buildChat, type ViewBlock } from "../src/state/chatView.ts";
import { Timeline } from "../src/state/timeline.ts";
import { ChatBlock } from "../src/ui/sessions/ChatBlock.tsx";
import { handoff, interruptNotice } from "./helpers/events.ts";
import { render } from "./helpers/render.ts";

// How a move between the laptop and the cloud machine reads in the chat (handoff.md §2.1, §11; stream.md §8.3).

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
});

function show(b: ViewBlock, session: SessionSummary | null = null): HTMLElement {
  root = document.createElement("div");
  document.body.appendChild(root);
  render(<ChatBlock b={b} sessionId="ses_1" session={session} />, root);
  return root;
}

const RESUME =
  "Lunafold stopped your last turn before it ended, and now continues this session on the cloud machine. Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly.";

const turnEnd = (stopReason: string): ViewBlock => ({ kind: "turn_end", key: "turn:t1:end", ts: 1, data: { turnId: "t1", stopReason, error: null } as unknown as TurnEndedData });
const moved = (e: CanonicalEvent): ViewBlock => ({ kind: "handoff", key: e.eventKey, ts: e.ts, data: e.data as HandoffData });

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
    render(null, root!);
    expect(show(turnEnd("handoff"), { wantedAgentModeId: "bypassPermissions" } as SessionSummary).textContent).toBe("Stopped to change the mode");
    render(null, root!);
    expect(show({ kind: "turn_start", key: "turn:t2:start", ts: 1 } as ViewBlock).textContent).toBe("Going on");
  });

  it("shows a tool call that the cut stopped as stopped, not as failed, and a question the runner cancelled as cancelled", () => {
    const result = { sessionUpdate: "tool_call_update", toolCallId: "tc1", title: "make migrate", status: "failed" };
    const tool = { kind: "tool", key: "tool:tc1", ts: 1, toolCallId: "tc1", call: null, result, live: null, truncated: false } as const;
    expect(show(tool).querySelector("summary")!.textContent).toBe("make migratefailed");
    render(null, root!);
    expect(show({ ...tool, stopped: true }).querySelector("summary")!.textContent).toBe("make migratestopped");
    render(null, root!);
    const requested = { requestId: "per_1", toolCall: { toolCallId: "tc1", title: "make migrate" }, options: [], source: "acp" } as unknown as PermissionRequestedData;
    const resolved = { requestId: "per_1", outcome: { outcome: "cancelled" }, by: "runner", principal: null } as unknown as PermissionResolvedData;
    expect(show({ kind: "permission", key: "perm:per_1", ts: 1, requested, resolved }).textContent).toMatch(/Answer: Cancelled$/);
  });

  it("says where the session went, once", () => {
    expect(show(moved(handoff(7, 5, "laptop", "cloud", true))).textContent).toBe("Moved to the cloud machine");
    render(null, root!);
    expect(show(moved(handoff(9, 6, "cloud", "laptop", false))).textContent).toBe("Moved to your laptop");
    render(null, root!);
    // Granted back to the laptop that released it (handoff.md §9): the session did not leave.
    expect(show(moved(handoff(11, 7, "laptop", "laptop", true))).textContent).toBe("Resumed on your laptop");
    render(null, root!);
    // Its first lease ever: no device had it before.
    expect(show(moved(handoff(1, 1, null, "laptop", false))).textContent).toBe("Resumed on your laptop");
  });

  it("still shows an interrupt by the owner as it was", () => {
    const t = new Timeline();
    t.add([interruptNotice(1, "u1")]);
    const [b] = buildChat(t.items(), null);
    expect(show(b!).textContent).toBe("Interrupted [Request interrupted by user]");
  });
});
