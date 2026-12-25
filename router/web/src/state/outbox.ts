import type { PromptContentBlock, QueuedPrompt, SessionDetail, SessionSummary } from "../contract.ts";
import { describeError, isApiError } from "../api/errors.ts";
import { sessionsApi } from "../api/routes.ts";
import { isCancelled, withStepUp } from "../auth/stepUp.ts";
import { idempotencyKey } from "../lib/ulid.ts";
import { toast, whenSignedOut } from "./app.ts";
import { Attachments } from "./attach.ts";
import type { BlockOf, ViewBlock } from "./chatView.ts";
import { shownPrompt } from "./prompt.ts";
import { isTurnRunning } from "./sessionActions.ts";
import { createStore, useStore, type Store } from "./store.ts";

// What is typed in a session and what has left it. A prompt shows the moment Send is pressed: as a message in the chat,
// or over the box while another reply is running. It keeps that place and its key when the hub has it and when its
// record comes, so nothing on the page moves. One that did not arrive says so and is sent again under the same key: the
// hub takes it once (files-api.md §4). All of it is in this page's memory only.

export interface Outgoing {
  /** Its idempotency key, and the name the page knows it by. */
  key: string;
  text: string;
  attachments: Attachments;
  /** What the hub gets; null until the photos and files are there. */
  content: PromptContentBlock[] | null;
  state: "sending" | "sent" | "failed";
  problem: string | null;
  promptId: string | null;
  at: number;
  /** Another reply was running: it waits over the box. */
  waits: boolean;
  /** The last block of the chat when it was sent: its own record comes after it. */
  after: string | null;
  /** The session it went to before another agent went on, whose answer never came: the hub may have it there. */
  first?: string | undefined;
}

export interface Draft {
  text: string;
  out: Outgoing[];
}

export interface SessionBox {
  store: Store<Draft>;
  attachments: Attachments;
  /** By prompt id, the key a prompt was first shown under. */
  shownAs: Map<string, string>;
  /** What "Start and send" may have sent while the box still has it: the same goes out again under the same key. */
  tried?: ({ key: string; of: string; content: PromptContentBlock[] } & Pick<Outgoing, "first">) | undefined;
  /** The session with which another agent goes on, once the page went there. */
  next?: string;
}

const boxes = new Map<string, SessionBox>();

whenSignedOut(() => {
  for (const b of boxes.values()) {
    b.attachments.clear();
    for (const o of b.store.get().out) o.attachments.clear();
  }
  boxes.clear();
});

export function boxOf(sessionId: string): SessionBox {
  let b = boxes.get(sessionId);
  if (!b) boxes.set(sessionId, (b = { store: createStore<Draft>({ text: "", out: [] }), attachments: new Attachments(), shownAs: new Map() }));
  return b;
}

export const useDraft = (sessionId: string): string => useStore(boxOf(sessionId).store, (s) => s.text);
export const useOutgoing = (sessionId: string): Outgoing[] => useStore(boxOf(sessionId).store, (s) => s.out);

export function setDraft(sessionId: string, text: string): void {
  boxOf(sessionId).store.set({ text });
}

function change(sessionId: string, key: string, patch: Partial<Outgoing>): void {
  boxOf(sessionId).store.set((s) => ({ out: s.out.map((o) => (o.key === key ? { ...o, ...patch } : o)) }));
}

export function dropOutgoing(sessionId: string, key: string): void {
  const { store } = boxOf(sessionId);
  store.get().out.find((o) => o.key === key)?.attachments.clear();
  store.set((s) => ({ out: s.out.filter((o) => o.key !== key) }));
}

/** Puts words back into the box, over what is typed there now. */
export function giveBack(sessionId: string, text: string): void {
  boxOf(sessionId).store.set((s) => ({ text: [text, s.text].filter((t) => t.trim()).join("\n\n") }));
}

/** Takes a prompt that did not leave back into the box, with its photos and files. */
export function editOutgoing(sessionId: string, o: Outgoing): void {
  const b = boxOf(sessionId);
  o.attachments.moveTo(b.attachments);
  b.store.set((s) => ({ out: s.out.filter((x) => x.key !== o.key) }));
  giveBack(sessionId, o.text);
}

