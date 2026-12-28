// Device → router session messages (stream.md §5; modes.md §5.2–§5.6, §6, §7).
import {
  DEFAULT_SESSION_MODE,
  DEFAULTS,
  EPHEMERAL_SESSION_UPDATES,
  HANDOVER_START,
  TERMINAL_LIVE_UPDATES,
  type CanonicalEvent,
  type CanonicalEventInput,
  type Continuation,
  type ErrorBody,
  type Lease,
  type LeaseRenewal,
  type LeaseRequestResult,
  type ResumeFrom,
} from "../../../../contracts/ts/src/index.ts";
import { FilesError, validatePath } from "../../../../contracts/ts/src/files-service.ts";
import { isRecord } from "../../lib/json.ts";
import type { StoredDevice } from "../devices.ts";
import type { OutMsg } from "../hub.ts";
import { ownerAnswers } from "../agents.ts";
import { agentNs } from "../files/engine.ts";
import { needsYes } from "../owner-yes.ts";
import { parseFolderTrust } from "../trust.ts";
import { changeDone, clockOfChange, currentOf, endChange, failChange, newOneRuns, saysNothing } from "./conversation.ts";
import { parseEventInput } from "./events.ts";
import { leaseView, newSessionRec, reportMode, type SessionRec } from "./model.ts";
import type { Sessions } from "./sessions.ts";

/** The sending connection: its device and `hello.instanceId`. */
export interface Conn {
  device: StoredDevice;
  instanceId: string | null;
}

const SID = /^[A-Za-z0-9._:-]{1,128}$/;
const REQ = /^req_[0-7][0-9a-hjkmnp-tv-z]{25}$/;
/** ACP updates relayed live, and Lunafold's own kinds for a terminal's live text (stream.md §8.6, D-145). */
const EPHEMERAL = new Set<string>([...EPHEMERAL_SESSION_UPDATES, ...TERMINAL_LIVE_UPDATES]);
const CONTINUATION_REASONS = new Set<unknown>([
  "sleep",
  "lease_expired",
  "mode_change",
  "bring_back",
  "return_to_laptop",
  "self_fence",
  "resize",
  "shutdown",
  "owner",
  "agent_restarted",
  "input_timeout",
  "none",
]);
const TURN_STATES = new Set<unknown>(["idle", "mid_turn", "awaiting_permission", "unknown"]);
const STATE_SYNC_RANK: Record<SessionRec["stateSync"], number> = { metadata: 0, partial: 1, full: 2 };

export const badMessage = (field: string, reason = "format") => new FilesError("invalid_message", `invalid ${field}`, { field, reason });

function sid(m: Record<string, unknown>, field = "sessionId"): string {
  const v = m[field];
  if (typeof v !== "string" || !SID.test(v)) throw badMessage(field);
  return v;
}

function epochOf(m: Record<string, unknown>): number {
  const v = m["epoch"];
  if (typeof v !== "number" || !Number.isSafeInteger(v) || v < 0) throw badMessage("epoch");
  return v;
}

function staleEpoch(s: SessionRec | null, sessionId: string): FilesError {
  return new FilesError("stale_epoch", "the session lease moved on", {
    sessionId,
    currentEpoch: s?.epoch ?? 0,
    holderDeviceId: s?.lease?.holderDeviceId ?? null,
  });
}

function known(ss: Sessions, id: string): SessionRec {
  const s = ss.get(id);
  if (s === null || s.request !== null) throw new FilesError("session_not_found", "unknown session; register it first", { sessionId: id });
  return s;
}

/** modes.md §5.3 rules (a)–(c) for WebSocket writes. */
function fenced(s: SessionRec, c: Conn, epoch: number, kind: "state" | "events" | "ephemeral"): boolean {
  if (epoch !== s.epoch) return false;
  const l = s.lease;
  if (l !== null) {
    return (
      l.holderDeviceId === c.device.deviceId &&
      (l.status === "active" || l.status === "revoking") &&
      (s.holderInstanceId === null || s.holderInstanceId === c.instanceId)
    );
  }
  if (kind !== "events" || s.lostEpochs.includes(epoch)) return false;
  if (epoch > 0) return s.lastHolderDeviceId === c.device.deviceId;
  return s.registeredByDeviceId === c.device.deviceId;
}

function activate(ss: Sessions, s: SessionRec, c: Conn, at: number): void {
  const l = s.lease!;
  l.status = "active";
  l.expiresAt = at + DEFAULTS.leaseTtlMs;
  l.grantMsgId = null;
  s.nextGrantReason = null;
  s.lastHolderDeviceId = c.device.deviceId;
  if (s.behind !== c.device.deviceId) s.behind = null; // the word of the one that ran it last
  s.holderInstanceId = c.instanceId;
  s.mayStillRun = null;
  ss.touch(s, at);
}

// -- session.register ---------------------------------------------------------------------------

