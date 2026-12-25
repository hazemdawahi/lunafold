// Another agent goes on with a conversation (handoff.md §13, D-739). A change is a new session of the other agent; the old
// one stays the current one until the new one has answered. How far a change is stands in the old session's record
// (`changing`), and each step looks only at what is stored, so it can be done again by whoever wakes next. `evaluate` does
// the next step.
import { DEFAULT_SESSION_MODE, DEFAULTS, ERROR_CODES, PROJECT_DEFAULTS, type AgentKind, type ErrorCode, type HandoverFrom, type HandoverStint, type QueuedPrompt } from "../../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { newId } from "../../lib/ids.ts";
import { isRecord } from "../../lib/json.ts";
import { lacks as refusal, ownerAnswers, phoneModes } from "../agents.ts";
import type { StoredDevice } from "../devices.ts";
import { checksYes, modeAllowed, needsYes, yesCovers } from "../owner-yes.ts";
import { homeOf, messageOf, newSessionRec, type Changing, type SessionRec } from "./model.ts";
import type { Lacks, Sessions } from "./sessions.ts";

/** What the new agent says or does by itself: with the first of them it has answered. */
const WORDS = new Set<unknown>(["agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update"]);
export const isWord = (update: unknown): boolean => isRecord(update) && WORDS.has(update["sessionUpdate"]);

/** The new session of a change, or its request while the agent did not start yet. */
export function newOne(ss: Sessions, id: string | undefined): SessionRec | null {
  const r = id === undefined ? null : ss.get(id);
  return ss.get(r?.request?.sessionId ?? "") ?? r;
}

/** The session of the conversation that a person sees. */
export function currentOf(ss: Sessions, s: SessionRec): SessionRec {
  let at = s;
  for (let n = ss.get(at.continuedBy ?? ""); n !== null; n = ss.get(at.continuedBy ?? "")) at = n;
  return at;
}

/** All sessions of the conversation, the given one alone when its agent was never changed. */
export function conversationOf(ss: Sessions, s: SessionRec): SessionRec[] {
  return s.conversationId === undefined ? [s] : ss.store.list().filter((x) => x.conversationId === s.conversationId);
}

/** Why an agent cannot go on with `s` on `d` now; null when it can. `picked`: the owner asks for it, which starts a server that is off. */
export function cannotGoOn(ss: Sessions, s: SessionRec, kind: AgentKind, d: StoredDevice | null, at: number, picked = false): FilesError | null {
  if (d?.kind === "machine" || (d === null && s.staysInCloud === true)) {
    const away = ss.machineAway(at, picked) ?? (ss.host.machine.budgetExceeded(at) ? "budget_exceeded" : null);
    if (away !== null) return new FilesError("machine_unavailable", "the machine cannot take the session now", { deviceId: d?.deviceId ?? null, reason: away });
  }
  if (d === null || (d.kind === "laptop" && !ss.present(d, at))) return new FilesError("laptop_not_present", "the laptop is not present");
  const lack = ss.lackAtStart(d, kind, at, true);
  return lack === null ? null : refusal(d, lack);
}

/** The own server of the session's place stops, is off or starts. What waits for it waits on, a change too (modes.md §8.1). */
export function waitsForServer(ss: Sessions, s: SessionRec): boolean {
  const d = ss.place(s);
  return d?.kind === "machine" && ss.host.orders.pick(d.deviceId) !== "runs";
}

/**
 * Nothing was said in it: its agent had no message yet (`wordless`), or a page started it without one and no reply ran since.
 * One whose message was in its agent's file as it let go has a conversation (environment.md §10.1).
 */
const silent = (ss: Sessions, s: SessionRec): boolean =>
  ss.transcript(s) === null && (s.wordless === true || (s.createdFrom !== null && !ss.events.keys(s.sessionId, "turn:", null, 1).keys.length));

/**
 * What has to go up before the new agent can start on `d`: the device that has it, which can be `d` itself, and whether that
 * one can send it now. Null when there is nothing. An agent on another device needs all of the session (modes.md §4), any
 * other one the end of the conversation, which it reads in the router.
 */