/** Another agent goes on in a session of its own (handoff.md §13): what is typed goes along, and what did not leave. */
export function carryBox(from: string, to: string): void {
  const b = boxes.get(from);
  if (!b) return;
  const { text, out } = b.store.get();
  const failed = out.filter((o) => o.state === "failed").map((o) => ({ ...o, first: o.first ?? from }));
  b.attachments.moveTo(boxOf(to).attachments);
  boxOf(to).store.set((s) => ({ out: [...s.out, ...failed] }));
  if (b.tried) boxOf(to).tried = { ...b.tried, first: b.tried.first ?? from };
  b.tried = undefined;
  b.next = to;
  giveBack(to, text);
  b.store.set({ text: "", out: out.filter((o) => o.state !== "failed") });
}

export type Sendable = Pick<SessionSummary, "sessionId" | "state" | "spaceId" | "cwd" | "lease" | "stateSync">;

/** What stands in a box: its words, and which photos and files. */
export const inBox = (b: SessionBox): string => JSON.stringify([b.store.get().text, b.attachments.list.map((a) => a.id)]);

/** Sends what is in the box, which is empty at once. `after` is the key of the chat's last block, `waits` for a running reply. */
export function send(session: Sendable, text: string, { after = null, waits = false }: { after?: string | null; waits?: boolean } = {}): Promise<void> {
  const b = boxOf(session.sessionId);
  const tried = b.tried?.of === inBox(b) ? b.tried : undefined;
  b.tried = undefined;
  const o: Outgoing = {
    key: tried?.key ?? idempotencyKey(),
    text,
    attachments: b.attachments.moveTo(new Attachments()),
    content: tried?.content ?? null,
    state: "sending",
    problem: null,
    promptId: null,
    at: Date.now(),
    waits,
    after,
    first: tried?.first,
  };
  b.store.set((s) => ({ text: "", out: [...s.out, o] }));
  return deliver(session, o);
}

export function sendAgain(session: Sendable, o: Outgoing): Promise<void> {
  change(session.sessionId, o.key, { state: "sending", problem: null });
  return deliver(session, { ...o, state: "sending", problem: null });
}

async function deliver(session: Sendable, o: Outgoing): Promise<void> {
  const { sessionId: id, spaceId } = session;
  try {
    const content = o.content ?? (await o.attachments.finish(o.text, spaceId ? { spaceId, dir: session.cwd } : null));
    if (!o.content) change(id, o.key, { content });
    // Only its computer has this session's own state: the hub asks for it first (files-api.md §10.4).
    if (session.lease === null && session.stateSync === "metadata") await sessionsApi.resume(id);
    // Only a prompt that changes plugins or Claude's settings needs the passkey (files-api.md §10.6).
    const res = await withStepUp(() => sessionsApi.prompt(o.first ?? id, o.key, content), { reason: "Change Claude's plugins or settings", precheck: false });
    if (o.first !== undefined) return dropOutgoing(id, o.key); // the hub had it since then, and shows it itself
    boxOf(id).shownAs.set(res.prompt.promptId, o.key);
    change(id, o.key, { state: "sent", promptId: res.prompt.promptId });
  } catch (e) {
    const next = isApiError(e, "invalid_state") && e.details.state === "not_current" ? e.details.sessionId : null;
    if (typeof next === "string") {
      // Another agent has just gone on: it is for that one, under the same key.
      const now = { ...(boxOf(id).store.get().out.find((x) => x.key === o.key) ?? o), first: undefined };
      boxOf(id).store.set((s) => ({ out: s.out.filter((x) => x.key !== o.key) }));
      boxOf(next).store.set((s) => ({ out: [...s.out, now] }));
      return deliver({ ...session, sessionId: next, stateSync: "full" }, now);
    }
    if (isCancelled(e)) editOutgoing(id, o);
    else change(id, o.key, { state: "failed", problem: describeError(e) });
    const goesOn = boxOf(id).next;
    if (goesOn !== undefined) carryBox(id, goesOn); // the page left this one while it was on its way
  }
}

