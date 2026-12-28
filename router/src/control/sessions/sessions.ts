// Session registry, desired runner, leases and the prompt queue (modes.md §3–§7, §9; stream.md §8.5).
import {
  DEFAULT_SESSION_MODE,
  DEFAULTS,
  ERROR_CODES,
  type CanonicalEvent,
  type CanonicalEventInput,
  type Continuation,
  type ContinuationReason,
  type ErrorBody,
  type GrantReason,
  type PausedReason,
  type QueuedPrompt,
  type ResumeFrom,
  type RevokeReason,
  type RunnerKind,
  type SessionDetail,
  type SessionRequest,
  type SessionState,
  type SessionSummary,
  type Settings,
  type TrustCard,
  type TrustItem,
  type Where,
} from "../../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { newId } from "../../lib/ids.ts";
import { isRecord } from "../../lib/json.ts";
import { sha256HexSync } from "../../lib/sha256.ts";
import { agentLack, ownerAnswers, phoneModes, type AgentLack } from "../agents.ts";
import type { Db } from "../db.ts";
import type { Devices, StoredDevice } from "../devices.ts";
import { agentNs, type FilesEngine } from "../files/engine.ts";
import type { Projects } from "../files/projects.ts";
import { inSubtree } from "../files/tree.ts";
import type { Hub, OutMsg } from "../hub.ts";
import type { Jobs } from "../jobs.ts";
import type { Machine } from "../machine.ts";
import type { Notify } from "../notify/notify.ts";
import type { Orders } from "../power/orders.ts";
import { checksYes, needsYes, noteYesAnswer, yesCovers } from "../owner-yes.ts";
import { FIRST_AGENT } from "../settings.ts";
import { FolderTrustRecords } from "../trust.ts";
import { sealsNow, type Values } from "../values.ts";
import type { Warnings } from "../warnings.ts";
import { changeDone, changeLacks, changeRests, clockOfChange, currentOf, failChange, handoverFrom, isWord, newOne, newOneRuns, stepChange, waitsForServer } from "./conversation.ts";
import { Events } from "./events.ts";
import { detailOf, leaseView, messageOf, newSessionRec, reportMode, SessionStore, stripQueue, summaryOf, waitingOf, type HeldPrompt, type SessionRec } from "./model.ts";
import { PARTS, type Part, type Why } from "./parts.ts";

export interface SessionsHost {
  readonly db: Db;
  readonly hub: Hub;
  readonly devices: Devices;
  readonly machine: Machine;
  readonly orders: Orders;
  readonly files: FilesEngine;
  readonly projects: Projects;
  readonly warnings: Warnings;
  readonly notify: Notify;
  readonly values: Values;
  readonly jobs: Pick<Jobs, "dropSession">;
  /** Lunafold's own sessions are switched on (config.md §3). */
  readonly sessionsOn: boolean;
  settings(): Settings;
  statusChanged(): void;
}

/**
 * `wait` (modes.md §4): `device` is the runner, but the device that has the conversation uploads it first. `paused` has the
 * device that would run it and cannot, where that is the reason.
 */
export type Desired =
  | { kind: "device"; device: StoredDevice }
  | { kind: "paused"; reason: PausedReason; device?: StoredDevice }
  /** `device` gets it once `from` has uploaded what only that one has. */
  | { kind: "wait"; device: StoredDevice; from: StoredDevice };
/** Why a device cannot have all of a session yet. */
export type Lacks = Exclude<Desired, { kind: "device" }>;
type Derived = NonNullable<SessionRec["derived"]>;

const BUSY = new Set(["running", "awaiting_permission"]);
const ERROR_REASONS = new Set(["resume_failed", "session_not_found", "sync_timeout", "agent_start_failed", "agent_crashed", "install_failed", "create_failed", "internal"]);
const CLOSED_INPUTS_MAX = 500;
/** Somebody or something ended the reply, perhaps before the agent said anything. */
const NO_ANSWER = new Set(["cancelled", "interrupted", "handoff", "lease_lost", "error", "unknown"]);

const paused = (reason: PausedReason, device?: StoredDevice): Desired => ({ kind: "paused", reason, ...(device === undefined ? {} : { device }) });
const target = (device: StoredDevice): Desired => ({ kind: "device", device });

const CONTINUATION_OF: Record<RevokeReason, ContinuationReason> = {
  bring_back: "bring_back",
  mode_change: "mode_change",
  return_to_laptop: "return_to_laptop",
  resize: "resize",
  stop: "shutdown",
  owner: "owner",
};

/**
 * When a revoke `now` ends the lease at the latest: `revokeDeadlineMs` after its holder heard it (modes.md §5.6). One that
 * heard nothing keeps the lease to its `expiresAt`: it stops at its own fence, and nobody gets the session before.
 */
const revokeEnds = ({ revoke: r }: NonNullable<SessionRec["lease"]>): number =>
  r?.when === "now" && r.heardAt !== undefined ? r.heardAt + DEFAULTS.revokeDeadlineMs : Infinity;

/** Whether an event of the new session of a change is its agent's answer (handoff.md §13 step 5). */
function answers(e: CanonicalEvent): boolean {
  if (e.type === "permission.requested" || e.type === "elicitation.requested") return true;
  if (e.type === "acp.update") return isWord(e.data.update);
  return e.type === "turn.ended" && e.data.error == null && !NO_ANSWER.has(e.data.stopReason);
}

export class Sessions {
  readonly store: SessionStore;
  readonly events: Events;
  /** Folder trust records (agents.md §3.9, D-344): their digests go with `session.create` and `lease.granted`. */
  readonly trust: FolderTrustRecords;
  readonly projects: Projects;
  /** What the parts add at the moments of a session (handoff.md §2.4), in this order. */
  parts: readonly Part[] = PARTS;
  private dirty = new Set<string>();
  private removed = new Set<string>();
  private allDirty = false;
  /** The list of requests that wait, or that failed, changed since the last flush (`sessions.changed.requests`). */
  waitsChanged = false;
  /** Live ephemeral batches per session (stream.md §8.1): memory only, lost on hibernation. */
  private ring = new Map<string, { at: number; count: number; msg: OutMsg }[]>();

  /** Sessions of a change that was given up, whose files are to go (`takeGivenUp`). */
  private givenUp = new Set<string>();

  constructor(readonly host: SessionsHost) {
    this.store = new SessionStore(host.db);
    this.events = new Events(host.db);
    this.trust = new FolderTrustRecords(host.db);
    this.projects = host.projects;
  }

  reset(): void {
    this.store.reset();
    this.dirty.clear();
    this.removed.clear();
    this.waitsChanged = false;
    this.givenUp.clear();
  }

  // -- lookup ---------------------------------------------------------------------------------

  get(id: string): SessionRec | null {
    return this.store.get(id);
  }

  /** A registered session (not a web `req_…` request); `404 session_not_found` otherwise. */
  require(id: string): SessionRec {
    const s = this.store.get(id);
    if (s === null || s.request !== null || s.changeOver === true) throw new FilesError("session_not_found", "no such session", { sessionId: id });
    return s;
  }

  /** But for the new one of a change that has not answered: a person sees the old one until then (handoff.md §13). */
  sessions(): SessionRec[] {
    return this.store.list().filter((s) => s.request === null && s.changeOf === undefined && s.changeOver !== true);
  }

  touch(s: SessionRec, at: number): void {
    s.updatedAt = at;
    this.store.save(s);
    this.dirty.add(s.sessionId);
  }

  remove(id: string): void {
    this.store.delete(id);
    this.events.deleteSession(id);
    this.host.notify.forget(id);
    this.host.jobs.dropSession(id);
    this.ring.delete(id);
    this.removed.add(id);
    this.dirty.delete(id);
  }

  markAll(): void {
    this.allDirty = true;
  }

  dropOutbox(deviceId: string, msgId: string): void {
    this.host.hub.drop(deviceId, msgId);
  }

  connected(deviceId: string): boolean {
    return this.host.hub.connected(deviceId);
  }

  push(deviceId: string, msg: OutMsg): string {
    return this.host.hub.push(deviceId, msg);
  }

  referencesBlob(sid: string, sha256: string): boolean {
    const s = this.store.get(sid);
    if (s === null) return false;
    if (JSON.stringify([s.queue, s.pendingContinuation?.prompt]).includes(sha256)) return true;
    return this.events.referencesBlob(sid, sha256);
  }

  // -- presence -------------------------------------------------------------------------------

  online(d: StoredDevice | null, at: number): boolean {
    return d !== null && d.revokedAt === null && this.host.hub.online(d.deviceId, d.closedAt, at);
  }

  /** `online`, but a server that stops or is off is gone with its connection: no line that dropped for a moment (D-765). */
  there(d: StoredDevice, at: number): boolean {
    return this.online(d, at) && (d.kind === "laptop" || this.host.orders.there(d.deviceId));
  }

  present(d: StoredDevice | null, at: number): boolean {
    return d !== null && d.kind === "laptop" && d.awake && this.online(d, at);
  }

  homeLaptop(s: SessionRec): StoredDevice | null {
    const h = s.homeLaptopId === null ? null : this.host.devices.get(s.homeLaptopId);
    if (h !== null && h.revokedAt === null && h.kind === "laptop") return h;
    return this.host.devices.primaryLaptop();
  }

  /**
   * The device that registered the session is removed, or was never known, and `d` has it, as a computer that was set up
   * again (D-605). A server never takes the place of a computer: it could write that computer's sessions then (D-877).
   */
  takesOver(d: StoredDevice, s: SessionRec): boolean {
    if (s.registeredByDeviceId === null) return false;
    const by = this.host.devices.get(s.registeredByDeviceId);
    return by?.revokedAt !== null && (d.kind === "laptop" || by?.kind === "machine");
  }

  private deviceWhere(id: string | null): Where {
    if (id === null) return "none";
    const d = this.host.devices.get(id);
    return d === null ? "none" : d.kind === "machine" ? "cloud" : "laptop";
  }

  // -- modes.md §3–§4 -------------------------------------------------------------------------

  busy(s: SessionRec): boolean {
    return s.lease !== null && s.holderReported && s.holderState !== null && BUSY.has(s.holderState);
  }

  /**
   * A reply runs under the lease of now, or begins without another word of the router: a prompt that was delivered, a
   * session that is being created with one, a cut reply that its holder has and did not deal with yet (D-603). A server that
   * stops waits for it (modes.md §8.1). Not for a message that still waits for its project: that one waits for the start. The
   * new agent of a change works until it has answered, also when it was only told to go on (handoff.md §13).
   */
  works(s: SessionRec): boolean {
    if (s.lease === null || s.currentTurn?.waits === true) return false;
    const begins = s.request !== null ? !s.holderReported && s.request.prompt !== null : this.cutReplyWaits(s);
    return begins || (s.changeOf !== undefined && s.changeOver !== true) || this.busy(s) || s.currentTurn !== null || s.queue.some((q) => q.state === "delivering");
  }

  /** Something waits for a device to run it. Every grant to an agent, delivery and start of a server hangs on it (D-1083). */
  needsRunner(s: SessionRec): boolean {
    if (!this.host.sessionsOn || s.waitsForPerson) return false;
    if (s.changing || s.continuedBy !== undefined || s.changeOver === true) return false; // the new agent runs it, or is to
    // Its agent had no message yet, so there is no conversation to go on with: the change makes another one (handoff.md §13).
    if (s.changeOf !== undefined && s.wordless === true && s.lease === null) return false;
    // The owner picked the laptop: it gets the session also when nothing waits, for its terminal (handoff.md §5).
    if (s.request === null && s.nextGrantReason === "bring_back") return true;
    if (s.trustWait) return false; // granted to no one until the owner trusts its folder (D-344, D-348)
    return s.request?.state === "starting" || this.waiting(s) || (s.request === null && this.busy(s));
  }

  /** A pending request, a queued prompt or a cut reply waits for a runner. */
  private waiting(s: SessionRec): boolean {
    return s.request !== null ? s.request.state === "pending" : s.queue.length > 0 || this.cutReplyWaits(s);
  }