export function unsent(ss: Sessions, s: SessionRec, d: StoredDevice, at: number): { from: StoredDevice | null; asks: boolean } | null {
  const none = silent(ss, s);
  const rest = none && (s.behind == null || s.behind === d.deviceId) ? null : ss.lacks(s, d, at);
  if (rest?.kind === "wait") return { from: rest.from, asks: true };
  if (rest !== null) return { from: ss.host.devices.get(s.behind ?? s.registeredByDeviceId ?? ""), asks: false };
  return none ? null : ss.unread(s, at);
}

/** `lacks` for a change, before the server `d` starts for it: what only `d` has comes once it is on. */
export function changeLacks(ss: Sessions, s: SessionRec, d: StoredDevice, at: number): Lacks | null {
  const rest = unsent(ss, s, d, at);
  if (rest === null || rest.from?.deviceId === d.deviceId) return null;
  return rest.asks ? { kind: "wait", device: d, from: rest.from! } : { kind: "paused", reason: "state_unavailable" };
}

/**
 * The mode in which the agent starts: the owner's for new sessions, when he answers in it or his yes stands, else the first
 * that the device names (files-api.md §10.10): the tap on the change is no passkey.
 */
function modeOf(ss: Sessions, d: StoredDevice, kind: AgentKind): string {
  const phone = phoneModes(d, kind);
  const first = phone?.[0] ?? DEFAULT_SESSION_MODE;
  const own = ss.host.settings().newSessionModes?.[kind];
  if (own === undefined || !(phone?.includes(own) ?? modeAllowed(ss.host, kind, own)) || (needsYes(own) && !checksYes(d))) return first;
  return ownerAnswers(d, kind, own) || yesCovers(ss.host, kind) ? own : first;
}

// -- the owner's taps ----------------------------------------------------------------------------------------

/** `startWaits`: the session's server is off, and starts once the hub has what the new agent needs (startPicked). */
export function startChange(ss: Sessions, s: SessionRec, agent: AgentKind, when: "now" | "turn_end", prompt: QueuedPrompt | null, at: number, startWaits = false): void {
  s.agentChange = { agent, state: "waiting", at };
  s.changing = { when, prompt, left: DEFAULTS.agentChangeTimeoutMs, until: null };
  // What stopped the old agent need not stop the new one.
  ss.endTrustWait(s, at);
  s.errorReason = s.errorMessage = s.stickyPause = null;
  s.uploadRequested = false;
  if (startWaits) s.startWaits = ss.place(s)!.deviceId;
  // A message that waits for its project is no reply that runs: nobody stops it, and the new agent gets it.
  if (when === "now" && s.lease !== null && (ss.busy(s) || s.currentTurn !== null) && s.currentTurn?.waits !== true) {
    s.changing.cut = true;
    ss.stopReply(s, at);
  }
  ss.asked(s, at);
}

/** The owner gave it up, or read why it failed. */
export function endChange(ss: Sessions, s: SessionRec, at: number): void {
  const c = s.changing ?? null;
  s.changing = null;
  if (s.agentChange?.state !== "failed") s.agentChange = null;
  // A move that waits for the same reply goes on.
  if (c !== null && s.lease?.revoke?.to === undefined) ss.cancelRevoke(s, at);
  if (c !== null) s.uploadRequested = false;
  const next = c === null ? null : newOne(ss, c.to);
  if (next !== null) {
    s.leftover = c!.to!;
    giveUp(ss, next, at);
  }
  ss.touch(s, at);
  ss.evaluate(s, at);
}

// -- the steps -------------------------------------------------------------------------------------------------

