// Session routes (files-api.md §10; modes.md §6–§7; handoff.md §6; stream.md §10).
import {
  DEFAULT_SESSION_MODE,
  DEFAULTS,
  type AcpPermissionOption,
  type PausedReason,
  type PromptContentBlock,
  type QueuedPrompt,
} from "../../../contracts/ts/src/index.ts";
import { FilesError, validatePath } from "../../../contracts/ts/src/files-service.ts";
import { sha256Hex } from "../lib/crypto.ts";
import { newId } from "../lib/ids.ts";
import { canonicalJson, isRecord, utf8Bytes } from "../lib/json.ts";
import { lacks, ownerAnswers, phoneModes, startsIn } from "./agents.ts";
import type { StoredDevice } from "./devices.ts";
import { bodyOf, forbid, idemKey, invalid, isDevice, optBool, optStr, pageLimit, queryBool, queryInt, reply, requireStepUp, route, steppedUp, type Req, type Route } from "./http.ts";
import { idemLookup, idemStore } from "./idem.ts";
import { checksYes, needsYes, yesCovers } from "./owner-yes.ts";
import { cannotGoOn, changeLacks, conversationOf, currentOf, endChange, givenOf, giveUp, newOne, startChange, unsent } from "./sessions/conversation.ts";
import { newSessionRec, summaryOf, type SessionRec } from "./sessions/model.ts";
import type { Sessions } from "./sessions/sessions.ts";
import { FIRST_AGENT, isAdded } from "./settings.ts";

const BLOB_URI = /^lunafold-blob:[0-9a-f]{64}$/;
/**
 * Prompts that Claude Code runs as a command of its own, with no question, and that change what later runs unasked on
 * the device: a plugin's code (the adapter's plugin-command.js), the settings of the owner's next terminals
 * (`/config permissionMode=acceptEdits`), the rules of Auto mode's second model, another tool's MCP servers.
 */
const SETUP_PROMPT = /^\/(?:plugins?|marketplace|config|settings|auto-mode-setup|import)(?:\s|$)/;

/**
 * auth.md §4.4: whether the request passed what a laptop asks for `mode`. A mode that approves by itself is a standing
 * allow, so it needs what an allow answer needs there: the step-up of that age, or the owner's yes (D-378). A mode in
 * which the agent asks first grants nothing: Claude's are known, those of another agent are the ones that `d` says.
 */
function passesLaptop(req: Req, d: StoredDevice | null, agent: string, mode: string): boolean {
  return ownerAnswers(d, agent, mode) || yesCovers(req.app, agent) || steppedUp(req, DEFAULTS.stepUpApproveMaxAgeMs);
}
/** modes.md §3.3: the pauses an owner retry clears; every other pause clears on its own. */
const RETRYABLE = new Set<PausedReason>(["machine_start_failed", "input_timeout", "agent_auth_failed", "space_too_large", "state_unavailable"]);

function sessionsOf(req: Req): Sessions {
  return req.app.sessions;
}

function load(req: Req): SessionRec {
  const s = sessionsOf(req).require(req.params["id"]!);
  s.derived = sessionsOf(req).derive(s, req.at);
  return s;
}

/** The session to give something to do: only the one that a person sees takes a message, a pick or a mode (handoff.md §13). */
function loadCurrent(req: Req): SessionRec {
  const s = load(req);
  onlyCurrent(req, s);
  return s;
}

function onlyCurrent(req: Req, s: SessionRec): void {
  if (s.continuedBy !== undefined) throw new FilesError("invalid_state", "another agent goes on with this conversation", { state: "not_current", sessionId: currentOf(sessionsOf(req), s).sessionId });
  if (s.changeOf !== undefined) throw changes();
}

const changes = () => new FilesError("invalid_state", "the agent of the conversation is being changed", { state: "agent_change" });

function from(req: Req): QueuedPrompt["from"] {
  const p = req.principal!;
  return { kind: p.kind === "web_session" ? "web_session" : p.kind === "admin" ? "admin" : "device", id: p.id };
}

/** Idempotent 2xx replies keyed by (principal, route, key) (files-api.md §1). */
async function idempotent(req: Req, route: string, body: Record<string, unknown>, run: () => { status: number; body: unknown }) {
  const key = idemKey(body);
  const p = req.principal!;
  const scope = { principalKind: p.kind, principalId: p.id, route, key };
  const hash = await sha256Hex(canonicalJson(body));
  const hit = idemLookup(req.app.db, scope, hash, req.at);
  if (hit !== null) return reply(hit.status, hit.body);
  const out = run();
  idemStore(req.app.db, scope, hash, out.status, out.body, req.at);
  return reply(out.status, out.body);
}

/** Prompt content: `text` blocks (MUST) and offloaded `image` blocks (COULD), ≤ promptMaxBytes serialized. */
export function parsePromptContent(v: unknown, field = "content"): PromptContentBlock[] {
  if (!Array.isArray(v) || v.length < 1 || v.length > 100) throw invalid(field, "count");
  const out: PromptContentBlock[] = [];
  for (const b of v) {
    if (!isRecord(b)) throw invalid(field, "type");
    if (b["type"] === "text" && typeof b["text"] === "string") out.push({ type: "text", text: b["text"] } as PromptContentBlock);
    else if (b["type"] === "image" && typeof b["mimeType"] === "string" && /^image\/[a-z0-9.+-]+$/.test(b["mimeType"]) && b["data"] === "" && typeof b["uri"] === "string" && BLOB_URI.test(b["uri"])) {
      out.push({ type: "image", mimeType: b["mimeType"], data: "", uri: b["uri"] } as PromptContentBlock);
    } else throw invalid(field, "block");
  }
  const size = utf8Bytes(JSON.stringify(out));
  if (size > DEFAULTS.promptMaxBytes) throw new FilesError("too_large", "the prompt is too large", { limitName: "promptMaxBytes", limit: DEFAULTS.promptMaxBytes, actual: size });
  return out;
}