  /** A reply was cut, and no holder dealt with it yet (modes.md §5.2 item 5, D-603). */
  private cutReplyWaits(s: SessionRec): boolean {
    return s.pendingContinuation?.needed === true;
  }

  /** The device of the session's place (modes.md §1): the machine, or its home laptop. Null when there is none. */
  place(s: SessionRec): StoredDevice | null {
    return s.staysInCloud === true ? this.host.devices.machine() : this.homeLaptop(s);
  }

  /** The device that has the conversation on its disk when it is not stored (state.md §13.3). */
  private stateOwner(s: SessionRec): StoredDevice | null {
    return this.host.devices.get(s.registeredByDeviceId ?? s.homeLaptopId ?? "");
  }

  /** The device that has what `d` lacks: the one that is `behind` with the session (D-811), else the one with the conversation. */
  private hasRest(s: SessionRec, d: StoredDevice | null): StoredDevice | null {
    return s.behind != null && s.behind !== d?.deviceId ? this.host.devices.get(s.behind) : this.stateOwner(s);
  }

  /**
   * modes.md §4: why `d` cannot have all of the session yet; null when it can. What only another device has goes up first,
   * however long that takes (D-811). Then the index says whether the conversation is stored, not `stateSync` (D-605): the
   * last holder and the device that registered it may always have it.
   */
  lacks(s: SessionRec, d: StoredDevice, at: number): Lacks | null {
    if (s.request !== null) return null;
    const from = this.hasRest(s, d);
    const there = from !== null && this.there(from, at);
    if (s.behind != null && s.behind !== d.deviceId) return there ? { kind: "wait", device: d, from } : { kind: "paused", reason: "state_unavailable" };
    if (d.deviceId === s.lastHolderDeviceId || d.deviceId === s.registeredByDeviceId) return null;
    const asks = there && !this.uploadLate(s, at);
    if (this.isStored(s, asks)) return null;
    return asks ? { kind: "wait", device: d, from } : { kind: "paused", reason: "state_unavailable" };
  }

  /** The device that was asked for the conversation did not bring it in time, or said that it has none. */
  private uploadLate(s: SessionRec, at: number): boolean {
    return s.uploadRequested === true && at >= (s.uploadAskedAt ?? at) + DEFAULTS.handoffSyncStallMs;
  }

  /** The conversation is stored. While the device that has it can be asked (`asks`), its copy may be a newer one. */
  private isStored(s: SessionRec, asks: boolean): boolean {
    return !(asks && s.stateSync === "metadata") && this.transcript(s) !== null;
  }

  /**
   * The end of the conversation that the router lacks, for an agent that reads it there (handoff.md §13): the device that has
   * it, also the session's own one, and whether that one can still send it. Null when all of it is there. Files of the project
   * do not count.
   */
  unread(s: SessionRec, at: number): { from: StoredDevice | null; asks: boolean } | null {
    if (s.unheard !== true && s.resumeFrom?.transcript != null && this.transcript(s) !== null) return null; // its last holder said so
    const { devices } = this.host;
    const end = s.behind != null && s.filesOnly !== true ? devices.get(s.behind) : null;
    if (end !== null) return { from: end, asks: this.there(end, at) };
    // What is stored counts when the last holder says nothing in time.
    const holder = this.silentHolder(s);
    const from = holder ?? this.stateOwner(s);
    const asks = from !== null && this.there(from, at) && !this.uploadLate(s, at);
    return this.isStored(s, asks) && !(holder !== null && asks) ? null : { from, asks };
  }

  /** The last holder of a session that let go without a word that the conversation is stored: a change of the agent asks it. */
  private silentHolder(s: SessionRec): StoredDevice | null {
    return s.unheard === true ? this.host.devices.get(s.lastHolderDeviceId ?? "") : null;
  }

  /** Only a pick of the owner, and what a pick started, puts a session somewhere (D-450). */
  put(s: SessionRec, d: StoredDevice): void {
    s.staysInCloud = d.kind === "machine";
    if (d.kind === "laptop") s.homeLaptopId = d.deviceId;
    s.startWaits = null;
  }

  /** The session runs at its place, or waits for it (modes.md §4). */
  desired(s: SessionRec, at: number): Desired {
    const d = this.atPlace(s, at);
    return d.kind === "device" ? (this.barred(s, d.device, at, "run") ?? d) : d;
  }

  /** The first part that says no to a device that could have the session. */
  private barred(s: SessionRec, d: StoredDevice, at: number, why: Why): Lacks | null {
    for (const p of this.parts) {
      const no = p.bars?.(this, s, d, at, why) ?? null;
      if (no !== null) return no;
    }
    return null;
  }

  private atPlace(s: SessionRec, at: number): Desired {
    if (s.staysInCloud === true) return this.machineTarget(s, at);
    const home = this.homeLaptop(s);
    if (home === null || !this.present(home, at)) return paused("laptop_away");
    const tui = s.lease?.kind === "tui" && s.lease.holderDeviceId === home.deviceId;
    if (s.attached?.deviceId === home.deviceId && !s.attached.wrapped && !tui) return paused("open_in_stale_terminal");
    const cannot = this.agentPause(s, home, at);
    if (cannot !== null) return paused(cannot, home);
    return this.lacks(s, home, at) ?? target(home);
  }

  /** What `d` lacks for a session of `agent` (agents.md §3.12). `change`: it goes on with another agent's conversation. */
  lack(d: StoredDevice, agent: string, change = false): AgentLack | null {
    return agentLack(d, agent, agent === FIRST_AGENT ? undefined : this.host.settings().agents, change);
  }

  /** `lack` for a start: a server that is off starts first, and gets an agent that it does not have yet once it is on. */
  lackAtStart(d: StoredDevice, agent: string, at: number, change = false): AgentLack | null {
    const lack = this.lack(d, agent, change);
    return lack === "installing" && d.kind === "machine" && !this.there(d, at) ? null : lack;
  }

  /** Why `d` cannot start the session's agent now; null when it can. */
  private agentPause(s: SessionRec, d: StoredDevice, at: number): PausedReason | null {
    const lack = this.lackAtStart(d, s.agent, at, s.changeOf !== undefined);
    return lack === null ? null : lack === "signed_out" ? "agent_auth_missing" : "agent_not_available";
  }

  /**
   * Why `d` cannot take the session if the owner picks it now (modes.md §4.1); null when it can. `offer`: whether a page
   * offers it by itself.
   */
  refuses(s: SessionRec, d: StoredDevice, at: number, why: "pick" | "offer" = "pick"): PausedReason | null {
    const cannot = this.cannotTake(s, d, at);
    if (cannot !== null) return cannot;
    const no = this.barred(s, d, at, why);
    return no?.kind === "paused" ? no.reason : null; // a wait ends by itself
  }

  private cannotTake(s: SessionRec, d: StoredDevice, at: number): PausedReason | null {
    if (d.kind === "laptop") {
      if (!this.present(d, at)) return "laptop_away";
      const cannot = s.agent === FIRST_AGENT ? null : this.agentPause(s, d, at);
      if (cannot !== null) return cannot;
      const lacks = this.lacks(s, d, at);
      if (lacks === null) return null;
      if (lacks.kind !== "wait") return "state_unavailable";
      // Another laptop has the conversation: a resume uploads it first (files-api.md §10.5). A server is asked, the device
      // that only has the last part of the session too, and a holder brings it along.
      const { from } = lacks;
      return s.lease !== null || from.kind === "machine" || from.deviceId === s.behind ? null : "state_unavailable";
    }
    const t = this.machineTarget(s, at, true);
    return t.kind === "paused" ? t.reason : null;
  }

  /**
   * modes.md §4.1 (D-452): the owner picks the device the session runs on, one that refuses() cleared. A reply that runs
   * elsewhere ends there first (`turn_end`), or is cut now and goes on here. `startWaits`: `d` is off, and starts later
   * (startPicked). False when the session is there already.
   */
  pick(s: SessionRec, d: StoredDevice, when: "now" | "turn_end", at: number, startWaits = false): boolean {
    const l = s.lease;
    const held = l?.holderDeviceId === d.deviceId;
    if (this.place(s)?.deviceId === d.deviceId && (l === null || held) && (!startWaits || s.startWaits === d.deviceId)) return false;
    this.put(s, d);
    if (startWaits) s.startWaits = d.deviceId;
    // modes.md §6.1 (D-374): the owner takes the session there himself, so his pick of a mode goes along.
    if (d.kind === "laptop" && s.pickedModeId) s.pickedOn = "laptop";
    // As after a retry: what stopped the session elsewhere need not hold here, and `d` lists the folder on its own disk.
    this.endTrustWait(s, at);
    s.errorReason = null;
    s.errorMessage = null;
    s.stickyPause = null;
    s.uploadRequested = false;
    if (held) this.cancelRevoke(s, at);
    else if (l !== null) {
      this.revoke(s, d.kind === "laptop" ? "bring_back" : "owner", this.replying(s) ? when : "now", at, d.deviceId);
    }
    const keeps = held && s.lease?.revoke === null;
    s.nextGrantReason = d.kind === "laptop" && !keeps ? "bring_back" : null;
    this.asked(s, at);
    // The device that has the rest may sleep by the time a prompt needs it. A holder sends that before its release.
    const lacks = this.lacks(s, d, at);
    if (lacks?.kind === "wait" && (l === null || lacks.from.deviceId !== s.behind)) this.requestUpload(s, lacks.from, at);
    return true;
  }

  /**
   * A pick ends (modes.md §4.1, D-811): `d` says that the hub has no room or no day left for what another device needs of the session.
   * It is whole on `d`, so a pick that took it from there ends, and a terminal that it left has it back.
   */
  private stay(s: SessionRec, d: StoredDevice): void {
    this.put(s, d);
    s.uploadRequested = false;
    s.nextGrantReason = d.kind === "laptop" && s.lease !== null ? "bring_back" : null;
  }

  /**
   * modes.md §8.1 (D-763): the server that the owner picked starts once the hub has all of the session, which can have no
   * room there. A start by anybody else ends the wait.
   */
  private startPicked(s: SessionRec, at: number): void {
    const d = this.place(s);
    const power = d === null || d.deviceId !== s.startWaits ? "runs" : this.host.orders.pick(d.deviceId);
    if (d !== null && (power === "starts" || power === "no")) {
      const lacks = s.changing ? changeLacks(this, s, d, at) : this.lacks(s, d, at);
      if (lacks?.kind === "wait" && s.lease === null) this.requestUpload(s, lacks.from, at);
      if (lacks !== null || s.lease !== null) return;
      if (power === "starts") this.host.orders.start(d.deviceId, null);
    }
    s.startWaits = null;
    this.touch(s, at);
  }

  /** A reply counts from its prompt's delivery and its `turn.started`, before the holder reports `running`. */
  replying(s: SessionRec): boolean {
    return this.busy(s) || s.currentTurn !== null || s.queue.some((q) => q.state === "delivering");
  }

  /** The owner stops the reply that runs; with `turnId` its holder stops only that one (D-684). */
  stopReply(s: SessionRec, at: number, turnId?: string): void {
    const { holderDeviceId, epoch } = s.lease!;
    // One that its holder has not taken yet is the same Stop: a terminal would get two keys for one tap that came twice.
    const goes = this.host.hub.pending(holderDeviceId).some((m) => m.type === "session.cancel" && m["sessionId"] === s.sessionId && m["epoch"] === epoch && m["turnId"] === turnId);
    if (!goes) this.push(holderDeviceId, { type: "session.cancel", sessionId: s.sessionId, epoch, reason: "owner", ...(turnId === undefined ? {} : { turnId }) });
    if (s.currentTurn !== null) s.currentTurn.stopped = true; // also when its holder never hears it (modes.md §5.5)
    this.touch(s, at);
  }

