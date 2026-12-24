// Session registry, desired runner, leases and the prompt queue (modes.md §3–§7, §9; stream.md §8.5).
import {
  DEFAULT_SESSION_MODE,
  DEFAULTS,
  type CanonicalEvent,
  type CanonicalEventInput,
  type ContinuationReason,
  type ErrorBody,
  type GrantReason,
  type PausedReason,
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
import { isRecord } from "../../lib/json.ts";
import { sha256HexSync } from "../../lib/sha256.ts";
import type { Db } from "../db.ts";
import type { Devices, StoredDevice } from "../devices.ts";
import { AGENT_NS, type FilesEngine } from "../files/engine.ts";
import type { Projects } from "../files/projects.ts";
import { inSubtree } from "../files/tree.ts";
import type { Hub, OutMsg } from "../hub.ts";
import type { Machine } from "../machine.ts";
import type { Notify } from "../notify/notify.ts";
import { asksFirst, checksYes, needsYes, noteYesAnswer, yesCovers } from "../owner-yes.ts";
import { FolderTrustRecords } from "../trust.ts";
import { sealsNow, type Values } from "../values.ts";
import type { Warnings } from "../warnings.ts";
import { Events } from "./events.ts";
import { detailOf, leaseView, reportMode, SessionStore, stripQueue, summaryOf, type SessionRec } from "./model.ts";

export interface SessionsHost {
  readonly db: Db;
  readonly hub: Hub;
  readonly devices: Devices;
  readonly machine: Machine;
  readonly files: FilesEngine;
  readonly projects: Projects;
  readonly warnings: Warnings;
  readonly notify: Notify;
  readonly values: Values;
  settings(): Settings;
  statusChanged(): void;
}

/**
 * `wait` (modes.md §4): the machine is the runner, but the laptop holding a `metadata` session's state uploads it first.
 * `paused` has the device that would run it and cannot, where that is the reason.
 */
export type Desired =
  | { kind: "device"; device: StoredDevice }
  | { kind: "paused"; reason: PausedReason; device?: StoredDevice }
  | { kind: "wait"; device: StoredDevice };
type Derived = NonNullable<SessionRec["derived"]>;

const BUSY = new Set(["running", "awaiting_permission"]);
const ERROR_REASONS = new Set(["resume_failed", "session_not_found", "sync_timeout", "agent_start_failed", "agent_crashed", "install_failed", "create_failed", "internal"]);
const CLOSED_INPUTS_MAX = 500;
const TURN_PROMPTS_MAX = 8;

const paused = (reason: PausedReason, device?: StoredDevice): Desired => ({ kind: "paused", reason, ...(device === undefined ? {} : { device }) });
const target = (device: StoredDevice): Desired => ({ kind: "device", device });
const authMissing = (d: StoredDevice, agent: string) => d.agents.some((a) => a.agent === agent && a.kind === "none");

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

export class Sessions {
  readonly store: SessionStore;
  readonly events: Events;
  /** Folder trust records (agents.md §3.9, D-344): their digests go with `session.create` and `lease.granted`. */
  readonly trust: FolderTrustRecords;
  readonly projects: Projects;
  private dirty = new Set<string>();
  private removed = new Set<string>();
  private allDirty = false;
  /** The list of requests that wait, or that failed, changed since the last flush (`sessions.changed.requests`). */
  waitsChanged = false;
  /** Live ephemeral batches per session (stream.md §8.1): memory only, lost on hibernation. */
  private ring = new Map<string, { at: number; count: number; msg: OutMsg }[]>();

  constructor(private readonly host: SessionsHost) {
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
  }

  // -- lookup ---------------------------------------------------------------------------------

  get(id: string): SessionRec | null {
    return this.store.get(id);
  }

  /** A registered session (not a web `req_…` request); `404 session_not_found` otherwise. */
  require(id: string): SessionRec {
    const s = this.store.get(id);
    if (s === null || s.request !== null) throw new FilesError("session_not_found", "no such session", { sessionId: id });
    return s;
  }

  sessions(): SessionRec[] {
    return this.store.list().filter((s) => s.request === null);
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

  dropOutboxWhere(deviceId: string, pred: (m: OutMsg) => boolean): void {
    this.host.hub.dropWhere(deviceId, pred);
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
    if (s.queue.some((q) => JSON.stringify(q.content).includes(sha256))) return true;
    return this.events.referencesBlob(sid, sha256);
  }

  // -- presence -------------------------------------------------------------------------------

  online(d: StoredDevice | null, at: number): boolean {
    return d !== null && d.revokedAt === null && this.host.hub.online(d.deviceId, d.closedAt, at);
  }

  present(d: StoredDevice | null, at: number): boolean {
    return d !== null && d.kind === "laptop" && d.awake && this.online(d, at);
  }

  homeLaptop(s: SessionRec): StoredDevice | null {
    const h = s.homeLaptopId === null ? null : this.host.devices.get(s.homeLaptopId);
    if (h !== null && h.revokedAt === null && h.kind === "laptop") return h;
    return this.host.devices.primaryLaptop();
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

  needsRunner(s: SessionRec): boolean {
    // The owner picked the laptop: it gets the session also when nothing waits, for its terminal (handoff.md §5).
    if (s.request === null && s.nextGrantReason === "bring_back") return true;
    if (s.trustWait) return false; // granted to no one until the owner trusts its folder (D-344, D-348)
    return s.request?.state === "starting" || this.waiting(s) || (s.request === null && this.busy(s));
  }

  /** A pending request, a queued prompt or a cut reply waits for a runner. */
  private waiting(s: SessionRec): boolean {
    return s.request !== null ? s.request.state === "pending" : s.queue.length > 0 || s.pendingContinuation?.needed === true;
  }

  /** The device of the session's place (modes.md §1): the machine, or its home laptop. Null when there is none. */
  place(s: SessionRec): StoredDevice | null {
    return s.staysInCloud === true ? this.host.devices.machine() : this.homeLaptop(s);
  }

  /** The device that has the conversation of a `metadata` session on its disk (state.md §13.3). */
  private stateOwner(s: SessionRec): StoredDevice | null {
    return this.host.devices.get(s.registeredByDeviceId ?? s.homeLaptopId ?? "");
  }

  /** Only a pick of the owner, and what a pick started, puts a session somewhere (D-450). */
  put(s: SessionRec, d: StoredDevice): void {
    s.staysInCloud = d.kind === "machine";
    if (d.kind === "laptop") s.homeLaptopId = d.deviceId;
  }

  /** The session runs at its place, or waits for it (modes.md §4). */
  desired(s: SessionRec, at: number): Desired {
    if (s.staysInCloud === true) return this.machineTarget(s, at);
    const home = this.homeLaptop(s);
    if (home === null || !this.present(home, at)) return paused("laptop_away");
    const tui = s.lease?.kind === "tui" && s.lease.holderDeviceId === home.deviceId;
    if (s.attached?.deviceId === home.deviceId && !s.attached.wrapped && !tui) return paused("open_in_stale_terminal");
    return authMissing(home, s.agent) ? paused("agent_auth_missing", home) : target(home);
  }

  /** Why `d` cannot take the session if the owner picks it now (modes.md §4.1); null when it can. */
  refuses(s: SessionRec, d: StoredDevice, at: number): PausedReason | null {
    if (d.kind === "laptop") {
      if (!this.present(d, at)) return "laptop_away";
      // Only another laptop has the conversation; a removed one may be this laptop before its recovery.
      const has = s.request === null && s.lease === null && s.stateSync === "metadata" ? this.stateOwner(s) : null;
      return has?.kind === "laptop" && has.revokedAt === null && has.deviceId !== d.deviceId ? "state_unavailable" : null;
    }
    const t = this.machineTarget(s, at, true);
    return t.kind === "paused" ? t.reason : null;
  }

  /**
   * modes.md §4.1 (D-452): the owner picks the device the session runs on, one that refuses() cleared. A reply that runs
   * elsewhere ends there first (`turn_end`), or is cut now and goes on here. False when the session is there already.
   */
  pick(s: SessionRec, d: StoredDevice, when: "now" | "turn_end", at: number): boolean {
    const l = s.lease;
    const held = l?.holderDeviceId === d.deviceId;
    if (this.place(s)?.deviceId === d.deviceId && (l === null || held)) return false;
    this.put(s, d);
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
      // A reply counts from its prompt's delivery and its `turn.started`, before the holder reports `running`.
      const replying = this.busy(s) || s.currentTurn !== null || s.queue.some((q) => q.state === "delivering");
      this.revoke(s, d.kind === "laptop" ? "bring_back" : "owner", replying ? when : "now", at, d.deviceId);
    }
    const keeps = held && s.lease?.revoke === null;
    s.nextGrantReason = d.kind === "laptop" && !keeps ? "bring_back" : null;
    this.asked(s, at);
    // The laptop that has the conversation may sleep by the time a prompt needs it.
    if (d.kind === "machine" && s.request === null && s.stateSync === "metadata") this.requestUpload(s, at);
    return true;
  }

  /** A person asked for the session to run (a start, a prompt, a pick, a retry): a machine the owner stopped starts for it. */
  asked(s: SessionRec, at: number): void {
    if (s.staysInCloud === true) this.host.machine.askedFor(at);
    this.touch(s, at);
    this.evaluate(s, at);
  }

  /** `picked`: whether it could take the session if the owner picked it, which also starts a machine he stopped. */
  private machineTarget(s: SessionRec, at: number, picked = false): Desired {
    const m = this.host.machine;
    const device = this.host.devices.machine();
    if (!m.configured() || device === null) return paused("machine_not_configured");
    const state = m.state(at);
    if (state === "failed") return paused("machine_start_failed", device);
    if (state === "offline" || (!picked && m.stoppedByOwner(at))) return paused("machine_offline");
    if (s.request === null && s.stateSync === "metadata") {
      if (!this.online(this.stateOwner(s), at)) return paused("state_unavailable");
      return { kind: "wait", device };
    }
    if (m.budgetExceeded(at)) return paused("budget_exceeded", device);
    if (authMissing(device, s.agent)) return paused("agent_auth_missing", device);
    return target(device);
  }

  derive(s: SessionRec, at: number): Derived {
    const l = s.lease;
    // modes.md §3.1: where it runs, else its place. `next`: where its next reply runs.
    const place: Where = s.staysInCloud === true ? "cloud" : "laptop";
    const where = l !== null ? this.deviceWhere(l.holderDeviceId) : place === "laptop" && s.lastHolderDeviceId === null ? "none" : place;
    const next = l !== null ? where : place;
    const project = s.request === null ? { projectId: this.projects.idOf(s, at) } : {};
    // stream.md §7.1 (D-143): only a session that is not moving, paused or in error can take a mode change.
    const settled = new Set<SessionState>(["idle", "running", "awaiting_permission"]);
    const other = s.staysInCloud === true ? this.homeLaptop(s) : this.host.devices.machine();
    const takes = () => other !== null && this.refuses(s, other, at) === null;
    const out = (state: SessionState, pausedReason: PausedReason | null = null): Derived => ({
      state,
      pausedReason,
      where,
      canSwitchToLaptop: s.staysInCloud === true && takes(),
      continueOn: state === "paused" && takes() ? other!.deviceId : null,
      canSetAgentMode: settled.has(state) && this.agentModeRunner(s) !== null,
      next,
      ...project,
    });
    if (s.errorReason !== null) return out("error");
    // A pick moves it and its old place still holds it, perhaps until the reply ends there (modes.md §4.1).
    if (l !== null && (l.revoke?.reason === "bring_back" || l.revoke?.reason === "owner")) return out("handoff");
    if (s.trustWait && this.waiting(s)) return out("paused", "trust_needed");
    if (this.needsRunner(s)) {
      if (s.stickyPause !== null) return out("paused", s.stickyPause);
      const d = this.desired(s, at);
      if (d.kind === "paused") return out("paused", d.reason);
      if (l === null || l.status !== "active" || !s.holderReported) return out("handoff");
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
    this.touch(s, at);
  }

  /** The owner trusted the folder, sent a new prompt, cancelled or picked another device: whoever runs it lists it again. */
  endTrustWait(s: SessionRec, at: number): void {
    if (!s.trustWait) return;
    s.trustWait = null;
    if (s.request !== null) this.waitsChanged = true;
    this.touch(s, at);
  }

  /** What a session or request that waits for its folder shows the owner; undefined for any other. */
  trustCard(s: SessionRec): TrustCard | undefined {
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

  /** A web session request could not become a session: it stays in the list until its owner closes it (files-api.md §10.3). */
  failRequest(s: SessionRec, error: ErrorBody, at: number): void {
    Object.assign(s.request!, { state: "failed", error, updatedAt: at });
    this.waitsChanged = true;
    this.touch(s, at);
  }

  /**
   * `sessions.changed.requests` (stream.md §6): every request that waits, for its owner or for its device, or that failed
   * and was not closed since. One that failed before its ring was there (an older router) is no news any more.
   */
  private waitingRequests(at: number): SessionRequest[] {
    return this.store
      .list()
      .filter((s) => (s.request?.state === "pending" ? this.derive(s, at).state === "paused" : s.request?.state === "failed" && this.host.notify.isOpen(`error:${s.sessionId}`)))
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

  /** Current heads as a ResumeFrom (modes.md §5.2 step 1). */
  heads(s: SessionRec): ResumeFrom {
    const files = this.host.files;
    const agent = files.nsRow(AGENT_NS);
    const space = files.nsRow(s.spaceId);
    const t = agent === null ? null : files.tree.get(AGENT_NS, `sessions/${s.sessionId}/transcript.jsonl`);
    return {
      agentSeq: agent?.head_seq ?? 0,
      spaceSeqs: space === null ? {} : { [space.id]: space.head_seq },
      transcript: t !== null && t.kind === "file" ? { version: t.version, size: t.size, contentId: t.contentId ?? "" } : null,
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
        s.currentTurn = { turnId, startedAt: e.ts, promptId };
        // The owner goes on in his terminal after a sign-in that failed there: this reply shows whether it works now.
        if (s.stickyPause === "agent_auth_failed") s.stickyPause = null;
        // D-143: a reply started in the picked mode, so the transcript carries it from here on.
        if (s.agentModeWish?.state === "applied" && s.agentModeWish.epoch === e.epoch) s.agentModeWish = null;
        if (promptId !== null) {
          const i = s.queue.findIndex((q) => q.promptId === promptId);
          if (i >= 0) {
            s.turnPrompts[turnId] = stripQueue(s.queue[i]!);
            s.queue.splice(i, 1);
            const keys = Object.keys(s.turnPrompts);
            for (const k of keys.slice(0, Math.max(0, keys.length - TURN_PROMPTS_MAX))) delete s.turnPrompts[k];
          }
        }
        this.host.notify.replyStarted(s, e);
        break;
      }
      case "turn.ended": {
        this.host.notify.replyEnded(s, e, at);
        const turnId = String(d["turnId"] ?? "");
        if (s.currentTurn?.turnId === turnId) s.currentTurn = null;
        const err = d["error"] as { code?: unknown } | null | undefined;
        if (err?.code === "agent_auth_failed") {
          // CR-18: the turn's prompt goes back to the head of the queue; the session pauses until the credential works.
          const prompt = s.turnPrompts[turnId];
          if (prompt !== undefined && !s.queue.some((q) => q.promptId === prompt.promptId)) s.queue.unshift({ ...prompt, state: "queued" });
          s.stickyPause = "agent_auth_failed";
        }
        delete s.turnPrompts[turnId];
        this.ring.delete(s.sessionId);
        break;
      }
      case "session.error": {
        const err = d["error"] as { code?: unknown; message?: unknown; details?: unknown } | undefined;
        const limit = isRecord(err?.details) ? err.details["limitName"] : undefined;
        if (err?.code === "insufficient_storage" && limit === "machineSpaceMaxPercent") {
          // CR-15: the holder releases with its continuation; the session waits for a retry or a pick.
          s.stickyPause = "space_too_large";
          break;
        }
        const code = typeof err?.code === "string" && ERROR_REASONS.has(err.code) ? err.code : "internal";
        s.errorReason = code;
        s.errorMessage = typeof err?.message === "string" ? err.message.slice(0, 1000) : null;
        break;
      }
      case "acp.update": {
        const u = d["update"] as Record<string, unknown>;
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
      s.agentModeWish = { agentModeId: asksFirst(now) ? now : DEFAULT_SESSION_MODE, at, epoch: null, state: "waiting", laptopOk: true };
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
    if (mode !== null && asksFirst(mode)) {
      // The laptop sets it with this grant, so it needs no `session.set_mode` there; the first reply in it ends the wish.
      if (w === null) s.agentModeWish = { agentModeId: mode, at, epoch: s.epoch, state: "applied", laptopOk: true };
    } else if (mode !== (s.laptopModeId ?? null) && !yesCovers(this.host, s.agent)) ask();
  }

  grant(s: SessionRec, device: StoredDevice, reason: GrantReason, at: number, opts: { kind?: RunnerKind; activeInstance?: string | null } = {}): void {
    const prev = s.lastHolderDeviceId;
    const continued = s.pendingContinuation?.needed === true;
    const active = opts.activeInstance !== undefined;
    this.endTrustWait(s, at);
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
          ? { type: "session.create", requestId: s.sessionId, agent: s.agent, spaceId: s.spaceId, cwd: s.cwd, agentModeId: s.request.agentModeId ?? DEFAULT_SESSION_MODE, lease, prompt: s.request.prompt, ...withTrust }
          : { type: "lease.granted", lease, reason, resumeFrom: s.resumeFrom, continuation: s.pendingContinuation, session: summaryOf(s, true), ...withTrust, ...picked };
      if (s.request !== null) {
        s.request.state = "starting";
        s.request.updatedAt = at;
      }
      s.lease.grantMsgId = this.host.hub.push(device.deviceId, msg);
    }
    if (s.request === null && (prev !== device.deviceId || continued)) {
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
    });
    if (when === "now") this.closeInputs(s);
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

  closeInputs(s: SessionRec): void {
    const ids = [...s.permissions.map((p) => p.requestId), ...s.elicitations.map((p) => p.requestId)];
    if (ids.length === 0) return;
    s.closedInputs = [...s.closedInputs, ...ids].slice(-CLOSED_INPUTS_MAX);
    s.permissions = [];
    s.elicitations = [];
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
    if (this.busy(s) || (l.kind === "acp" && s.currentTurn !== null)) {
      const turnId = s.currentTurn?.turnId ?? null;
      if (turnId !== null) this.emit(s, "turn.ended", `turn:${turnId}:end`, { turnId, stopReason: "lease_lost", error: null }, at);
      for (const p of s.permissions) {
        this.emit(s, "permission.resolved", `perm:${p.requestId}:resolved`, { requestId: p.requestId, outcome: { outcome: "cancelled" }, by: "router", principal: null }, at);
      }
      for (const p of s.elicitations) {
        this.emit(s, "elicitation.resolved", `elic:${p.requestId}:resolved`, { requestId: p.requestId, response: { action: "cancel" }, by: "router", principal: null }, at);
      }
      s.pendingContinuation = {
        needed: true,
        reason,
        turnState: s.holderState === "awaiting_permission" ? "awaiting_permission" : "mid_turn",
        turnId,
        cutAt: at,
        fromDeviceId: holder,
      };
      s.lostEpochs = [...s.lostEpochs, l.epoch].slice(-20);
      s.currentTurn = null;
      if (lost === "expired") this.host.notify.cut(holder, at + DEFAULTS.notifyDelayMs, at);
    } else if (s.queue.some((q) => q.state === "delivering" && q.deliveredEpoch === l.epoch)) {
      s.pendingContinuation = { needed: true, reason, turnState: "unknown", turnId: null, cutAt: at, fromDeviceId: holder };
      if (lost === "expired") this.host.notify.cut(holder, at + DEFAULTS.notifyDelayMs, at);
    }
    this.closeInputs(s);
    this.requeueDelivering(s, holder);
    this.host.hub.dropWhere(holder, (m) => m["sessionId"] === s.sessionId && (m["epoch"] === l.epoch || (m["lease"] as { epoch?: number } | undefined)?.epoch === l.epoch));
    s.resumeFrom = null;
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

  /** modes.md §4: `session.upload_request {scope: resume}` to the laptop holding the state, once per need. */
  private requestUpload(s: SessionRec, at: number): void {
    if (s.uploadRequested === true) return;
    const owner = s.registeredByDeviceId ?? s.homeLaptopId;
    if (owner === null || !this.host.hub.connected(owner)) return;
    this.host.hub.push(owner, { type: "session.upload_request", sessionId: s.sessionId, scope: "resume" });
    s.uploadRequested = true;
    this.touch(s, at);
  }

  // -- evaluation (modes.md §4) -------------------------------------------------------------------

  evaluate(s: SessionRec, at: number): void {
    if (s.request !== null && s.request.state !== "pending" && s.request.state !== "starting") return;
    const l = s.lease;
    if (l !== null && l.status === "granted") return;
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
    if (s.uploadRequested === true && !this.needsRunner(s)) {
      s.uploadRequested = false;
      this.store.save(s);
    }
    if (s.errorReason !== null || s.stickyPause !== null || !this.needsRunner(s)) return;
    const d = this.desired(s, at);
    if (l !== null) {
      if (d.kind === "device" && d.device.deviceId === l.holderDeviceId) this.deliver(s, at);
      return;
    }
    if (d.kind === "wait") {
      this.requestUpload(s, at);
      if (this.host.machine.state(at) !== "ready") this.host.machine.ensureStarted(at);
      return;
    }
    if (d.kind !== "device") return;
    const device = d.device;
    if (device.kind === "machine" && this.host.machine.state(at) !== "ready") {
      this.host.machine.ensureStarted(at);
      return;
    }
    if (!this.host.hub.connected(device.deviceId) || this.waitsFor(s, device.deviceId, device.instanceId, at) !== null) return;
    const reason: GrantReason =
      s.nextGrantReason ?? (s.request !== null ? "new_session" : s.pendingContinuation?.needed === true ? "handoff" : s.queue.length > 0 ? "prompt" : "handoff");
    this.grant(s, device, reason, at, { kind: this.grantKind(s, device) });
  }

  /**
   * handoff.md §5, §10 and A5: a session going to a laptop where a `lunafold claude` wrapper has it open is granted as
   * `tui`, and the wrapper restarts `claude -r <id>` in that terminal; else `acp`. The wrapper is the attached one or,
   * when a grant to another device cleared the attachment, the remembered `staleWrapper`: the laptop does not register
   * an unchanged session again, so the grant must not depend on a registration racing the previous holder's release.
   * Queued prompts reach a `tui` holder only through a wrapper with `prompt_injection` (modes.md §7), so without one a
   * session with prompts waiting gets `acp`.
   */
  private grantKind(s: SessionRec, device: StoredDevice): RunnerKind {
    if (s.request !== null || device.kind !== "laptop" || !this.wrapperOn(s, device)) return "acp";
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
      if (d.kind === "wait" || (d.kind === "device" && d.device.kind === "machine")) return true;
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
      if (this.events.retain(s, at)) this.touch(s, at);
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
    if (d.reason === "open_in_stale_terminal" || d.reason === "agent_auth_missing") return true;
    const p = d.reason === "state_unavailable" ? this.stateOwner(s) : this.place(s);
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
      for (const q of s.queue) if (q.state === "delivering" && q.deliveredAt === undefined && q.sentAt !== undefined) next = Math.min(next, q.sentAt + DEFAULTS.promptDeliveryAckTimeoutMs);
      if (l === null && this.needsRunner(s) && !this.waitsQuietly(s, at)) needsPolling = true;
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
        s.derived.projectId !== d.projectId;
      if (changed) {
        s.derived = d;
        this.store.save(s);
        changedAny = true;
      }
      if (!changed && !this.dirty.has(id)) continue;
      this.host.notify.session(s, d, at);
      if (s.request !== null) {
        if (changed) this.waitsChanged = true;
        continue;
      }
      summaries.push(summaryOf(s));
      this.host.hub.toSessionViewers(id, { type: "session.changed", session: this.detail(s) });
    }
    const removed = [...this.removed];
    if ((summaries.length > 0 || removed.length > 0 || this.waitsChanged) && this.host.hub.hasViewers("sessions")) {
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

  /** First sessions.changed pages after a subscribe: all non-archived sessions (CR-27), and the requests that wait or failed. */
  snapshot(at: number): OutMsg[] {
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