const sameText = (o: Outgoing, blocks: BlockOf<"user">["blocks"] | PromptContentBlock[]): boolean => shownPrompt(blocks).text === shownPrompt([{ type: "text", text: o.text }]).text;

export interface Arranged {
  /** Prompts of this page that stand in the chat and have no record there yet. */
  chat: Outgoing[];
  /** What waits over the box: the hub's queue, and prompts that are on their way into it. */
  queue: Array<{ key: string; item: QueuedPrompt | null; own: Outgoing | null }>;
  /** Prompts whose record is in the chat: nothing holds them any more. */
  done: Outgoing[];
  /** Blocks of the chat that wait over the box again, or were taken out there: their machine went while it got their project ready. */
  back: string[];
}

/**
 * Where each prompt stands. The socket may be faster than the answer to Send: a prompt is known by its id once the hub
 * has said it, and before that by its text, in what came after it was sent. `starts`: its machine starts the agent for it
 * right now (state/moves.ts `startingOn`), so that it is in the hub's queue for a moment and yet waits for nothing.
 */
export function arrange(out: readonly Outgoing[], blocks: readonly ViewBlock[], detail: (Pick<SessionDetail, "queue" | "state"> & Partial<Pick<SessionDetail, "currentTurn">>) | null, shownAs: Map<string, string>, starts = false): Arranged {
  const queue = detail?.queue ?? [];
  const busy = detail !== null && isTurnRunning(detail);
  const held = detail !== null && !starts && (detail.state === "paused" || detail.state === "handoff" || detail.state === "error");
  const res: Arranged = { chat: [], queue: [], done: [], back: [] };
  const taken = new Set<string>();
  const rows = new Map<string, Outgoing>();
  for (const o of out) {
    const from = o.after === null ? 0 : blocks.findIndex((b) => b.key === o.after) + 1;
    const record = blocks.slice(from).find((b): b is BlockOf<"user"> => b.kind === "user" && !!b.promptId && !taken.has(b.promptId) && (b.promptId === o.promptId || (o.promptId === null && o.state === "sending" && sameText(o, b.blocks))));
    if (record) {
      taken.add(record.promptId!);
      shownAs.set(record.promptId!, o.key);
      res.done.push(o);
      continue;
    }
    const item = queue.find((q) => !taken.has(q.promptId) && (q.promptId === o.promptId || (o.promptId === null && o.state === "sending" && sameText(o, q.content))));
    if (item) taken.add(item.promptId);
    // While nothing runs it is the next message of the chat. A session that waits for a machine keeps it over the box.
    if (item && (o.waits || held)) rows.set(item.promptId, o);
    else if (o.waits && o.state !== "failed" && (busy || held)) res.queue.push({ key: o.key, item: null, own: o });
    else res.chat.push(o);
  }
  const mine = res.queue;
  res.queue = [];
  for (const q of queue) {
    const own = rows.get(q.promptId) ?? null;
    const said = blocks.find((b) => b.kind === "user" && b.waited && b.promptId === q.promptId);
    if (own) res.queue.push({ key: own.key, item: q, own });
    else if (!taken.has(q.promptId) && (!said || busy || held)) res.queue.push({ key: shownAs.get(q.promptId) ?? q.promptId, item: q, own: null });
    else continue;
    if (said) res.back.push(said.key);
  }
  res.queue.push(...mine);
  // The page can hear of a reply before the start of it is in the conversation.
  const runs = detail?.currentTurn?.promptId;
  if (detail) for (const b of blocks) if (b.kind === "user" && b.waited === "left" && b.promptId !== runs && !queue.some((q) => q.promptId === b.promptId)) res.back.push(b.key);
  return res;
}

/** Takes a prompt out of the hub's queue; `own` is this page's copy of it. False when it is too late: the machine has it. */
export async function unqueue(sessionId: string, promptId: string, own: Outgoing | null = null): Promise<boolean> {
  try {
    await sessionsApi.deleteQueued(sessionId, promptId);
    if (own) dropOutgoing(sessionId, own.key);
    return true;
  } catch (e) {
    if (isApiError(e, "invalid_state")) toast("It is on its way to the machine already.");
    else if (isApiError(e, "not_found")) toast("It is not in the queue any more.");
    else throw e;
    return false;
  }
}