  /** A person asked for the session to run (a start, a prompt, a pick, a retry): a machine the owner stopped starts for it. */
  asked(s: SessionRec, at: number): void {
    s.giveBacks = null;
    delete s.waitsForPerson;
    for (const p of this.parts) p.asked?.(this, s, at);
    if (s.staysInCloud === true) this.host.machine.askedFor(at);
    this.touch(s, at);
    this.evaluate(s, at);
  }

  /**
   * Why the machine takes no session now; null when it does. `picked`: whether it could take one if the owner picked it,
   * which also starts a machine he stopped.
   */
  machineAway(at: number, picked = false): PausedReason | null {
    const m = this.host.machine;
    const device = this.host.devices.machine();
    if (!m.configured() || device === null) return "machine_not_configured";
    // modes.md §8.1: nothing gets a server that stops, is off or starts, but the owner's pick of it.
    const power = this.host.orders.pick(device.deviceId);
    if (power !== "runs") return picked && power !== "no" ? null : "machine_offline";
    const state = m.state(at);
    if (state === "failed") return "machine_start_failed";
    return state === "offline" || (!picked && m.stoppedByOwner(at)) ? "machine_offline" : null;
  }

  private machineTarget(s: SessionRec, at: number, picked = false): Desired {
    const device = this.host.devices.machine();
    const stops = device !== null && this.host.orders.pick(device.deviceId) !== "runs";
    const away = this.machineAway(at, picked || (stops && s.startWaits === device.deviceId));
    // A reply that runs there ends there, also while the server stops.
    if (away === "machine_offline" && stops && !picked && s.lease?.holderDeviceId === device.deviceId && this.works(s)) return target(device);
    if (away !== null) return away === "machine_start_failed" ? paused(away, device!) : paused(away);
    const lacks = this.lacks(s, device!, at);
    if (lacks !== null) return lacks;
    const cannot = this.host.machine.budgetExceeded(at) ? "budget_exceeded" : this.agentPause(s, device!, at);
    return cannot === null ? target(device!) : paused(cannot, device!);
  }

  derive(s: SessionRec, at: number): Derived {
    const d = this.stateOf(s, at);
    const more: Partial<SessionSummary> = {};
    for (const p of this.parts) Object.assign(more, p.adds?.(this, s, at, d.state));
    // As it is stored: a field without a value is none, so it makes no change.
    return JSON.stringify(more) === "{}" ? d : { ...d, more };
  }

  private stateOf(s: SessionRec, at: number): Derived {
    const l = s.lease;
    // modes.md §3.1: where it runs, else its place. `next`: where its next reply runs.
    const place: Where = s.staysInCloud === true ? "cloud" : "laptop";
    const where = l !== null ? this.deviceWhere(l.holderDeviceId) : place === "laptop" && s.lastHolderDeviceId === null ? "none" : place;
    const next = l !== null ? where : place;
    const project = s.request === null ? { projectId: this.projects.idOf(s, at) } : {};
    // stream.md §7.1 (D-143): only a session that is not moving, paused or in error can take a mode change.
    const settled = new Set<SessionState>(["idle", "running", "awaiting_permission"]);
    const other = s.staysInCloud === true ? this.homeLaptop(s) : this.host.devices.machine();
    const takes = (why: "pick" | "offer") => other !== null && this.refuses(s, other, at, why) === null;
    const out = (state: SessionState, pausedReason: PausedReason | null = null): Derived => ({
      state,
      pausedReason,
      where,
      canSwitchToLaptop: s.staysInCloud === true && takes("pick"),
      continueOn: state === "paused" && takes("offer") ? other!.deviceId : null,
      canSetAgentMode: settled.has(state) && this.agentModeRunner(s) !== null,
      next,
      ...project,
    });
    if (s.continuedBy !== undefined || s.changing) {
      // handoff.md §13: another agent has it, or is to have it. The new one asks for the folder under the old one's name.
      const waits = s.changing && newOne(this, s.changing.to)?.trustWait;
      // Until its reply ends the old agent works on: the owner can stop it, and answer it.
      const works = s.changing && s.changing.to === undefined && s.changing.cut !== true && l !== null && s.holderReported;
      const off = s.changing && s.changing.to === undefined && l === null && s.startWaits == null && waitsForServer(this, s);
      const now = !s.changing
        ? out("idle")
        : waits
          ? out("paused", "trust_needed")
          : works && (s.holderState === "running" || s.holderState === "awaiting_permission")
            ? out(s.holderState)
            : off
              ? out("paused", "machine_offline")
              : out("handoff");
      return { ...now, canSwitchToLaptop: false, continueOn: null, canSetAgentMode: false };
    }
    if (s.errorReason !== null) return out("error");
    // A pick moves it and its old place still holds it, perhaps until the reply ends there (modes.md §4.1).
    if (l !== null && (l.revoke?.reason === "bring_back" || l.revoke?.reason === "owner")) return out("handoff");
    if (s.startWaits != null && s.stickyPause === null && this.desired(s, at).kind === "wait") return out("handoff"); // its new one starts later
    if (s.trustWait && this.waiting(s)) return out("paused", "trust_needed");
    if (this.needsRunner(s)) {
      if (s.stickyPause !== null) return out("paused", s.stickyPause);
      const d = this.desired(s, at);
      if (d.kind === "paused") return out("paused", d.reason);
      if (l === null || l.status !== "active" || !s.holderReported || this.cutReplyWaits(s)) return out("handoff");
    }
    if (l !== null && s.holderReported && s.holderState === "awaiting_permission") return out("awaiting_permission");
    if (l !== null && s.holderReported && s.holderState === "running") return out("running");
    return out("idle");
  }

  // -- folder trust (agents.md §3.9, files-api.md §10.3, D-344 to D-349) --------------------------

  /** A device did not start the agent, since nobody trusted what it listed in the session's folder: the owner is asked. */
  waitForTrust(s: SessionRec, d: StoredDevice, items: TrustItem[], at: number): void {
    s.trustWait = { items, device: d.kind, deviceId: d.deviceId, at };
    if (s.request !== null) this.waitsChanged = true;
    if (s.changeOf !== undefined) clockOfChange(this, s, "trust", at);
    this.touch(s, at);
  }

  /** The owner trusted the folder, sent a new prompt, cancelled or picked another device: whoever runs it lists it again. */
  endTrustWait(s: SessionRec, at: number): void {
    if (!s.trustWait) return;
    s.trustWait = null;
    s.giveBacks = null;
    if (s.request !== null) this.waitsChanged = true;
    this.touch(s, at);
  }

  /** What a session or request that waits for its folder shows the owner; undefined for any other. */
  trustCard(s: SessionRec): TrustCard | undefined {
    if (s.changing) {
      const next = newOne(this, s.changing.to);
      return next === null ? undefined : this.trustCard(next);
    }
    const w = s.trustWait;
    if (!w || !this.waiting(s)) return undefined;
    const card = this.trust.card(s.spaceId, s.cwd, s.agent, w.device, w.items, w.at);
    // Only a project that the session's folder is in: a machine asks for no other one under this session's name (values.md §5.6).
    const root = card.groups.some((g) => g.group === "values") ? w.items.find((i) => i.root !== undefined && inSubtree(i.root, s.cwd))?.root : undefined;
    if (root === undefined) return card;
    const { host } = this;
    const sealKey = host.devices.get(w.deviceId)?.sealKey ?? "";
    const values = host.values.card(w.deviceId, sealKey, { spaceId: s.spaceId, root }, s.agent, (id) => sealsNow(host, id));
    return values === undefined ? card : { ...card, values };
  }

  /**
   * After a record changed: every wait it covers ends, so one tap starts all that waited for the same files. Those of
   * another agent too, since an item of group `values` counts for each (D-782).
   */
  settleTrust(spaceId: string, at: number): void {
    for (const s of this.store.list()) {
      const card = s.spaceId === spaceId ? this.trustCard(s) : undefined;
      if (card === undefined || card.groups.length > 0) continue;
      this.endTrustWait(s, at);
      this.evaluate(s, at);
    }
  }

  detail(s: SessionRec): SessionDetail {
    const trust = this.trustCard(s);
    return trust === undefined ? detailOf(s) : { ...detailOf(s), trust };
  }

  /** A web session request as the API shows it (files-api.md §10.3). */
  requestView(s: SessionRec, at: number): SessionRequest {
    const r = s.request!;
    const d = r.state === "pending" ? this.derive(s, at) : null;
    const trust = this.trustCard(s);
    return {
      requestId: s.sessionId,
      state: r.state,
      pausedReason: d?.state === "paused" ? d.pausedReason : null,
      sessionId: r.sessionId,
      error: r.error,
      createdAt: r.createdAt,
      updatedAt: r.updatedAt,
      spaceId: s.spaceId,
      cwd: s.cwd,
      agent: s.agent,
      ...(trust === undefined ? {} : { trust }),
    };
  }

  /**
   * D-789: the agent of a new session ended before it got a message, so there is no conversation to go on with. The messages
   * in the queue, which are all that were not stopped, start the session anew. Null: there is none, or an agent had one.
   */
  startAgain(s: SessionRec, at: number): SessionRequest | null {
    const first = s.queue[0];
    if (s.wordless !== true || first === undefined) return null;
    const requestId = newId("req_", at);
    const agentModeId = s.agentModeId ?? DEFAULT_SESSION_MODE;
    const { agent, spaceId, cwd, homeLaptopId, staysInCloud } = s;
    const prompt: QueuedPrompt = { promptId: newId("prm_", at), content: s.queue.flatMap((q) => q.content), from: first.from, queuedAt: at, state: "queued" };
    const laptopOk = ownerAnswers(this.place(s), agent, agentModeId) || s.laptopModeId === agentModeId;
    const again = newSessionRec(requestId, at, {
      agent,
      spaceId,
      cwd,
      homeLaptopId,
      staysInCloud,
      request: { requestId, state: "pending", prompt, agentModeId, laptopOk, error: null, sessionId: null, createdAt: at, updatedAt: at },
    });
    this.remove(s.sessionId);
    this.asked(again, at);
    return this.requestView(again, at);
  }

  /** A web session request could not become a session: it stays in the list until its owner closes it (files-api.md §10.3). */
  failRequest(s: SessionRec, error: ErrorBody, at: number): void {
    Object.assign(s.request!, { state: "failed", error, updatedAt: at });
    this.waitsChanged = true;
    this.touch(s, at);
    if (s.changeOf !== undefined) this.evaluate(s, at); // the change that asked for it fails (handoff.md §13)
  }

  /**
   * `sessions.changed.requests` (stream.md §6): every request that waits, for its owner or for its device, or that failed
   * and was not closed since. One that failed before its ring was there (an older router) is no news any more.
   */
  private waitingRequests(at: number): SessionRequest[] {
    return this.store
      .list()
      .filter((s) => s.changeOf === undefined && (s.request?.state === "pending" ? this.derive(s, at).state === "paused" : s.request?.state === "failed" && this.host.notify.isOpen(`error:${s.sessionId}`)))
      .map((s) => this.requestView(s, at));
  }

  // -- agent mode of a running session (files-api.md §10.9, D-143) ------------------------------

  /**
   * The device that would apply a mode change: the `acp` holder once it reported in this epoch, or with no lease the
   * device of the session's place, asleep or not: the pick waits for its next grant. Null when none can: a terminal owns
   * its own mode, a lease that is moving takes no work, and a device without `agent_mode` (an older daemon) is never asked.
   */
  agentModeRunner(s: SessionRec): StoredDevice | null {
    if (s.request !== null || s.errorReason !== null || s.stickyPause !== null) return null;
    const l = s.lease;
    let d: StoredDevice | null;
    if (l !== null) {
      if (l.kind !== "acp" || l.status !== "active" || l.revoke !== null || !s.holderReported) return null;
      d = this.host.devices.get(l.holderDeviceId);
    } else {
      d = this.place(s);
      const terminal = d !== null && ((s.attached?.deviceId === d.deviceId && !s.attached.wrapped) || this.grantKind(s, d) === "tui");
      if (this.needsRunner(s) || terminal) return null;
    }
    return d !== null && d.capabilities.includes("agent_mode") ? d : null;
  }

