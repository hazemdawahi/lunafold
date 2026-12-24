import type {
  AcpContentBlock,
  CanonicalEvent,
  ElicitationRequestedData,
  ElicitationResolvedData,
  HandoffData,
  PermissionRequestedData,
  PermissionResolvedData,
  SessionErrorData,
  Truncation,
  TurnEndedData,
  TurnStartedData,
} from "../contract.ts";
import { modeLabel } from "./agentMode.ts";
import type { LiveState, RenderItem } from "./timeline.ts";

// Groups the render map into chat blocks (pure; stream.md §8.3–§8.6, agents.md §3.3).

export interface Part {
  n: number;
  thought: boolean;
  block: AcpContentBlock;
}

export type ToolState = Record<string, unknown>;

export type ViewBlock =
  | { kind: "user"; key: string; ts: number; blocks: AcpContentBlock[]; source: "viewer" | "terminal" | "continuation" | "transcript"; truncated: boolean }
  | { kind: "assistant"; key: string; ts: number; messageId: string; parts: Part[]; live: boolean; truncated: boolean }
  /** `stopped`: the reply was cut during the call, so it neither failed nor goes on. */
  | { kind: "tool"; key: string; ts: number; toolCallId: string; call: ToolState | null; result: ToolState | null; live: ToolState | null; truncated: boolean; stopped?: boolean }
  | { kind: "plan"; key: string; ts: number; entries: PlanEntry[]; live: boolean }
  | { kind: "permission"; key: string; ts: number; requested: PermissionRequestedData; resolved: PermissionResolvedData | null }
  | { kind: "elicitation"; key: string; ts: number; requested: ElicitationRequestedData; resolved: ElicitationResolvedData | null }
  | { kind: "turn_start"; key: string; ts: number; data: TurnStartedData }
  | { kind: "turn_end"; key: string; ts: number; data: TurnEndedData }
  | { kind: "handoff"; key: string; ts: number; data: HandoffData }
  | { kind: "error"; key: string; ts: number; data: SessionErrorData }
  | { kind: "notice"; key: string; ts: number; severity: string; title: string; description: string }
  | { kind: "compaction"; key: string; ts: number; summary: string | null }
  | { kind: "info"; key: string; ts: number; text: string };

export interface PlanEntry {
  content: string;
  status: string;
  priority: string;
}

function asBlock(v: unknown): AcpContentBlock | null {
  return v && typeof v === "object" && typeof (v as { type?: unknown }).type === "string" ? (v as AcpContentBlock) : null;
}

/** `<n>` of a `msg:<id>:<n>` key. */
function ordinal(key: string): number {
  const i = key.lastIndexOf(":");
  const n = Number(key.slice(i + 1));
  return Number.isInteger(n) ? n : 0;
}

function planEntries(update: Record<string, unknown>): PlanEntry[] {
  const entries = Array.isArray(update.entries) ? update.entries : [];
  return entries.map((e) => {
    const o = (e ?? {}) as Record<string, unknown>;
    return { content: String(o.content ?? ""), status: String(o.status ?? "pending"), priority: String(o.priority ?? "medium") };
  });
}

function isTruncated(t: Truncation | null | undefined): boolean {
  return !!t && typeof t === "object";
}

type TurnEndBlock = Extract<ViewBlock, { kind: "turn_end" }>;

/** The notice the tailer makes of the agent's interrupt marker record (agents.md §3.3). */
function isInterruptNotice(e: CanonicalEvent): boolean {
  if (e.type !== "acp.update" || !e.eventKey.startsWith("sys:")) return false;
  const u = e.data.update as Record<string, unknown>;
  return u.sessionUpdate === "notice" && u.title === "Interrupted";
}

/**
 * A move that cuts a turn (handoff.md §2.1): the old holder ends it with `turn.ended {stopReason: handoff}` right after
 * the cancel (R2), then sends the turn's remaining transcript records (R4), the agent's interrupt marker last; the
 * router's `handoff` event follows at the next grant, after the release (R6). The cut turn's end shows once, after its
 * last record (before the next `handoff` or `turn.started`), and the interrupt marker of the cut is not shown: the
 * `handoff` event is the move's one marker. A cut reply that goes on on the same device did not move, as when the owner
 * picked a mode (modes.md §6.1) or its laptop slept (handoff.md §3): neither its end nor that `handoff` is shown. Returns
 * the turn ends to show before each item index (`items.length`: at the end), the event keys not shown in place, and the
 * tool calls that were cut.
 */
