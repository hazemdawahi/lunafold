import type { SessionSummary } from "../contract.ts";
import type { ViewBlock } from "./chatView.ts";
import { movesAtTurnEnd } from "./sessions.ts";
import type { LiveActivity } from "./timeline.ts";

// The working line under the last message (docs/LAUNCH.md item 10): what the agent is doing now. It reads only what the
// stream already carries: the session's state (stream.md §7.1), the newest live update (§8.6) and the chat's blocks.

export type Working =
  /** An approval or a question is open: the turn waits for the owner. */
  | { kind: "waiting" }
  /** The same, and only the session's terminal takes the answer (push.md §4). */
  | { kind: "waiting_in_terminal" }
  | { kind: "tool"; title: string }
  | { kind: "writing" }
  | { kind: "thinking" }
  /** A turn in a terminal on the laptop: no live updates exist for it, each message shows once it is complete. */
  | { kind: "terminal" }
  /** A turn in a terminal whose lines come live (the MessageDisplay hook, stream.md §8.6): messages show as written. */
  | { kind: "terminal_live" };

type ToolBlock = Extract<ViewBlock, { kind: "tool" }>;

function toolState(b: ToolBlock): Record<string, unknown> {
  return { ...(b.call ?? {}), ...(b.live ?? {}), ...(b.result ?? {}) };
}

function toolDone(b: ToolBlock): boolean {
  const status = toolState(b).status;
  return b.result !== null || status === "completed" || status === "failed";
}

function toolTitle(b: ToolBlock): string {
  const title = toolState(b).title;
  return typeof title === "string" && title ? title : "Tool";
}

type Now = Pick<SessionSummary, "state" | "kind" | "terminalAsk"> & Partial<Pick<SessionSummary, "pendingInputs" | "moveAtTurnEnd" | "switchAtTurnEnd">>;

export function workingNow(session: Now | null, blocks: ViewBlock[], activity: LiveActivity | null, terminalLines = false): Working | null {
  if (!session) return null;
  const leaves = movesAtTurnEnd(session);
  if (session.state === "awaiting_permission" || (leaves && (session.pendingInputs || session.terminalAsk))) return { kind: session.terminalAsk ? "waiting_in_terminal" : "waiting" };
  // Idle, paused, error and a move have their own banners. A reply that a move waits for still runs.
  if (session.state !== "running" && !leaves) return null;
  if (activity?.kind === "message") return { kind: "writing" };
  if (activity?.kind === "thought") return { kind: "thinking" };
  if (activity?.kind === "tool") {
    const id = activity.toolCallId;
    const b = blocks.find((x): x is ToolBlock => x.kind === "tool" && x.toolCallId === id);
    if (b && !toolDone(b)) return { kind: "tool", title: toolTitle(b) };
  }
  // No live update says more: the newest message or tool call decides. A tool call without its result is running.
  for (let i = blocks.length - 1; i >= 0; i--) {
    const b = blocks[i]!;
    if (b.kind === "tool") {
      if (!toolDone(b)) return { kind: "tool", title: toolTitle(b) };
      break;
    }
    if (b.kind === "assistant" || b.kind === "user" || b.kind === "turn_start") break;
  }
  if (session.kind === "tui") return terminalLines ? { kind: "terminal_live" } : { kind: "terminal" };
  return { kind: "thinking" };
}

/** The line's words; a tool's title, or the terminal's computer, is shown after them. */
export const WORKING_TEXT: Record<Working["kind"], string> = {
  waiting: "Claude is waiting for you",
  waiting_in_terminal: "Claude is waiting for you. Answer in the terminal on",
  tool: "Claude is running a tool",
  writing: "Claude is writing",
  thinking: "Claude is thinking",
  terminal: "Claude is working in your terminal. Each message shows when it is complete.",
  terminal_live: "Claude is working in your terminal",
};