export function onRegister(ss: Sessions, c: Conn, m: Record<string, unknown>, at: number, spaceExists: (id: string) => boolean): { sessionId: string; created: boolean } {
  const r = m["session"];
  if (!isRecord(r)) throw badMessage("session", "type");
  const sessionId = sid(r);
  if (sessionId.startsWith("req_")) throw badMessage("session.sessionId");
  const agent = r["agent"];
  if (typeof agent !== "string" || !/^[a-z][a-z0-9_-]{0,31}$/.test(agent)) throw badMessage("session.agent");
  const spaceId = r["spaceId"];
  if (typeof spaceId !== "string" || !spaceExists(spaceId)) throw new FilesError("invalid_request", "unknown space", { field: "session.spaceId", reason: "unknown" });
  const folder = (field: string): string => {
    const v = r[field];
    if (typeof v !== "string") throw badMessage(`session.${field}`);
    try {
      validatePath(v, true);
    } catch {
      throw badMessage(`session.${field}`);
    }
    return v;
  };
  const cwd = folder("cwd");
  const startCwd = r["startCwd"] === undefined ? null : folder("startCwd");
  const title = r["title"];
  if (title !== null && typeof title !== "string") throw badMessage("session.title");
  const kind = r["kind"];
  if (kind !== "tui" && kind !== "acp") throw badMessage("session.kind");
  const stateSync = r["stateSync"];
  if (stateSync !== "metadata" && stateSync !== "partial" && stateSync !== "full") throw badMessage("session.stateSync");
  const stateBytes = r["stateBytes"];
  if (stateBytes !== null && !(typeof stateBytes === "number" && Number.isSafeInteger(stateBytes) && stateBytes >= 0)) throw badMessage("session.stateBytes");
  const updatedAt = r["updatedAt"];
  if (typeof updatedAt !== "number" || !Number.isSafeInteger(updatedAt)) throw badMessage("session.updatedAt");
  const createdAt = r["createdAt"];
  if (createdAt !== null && !(typeof createdAt === "number" && Number.isSafeInteger(createdAt))) throw badMessage("session.createdAt");
  const attached = r["attached"];
  if (attached !== null && !(isRecord(attached) && attached["kind"] === "tui" && typeof attached["wrapped"] === "boolean")) throw badMessage("session.attached");
  const requestId = r["requestId"];
  if (requestId !== undefined && requestId !== null && (typeof requestId !== "string" || !REQ.test(requestId))) throw badMessage("session.requestId");
  const trust = r["trust"] === undefined ? null : parseFolderTrust(r["trust"]);
  if (r["trust"] !== undefined && trust === null) throw badMessage("session.trust");

  const d = c.device;
  let s = ss.get(sessionId);
  const created = s === null;
  const req = typeof requestId === "string" ? ss.get(requestId) : null;
  // The answer to a session.create names its session for the first time. The device can have named it as one of its own a
  // moment before, when it told of all its sessions after a lost connection: it is the request's from now on (D-986).
  const answers = req?.request?.sessionId === null && (s === null || (s.epoch === 0 && s.registeredByDeviceId === d.deviceId));
  // D-344, D-345: what a created session started with, and on a laptop what is in a folder that the agent itself trusts
  // there, becomes the record of the folder. Any other list is one that nobody trusted, so it is not recorded (D-349).
  const started = req?.request != null && req.lease?.holderDeviceId === d.deviceId && req.spaceId === spaceId && req.cwd === cwd;
  const recorded =
    trust !== null &&
    (started || (d.kind === "laptop" && trust.agentTrusted)) &&
    ss.trust.record(spaceId, cwd, agent, d.kind, trust.items, trust.agentTrusted ? "agent" : "start", at);
  if (req?.request != null && req.lease?.holderDeviceId === d.deviceId) {
    // The answer names a new session. One that ran before, or that another device registered, keeps its own mode and
    // lease: a request must not hand its mode, or its holder, to a session of another device (D-374).
    if (s !== null && (s.epoch > 0 || s.registeredByDeviceId !== d.deviceId)) throw badMessage("session.sessionId", "not_new");
    // session.create answered: the lease moves from the request id to the agent's session id (stream.md §5).
    s ??= newSessionRec(sessionId, at, { agent, spaceId, cwd, createdFrom: req.sessionId, createdAt: createdAt ?? at, registeredByDeviceId: d.deviceId });
    const lease = req.lease;
    if (lease.grantMsgId !== null) ss.dropOutbox(d.deviceId, lease.grantMsgId);
    s.lease = { ...lease, status: lease.status === "granted" ? "active" : lease.status, expiresAt: lease.status === "granted" ? at + DEFAULTS.leaseTtlMs : lease.expiresAt, grantMsgId: null };
    s.epoch = Math.max(s.epoch, req.epoch);
    s.lastHolderDeviceId = d.deviceId;
    s.holderInstanceId = req.holderInstanceId ?? c.instanceId;
    s.homeLaptopId = req.homeLaptopId;
    s.staysInCloud = req.staysInCloud === true;
    s.resumeFrom = req.resumeFrom;
    s.agentModeId = req.request.agentModeId ?? DEFAULT_SESSION_MODE; // the mode session.create named (D-341)
    s.pickedModeId = needsYes(s.agentModeId) ? s.agentModeId : null; // picked in New session (D-374)
    s.pickedOn = d.kind;
    s.laptopModeId = req.request.laptopOk === true && !ownerAnswers(d, agent, s.agentModeId) ? s.agentModeId : null; // D-378
    ss.yesAnswer(s.agentModeId, d.deviceId, false);
    s.createdFrom = req.sessionId;
    const prompt = req.request.prompt;
    if (prompt !== null && !s.queue.some((q) => q.promptId === prompt.promptId)) {
      // The device delivers the create prompt itself; it leaves the queue with its turn.started.
      s.queue.unshift({ ...prompt, state: "delivering", deliveredEpoch: s.epoch, deliveredAt: at });
      s.wordless = true;
    }
    if (req.changeOver !== true) req.request.state = "created";
    req.request.sessionId = sessionId;
    req.request.updatedAt = at;
    req.lease = null;
    req.holderInstanceId = null;
    ss.touch(req, at);
  } else if (s !== null && s.request !== null) {
    throw badMessage("session.sessionId");
  }
  // It was used when the device says, also when that was long before the hub heard of it (D-877).
  s ??= newSessionRec(sessionId, at, { registeredByDeviceId: d.deviceId, createdAt: createdAt ?? null, lastActivityAt: Math.min(updatedAt, at) });
  if (answers && req?.request != null) {
    // The new session of a change of the agent (handoff.md §13). One that was given up meanwhile comes too late, and stays hidden.
    if (req.changeOf !== undefined) {
      s.changeOf = req.changeOf;
      s.wordless = true;
      // It is only told to go on, which waits for its project too, and nobody hears of that before its reply starts.
      if (req.request.prompt === null) clockOfChange(ss, s, "project", at);
    }
    if (req.changeOver === true) {
      s.changeOver = true;
      s.createdFrom = req.sessionId;
      req.request.sessionId = sessionId;
      ss.touch(req, at);
      if (s.lease !== null) {
        s.lease.revoke = null; // the device knows it by this id now
        ss.revoke(s, "stop", "now", at);
      }
    }
  }
  if (ss.takesOver(d, s)) s.registeredByDeviceId = d.deviceId;
  if (created) ss.put(s, d); // it runs where it started (modes.md §1)
  const newFolder = ss.projects.rehome(s, created, spaceId, cwd, startCwd, at);
  s.agent = agent;
  ss.host.files.ensureAgentNamespace(agent, at); // its first session made one
  s.spaceId = spaceId;
  s.cwd = cwd;
  s.agentTitle = title === null ? null : (title as string).slice(0, 200);
  if (s.createdAt === null && createdAt !== null) s.createdAt = createdAt as number;
  s.kind = s.lease?.kind ?? kind;
  // stateSync is what the registering device uploaded; what storage holds never shrinks. A machine registering its
  // materialized copy as metadata must not undo the laptop's upload, or the session waits for that laptop (modes.md §4).
  if (STATE_SYNC_RANK[stateSync] > STATE_SYNC_RANK[s.stateSync]) s.stateSync = stateSync;
  s.stateBytes = stateBytes as number | null;
  if ((s.lastHolderDeviceId ?? s.registeredByDeviceId) === d.deviceId) {
    s.behind = r["behind"] === true ? d.deviceId : null;
    s.filesOnly = r["filesOnly"] === true;
    delete s.unheard;
  }
  if (stateSync !== "metadata" && s.behind == null) {
    // The device uploaded the state (modes.md §3.2: clears state_unavailable). One that says so with nothing stored is not
    // asked again and again: the question it has stays open until its time is over (modes.md §4).
    if (ss.transcript(s) !== null) s.uploadRequested = false;
    if (s.stickyPause === "state_unavailable") s.stickyPause = null;
  }
  // D-606: a report of the session ends the brake, but not the one that a holder sends just before it gives it back.
  if (s.lease?.holderDeviceId !== d.deviceId) s.giveBacks = null;
  s.lastActivityAt = Math.max(s.lastActivityAt, Math.min(updatedAt, at));
  if (attached !== null) {
    const a = attached as { wrapped: boolean; pid?: unknown };
    const same = s.attached?.deviceId === d.deviceId;
    s.attached = { deviceId: d.deviceId, kind: "tui", wrapped: a.wrapped, since: same ? s.attached!.since : at, pid: typeof a.pid === "number" ? a.pid : null };
  } else if (s.attached?.deviceId === d.deviceId) {
    s.attached = null;
    if (s.stickyPause === "open_in_stale_terminal") s.stickyPause = null;
  }
  // The device reports what has the session open now: its remembered wrapper is either attached again or gone.
  if (s.staleWrapper?.deviceId === d.deviceId) s.staleWrapper = null;
  for (const p of ss.parts) p.registers?.(ss, s, d, r, at);
  ss.touch(s, at);
  if (newFolder) ss.projects.adopt(s, at);
  ss.evaluate(s, at);
  if (recorded) ss.settleTrust(spaceId, at);
  return { sessionId, created };
}

