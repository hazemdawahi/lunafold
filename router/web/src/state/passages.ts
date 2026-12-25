import type { AcpContentBlock, AgentKind } from "../contract.ts";
import { sameBlock, type BlockOf, type ViewBlock } from "./chatView.ts";
import { turnEndWords } from "./chatWords.ts";
import type { Outgoing } from "./outbox.ts";
import { textPrompt } from "./prompt.ts";
import { isPlanStep, stepOf, type StepGroup, type ToolBlock } from "./steps.ts";

// A chat as passages: a message of yours, or one of the agent's with everything it did until its next one. A passage is
// one item of the scroller. Its key is its message's, so it stays the same while a reply is written, when its record
// comes and when older messages are put before it.

export interface Steps {
  kind: "steps";
  key: string;
  group: StepGroup;
  tools: ToolBlock[];
}

/** A prompt of this page whose record is not there yet (state/outbox.ts). */
export interface Leaving {
  kind: "leaving";
  key: string;
  blocks: AcpContentBlock[];
  o: Outgoing;
}

/** From here on it is another agent (state/earlier.ts). */
export interface GoesOn {
  kind: "goes_on";
  key: string;
  agent: AgentKind;
}

export type Shown = Exclude<ViewBlock, ToolBlock> | Steps | Leaving | GoesOn;

export interface Passage {
  key: string;
  /** Begins with a message. The first passage of a page may be the rest of one whose message is not loaded. */
  whole: boolean;
  items: Shown[];
}

export interface PassageOptions {
  /** Tool calls that wait for an answer whose card does not stand in the history (SessionDetail.permissions, elicitations). */
  asking?: ReadonlySet<string>;
  /** The key a message was first shown under, by its block's key: a prompt that was sent from this page. */
  keys?: ReadonlyMap<string, string>;
}

const begins = (b: ViewBlock): boolean => b.kind === "user" || b.kind === "assistant";

/** By the call it is about, the newest request for a permission. */
function requestsByCall(blocks: readonly ViewBlock[]): Map<string, BlockOf<"permission">> {
  const asks = new Map<string, BlockOf<"permission">>();
  for (const b of blocks) if (b.kind === "permission" && b.requested.toolCall?.toolCallId) asks.set(b.requested.toolCall.toolCallId, b);
  return asks;
}

/** Tool calls that a question of the agent's stands for: its card has the question, and then the answer. */
function questionCalls(blocks: readonly ViewBlock[]): Set<string> {
  const calls = new Set<string>();
  for (const b of blocks) if (b.kind === "elicitation" && b.requested.toolCallId) calls.add(b.requested.toolCallId);
  return calls;
}

/** One plan for each turn: it stands where the first one came and says what the newest one does. */
function plansByTurn(blocks: readonly ViewBlock[]): Map<ViewBlock, BlockOf<"plan">> {
  const plans = new Map<ViewBlock, BlockOf<"plan">>();
  let turn = "start";
  let first: ViewBlock | null = null;
  for (const b of blocks) {
    if (b.kind === "user" || b.kind === "turn_start") {
      turn = b.key;
      first = null;
    } else if (b.kind === "plan") {
      first ??= b;
      plans.set(first, { ...b, key: `plan:${turn}` });
    }
  }
  return plans;
}

/** The turns that ended because somebody stopped them: the agent's own note about it says the same again. */
function stoppedNotes(blocks: readonly ViewBlock[]): Set<ViewBlock> {
  const notes = new Set<ViewBlock>();
  let note: ViewBlock | null = null;
  for (const b of blocks) {
    if (b.kind === "user" || b.kind === "turn_start") note = null;
    else if (b.kind === "notice" && b.title === "Interrupted" && b.key.startsWith("sys:")) note = b;
    else if (b.kind === "turn_end" && note && (b.data.stopReason === "cancelled" || b.data.stopReason === "interrupted")) notes.add(note);
  }
  return notes;
}

const sameItem = (a: Shown, b: Shown): boolean => {
  if (a === b) return true;
  if (a.kind === "steps") return b.kind === "steps" && a.key === b.key && a.tools.length === b.tools.length && a.tools.every((t, i) => t === b.tools[i]);
  return a.kind !== "leaving" && a.kind !== "goes_on" && b.kind !== "leaving" && b.kind !== "goes_on" && b.kind !== "steps" && sameBlock(a, b);
};

const leaving = new WeakMap<Outgoing, Passage>();

/** The passage of a prompt that has just left: its record takes its place, under the same key. */
export function leavingPassage(o: Outgoing): Passage {
  let p = leaving.get(o);
  if (!p) leaving.set(o, (p = { key: o.key, whole: true, items: [{ kind: "leaving", key: o.key, blocks: o.content ?? textPrompt(o.text.trimEnd()), o }] }));
  return p;
}

