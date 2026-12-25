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
import { TaskList } from "./tasks.ts";
import type { LiveState, RenderItem } from "./timeline.ts";

// Groups the render map into chat blocks (pure; stream.md §8.3–§8.6, agents.md §3.3). A block whose events are the same
// is the same object as before, so that a page draws only what changed.

export interface Part {
  n: number;
  thought: boolean;
  block: AcpContentBlock;
}

export type ToolState = Record<string, unknown>;

export type ViewBlock =
  /**
   * `waited`: for its project, and no agent has had it: it waits `here`, or its machine has `left` meanwhile and the hub has it in
   * its queue again, until the owner takes it out (contracts/environment.md §10.1).
   */
  | { kind: "user"; key: string; ts: number; blocks: AcpContentBlock[]; source: "viewer" | "terminal" | "continuation" | "transcript"; truncated: boolean; promptId?: string | null; waited?: "here" | "left" }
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
  /** `making`: a server is getting the project ready, and the session waits for it (contracts/environment.md §10.3). */
  | { kind: "notice"; key: string; ts: number; severity: string; title: string; description: string; making?: boolean }
  | { kind: "compaction"; key: string; ts: number; summary: string | null }
  | { kind: "info"; key: string; ts: number; text: string };

export type BlockOf<K extends ViewBlock["kind"]> = Extract<ViewBlock, { kind: K }>;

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

type TurnEndBlock = BlockOf<"turn_end">;

/** The keys of what a server says when it gets a project ready there, before and after (contracts/stream.md §8.4). */
const READY_STEP = /^(notice:ready:.+):(begin|end)$/;

/** "shop is ready", and not "shop is ready, but for one thing". */
export const isReady = (b: BlockOf<"notice">): boolean => b.title.endsWith(" is ready");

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
 * picked a mode (modes.md §6.1) or its computer slept (handoff.md §3): neither its end nor that `handoff` is shown. No reply
 * was there to cut in a turn whose message only waited for its project, also when its lease ran out (stream.md §8.5).
 * Returns the turn ends to show before each item index (`items.length`: at the end), the event keys not shown in place,
 * and the tool calls that were cut.
 */
function moveCuts(items: readonly RenderItem[]): { endsBefore: Map<number, TurnEndBlock[]>; hidden: Set<string>; stopped: Set<string> } {
  const endsBefore = new Map<number, TurnEndBlock[]>();
  const hidden = new Set<string>();
  const stopped = new Set<string>();
  const starts = new Map<string, number>();
  let lastMove = -1;
  items.forEach(({ event: e }, i) => {
    if (e.type === "turn.started") starts.set(e.data.turnId, i);
    else if (e.type === "handoff") lastMove = i;
    if (e.type !== "turn.ended") return;
    const start = items[starts.get(e.data.turnId) ?? -1]?.event;
    const waited = start?.type === "turn.started" && Boolean(start.data.waits);
    if (e.data.stopReason !== "handoff" && !(waited && e.data.stopReason === "lease_lost")) return;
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
    if (waited) return; // its message goes along: nothing was stopped
    endsBefore.set(to, [...(endsBefore.get(to) ?? []), { kind: "turn_end", key: e.eventKey, ts: e.ts, data: e.data }]);
  });
  return { endsBefore, hidden, stopped };
}

function updateOf(e: CanonicalEvent): Record<string, unknown> | null {
  return e.type === "acp.update" ? (e.data.update as Record<string, unknown>) : null;
}

/**
 * The records of a reply come after its end, since its machine reads them from the agent's conversation, and after the next
 * message when that one waited in the queue. Each has the time at which the agent wrote it (stream.md §8.2): a late one goes
 * before the first end or start of a turn that its machine told of at a later time.
 */
function inOrder(items: readonly RenderItem[]): readonly RenderItem[] {
  const out: RenderItem[] = [];
  /** The ends and starts of turns so far, with their place in `out`. */
  const marks: Array<{ at: number; event: CanonicalEvent }> = [];
  for (const item of items) {
    const e = item.event;
    let i = marks.length;
    if (e.type === "acp.update" && e.data.source === "transcript") {
      while (i > 0 && marks[i - 1]!.event.ts > e.ts && marks[i - 1]!.event.deviceId === e.deviceId) i--;
    }
    const at = marks[i]?.at ?? out.length;
    out.splice(at, 0, item);
    for (; i < marks.length; i++) marks[i]!.at++;
    if (e.type === "turn.started" || e.type === "turn.ended") marks.push({ at, event: e });
  }
  return out;
}