// -- session.state ------------------------------------------------------------------------------

export function onState(ss: Sessions, c: Conn, m: Record<string, unknown>, at: number): void {
  const id = sid(m);
  const epoch = epochOf(m);
  const state = m["state"];
  if (state !== "idle" && state !== "running" && state !== "awaiting_permission") throw badMessage("state");
  const s = known(ss, id);
  if (!fenced(s, c, epoch, "state")) throw staleEpoch(s, id);
  if (!s.holderReported) {
    // The first state of an epoch clears a sticky error (modes.md §3.1).
    s.errorReason = null;
    s.errorMessage = null;
  }
  // `idle` alone does not end a cut reply: agents say something right after every resume (modes.md §5.2 item 5, D-603).
  if (state !== "idle" || m["cutReply"] === "done") ss.cutReplyDone(s, state !== "idle");
  if (state === "idle") for (const [turnId, p] of Object.entries(s.turnPrompts)) if (p.ended === "other") ss.messageDone(s, turnId);
  s.giveBacks = null;
  s.holderReported = true;
  s.holderState = state;
  // push.md §4: only with awaiting_permission, and a value this router does not know counts as a permission.
  const ask = state === "awaiting_permission" ? m["terminalAsk"] : undefined;
  s.terminalAsk = ask === undefined || ask === null ? null : ask === "question" || ask === "plan" ? ask : "permission";
  // modes.md §4.1: a session that an older router gave the machine has its place there too. A state sent during a pick's
  // revoke must not set it, or the pick would go back to the machine.
  if (c.device.kind === "machine" && s.lease !== null && s.lease.revoke === null) s.staysInCloud = true;
  const snap = m["snapshot"];
  if (isRecord(snap)) {
    if ("usage" in snap) s.usage = isRecord(snap["usage"]) ? (snap["usage"] as SessionRec["usage"]) : null;
    if ("agentModes" in snap) {
      s.agentModes = snap["agentModes"] ?? null;
      reportMode(s, isRecord(snap["agentModes"]) ? snap["agentModes"]["currentModeId"] : null);
    }
    if ("availableCommands" in snap) s.availableCommands = snap["availableCommands"] ?? null;
    if ("configOptions" in snap) s.configOptions = snap["configOptions"] ?? null;
    if ("title" in snap) s.agentTitle = typeof snap["title"] === "string" ? snap["title"].slice(0, 200) : null;
  }
  ss.touch(s, at);
  if (s.changeOf !== undefined && state === "idle" && saysNothing(ss, s)) changeDone(ss, s, at);
  ss.evaluate(s, at);
}

// -- session.events / session.ephemeral -----------------------------------------------------------

/** A device from before D-739 takes the text between two agents, in the new one's transcript, for the owner's words. */
function handedOver(s: SessionRec, c: Conn, e: CanonicalEventInput): boolean {
  if (s.continues === undefined || c.device.capabilities.includes("agents") || e.type !== "acp.update") return false;
  const { sessionUpdate, content } = e.data.update as { sessionUpdate?: unknown; content?: { text?: unknown } };
  return sessionUpdate === "user_message_chunk" && String(content?.text).startsWith(HANDOVER_START);
}