  /** A `session.set_mode` of this epoch waits for the holder's answer: the next prompt must run in the new mode. */
  private agentModeInFlight(s: SessionRec): boolean {
    const w = s.agentModeWish ?? null;
    return w !== null && s.lease !== null && w.state === "sent" && w.epoch === s.lease.epoch;
  }

  /**
   * Sends the owner's mode to the holder once per epoch, after its first `session.state` and before any prompt. A
   * holder that cannot take it (a terminal, a device without `agent_mode`) ends the wish: nothing would apply it there.
   * So does a laptop when the wish was made without the step-up a laptop asks for the mode (the session ran, or would
   * have run, on the cloud machine then): moving the session must not get around that step-up (auth.md §4.4).
   */
  private sendAgentMode(s: SessionRec, at: number): void {
    const w = s.agentModeWish ?? null;
    const l = s.lease;
    if (w === null || l === null || l.status !== "active" || l.revoke !== null || !s.holderReported || w.epoch === l.epoch) return;
    const holder = this.host.devices.get(l.holderDeviceId);
    if (l.kind !== "acp" || holder?.capabilities.includes("agent_mode") !== true || (holder.kind === "laptop" && w.laptopOk !== true)) {
      s.agentModeWish = s.pickedModeId = null;
      this.touch(s, at);
      return;
    }
    w.epoch = l.epoch;
    w.state = "sent";
    this.host.hub.push(l.holderDeviceId, { type: "session.set_mode", sessionId: s.sessionId, epoch: l.epoch, agentModeId: w.agentModeId });
    this.touch(s, at);
  }

  /** A device took a mode that rests on the owner's yes, or refused it (files-api.md §14.1, `ownerYes.refusedBy`). */
  yesAnswer(mode: unknown, deviceId: string, refused: boolean): void {
    if (typeof mode === "string" && needsYes(mode)) noteYesAnswer(this.host, deviceId, refused);
  }

  /** The stored conversation as the index has it. */
  transcript(s: SessionRec): ResumeFrom["transcript"] {
    const t = this.host.files.tree.get(agentNs(s.agent), `sessions/${s.sessionId}/transcript.jsonl`);
    return t !== null && t.kind === "file" ? { version: t.version, size: t.size, contentId: t.contentId ?? "" } : null;
  }

  /** Current heads as a ResumeFrom (modes.md §5.2 step 1). */
  heads(s: SessionRec): ResumeFrom {
    const files = this.host.files;
    const space = files.nsRow(s.spaceId);
    return {
      agentSeq: files.nsRow(agentNs(s.agent))?.head_seq ?? 0,
      spaceSeqs: space === null ? {} : { [space.id]: space.head_seq },
      transcript: this.transcript(s),
    };
  }

  // -- router events (stream.md §8.5) ---------------------------------------------------------

  emit(s: SessionRec, type: CanonicalEventInput["type"], key: string, data: Record<string, unknown>, at: number): CanonicalEvent | null {
    const input = { eventKey: key, type, ts: at, contentHash: sha256HexSync(JSON.stringify(data)), data } as unknown as CanonicalEventInput;
    const r = this.events.insert(s, input, "router", s.epoch, at);
    if (r.event !== null) {
      this.broadcast(s, [r.event]);
      this.applyEvent(s, r.event, at);
    }
    return r.event;
  }

  broadcast(s: SessionRec, events: CanonicalEvent[]): void {
    if (events.length > 0) this.host.hub.toSessionViewers(s.sessionId, { type: "session.events", sessionId: s.sessionId, events, replay: null });
  }

  /** Registry side effects of a newly inserted canonical event (stream.md §8.5 items 4). */
  applyEvent(s: SessionRec, e: CanonicalEvent, at: number): void {
    const d = e.data as unknown as Record<string, unknown>;
    s.lastActivityAt = Math.max(s.lastActivityAt, at);
    switch (e.type) {
      case "permission.requested": {
        const id = d["requestId"] as string;
        if (!s.closedInputs.includes(id) && !s.permissions.some((p) => p.requestId === id)) {
          s.permissions.push({ requestId: id, toolCall: d["toolCall"] as never, options: (d["options"] as never) ?? [], requestedAt: at, seq: e.seq });
        }
        break;
      }
      case "elicitation.requested": {
        const id = d["requestId"] as string;
        if (!s.closedInputs.includes(id) && !s.elicitations.some((p) => p.requestId === id)) {
          s.elicitations.push({
            requestId: id,
            message: String(d["message"] ?? ""),
            requestedSchema: d["requestedSchema"] as never,
            toolCallId: (d["toolCallId"] as string | null) ?? null,
            requestedAt: at,
            seq: e.seq,
          });
        }
        break;
      }
      case "permission.resolved":
      case "elicitation.resolved": {
        const asked = [...s.permissions, ...s.elicitations].find((p) => p.requestId === d["requestId"]);
        s.permissions = s.permissions.filter((p) => p !== asked);
        s.elicitations = s.elicitations.filter((p) => p !== asked);
        if (asked !== undefined) this.host.notify.answeredAfter(s, at - asked.requestedAt);
        break;
      }
      case "turn.started": {
        const turnId = String(d["turnId"] ?? "");
        const promptId = typeof d["promptId"] === "string" ? d["promptId"] : null;
        const goesOn = d["source"] === "continuation";
        // D-789: a message that waits for its project keeps its place in the queue until this event names it as `promptId`.
        const waits = typeof d["waits"] === "string" ? d["waits"] : null;
        const queued = waits === null ? undefined : s.queue.find((q) => q.promptId === waits);
        if (queued !== undefined) queued.first ??= turnId;
        if (waits === null) s.turnPrompts = this.messageOfStart(s, turnId, promptId, goesOn);
        if (waits === null) delete s.wordless;
        const stopped = s.currentTurn?.turnId === turnId && s.currentTurn.stopped === true; // while it waited
        s.currentTurn = { turnId, startedAt: e.ts, promptId: promptId ?? waits, ...(goesOn ? { goesOn } : {}), ...(stopped ? { stopped } : {}), ...(waits !== null ? { waits: true } : {}) };
        // The owner goes on in his terminal after a sign-in that failed there: this reply shows whether it works now.
        if (s.stickyPause === "agent_auth_failed") s.stickyPause = null;
        // D-143: a reply started in the picked mode, so the transcript carries it from here on.
        if (waits === null && s.agentModeWish?.state === "applied" && s.agentModeWish.epoch === e.epoch) s.agentModeWish = null;
        this.host.notify.replyStarted(s, e);
        if (s.changeOf !== undefined) clockOfChange(this, s, waits === null ? "runs" : "project", at);
        break;
      }
      case "turn.ended": {
        const turnId = String(d["turnId"] ?? "");
        const failed = d["error"] as { code?: unknown } | null | undefined;
        // An agent that does not even answer goes away again, and the page of the old session says why (handoff.md §13).
        if (s.changeOver !== true && (s.changeOf === undefined || failed == null)) this.host.notify.replyEnded(s, e, at);
        else if (failed != null) s.errorReason = typeof failed.code === "string" && Object.hasOwn(ERROR_CODES, failed.code) ? failed.code : "internal";
        const turn = s.currentTurn?.turnId === turnId ? s.currentTurn : null;
        if (turn !== null) s.currentTurn = null;
        const err = d["error"] as { code?: unknown } | null | undefined;
        if (err?.code === "agent_auth_failed") {
          this.putBack(s, turnId, turn, e.epoch, at);
          s.stickyPause = "agent_auth_failed";
        } else this.messageOfEnd(s, turnId, turn, String(d["stopReason"]), typeof err?.code === "string" ? err.code : null);
        this.ring.delete(s.sessionId);
        break;
      }
      case "session.error": {
        const err = d["error"] as { code?: unknown; message?: unknown; details?: unknown } | undefined;
        const details = isRecord(err?.details) ? err.details : {};
        const limit = details["limitName"];
        if (err?.code === "insufficient_storage" && limit === "machineSpaceMaxPercent") {
          // CR-15: the holder releases with its continuation; the session waits for a retry or a pick.
          s.stickyPause = "space_too_large";
          break;
        }
        const noRoom = (err?.code === "insufficient_storage" && (limit === "storageBudgetBytes" || limit === "doStorage")) || details["cause"] === "platform_quota_exceeded";
        const from = this.host.devices.get(e.deviceId);
        if (noRoom && from !== null && (s.changing || s.lease === null || s.lease.revoke?.reason === "owner" || s.lease.revoke?.reason === "bring_back")) {
          if (s.changing?.to !== undefined) break; // all that the new agent reads was there before it was asked to start
          this.stay(s, from);
          // The new agent could not read the end of the conversation.
          if (s.changing) failChange(this, s, err?.code === "insufficient_storage" ? "insufficient_storage" : "platform_quota_exceeded", at);
          break;
        }
        const code = typeof err?.code === "string" && ERROR_REASONS.has(err.code) ? err.code : "internal";
        s.errorReason = code;
        s.errorMessage = typeof err?.message === "string" ? err.message.slice(0, 1000) : null;
        break;
      }
      case "acp.update": {
        const u = d["update"] as Record<string, unknown>;
        if (typeof d["promptId"] === "string") this.messageSaved(s, d["promptId"]);
        const own = u["sessionUpdate"] === "current_mode_update" && typeof u["currentModeId"] === "string" && d["source"] === "runner";
        // While an agent runs the session for the web, its mode is only what its runner saw live: the agent can append a
        // line to its own session file, and a mode read from there would show a session in Bypass as one that asks.
        if (u["sessionUpdate"] !== "current_mode_update" || own || s.lease?.kind !== "acp") this.applyUpdate(s, u, e.deviceId, at);
        // D-143: the agent left the picked mode by itself during a reply (an approved plan ends plan mode), so the
        // wish is over and no later holder is put back into it. Only what the runner saw live counts: a transcript
        // record of an earlier change can arrive late, and with no reply running an agent changes no mode.
        const w = s.agentModeWish ?? null;
        if (w !== null && own && w.state === "applied" && w.epoch === e.epoch && s.currentTurn !== null && u["currentModeId"] !== w.agentModeId) s.agentModeWish = null;
        // modes.md §6.1 (D-374): the pick is over too once the session goes to another mode in any way, as by the answer
        // to a question. Plan ends no pick: the agent enters and leaves it by itself. A wish still waiting keeps its pick.
        if (own && !s.agentModeWish && u["currentModeId"] !== s.pickedModeId && u["currentModeId"] !== "plan") s.pickedModeId = null;
        break;
      }
      default:
        break;
    }
    if (s.changeOf !== undefined && answers(e)) changeDone(this, s, at);
  }

  // -- a message and its reply (modes.md §7, D-604): it is in the queue, in the cut reply, or with the reply that runs -----

  /** What the reply `turnId` that starts holds: a message of the queue, or the one that waited for this start. */
  private messageOfStart(s: SessionRec, turnId: string, promptId: string | null, goesOn: boolean): SessionRec["turnPrompts"] {
    // The message before this one stays beside it, and no other: a computer that stores nothing for an hour is no moment.
    const before = Object.fromEntries(this.unsaved(s).slice(-1));
    // Without a lease nobody would end or cut this reply here: the message stays in the queue for the next holder's look.
    const i = s.lease === null ? -1 : s.queue.findIndex((q) => q.promptId === promptId);
    if (i >= 0) {
      const [q] = s.queue.splice(i, 1);
      return { ...before, [turnId]: { ...stripQueue(q!), first: q!.first ?? turnId } };
    }
    const open = this.openMessages(s);
    const waits = open[turnId] ?? open[""];
    const held = waits ?? Object.values(open).find((p) => p.ended !== undefined || p.promptId === promptId);
    if (held === undefined || (promptId === null ? waits === undefined && !goesOn : held.promptId !== promptId)) return before;
    const { ended: _e, ...message } = held;
    return { ...before, [turnId]: message };
  }