/**
 * files-api.md §10.6 (D-350): a prompt that changes the plugins or the settings of a device needs the passkey. The
 * adapter reads a command in the last block of a prompt, so every text block that starts like one counts.
 */
function guardSetup(req: Req, content: PromptContentBlock[] | null): void {
  if (content?.some((b) => b.type === "text" && SETUP_PROMPT.test(b.text.trim())) === true) requireStepUp(req);
}

// -- list, read, update, delete ---------------------------------------------------------------------

function list(req: Req) {
  const ss = sessionsOf(req);
  const spaceId = req.query["spaceId"];
  const archived = queryBool(req.query, "archived");
  const limit = pageLimit(req.query);
  const cursor = req.query["cursor"] ?? "";
  const all = ss
    .sessions()
    .filter((s) => (spaceId === undefined || spaceId === "" || s.spaceId === spaceId) && s.archived === archived)
    .sort((a, b) => b.lastActivityAt - a.lastActivityAt || (a.sessionId < b.sessionId ? -1 : a.sessionId > b.sessionId ? 1 : 0));
  let start = 0;
  if (cursor !== "") {
    const dot = cursor.indexOf(".");
    const t = Number(cursor.slice(0, dot));
    const id = cursor.slice(dot + 1);
    if (dot < 0 || !Number.isSafeInteger(t)) throw invalid("cursor", "format");
    start = all.findIndex((s) => s.lastActivityAt < t || (s.lastActivityAt === t && s.sessionId > id));
    if (start < 0) start = all.length;
  }
  const page = all.slice(start, start + limit);
  for (const s of page) s.derived = ss.derive(s, req.at);
  const last = page[page.length - 1];
  return reply(200, { sessions: page.map((s) => summaryOf(s)), nextCursor: start + limit < all.length && last !== undefined ? `${last.lastActivityAt}.${last.sessionId}` : null });
}

function get(req: Req) {
  return reply(200, sessionsOf(req).detail(load(req)));
}

function patch(req: Req) {
  const s = load(req);
  const b = bodyOf(req);
  if ("title" in b) {
    const t = b["title"];
    if (t !== null && (typeof t !== "string" || Array.from(t).length < 1 || Array.from(t).length > 200)) throw invalid("title", "length");
    s.customTitle = t as string | null;
  }
  const archived = optBool(b, "archived");
  const pinned = optBool(b, "pinned");
  if (archived !== undefined && archived !== s.archived) {
    for (const x of conversationOf(sessionsOf(req), s)) {
      x.archived = archived;
      if (archived) x.startWaits = null; // no server starts for one that he put away
      sessionsOf(req).touch(x, req.at);
    }
    req.app.projects.touch(s, req.at);
  }
  if (pinned !== undefined) s.pinned = pinned;
  sessionsOf(req).touch(s, req.at);
  return reply(200, summaryOf(s));
}

async function remove(req: Req) {
  if (!queryBool(req.query, "purge")) throw new FilesError("method_not_allowed", "sessions are deleted only with purge=1", { allow: ["GET", "PATCH"] });
  requireStepUp(req);
  const s = load(req);
  const all = conversationOf(sessionsOf(req), s); // what a person sees as one session goes as one
  const held = all.find((x) => x.lease !== null || x.changing);
  if (held !== undefined) throw new FilesError("invalid_state", "the session holds a lease; wait until it is idle", { state: held.changing ? "agent_change" : (held.derived?.state ?? "idle") });
  for (const x of all) await req.app.purgeSession(x, { kind: "web_session", id: req.principal!.id, name: req.principal!.name });
  req.app.projects.touch(s, req.at);
  for (const x of all) sessionsOf(req).remove(x.sessionId);
  req.app.warnings.security("session_purged", { sessionId: s.sessionId }, req.at);
  req.app.statusChanged();
  return reply(204);
}

// -- the device of a session (modes.md §4.1, D-452) -------------------------------------------------------

/** The machine or laptop that the body's `deviceId` names. No session runs on a copied server (modes.md §2, D-403). */
function deviceOf(req: Req): StoredDevice {
  const id = bodyOf(req)["deviceId"];
  const d = typeof id === "string" ? req.app.devices.get(id) : null;
  const copied = d?.kind === "machine" && d.deviceId !== req.app.devices.machine()?.deviceId;
  if (d === null || d.revokedAt !== null || copied) throw invalid("deviceId", "unknown");
  return d;
}