/** The next step of the change of `s`, if there is one now. */
export function stepChange(ss: Sessions, s: SessionRec, at: number): void {
  const c = s.changing!;
  const change = s.agentChange!;
  const place = ss.place(s);
  if (c.to !== undefined) return lookAtNewOne(ss, s, at);
  if (s.lease !== null) {
    letGo(ss, s, place, at);
    if (s.lease !== null) return;
  }
  // Its process may still run, or that of the agent the last change gave up: two agents never work in one folder for the
  // same conversation (modes.md §5.6).
  if ((s.mayStillRun != null && at < s.mayStillRun.until) || newOneRuns(ss, s, at)) return;
  if (c.cut === true && s.pendingContinuation !== null) {
    // The owner stopped it: nobody goes on with that reply. A message that the conversation lacks waits in the queue.
    const { prompt: lost, turnId } = s.pendingContinuation;
    if (lost !== undefined && !ss.events.hasMessage(s.sessionId, lost.promptId)) {
      s.queue.unshift({ ...messageOf(lost), ...(turnId === null ? {} : { first: turnId }), deliveredEpoch: s.epoch, deliveredAt: at });
    }
    const files = oldFiles(s);
    if (files !== undefined) c.oldFiles = files;
    s.pendingContinuation = null;
  }
  const off = waitsForServer(ss, s);
  const why = off ? null : cannotGoOn(ss, s, change.agent, place, at);
  if (comesSoon(ss, s, why, at)) return;
  if (why !== null) return failChange(ss, s, why, at);
  const rest = unsent(ss, s, place!, at);
  if (rest !== null && !(off && rest.from?.deviceId === place!.deviceId)) {
    if (rest.asks) return ss.requestUpload(s, rest.from!, at);
    return failChange(ss, s, new FilesError("state_unavailable", "only another device has the end of this session's conversation", { deviceId: rest.from?.deviceId ?? null }), at);
  }
  if (off) return;
  c.to = newId("req_", at);
  change.state = "starting";
  // Without words of his own he goes on with the first message that waits. It stays in the queue until the agent has answered.
  const prompt = c.prompt ?? stillToSay(ss, s)[0] ?? null;
  const next = newSessionRec(c.to, at, {
    agent: change.agent,
    spaceId: s.spaceId,
    cwd: s.cwd,
    homeLaptopId: place!.kind === "laptop" ? place!.deviceId : s.homeLaptopId,
    staysInCloud: s.staysInCloud === true,
    changeOf: s.sessionId,
    request: { requestId: c.to, state: "pending", prompt, agentModeId: modeOf(ss, place!, change.agent), laptopOk: true, error: null, sessionId: null, createdAt: at, updatedAt: at },
  });
  ss.touch(next, at);
  ss.touch(s, at);
  ss.evaluate(next, at);
}

/**
 * The old session's holder releases it. Where the new agent starts on the same device nothing moves (`stop`), so the project
 * need not go up. A message that waits for its project comes back at once, also when it began to wait after the revoke.
 */
function letGo(ss: Sessions, s: SessionRec, place: StoredDevice | null, at: number): void {
  const { holderDeviceId, revoke } = s.lease!;
  const waits = s.currentTurn?.waits === true;
  if (revoke !== null && !(waits && revoke.when === "turn_end")) return;
  const reason = revoke?.reason ?? (place?.deviceId === holderDeviceId ? "stop" : "owner");
  ss.revoke(s, reason, !waits && ss.replying(s) ? s.changing!.when : "now", at, revoke?.to);
}

/** The agent is being set up there, as on a server that just started: the change waits for it, no longer than for an answer. */
function comesSoon(ss: Sessions, s: SessionRec, why: FilesError | null, at: number): boolean {
  if (why?.details?.["reason"] !== "installing") return false;
  const c = s.changing!;
  if (c.until === null) {
    c.until = at + c.left;
    ss.touch(s, at);
  }
  return at < c.until;
}