export function onEvents(ss: Sessions, c: Conn, m: Record<string, unknown>, at: number): { seqs: number[]; lastSeq: number } {
  const id = sid(m);
  const epoch = epochOf(m);
  const list = m["events"];
  if (!Array.isArray(list) || list.length < 1 || list.length > 200) throw badMessage("events", "count");
  const s = known(ss, id);
  if (!fenced(s, c, epoch, "events")) throw staleEpoch(s, id);
  const inputs = list.map((e, i) => {
    try {
      return parseEventInput(e);
    } catch (err) {
      if (err instanceof FilesError && err.code === "too_large") throw err;
      const field = err instanceof FilesError ? String(err.details?.["field"] ?? "events") : "events";
      throw new FilesError("invalid_message", `invalid event ${i}`, { field: `events[${i}].${field}`, reason: "format" });
    }
  });
  const seqs: number[] = [];
  const fresh: CanonicalEvent[] = [];
  for (const input of inputs) {
    if (handedOver(s, c, input)) {
      seqs.push(s.lastSeq); // nobody is shown it
      continue;
    }
    const r = ss.events.insert(s, input, c.device.deviceId, epoch, at);
    seqs.push(r.seq);
    if (r.event !== null) {
      fresh.push(r.event);
      ss.applyEvent(s, r.event, at);
    }
  }
  ss.broadcast(s, fresh);
  ss.touch(s, at);
  ss.evaluate(s, at);
  return { seqs, lastSeq: s.lastSeq };
}

/**
 * Live frames this object dropped since it woke, by reason (stream.md §8.6, D-144): counts only, never a frame's
 * content. They are dropped without an answer, so a session that shows no live text could not be told from one that
 * sends none. A debug log line names the reason at the 1st, 10th, 100th... drop.
 */
const ephemeralDrops = new Map<string, number>();

export function droppedEphemeral(): Record<string, number> {
  return Object.fromEntries(ephemeralDrops);
}

function dropEphemeral(reason: string, sessionId: unknown, c: Conn): void {
  const count = (ephemeralDrops.get(reason) ?? 0) + 1;
  ephemeralDrops.set(reason, count);
  if (!/^10*$/.test(String(count))) return;
  console.debug(JSON.stringify({ level: "debug", msg: "session.ephemeral dropped", reason, count, sessionId: typeof sessionId === "string" ? sessionId.slice(0, 128) : null, deviceId: c.device.deviceId }));
}

/** Why a live frame of `epoch` is not the lease holder's (modes.md §5.3 for `session.ephemeral`); null when it is. */
function notHolder(s: SessionRec, c: Conn, epoch: number): string | null {
  if (epoch !== s.epoch) return "stale_epoch";
  const l = s.lease;
  if (l === null) return "no_lease";
  if (l.holderDeviceId !== c.device.deviceId) return "not_holder";
  if (l.status !== "active" && l.status !== "revoking") return "lease_not_active";
  if (s.holderInstanceId !== null && s.holderInstanceId !== c.instanceId) return "other_instance";
  return null;
}

export function onEphemeral(ss: Sessions, c: Conn, m: Record<string, unknown>, at: number): void {
  const id = m["sessionId"];
  const list = m["events"];
  if (typeof id !== "string" || typeof m["epoch"] !== "number" || !Array.isArray(list) || list.length < 1 || list.length > 200) return dropEphemeral("bad_frame", id, c);
  const s = ss.get(id);
  if (s === null || s.request !== null) return dropEphemeral("unknown_session", id, c);
  const why = notHolder(s, c, m["epoch"]);
  if (why !== null) return dropEphemeral(why, id, c);
  const events = list.filter(
    (e) => isRecord(e) && Number.isSafeInteger(e["n"]) && Number.isSafeInteger(e["ts"]) && isRecord(e["update"]) && EPHEMERAL.has(String(e["update"]["sessionUpdate"])),
  );
  if (events.length < list.length) dropEphemeral("bad_event", id, c);
  if (events.length > 0) ss.relayEphemeral(s, events, at);
}

// -- leases -------------------------------------------------------------------------------------

