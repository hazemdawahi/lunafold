import { ASK_FIRST_AGENT_MODES, D, MODE_NOT_CHANGED_TITLE, NEVER_REMOTE_SESSION_MODES, OWNER_YES_MODES, type CanonicalEvent, type Device, type SessionDetail, type TrustCard } from "../../src/contract.ts";
import { requireApproveStepUp, requireStepUp } from "./auth.ts";
import { later } from "./clock.ts";
import { asAgent, knowsAgent } from "./home.ts";
import { pickStarts, powerAway, setPower, startPower } from "./power.ts";
import { projectIdOf } from "./projects.ts";
import { failingStarts, firstIsLate, heldStarts, pickedMachine, placedOn, startedAs, startsAgain, startsAt, startWaits } from "./start.ts";
import type { State, WebSessionRec } from "./state.ts";
import { devicesOf, sessionOf, Story } from "./story.ts";
import { fail, noContent, ok, ulid, type ApiReq, type Out } from "./util.ts";
import { summary, type Viewers } from "./viewer.ts";

// Sessions API of the mock router (files-api.md §10) with a scripted agent that answers prompts.

type Detail = SessionDetail;

const OWNER_RETRY_REASONS = new Set(["machine_start_failed", "input_timeout", "agent_auth_failed", "space_too_large", "state_unavailable"]);

function emit(st: State, viewers: Viewers, id: string, type: string, eventKey: string, data: Record<string, unknown>, ts = Date.now()): CanonicalEvent {
  const list = st.events.get(id) ?? [];
  const seq = (list[list.length - 1]?.seq ?? 0) + 1;
  const s = st.sessions.get(id);
  const deviceId = s?.lastHolderDeviceId ?? devicesOf(st).server.deviceId;
  const e = { seq, eventKey, type, ts, contentHash: `${id.slice(0, 8)}-${seq}`, data, deviceId, epoch: 4 } as unknown as CanonicalEvent;
  list.push(e);
  st.events.set(id, list);
  if (s) s.lastSeq = seq;
  viewers.sessionEvents(id, [e]);
  return e;
}

/** A pick waits for the running reply to end (modes.md §4.1). */
const movesAtTurnEnd = (s: Detail): boolean => s.moveAtTurnEnd !== undefined || s.switchAtTurnEnd === true;

export const asksFirst = (mode: string) => (ASK_FIRST_AGENT_MODES as readonly string[]).includes(mode);
const needsYes = (mode: string | null) => (OWNER_YES_MODES as readonly (string | null)[]).includes(mode);

/** The modes a pick may name: none in which a model or nothing answers (D-342), but for two while the owner's yes stands (D-370). */
export function modeAllowed(st: State, mode: string): boolean {
  return !(NEVER_REMOTE_SESSION_MODES as readonly string[]).includes(mode) || (needsYes(mode) && st.status.ownerYes !== undefined);
}

/** Records of a state that are no session field, kept beside the state: a reset starts without any. */
function perState<T>(map: WeakMap<State, Map<string, T>>, st: State): Map<string, T> {
  let m = map.get(st);
  if (!m) map.set(st, (m = new Map()));
  return m;
}

/** The owner's mode picks no agent runs in yet (files-api.md §10.9), and whether each passed a laptop's step-up. */
const wishes = new WeakMap<State, Map<string, { mode: string; laptopOk: boolean }>>();
/** Reasons the session's device gives when it refuses the next mode change: `patchSession(id, { mockRefuseAgentMode })`. */
const refusals = new WeakMap<State, Map<string, string>>();
/** Sessions whose device announces `agent_mode` (D-143): the ones the seed or a test marked with `canSetAgentMode`. */
const modeDevices = new WeakSet<Detail>();
/** D-344: folders whose own files list commands (`folderCommands(cwd, card)`), by `<spaceId>/<cwd>`, and the trusted ones. */
const folderCards = new WeakMap<State, Map<string, TrustCard>>();
const trustedFolders = new WeakMap<State, Map<string, boolean>>();

/** A test's folder whose own files can run commands: its create waits for trust until the owner's tap. */
export function setFolderCommands(st: State, spaceId: string, cwd: string, card: Pick<TrustCard, "groups" | "changes" | "values"> | null): void {
  const key = `${spaceId}/${cwd}`;
  if (card === null) perState(folderCards, st).delete(key);
  else perState(folderCards, st).set(key, { spaceId, cwd, listedAt: 0, ...card });
  perState(trustedFolders, st).delete(key);
}

function changed(st: State, viewers: Viewers, s: Detail, patch: Partial<Detail> & { mockRefuseAgentMode?: string }): void {
  const { mockRefuseAgentMode: refuse, ...rest } = patch;
  if (refuse !== undefined) perState(refusals, st).set(s.sessionId, refuse);
  Object.assign(s, rest, { updatedAt: Date.now() });
  s.queueLength = s.queue?.length ?? 0;
  s.pendingInputs = (s.permissions?.length ?? 0) + (s.elicitations?.length ?? 0);
  // Like the router's `derive` (stream.md §7.1): only a session that is not moving, paused or in error takes a mode.
  if (s.canSetAgentMode === true) modeDevices.add(s);
  else if ("canSetAgentMode" in rest) modeDevices.delete(s);
  const settled = (s.state === "idle" || s.state === "running" || s.state === "awaiting_permission") && s.lease?.status !== "revoking" && !movesAtTurnEnd(s);
  s.canSetAgentMode = modeDevices.has(s) && settled ? true : undefined;
  viewers.sessionChanged(s);
  st.status.sessions = sessionCounts(st);
  st.status.serverTime = Date.now();
  viewers.statusChanged(st.status);
}

export function sessionCounts(st: State) {
  const all = [...st.sessions.values()];
  return {
    total: all.length,
    running: all.filter((s) => s.state === "running").length,
    awaitingPermission: all.filter((s) => s.state === "awaiting_permission").length,
    paused: all.filter((s) => s.state === "paused").length,
    error: all.filter((s) => s.state === "error").length,
  };
}

