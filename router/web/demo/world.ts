import type { SessionDetail } from "../src/contract.ts";
import { agentName } from "../src/state/agents.ts";
import { later, stopTimers } from "../e2e/mock/clock.ts";
import { PICTURE } from "../e2e/mock/picture.ts";
import { cutTurn, emitEvent, endTurn, runTurn, sessionChanged, setScript } from "../e2e/mock/sessions.ts";
import { currentStatus } from "../e2e/mock/status.ts";
import { devicesOf } from "../e2e/mock/story.ts";
import { ulid } from "../e2e/mock/util.ts";
import { beforeRequest, openHub, state, viewers } from "./hub.ts";

// The sample world of the demo, and what the page around the app may do with it. entry.ts puts these functions on the
// app's window as `lunafoldDemo`; the page around it (page/page.js) has the same address and calls them there.
//
// The hub's own parts (e2e/mock) do what they do in every browser test. Here is only what they do not know: a laptop whose
// lid closes (contracts/modes.md §3.2, handoff.md §3), and what the agents say. No agent runs, and none says that it did
// what the visitor asked for.

/** How far the visitor is: Claude waits for an answer, the laptop is open, a session waits for it, it went on elsewhere. */
export type Step = "answer" | "close" | "continue" | "done";

export interface Now {
  step: Step;
  /** The laptop's lid. */
  closed: boolean;
}

type Permission = SessionDetail["permissions"][number];

/** The command each session of the scene is busy with, what it prints, and what its agent says at its end. */
const WORK: Readonly<Record<string, { command: string; description: string; prints: string; says: string }>> = {
  [PICTURE.page]: { command: "npm test", description: "Run all the tests", prints: "Test Files  3 passed (3)\n     Tests  24 passed (24)", says: "All 24 tests pass." },
  [PICTURE.data]: { command: "python prepare.py", description: "Prepare the data", prints: "", says: "The test data is ready." },
  [PICTURE.train]: { command: "python train.py", description: "Train the model", prints: "saved search-model/model.pt", says: "The training is done. The model is saved as `model.pt`." },
};
const COMMITTED = "[main 4e1f9a2] Show the first result\n 1 file changed, 1 insertion(+), 1 deletion(-)";
/** What Lunafold tells the agent of a session that goes on where it was (handoff.md §11). */
const RESTARTED =
  "Lunafold restarted this session while you were working, and your last turn was interrupted. Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly.";

let closed = false;
let mac = "";
let question: Permission;
/** Where a session of the scene is in its story: it waits for a yes, it is at work, or it has only the visitor's words to answer. */
const story = new Map<string, "asks" | "works" | "free">();
/** The command that runs in a session until something ends it, and its turn. */
const busy = new Map<string, { turnId: string; toolCallId: string }>();
/** The turns whose command ends soon. */
const ending = new Set<string>();
/** Sessions whose agent goes back to its command once it has answered the visitor. */
const goesBack = new Set<string>();
/** Where each session of the scene spoke last. */
const spokeOn = new Map<string, string | null>();
/** Sessions whose reply the lid has cut, each with its epoch: a session that went elsewhere has another one. */
const cut = new Map<string, number>();

const onMac = (s: SessionDetail) => s.lastHolderDeviceId === mac;
const movesLater = (s: SessionDetail) => s.moveAtTurnEnd !== undefined || s.switchAtTurnEnd === true;
const waitsForMac = (s: SessionDetail) => s.state === "paused" && s.pausedReason === "laptop_away" && onMac(s);
const wasCut = (s: SessionDetail) => cut.get(s.sessionId) === s.epoch;
const change = (s: SessionDetail, patch: Partial<SessionDetail>) => sessionChanged(state, viewers, s, patch);
const emit = (s: SessionDetail, key: string, type: string, data: Record<string, unknown>) => emitEvent(state, viewers, s.sessionId, type, key, data);
const record = (s: SessionDetail, key: string, update: Record<string, unknown>) => emit(s, key, "acp.update", { update, source: "transcript", promptId: null, recordUuid: null, truncated: null });

function say(s: SessionDetail, text: string): void {
  const messageId = `msg_${ulid()}`;
  record(s, `msg:${messageId}:0`, { sessionUpdate: "agent_message_chunk", content: { type: "text", text }, messageId });
}

/** The session's command starts, and runs until `finish`, or until its turn is cut. */
function work(s: SessionDetail): true {
  const { command, description } = WORK[s.sessionId]!;
  const toolCallId = `toolu_${ulid()}`;
  record(s, `tool:${toolCallId}`, { sessionUpdate: "tool_call", toolCallId, title: command, kind: "execute", status: "in_progress", rawInput: { command, description } });
  story.set(s.sessionId, "works");
  busy.set(s.sessionId, { turnId: s.currentTurn!.turnId, toolCallId });
  look(s);
  return true;
}