function moveCuts(items: RenderItem[]): { endsBefore: Map<number, TurnEndBlock[]>; hidden: Set<string>; stopped: Set<string> } {
  const endsBefore = new Map<number, TurnEndBlock[]>();
  const hidden = new Set<string>();
  const stopped = new Set<string>();
  const starts = new Map<string, number>();
  let lastMove = -1;
  items.forEach(({ event: e }, i) => {
    if (e.type === "turn.started") starts.set(e.data.turnId, i);
    else if (e.type === "handoff") lastMove = i;
    if (e.type !== "turn.ended" || e.data.stopReason !== "handoff") return;
    let to = i + 1;
    while (to < items.length && items[to]!.event.type !== "handoff" && items[to]!.event.type !== "turn.started") to++;
    const from = starts.get(e.data.turnId) ?? lastMove + 1;
    // The cut wrote the newest interrupt marker of its turn; an earlier one is another turn's (the tailer lags).
    for (let k = to - 1; k >= from; k--) {
      const r = items[k]!.event;
      if (isInterruptNotice(r)) {
        hidden.add(r.eventKey);
        break;
      }
    }
    // The agent was in the tool calls after its last words and its last call that ended well.
    for (let k = to - 1; k >= from; k--) {
      const u = updateOf(items[k]!.event);
      if (u?.sessionUpdate === "agent_message_chunk" || u?.sessionUpdate === "agent_thought_chunk" || u?.status === "completed") break;
      if (typeof u?.toolCallId === "string") stopped.add(u.toolCallId);
    }
    hidden.add(e.eventKey);
    const next = items[to]?.event;
    if (next?.type === "handoff" && next.data.from?.deviceId === next.data.to.deviceId) {
      hidden.add(next.eventKey);
      return;
    }
    endsBefore.set(to, [...(endsBefore.get(to) ?? []), { kind: "turn_end", key: e.eventKey, ts: e.ts, data: e.data }]);
  });
  return { endsBefore, hidden, stopped };
}

function updateOf(e: CanonicalEvent): Record<string, unknown> | null {
  return e.type === "acp.update" ? (e.data.update as Record<string, unknown>) : null;
}