/** A block of a prompt (files-api.md §10.6): text, or a picture whose bytes the hub has as a blob. */
interface Block {
  type: string;
  text?: string;
  mimeType?: string;
  data?: string;
  uri?: string;
}
const textOf = (blocks: readonly Block[]) => blocks.flatMap((b) => (typeof b.text === "string" ? [b.text] : [])).join(" ");
const BLOB_URI = /^lunafold-blob:([0-9a-f]{64})$/;
const isPicture = (st: State, b: Block) => b.type === "image" && /^image\/[a-z0-9.+-]+$/.test(b.mimeType ?? "") && b.data === "" && st.blobs.has(BLOB_URI.exec(b.uri ?? "")?.[1] ?? "");

/** How long after the end of a reply its record comes, as a machine reads it from the agent's conversation; 0: before the end. */
const lateRecords = new WeakMap<State, number>();
export const setLateRecords = (st: State, ms: number): void => void lateRecords.set(st, ms);

/** What the agent says and does, for a page that plays the hub. A state without one has the words the browser tests know. */
export interface Script {
  reply(s: Detail, text: string, source: string): string;
  /** What a command prints that the owner allowed. */
  output(s: Detail, title: string): string;
  /** After a reply, or the owner's answer: true when the turn does not end there, and the script goes on with it. */
  worksOn?(s: Detail, after: "reply" | "yes" | "no"): boolean;
}
const scripts = new WeakMap<State, Script>();
export const setScript = (st: State, script: Script): void => void scripts.set(st, script);

/** The scripted agent: streams a reply as ephemeral chunks, then the canonical message, then ends the turn. */
function runTurn(st: State, viewers: Viewers, s: Detail, promptId: string | null, blocks: readonly Block[], source = "viewer"): void {
  const text = textOf(blocks);
  const turnId = `trn_${ulid()}`;
  const mid = `msg_${ulid()}`;
  // A kept mode pick goes to the runner before the prompt (files-api.md §10.9), whose agent is opened for it.
  answerWish(st, viewers, s, true);
  changed(st, viewers, s, { state: "running", currentTurn: { turnId, startedAt: Date.now(), promptId }, lastActivityAt: Date.now() } as Partial<Detail>);
  emit(st, viewers, s.sessionId, "turn.started", `turn:${turnId}:start`, { turnId, promptId, source, prompt: blocks });
  if (source === "continuation") {
    // The tailer's copy of the prompt carries no promptId (stream.md §8.5): the page shows the prompt once.
    const uuid = crypto.randomUUID();
    emit(st, viewers, s.sessionId, "acp.update", `msg:${uuid}:0`, { update: { sessionUpdate: "user_message_chunk", content: { type: "text", text }, messageId: uuid }, source: "transcript", promptId: null, recordUuid: uuid, truncated: null });
  }
  const script = scripts.get(st);
  const reply = script ? script.reply(s, text, source) : source === "continuation" ? "Picked up where I left off: the files are as I left them." : `Done: ${text.slice(0, 80)}. I updated **one** file and ran the tests.`;
  const words = reply.split(" ");
  let n = 0;
  const afterSeq = () => st.events.get(s.sessionId)!.at(-1)!.seq;
  const step = () => {
    if (s.currentTurn?.turnId !== turnId) return;
    if (n < words.length) {
      const piece = (n === 0 ? "" : " ") + words.slice(n, n + 3).join(" ");
      n += 3;
      viewers.sessionEphemeral(s.sessionId, afterSeq(), [{ n, ts: Date.now(), update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: piece }, messageId: mid } }]);
      return later(120, step);
    }
    const written = Date.now() - 1;
    const record = () => emit(st, viewers, s.sessionId, "acp.update", `msg:${mid}:0`, { update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: reply }, messageId: mid }, source: "transcript", promptId: null, recordUuid: null, truncated: null }, written);
    const late = lateRecords.get(st) ?? 0;
    if (late > 0) later(late, record);
    else record();
    if (!script?.worksOn?.(s, "reply")) endTurn(st, viewers, s, turnId, "end_turn");
  };
  later(150, step);
}

/**
 * A running turn that is cut to go on elsewhere (handoff.md §2.1): its open requests are cancelled, `turn.ended
 * {handoff}`, then the turn's last transcript record, the agent's interrupt marker. True when a request was open.
 */
function cutTurn(st: State, viewers: Viewers, s: Detail, turnId: string): boolean {
  const asked = (s.permissions?.length ?? 0) + (s.elicitations?.length ?? 0) > 0;
  for (const p of s.permissions ?? []) emit(st, viewers, s.sessionId, "permission.resolved", `perm:${p.requestId}:resolved`, { requestId: p.requestId, outcome: { outcome: "cancelled" }, by: "runner", principal: null });
  for (const e of s.elicitations ?? []) emit(st, viewers, s.sessionId, "elicitation.resolved", `elic:${e.requestId}:resolved`, { requestId: e.requestId, response: { action: "cancel" }, by: "runner", principal: null });
  s.permissions = [];
  s.elicitations = [];
  emit(st, viewers, s.sessionId, "turn.ended", `turn:${turnId}:end`, { turnId, stopReason: "handoff", error: null });
  const uuid = crypto.randomUUID();
  const marker = asked ? "[Request interrupted by user for tool use]" : "[Request interrupted by user]";
  emit(st, viewers, s.sessionId, "acp.update", `sys:${uuid}`, { update: { sessionUpdate: "notice", severity: "info", title: "Interrupted", description: marker }, source: "transcript", promptId: null, recordUuid: uuid, truncated: null });
  return asked;
}

/** The lease of a session that the hub has just given to a machine, which has not said yes yet (modes.md §5.2). */
const givenTo = (s: Detail, deviceId: string): Detail["lease"] => ({ sessionId: s.sessionId, holderDeviceId: deviceId, epoch: s.epoch + 1, kind: "acp", status: "granted", grantedAt: Date.now(), expiresAt: Date.now() + 10_000 }) as Detail["lease"];
/** The same for one that has a holder: it is asked to let go first (§5.1). */
const handedTo = (s: Detail, deviceId: string): Detail["lease"] => (s.lease ? ({ ...s.lease, status: "revoking" } as Detail["lease"]) : givenTo(s, deviceId));