/** The new agent starts, or works and said nothing yet: whether it still can. */
function lookAtNewOne(ss: Sessions, s: SessionRec, at: number): void {
  const c = s.changing!;
  const next = newOne(ss, c.to);
  if (next?.trustWait && ss.place(s) !== null) return; // the owner's time does not count, unless the machine is no longer his
  const said = next?.request?.error?.code ?? next?.errorReason ?? next?.stickyPause ?? null;
  if (said !== null) return failChange(ss, s, said, at);
  if (next !== null && next.lease === null) {
    const off = waitsForServer(ss, s);
    if (off || (next.wordless === true && c.again !== true)) return startAnew(ss, s, next, off, at);
  }
  if (next === null || (c.until !== null && at >= c.until)) return failChange(ss, s, "agent_start_failed", at);
  if (next.lease !== null) return;
  const why = cannotGoOn(ss, s, next.agent, ss.place(s), at);
  if (comesSoon(ss, s, why, at)) return;
  if (why !== null || next.request === null) failChange(ss, s, why ?? "agent_start_failed", at); // its lease ended without an answer
}

/**
 * The server went off before the new agent had answered, or the agent had no message yet when its lease ended: nothing was
 * said, so nobody can go on with that session. The change makes another one, once the server is on.
 */
function startAnew(ss: Sessions, s: SessionRec, next: SessionRec, off: boolean, at: number): void {
  const c = s.changing!;
  s.leftover = c.to!;
  delete c.to;
  if (off) Object.assign(c, { left: DEFAULTS.agentChangeTimeoutMs, until: null });
  else c.again = true;
  delete c.still;
  s.agentChange = { agent: s.agentChange!.agent, state: "waiting", at: s.agentChange!.at };
  ss.touch(s, at);
  giveUp(ss, next, at);
}

/** The files of the cut reply that did not all go up, and the device that has them. */
function oldFiles(s: SessionRec): Changing["oldFiles"] {
  const cut = s.pendingContinuation;
  if (cut?.pendingPaths === undefined) return s.changing?.oldFiles;
  return { paths: cut.pendingPaths, on: cut.fromDeviceId === s.lastHolderDeviceId ? cut.fromDeviceId : null };
}

/** The files that the old agent left, as a grant names them: the new one starts once they are there (D-980). */
const leftFiles = (ss: Sessions, s: SessionRec): Record<string, number> => (s.resumeFrom ?? ss.heads(s)).spaceSeqs;

/**
 * `d` says how far its copy of each space is. While files that the old agent left are still on their way there, the new one
 * is not asked anything yet, so its time to answer begins again. The device ends a wait in which nothing comes.
 */
export function filesCome(ss: Sessions, d: StoredDevice, sync: unknown, at: number): void {
  const spaces = isRecord(sync) && Array.isArray(sync["namespaces"]) ? sync["namespaces"].filter(isRecord) : [];
  for (const s of ss.store.list()) {
    const c = s.changing;
    const next = ss.get(c?.to ?? "");
    if (!c || c.until === null || next?.lease?.holderDeviceId !== d.deviceId || next.request?.sessionId !== null) continue;
    const here = spaces.find((n) => n["namespace"] === s.spaceId)?.["appliedSeq"];
    if (typeof here !== "number" || here >= (leftFiles(ss, s)[s.spaceId] ?? 0)) continue;
    c.until = at + c.left;
    ss.store.save(s);
  }
}

/** What `session.create` says about the conversation: the old session, and those before it. */
export function handoverFrom(ss: Sessions, next: SessionRec): HandoverFrom {
  const s = ss.get(next.changeOf!)!;
  const stint = (x: SessionRec): HandoverStint => ({ agent: x.agent, sessionId: x.sessionId, transcript: ss.transcript(x) });
  const earlier: HandoverStint[] = [];
  for (let b = ss.get(s.continues ?? ""); b !== null && earlier.length < DEFAULTS.handoverEarlierMax; b = ss.get(b.continues ?? "")) earlier.unshift(stint(b));
  // Its last reply was cut, or ended at a sign-in: the conversation has the message, and nobody goes on with it.
  const cut = s.changing?.cut === true || s.pendingContinuation?.needed === true || s.queue.some((q) => q.first !== undefined && ss.events.hasMessage(s.sessionId, q.promptId) && !onlyWaited(ss, s, q));
  const files = cut ? oldFiles(s) : undefined;
  const pendingPaths = files === undefined || files.on === next.lease?.holderDeviceId ? undefined : files.paths;
  return { ...stint(s), spaceSeqs: leftFiles(ss, s), ...(cut ? { cut } : {}), ...(pendingPaths === undefined ? {} : { pendingPaths }), ...(earlier.length > 0 ? { earlier } : {}) };
}