/** `d` when it can take the session now; a pick of any other is refused before anything changes. */
function able(req: Req, s: SessionRec, d: StoredDevice | null): StoredDevice {
  const reason = d === null ? "laptop_away" : sessionsOf(req).refuses(s, d, req.at);
  if (d !== null && reason === null) return d;
  const lack = d === null || s.agent === FIRST_AGENT ? null : sessionsOf(req).lack(d, s.agent);
  if (lack !== null && (reason === "agent_not_available" || reason === "agent_auth_missing")) throw lacks(d!, lack);
  if (d?.kind === "laptop" && reason === "state_unavailable") throw new FilesError("state_unavailable", "only another device has all of this session", { deviceId: s.behind ?? s.registeredByDeviceId });
  if (d?.kind !== "machine") throw new FilesError("laptop_not_present", "the laptop is not present");
  throw new FilesError("machine_unavailable", "the machine cannot take the session now", { deviceId: d.deviceId, reason });
}

/**
 * modes.md §8.1 (D-759): the pick of a server that is off is the owner's Start. Refused before the session changes. True:
 * it starts `later`, once the router has all of the session.
 */
function startFor(req: Req, d: StoredDevice, later = false): boolean {
  const { orders } = req.app;
  if (orders.pick(d.deviceId) !== "starts") return false;
  if (orders.startNeedsUnlock(d.deviceId)) requireStepUp(req);
  if (later) return true;
  if (orders.start(d.deviceId, null) === null && orders.pick(d.deviceId) === "waits") return false;
  throw new FilesError("machine_unavailable", "the machine could not be started", { deviceId: d.deviceId, reason: "machine_offline" });
}

// -- new sessions (files-api.md §10.3) -------------------------------------------------------------------

async function create(req: Req) {
  const b = bodyOf(req);
  const ss = sessionsOf(req);
  const agent = b["agent"];
  if (typeof agent !== "string") throw invalid("agent", "type");
  if (!isAdded(agent, req.app.settings().agents)) throw invalid("agent", "unknown");
  const spaceId = b["spaceId"];
  const space = typeof spaceId === "string" ? req.app.files.nsRow(spaceId) : null;
  if (space === null || space.kind !== "space") throw invalid("spaceId", "unknown");
  const cwd = b["cwd"];
  if (typeof cwd !== "string") throw invalid("cwd", "type");
  validatePath(cwd, true);
  if (cwd !== "" && req.app.files.tree.get(space.id, cwd)?.kind !== "dir") throw invalid("cwd", "not_a_directory");
  const content = b["prompt"] === null || b["prompt"] === undefined ? null : parsePromptContent(b["prompt"], "prompt");
  const asked = b["agentModeId"];
  if (asked !== undefined && (typeof asked !== "string" || asked.length < 1 || asked.length > 64)) throw invalid("agentModeId", "format");
  guardSetup(req, content);
  return idempotent(req, "POST /v1/sessions", b, () => {
    const at = req.at;
    const requestId = newId("req_", at);
    const prompt: QueuedPrompt | null = content === null ? null : { promptId: newId("prm_", at), content, from: from(req), queuedAt: at, state: "queued" };
    const s = newSessionRec(requestId, at, {
      agent,
      spaceId: space.id,
      cwd,
      homeLaptopId: req.app.devices.primaryLaptop()?.deviceId ?? null,
      // modes.md §1 (D-451): a request that names no device, as an older page's, starts where the stored mode says.
      staysInCloud: req.app.settings().mode === "cloud",
      request: { requestId, state: "pending", prompt, agentModeId: null, laptopOk: false, error: null, sessionId: null, createdAt: at, updatedAt: at },
    });
    const picked = b["deviceId"] === undefined ? null : deviceOf(req);
    const known = picked ?? ss.place(s);
    // D-341: a session always starts in a named mode: the one that asks, or the first that its device names, when the request names none.
    const agentModeId = (asked as string | undefined) ?? phoneModes(known, agent)?.[0] ?? DEFAULT_SESSION_MODE;
    if (agent === FIRST_AGENT && !startsIn(req.app, known, agent, agentModeId)) throw invalid("agentModeId", "not_allowed");
    if (picked !== null) ss.put(s, able(req, s, picked));
    // D-735: nothing is stored for a device that cannot start the agent. One that never connected yet has not said.
    const lack = agent === FIRST_AGENT || known === null || (picked === null && known.instanceId === null) ? null : ss.lackAtStart(known, agent, at);
    if (lack !== null) throw lacks(known!, lack);
    if (!startsIn(req.app, known, agent, agentModeId)) throw invalid("agentModeId", "not_allowed");
    const laptopOk = passesLaptop(req, known, agent, agentModeId);
    Object.assign(s.request!, { agentModeId, laptopOk });
    // D-378: nothing is asked for a session of the cloud machine. A laptop asks also while it is away: it runs it later.
    if (!laptopOk && s.staysInCloud !== true) requireStepUp(req, DEFAULTS.stepUpApproveMaxAgeMs);
    // D-379: a mode that rests on the owner's yes starts only on a device that checks the yes itself. One that never
    // connected yet has not said what it can do: grant() decides then.
    const place = ss.place(s);
    if (needsYes(agentModeId) && place !== null && place.instanceId !== null && !checksYes(place)) throw invalid("agentModeId", "device_outdated");
    if (b["deviceId"] !== undefined && place !== null) startFor(req, place);
    if (place !== null) req.app.data.sessionOn(s, place, at);
    ss.asked(s, at);
    return { status: 202, body: ss.requestView(s, at) };
  });
}