/** The machine the owner picked for an open session, until the session is there. `cut`: a reply of it waits to go on. */
const goesTo = new WeakMap<Detail, { to: Device; cut: boolean }>();

/** The page's offer to move it home, as the hub gives it while the home computer is there. */
const canGoHome = (st: State, s: Detail): true | undefined => (s.where === "cloud" && devicesOf(st).home.presence === "online" ? true : undefined);

/**
 * The session is on the machine the owner picked, with the events of the real stack (handoff.md §2.1, §11): its old
 * machine cuts a running turn, the router's `handoff` comes with the grant, then the continuation turn with Lunafold's
 * prompt and its transcript copy, or the prompt that waits. One at rest that goes to the server gets no grant: its next
 * prompt brings one.
 */
function arrive(st: State, viewers: Viewers, s: Detail): void {
  const goes = goesTo.get(s);
  goesTo.delete(s);
  if (!goes) return;
  const { to } = goes;
  const turn = s.currentTurn;
  const asked = turn !== null && cutTurn(st, viewers, s, turn.turnId);
  const cut = turn !== null || goes.cut;
  const from = { deviceId: s.lastHolderDeviceId ?? devicesOf(st).server.deviceId, where: s.where };
  const there = { state: "idle", currentTurn: null, moveAtTurnEnd: undefined, switchAtTurnEnd: undefined, ...placedOn(to) } as Partial<Detail>;
  const home = to.kind === "laptop";
  if (!cut && !home && s.queue.length === 0) {
    changed(st, viewers, s, { ...there, lease: null });
    return void changed(st, viewers, s, { canSwitchToLaptop: canGoHome(st, s) });
  }
  const epoch = s.epoch + 1;
  emit(st, viewers, s.sessionId, "handoff", `handoff:${epoch}`, { from, to: { deviceId: to.deviceId, where: there.where }, epoch, reason: home ? "bring_back" : "handoff", continued: cut });
  const lease = { sessionId: s.sessionId, holderDeviceId: to.deviceId, epoch, kind: "acp", status: "active", grantedAt: Date.now(), expiresAt: Date.now() + 60_000 } as Detail["lease"];
  changed(st, viewers, s, { ...there, epoch, lease });
  changed(st, viewers, s, { canSwitchToLaptop: canGoHome(st, s) });
  // A pick made without the laptop's step-up does not follow the session there; the laptop applies any other.
  const wish = perState(wishes, st).get(s.sessionId);
  if (wish && home && !wish.laptopOk) {
    perState(wishes, st).delete(s.sessionId);
    changed(st, viewers, s, { wantedAgentModeId: undefined } as Partial<Detail>);
  } else if (wish) answerWish(st, viewers, s);
  if (!cut) return nextPrompt(st, viewers, s);
  const permission = asked ? " A permission request you made was cancelled; ask again if you still need it." : "";
  const text = `Lunafold stopped your last turn before it ended, and now continues this session on ${home ? "your laptop" : "the cloud machine"}.${permission} Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly.`;
  runTurn(st, viewers, s, null, [{ type: "text", text }], "continuation");
}

function endTurn(st: State, viewers: Viewers, s: Detail, turnId: string, stopReason: string): void {
  emit(st, viewers, s.sessionId, "turn.ended", `turn:${turnId}:end`, { turnId, stopReason, error: null });
  if (movesAtTurnEnd(s)) {
    // A move waited for this reply (files-api.md §10.7): the session goes now, with no continuation.
    changed(st, viewers, s, { state: "handoff", currentTurn: null, moveAtTurnEnd: undefined, switchAtTurnEnd: undefined, lastActivityAt: Date.now() } as Partial<Detail>);
    later(600, () => arrive(st, viewers, s));
    return;
  }
  // modes.md §6.1: with a pick that this turn's agent was not opened for, the device gives the session back at its end.
  const lease = needsYes(perState(wishes, st).get(s.sessionId)?.mode ?? null) ? null : s.lease;
  changed(st, viewers, s, { state: "idle", currentTurn: null, lease, lastActivityAt: Date.now() } as Partial<Detail>);
  nextPrompt(st, viewers, s);
}

/** The first prompt that waits runs now. */
function nextPrompt(st: State, viewers: Viewers, s: Detail): void {
  const next = s.queue?.[0];
  if (!next) return;
  s.queue = s.queue.slice(1);
  later(300, () => runTurn(st, viewers, s, next.promptId, next.content));
}

/**
 * The owner picks the agent's mode (files-api.md §10.9): the router keeps the pick as `wantedAgentModeId` until an
 * agent runs in it. A device that holds the session applies it at once; with none, the next turn takes it first.
 */
function wantMode(st: State, viewers: Viewers, s: Detail, mode: string, laptopOk: boolean): void {
  perState(wishes, st).set(s.sessionId, { mode, laptopOk });
  changed(st, viewers, s, { wantedAgentModeId: mode === s.agentModeId ? undefined : mode } as Partial<Detail>);
  if (s.lease !== null) later(300, () => answerWish(st, viewers, s));
}

/**
 * An agent that was not opened for the picked mode (modes.md §6.1): the wish stays, and the device gives the session back
 * for an agent that is. At rest it does so at once, but for a session with no prompt yet, which no other agent could
 * resume. A reply goes on to its end (`endTurn`), or to an open question, which is cancelled: the reply is cut there and
 * goes on in the new mode.
 */
function giveBack(st: State, viewers: Viewers, s: Detail): void {
  const { currentTurn: turn, lease } = s;
  if (!turn && !st.events.get(s.sessionId)?.length) return;
  if (!turn) return changed(st, viewers, s, { lease: null });
  if (!s.permissions?.length) return;
  cutTurn(st, viewers, s, turn.turnId);
  // The router grants the session again in the same step: the page never sees it without a lease.
  const epoch = s.epoch + 1;
  const holder = { deviceId: s.lastHolderDeviceId ?? devicesOf(st).server.deviceId, where: s.where };
  emit(st, viewers, s.sessionId, "handoff", `handoff:${epoch}`, { from: holder, to: holder, epoch, reason: "handoff", continued: true });
  changed(st, viewers, s, { state: "handoff", epoch, lease: lease && { ...lease, epoch }, currentTurn: null });
  later(700, () => {
    changed(st, viewers, s, { state: "idle" });
    const text = "Lunafold restarted this session while you were working, and your last turn was interrupted. A permission request you made was cancelled; ask again if you still need it. Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly.";
    runTurn(st, viewers, s, null, [{ type: "text", text }], "continuation");
  });
}