/** Nothing was said before, and the owner wrote nothing: the new agent has nothing to answer, and rests once it is there. */
export function saysNothing(ss: Sessions, next: SessionRec): boolean {
  if (ss.get(next.changeOf ?? "") === null) return false;
  const { transcript, earlier = [] } = handoverFrom(ss, next);
  return ss.get(next.createdFrom ?? "")?.request?.prompt === null && [transcript, ...earlier.map((x) => x.transcript)].every((t) => t === null);
}

/**
 * The time that the new agent has to answer. It `runs` from the moment the agent is asked to start, and stands still while the
 * owner has to trust the folder and while the project gets ready, which its device ends by itself (environment.md §10.1).
 */
export function clockOfChange(ss: Sessions, next: SessionRec, is: "runs" | "trust" | "project", at: number): void {
  const s = ss.get(next.changeOf ?? "");
  const c = s?.changing;
  if (s === null || !c || next.changeOver === true) return;
  if (is === "runs") {
    if (c.until === null || c.still === true) c.until = at + c.left;
    delete c.still;
  } else {
    if (c.still !== true) c.left = Math.max(0, (c.until ?? at + c.left) - at);
    c.until = is === "trust" ? null : at + PROJECT_DEFAULTS.projectReadyWaitMs + c.left;
    c.still = true;
  }
  const { project: _p, ...change } = s.agentChange!;
  s.agentChange = { ...change, state: is === "trust" ? "waiting" : "starting", ...(is === "project" && next.currentTurn?.waits === true ? { project: true } : {}) };
  ss.touch(s, at);
}

/** Only the owner, or a server that starts, brings this change on: it needs no alarm. */
export function changeRests(ss: Sessions, s: SessionRec): boolean {
  const { to } = s.changing!;
  return to !== undefined ? newOne(ss, to)?.trustWait != null : s.lease === null && s.startWaits == null && waitsForServer(ss, s);
}

// -- how it ends -----------------------------------------------------------------------------------------------

const SAID: Partial<Record<ErrorCode, string>> = {
  agent_not_signed_in: "The agent is not signed in on that device.",
  agent_start_failed: "The agent did not answer.",
  agent_not_available: "That device cannot start the agent now.",
  laptop_not_present: "The computer is away.",
  machine_unavailable: "The server cannot be reached.",
  state_unavailable: "The end of the conversation is only on a device that is away.",
  insufficient_storage: "The hub has no room for the end of the conversation.",
  platform_quota_exceeded: "The hub's free day is used up, so the end of the conversation did not go up.",
  sync_timeout: "The newest files did not arrive on that device in time.",
};
/** What a signed-out agent is called, whoever says it. */
const SIGNED_OUT = new Set(["agent_auth_missing", "agent_auth_failed", "agent_not_signed_in"]);

/** The change ends, and `s` goes on as before. The words are the hub's: an agent's own could hold a key or a path. */
export function failChange(ss: Sessions, s: SessionRec, why: FilesError | string, at: number): void {
  const said = typeof why === "string" ? why : why.code;
  const code = (SIGNED_OUT.has(said) ? "agent_not_signed_in" : Object.hasOwn(ERROR_CODES, said) ? said : "agent_start_failed") as ErrorCode;
  const details = typeof why === "string" ? undefined : why.details;
  const error = { code, message: SAID[code] ?? "The agent could not go on.", retryable: ERROR_CODES[code].retryable, ...(details === undefined ? {} : { details }) };
  s.agentChange = { agent: s.agentChange!.agent, state: "failed", at: s.agentChange!.at, error };
  endChange(ss, s, at);
}