/** A message has one key from its first live piece to its record, also when a terminal first knew it by another id. */
const messageKey = (messageId: string, names: ReadonlyMap<string, string> | undefined): string => `msg:${names?.get(messageId) ?? messageId}`;

/** The blocks of the records alone. */
function fromRecords(records: readonly RenderItem[], names: ReadonlyMap<string, string> | undefined): ViewBlock[] {
  const items = inOrder(records);
  const out: ViewBlock[] = [];
  const tools = new Map<string, BlockOf<"tool">>();
  const perms = new Map<string, BlockOf<"permission">>();
  const elics = new Map<string, BlockOf<"elicitation">>();
  const compactions = new Map<string, BlockOf<"compaction">>();
  /** How many blocks a message has: a tool call in its middle splits it. */
  const pieces = new Map<string, number>();
  const tasks = new TaskList();
  const { endsBefore, hidden, stopped } = moveCuts(items);
  /** The line of a project that is getting ready. Its end takes its place; without one it goes with the turn that waited. */
  let making = null as BlockOf<"notice"> | null;
  /** The messages that waited for that. A move can give one to the next machine: its words stand where they stood first. */
  const waited = new Set<string>();

  // Prompts shown from `turn.started` hide the tailer's copy of the same prompt: matched by promptId, or, for a
  // continuation prompt (it has none), by its text, once.
  const viewerPrompts = new Set<string>();
  const continuationTexts: string[] = [];
  const waits = new Map<string, "here" | "left">();
  const waitsIn = new Map<string, string>();
  for (const { event: e } of items) {
    if (e.type === "turn.ended" && waitsIn.has(e.data.turnId)) {
      const promptId = waitsIn.get(e.data.turnId)!;
      if (e.data.stopReason === "handoff" || e.data.stopReason === "lease_lost") waits.set(promptId, "left");
      else waits.delete(promptId);
    }
    if (e.type !== "turn.started" || e.data.source === "terminal" || !e.data.prompt) continue;
    const promptId = e.data.promptId ?? e.data.waits;
    if (promptId) {
      viewerPrompts.add(promptId);
      if (e.data.waits) waitsIn.set(e.data.turnId, promptId);
      if (e.data.waits) waits.set(promptId, "here");
      else waits.delete(promptId);
    } else if (e.data.source === "continuation") {
      for (const b of e.data.prompt as AcpContentBlock[]) if (b.type === "text" && typeof b.text === "string") continuationTexts.push(b.text);
    }
  }

  const toolBlock = (id: string, ts: number) => {
    let b = tools.get(id);
    if (!b) {
      b = { kind: "tool", key: `tool:${id}`, ts, toolCallId: id, call: null, result: null, live: null, truncated: false, ...(stopped.has(id) ? { stopped: true } : {}) };
      tools.set(id, b);
      out.push(b);
    }
    return b;
  };

  for (const [i, { event: e }] of items.entries()) {
    if (making && (e.type === "turn.started" || e.type === "turn.ended" || e.type === "handoff")) {
      out.splice(out.indexOf(making), 1);
      making = null;
    }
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
            if (prev && prev.kind === "assistant" && prev.messageId === messageId) {
              prev.parts.push(part);
              prev.parts.sort((a, b) => a.n - b.n);
              prev.truncated ||= truncated;
            } else {
              const nth = (pieces.get(messageId) ?? 0) + 1;
              pieces.set(messageId, nth);
              const key = `${messageKey(messageId, names)}:0${nth > 1 ? `#${nth}` : ""}`;
              out.push({ kind: "assistant", key, ts: e.ts, messageId, parts: [part], live: false, truncated });
            }
            break;
          }
          case "tool_call": {
            const b = toolBlock(String(u.toolCallId ?? e.eventKey), e.ts);
            b.call = u;
            b.truncated ||= truncated;
            break;
          }
          case "tool_call_update": {
            const b = toolBlock(String(u.toolCallId ?? e.eventKey), e.ts);
            b.result = u;
            b.truncated ||= truncated;
            if (tasks.take(b.call, u)) out.push({ kind: "plan", key: `plan:${b.key}`, ts: e.ts, entries: tasks.entries, live: false });
            break;
          }
          case "plan":
            out.push({ kind: "plan", key: e.eventKey, ts: e.ts, entries: planEntries(u), live: false });
            break;
          case "notice": {
            const key = e.eventKey.replace(READY_STEP, "$1");
            const step = e.eventKey.slice(key.length);
            const b: BlockOf<"notice"> = { kind: "notice", key, ts: e.ts, severity: String(u.severity ?? "info"), title: String(u.title ?? ""), description: String(u.description ?? "") };
            const at = making?.key === key ? out.indexOf(making) : out.length;
            // What it made ready stays in the line, unless that has to say what went wrong.
            if (at < out.length && isReady(b)) b.description = [making?.description, b.description].filter(Boolean).join(". ");
            out[at] = b;
            if (step === ":begin") b.making = true;
            if (step) making = b.making ? b : null;
            break;
          }
          case "compaction_update": {
            const id = String(u.compactionId ?? e.eventKey);
            const b: BlockOf<"compaction"> = compactions.get(id) ?? { kind: "compaction", key: e.eventKey, ts: e.ts, summary: null };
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
              const nb: BlockOf<"compaction"> = { kind: "compaction", key: e.eventKey, ts: e.ts, summary: text };
              compactions.set(id, nb);
              out.push(nb);
            }
            break;
          }
          case "current_mode_update":
            out.push({ kind: "info", key: e.eventKey, ts: e.ts, text: `Mode: ${modeLabel(String(u.currentModeId ?? "")) ?? ""}` });
            break;
          default:
            break; // the title is in the top bar; usage_update and unknown variants render as nothing
        }
        break;
      }
      case "turn.started": {
        const promptId = e.data.promptId ?? e.data.waits ?? null;
        if (promptId && waited.has(promptId)) break;
        if (e.data.waits) waited.add(e.data.waits);
        if (e.data.source !== "terminal" && e.data.prompt && e.data.prompt.length > 0) {
          out.push({
            kind: "user",
            key: e.eventKey,
            ts: e.ts,
            blocks: e.data.prompt as AcpContentBlock[],
            source: e.data.source,
            truncated: isTruncated(e.data.truncated),
            promptId,
            ...(e.data.waits && waits.has(e.data.waits) && { waited: waits.get(e.data.waits) }),
          });
        } else if (e.data.source === "continuation") {
          out.push({ kind: "turn_start", key: e.eventKey, ts: e.ts, data: e.data });
        }
        break;
      }
      case "turn.ended":
        out.push({ kind: "turn_end", key: e.eventKey, ts: e.ts, data: e.data });
        break;
      case "permission.requested": {
        const b: BlockOf<"permission"> = { kind: "permission", key: e.eventKey, ts: e.ts, requested: e.data, resolved: null };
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
        const b: BlockOf<"elicitation"> = { kind: "elicitation", key: e.eventKey, ts: e.ts, requested: e.data, resolved: null };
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
  return out;
}