export function onLeaseRequest(ss: Sessions, c: Conn, m: Record<string, unknown>, at: number, holderKind: (id: string) => string | null): LeaseRequestResult {
  const id = sid(m);
  const kind = m["kind"];
  if (kind !== "tui" && kind !== "acp") throw badMessage("kind");
  const reason = m["reason"];
  if (reason !== "tui_prompt" && reason !== "tui_started" && reason !== "local_new" && reason !== "local_resume") throw badMessage("reason");
  const s = known(ss, id);
  const d = c.device;
  const tui = reason === "tui_prompt" || reason === "tui_started";
  if (tui && d.kind !== "laptop") throw new FilesError("forbidden", "only a laptop's terminal asks for a session", { required: ["laptop"] });
  if (ss.host.sessionsOn && (s.continuedBy !== undefined || s.changing || s.changeOver === true || newOneRuns(ss, s, at))) {
    // Another agent has the conversation, or is about to (handoff.md §13): the terminal says which.
    const now = currentOf(ss, s);
    const holds = now.lease?.holderDeviceId ?? ss.place(now)?.deviceId ?? d.deviceId;
    throw new FilesError("lease_held", "another agent goes on with this conversation", { holderDeviceId: holds, holderKind: holderKind(holds), agent: s.agentChange?.agent ?? now.agent, sessionId: now.sessionId });
  }
  // While Lunafold's own sessions are off, only a reply that runs elsewhere and messages that are not here yet refuse a
  // terminal (modes.md §6, D-1097): the text of the conversation says which copy is newer.
  const typed = tui && !ss.host.sessionsOn;
  const held = (why: "running" | "behind", message: string, deviceId: string) =>
    new FilesError("lease_held", message, { holderDeviceId: deviceId, holderKind: holderKind(deviceId), ...(typed ? { why } : {}) });
  const l = s.lease;
  const theirs = l !== null && l.holderDeviceId !== d.deviceId;
  // Its holder, or the device whose process may still run it (modes.md §5.6).
  const holder = theirs ? (typed && ss.rests(s) ? null : l.holderDeviceId) : typed ? null : ss.waitsFor(s, d.deviceId, c.instanceId, at);
  if (holder !== null) throw held("running", "another device holds the session", holder);
  const answer = (): LeaseRequestResult => {
    const t = typed ? ss.host.files.tree.get(agentNs(s.agent), `sessions/${id}/transcript.jsonl`) : null;
    return { lease: leaseView(s)!, ...(t === null ? {} : { transcript: { version: t.version, size: t.size, contentId: t.contentId ?? "", deviceId: t.deviceId } }) };
  };
  const sameInstance = s.holderInstanceId === null || s.holderInstanceId === c.instanceId;
  if (l !== null && !theirs && l.kind === kind && l.status !== "granted" && sameInstance) return answer();
  // modes.md §6: only a pick moves a session between laptop and machine, and no request undoes one that is on its way. A
  // laptop takes a session of another laptop, since the owner sits at it; no server takes one of another server (§2).
  const place = ss.place(s);
  if (!typed && place !== null && place.deviceId !== d.deviceId && !(place.kind === "laptop" && d.kind === "laptop")) {
    throw new FilesError("lease_held", "the session stays where the owner put it", { holderDeviceId: place.deviceId, holderKind: place.kind });
  }
  const missing = s.behind != null && s.behind !== d.deviceId && !(typed && s.filesOnly === true);
  // The person sent the message again: he goes on without what is missing, and nobody waits for it any more (D-1098).
  const anyway = typed && reason === "tui_prompt" && m["anyway"] === true;
  if (missing && !anyway) throw held("behind", "another device has a part of the session that is not in the hub yet", s.behind!);
  if (theirs) ss.expire(s, at, "superseded", "lease_expired", true); // its reply rests, and somebody types here
  else if (l !== null) {
    if (l.kind !== kind && ss.busy(s)) throw new FilesError("lease_held", "the session is busy under another runner kind", { holderDeviceId: d.deviceId, holderKind: d.kind });
    // Kind switch while idle (or a stale grant): end the old lease, grant a new epoch (modes.md §5.2 item 7).
    ss.withdrawGrant(s, at, false);
  }
  if (missing) s.behind = null;
  ss.grant(s, d, tui ? "tui_request" : "prompt", at, { kind, activeInstance: c.instanceId });
  return answer();
}

export function onRenew(ss: Sessions, c: Conn, m: Record<string, unknown>, at: number): { leases: LeaseRenewal[] } {
  const list = m["leases"];
  if (!Array.isArray(list) || list.length > 10_000) throw badMessage("leases");
  const out: LeaseRenewal[] = [];
  for (const item of list) {
    if (!isRecord(item)) throw badMessage("leases");
    const id = sid(item);
    const epoch = epochOf(item);
    const s = ss.get(id);
    const l = s?.lease ?? null;
    const ok = l !== null && l.holderDeviceId === c.device.deviceId && l.epoch === epoch && (s?.holderInstanceId === null || s?.holderInstanceId === c.instanceId);
    if (!ok) {
      out.push({ sessionId: id, epoch, ok: false, expiresAt: null });
      continue;
    }
    if (l.status === "granted") activate(ss, s!, c, at);
    l.expiresAt = at + DEFAULTS.leaseTtlMs;
    // D-185: until presence.awake or a hello, a renew does not move a sleeping laptop's lease past its sleep deadline.
    if (c.device.sleepDeadline != null) l.expiresAt = Math.min(l.expiresAt, c.device.sleepDeadline);
    ss.store.save(s!);
    out.push({ sessionId: id, epoch, ok: true, expiresAt: l.expiresAt });
  }
  return { leases: out };
}

/** A word of a later version is no reason to refuse a release (D-607). The router alone fills in the message (D-604) and the system (D-865). */
function parseContinuation(v: unknown): Continuation {
  if (!isRecord(v) || typeof v["needed"] !== "boolean" || typeof v["reason"] !== "string" || typeof v["turnState"] !== "string") throw badMessage("continuation");
  const { prompt: _p, fromOs: _o, ...rest } = v;
  const reason = CONTINUATION_REASONS.has(v["reason"]) ? v["reason"] : "none";
  const turnState = TURN_STATES.has(v["turnState"]) ? v["turnState"] : "unknown";
  return { ...rest, reason, turnState } as unknown as Continuation;
}

function parseResumeFrom(v: unknown): ResumeFrom {
  if (!isRecord(v) || !Number.isSafeInteger(v["agentSeq"]) || !isRecord(v["spaceSeqs"])) throw badMessage("resumeFrom");
  return v as unknown as ResumeFrom;
}

/** Componentwise maximum of two ResumeFroms (modes.md §5.2 item 8, CR-2). */
export function maxResume(a: ResumeFrom, b: ResumeFrom): ResumeFrom {
  const spaceSeqs: Record<string, number> = { ...a.spaceSeqs };
  for (const [k, v] of Object.entries(b.spaceSeqs)) spaceSeqs[k] = Math.max(spaceSeqs[k] ?? 0, v);
  const ta = a.transcript;
  const tb = b.transcript;
  return { agentSeq: Math.max(a.agentSeq, b.agentSeq), spaceSeqs, transcript: ta === null ? tb : tb === null ? ta : ta.version >= tb.version ? ta : tb };
}

