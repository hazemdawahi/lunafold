import { D, type AcpContentBlock, type CanonicalEvent, type PromptContentBlock, type QueuedPrompt, type SessionDetail, type SessionSummary } from "../contract.ts";
import { ApiError, describeError, isApiError } from "../api/errors.ts";
import { sessionsApi } from "../api/routes.ts";
import { isCancelled, withStepUp } from "../auth/stepUp.ts";
import { serverClock } from "../lib/clock.ts";
import { idempotencyKey } from "../lib/ulid.ts";
import { app, toast, whenSignedOut } from "./app.ts";
import { Attachments } from "./attach.ts";
import type { BlockOf, ViewBlock } from "./chatView.ts";
import { shownPrompt } from "./prompt.ts";
import { claim, forgetTap, holding, holdTap, leaveTap, lookAgain, noteContent, outlives, sendTap, TapOver, type Tap } from "./sending.ts";
import { isTurnRunning } from "./sessionActions.ts";
import { createStore, useStore, type Store } from "./store.ts";

// What is typed in a session and what has left it. A prompt shows the moment Send is pressed: as a message in the chat,
// or over the box while another reply is running. It keeps that place and its key when the hub has it and when its
// record comes, so nothing on the page moves. It is sent until the hub has it, also by the next page after this one was
// closed (sending.ts), always under the same key: the hub takes it once (files-api.md §4). One that the hub refused says so.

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
  /** The words are of a message that never left: when it was written, and its keys in the browser. */
  wrote?: { at: number; keys: string[] } | null;
}