const called = new WeakMap<ToolBlock, ToolBlock>();

/** The owner said no, or nobody answered: the call was not done. */
function refused({ requested, resolved }: BlockOf<"permission">): boolean {
  const outcome = resolved?.outcome;
  if (outcome?.outcome !== "selected") return outcome !== undefined;
  const options = Array.isArray(requested.options) ? requested.options : [];
  return options.find((o) => o.optionId === outcome.optionId)?.kind.startsWith("reject") ?? false;
}

/**
 * A call with what its request said of it, and whether it was allowed: the record of a call that had to ask can come
 * without its name and input.
 */
function withRequest(b: ToolBlock, ask: BlockOf<"permission">): ToolBlock {
  const no = refused(ask);
  if (!no && b.call?.title && b.call.kind) return b;
  let whole = called.get(b);
  if (!whole) called.set(b, (whole = { ...b, call: { ...ask.requested.toolCall, status: undefined, ...b.call, ...(no ? { refused: true } : {}) } }));
  return whole;
}

export function passagesOf(blocks: readonly ViewBlock[], before: readonly Passage[] = [], { asking, keys }: PassageOptions = {}): Passage[] {
  const asks = requestsByCall(blocks);
  const questions = questionCalls(blocks);
  const plans = plansByTurn(blocks);
  const notes = stoppedNotes(blocks);
  const calls = new Map<string, ToolBlock>();
  for (const b of blocks) if (b.kind === "tool" && asks.has(b.toolCallId)) calls.set(b.toolCallId, b);

  const out: Passage[] = [];
  let at: Passage | null = null;
  const put = (b: ViewBlock) => {
    if (!at || begins(b)) out.push((at = { key: keys?.get(b.key) ?? b.key, whole: begins(b), items: [] }));
    if (b.kind !== "tool") {
      at.items.push(b);
      return;
    }
    const { group } = stepOf(b);
    const last = at.items[at.items.length - 1];
    if (last?.kind === "steps" && last.group === group) last.tools.push(b);
    else at.items.push({ kind: "steps", key: `steps:${b.key}`, group, tools: [b] });
  };
  for (const b of blocks) {
    switch (b.kind) {
      case "tool":
        // Its card shows the call while it asks; the row comes after the answer. A question has its card alone.
        if (!asks.has(b.toolCallId) && !asking?.has(b.toolCallId) && !questions.has(b.toolCallId) && !(plans.size > 0 && isPlanStep(b))) put(b);
        break;
      case "permission": {
        put(b);
        const call = calls.get(b.requested.toolCall?.toolCallId ?? "");
        if (b.resolved && call && asks.get(call.toolCallId) === b) put(withRequest(call, b));
        break;
      }
      case "plan": {
        const plan = plans.get(b);
        if (plan) put(plan);
        break;
      }
      case "turn_end":
        if (turnEndWords(b.data)) put(b);
        break;
      case "notice":
        if (!notes.has(b)) put(b);
        break;
      default:
        put(b);
    }
  }

  // What has not changed is the same object as before: the page does not draw it again.
  const old = new Map(before.map((p) => [p.key, p]));
  let changed = out.length !== before.length;
  const kept = out.map((p, i) => {
    const was = old.get(p.key);
    if (was) {
      const mine = new Map(was.items.map((x) => [x.key, x]));
      p.items = p.items.map((x) => {
        const w = mine.get(x.key);
        return w && sameItem(w, x) ? w : x;
      });
      if (was.whole === p.whole && was.items.length === p.items.length && p.items.every((x, k) => x === was.items[k])) p = was;
    }
    if (p !== before[i]) changed = true;
    return p;
  });
  return changed ? kept : (before as Passage[]);
}

/** The notice that a machine writes in place of the text the new agent got (contracts/agent-profiles.md §7). */
const HANDED_OVER = "Conversation handed over as text";
/** How the message begins that tells the new agent to go on when the owner wrote none (app/internal/handover). */
const GO_ON = "Lunafold changed the agent of this conversation";

/** The line "Goose goes on from here." says both already. */
export function withoutHandover(blocks: ViewBlock[]): ViewBlock[] {
  const told = (b: ViewBlock) =>
    b.kind === "notice" ? b.title === HANDED_OVER : b.kind === "user" && b.source === "continuation" && b.blocks.some((c) => c.type === "text" && c.text.startsWith(GO_ON));
  return blocks.some(told) ? blocks.filter((b) => !told(b)) : blocks;
}

/** What stands between two sessions of a conversation: "Goose goes on from here." */
export const goesOn = (sessionId: string, agent: AgentKind): Passage => ({ key: `${sessionId}:goes-on`, whole: true, items: [{ kind: "goes_on", key: `${sessionId}:goes-on`, agent }] });