function loadRequest(req: Req): SessionRec {
  const s = sessionsOf(req).get(req.params["requestId"]!);
  if (s === null || s.request === null || s.changeOf !== undefined) throw new FilesError("not_found", "no such session request");
  return s;
}

function getRequest(req: Req) {
  return reply(200, sessionsOf(req).requestView(loadRequest(req), req.at));
}

function cancelRequest(req: Req) {
  const ss = sessionsOf(req);
  const s = loadRequest(req);
  const r = s.request!;
  if (r.state === "created" || r.state === "cancelled") throw new FilesError("invalid_state", "there is nothing to cancel any more", { state: r.state });
  if (r.state === "starting") giveUp(ss, s, req.at); // a device starts the agent right now
  r.state = "cancelled"; // also of one that failed: the owner closes it, and it leaves his list
  r.updatedAt = req.at;
  ss.waitsChanged = true;
  ss.endTrustWait(s, req.at);
  ss.touch(s, req.at);
  return reply(200, ss.requestView(s, req.at));
}

// -- folder trust (files-api.md §10.3, D-344, D-348) -----------------------------------------------------

/**
 * The owner trusts the folder that `s` waits for: one tap with a passkey step-up within `stepUpMaxAgeMs` (auth.md §4.4).
 * It names the list he read (`listedAt`), and the router records just that one. What waits for the same files starts;
 * each device checks its own list against the record before any agent (D-346).
 */
function trustFolder(req: Req, s: SessionRec): void {
  const ss = sessionsOf(req);
  const listedAt = bodyOf(req)["listedAt"];
  if (typeof listedAt !== "number" || !Number.isSafeInteger(listedAt)) throw invalid("listedAt", "type");
  const w = s.trustWait ?? null;
  if (w === null || w.at !== listedAt) throw new FilesError("invalid_state", "the folder is not waiting for trust in this list", { state: s.request?.state ?? ss.derive(s, req.at).state });
  requireStepUp(req);
  ss.trust.record(s.spaceId, s.cwd, s.agent, w.device, w.items, "tap", req.at);
  if (s.request !== null) s.request.updatedAt = req.at;
  ss.endTrustWait(s, req.at);
  ss.asked(s, req.at);
  ss.settleTrust(s.spaceId, req.at);
}

function trustRequest(req: Req) {
  const s = loadRequest(req);
  trustFolder(req, s);
  return reply(200, sessionsOf(req).requestView(s, req.at));
}

function trustSession(req: Req) {
  const s = load(req);
  trustFolder(req, newOne(sessionsOf(req), s.changing?.to) ?? s); // the folder is asked for the agent that is to start
  s.derived = sessionsOf(req).derive(s, req.at);
  return reply(202, { session: summaryOf(s) });
}

// -- events (files-api.md §10.4) -----------------------------------------------------------------------

function events(req: Req) {
  const s = load(req);
  const afterSeq = queryInt(req.query, "afterSeq", { min: 0 });
  const beforeSeq = queryInt(req.query, "beforeSeq", { min: 1 });
  if (afterSeq !== undefined && beforeSeq !== undefined) throw invalid("afterSeq", "exclusive");
  return reply(200, sessionsOf(req).events.page(s, afterSeq, beforeSeq, pageLimit(req.query, DEFAULTS.eventsPageMax)));
}

function eventKeys(req: Req) {
  const s = load(req);
  if (s.lease === null || s.lease.holderDeviceId !== req.principal!.id) forbid("only the lease holder reads event keys");
  const prefix = req.query["prefix"] ?? "";
  return reply(200, sessionsOf(req).events.keys(s.sessionId, prefix, req.query["cursor"] || null, pageLimit(req.query)));
}

// -- resume, prompt, queue ---------------------------------------------------------------------------

function resume(req: Req) {
  const ss = sessionsOf(req);
  const s = loadCurrent(req);
  s.pinned = true;
  let uploadRequested = false;
  if (s.stateSync === "metadata") {
    const owner = s.registeredByDeviceId ?? s.homeLaptopId;
    if (owner === null || !ss.connected(owner)) throw new FilesError("state_unavailable", "the laptop that has this session is offline");
    ss.push(owner, { type: "session.upload_request", sessionId: s.sessionId, scope: "resume" });
    uploadRequested = true;
  }
  ss.touch(s, req.at);
  return reply(200, { session: summaryOf(s), uploadRequested });
}

/** CR-6: a terminal attachment blocks web prompts while that laptop is present and holds or should hold the session. */
function attachedBlocks(req: Req, s: SessionRec, at: number): boolean {
  const ss = sessionsOf(req);
  const a = s.attached;
  if (a === null) return false;
  const device = req.app.devices.get(a.deviceId);
  if (device === null || !ss.present(device, at)) return false;
  const holds = s.lease?.holderDeviceId === a.deviceId;
  const desired = ss.desired(s, at);
  // open_in_stale_terminal: the attached laptop would be the runner if its terminal were wrapped.
  const isDesired = (desired.kind === "device" && desired.device.deviceId === a.deviceId) || (desired.kind === "paused" && desired.reason === "open_in_stale_terminal");
  if (!holds && !isDesired) return false;
  return !(a.wrapped && device.capabilities.includes("prompt_injection"));
}