export interface SessionBox {
  store: Store<Draft>;
  attachments: Attachments;
  /** By prompt id, the key a prompt was first shown under. */
  shownAs: Map<string, string>;
  /** What a page that closed during "Start and send" may have sent while the box still has it: the same goes out again under the same key. */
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
export const useWrote = (sessionId: string): Draft["wrote"] => useStore(boxOf(sessionId).store, (s) => s.wrote);
export const useOutgoing = (sessionId: string): Outgoing[] => useStore(boxOf(sessionId).store, (s) => s.out);

export function setDraft(sessionId: string, text: string): void {
  boxOf(sessionId).store.set(text === "" ? { text, wrote: null } : { text });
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
  void forgetTap(o.key); // one that waits for the hub's next free day is still in the browser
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
  b.store.set((s) => ({ text: "", wrote: null, out: [...s.out, o] }));
  return deliver(session, o);
}

export function sendAgain(session: Sendable, o: Outgoing): Promise<void> {
  change(session.sessionId, o.key, { state: "sending", problem: null });
  return deliver(session, { ...o, state: "sending", problem: null });
}

/** Its photos and files, once they are with the hub. What fails there is told, not tried again: a file could be there twice. */
async function finished(o: Outgoing, session: Sendable): Promise<PromptContentBlock[]> {
  try {
    return await o.attachments.finish(o.text, session.spaceId ? { spaceId: session.spaceId, dir: session.cwd } : null);
  } catch (e) {
    throw e instanceof ApiError ? new ApiError(e.status, { code: e.code, message: e.message, details: e.details, retryable: false }) : e;
  }
}

/** `again`: an earlier page has sent it, or may have. */
async function deliver(session: Sendable, o: Outgoing, again = false): Promise<void> {
  const id = session.sessionId;
  let { content } = o;
  const call = async (once: boolean) => {
    if (!content) {
      content = await finished(o, session);
      change(id, o.key, { content });
      void noteContent(o.key, content);
    }
    const whole = content;
    // Only its computer has this session's own state: the hub asks for it first (files-api.md §10.4).
    if (session.lease === null && session.stateSync === "metadata") await sessionsApi.resume(id);
    const prompt = () => sessionsApi.prompt(o.first ?? id, o.key, whole, outlives(whole));
    // Only a prompt that changes plugins or Claude's settings needs the passkey (files-api.md §10.6), and only a tap asks for it.
    return once ? prompt() : withStepUp(prompt, { reason: "Change Claude's plugins or settings", precheck: false });
  };
  const { text, after, waits, first } = o;
  try {
    const res = await sendTap({ id: o.key, sessionId: id, at: o.at, message: { text, content, after, waits, first } }, { life: D.idempotencyTtlMs, again, call });
    if (res === null) return dropOutgoing(id, o.key); // another tab has sent it, and the hub shows it itself
    if (o.first !== undefined) return dropOutgoing(id, o.key); // the hub had it since then, and shows it itself
    boxOf(id).shownAs.set(res.prompt.promptId, o.key);
    change(id, o.key, { state: "sent", promptId: res.prompt.promptId });
  } catch (e) {
    if (!boxes.has(id)) return; // signed out: the words are nobody's any more
    const next = isApiError(e, "invalid_state") && e.details.state === "not_current" ? e.details.sessionId : null;
    if (typeof next === "string") {
      // Another agent has just gone on: it is for that one, under the same key.
      const now = { ...(boxOf(id).store.get().out.find((x) => x.key === o.key) ?? o), first: undefined };
      boxOf(id).store.set((s) => ({ out: s.out.filter((x) => x.key !== o.key) }));
      boxOf(next).store.set((s) => ({ out: [...s.out, now] }));
      return deliver({ ...session, sessionId: next, stateSync: "full" }, now);
    }
    if (isCancelled(e)) {
      editOutgoing(id, o);
      if (e instanceof TapOver) boxOf(id).store.set({ wrote: { at: o.at, keys: [] } });
    } else change(id, o.key, { state: "failed", problem: describeError(e) });
    const goesOn = boxOf(id).next;
    if (goesOn !== undefined) carryBox(id, goesOn); // the page left this one while it was on its way
  }
}

const saidIn = (e: CanonicalEvent): readonly AcpContentBlock[] =>
  e.type === "turn.started" ? (e.data.prompt ?? []) : e.type === "acp.update" && e.data.update.sessionUpdate === "user_message_chunk" ? [e.data.update.content as AcpContentBlock] : [];

/** Whether the hub had a message all the time, and only its answer got lost: it waits there, or it is in the conversation. */
async function arrived(id: string, m: Pick<Outgoing, "text" | "at">): Promise<boolean> {
  if ((await sessionsApi.get(id)).queue.some((q) => sameText(m, q.content))) return true;
  const tapped = serverClock.now() - (Date.now() - m.at);
  let older = {};
  for (let i = 0; i < D.webTapLookPagesMax; i++) {
    const { events, firstSeq, hasMoreBefore } = await sessionsApi.events(id, { limit: D.eventsPageMax, ...older });
    if (events.some((e) => e.ts >= tapped && sameText(m, saidIn(e)))) return true;
    if (!hasMoreBefore || events.some((e) => e.ts < tapped)) return false;
    older = { beforeSeq: firstSeq };
  }
  return false;
}

/**
 * A message that an earlier page of this browser has left, or that another tab could not send. It goes on its way again.
 * One from a day ago, or whose photo never reached the hub, is not sent: its words are back in the box, if the hub has none of it.
 */
export async function takeUpMessage({ id: key, sessionId, at, message }: Tap): Promise<void> {
  const { text, content, after, waits, first } = message!;
  const { store } = boxOf(sessionId);
  if (store.get().out.some((o) => o.key === key)) return;
  if (!content || Date.now() - at >= D.idempotencyTtlMs) {
    if (!holdTap(key)) return;
    const left = await claim(key, at);
    if (left !== 0) leaveTap(key);
    if (left === null) return;
    // Another tab may still be at its photo.
    if (left > 0) return void setTimeout(lookAgain, left);
    try {
      if (content && (await holding(key, at, arrived(first ?? sessionId, { text, at })))) return void forgetTap(key);
    } catch (e) {
      if (isApiError(e) && e.retryable) {
        leaveTap(key);
        return void setTimeout(lookAgain, Math.max(D.webRequestTimeoutMs, e.retryAfterMs ?? 0));
      }
    }
    giveBack(sessionId, text);
    return store.set((s) => ({ wrote: { at, keys: [...(s.wrote?.keys ?? []), key] } }));
  }
  const o: Outgoing = { key, text, attachments: new Attachments(), content, state: "sending", problem: null, promptId: null, at, waits, after, first };
  store.set((s) => ({ out: [...s.out, o] }));
  await deliver(app.get().sessions[sessionId] ?? { sessionId, state: "idle", spaceId: "", cwd: "", lease: null, stateSync: "full" }, o, true);
  const failed = boxes.get(sessionId)?.store.get().out.find((x) => x.key === key && x.state === "failed");
  if (failed) toast(`Not sent. ${failed.problem}`, "error");
}

/** The words are on the screen again: from here on they are like any that are typed. */
export function seenWrote(keys: readonly string[]): void {
  for (const key of keys) void forgetTap(key);
}

const sameText = (o: Pick<Outgoing, "text">, blocks: readonly AcpContentBlock[]): boolean => shownPrompt(blocks).text === shownPrompt([{ type: "text", text: o.text }]).text;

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