export function buildChat(items: RenderItem[], live: LiveState | null): ViewBlock[] {
  const out: ViewBlock[] = [];
  const tools = new Map<string, Extract<ViewBlock, { kind: "tool" }>>();
  const perms = new Map<string, Extract<ViewBlock, { kind: "permission" }>>();
  const elics = new Map<string, Extract<ViewBlock, { kind: "elicitation" }>>();
  const compactions = new Map<string, Extract<ViewBlock, { kind: "compaction" }>>();
  const { endsBefore, hidden, stopped } = moveCuts(items);

  // Prompts shown from `turn.started` hide the tailer's copy of the same prompt: matched by promptId, or, for a
  // continuation prompt (it has none), by its text, once.
  const viewerPrompts = new Set<string>();
  const continuationTexts: string[] = [];
  for (const { event: e } of items) {
    if (e.type !== "turn.started" || e.data.source === "terminal" || !e.data.prompt) continue;
    if (e.data.promptId) viewerPrompts.add(e.data.promptId);
    else if (e.data.source === "continuation") {
      for (const b of e.data.prompt as AcpContentBlock[]) if (b.type === "text" && typeof b.text === "string") continuationTexts.push(b.text);
    }
  }

  const toolBlock = (id: string, ts: number, key: string) => {
    let b = tools.get(id);
    if (!b) {
      b = { kind: "tool", key, ts, toolCallId: id, call: null, result: null, live: null, truncated: false, ...(stopped.has(id) ? { stopped: true } : {}) };
      tools.set(id, b);
      out.push(b);
    }
    return b;
  };

  for (const [i, { event: e }] of items.entries()) {
    out.push(...(endsBefore.get(i) ?? []));
    if (hidden.has(e.eventKey)) continue;
    switch (e.type) {
      case "acp.update": {
        const u = e.data.update as Record<string, unknown> & { sessionUpdate: string };
        const truncated = isTruncated(e.data.truncated);
        switch (u.sessionUpdate) {
          case "user_message_chunk": {
            if (e.data.promptId && viewerPrompts.has(e.data.promptId)) break;
            const block = asBlock(u.content);
            if (!block) break;
            const copyOf = !e.data.promptId && block.type === "text" ? continuationTexts.indexOf(block.text as string) : -1;
            if (copyOf >= 0) {
              continuationTexts.splice(copyOf, 1);
              break;
            }
            const prev = out[out.length - 1];
            const messageId = typeof u.messageId === "string" ? u.messageId : e.eventKey;
            if (prev && prev.kind === "user" && prev.key.startsWith(`msg:${messageId}:`)) {
              prev.blocks.push(block);
              prev.truncated ||= truncated;
            } else {
              out.push({ kind: "user", key: e.eventKey, ts: e.ts, blocks: [block], source: "transcript", truncated });
            }
            break;
          }
          case "agent_message_chunk":
          case "agent_thought_chunk": {
            const block = asBlock(u.content);
            if (!block) break;
            const messageId = typeof u.messageId === "string" ? u.messageId : e.eventKey;
            const part: Part = { n: ordinal(e.eventKey), thought: u.sessionUpdate === "agent_thought_chunk", block };
            const prev = out[out.length - 1];
            if (prev && prev.kind === "assistant" && prev.messageId === messageId && !prev.live) {
              prev.parts.push(part);
              prev.parts.sort((a, b) => a.n - b.n);
              prev.truncated ||= truncated;
            } else {
              out.push({ kind: "assistant", key: e.eventKey, ts: e.ts, messageId, parts: [part], live: false, truncated });
            }
            break;
          }
          case "tool_call": {
            const id = String(u.toolCallId ?? e.eventKey);
            const b = toolBlock(id, e.ts, e.eventKey);
            b.call = u;
            b.truncated ||= truncated;
            break;
          }
          case "tool_call_update": {
            const id = String(u.toolCallId ?? e.eventKey);
            const b = toolBlock(id, e.ts, e.eventKey);
            b.result = u;
            b.truncated ||= truncated;
            break;
          }
          case "plan":
            out.push({ kind: "plan", key: e.eventKey, ts: e.ts, entries: planEntries(u), live: false });
            break;
          case "notice":
            out.push({
              kind: "notice",
              key: e.eventKey,
              ts: e.ts,
              severity: String(u.severity ?? "info"),
              title: String(u.title ?? ""),
              description: String(u.description ?? ""),
            });
            break;
          case "compaction_update": {
            const id = String(u.compactionId ?? e.eventKey);
            const b: Extract<ViewBlock, { kind: "compaction" }> = compactions.get(id) ?? { kind: "compaction", key: e.eventKey, ts: e.ts, summary: null };
            if (!compactions.has(id)) {
              compactions.set(id, b);
              out.push(b);
            }
            break;
          }
          case "compaction_summary_chunk": {
            const id = String(u.compactionId ?? e.eventKey);
            const text = typeof u.content === "string" ? u.content : (asBlock(u.content) as { text?: string } | null)?.text ?? "";
            const b = compactions.get(id);
            if (b) b.summary = (b.summary ?? "") + text;
            else {
              const nb: Extract<ViewBlock, { kind: "compaction" }> = { kind: "compaction", key: e.eventKey, ts: e.ts, summary: text };
              compactions.set(id, nb);
              out.push(nb);
            }
            break;
          }
          case "current_mode_update":
            out.push({ kind: "info", key: e.eventKey, ts: e.ts, text: `Mode: ${modeLabel(String(u.currentModeId ?? "")) ?? ""}` });
            break;
          case "session_info_update":
            if (typeof u.title === "string") out.push({ kind: "info", key: e.eventKey, ts: e.ts, text: `Title: ${u.title}` });
            break;
          default:
            break; // usage_update and unknown variants render as nothing
        }
        break;
      }
      case "turn.started":
        if (e.data.source !== "terminal" && e.data.prompt && e.data.prompt.length > 0) {
          out.push({
            kind: "user",
            key: e.eventKey,
            ts: e.ts,
            blocks: e.data.prompt as AcpContentBlock[],
            source: e.data.source,
            truncated: isTruncated(e.data.truncated),
          });
        } else if (e.data.source === "continuation") {
          out.push({ kind: "turn_start", key: e.eventKey, ts: e.ts, data: e.data });
        }
        break;
      case "turn.ended":
        out.push({ kind: "turn_end", key: e.eventKey, ts: e.ts, data: e.data });
        break;
      case "permission.requested": {
        const b: Extract<ViewBlock, { kind: "permission" }> = { kind: "permission", key: e.eventKey, ts: e.ts, requested: e.data, resolved: null };
        perms.set(e.data.requestId, b);
        out.push(b);
        break;
      }
      case "permission.resolved": {
        const b = perms.get(e.data.requestId);
        if (b) b.resolved = e.data;
        break;
      }
      case "elicitation.requested": {
        const b: Extract<ViewBlock, { kind: "elicitation" }> = { kind: "elicitation", key: e.eventKey, ts: e.ts, requested: e.data, resolved: null };
        elics.set(e.data.requestId, b);
        out.push(b);
        break;
      }
      case "elicitation.resolved": {
        const b = elics.get(e.data.requestId);
        if (b) b.resolved = e.data;
        break;
      }
      case "handoff":
        out.push({ kind: "handoff", key: e.eventKey, ts: e.ts, data: e.data });
        break;
      case "session.error":
        out.push({ kind: "error", key: e.eventKey, ts: e.ts, data: e.data });
        break;
      default:
        break; // retract and unknown types render as nothing
    }
  }
  out.push(...(endsBefore.get(items.length) ?? []));

  if (live) {
    for (const [id, state] of live.tools) {
      const existing = tools.get(id);
      if (existing) existing.live = state;
      else out.push({ kind: "tool", key: `live-tool:${id}`, ts: Date.now(), toolCallId: id, call: null, result: null, live: state, truncated: false });
    }
    if (live.plan) out.push({ kind: "plan", key: "live-plan", ts: Date.now(), entries: planEntries(live.plan), live: true });
    for (const t of live.texts) {
      out.push({
        kind: "assistant",
        key: `live:${t.variant}:${t.messageId}`,
        ts: Date.now(),
        messageId: t.messageId,
        parts: [{ n: 0, thought: t.variant === "agent_thought_chunk", block: { type: "text", text: t.text } }],
        live: true,
        truncated: false,
      });
    }
  }
  return out;
}