async function prompt(req: Req) {
  const ss = sessionsOf(req);
  const s = load(req);
  const b = bodyOf(req);
  const content = parsePromptContent(b["content"]);
  guardSetup(req, content);
  return idempotent(req, `POST /v1/sessions/${s.sessionId}/prompt`, b, () => {
    onlyCurrent(req, s); // in here: a message sent twice gets its first answer, also when the agent was changed since
    if (!s.changing && !isAdded(s.agent, req.app.settings().agents)) throw new FilesError("agent_not_available", "the agent was removed", { deviceId: ss.place(s)?.deviceId ?? null, reason: "not_added" });
    if (attachedBlocks(req, s, req.at)) throw new FilesError("open_in_terminal", "the session is open in a terminal on the laptop");
    const moved = req.app.projects.moved(s, req.at);
    if (moved !== null) throw new FilesError("folder_moved", "the session's folder was renamed or moved", moved);
    if (s.queue.length >= DEFAULTS.promptQueueMax) throw new FilesError("queue_full", "the prompt queue is full", { limit: DEFAULTS.promptQueueMax });
    const entry: QueuedPrompt = { promptId: newId("prm_", req.at), content, from: from(req), queuedAt: req.at, state: "queued" };
    s.queue.push(entry);
    if (s.stickyPause === "input_timeout") s.stickyPause = null;
    if (s.agentChange?.state === "failed") s.agentChange = null; // he goes on with this one
    ss.endTrustWait(s, req.at); // the runner lists the folder again: it may have changed since (D-348)
    s.lastActivityAt = Math.max(s.lastActivityAt, req.at);
    ss.asked(s, req.at);
    const position = s.queue.findIndex((q) => q.promptId === entry.promptId);
    return { status: 202, body: { prompt: entry, position: Math.max(0, position) } };
  });
}

function deleteQueued(req: Req) {
  const s = load(req);
  const i = s.queue.findIndex((q) => q.promptId === req.params["promptId"]);
  if (i < 0) throw new FilesError("not_found", "no such queued prompt");
  const given = givenOf(sessionsOf(req), s) === req.params["promptId"]; // the new agent of a change has it already (handoff.md §13)
  if (given || s.queue[i]!.state === "delivering") throw new FilesError("invalid_state", "the prompt is being delivered", { state: "delivering" });
  s.queue.splice(i, 1);
  sessionsOf(req).touch(s, req.at);
  return reply(204);
}

// -- cancel, pick the device, retry (files-api.md §10.7) -----------------------------------------------------

function cancel(req: Req) {
  const ss = sessionsOf(req);
  const s = load(req);
  const l = s.lease;
  // A cut reply that waits for its device, or there for its project, does not go on (modes.md §3.3, environment.md §10.1).
  const waits = s.pendingContinuation?.needed === true && (l === null || (l.kind === "acp" && !s.holderReported));
  const turnId = optStr(bodyOf(req), "turnId", { min: 1, max: 64 });
  // A Stop that comes late, or once more, ends no other reply than its own (D-684).
  if (turnId !== undefined && turnId !== (s.currentTurn?.turnId ?? (waits ? ss.events.lastTurn(s.sessionId) : null))) return reply(202, { sent: false });
  if (waits) {
    s.pendingContinuation = null;
    ss.touch(s, req.at);
  }
  if (l === null || !(waits || ss.busy(s))) return reply(202, { sent: waits });
  if (l.kind === "tui" && s.attached !== null && !s.attached.wrapped) throw new FilesError("open_in_terminal", "the turn runs in an unwrapped terminal");
  ss.stopReply(s, req.at, waits ? undefined : turnId); // whoever goes on with a cut reply gives it another id
  return reply(202, { sent: true });
}

function whenOf(req: Req, absent: "now" | "turn_end"): "now" | "turn_end" {
  const { when = absent } = bodyOf(req);
  if (when !== "now" && when !== "turn_end") throw invalid("when", "enum");
  return when;
}

/**
 * The owner picks the device the session runs on (modes.md §4.1, handoff.md §6). Body `when`: `now` stops a reply that
 * runs elsewhere and continues it there; `turn_end` lets it end first. An idle session moves at once.
 */
function pick(req: Req, pickOf: (s: SessionRec) => StoredDevice | null, absent: "now" | "turn_end") {
  const ss = sessionsOf(req);
  const s = loadCurrent(req);
  const when = whenOf(req, absent);
  const d = pickOf(s);
  // Once the new agent was asked to start, the change ends before anything moves; until then it starts on `d`.
  if (s.changing?.to !== undefined) throw changes();
  // state.md §17.4: on another device its agent would start in an empty folder. Where it is, it can stay.
  const isThere = d?.deviceId === (s.lease?.holderDeviceId ?? ss.place(s)?.deviceId);
  const moved = isThere ? null : req.app.projects.moved(s, req.at);
  if (moved !== null) throw new FilesError("folder_moved", "the session's folder was renamed or moved", moved);
  const to = able(req, s, d);
  const why = s.changing ? cannotGoOn(ss, s, s.agentChange!.agent, to, req.at, true) : null;
  if (why !== null) throw why;
  const waits = (s.changing ? changeLacks(ss, s, to, req.at) : ss.lacks(s, to, req.at)) !== null;
  // What still has to go up would be refused, and the session would end on neither device (D-811). No server starts for that.
  if (!isThere && (s.lease !== null || waits)) req.app.checkDeviceUpload(req.at, true);
  const later = startFor(req, to, waits);
  req.app.data.sessionOn(s, to, req.at); // the server has the project's big files from now on, before the first message
  if (!ss.pick(s, to, when, req.at, later)) return reply(200, { changed: false });
  s.derived = ss.derive(s, req.at);
  return reply(202, { session: summaryOf(s) });
}