/**
 * The holder's answer to the kept pick: the agent's `current_mode_update` record, then the ack that sets `agentModeId`.
 * A refusal is a canonical notice titled `Mode not changed` with the reason, and the mode stays as it was. `opened`: the
 * agent starts now, for this pick.
 */
function answerWish(st: State, viewers: Viewers, s: Detail, opened = false): void {
  const wish = perState(wishes, st).get(s.sessionId);
  if (!wish || !st.sessions.has(s.sessionId)) return;
  if (needsYes(wish.mode) && !opened && !perState(refusals, st).has(s.sessionId)) return giveBack(st, viewers, s);
  perState(wishes, st).delete(s.sessionId);
  const record = (key: string, update: Record<string, unknown>) =>
    emit(st, viewers, s.sessionId, "acp.update", `${key}:${ulid().toLowerCase()}`, { update, source: "runner", promptId: null, recordUuid: null, truncated: null });
  const reason = perState(refusals, st).get(s.sessionId);
  if (reason !== undefined) {
    perState(refusals, st).delete(s.sessionId);
    record("notice", { sessionUpdate: "notice", severity: "warning", title: MODE_NOT_CHANGED_TITLE, description: reason });
    changed(st, viewers, s, { wantedAgentModeId: undefined } as Partial<Detail>);
    return;
  }
  if (wish.mode !== s.agentModeId) record("mode", { sessionUpdate: "current_mode_update", currentModeId: wish.mode });
  changed(st, viewers, s, { agentModeId: wish.mode, agentModes: s.agentModes ? { ...s.agentModes, currentModeId: wish.mode } : s.agentModes, wantedAgentModeId: undefined } as Partial<Detail>);
}

/**
 * The owner takes his yes back (auth.md §4.5): a session in one of the two modes goes to `default`, at once where a device
 * holds it, else with its next message, and a default for new sessions that names one goes.
 */
export function endYes(st: State, viewers: Viewers): void {
  delete st.status.ownerYes;
  if (needsYes(st.status.settings.newSessionModes?.claude ?? null)) delete st.status.settings.newSessionModes;
  for (const s of st.sessions.values()) {
    const picked = needsYes(perState(wishes, st).get(s.sessionId)?.mode ?? null);
    if (picked) perState(wishes, st).delete(s.sessionId);
    if (needsYes(s.agentModeId)) {
      wantMode(st, viewers, s, "default", true);
      if (s.lease !== null) answerWish(st, viewers, s);
    } else if (picked) changed(st, viewers, s, { wantedAgentModeId: undefined } as Partial<Detail>);
  }
  viewers.statusChanged(st.status);
}

interface Schema {
  properties?: Record<string, { type?: string; enum?: unknown[]; minLength?: number }>;
  required?: string[];
}

/** files-api.md §10.8: required properties, types and enum values; returns the first bad field. */
function invalidField(schema: Schema, content: Record<string, unknown> | undefined): string | null {
  if (!content || typeof content !== "object") return "content";
  const props = schema.properties ?? {};
  for (const name of schema.required ?? []) if (!(name in content)) return name;
  for (const [name, v] of Object.entries(content)) {
    const p = props[name];
    if (!p) return name;
    if (p.enum && !p.enum.includes(v)) return name;
    if (p.type === "string" && (typeof v !== "string" || v.length < (p.minLength ?? 0))) return name;
    if (p.type === "boolean" && typeof v !== "boolean") return name;
    if (p.type === "number" && typeof v !== "number") return name;
    if (p.type === "integer" && !Number.isInteger(v)) return name;
  }
  return null;
}

/** How a request waiting for trust starts after the tap: the same start its create would have made. */
const trustStarts = new WeakMap<object, () => void>();

/** The runner registered the session of a create request: the request is `created` and its prompt runs. */
function start(st: State, viewers: Viewers, req: { requestId: string; state: string; sessionId: string | null; updatedAt: number }, body: Record<string, unknown>, now: number): void {
  if (req.state !== "starting") return;
  const id = crypto.randomUUID();
  const spaceId = String(body.spaceId ?? st.spaces[0]!.spaceId);
  const cwd = String(body.cwd ?? "");
  const { server } = devicesOf(st);
  // The first session of a workspace has none to be like.
  const base = [...st.sessions.values()][0] ?? sessionOf(new Story(id, server, spaceId, now), "", "");
  const s = {
    ...structuredClone(base),
    sessionId: id,
    title: null,
    cwd,
    spaceId,
    projectId: projectIdOf(st, viewers, spaceId, cwd),
    state: "idle",
    pausedReason: null,
    errorReason: null,
    where: "cloud",
    agentModeId: body.agentModeId ?? "default",
    canSetAgentMode: true,
    queue: [],
    queueLength: 0,
    permissions: [],
    elicitations: [],
    pendingInputs: 0,
    currentTurn: null,
    lastSeq: 0,
    createdAt: now,
    lastActivityAt: Date.now(),
  } as unknown as Detail;
  asAgent(s, String(body.agent));
  // As the router, the session names the request it was made of: the page that asked for it opens it at once.
  Object.assign(s, { createdFrom: req.requestId }, startedAs(st, body, String(body.agent)));
  if (s.lease) s.lease = { ...s.lease, sessionId: id, holderDeviceId: s.runnerDeviceId ?? s.lease.holderDeviceId };
  const prompt = Array.isArray(body.prompt) ? (body.prompt as Block[]) : [];
  const promptId = `prm_${ulid()}`;
  const late = prompt.length > 0 ? firstIsLate(st) : 0;
  // As the router: the first prompt is in the session's queue until its machine begins with it.
  if (late > 0) Object.assign(s, { queue: [{ promptId, content: prompt, from: { kind: "web_session", id: "" }, queuedAt: now, state: "delivering" }], queueLength: 1 });
  st.sessions.set(id, s);
  st.events.set(id, []);
  Object.assign(req, { state: "created", sessionId: id, updatedAt: Date.now() });
  viewers.sessionChanged(s);
  if (late > 0) {
    later(late, () => {
      if (!s.queue.some((q) => q.promptId === promptId)) return;
      s.queue = s.queue.filter((q) => q.promptId !== promptId);
      runTurn(st, viewers, s, promptId, prompt);
    });
  } else if (prompt.length) runTurn(st, viewers, s, promptId, prompt);
}