function lastIndex(blocks: readonly ViewBlock[], is: (b: ViewBlock) => boolean): number {
  for (let i = blocks.length - 1; i >= 0; i--) if (is(blocks[i]!)) return i;
  return -1;
}

const textOf = (b: BlockOf<"assistant">): string => b.parts.map((p) => (!p.thought && p.block.type === "text" ? p.block.text : "")).join("");

/**
 * The live state over the records: a live text joins the block of its message, a live tool call the row of its call.
 * What no record holds yet stands after them, in the order in which it was first seen: at the end, or for a reply that is
 * over `before` the message that came next.
 */
function withLive(records: readonly ViewBlock[], live: LiveState, before?: string): ViewBlock[] {
  const out = [...records];
  const added = new Map<string, ViewBlock>();
  const since = (key: string) => live.since.get(key) ?? 0;
  for (const [id, state] of live.tools) {
    const i = lastIndex(out, (b) => b.kind === "tool" && b.toolCallId === id);
    if (i >= 0) out[i] = { ...(out[i] as BlockOf<"tool">), live: state };
    else added.set(`tool:${id}`, { kind: "tool", key: `tool:${id}`, ts: since(`tool:${id}`), toolCallId: id, call: null, result: null, live: state, truncated: false });
  }
  if (live.plan) added.set("plan", { kind: "plan", key: before === undefined ? "live-plan" : `live-plan:${before}`, ts: since("plan"), entries: planEntries(live.plan), live: !live.over });
  for (const t of live.texts) {
    const key = messageKey(t.messageId, live.names);
    const part: Part = { n: Number.MAX_SAFE_INTEGER, thought: t.variant === "agent_thought_chunk", block: { type: "text", text: t.text } };
    const mine = added.get(key) as BlockOf<"assistant"> | undefined;
    if (mine) {
      added.set(key, { ...mine, parts: part.thought ? [part, ...mine.parts] : [...mine.parts, part] });
      continue;
    }
    // The record of a terminal's message can be here before the terminal says which one it is: it is not shown twice.
    if (t.terminal) {
      const i = lastIndex(out, (b) => b.kind === "assistant");
      if (i >= 0 && t.text.trim() !== "" && textOf(out[i] as BlockOf<"assistant">).trim() === t.text.trim()) continue;
    }
    const i = t.messageId ? lastIndex(out, (b) => b.kind === "assistant" && b.messageId === t.messageId) : -1;
    if (i >= 0) {
      const b = out[i] as BlockOf<"assistant">;
      out[i] = { ...b, parts: [...b.parts, part], live: !live.over };
    } else added.set(key, { kind: "assistant", key: `${key}:0`, ts: since(key), messageId: t.messageId, parts: [part], live: !live.over, truncated: false });
  }
  const rest: ViewBlock[] = [];
  for (const key of live.since.keys()) {
    const b = added.get(key);
    if (b) rest.push(b);
    added.delete(key);
  }
  rest.push(...added.values());
  // A turn that shows no message of its own, as a terminal's: its message comes with the records, and so does the reply before it.
  const at = before === undefined ? out.length : out.findIndex((b) => b.key === before);
  if (at >= 0) out.splice(at, 0, ...rest);
  return out;
}