/**
 * The new session of a change, or a start that its owner cancelled, is no part of any list: its agent stops, its files go
 * (`purged`), and a small row stays so that none comes back.
 */
export function giveUp(ss: Sessions, next: SessionRec, at: number): void {
  const r = ss.get(next.createdFrom ?? "");
  if (r !== null) {
    r.changeOver = true;
    ss.touch(r, at);
  }
  next.changeOver = true;
  next.trustWait = null;
  ss.revoke(next, "stop", "now", at); // nothing moves
  if (next.request !== null) Object.assign(next.request, { state: "cancelled", updatedAt: at });
  ss.touch(next, at);
  ss.evaluate(next, at);
}

/** Whether the given-up session of the last change may still run: the old agent does not start beside it. */
export function newOneRuns(ss: Sessions, s: SessionRec, at: number): boolean {
  const next = newOne(ss, s.leftover);
  return next !== null && (next.lease !== null || (next.mayStillRun != null && at < next.mayStillRun.until));
}

/** The new agent has answered: `next` is the current session from here on. */
export function changeDone(ss: Sessions, next: SessionRec, at: number): void {
  const s = ss.get(next.changeOf ?? "");
  if (s?.changing == null || next.changeOver === true) return;
  const given = givenOf(ss, s);
  const r = ss.get(next.createdFrom ?? "");
  if (r !== null) {
    delete r.changeOf;
    ss.touch(r, at);
  }
  delete next.changeOf;
  next.conversationId = s.conversationId ??= s.sessionId;
  next.continues = s.sessionId;
  s.continuedBy = next.sessionId;
  next.customTitle = s.customTitle;
  next.keptTitle = s.keptTitle ?? s.agentTitle;
  next.pinned = s.pinned;
  next.archived = s.archived;
  next.home = homeOf(s);
  next.queue.push(...stillToSay(ss, s).filter((q) => q.promptId !== given));
  Object.assign(s, { agentChange: null, changing: null, queue: [], turnPrompts: {}, pendingContinuation: null, agentModeWish: null, pickedModeId: null, nextGrantReason: null });
  Object.assign(s, { errorReason: null, errorMessage: null, stickyPause: null, uploadRequested: false, startWaits: null });
  ss.host.notify.forget(s.sessionId);
  ss.touch(s, at);
  ss.touch(next, at);
}

/** The message that the new agent of the change of `s` was given; undefined when it was only told to go on, or there is none yet. */
export const givenOf = (ss: Sessions, s: SessionRec): string | undefined => ss.get(s.changing?.to ?? "")?.request?.prompt?.promptId;

/**
 * It waited for its project, and no agent had it. A new session that leaves then has its words all the same, as those of a
 * stopped reply: its agent needs a file to go on with (D-966).
 */
const onlyWaited = (ss: Sessions, s: SessionRec, q: SessionRec["queue"][number]): boolean => q.first !== undefined && !ss.events.hadReply(s.sessionId, q.promptId);

/**
 * The owner's messages that the old agent did not get, in his order: one that waited in a cut reply, then the queue. One
 * that went out before, and that the old conversation has, was said: the new agent reads it there. One that only waited for
 * its project was not, whatever that conversation has (D-981).
 */
function stillToSay(ss: Sessions, s: SessionRec): QueuedPrompt[] {
  const cut = s.pendingContinuation?.prompt;
  const said = (p: QueuedPrompt) => ss.events.hasMessage(s.sessionId, p.promptId);
  const waits = s.queue.filter((q) => q.deliveredEpoch === undefined || !said(q) || onlyWaited(ss, s, q));
  const all = cut === undefined || said(cut) ? waits : [cut, ...waits.filter((q) => q.promptId !== cut.promptId)];
  return all.map((q) => {
    const { deliveredEpoch: _e, deliveredAt: _a, sentAt: _s, msgId: _m, ...message } = messageOf(q) as SessionRec["queue"][number];
    return message;
  });
}