export function onRelease(ss: Sessions, c: Conn, m: Record<string, unknown>, at: number): Record<string, never> | { stale: true } {
  const id = sid(m);
  const epoch = epochOf(m);
  const continuation = parseContinuation(m["continuation"]);
  const resumeFrom = parseResumeFrom(m["resumeFrom"]);
  const s = ss.get(id);
  const l = s?.lease ?? null;
  if (s === null || l === null || l.holderDeviceId !== c.device.deviceId || l.epoch !== epoch || (s.holderInstanceId !== null && s.holderInstanceId !== c.instanceId)) {
    // The old holder's word that its agent is gone: nobody waits for it any more (modes.md §5.6, D-401).
    if (s?.mayStillRun?.epoch === epoch && ss.waitsFor(s, c.device.deviceId, c.instanceId, at) === null) {
      s.mayStillRun = null;
      ss.touch(s, at);
      ss.evaluate(s, at);
    }
    return { stale: true };
  }
  // modes.md §5.2 item 8: only `none` in so many words, after a state, says that nothing is left. A device from before D-603
  // says `needed: false` for a sleep or a move also about a cut reply that it did not start yet.
  const nothingLeft = s.holderReported && !continuation.needed && (m["continuation"] as Record<string, unknown>)["reason"] === "none";
  const { needed, turnId: _t, prompt: _p, ...how } = continuation;
  const turnId = continuation.turnId ?? null;
  // A failed sign-in put the message of that reply back into the queue: it goes from there (CR-18).
  const putBack = turnId !== null && s.queue.some((q) => q.first === turnId);
  const stopped = ss.endStopped(s, at);
  // One that names the stored conversation comes after its flush, so what is done is stored.
  if (s.holderReported && resumeFrom.transcript != null) s.turnPrompts = ss.openMessages(s);
  // A terminal that asked for the session, and closed again, was never told of the cut reply that still waits.
  if (nothingLeft && l.asked !== true) s.pendingContinuation = null;
  const typed = ss.typed(l.kind);
  if (typed) {
    if (needed) ss.leavesBehind(s, c.device.deviceId); // it went to sleep, or stopped, in its reply
  } else if (!nothingLeft && !stopped && ((s.holderReported && needed && !putBack) || ss.holdsMessage(s))) {
    ss.cutReply(s, turnId, needed ? how : { reason: how.reason, turnState: "mid_turn", cutAt: at, fromDeviceId: c.device.deviceId }, at);
  } else if (ss.unsaved(s).length > 0) ss.cutReply(s, null, { reason: how.reason, turnState: "unknown", cutAt: at, fromDeviceId: c.device.deviceId }, at);
  if (s.holderReported) ss.missingFiles(s, how, c.device.deviceId);
  s.turnPrompts = {};
  if (s.holderReported) {
    s.resumeFrom = resumeFrom;
    if (resumeFrom.transcript == null) s.unheard = true;
    else delete s.unheard;
    if (continuation.reason === "input_timeout") s.stickyPause = "input_timeout";
  } else {
    s.resumeFrom = maxResume(s.resumeFrom ?? ss.heads(s), ss.heads(s));
    if (l.revoke === null && !typed) ss.gaveBack(s, c.device, at);
  }
  for (const p of ss.parts) p.releases?.(ss, s, c.device, m, at);
  if (l.kind === "acp" && s.currentTurn !== null) {
    // The holder cut this reply and could not say so (handoff.md §2.1 R2).
    const { turnId } = s.currentTurn;
    ss.emit(s, "turn.ended", `turn:${turnId}:end`, { turnId, stopReason: "handoff", error: null }, at);
  }
  ss.endInputs(s, at);
  ss.requeueDelivering(s, c.device.deviceId);
  ss.dropMessages(s, c.device.deviceId, epoch, at, true);
  if (l.status === "granted") s.nextGrantReason = null; // an answer to the grant, like its ack
  s.lease = null;
  s.holderReported = false;
  s.holderState = null;
  s.holderInstanceId = null;
  if (s.request?.state === "starting") s.request.state = "pending"; // as in expire()
  ss.touch(s, at);
  ss.evaluate(s, at);
  return {};
}

export function onCreateFailed(ss: Sessions, c: Conn, m: Record<string, unknown>, at: number): void {
  const requestId = m["requestId"];
  if (typeof requestId !== "string" || !REQ.test(requestId)) throw badMessage("requestId");
  const e = m["error"];
  if (!isRecord(e) || typeof e["code"] !== "string") throw badMessage("error");
  const s = ss.get(requestId);
  if (s?.request == null || s.lease?.holderDeviceId !== c.device.deviceId) return;
  if (s.lease.grantMsgId !== null) ss.dropOutbox(c.device.deviceId, s.lease.grantMsgId);
  s.lease = null;
  if (s.changeOver === true) return ss.touch(s, at); // nobody waits for it any more
  const ft = e["code"] === "trust_required" ? parseFolderTrust(e["details"]) : null;
  if (ft !== null && ft.items.length > 0) {
    // D-344: the folder's own files can run commands nobody trusted, so the request waits for the owner's tap.
    s.request.state = "pending";
    s.request.updatedAt = at;
    ss.waitForTrust(s, c.device, ft.items, at);
    ss.evaluate(s, at);
    return;
  }
  if (e["code"] === "mode_not_allowed") ss.yesAnswer(s.request.agentModeId, c.device.deviceId, true);
  ss.failRequest(s, { code: e["code"], message: typeof e["message"] === "string" ? e["message"].slice(0, 1000) : e["code"], retryable: e["retryable"] === true } as ErrorBody, at);
}

/**
 * D-348: the holder of a granted session did not start its agent, since the folder lists commands that nobody trusted.
 * The session waits for the owner; the holder releases the lease with the continuation it was granted.
 */
export function onTrustNeeded(ss: Sessions, c: Conn, m: Record<string, unknown>, at: number): { paused: true } {
  const id = sid(m);
  const epoch = epochOf(m);
  const ft = parseFolderTrust(m["trust"]);
  if (ft === null) throw badMessage("trust");
  const s = known(ss, id);
  if (!fenced(s, c, epoch, "state")) throw staleEpoch(s, id);
  ss.waitForTrust(s, c.device, ft.items, at);
  return { paused: true };
}

// -- acks and refusals of router messages ---------------------------------------------------------