function runOn(req: Req) {
  return pick(req, () => deviceOf(req), "turn_end");
}

/** "Switch to laptop": the pick of the session's home laptop, also by that laptop itself (auth.md §4.3). */
function bringBack(req: Req) {
  return pick(req, (s) => {
    const home = sessionsOf(req).homeLaptop(s);
    const p = req.principal;
    if (isDevice(p) && home?.deviceId !== p.id) forbid("only the session's home laptop brings it back");
    return home;
  }, "now");
}

// -- another agent goes on (files-api.md §10.10, D-739) -------------------------------------------------------

function changeAgent(req: Req) {
  const ss = sessionsOf(req);
  const s = load(req);
  const b = bodyOf(req);
  const { agent } = b;
  if (typeof agent !== "string" || !/^[a-z][a-z0-9]{1,31}$/.test(agent)) throw invalid("agent", "format");
  const when = whenOf(req, "turn_end");
  const content = b["prompt"] === null || b["prompt"] === undefined ? null : parsePromptContent(b["prompt"], "prompt");
  guardSetup(req, content);
  return idempotent(req, `POST /v1/sessions/${s.sessionId}/agent`, b, () => {
    const { at } = req;
    onlyCurrent(req, s);
    if (s.changing) throw changes();
    if (agent === s.agent) return { status: 200, body: { changed: false } };
    const place = ss.place(s);
    const why = cannotGoOn(ss, s, agent, place, at, true);
    if (why !== null) throw why;
    // A terminal that Lunafold did not start goes on in it, whoever holds the session.
    const a = s.attached;
    if (a !== null && !a.wrapped && a.deviceId === place!.deviceId) throw new FilesError("open_in_terminal", "the session is open in a terminal on the laptop");
    const moved = req.app.projects.moved(s, at);
    if (moved !== null) throw new FilesError("folder_moved", "the session's folder was renamed or moved", moved);
    // The new agent reads the conversation in the router. Its holder brings the end of it along; else somebody is asked for that.
    const waits = s.lease === null ? changeLacks(ss, s, place!, at) : null;
    const rest = s.lease === null ? unsent(ss, s, place!, at) : null;
    if (waits?.kind === "paused") throw new FilesError("state_unavailable", "only another device has the end of this session's conversation", { deviceId: rest?.from?.deviceId ?? null });
    if (s.lease !== null || rest !== null) req.app.checkDeviceUpload(at, true); // it would be refused, and the change would fail
    const later = startFor(req, place!, waits !== null);
    const prompt: QueuedPrompt | null = content === null ? null : { promptId: newId("prm_", at), content, from: from(req), queuedAt: at, state: "queued" };
    startChange(ss, s, agent, when, prompt, at, later);
    s.derived = ss.derive(s, at);
    return { status: 202, body: { session: summaryOf(s) } };
  });
}

/** The owner gives the change up, or read why it failed: the old agent goes on. */
function cancelChange(req: Req) {
  const ss = sessionsOf(req);
  const s = loadCurrent(req);
  if (!s.agentChange) throw new FilesError("invalid_state", "no change of the agent waits or runs", { state: s.derived!.state });
  s.agentChange = null;
  endChange(ss, s, req.at);
  s.derived = ss.derive(s, req.at);
  return reply(202, { session: summaryOf(s) });
}

function retry(req: Req) {
  const ss = sessionsOf(req);
  const s = loadCurrent(req);
  const { state, pausedReason } = ss.derive(s, req.at);
  const eligible = state === "error" || (state === "paused" && pausedReason !== null && RETRYABLE.has(pausedReason));
  if (!eligible) throw new FilesError("invalid_state", "only an errored session or one paused for a retryable reason can be retried", { state });
  const request = s.errorReason === "session_not_found" ? ss.startAgain(s, req.at) : null;
  if (request !== null) return reply(202, { session: summaryOf(s), request });
  s.errorReason = null;
  s.errorMessage = null;
  s.stickyPause = null;
  // state_unavailable: evaluate() sends session.upload_request again.
  s.uploadRequested = false;
  s.nextGrantReason = "retry";
  if (s.staysInCloud === true) req.app.machine.retryFailed(req.at);
  ss.asked(s, req.at);
  s.derived = ss.derive(s, req.at);
  return reply(202, { session: summaryOf(s) });
}

// -- agent mode of a running session (files-api.md §10.9, D-143) ---------------------------------------------

/**
 * The owner picks the agent's permission mode. The device that runs the session applies it (`session.set_mode`); with
 * no device holding the session the wish is kept and goes to the next runner before the prompt.
 */