function equal(a: unknown, b: unknown, depth: number): boolean {
  if (Object.is(a, b)) return true;
  if (depth === 0 || typeof a !== "object" || typeof b !== "object" || !a || !b) return false;
  if (Array.isArray(a) !== Array.isArray(b)) return false;
  const [x, y] = [a as Record<string, unknown>, b as Record<string, unknown>];
  const keys = Object.keys(x);
  return keys.length === Object.keys(y).length && keys.every((k) => equal(x[k], y[k], depth - 1));
}

/** Two blocks that show the same: a block, its parts, a part, its text. */
export const sameBlock = (a: ViewBlock, b: ViewBlock): boolean => a.kind === b.kind && equal(a, b, 4);

/** `next`, with every block that shows the same as in `before` replaced by that very object. */
function keepSame(next: ViewBlock[], before: readonly ViewBlock[]): ViewBlock[] {
  if (before.length === 0) return next;
  let old: Map<string, ViewBlock> | null = null;
  let changed = next.length !== before.length;
  const out = next.map((b, i) => {
    if (b === before[i]) return b;
    old ??= new Map(before.map((x) => [x.key, x]));
    const was = old.get(b.key);
    const kept = was && sameBlock(was, b) ? was : b;
    if (kept !== before[i]) changed = true;
    return kept;
  });
  return changed ? out : (before as ViewBlock[]);
}

/** The blocks of records that have not changed: a live piece only adds to them. */
const built = new WeakMap<readonly RenderItem[], { blocks: ViewBlock[]; names: number }>();

/** `before` is what the page shows now: blocks that did not change are taken from it. */
export function buildChat(items: RenderItem[], live: LiveState | null, before: readonly ViewBlock[] = []): ViewBlock[] {
  const names = live?.names.size ?? 0;
  let chat = built.get(items);
  if (!chat || chat.names !== names) {
    chat = { blocks: keepSame(fromRecords(items, live?.names), before), names };
    built.set(items, chat);
  }
  const left = live?.left ?? [];
  const quiet = !live || (live.texts.length === 0 && live.tools.size === 0 && !live.plan && left.length === 0);
  if (quiet) return before.length === 0 || before === chat.blocks ? chat.blocks : keepSame(chat.blocks, before);
  const over = left.reduce<ViewBlock[]>((blocks, l) => withLive(blocks, l.live, l.before), chat.blocks);
  return keepSame(withLive(over, live), before);
}