  /** The reply `turnId` ended. Its message is done with that, unless the reply was cut or was not the message's own. */
  private messageOfEnd(s: SessionRec, turnId: string, turn: SessionRec["currentTurn"], stopReason: string, error: string | null): void {
    const cut = stopReason === "handoff" || stopReason === "lease_lost";
    const crashed = error === "agent_crashed";
    const stopped = stopReason === "cancelled" || stopReason === "interrupted"; // a person stopped it
    const older = turn?.goesOn === true && turn.promptId === null; // the message may still have to be sent (handoff.md §11 rule 2)
    const c = s.pendingContinuation;
    if (!cut && !crashed && c?.prompt !== undefined && c.prompt.promptId === turn?.promptId) {
      // Its own reply ended before the holder's first state: nothing is left to send, so it is this reply's from here on.
      s.turnPrompts[turnId] = { ...c.prompt, first: c.turnId ?? turnId };
      delete c.prompt;
    }
    const held = s.turnPrompts[turnId];
    if (held === undefined) return;
    if (cut || crashed || (older && !stopped)) held.ended = cut ? "cut" : "other";
    else if (stopped || error !== null) delete s.turnPrompts[turnId]; // he saw that it did not get there
    else this.messageDone(s, turnId);
  }

  /** The agent is done with the message. It stays until the conversation is stored: this machine can be gone before that. */
  messageDone(s: SessionRec, turnId: string): void {
    const held = s.turnPrompts[turnId]!;
    if (held.saved === true) delete s.turnPrompts[turnId];
    else Object.assign(held, { ended: "done", version: this.transcript(s)?.version ?? 0 });
  }

  /** The message's copy came. A device sends one only of a conversation that it stored. */
  private messageSaved(s: SessionRec, promptId: string): void {
    for (const [turnId, p] of Object.entries(s.turnPrompts)) {
      if (p.promptId !== promptId) continue;
      if (p.ended === "done") delete s.turnPrompts[turnId];
      else p.saved = true;
    }
  }

  /** The messages that are done and whose copy did not come, the first one first: the pages lack the end of that conversation. */
  private unseen(s: SessionRec): [turnId: string, message: HeldPrompt][] {
    return Object.entries(s.turnPrompts).filter(([, p]) => p.ended === "done");
  }

  /** Those of them that nobody may have but their device: the stored conversation is still the one from before their end. */
  unsaved(s: SessionRec): [turnId: string, message: HeldPrompt][] {
    const done = this.unseen(s);
    const version = done.length === 0 ? 0 : (this.transcript(s)?.version ?? 0);
    return done.filter(([, p]) => p.version === version);
  }

  /** The messages that are not done. */
  openMessages(s: SessionRec): SessionRec["turnPrompts"] {
    return Object.fromEntries(Object.entries(s.turnPrompts).filter(([, p]) => p.ended !== "done"));
  }

  /**
   * CR-18: the message of a reply that could not sign in goes back to the head of the queue. The cut reply that it belonged
   * to is over with that, or the next holder would go on with it and then run the message too.
   */
  private putBack(s: SessionRec, turnId: string, turn: SessionRec["currentTurn"], epoch: number, at: number): void {
    const held = this.held(s, turnId);
    const cut = s.pendingContinuation;
    const message = held ?? cut?.prompt;
    s.turnPrompts = {};
    if (message === undefined) return;
    const first = held === undefined ? cut?.turnId : held.first;
    if (held === undefined) s.pendingContinuation = null;
    if (s.queue.some((q) => q.promptId === message.promptId)) return;
    // It ran before this reply: the next holder looks for it before it runs again (handoff.md §11 rule 7). Else it runs as a
    // new one, also the first message of a session, which its device had from the start (device.ts, register).
    const ran = first != null && first !== turnId && turn?.promptId === message.promptId;
    const { deliveredEpoch: _e, deliveredAt: _a, ...again } = messageOf(message);
    s.queue.unshift({ ...again, first: first ?? turnId, ...(ran ? { deliveredEpoch: epoch, deliveredAt: at } : {}) });
  }

  /** The message of the reply that runs, or that was cut under this lease. `turnId`: the reply, when it is known. */
  private held(s: SessionRec, turnId: string | null): HeldPrompt | undefined {
    const h = this.openMessages(s);
    return h[turnId ?? ""] ?? h[s.currentTurn?.turnId ?? ""] ?? h[""] ?? Object.values(h).find((p) => p.ended !== undefined);
  }

  /** Whether a reply with a message runs, or ended without being done with it. */
  holdsMessage(s: SessionRec): boolean {
    return this.held(s, null) !== undefined;
  }

  /**
   * The one place that builds a cut reply (modes.md §5.2, §7): the message goes from the reply `turnId` into it, and `turnId`
   * is then the reply that first began with that message. One that no holder dealt with stays as it is. A message that is
   * done, but not stored, comes before it, for the next holder's look; what has no place in the cut reply goes first in the
   * queue. Without sessions of our own nobody goes on with one, so nothing is noted.
   */
  cutReply(s: SessionRec, turnId: string | null, how: Omit<Continuation, "needed" | "turnId" | "prompt">, at: number, done = this.unsaved(s)): void {
    if (!this.host.sessionsOn) return;
    const held = this.held(s, turnId);
    const messages = [...done.map(([, p]) => p), ...(held === undefined ? [] : [held])];
    s.turnPrompts = {};
    const cut: Continuation = this.cutReplyWaits(s) ? s.pendingContinuation! : { ...how, needed: true, turnId };
    s.pendingContinuation = cut;
    if (cut.prompt === undefined && messages.length > 0) {
      const message = messages.shift()!;
      // Its reply ended: whether anything is left to do, the conversation of the next holder says.
      Object.assign(cut, { turnId: message.first ?? turnId, prompt: messageOf(message), ...(message.ended === "done" ? { turnState: "unknown" } : {}) });
    }
    s.queue.unshift(...messages.map((p) => ({ ...messageOf(p), deliveredEpoch: s.epoch, deliveredAt: at })));
  }

  /** Files that `deviceId`, the holder, could not send are missing for whoever goes on with the cut reply, whoever's it is. */
  missingFiles(s: SessionRec, how: Pick<Continuation, "spaceComplete" | "pendingPaths">, deviceId: string): void {
    const cut = s.pendingContinuation;
    // The owner cut it for another agent: nobody goes on with it, but that agent hears of its files.
    if (cut === null && s.changing?.cut === true && how.pendingPaths !== undefined) s.changing.oldFiles = { paths: how.pendingPaths, on: deviceId };
    if (cut === null || how.spaceComplete !== false) return;
    const paths = new Set([...(cut.pendingPaths ?? []), ...(how.pendingPaths ?? [])]);
    cut.spaceComplete = false;
    if (paths.size > 0) cut.pendingPaths = [...paths].slice(0, DEFAULTS.pendingPathsMax);
  }

  /**
   * The owner stopped the reply that runs, and its end never came: it ends as stopped, and nobody goes on with it. One that
   * still waited for its project takes its message out of the queue.
   */
  endStopped(s: SessionRec, at: number): boolean {
    const t = s.currentTurn;
    if (t?.stopped !== true) return false;
    if (t.waits === true) s.queue = waitingOf(s);
    this.emit(s, "turn.ended", `turn:${t.turnId}:end`, { turnId: t.turnId, stopReason: "cancelled", error: null }, at);
    s.currentTurn = null;
    return true;
  }

  /** `c` for a grant, with the system of the device that the reply was cut on, as that said itself (D-865). */
  private withSystem(c: Continuation | null): Continuation | null {
    const d = c?.needed === true ? this.host.devices.get(c.fromDeviceId ?? "") : null;
    if (d === null || d.revokedAt !== null || (d.os !== "darwin" && d.os !== "linux" && d.os !== "windows")) return c;
    return { ...c!, fromOs: d.os };
  }

  /** The holder dealt with the cut reply (D-603): its message belongs to the reply that `runs` now, or nothing is left of it. */
  cutReplyDone(s: SessionRec, runs: boolean): void {
    const c = s.pendingContinuation;
    s.pendingContinuation = null;
    if (!runs || c?.prompt === undefined) return;
    const turnId = s.currentTurn?.turnId ?? "";
    s.turnPrompts = { [turnId]: { ...c.prompt, first: c.turnId ?? turnId } };
  }

  private applyUpdate(s: SessionRec, u: Record<string, unknown>, deviceId: string, at: number): void {
    switch (u["sessionUpdate"]) {
      case "session_info_update":
        if (typeof u["title"] === "string") s.agentTitle = u["title"].slice(0, 200);
        break;
      case "current_mode_update":
        reportMode(s, u["currentModeId"]);
        break;
      case "usage_update": {
        const cost = u["cost"] as { amount?: unknown } | null | undefined;
        const amount = typeof cost?.amount === "number" && Number.isFinite(cost.amount) ? cost.amount : null;
        if (typeof u["used"] === "number" && typeof u["size"] === "number") s.usage = { used: u["used"], size: u["size"], costUsd: amount };
        if (amount !== null) {
          // modes.md §11: API spend of turns billed to an API key on the machine counts against apiSpendDailyMaxUsd.
          const d = this.host.devices.get(deviceId === "router" ? (s.lease?.holderDeviceId ?? "") : deviceId);
          const apiKey = d?.kind === "machine" && d.agents.some((a) => a.agent === s.agent && a.kind === "api_key");
          const delta = amount >= s.costSeen ? amount - s.costSeen : amount;
          if (apiKey) this.host.machine.addApiCost(delta, at);
          s.costSeen = amount;
        }
        break;
      }
      default:
        break;
    }
  }

  // -- ephemeral relay (stream.md §8.1, §8.6) ---------------------------------------------------

  relayEphemeral(s: SessionRec, events: unknown[], at: number): void {
    const msg: OutMsg = { type: "session.ephemeral", sessionId: s.sessionId, afterSeq: s.lastSeq, events };
    this.host.hub.toSessionViewers(s.sessionId, msg);
    const ring = this.ring.get(s.sessionId) ?? [];
    ring.push({ at, count: events.length, msg });
    let total = ring.reduce((n, r) => n + r.count, 0);
    while (ring.length > 0 && (total > DEFAULTS.ephemeralBufferMaxEvents || at - ring[0]!.at > DEFAULTS.ephemeralEventTtlMs)) total -= ring.shift()!.count;
    this.ring.set(s.sessionId, ring);
    // Some agents' words are stored only when the whole message is there: what is seen live is an answer too.
    if (s.changeOf !== undefined && events.some((e) => isRecord(e) && isWord(e["update"]))) changeDone(this, s, at);
  }

  bufferedEphemeral(sid: string, at: number): OutMsg[] {
    return (this.ring.get(sid) ?? []).filter((r) => at - r.at <= DEFAULTS.ephemeralEventTtlMs).map((r) => r.msg);
  }

  // -- leases (modes.md §5) -----------------------------------------------------------------------