/** The device acked an outbox message. Returns an error frame to send back (late grant acks, modes.md §5.4). */
export function onAck(ss: Sessions, c: Conn, sent: OutMsg, at: number): FilesError | null {
  switch (sent.type) {
    case "lease.granted":
    case "session.create": {
      const lease = sent["lease"] as Lease;
      const s = ss.get(lease.sessionId);
      if (s !== null && s.lease !== null && s.lease.epoch === lease.epoch && s.lease.holderDeviceId === c.device.deviceId) {
        if (s.lease.status === "granted") activate(ss, s, c, at);
        return null;
      }
      if (s?.request?.state === "created") return null;
      return staleEpoch(s, lease.sessionId);
    }
    case "lease.revoke": {
      const s = ss.get(String(sent["sessionId"]));
      const l = s?.lease;
      if (s != null && l?.revoke != null && l.epoch === sent["epoch"] && l.revoke.when === sent["when"]) {
        l.revoke.heardAt = at;
        ss.touch(s, at);
      }
      return null;
    }
    case "session.prompt": {
      const s = ss.get(String(sent["sessionId"]));
      const promptId = (sent["prompt"] as { promptId?: string }).promptId;
      const q = s?.queue.find((x) => x.promptId === promptId);
      if (s !== null && q !== undefined && q.state === "delivering" && s.lease?.epoch === sent["epoch"]) {
        q.deliveredEpoch = sent["epoch"] as number;
        q.deliveredAt = at;
        ss.touch(s, at);
      }
      return null;
    }
    case "session.set_mode": {
      // D-143: the holder acks once the agent's own set_mode returned, so the session is in that mode now.
      const s = ss.get(String(sent["sessionId"]));
      const w = s?.agentModeWish ?? null;
      if (s === null || w === null || w.state !== "sent" || w.epoch !== sent["epoch"] || w.agentModeId !== sent["agentModeId"]) return null;
      w.state = "applied";
      if (s.lease?.epoch === w.epoch) s.agentModeId = w.agentModeId;
      ss.yesAnswer(w.agentModeId, c.device.deviceId, false);
      ss.touch(s, at);
      ss.evaluate(s, at);
      return null;
    }
    default:
      return null;
  }
}

/** The device answered an outbox message with an error. */
export function onRefused(ss: Sessions, c: Conn, sent: OutMsg, error: { code?: unknown; message?: unknown; details?: unknown }, at: number): void {
  if (sent.type === "lease.granted" || (sent.type === "session.create" && error.code === "stale_epoch")) {
    const lease = sent["lease"] as Lease;
    const s = ss.get(lease.sessionId);
    if (s?.lease?.epoch !== lease.epoch || s.lease.status !== "granted") return;
    const stale = error.code === "stale_epoch";
    if (!stale) s.nextGrantReason = null; // an answer to the grant, like its ack
    ss.withdrawGrant(s, at, false);
    // modes.md §5.4 (D-404): the device ended that epoch already. The next one is above all it knows, and goes out now.
    if (!stale) return;
    const current = isRecord(error.details) ? error.details["currentEpoch"] : undefined;
    if (typeof current === "number" && Number.isSafeInteger(current)) s.epoch = Math.max(s.epoch, current);
    ss.touch(s, at);
    ss.evaluate(s, at);
  } else if (sent.type === "session.create") {
    const s = ss.get(String(sent["requestId"]));
    if (s?.request == null || s.lease?.holderDeviceId !== c.device.deviceId) return;
    s.lease = null;
    ss.failRequest(s, { code: typeof error.code === "string" ? error.code : "create_failed", message: typeof error.message === "string" ? error.message : "session.create failed", retryable: false } as ErrorBody, at);
  } else if (sent.type === "session.prompt") {
    const s = ss.get(String(sent["sessionId"]));
    if (s === null) return;
    ss.requeueDelivering(s, null, true);
    ss.touch(s, at);
  } else if (sent.type === "session.set_mode") {
    const s = ss.get(String(sent["sessionId"]));
    const w = s?.agentModeWish ?? null;
    if (s === null || w === null || w.state !== "sent" || w.epoch !== sent["epoch"] || w.agentModeId !== sent["agentModeId"]) return;
    // `invalid_state`: the session was leaving that holder, or its agent was not opened for the mode (modes.md §6.1), so
    // the wish goes to the next one. Any other answer refuses the mode (the holder said why in a notice, stream.md §5),
    // and prompts are delivered again.
    if (error.code === "invalid_state") w.state = "skipped";
    else s.agentModeWish = s.pickedModeId = null;
    if (error.code === "mode_not_allowed") ss.yesAnswer(w.agentModeId, c.device.deviceId, true);
    ss.touch(s, at);
    ss.evaluate(s, at);
  } else if (sent.type === "session.upload_request") {
    // It has no conversation of the session, or could not send it. What is stored decides then (modes.md §4, D-605).
    const s = ss.get(String(sent["sessionId"]));
    if (s === null) return;
    if (s.behind === c.device.deviceId && error.code !== "session_not_found") {
      if (s.changing) return s.changing.to === undefined ? failChange(ss, s, "state_unavailable", at) : undefined;
      s.stickyPause = "state_unavailable"; // a part of it is only there: an owner retry asks again
      ss.touch(s, at);
      return;
    }
    if (s.behind === c.device.deviceId) s.behind = null; // what it had alone is gone
    s.uploadRequested = true;
    s.uploadAskedAt = 0;
    ss.touch(s, at);
    ss.evaluate(s, at);
  } else if (sent.type === "session.permission_response" || sent.type === "session.elicitation_response") {
    const s = ss.get(String(sent["sessionId"]));
    if (s === null) return;
    // Still open only where the holder left out the option that was picked, and the session stays there.
    const open = error.code === "mode_not_allowed" && s.lease?.epoch === sent["epoch"] && s.lease?.revoke?.when !== "now";
    ss.takeBackAnswer(s, sent, open, at);
    ss.touch(s, at);
  }
}

// -- connection lifecycle -----------------------------------------------------------------------

/** modes.md §2 (D-403): two processes ran on one system, as far as the devices say; the earlier one is gone then. */
export const sameSystem = (a: string | null | undefined, b: string | null): boolean => a == null || b === null || a === b;

/**
 * `hello` from `bootId`, before the device's own record of it changes: leases of other instances end (CR-4), and nobody
 * waits for a process of the same system. A grant that `held` names counts as acked (D-404). Returns welcome.leases.
 */