function getSession(st: State, id: string): Detail {
  const s = st.sessions.get(id);
  if (!s) fail(404, "session_not_found");
  return s as Detail;
}

export function sessionsRoutes(st: State, r: ApiReq, ws: WebSessionRec | null, viewers: Viewers): Out | null {
  const body = (r.body ?? {}) as Record<string, unknown>;
  if (!st.status.agentSessions && /^\/v1\/sessions(\/|$)/.test(r.path)) fail(403, "forbidden", { reason: "sessions_off" });
  if (r.path === "/v1/sessions" && r.method === "GET") {
    const archived = r.query.get("archived") === "1";
    const spaceId = r.query.get("spaceId");
    const list = [...st.sessions.values()]
      .filter((s) => s.archived === archived && (!spaceId || s.spaceId === spaceId))
      .sort((a, b) => b.lastActivityAt - a.lastActivityAt)
      .map(summary);
    return ok({ sessions: list, nextCursor: null });
  }
  if (r.path === "/v1/sessions" && r.method === "POST") {
    const key = String(body.idempotencyKey ?? "");
    if (!key) fail(422, "invalid_request", { field: "idempotencyKey" });
    if (!knowsAgent(st, body.agent)) fail(422, "invalid_request", { field: "agent" });
    const space = st.ns.get(String(body.spaceId ?? ""));
    if (!space) fail(422, "invalid_request", { field: "spaceId" });
    const cwd = String(body.cwd ?? "");
    if (cwd && space!.files.get(cwd)?.entry.kind !== "dir") fail(422, "invalid_request", { field: "cwd" });
    const at = pickedMachine(st, body.deviceId);
    if (at && "refused" in at) fail(at.refused.status, at.refused.code, at.refused.details);
    const mode = String(body.agentModeId ?? "default");
    if (!modeAllowed(st, mode)) fail(422, "invalid_request", { field: "agentModeId", reason: "not_allowed" });
    // D-378: a mode that approves by itself, where a computer would run the session, needs what a change to it needs.
    if (!asksFirst(mode) && !st.status.ownerYes && startsAt(st, body.deviceId)?.kind === "laptop") requireApproveStepUp(ws);
    const seen = st.prompts.get(`new:${key}`);
    if (seen) {
      if (seen.body !== JSON.stringify(body)) fail(422, "idempotency_mismatch");
      return ok(st.requests.get(String(seen.response)), 202);
    }
    const now = Date.now();
    const requestId = `req_${ulid(now)}`;
    const req = { requestId, state: "pending", pausedReason: null as string | null, sessionId: null as string | null, error: null, createdAt: now, updatedAt: now, spaceId: space!.id, cwd } as {
      requestId: string;
      state: string;
      pausedReason: string | null;
      sessionId: string | null;
      error: null;
      createdAt: number;
      updatedAt: number;
      spaceId: string;
      cwd: string;
      trust?: TrustCard;
    };
    st.requests.set(requestId, req as never);
    st.prompts.set(`new:${key}`, { body: JSON.stringify(body), response: requestId });
    trustStarts.set(req, () => start(st, viewers, req, body, now));
    // No machine takes it, and the hub says why.
    const hold = heldStarts(st);
    if (hold) {
      req.pausedReason = hold.reason;
      if (hold.reason) viewers.requestsChanged();
      return ok(req, 202);
    }
    const make = () => {
      if (req.state !== "starting") return;
      const why = failingStarts(st);
      if (why !== null) {
        Object.assign(req, { state: "failed", error: { code: "create_failed", message: why, retryable: false, details: {} }, updatedAt: Date.now() });
        viewers.requestsChanged();
        return;
      }
      // D-344: as the device answers trust_required, a folder whose files list commands waits for the owner's tap.
      const folder = `${space!.id}/${cwd}`;
      const card = perState(folderCards, st).get(folder);
      if (card && !perState(trustedFolders, st).get(folder)) {
        Object.assign(req, { state: "pending", pausedReason: "trust_needed", trust: { ...structuredClone(card), listedAt: Date.now() }, updatedAt: Date.now() });
        viewers.requestsChanged();
        return;
      }
      start(st, viewers, req, body, now);
    };
    /** Its machine takes it, now or once that is there again (modes.md §4): until then it is in the list, with the reason. */
    const take = () => {
      if (req.state !== "pending") return;
      const why = startWaits(st, body.deviceId);
      if (why !== req.pausedReason) {
        Object.assign(req, { pausedReason: why, updatedAt: Date.now() });
        viewers.requestsChanged();
      }
      if (why !== null) return later(300, take);
      Object.assign(req, { state: "starting", updatedAt: Date.now() });
      later(700, make);
    };
    if (startWaits(st, body.deviceId) !== null) take();
    else later(500, take);
    return ok(req, 202);
  }
  let m = /^\/v1\/session-requests\/([^/]+)\/trust$/.exec(r.path);
  if (m && r.method === "POST") {
    // files-api.md §10.3: the list the owner read, a passkey step-up within stepUpMaxAgeMs, then it starts.
    const req = st.requests.get(decodeURIComponent(m[1]!)) as unknown as Record<string, unknown> | undefined;
    if (!req) fail(404, "not_found");
    const card = req!.trust as TrustCard | undefined;
    if (!card || card.listedAt !== body.listedAt) fail(409, "invalid_state", { state: req!.state });
    requireStepUp(ws);
    perState(trustedFolders, st).set(`${card!.spaceId}/${card!.cwd}`, true);
    Object.assign(req!, { state: "starting", pausedReason: null, updatedAt: Date.now() });
    delete req!.trust;
    viewers.requestsChanged();
    const go = trustStarts.get(req!);
    later(700, () => go?.());
    return ok(req);
  }
  m = /^\/v1\/session-requests\/([^/]+)$/.exec(r.path);
  if (m) {
    const req = st.requests.get(decodeURIComponent(m[1]!)) as unknown as Record<string, unknown> | undefined;
    if (!req) fail(404, "not_found");
    if (r.method === "DELETE") {
      if (req!.state !== "pending" && req!.state !== "failed") fail(409, "invalid_state");
      Object.assign(req!, { state: "cancelled", pausedReason: null, updatedAt: Date.now() });
      delete req!.trust;
      viewers.requestsChanged();
    }
    return ok(req);
  }
  m = /^\/v1\/sessions\/([^/]+)(?:\/(.+))?$/.exec(r.path);
  if (!m) return null;
  const s = getSession(st, decodeURIComponent(m[1]!));
  const sub = m[2] ?? "";
  if (sub === "" && r.method === "GET") return ok(s);
  if (sub === "" && r.method === "PATCH") {
    if ("title" in body) s.title = body.title as string | null;
    if (typeof body.archived === "boolean") s.archived = body.archived;
    if (typeof body.pinned === "boolean") s.pinned = body.pinned;
    changed(st, viewers, s, {});
    return ok(summary(s));
  }
  if (sub === "" && r.method === "DELETE" && r.query.get("purge") === "1") {
    requireStepUp(ws);
    st.sessions.delete(s.sessionId);
    st.events.delete(s.sessionId);
    viewers.sessionsRemoved([s.sessionId]);
    return noContent();
  }
  if (sub === "events" && r.method === "GET") {
    const events = st.events.get(s.sessionId) ?? [];
    const limit = Number(r.query.get("limit") ?? 200);
    if (!Number.isInteger(limit) || limit < 1 || limit > 200) fail(422, "invalid_request", { field: "limit" });
    const before = r.query.get("beforeSeq");
    const after = r.query.get("afterSeq");
    if (before !== null && after !== null) fail(422, "invalid_request", { field: "afterSeq" });
    const retained = st.retainedFrom.get(s.sessionId) ?? 1;
    // Events below `retainedFrom` were purged: a page that holds none of the retained ones is gone.
    if (before !== null && Number(before) <= retained && retained > 1) fail(410, "events_purged");
    let page: CanonicalEvent[];
    if (after !== null) page = events.filter((e) => e.seq > Number(after)).slice(0, limit);
    else {
      const pool = before !== null ? events.filter((e) => e.seq < Number(before)) : events;
      page = pool.slice(Math.max(0, pool.length - limit));
    }
    const firstSeq = page[0]?.seq ?? 0;
    const lastSeq = page[page.length - 1]?.seq ?? 0;
    return ok({
      events: page,
      firstSeq,
      lastSeq,
      hasMoreBefore: page.length > 0 && firstSeq > 1,
      hasMoreAfter: page.length > 0 && lastSeq < (events[events.length - 1]?.seq ?? 0),
    });
  }
  if (sub === "trust" && r.method === "POST") {
    // files-api.md §10.3 (D-348): the prompt of a session at rest waits for its folder; after the tap it runs.
    if (!s.trust || s.trust.listedAt !== body.listedAt) fail(409, "invalid_state", { state: s.state });
    requireStepUp(ws);
    const next = s.queue[0];
    changed(st, viewers, s, { state: "handoff", pausedReason: null, trust: undefined, queue: s.queue.slice(1) } as Partial<Detail>);
    later(600, () => (next ? runTurn(st, viewers, s, next.promptId, next.content) : changed(st, viewers, s, { state: "idle" })));
    return ok({ session: summary(s) }, 202);
  }
  if (sub === "prompt" && r.method === "POST") {
    if (s.continuedBy) fail(409, "invalid_state", { state: "not_current", sessionId: s.continuedBy });
    const key = String(body.idempotencyKey ?? "");
    const raw = JSON.stringify(body);
    const seen = st.prompts.get(`${s.sessionId}:${key}`);
    if (seen) {
      if (seen.body !== raw) fail(422, "idempotency_mismatch");
      return ok(seen.response);
    }
    const content = Array.isArray(body.content) ? (body.content as Block[]) : [];
    // Pictures as the router takes them, and only ones whose bytes came first: a page that sends the prompt too early is seen.
    if (content.length === 0 || content.some((b) => !(b.type === "text" && typeof b.text === "string") && !isPicture(st, b))) fail(422, "invalid_request", { field: "content", reason: "block" });
    if (Buffer.byteLength(JSON.stringify(content)) > 65536) fail(413, "too_large", { limit: 65536 });
    // D-350: a prompt that changes plugins or Claude's settings needs the passkey.
    if (content.some((b) => /^\/(plugins?|marketplace|config|settings|auto-mode-setup|import)(\s|$)/.test((b.text ?? "").trim()))) requireStepUp(ws);
    if ((s.queue?.length ?? 0) >= 20) fail(409, "queue_full", { limit: 20 });
    const prompt = { promptId: `prm_${ulid()}`, content, from: { kind: "web_session", id: ws?.webSessionId ?? "" }, queuedAt: Date.now(), state: "queued" };
    const busy = s.state !== "idle";
    const again = startsAgain(st);
    let position = 0;
    if (!busy && s.where === "cloud" && powerAway(st)) {
      // Its server is off: the message waits for it, and starts nothing (modes.md §8.1).
      changed(st, viewers, s, { state: "paused", pausedReason: "machine_offline", queue: [prompt] as never });
    } else if (busy) {
      s.queue = [...(s.queue ?? []), prompt as never];
      position = s.queue.length - 1;
      changed(st, viewers, s, {});
    } else if (again > 0) {
      // After a pause nobody holds the session (modes.md §5.7): the machine that had it gets it again, and starts its agent.
      const on = s.lastHolderDeviceId ?? devicesOf(st).home.deviceId;
      const lease = givenTo({ ...s, lease: null } as Detail, on);
      changed(st, viewers, s, { state: "handoff", lease, epoch: s.epoch + 1, queue: [{ ...prompt, state: "delivering" }] as never });
      later(again / 2, () => changed(st, viewers, s, { lease: { ...lease!, status: "active" }, lastHolderDeviceId: on }));
      later(again, () => {
        s.queue = s.queue.filter((q) => q.promptId !== prompt.promptId);
        runTurn(st, viewers, s, prompt.promptId, content);
      });
    } else runTurn(st, viewers, s, prompt.promptId, content);
    const response = { prompt, position };
    st.prompts.set(`${s.sessionId}:${key}`, { body: raw, response });
    return ok(response, 202);
  }
  m = /^queue\/([^/]+)$/.exec(sub);
  if (m && r.method === "DELETE") {
    const p = (s.queue ?? []).find((q) => q.promptId === decodeURIComponent(m![1]!));
    if (!p) fail(404, "not_found");
    if (p!.state === "delivering") fail(409, "invalid_state");
    s.queue = s.queue.filter((q) => q !== p);
    changed(st, viewers, s, {});
    return noContent();
  }
  if (sub === "cancel" && r.method === "POST") {
    const turn = s.currentTurn;
    if (!turn) return ok({ sent: false }, 202);
    // A Stop that names a reply stops only that one: the owner never saw the one that runs now.
    if (body.turnId && body.turnId !== turn.turnId) return ok({ sent: false }, 202);
    later(250, () => {
      if (s.currentTurn?.turnId !== turn.turnId) return;
      for (const p of s.permissions ?? []) emit(st, viewers, s.sessionId, "permission.resolved", `perm:${p.requestId}:resolved`, { requestId: p.requestId, outcome: { outcome: "cancelled" }, by: "router", principal: null });
      for (const e of s.elicitations ?? []) emit(st, viewers, s.sessionId, "elicitation.resolved", `elic:${e.requestId}:resolved`, { requestId: e.requestId, response: { action: "cancel" }, by: "router", principal: null });
      s.permissions = [];
      s.elicitations = [];
      endTurn(st, viewers, s, turn.turnId, "cancelled");
    });
    return ok({ sent: true }, 202);
  }
  if (sub === "run-on" && r.method === "POST") {
    // The owner picks the machine (modes.md §4.1): any that is there, once the running reply has ended unless he says now.
    const when = body.when ?? "turn_end";
    if (when !== "now" && when !== "turn_end") fail(422, "invalid_request", { field: "when", reason: "enum" });
    if (pickStarts(st, body.deviceId)) {
      startPower(st, ws, (patch) => setPower(st, patch, (_, x, p) => changed(st, viewers, x, p)));
      viewers.statusChanged(st.status);
      changed(st, viewers, s, { where: "cloud", lease: null, runnerDeviceId: null, lastHolderDeviceId: body.deviceId as string, state: s.queue.length > 0 ? "paused" : "idle", pausedReason: s.queue.length > 0 ? "machine_offline" : null, continueOn: undefined });
      return ok({ session: summary(s) }, 202);
    }
    const at = pickedMachine(st, body.deviceId ?? null);
    if (!at || "refused" in at) return fail(at?.refused.status ?? 422, at?.refused.code ?? "invalid_request", at?.refused.details ?? { field: "deviceId", reason: "unknown" });
    const to = at.device;
    if (to.deviceId === (s.lease?.holderDeviceId ?? s.lastHolderDeviceId)) {
      if (!movesAtTurnEnd(s)) return ok({ changed: false });
      // A move that still waits is taken back (`lease.revoke_cancel`): the reply never notices.
      goesTo.delete(s);
      const state = s.permissions.length + s.elicitations.length > 0 ? "awaiting_permission" : "running";
      changed(st, viewers, s, { state, lease: s.lease && { ...s.lease, status: "active" }, moveAtTurnEnd: undefined, switchAtTurnEnd: undefined, canSwitchToLaptop: canGoHome(st, s) } as Partial<Detail>);
      return ok({ session: summary(s) }, 202);
    }
    // One that waited for its machine had something to do there: a prompt, or a reply that the machine's end had cut.
    const waited = s.state === "paused";
    goesTo.set(s, { to, cut: waited && s.queue.length === 0 });
    // What stopped it elsewhere need not hold there, and it moves already.
    const goes = { pausedReason: null, errorReason: null, errorMessage: undefined, continueOn: undefined, canSwitchToLaptop: undefined } as Partial<Detail>;
    if (when === "turn_end" && s.currentTurn !== null) {
      changed(st, viewers, s, { ...goes, state: "handoff", lease: handedTo(s, to.deviceId), moveAtTurnEnd: to.deviceId, switchAtTurnEnd: to.kind === "laptop" ? true : undefined } as Partial<Detail>);
      return ok({ session: summary(s) }, 202);
    }
    if (s.lease === null && to.kind === "machine" && !waited) {
      // At rest, and held by nobody: it is there. Nothing starts before its next prompt.
      changed(st, viewers, s, goes);
      arrive(st, viewers, s);
      return ok({ session: summary(s) }, 202);
    }
    changed(st, viewers, s, { ...goes, state: "handoff", moveAtTurnEnd: undefined, switchAtTurnEnd: undefined, ...(s.lease === null ? { ...placedOn(to), lastHolderDeviceId: s.lastHolderDeviceId } : {}), lease: handedTo(s, to.deviceId) } as Partial<Detail>);
    later(800, () => arrive(st, viewers, s));
    return ok({ session: summary(s) }, 202);
  }
  if (sub === "retry" && r.method === "POST") {
    // modes.md §3.3: error, or paused with a reason an owner retry clears; anything else 409 invalid_state.
    const retryable = s.state === "error" || (s.state === "paused" && OWNER_RETRY_REASONS.has(s.pausedReason ?? ""));
    if (!retryable) fail(409, "invalid_state", { state: s.state });
    changed(st, viewers, s, { state: "idle", errorReason: null, pausedReason: null, errorMessage: undefined } as Partial<Detail>);
    return ok({ session: summary(s) }, 202);
  }
  if (sub === "agent-mode" && r.method === "POST") {
    // files-api.md §10.9 (D-143), checked in the router's order: the body, the modes the web never picks (D-342), the
    // agent's modes, the session, the step-up.
    const raw = body.agentModeId;
    if (typeof raw !== "string" || raw.length < 1 || raw.length > 64) fail(422, "invalid_request", { field: "agentModeId", reason: "format" });
    const mode = raw as string;
    if (!modeAllowed(st, mode)) fail(422, "invalid_request", { field: "agentModeId", reason: "not_allowed" });
    const offered = (s.agentModes?.availableModes ?? []).map((m) => m.id);
    if (offered.length > 0 && !offered.includes(mode) && !needsYes(mode)) fail(422, "invalid_request", { field: "agentModeId", reason: "not_offered" });
    if (s.canSetAgentMode !== true) fail(409, "invalid_state", { state: s.state });
    // A mode that approves by itself is a standing allow: on the laptop it needs the step-up of an allow answer there,
    // or the owner's yes (D-378). The laptop applies it unless the session is on the server; `none` is a laptop's session
    // that never ran.
    const granted = asksFirst(mode) || st.status.ownerYes !== undefined;
    if (s.where !== "cloud" && !granted) requireApproveStepUp(ws);
    const laptopOk = granted || (ws?.stepUpAt != null && Date.now() - ws.stepUpAt <= D.stepUpApproveMaxAgeMs);
    wantMode(st, viewers, s, mode, laptopOk);
    return ok({ session: summary(s) }, 202);
  }
  if (sub === "resume" && r.method === "POST") {
    if (s.where === "none" && s.stateSync === "metadata") fail(409, "state_unavailable");
    return ok({ session: summary(s), uploadRequested: false });
  }
  m = /^permissions\/([^/]+)$/.exec(sub);
  if (m && r.method === "POST") {
    const rid = decodeURIComponent(m[1]!);
    const p = (s.permissions ?? []).find((x) => x.requestId === rid);
    if (!p) fail(409, "already_resolved");
    const outcome = (body.outcome ?? {}) as { outcome?: string; optionId?: string };
    const option = p!.options.find((o) => o.optionId === outcome.optionId);
    if (outcome.outcome !== "selected" || !option) fail(422, "invalid_request", { field: "optionId" });
    if (option!.kind.startsWith("allow") && s.where === "laptop" && !st.status.ownerYes) requireApproveStepUp(ws);
    s.permissions = s.permissions.filter((x) => x !== p);
    emit(st, viewers, s.sessionId, "permission.resolved", `perm:${rid}:resolved`, { requestId: rid, outcome: { outcome: "selected", optionId: option!.optionId }, by: "viewer", principal: { kind: "web_session", id: ws?.webSessionId } });
    changed(st, viewers, s, { state: "running" });
    const turn = s.currentTurn;
    const script = scripts.get(st);
    later(400, () => {
      // The turn was cut in the meantime: its machine sleeps, or the owner picked another one.
      if (turn && s.currentTurn?.turnId !== turn.turnId) return;
      const allowed = option!.kind.startsWith("allow");
      const printed = script ? script.output(s, p!.toolCall.title ?? "") : "ok  \tall 42 tests passed";
      emit(st, viewers, s.sessionId, "acp.update", `tool:${p!.toolCall.toolCallId}:result`, {
        update: { sessionUpdate: "tool_call_update", toolCallId: p!.toolCall.toolCallId, status: allowed ? "completed" : "failed", content: [{ type: "content", content: { type: "text", text: allowed ? printed : "The user rejected this." } }] },
        source: "transcript",
        promptId: null,
        recordUuid: null,
        truncated: null,
      });
      if (turn && !script?.worksOn?.(s, allowed ? "yes" : "no")) endTurn(st, viewers, s, turn.turnId, "end_turn");
    });
    return ok({ resolved: true });
  }
  m = /^elicitations\/([^/]+)$/.exec(sub);
  if (m && r.method === "POST") {
    const rid = decodeURIComponent(m[1]!);
    const e = (s.elicitations ?? []).find((x) => x.requestId === rid);
    if (!e) fail(409, "already_resolved");
    const response = (body.response ?? {}) as { action?: string; content?: Record<string, unknown> };
    if (!["accept", "decline", "cancel"].includes(response.action ?? "")) fail(422, "invalid_request", { field: "action" });
    if (response.action === "accept") {
      const field = invalidField(e!.requestedSchema as unknown as Schema, response.content);
      if (field !== null) fail(422, "invalid_request", { field });
    }
    s.elicitations = s.elicitations.filter((x) => x !== e);
    emit(st, viewers, s.sessionId, "elicitation.resolved", `elic:${rid}:resolved`, { requestId: rid, response, by: "viewer", principal: { kind: "web_session", id: ws?.webSessionId } });
    const turn = s.currentTurn;
    changed(st, viewers, s, { state: "running" });
    if (turn) later(300, () => endTurn(st, viewers, s, turn.turnId, "end_turn"));
    return ok({ resolved: true });
  }
  return null;
}

/** The session is gone (purged or archived elsewhere) and no viewer was told: only a later snapshot shows it. */
/** The server is on again: what waits there goes on by itself (modes.md §8.1). */
export function serverIsBack(st: State, viewers: Viewers): void {
  if (powerAway(st)) return;
  for (const s of st.sessions.values()) {
    if (s.state !== "paused" || s.pausedReason !== "machine_offline" || s.lastHolderDeviceId !== st.status.machine.deviceId) continue;
    // Its change of the agent goes on (agents.ts), and the messages with that.
    if (s.agentChange && s.agentChange.state !== "failed") continue;
    changed(st, viewers, s, { state: "idle", pausedReason: null });
    if (s.queue.length > 0) nextPrompt(st, viewers, s);
  }
}

export function forgetSession(st: State, id: string): boolean {
  st.events.delete(id);
  return st.sessions.delete(id);
}

export { cutTurn, emit as emitEvent, endTurn, runTurn, changed as sessionChanged };