  /**
   * The modes that go along with a session to the device that gets it (modes.md §6.1, auth.md §4.4). The owner's pick goes
   * only to a device that checks his yes itself (D-379). After a machine ran the session, a pick that was made for the
   * machine goes to no laptop: the machine's programs could write into the conversation that the laptop goes on with
   * (D-374). And a laptop goes on in a mode that approves by itself only when the session left a laptop in that mode, a
   * request for it passed what a laptop asks, or the yes stands (D-378). Else the session goes on in the mode that asks,
   * or stays in Plan, and the grant names that (`session.wantedAgentModeId`), also when the router knows the session in
   * it already: the agent would go on in the mode of the transcript, which the machine's programs could write into too.
   */
  private carryModes(s: SessionRec, device: StoredDevice, prevKind: "laptop" | "machine" | null, at: number): void {
    const ask = () => {
      const now = s.agentModeWish?.agentModeId ?? s.agentModeId ?? DEFAULT_SESSION_MODE;
      s.pickedModeId = null;
      const mode = ownerAnswers(device, s.agent, now) ? now : (phoneModes(device, s.agent)?.[0] ?? DEFAULT_SESSION_MODE);
      s.agentModeWish = { agentModeId: mode, at, epoch: null, state: "waiting", laptopOk: true };
    };
    const back = device.kind === "laptop" && prevKind === "machine";
    if (device.kind === "machine" && prevKind === "laptop") s.laptopModeId = s.agentModeId;
    if (s.pickedModeId) {
      if (!checksYes(device) || (back && s.pickedOn === "machine")) ask();
      else if (device.kind === "laptop") s.pickedOn = "laptop";
    }
    if (!back) return;
    const w = s.agentModeWish?.laptopOk === true ? s.agentModeWish : null;
    const mode = w === null ? s.agentModeId : w.agentModeId;
    if (mode !== null && ownerAnswers(device, s.agent, mode)) {
      // The laptop sets it with this grant, so it needs no `session.set_mode` there; the first reply in it ends the wish.
      if (w === null) s.agentModeWish = { agentModeId: mode, at, epoch: s.epoch, state: "applied", laptopOk: true };
    } else if (mode !== (s.laptopModeId ?? null) && !yesCovers(this.host, s.agent)) ask();
  }

  grant(s: SessionRec, device: StoredDevice, reason: GrantReason, at: number, opts: { kind?: RunnerKind; activeInstance?: string | null } = {}): void {
    const prev = s.lastHolderDeviceId;
    const continued = s.pendingContinuation?.needed === true;
    const active = opts.activeInstance !== undefined;
    this.endTrustWait(s, at);
    delete s.waitsForPerson; // a terminal can take it too
    s.epoch += 1;
    const kind = opts.kind ?? "acp";
    s.lease = {
      holderDeviceId: device.deviceId,
      epoch: s.epoch,
      kind,
      status: active ? "active" : "granted",
      grantedAt: at,
      expiresAt: at + (active ? DEFAULTS.leaseTtlMs : DEFAULTS.leaseGrantAckTimeoutMs),
      revoke: null,
      grantMsgId: null,
      ...(active ? { asked: true } : {}),
    };
    s.kind = kind;
    // modes.md §6.1: a terminal keeps its own mode, so one that takes the session ends the owner's pick.
    if (kind === "tui" && s.pickedModeId) s.agentModeWish = s.pickedModeId = null;
    if (kind === "acp" && s.request === null) this.carryModes(s, device, prev === null ? null : (this.host.devices.get(prev)?.kind ?? null), at);
    s.holderReported = false;
    s.holderState = null;
    s.holderInstanceId = active ? (opts.activeInstance ?? null) : null;
    if (active) {
      s.lastHolderDeviceId = device.deviceId;
      s.mayStillRun = null;
    }
    if (s.attached !== null && s.attached.deviceId !== device.deviceId) {
      // The terminal is stale now (CR-6); a wrapper there can still take the session back (grantKind).
      if (s.attached.wrapped) {
        s.staleWrapper = { deviceId: s.attached.deviceId, pid: s.attached.pid, instanceId: this.host.devices.get(s.attached.deviceId)?.instanceId ?? null };
      }
      s.attached = null;
    }
    if (kind === "tui" && s.attached === null && s.staleWrapper != null && this.wrapperOn(s, device)) {
      // The remembered wrapper takes the session back: it is the attached terminal again (web prompts: CR-6, §7).
      s.attached = { deviceId: device.deviceId, kind: "tui", wrapped: true, since: at, pid: s.staleWrapper.pid };
      s.staleWrapper = null;
    }
    // A terminal of another laptop took it (`lease.request`, modes.md §6): its place is there now.
    if (device.kind === "laptop") this.put(s, device);
    if (active) s.nextGrantReason = null; // else at the ack: a grant that nobody heard is made again (modes.md §4.1)
    s.resumeFrom ??= this.heads(s);
    this.host.db.run(
      "INSERT INTO lease_cwd (space, cwd, device, at) VALUES (?, ?, ?, ?) ON CONFLICT (space, cwd) DO UPDATE SET device = excluded.device, at = excluded.at",
      s.spaceId,
      s.cwd,
      device.deviceId,
      at,
    );
    if (!active) {
      const lease = leaseView(s)!;
      // D-344: what the records hold for this device; it checks its own list of the folder against it.
      const trust = this.trust.grant(s.spaceId, s.cwd, s.agent, device.kind);
      const withTrust = trust === undefined ? {} : { trust };
      // D-374: the owner's pick, while it is the session's mode or the mode it waits for, or the session is in Plan (D-376).
      const picked = s.pickedModeId && [s.pickedModeId, "plan"].includes(s.agentModeWish?.agentModeId ?? s.agentModeId ?? "") ? { pickedModeId: s.pickedModeId } : {};
      // D-378: a mode that approves by itself starts on a laptop only when the request passed what a laptop asks for it.
      // D-379: one that rests on the owner's yes starts only on a device that checks the yes itself.
      const r = s.request;
      if (r !== null && ((device.kind === "laptop" && !r.laptopOk) || (needsYes(r.agentModeId) && !checksYes(device)))) r.agentModeId = DEFAULT_SESSION_MODE;
      // D-341: always a named mode, also for a request stored before the router filled one in.
      const msg: OutMsg =
        s.request !== null
          ? { type: "session.create", requestId: s.sessionId, agent: s.agent, spaceId: s.spaceId, cwd: s.cwd, agentModeId: s.request.agentModeId ?? DEFAULT_SESSION_MODE, lease, prompt: s.request.prompt, ...withTrust, ...(s.changeOf === undefined ? {} : { handoverFrom: handoverFrom(this, s) }) }
          : { type: "lease.granted", lease, reason, resumeFrom: s.resumeFrom, continuation: this.withSystem(s.pendingContinuation), session: summaryOf(s, true), ...withTrust, ...picked };
      if (s.request !== null) {
        s.request.state = "starting";
        s.request.updatedAt = at;
        if (s.changeOf !== undefined) clockOfChange(this, s, "runs", at);
      }
      for (const p of this.parts) Object.assign(msg, p.gives?.(this, s, device));
      s.lease.grantMsgId = this.host.hub.push(device.deviceId, msg);
    }
    // A device that gives it back again and again goes on with nothing: one mark for the first time is enough (D-606).
    if (s.request === null && (prev !== device.deviceId || (continued && s.giveBacks?.deviceId !== device.deviceId))) {
      this.emit(
        s,
        "handoff",
        `handoff:${s.epoch}`,
        {
          from: prev === null ? null : { deviceId: prev, where: this.deviceWhere(prev) },
          to: { deviceId: device.deviceId, where: device.kind === "machine" ? "cloud" : "laptop" },
          epoch: s.epoch,
          reason,
          continued,
        },
        at,
      );
    }
    this.touch(s, at);
  }

  /** modes.md §5.4 / CR-20: a grant that was never acked is withdrawn; the epoch keeps its value. */
  withdrawGrant(s: SessionRec, at: number, notify: boolean): void {
    const l = s.lease;
    if (l === null) return;
    if (l.grantMsgId !== null) this.host.hub.retire(l.holderDeviceId, l.grantMsgId, at);
    if (notify && this.host.hub.connected(l.holderDeviceId)) {
      this.host.hub.toDevice(l.holderDeviceId, { type: "lease.lost", sessionId: s.sessionId, epoch: l.epoch, reason: "superseded" });
    }
    s.lease = null;
    s.holderInstanceId = null;
    if (s.request !== null && s.request.state === "starting") s.request.state = "pending";
    this.touch(s, at);
  }

  revoke(s: SessionRec, reason: RevokeReason, when: "now" | "turn_end", at: number, to?: string): void {
    const l = s.lease;
    if (l === null) return;
    if (l.status === "granted") return this.withdrawGrant(s, at, true);
    if (l.revoke !== null && (l.revoke.when === "now" || when === "turn_end")) {
      if (to !== undefined) Object.assign(l.revoke, { reason, to }); // it leaves already: the pick says where to
      return;
    }
    l.status = "revoking";
    l.revoke = { reason, when, sentAt: at, ...(to === undefined ? {} : { to }) };
    if (l.grantMsgId !== null) this.host.hub.drop(l.holderDeviceId, l.grantMsgId);
    this.host.hub.push(l.holderDeviceId, {
      type: "lease.revoke",
      sessionId: s.sessionId,
      epoch: l.epoch,
      reason,
      when,
      deadlineMs: when === "now" ? DEFAULTS.revokeDeadlineMs : null,
      ...(s.changing ? { agent: s.agentChange!.agent } : {}),
    });
    if (when === "now") this.endInputs(s, at);
    this.touch(s, at);
  }

  /** CR-19: withdraw a pending `turn_end` revoke; the holder continues (lease.revoke_cancel is acked). */
  cancelRevoke(s: SessionRec, at: number): void {
    const l = s.lease;
    if (l === null || l.revoke === null || l.revoke.when !== "turn_end") return;
    l.revoke = null;
    l.status = "active";
    this.host.hub.dropWhere(l.holderDeviceId, (m) => m.type === "lease.revoke" && m["sessionId"] === s.sessionId && m["epoch"] === l.epoch);
    this.host.hub.push(l.holderDeviceId, { type: "lease.revoke_cancel", sessionId: s.sessionId, epoch: l.epoch });
    this.touch(s, at);
  }

  /** Every open question of the session closes and gets its end, once (modes.md §5.5, D-607). */
  endInputs(s: SessionRec, at: number): void {
    const { permissions, elicitations } = s;
    s.closedInputs = [...s.closedInputs, ...permissions.map((p) => p.requestId), ...elicitations.map((p) => p.requestId)].slice(-CLOSED_INPUTS_MAX);
    for (const p of permissions) this.endInput(s, "perm", p.requestId, at);
    for (const p of elicitations) this.endInput(s, "elic", p.requestId, at);
    s.permissions = [];
    s.elicitations = [];
    s.reopened = [];
  }

  private endInput(s: SessionRec, kind: "perm" | "elic", requestId: string, at: number): void {
    const key = `${kind}:${requestId}:resolved`;
    if (kind === "perm") this.emit(s, "permission.resolved", key, { requestId, outcome: { outcome: "cancelled" }, by: "router", principal: null }, at);
    else this.emit(s, "elicitation.resolved", key, { requestId, response: { action: "cancel" }, by: "router", principal: null }, at);
  }

  /**
   * stream.md §10 item 6 (D-607): the holder did not take the answer `sent`, so no viewer goes on showing it. The question
   * ends as cancelled or, when it is still `open` at the holder, waits again on every phone. No other message is touched.
   */
  takeBackAnswer(s: SessionRec, sent: OutMsg, open: boolean, at: number): void {
    const kind = sent.type === "session.permission_response" ? "perm" : sent.type === "session.elicitation_response" ? "elic" : null;
    if (kind === null) return;
    const id = String(sent["requestId"]);
    const asked = open ? this.events.latest(s.sessionId, `${kind}:${id}`) : null;
    if (asked === null) return this.endInput(s, kind, id, at);
    const waited = this.events.cameAt(s.sessionId, `${kind}:${id}:resolved`) - this.events.cameAt(s.sessionId, `${kind}:${id}`);
    this.emit(s, "retract", newId("retract:", at), { eventKeys: [`${kind}:${id}:resolved`], reason: "superseded" }, at);
    // One that he answered before it could ring (push.md §1) still rings when he does not answer again.
    if (waited >= DEFAULTS.notifyDelayMs) s.reopened = [...(s.reopened ?? []), id];
    this.applyEvent(s, asked, at);
  }

  /**
   * Drops what is on its way to a holder whose lease of `epoch` ended. One that `released` it took no answer among it. One
   * that only went silent may have taken those that went out: they stay as they are.
   */
  dropMessages(s: SessionRec, holder: string, epoch: number, at: number, released: boolean): void {
    const { hub, devices } = this.host;
    for (const m of hub.pending(holder)) {
      if (m["sessionId"] !== s.sessionId || m["epoch"] !== epoch) continue;
      const id = m["id"] as string;
      if (released || !hub.wentOut(holder, id, devices.get(holder)?.closedAt ?? null)) this.takeBackAnswer(s, m, false, at);
      hub.drop(holder, id);
    }
  }