export function onHello(ss: Sessions, c: Conn, bootId: string | null, held: unknown, at: number): Lease[] {
  const d = c.device;
  const names = new Set((Array.isArray(held) ? held : []).filter(isRecord).map((h) => `${h["sessionId"]} ${h["epoch"]}`));
  for (const s of ss.store.list()) {
    const w = s.mayStillRun ?? null;
    if (w !== null && w.deviceId === d.deviceId && w.instanceId !== c.instanceId && sameSystem(w.bootId, bootId)) {
      s.mayStillRun = null;
      ss.store.save(s);
    }
    ss.uploadAgain(s, d, at);
    if (s.giveBacks?.deviceId === d.deviceId) {
      s.giveBacks = null; // D-606
      ss.store.save(s);
    }
    const l = s.lease;
    if (l === null || l.holderDeviceId !== d.deviceId) continue;
    if (l.status === "granted") {
      if (names.has(`${s.sessionId} ${l.epoch}`)) {
        if (l.grantMsgId !== null) ss.dropOutbox(d.deviceId, l.grantMsgId);
        activate(ss, s, c, at);
      } else if (ss.waitsFor(s, d.deviceId, c.instanceId, at) !== null) ss.withdrawGrant(s, at, false); // sent to the other process
    } else if (s.holderInstanceId !== null && s.holderInstanceId !== c.instanceId) {
      ss.expire(s, at, "superseded", "lease_expired", sameSystem(d.bootId, bootId));
    }
  }
  return ss.store
    .list()
    .filter((s) => s.lease !== null && s.lease.holderDeviceId === d.deviceId && s.lease.status !== "granted")
    .map((s) => leaseView(s)!);
}

/** A device socket closed: prompts sent to it and not acked go back to the queue (modes.md §7). */
export function onSocketClosed(ss: Sessions, d: StoredDevice, at: number): void {
  for (const s of ss.store.list()) {
    if (s.lease?.holderDeviceId !== d.deviceId) continue;
    if (!s.queue.some((q) => q.state === "delivering" && q.deliveredAt === undefined)) continue;
    ss.requeueDelivering(s, d.deviceId, true);
    ss.touch(s, at);
  }
}

/** SIGKILL follows SIGTERM by 2 s when a device stops its agent (handoff.md §2.1 R3). */
const AGENT_KILL_GRACE_MS = 2000;

/**
 * D-185: when the leases of a laptop that announced its sleep at `at` end: the budget it announced (at most
 * `sleepFlushBudgetMs`), or its agent's longest stop when that is longer (the cancel, the exit, SIGKILL 2 s after
 * SIGTERM; the device sends its release only once the agent is gone), plus `sleepReleaseGraceMs`.
 */
export function sleepDeadline(at: number, flushBudgetMs: unknown): number {
  const announced = typeof flushBudgetMs === "number" && Number.isSafeInteger(flushBudgetMs) && flushBudgetMs >= 0 ? flushBudgetMs : DEFAULTS.sleepFlushBudgetMs;
  const agentStop = DEFAULTS.acpCancelWaitMs + DEFAULTS.agentExitWaitMs + AGENT_KILL_GRACE_MS;
  return at + Math.max(Math.min(announced, DEFAULTS.sleepFlushBudgetMs), agentStop) + DEFAULTS.sleepReleaseGraceMs;
}

/**
 * `presence.sleeping` (CR-30): open inputs of the device's sessions end. A laptop's leases end at its
 * `sleepDeadline` at the latest (D-185, modes.md §5.5).
 */
export function onSleeping(ss: Sessions, d: StoredDevice, at: number): boolean {
  let busy = false;
  for (const s of ss.store.list()) {
    if (s.lease?.holderDeviceId !== d.deviceId) continue;
    if (d.sleepDeadline != null && s.lease.expiresAt > d.sleepDeadline) {
      s.lease.expiresAt = d.sleepDeadline;
      ss.store.save(s);
    }
    if (ss.busy(s)) busy = true;
    if (s.permissions.length + s.elicitations.length > 0) {
      ss.endInputs(s, at);
      ss.touch(s, at);
    }
  }
  return busy;
}

/** Device deletion (CR-24): expiry actions for every lease it holds; nothing is deliverable to it. */
export function onDeviceRevoked(ss: Sessions, d: StoredDevice, at: number): void {
  for (const s of ss.store.list()) {
    if (s.behind === d.deviceId) {
      s.behind = null; // what it had alone comes no more
      ss.touch(s, at);
    }
    const l = s.lease;
    if (l?.holderDeviceId === d.deviceId) {
      if (l.status === "granted") ss.withdrawGrant(s, at, false);
      else ss.expire(s, at, "device_revoked", "lease_expired");
    }
    // Its place is another computer now. A message that waits goes on there; a cut reply that nobody asked for there does not.
    const wasPlace = d.kind === "laptop" && s.staysInCloud !== true && (s.homeLaptopId === d.deviceId || (s.homeLaptopId === null && d.primary));
    if (wasPlace && s.lease === null && s.request === null && s.queue.length === 0 && ss.needsRunner(s)) {
      s.waitsForPerson = true;
      ss.touch(s, at);
    }
  }
}

/** A recovery that takes the deployment back (auth.md §6): no lease outlives it, and nothing that waits runs after it. */
export function endOrders(ss: Sessions, at: number): void {
  for (const s of ss.store.list()) {
    if (s.changing) {
      s.startWaits = null; // no server starts for what waited
      endChange(ss, s, at);
    }
    if (s.lease === null && !ss.needsRunner(s) && !s.trustWait && !s.agentModeWish && !s.startWaits) continue;
    if (s.lease?.status === "granted") ss.withdrawGrant(s, at, false);
    else ss.expire(s, at, "device_revoked", "lease_expired");
    if (s.request?.state === "pending") Object.assign(s.request, { state: "cancelled", updatedAt: at });
    s.queue = [];
    s.turnPrompts = {};
    s.pendingContinuation = s.nextGrantReason = s.agentModeWish = s.startWaits = null;
    ss.endTrustWait(s, at);
    ss.touch(s, at);
  }
  ss.trust.forget();
}