/** Claude asks for the commit again: the lid, or a move, has cancelled its question. */
function ask(s: SessionDetail): true {
  const toolCall = { ...question.toolCall, toolCallId: `toolu_${ulid()}` };
  const requestId = `per_${ulid()}`;
  record(s, `tool:${toolCall.toolCallId}`, { sessionUpdate: "tool_call", ...toolCall });
  const { seq } = emit(s, `perm:${requestId}`, "permission.requested", { requestId, toolCall, options: question.options, source: "acp" });
  s.permissions = [{ ...question, requestId, toolCall, requestedAt: Date.now(), seq }];
  change(s, { state: "awaiting_permission" });
  return true;
}

/** A command does not hold up the visitor: it ends, and what waited for the end of the reply comes next. */
const holdsUp = (s: SessionDetail) => s.state !== "paused" && busy.get(s.sessionId)?.turnId === s.currentTurn?.turnId && (s.queue.length > 0 || movesLater(s) || s.wantedAgentModeId !== undefined);

function finish(s: SessionDetail, turnId: string): void {
  ending.delete(turnId);
  const now = busy.get(s.sessionId);
  if (now?.turnId !== turnId || !holdsUp(s)) return;
  const { prints, says } = WORK[s.sessionId]!;
  const content = prints ? [{ type: "content", content: { type: "text", text: prints } }] : [];
  record(s, `tool:${now.toolCallId}:result`, { sessionUpdate: "tool_call_update", toolCallId: now.toolCallId, status: "completed", content });
  say(s, says);
  busy.delete(s.sessionId);
  if (s.queue.length > 0 && !movesLater(s) && s.sessionId === PICTURE.page && onMac(s)) goesBack.add(s.sessionId);
  endTurn(state, viewers, s, turnId, "end_turn");
}

/** The agent's words. The scene has its own; to anything the visitor writes the answer is what this is. */
function reply(s: SessionDetail, _text: string, source: string): string {
  const at = story.get(s.sessionId);
  if (source !== "continuation" || at === undefined || at === "free") {
    story.set(s.sessionId, "free");
    return `This is a simulation, so no agent runs here. With Lunafold, ${agentName(s.agent)} would work on this in your project.`;
  }
  const on = s.lastHolderDeviceId;
  const name = state.devices.find((d) => d.deviceId === on)?.name ?? "your machine";
  const back = spokeOn.get(s.sessionId) === on;
  spokeOn.set(s.sessionId, on);
  const next = at === "asks" ? " I still need your yes for the commit." : s.sessionId === PICTURE.page && !onMac(s) ? " The demo page is ready." : "";
  return `I'm ${back ? "back " : ""}on ${name}${back ? "" : " now"}, with the same files and our whole conversation.${next}`;
}

/** What comes after a reply, or after the visitor's answer. On another machine the page is ready then; on the laptop Claude goes on. */
function worksOn(s: SessionDetail, after: "reply" | "yes" | "no"): boolean {
  const at = story.get(s.sessionId);
  if (at === undefined) return false;
  const ready = s.sessionId === PICTURE.page && !onMac(s);
  if (after !== "reply") say(s, `${after === "yes" ? "Committed." : "All right, no commit."} ${ready ? "The demo page is ready." : "Now I'll run all the tests once more."}`);
  else if (at === "asks") return ask(s);
  else if (at === "free" && !goesBack.delete(s.sessionId)) return false;
  if (!ready) return work(s);
  story.set(s.sessionId, "free");
  return false;
}

/** The laptop sleeps: a session with work there waits for it, and names the server that could take it. */
function pause(s: SessionDetail): void {
  change(s, { state: "paused", pausedReason: "laptop_away", continueOn: state.status.machine.deviceId ?? undefined, currentTurn: null, lease: null, moveAtTurnEnd: undefined, switchAtTurnEnd: undefined });
}

function cutOnMac(s: SessionDetail): void {
  // One that leaves the laptop already, by the owner's tap, is cut by its move.
  if (!closed || !onMac(s) || !s.currentTurn || (s.state === "handoff" && !movesLater(s))) return;
  cutTurn(state, viewers, s, s.currentTurn.turnId);
  cut.set(s.sessionId, s.epoch);
  pause(s);
}

/** The laptop is awake: what waited for it goes on there, unless the visitor has sent it elsewhere. */
function goOn(s: SessionDetail): void {
  if (closed || !waitsForMac(s)) return;
  const wasInReply = wasCut(s);
  const [next, ...queue] = s.queue;
  cut.delete(s.sessionId);
  const epoch = s.epoch + 1;
  const here = { deviceId: mac, where: s.where };
  if (wasInReply) emit(s, `handoff:${epoch}`, "handoff", { from: here, to: here, epoch, reason: "handoff", continued: true });
  const lease = { sessionId: s.sessionId, holderDeviceId: mac, epoch, kind: "acp", status: "active", grantedAt: Date.now(), expiresAt: Date.now() + 60_000 } as SessionDetail["lease"];
  change(s, { state: "idle", pausedReason: null, continueOn: undefined, epoch, lease });
  if (wasInReply) return runTurn(state, viewers, s, null, [{ type: "text", text: RESTARTED }], "continuation");
  if (!next) return;
  s.queue = queue;
  runTurn(state, viewers, s, next.promptId, next.content);
}