  /** modes.md §7: delivering entries go back to the head of the queue in their original order. */
  requeueDelivering(s: SessionRec, holder: string | null, onlyUnacked = false): void {
    const back: SessionRec["queue"] = [];
    const rest: SessionRec["queue"] = [];
    for (const q of s.queue) {
      if (q.state === "delivering" && !(onlyUnacked && q.deliveredAt !== undefined)) {
        if (holder !== null && q.msgId !== undefined) this.host.hub.drop(holder, q.msgId);
        const { sentAt: _s, msgId: _m, ...entry } = q;
        back.push({ ...entry, state: "queued" });
      } else rest.push(q);
    }
    if (back.length > 0) s.queue = [...rest.filter((q) => q.state === "delivering"), ...back, ...rest.filter((q) => q.state !== "delivering")];
  }

  /**
   * modes.md §5.6 (D-401): the device whose process may still run s, so that this one must wait; null when it need not.
   * The old holder's own process waits for nothing: it never runs two agents of one session (handoff.md §2.2 A3).
   */
  waitsFor(s: SessionRec, deviceId: string, instanceId: string | null, at: number): string | null {
    const w = s.mayStillRun ?? null;
    if (w === null || at >= w.until || (w.deviceId === deviceId && (w.instanceId === null || w.instanceId === instanceId))) return null;
    return w.deviceId;
  }

  // -- a person's own terminals while Lunafold's own sessions are off (modes.md §5.5, D-1097, D-1098) -----------------

  /** A lease of this kind means that a reply runs in a terminal, and nobody goes on with one that was cut. */
  typed(kind: RunnerKind): boolean {
    return kind === "tui" && !this.host.sessionsOn;
  }

  /** The holder said that no reply runs; one that said nothing yet has just got its prompt. */
  rests(s: SessionRec): boolean {
    return s.holderReported && s.holderState === "idle";
  }

  /** A terminal's lease ended in its reply: `deviceId` has words that the router lacks. */
  leavesBehind(s: SessionRec, deviceId: string): void {
    s.behind = deviceId;
    s.filesOnly = false;
  }

  /** `by` wrote these paths of `ns`. A conversation among them ends its own `behind`: the end is here now. Another computer
   * also writes lines that nobody said, as when a window closes there. */
  stored(ns: string, paths: string[], by: string, at: number): void {
    if (this.host.sessionsOn) return;
    for (const path of paths) {
      const s = this.get(/^sessions\/([^/]+)\/transcript\.jsonl$/.exec(path)?.[1] ?? "");
      if (s?.behind !== by || agentNs(s.agent) !== ns) continue;
      s.behind = null;
      this.touch(s, at);
    }
  }

  /**
   * Lease expiry (modes.md §5.5), also used for revoke deadlines, drains and device deletion. A lease that ends before
   * its time leaves `mayStillRun`, unless the holder's process is `gone`.
   */
  expire(s: SessionRec, at: number, lost: "expired" | "superseded" | "device_revoked", reason: ContinuationReason, gone = false): void {
    const l = s.lease;
    if (l === null) return;
    const holder = l.holderDeviceId;
    const bootId = this.host.devices.get(holder)?.bootId ?? null;
    s.mayStillRun = gone || at >= l.expiresAt ? null : { deviceId: holder, instanceId: s.holderInstanceId, bootId, epoch: l.epoch, until: l.expiresAt };
    // An ACP reply counts from its `turn.started`: its prompt left the queue there, before the holder reports `running`.
    // One that the holder cut itself counts until its release, for the message that it still has.
    const stopped = this.endStopped(s, at);
    const how = { reason, cutAt: at, fromDeviceId: holder };
    const typed = this.typed(l.kind);
    if (typed && lost !== "device_revoked" && !this.rests(s)) this.leavesBehind(s, holder);
    const cutReply: Sessions["cutReply"] = (...args) => (typed ? undefined : this.cutReply(...args));
    if (!stopped && (this.busy(s) || (l.kind === "acp" && s.currentTurn !== null) || this.holdsMessage(s))) {
      const turnId = s.currentTurn?.turnId ?? null;
      const waits = s.currentTurn?.waits === true;
      if (turnId !== null) this.emit(s, "turn.ended", `turn:${turnId}:end`, { turnId, stopReason: "lease_lost", error: null }, at);
      if (!waits) cutReply(s, turnId, { ...how, turnState: s.holderState === "awaiting_permission" ? "awaiting_permission" : "mid_turn" }, at);
      // D-789: the next holder gets the message itself, which is in the queue, and no reply to go on with but an older one.
      else if (this.holdsMessage(s) || this.unsaved(s).length > 0) cutReply(s, null, { ...how, turnState: "unknown" }, at);
      s.lostEpochs = [...s.lostEpochs, l.epoch].slice(-20);
      s.currentTurn = null;
      if (lost === "expired" && !typed) this.host.notify.cut(holder, at + DEFAULTS.notifyDelayMs, at);
    } else if (s.queue.some((q) => q.state === "delivering" && q.deliveredEpoch === l.epoch)) {
      cutReply(s, null, { ...how, turnState: "unknown" }, at);
      if (lost === "expired" && !typed) this.host.notify.cut(holder, at + DEFAULTS.notifyDelayMs, at);
    } else {
      // Its reply ended, so nobody is told. But only a holder sends the lines of a conversation: while the end of the last one
      // did not all come, there is one more, which looks for the message, finds it and has nothing to do (D-987).
      const done = this.unseen(s);
      if (done.length > 0) cutReply(s, null, { ...how, turnState: "unknown" }, at, done);
    }
    s.turnPrompts = {};
    this.endInputs(s, at);
    this.requeueDelivering(s, holder);
    this.dropMessages(s, holder, l.epoch, at, false);
    s.resumeFrom = null;
    s.unheard = true;
    s.lease = null;
    s.holderReported = false;
    s.holderState = null;
    s.holderInstanceId = null;
    if (s.request?.state === "starting") s.request.state = "pending"; // it waits, and can be cancelled (modes.md §5.4)
    if (lost !== "device_revoked" && this.host.hub.connected(holder)) this.host.hub.toDevice(holder, { type: "lease.lost", sessionId: s.sessionId, epoch: l.epoch, reason: lost });
    this.touch(s, at);
  }

  // -- prompt delivery (modes.md §7) ----------------------------------------------------------------

  private deliver(s: SessionRec, at: number): void {
    const l = s.lease;
    if (l === null || l.status !== "active" || l.revoke !== null || !s.holderReported || s.holderState !== "idle") return;
    if (this.cutReplyWaits(s)) return; // it goes on before the queue (D-603)
    if (l.kind === "tui" && !this.injects(s, l.holderDeviceId)) return;
    if (this.agentModeInFlight(s)) return;
    if (s.queue.some((q) => q.state === "delivering")) return;
    const q = s.queue.find((x) => x.state === "queued");
    if (q === undefined) return;
    q.state = "delivering";
    q.sentAt = at;
    q.msgId = this.host.hub.push(l.holderDeviceId, { type: "session.prompt", sessionId: s.sessionId, epoch: l.epoch, prompt: stripQueue(q) });
    this.touch(s, at);
  }

  /** modes.md §7: a `tui` holder takes prompts only through an attached wrapper with `prompt_injection`. */
  private injects(s: SessionRec, holderId: string): boolean {
    const a = s.attached;
    if (a === null || !a.wrapped || a.deviceId !== holderId) return false;
    return this.host.devices.get(holderId)?.capabilities.includes("prompt_injection") === true;
  }

  /** modes.md §4: `session.upload_request {scope: resume}` to the device that has the state or the rest of it, once per need. */
  requestUpload(s: SessionRec, from: StoredDevice, at: number): void {
    if (s.uploadRequested === true || !this.host.hub.connected(from.deviceId)) return;
    this.host.hub.push(from.deviceId, { type: "session.upload_request", sessionId: s.sessionId, scope: "resume" });
    s.uploadRequested = true;
    s.uploadAskedAt = at;
    this.touch(s, at);
  }

  /** The device that was asked is there again: what it still has to hear counts from now, else it is asked again. */
  uploadAgain(s: SessionRec, d: StoredDevice, at: number): void {
    const holder = s.changing ? this.silentHolder(s)?.deviceId : undefined;
    if (s.uploadRequested !== true || (s.behind ?? holder ?? s.registeredByDeviceId ?? s.homeLaptopId) !== d.deviceId) return;
    if (this.host.hub.pending(d.deviceId).some((m) => m.type === "session.upload_request" && m["sessionId"] === s.sessionId)) s.uploadAskedAt = at;
    else s.uploadRequested = false;
    this.store.save(s);
  }

  // -- the brake (modes.md §5.2 item 8, D-606) ------------------------------------------------------

  /** `d` gave the session back without any `session.state`. */
  gaveBack(s: SessionRec, d: StoredDevice, at: number): void {
    const g = s.giveBacks ?? null;
    s.giveBacks = { deviceId: d.deviceId, count: g?.deviceId === d.deviceId ? g.count + 1 : 1, at };
  }

  /** When a device that keeps giving the session back gets it again; 0 for any other. */
  private brakedUntil(s: SessionRec, deviceId: string | undefined): number {
    const g = s.giveBacks ?? null;
    if (g === null || g.deviceId !== deviceId) return 0;
    const delays = DEFAULTS.giveBackDelaysMs;
    return g.at + delays[Math.min(g.count, delays.length) - 1]!;
  }

  // -- evaluation (modes.md §4) -------------------------------------------------------------------

  evaluate(s: SessionRec, at: number): void {
    if (s.startWaits != null) this.startPicked(s, at);
    if (s.continuedBy !== undefined) return;
    if (s.changing) return stepChange(this, s, at);
    const old = this.get(s.changeOf ?? "");
    if (s.changeOver !== true) this.evaluateOwn(s, at);
    else if (s.request === null && s.purged !== true && s.lease === null && s.mayStillRun == null) this.givenUp.add(s.sessionId);
    if (old !== null && s.changeOf !== undefined) this.evaluate(old, at); // what became of the new one is the old one's next step
  }

  private evaluateOwn(s: SessionRec, at: number): void {
    if (s.request !== null && s.request.state !== "pending" && s.request.state !== "starting") return;
    const l = s.lease;
    if (l !== null && l.status === "granted") return;
    if (l === null && s.leftover !== undefined) {
      if (newOneRuns(this, s, at)) return;
      delete s.leftover;
      this.store.save(s);
    }
    if (s.trustWait && l === null) {
      // The wait is about one device's list. When that one was removed, the next lists the folder on its own disk.
      const d = this.desired(s, at);
      if (d.kind === "device" && d.device.deviceId !== s.trustWait.deviceId) this.endTrustWait(s, at);
    }
    if (l !== null && l.revoke === null && this.host.devices.get(l.holderDeviceId)?.kind === "machine" && this.host.machine.budgetExceeded(at)) {
      this.revoke(s, "stop", this.busy(s) ? "turn_end" : "now", at);
      return;
    }
    this.sendAgentMode(s, at);
    if (s.uploadRequested === true && s.startWaits == null && !this.needsRunner(s)) {
      s.uploadRequested = false;
      this.store.save(s);
    }
    if (s.errorReason !== null || s.stickyPause !== null || !this.needsRunner(s)) return;
    const d = this.desired(s, at);
    if (l !== null) {
      const runs = this.host.orders.pick(l.holderDeviceId) === "runs";
      if (runs && d.kind === "device" && d.device.deviceId === l.holderDeviceId) this.deliver(s, at);
      // A server that stops begins no reply: a message that waits there for its project comes back into the queue (D-789).
      else if (!runs && s.currentTurn?.waits === true) this.revoke(s, "stop", "now", at);
      return;
    }
    if (d.kind === "wait") {
      this.requestUpload(s, d.from, at);
      if (d.device.kind === "machine" && this.host.machine.state(at) !== "ready") this.host.machine.ensureStarted(at);
      return;
    }
    if (d.kind !== "device") return;
    const device = d.device;
    if (at < this.brakedUntil(s, device.deviceId)) return;
    if (device.kind === "machine" && this.host.machine.state(at) !== "ready") {
      this.host.machine.ensureStarted(at);
      return;
    }
    if (!this.host.hub.connected(device.deviceId) || this.waitsFor(s, device.deviceId, device.instanceId, at) !== null) return;
    const reason: GrantReason =
      s.nextGrantReason ?? (s.request !== null ? "new_session" : this.cutReplyWaits(s) ? "handoff" : s.queue.length > 0 ? "prompt" : "handoff");
    this.grant(s, device, reason, at, { kind: this.grantKind(s, device) });
  }