function setAgentMode(req: Req) {
  const ss = sessionsOf(req);
  const s = loadCurrent(req);
  const at = req.app.devices.get(s.lease?.holderDeviceId ?? "") ?? ss.place(s);
  const mode = bodyOf(req)["agentModeId"];
  if (typeof mode !== "string" || mode.length < 1 || mode.length > 64) throw invalid("agentModeId", "format");
  if (!startsIn(req.app, at, s.agent, mode)) throw invalid("agentModeId", "not_allowed");
  // The modes the session's agent last offered; a device's own list (remoteSessionModes on a laptop) is checked there. An
  // agent that was not opened for a mode of the owner's yes does not list it: the next one is (modes.md §6.1).
  const offered = isRecord(s.agentModes) && Array.isArray(s.agentModes["availableModes"]) ? s.agentModes["availableModes"].filter(isRecord).map((m) => m["id"]) : [];
  if (offered.length > 0 && !offered.includes(mode) && !needsYes(mode)) throw invalid("agentModeId", "not_offered");
  const runner = s.derived?.canSetAgentMode === true ? ss.agentModeRunner(s) : null;
  if (runner === null) throw new FilesError("invalid_state", "no device can change the mode of this session now", { state: s.derived?.state ?? "idle" });
  // D-379: a mode that rests on the owner's yes goes only to a device that checks the yes itself.
  if (needsYes(mode) && !checksYes(runner)) throw invalid("agentModeId", "device_outdated");
  // The wish can outlive `runner` (the session moves before a reply starts in the mode): it goes to a laptop only
  // when this request passed what a laptop asks for the mode.
  const laptopOk = passesLaptop(req, runner, s.agent, mode);
  if (runner.kind === "laptop" && !laptopOk) requireStepUp(req, DEFAULTS.stepUpApproveMaxAgeMs);
  s.agentModeWish = { agentModeId: mode, at: req.at, epoch: null, state: "waiting", laptopOk };
  // D-376: Plan ends no pick, whoever goes there: its question then offers the way back into the picked mode.
  s.pickedModeId = needsYes(mode) ? mode : mode === "plan" && s.pickedModeId === s.agentModeId ? s.pickedModeId : null;
  s.planned = mode === "plan" && s.pickedModeId !== null; // until he leads out of it: his answer (answerPermission) or his next pick
  if (needsYes(mode)) s.pickedOn = runner.kind;
  if (laptopOk && !ownerAnswers(runner, s.agent, mode)) s.laptopModeId = mode;
  ss.touch(s, req.at);
  ss.evaluate(s, req.at);
  s.derived = ss.derive(s, req.at);
  return reply(202, { session: summaryOf(s) });
}

// -- answers (files-api.md §10.8, stream.md §10) -----------------------------------------------------------

/** `answer` is this request's: by `same` a page tells its own answer, whose reply got lost, from another one that counted. */
function inputGone(ss: Sessions, s: SessionRec, key: string, id: string, answer: Record<string, unknown>): never {
  if (s.closedInputs.includes(id)) throw new FilesError("input_closed", "the request was closed by a lease change");
  const resolved = ss.events.latest(s.sessionId, key)?.data as { outcome?: unknown; response?: unknown } | undefined;
  if (resolved) throw new FilesError("already_resolved", "the request was already answered", { same: canonicalJson(resolved.outcome ?? resolved.response) === canonicalJson(answer) });
  throw new FilesError("not_found", "no such request");
}

function answerPermission(req: Req) {
  const ss = sessionsOf(req);
  const s = load(req);
  const id = req.params["requestId"]!;
  const b = bodyOf(req);
  const o = b["outcome"];
  if (!isRecord(o) || o["outcome"] !== "selected" || typeof o["optionId"] !== "string") throw invalid("outcome", "format");
  const pending = s.permissions.find((p) => p.requestId === id);
  if (pending === undefined) inputGone(ss, s, `perm:${id}:resolved`, id, { outcome: "selected", optionId: o["optionId"] });
  const option = (pending.options as AcpPermissionOption[]).find((x) => x.optionId === o["optionId"]);
  if (option === undefined) throw invalid("outcome.optionId", "unknown_option");
  const holder = s.lease === null ? null : req.app.devices.get(s.lease.holderDeviceId);
  if (option.kind.startsWith("allow_") && holder?.kind === "laptop" && !yesCovers(req.app, s.agent)) requireStepUp(req, DEFAULTS.stepUpApproveMaxAgeMs);
  const outcome = { outcome: "selected", optionId: option.optionId };
  if (pending.toolCall?.kind === "switch_mode" && option.kind.startsWith("allow_")) s.planned = false; // his yes to the plan
  const p = req.principal!;
  ss.emit(s, "permission.resolved", `perm:${id}:resolved`, { requestId: id, outcome, by: "viewer", principal: { kind: p.kind, id: p.id } }, req.at);
  if (s.lease !== null) ss.push(s.lease.holderDeviceId, { type: "session.permission_response", sessionId: s.sessionId, epoch: s.lease.epoch, requestId: id, outcome });
  ss.touch(s, req.at);
  return reply(200, { resolved: true });
}