/** After every change of a session. */
function look(s: SessionDetail): void {
  const id = s.sessionId;
  const turnId = s.currentTurn?.turnId;
  if (closed && turnId && onMac(s)) later(0, () => cutOnMac(s));
  if (turnId && holdsUp(s) && !ending.has(turnId)) {
    ending.add(turnId);
    later(2500, () => finish(s, turnId));
  }
  // The visitor has stopped it, if it still rests after the moment in which the hub starts a message that waited.
  if (s.state === "idle" && story.has(id))
    later(400, () => {
      if (s.state !== "idle") return;
      story.set(id, "free");
      goesBack.delete(id);
      tell();
    });
  tell();
}

function step(): Step {
  const s = state.sessions.get(PICTURE.page);
  // Claude's session went elsewhere, or the visitor put it away.
  if (!s || !onMac(s) || s.archived) return "done";
  const at = story.get(s.sessionId);
  // He has stopped it: nothing waits, neither for him nor for the laptop.
  if ((closed ? s.state === "idle" : at === "free") && !goesBack.has(s.sessionId)) return "done";
  // A server that he removed takes no session.
  const canGoOn = s.state === "handoff" || (s.state === "paused" && state.devices.some((d) => d.deviceId === s.continueOn));
  if (closed) return canGoOn ? "continue" : "close";
  return at === "asks" ? "answer" : "close";
}

let told: Now = { step: "answer", closed: false };
let page: (now: Now) => void = () => {};
function tell(): void {
  const now = { step: step(), closed };
  if (now.step === told.step && now.closed === told.closed) return;
  told = now;
  page(now);
}

/** Fills the hub with the sample projects and signs the visitor in. Once, before the app starts. */
export function start(): void {
  openHub();
  mac = devicesOf(state).home.deviceId;
  question = structuredClone(state.sessions.get(PICTURE.page)!.permissions[0]!);
  for (const s of state.sessions.values()) {
    spokeOn.set(s.sessionId, s.lastHolderDeviceId);
    story.set(s.sessionId, s.permissions.length > 0 ? "asks" : "works");
    const call = state.events.get(s.sessionId)!.at(-1)!.data as { update?: { toolCallId: string } };
    if (call.update) busy.set(s.sessionId, { turnId: s.currentTurn!.turnId, toolCallId: call.update.toolCallId });
  }
  setScript(state, { reply, output: () => COMMITTED, worksOn });
  const send = viewers.sessionChanged.bind(viewers);
  viewers.sessionChanged = (s) => {
    send(s);
    look(s);
  };
  beforeRequest((method, path) => {
    const [, id = "", route] = (method === "POST" && /^\/v1\/sessions\/([^/]+)\/(prompt|permissions)/.exec(path)) || [];
    const s = state.sessions.get(id);
    // A message for a session that rests on the closed laptop waits there, like one for a session at work (modes.md §4.1).
    if (closed && route === "prompt" && s?.state === "idle" && onMac(s)) pause(s);
    // After the hub's answer: the question has its answer, nothing is left to wait for, or the session is gone.
    queueMicrotask(() => {
      if (route === "permissions" && s?.state === "running" && story.get(id) === "asks") story.set(id, "works");
      for (const one of state.sessions.values()) if (closed && waitsForMac(one) && !wasCut(one) && one.queue.length === 0) change(one, { state: "idle", pausedReason: null, continueOn: undefined });
      tell();
    });
  });
}

/** Closes or opens the laptop's lid. A session at work there waits, and goes on there when the lid opens again. */
export function lid(close: boolean): void {
  if (close === closed) return;
  closed = close;
  Object.assign(state.devices.find((d) => d.deviceId === mac) ?? {}, { presence: closed ? "sleeping" : "online", lastSeenAt: Date.now() });
  viewers.statusChanged(currentStatus(state));
  for (const s of [...state.sessions.values()]) {
    if (s.where === "cloud") change(s, { canSwitchToLaptop: closed ? undefined : true });
    else if (closed) cutOnMac(s);
    else if (waitsForMac(s)) later(800, () => goOn(s));
  }
  tell();
}

/** Everything as in the beginning: the app's page loads again, at its first screen. */
export function again(): void {
  stopTimers();
  history.replaceState(null, "", location.pathname);
  location.reload();
}

/** Calls the page around the app at once and after every change. */
export function onChange(fn: (now: Now) => void): void {
  page = fn;
  fn(told);
}