  /**
   * handoff.md §5, §10 and A5: a session going to a laptop where a `lunafold claude` wrapper has it open is granted as
   * `tui`, and the wrapper restarts `claude -r <id>` in that terminal; else `acp`. The wrapper is the attached one or,
   * when a grant to another device cleared the attachment, the remembered `staleWrapper`: the laptop does not register
   * an unchanged session again, so the grant must not depend on a registration racing the previous holder's release.
   * Queued prompts reach a `tui` holder only through a wrapper with `prompt_injection` (modes.md §7), so without one a
   * session with prompts waiting gets `acp`. So does one whose cut reply has a message with anything but text.
   */
  private grantKind(s: SessionRec, device: StoredDevice): RunnerKind {
    if (s.request !== null || device.kind !== "laptop" || !this.wrapperOn(s, device)) return "acp";
    if (s.pendingContinuation?.prompt?.content.some((b) => b.type !== "text") === true) return "acp";
    return s.queue.length === 0 || device.capabilities.includes("prompt_injection") ? "tui" : "acp";
  }

  /**
   * A `lunafold claude` wrapper on `device` has the session open: the attached terminal or, when a grant to another
   * device cleared it, the remembered `staleWrapper` while the same daemon process (`hello.instanceId`) runs there.
   */
  private wrapperOn(s: SessionRec, device: StoredDevice): boolean {
    const a = s.attached;
    if (a !== null) return a.wrapped && a.deviceId === device.deviceId;
    const w = s.staleWrapper;
    return w != null && w.deviceId === device.deviceId && (w.instanceId ?? null) === device.instanceId;
  }

  evaluateAll(at: number): void {
    for (const s of this.store.list()) this.evaluate(s, at);
    this.allDirty = true;
  }

  /** Whether some session wants the machine now (modes.md §8, idle exit). */
  machineWanted(at: number): boolean {
    for (const s of this.store.list()) {
      if (!this.needsRunner(s) || s.errorReason !== null || s.stickyPause !== null) continue;
      const d = this.desired(s, at);
      if (d.kind !== "paused" && (d.device.kind === "machine" || (d.kind === "wait" && d.from.kind === "machine"))) return true;
    }
    return false;
  }

  machineLeases(): SessionRec[] {
    const m = this.host.devices.machine();
    return m === null ? [] : this.store.list().filter((s) => s.lease?.holderDeviceId === m.deviceId);
  }

  // -- alarm ----------------------------------------------------------------------------------------

  tick(at: number): void {
    for (const s of this.store.list()) {
      const l = s.lease;
      if (l !== null) {
        if (l.status === "granted" && at >= l.expiresAt) this.withdrawGrant(s, at, false);
        else if (l.status !== "granted" && at >= l.expiresAt) this.expire(s, at, "expired", "lease_expired");
        else if (at >= revokeEnds(l)) this.expire(s, at, "superseded", CONTINUATION_OF[l.revoke!.reason]);
      }
      if (s.mayStillRun != null && at >= s.mayStillRun.until) {
        s.mayStillRun = null;
        this.store.save(s);
      }
      const stale = s.queue.some((q) => q.state === "delivering" && q.deliveredAt === undefined && q.sentAt !== undefined && at >= q.sentAt + DEFAULTS.promptDeliveryAckTimeoutMs);
      if (stale) {
        this.requeueDelivering(s, s.lease?.holderDeviceId ?? null, true);
        this.touch(s, at);
      }
      for (const p of this.parts) p.tick?.(this, s, at);
      if (this.events.retain(s, at, currentOf(this, s).lastActivityAt)) this.touch(s, at);
    }
    this.evaluateAll(at);
  }

  /**
   * modes.md §5.1 (D-453): the session waits for the owner, for a laptop that sleeps or for a device with no open socket.
   * The owner, or that one's `hello`, `presence.awake` or registration, ends the wait, so it needs no alarm. A socket that
   * is open but silent does: it says nothing when it is heard again.
   */
  private waitsQuietly(s: SessionRec, at: number): boolean {
    if (s.errorReason !== null || s.stickyPause !== null) return true;
    const d = this.desired(s, at);
    if (d.kind !== "paused" || d.reason === "budget_exceeded") return false;
    if (d.reason === "open_in_stale_terminal" || d.reason === "agent_auth_missing" || d.reason === "agent_not_available") return true;
    const place = this.place(s);
    const p = d.reason === "state_unavailable" ? this.hasRest(s, place) : place;
    if (d.reason === "state_unavailable" && this.online(p, at)) return true; // it was asked: its registration says more
    return p === null || !p.awake || !this.host.hub.connected(p.deviceId);
  }

  nextDeadline(at: number): number | null {
    let next = Infinity;
    let needsPolling = false;
    for (const s of this.store.list()) {
      const l = s.lease;
      if (l !== null) {
        needsPolling = true;
        next = Math.min(next, l.expiresAt, revokeEnds(l));
      }
      if (s.mayStillRun != null) next = Math.min(next, s.mayStillRun.until);
      for (const p of this.parts) next = Math.min(next, p.next?.(this, s, at) ?? Infinity);
      if (s.changing) {
        next = Math.min(next, s.changing.until ?? Infinity);
        if (!changeRests(this, s)) needsPolling = true;
      }
      if (s.changeOver === true && s.request === null && s.purged !== true) needsPolling = true;
      for (const q of s.queue) if (q.state === "delivering" && q.deliveredAt === undefined && q.sentAt !== undefined) next = Math.min(next, q.sentAt + DEFAULTS.promptDeliveryAckTimeoutMs);
      if (l !== null || !(this.needsRunner(s) || s.startWaits != null) || this.waitsQuietly(s, at)) continue;
      const braked = this.brakedUntil(s, this.place(s)?.deviceId);
      if (at >= braked) needsPolling = true;
      else if (this.waiting(s)) next = Math.min(next, braked);
    }
    for (const d of this.host.devices.active()) if (d.closedAt !== null && at - d.closedAt < DEFAULTS.wsCloseGraceMs) next = Math.min(next, d.closedAt + DEFAULTS.wsCloseGraceMs);
    if (needsPolling) next = Math.min(next, at + DEFAULTS.presenceCheckIntervalMs);
    return next === Infinity ? null : next;
  }

  // -- viewers ----------------------------------------------------------------------------------------

  /** Sends sessions.changed / session.changed for changed sessions; returns whether any derived state changed. */
  flush(at: number): boolean {
    const ids = this.allDirty ? this.store.list().map((s) => s.sessionId) : [...this.dirty];
    let changedAny = false;
    const summaries: SessionSummary[] = [];
    for (const id of ids) {
      const s = this.store.get(id);
      if (s === null) continue;
      const d = this.derive(s, at);
      const changed =
        s.derived === null ||
        s.derived.state !== d.state ||
        s.derived.pausedReason !== d.pausedReason ||
        s.derived.where !== d.where ||
        s.derived.canSwitchToLaptop !== d.canSwitchToLaptop ||
        (s.derived.continueOn ?? null) !== d.continueOn ||
        (s.derived.canSetAgentMode ?? false) !== d.canSetAgentMode ||
        (s.derived.next ?? "none") !== d.next ||
        s.derived.projectId !== d.projectId ||
        JSON.stringify(s.derived.more) !== JSON.stringify(d.more);
      if (changed) {
        s.derived = d;
        this.store.save(s);
        changedAny = true;
      }
      if (!changed && !this.dirty.has(id)) continue;
      if (s.changeOf !== undefined || (s.changeOver === true && s.request === null)) continue; // the old session shows how the change is
      this.host.notify.session(this.asNews(s), d, at);
      if (s.request !== null) {
        if (changed) this.waitsChanged = true;
        continue;
      }
      summaries.push(summaryOf(s));
      this.host.hub.toSessionViewers(id, { type: "session.changed", session: this.detail(s) });
    }
    const removed = [...this.removed];
    if (this.host.sessionsOn && (summaries.length > 0 || removed.length > 0 || this.waitsChanged) && this.host.hub.hasViewers("sessions")) {
      const requests = this.waitsChanged ? { requests: this.waitingRequests(at) } : {};
      for (let i = 0; i < Math.max(summaries.length, 1); i += DEFAULTS.sessionsChangedPageMax) {
        this.host.hub.toViewers("sessions", { type: "sessions.changed", sessions: summaries.slice(i, i + DEFAULTS.sessionsChangedPageMax), removed: i === 0 ? removed : [], ...(i === 0 ? requests : {}) });
      }
    }
    if (removed.length > 0) changedAny = true;
    this.dirty.clear();
    this.removed.clear();
    this.waitsChanged = false;
    this.allDirty = false;
    return changedAny;
  }

  /**
   * The session as push knows it: a question that opened again rings no second time (stream.md §10), and a folder that waits
   * for a change of the agent waits for the new one.
   */
  private asNews(s: SessionRec): SessionRec {
    const again = s.reopened ?? [];
    const news = <T extends { requestId: string }>(list: T[]) => list.filter((p) => !again.includes(p.requestId));
    const next = s.changing ? newOne(this, s.changing.to) : null;
    const asks = next?.trustWait ? { agent: next.agent, trustWait: next.trustWait } : {};
    return { ...s, permissions: news(s.permissions), elicitations: news(s.elicitations), ...asks };
  }

  /** The sessions of changes that were given up, whose agents are gone: their files are to go now. */
  takeGivenUp(): SessionRec[] {
    const out = [...this.givenUp].flatMap((id) => this.get(id) ?? []);
    this.givenUp.clear();
    return out;
  }

  /** The sessions of `agent` that work now, a change to it with them; each is the one that a person sees. */
  usersOf(agent: string): string[] {
    return this.sessions().filter((s) => (s.agent === agent && s.lease !== null && this.replying(s)) || (s.changing != null && s.agentChange?.agent === agent)).map((s) => s.sessionId);
  }

  /** The owner removed `agent`: what holds a session of it and does nothing lets it go. */
  endIdle(agent: string, at: number): void {
    for (const s of this.store.list()) if (s.agent === agent) this.revoke(s, "stop", "now", at);
  }

  /** First sessions.changed pages after a subscribe: all non-archived sessions (CR-27), and the requests that wait or failed. */
  snapshot(at: number): OutMsg[] {
    if (!this.host.sessionsOn) return [{ type: "sessions.changed", sessions: [], removed: [], snapshot: { done: true } }]; // a page waits for it
    const list = this.sessions()
      .filter((s) => !s.archived)
      .map((s) => {
        s.derived = this.derive(s, at);
        return summaryOf(s);
      })
      .sort((a, b) => b.lastActivityAt - a.lastActivityAt);
    const out: OutMsg[] = [];
    const max = DEFAULTS.sessionsChangedPageMax;
    const pages = Math.max(1, Math.ceil(list.length / max));
    for (let p = 0; p < pages; p++) {
      const done = p === pages - 1;
      out.push({ type: "sessions.changed", sessions: list.slice(p * max, (p + 1) * max), removed: [], snapshot: { done }, ...(done ? { requests: this.waitingRequests(at) } : {}) });
    }
    return out;
  }
}