function answerElicitation(req: Req) {
  const ss = sessionsOf(req);
  const s = load(req);
  const id = req.params["requestId"]!;
  const r = bodyOf(req)["response"];
  if (!isRecord(r) || (r["action"] !== "accept" && r["action"] !== "decline" && r["action"] !== "cancel")) throw invalid("response.action", "enum");
  const pending = s.elicitations.find((p) => p.requestId === id);
  if (pending === undefined) inputGone(ss, s, `elic:${id}:resolved`, id, { action: r["action"], content: r["action"] === "accept" ? r["content"] : undefined });
  let response: Record<string, unknown> = { action: r["action"] };
  if (r["action"] === "accept") {
    if (!isRecord(r["content"])) throw invalid("response.content", "type");
    validateElicitation(pending.requestedSchema as unknown, r["content"]);
    response = { action: "accept", content: r["content"] };
  }
  const p = req.principal!;
  ss.emit(s, "elicitation.resolved", `elic:${id}:resolved`, { requestId: id, response, by: "viewer", principal: { kind: p.kind, id: p.id } }, req.at);
  if (s.lease !== null) ss.push(s.lease.holderDeviceId, { type: "session.elicitation_response", sessionId: s.sessionId, epoch: s.lease.epoch, requestId: id, response });
  ss.touch(s, req.at);
  return reply(200, { resolved: true });
}

/** Required properties, primitive types, enum/oneOf values and multi-select arrays of an ACP form schema. */
export function validateElicitation(schema: unknown, content: Record<string, unknown>): void {
  const props = isRecord(schema) && isRecord(schema["properties"]) ? schema["properties"] : {};
  const required = isRecord(schema) && Array.isArray(schema["required"]) ? (schema["required"] as unknown[]) : [];
  for (const name of required) if (typeof name === "string" && !(name in content)) throw invalid(`response.content.${name}`, "required");
  for (const [name, value] of Object.entries(content)) {
    const field = `response.content.${name}`;
    const ps = props[name];
    if (!isRecord(ps)) throw invalid(field, "unknown");
    const allowed = allowedValues(ps);
    switch (ps["type"]) {
      case "string":
        if (typeof value !== "string") throw invalid(field, "type");
        if (allowed !== null && !allowed.includes(value)) throw invalid(field, "enum");
        if (typeof ps["maxLength"] === "number" && value.length > ps["maxLength"]) throw invalid(field, "length");
        if (typeof ps["minLength"] === "number" && value.length < ps["minLength"]) throw invalid(field, "length");
        break;
      case "number":
      case "integer":
        if (typeof value !== "number" || !Number.isFinite(value) || (ps["type"] === "integer" && !Number.isInteger(value))) throw invalid(field, "type");
        if ((typeof ps["minimum"] === "number" && value < ps["minimum"]) || (typeof ps["maximum"] === "number" && value > ps["maximum"])) throw invalid(field, "range");
        break;
      case "boolean":
        if (typeof value !== "boolean") throw invalid(field, "type");
        break;
      case "array": {
        if (!Array.isArray(value)) throw invalid(field, "type");
        const items = isRecord(ps["items"]) ? allowedValues(ps["items"]) : null;
        if (items !== null && value.some((v) => typeof v !== "string" || !items.includes(v))) throw invalid(field, "enum");
        break;
      }
      default:
        throw invalid(field, "type");
    }
  }
}

function allowedValues(ps: Record<string, unknown>): string[] | null {
  if (Array.isArray(ps["enum"])) return ps["enum"].filter((v): v is string => typeof v === "string");
  const list = Array.isArray(ps["oneOf"]) ? ps["oneOf"] : Array.isArray(ps["anyOf"]) ? ps["anyOf"] : null;
  if (list === null) return null;
  return list.filter(isRecord).map((x) => x["const"]).filter((v): v is string => typeof v === "string");
}

export function sessionRoutes(): Route[] {
  const owner = ["web", "admin"] as const;
  const readers = ["web", "admin", "laptop", "machine"] as const;
  return [
    route("GET", "/v1/sessions", [...readers], list),
    route("POST", "/v1/sessions", [...owner], create),
    route("GET", "/v1/sessions/{id}", [...readers], get),
    route("PATCH", "/v1/sessions/{id}", [...owner], patch),
    route("DELETE", "/v1/sessions/{id}", ["web"], remove),
    route("GET", "/v1/session-requests/{requestId}", [...owner], getRequest),
    route("DELETE", "/v1/session-requests/{requestId}", [...owner], cancelRequest),
    route("POST", "/v1/session-requests/{requestId}/trust", ["web"], trustRequest),
    route("GET", "/v1/sessions/{id}/events", [...readers], events),
    route("GET", "/v1/sessions/{id}/event-keys", ["laptop", "machine"], eventKeys),
    route("POST", "/v1/sessions/{id}/trust", ["web"], trustSession),
    route("POST", "/v1/sessions/{id}/resume", [...owner], resume),
    route("POST", "/v1/sessions/{id}/prompt", [...owner], prompt),
    route("DELETE", "/v1/sessions/{id}/queue/{promptId}", [...owner], deleteQueued),
    route("POST", "/v1/sessions/{id}/cancel", [...owner], cancel),
    route("POST", "/v1/sessions/{id}/bring-back", [...owner, "laptop"], bringBack),
    route("POST", "/v1/sessions/{id}/run-on", [...owner], runOn),
    route("POST", "/v1/sessions/{id}/retry", [...owner], retry),
    route("POST", "/v1/sessions/{id}/agent", [...owner], changeAgent),
    route("POST", "/v1/sessions/{id}/agent/cancel", [...owner], cancelChange),
    route("POST", "/v1/sessions/{id}/agent-mode", [...owner], setAgentMode),
    route("POST", "/v1/sessions/{id}/permissions/{requestId}", [...owner], answerPermission),
    route("POST", "/v1/sessions/{id}/elicitations/{requestId}", [...owner], answerElicitation),
  ];
}
