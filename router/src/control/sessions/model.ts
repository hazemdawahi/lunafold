// Session registry records and their views (stream.md §7; modes.md §3, §5.1).
import type {
  AgentChange,
  Continuation,
  ErrorBody,
  GrantReason,
  Lease,
  PausedReason,
  PendingElicitation,
  PendingPermission,
  QueuedPrompt,
  RelPath,
  ResumeFrom,
  RevokeReason,
  SessionDetail,
  SessionState,
  SessionSummary,
  TerminalAsk,
  TrustItem,
} from "../../../../contracts/ts/src/index.ts";
import { DEFAULT_SESSION_MODE, OWNER_YES_MODES } from "../../../../contracts/ts/src/index.ts";
import type { Db } from "../db.ts";
import { FIRST_AGENT } from "../settings.ts";

export interface LeaseRec extends Omit<Lease, "sessionId"> {
  /** `heardAt`: the holder's ack, from which its deadline counts (modes.md §5.6). `to`: the device the owner picked. */
  revoke: { reason: RevokeReason; when: "now" | "turn_end"; sentAt: number; heardAt?: number; to?: string } | null;
  /** Outbox message id of the grant (acked → active). */
  grantMsgId: string | null;
  /** The device asked for it (`lease.request`), so nobody told it of a cut reply that waits; absent for a grant. */
  asked?: true;
}

/**
 * The message of a reply (modes.md §7, D-604), until the stored conversation has it. `first`: the reply that first began with
 * it (absent in records written before it existed: the reply it is held under). `ended`: its reply was `cut`; or it was an
 * `other` one, an older reply that went on or one whose agent crashed, and the holder did not say `idle` since; or the
 * message is `done`, and what is stored is still the conversation of `version`. `saved`: its copy came from what is stored.
 */
export type HeldPrompt = QueuedPrompt & { first?: string; ended?: "cut" | "other" | "done"; version?: number; saved?: true };

export interface SessionRec {
  sessionId: string;
  /** A web `POST /v1/sessions` request waiting for its agent session (keyed by `req_…`). */
  request: {
    requestId: string;
    state: "pending" | "starting" | "created" | "failed" | "cancelled";
    prompt: QueuedPrompt | null;
    agentModeId: string | null;
    /**
     * The request passed what a laptop asks for its mode, as in `agentModeWish`; without it, as in records written before
     * it existed, a laptop starts the session in the mode that asks.
     */
    laptopOk: boolean;
    error: ErrorBody | null;
    /** The agent's session id once `session.register {requestId}` arrived. */
    sessionId: string | null;
    createdAt: number;
    updatedAt: number;
  } | null;
  agent: string;
  spaceId: string;
  cwd: string;
  /** The folder the session was started in, and when (state.md §17.4); absent in records from before projects (`homeOf`). */
  home?: { cwd: string; at: number };
  agentTitle: string | null;
  customTitle: string | null;
  errorReason: string | null;
  errorMessage: string | null;
  /** Sticky pause reasons set by events (input_timeout, agent_auth_failed, open_in_stale_terminal). */
  stickyPause: PausedReason | null;
  kind: "tui" | "acp" | null;
  epoch: number;
  lease: LeaseRec | null;
  lastHolderDeviceId: string | null;
  holderReported: boolean;
  holderState: "idle" | "running" | "awaiting_permission" | null;
  holderInstanceId: string | null;
  /**
   * modes.md §5.6 (D-401): the holder of a lease that ended without its word may still run the session until then, so it
   * is granted to no other process before `until`. `bootId` is the system it ran on (`hello.bootId`). Absent in records
   * written before it existed (none).
   */
  mayStillRun?: { deviceId: string; instanceId: string | null; bootId: string | null; epoch: number; until: number } | null;
  /** The cut reply, with its message, until a holder dealt with it (modes.md §5.2, D-603). */
  pendingContinuation: Continuation | null;
  /**
   * The laptop that was its place was removed while a cut reply waited for it, and no message. It goes on at its new
   * place when a person asks for it, and never by itself. Absent for any other session.
   */
  waitsForPerson?: true;
  /**
   * modes.md §5.2 (D-606): how often in a row `deviceId` gave the session back without any `session.state`, and when it did
   * last. Absent in records written before it existed (none).
   */
  giveBacks?: { deviceId: string; count: number; at: number } | null;
  resumeFrom: ResumeFrom | null;
  registeredByDeviceId: string | null;
  homeLaptopId: string | null;
  attached: { deviceId: string; kind: "tui"; wrapped: boolean; since: number; pid: number | null } | null;
  /**
   * A wrapped terminal (`lunafold claude`) whose attachment a grant to another device cleared (modes.md §5.2 item 6), with
   * the `hello.instanceId` its laptop had then. The wrapper can still take the session back, so a grant to its laptop is
   * `tui` (handoff.md §5) until that laptop registers the session again or connects as another daemon process (its
   * wrappers register with the new process, or are gone); absent in records written before it existed.
   */
  staleWrapper?: { deviceId: string; pid: number | null; instanceId?: string | null } | null;
  /** `first`: of a message that a failed sign-in put back, or that waited for its project, the reply that first had it (D-604, D-966). */
  queue: (QueuedPrompt & { sentAt?: number; msgId?: string; first?: string })[];
  permissions: PendingPermission[];
  elicitations: PendingElicitation[];
  /** Inputs closed by a lease change: later answers get `409 input_closed` (CR-30). */
  closedInputs: string[];
  /** Questions that opened again since the holder refused the answer (D-607): they rang once. Absent: none. */
  reopened?: string[];
  /**
   * `goesOn`: the reply has the source `continuation`. `stopped`: the owner stopped it. `waits`: its agent has nothing of its
   * message yet, which stays in the queue and waits for its project (D-789). Absent for any other.
   */
  currentTurn: { turnId: string; startedAt: number; promptId: string | null; goesOn?: true; stopped?: true; waits?: true } | null;
  /**
   * The message of the reply that runs, by its turn; `""` when the holder said `running` before the reply's start came. And
   * that of the reply before it, while what is stored may lack it.
   */
  turnPrompts: Record<string, HeldPrompt>;
  /** A new session whose agent had no message yet, so that there may be no conversation (D-789). Absent for any other. */
  wordless?: true;
  lastSeq: number;
  oldestSeq: number;
  eventBytes: number;
  lostEpochs: number[];
  stateSync: "metadata" | "partial" | "full";
  stateBytes: number | null;
  /** The device that has a part of the session which the hub lacks, by its own word (stream.md §7.5). */
  behind?: string | null;
  /** With `behind`: that part is files of the project alone, and the conversation is all there. */
  filesOnly?: boolean;
  /** Its last holder let go without a word that the conversation is stored, and has not registered the session since. */
  unheard?: true;
  /** The server that the owner picked while it was off: it starts once the hub has all of the session (modes.md §8.1). Absent: none. */
  startWaits?: string | null;
  /** `session.upload_request` went out for the current need (modes.md §4); absent in records written before it existed. */
  uploadRequested: boolean;
  /** When it went out; 0 once the device answered with an error. Absent in records written before it existed. */
  uploadAskedAt?: number;
  pinned: boolean;
  archived: boolean;
  createdAt: number | null;
  updatedAt: number;
  lastActivityAt: number;
  createdFrom: string | null;
  usage: { used: number; size: number; costUsd: number | null } | null;
  agentModeId: string | null;
  agentModes: unknown;
  availableCommands: unknown;
  configOptions: unknown;
  /** Last cumulative `usage_update.cost.amount` seen (API spend deltas, modes.md §11). */
  costSeen: number;
  /**
   * files-api.md §10.9 (D-143): the mode the owner picked for the running session. `sent` in `epoch` waits for that
   * holder's answer; `applied` there until a reply starts in it (its transcript then carries the mode); `skipped` when
   * that holder lets the session go, or changes the mode by itself since the owner's yes ended. Each new epoch sends it
   * again, before any prompt. `laptopOk`: the request passed what a laptop asks for the mode (auth.md §4.4: a mode in
   * which the agent asks first, the step-up or the owner's yes); a wish without it is not sent to a laptop. Absent in
   * records written before it existed (none).
   */
  agentModeWish?: { agentModeId: string; at: number; epoch: number | null; state: "waiting" | "sent" | "applied" | "skipped"; laptopOk: boolean } | null;
  /**
   * modes.md §6.1 (D-374): the mode among OWNER_YES_MODES that the owner picked for this session, set by his two routes
   * only; a grant names it. What a device reports can end it, never make it. A wish for one of these modes always has
   * it beside it: a grant that did not name the mode would open an agent that cannot take the wish. Absent in records
   * written before it existed (none).
   */
  pickedModeId?: string | null;
  /**
   * modes.md §6.1 (D-376): he put the session into Plan over that pick, and neither his answer to the plan's question nor
   * his next pick led out of it yet; the agent's own word never does (`reportMode`). Absent in records written before it
   * existed (false).
   */
  planned?: boolean;
  /**
   * The kind of device the pick was made for, "laptop" also once the owner moved the session there himself. A laptop does
   * not get one made for a machine that ran the session (D-374, carryModes).
   */
  pickedOn?: "laptop" | "machine";
  /**
   * auth.md §4.4 (D-378): the mode that approves by itself in which a laptop may go on with the session after a machine
   * ran it: the one it left a laptop in, or one whose request passed what a laptop asks. In any other such mode a laptop
   * goes on in the mode that asks, unless the owner's yes stands. Absent in records written before it existed (none).
   */
  laptopModeId?: string | null;
  /**
   * Derived state, kept for change detection (`canSetAgentMode`, `continueOn`, `next` and `projectId` are absent in
   * records written before they existed). `next`: where the next reply runs.
   */
  derived: {
    state: SessionState;
    pausedReason: PausedReason | null;
    where: "laptop" | "cloud" | "none";
    canSwitchToLaptop: boolean;
    continueOn?: string | null;
    canSetAgentMode?: boolean;
    next?: "laptop" | "cloud" | "none";
    projectId?: string;
    /** What the parts add to the summary (parts.ts); absent when they add nothing. */
    more?: Partial<SessionSummary>;
  } | null;
  /** Reason for the next grant when the owner asked for it: `bring_back` (a pick of a laptop) or `retry`. */
  nextGrantReason: GrantReason | null;
  /** The session's place (modes.md §1, D-450), set by the owner's picks: true is the machine, false or absent its home laptop. */
  staysInCloud?: boolean;
  /**
   * agents.md §3.9 (D-344, D-348): what a device listed in the session's folder when it did not start the agent there,
   * since nobody trusted it, and when. While it has work the session is `paused(trust_needed)`, and it is granted to no
   * one until the owner's tap, a new prompt or another runner ends the wait. Absent in records written before it existed.
   */
  trustWait?: { items: TrustItem[]; device: "laptop" | "machine"; deviceId: string; at: number } | null;
  /** push.md §4: what waits in the session's terminal and is answered only there, from the holder's last state. */
  terminalAsk?: TerminalAsk | null;
  /** push.md §1: when the running reply first started, across a move and an agent that was started again. */
  replySince?: number | null;
  // handoff.md §13 (D-739), all absent in a session whose agent was never changed, and in records written before.
  conversationId?: string;
  continues?: string;
  continuedBy?: string;
  /** The title of the conversation that this session goes on with, until its owner gives it another one. */
  keptTitle?: string | null;
  agentChange?: AgentChange | null;
  /** How far the change of `agentChange` is; null when none waits or runs. */
  changing?: Changing | null;
  /** The new session of a change that failed. This one runs again once that one's agent is gone. */
  leftover?: string;
  /** In the new session, and in its request, until its agent has answered: the old session. */
  changeOf?: string;
  /** The change was given up, or the start cancelled while its agent started: this record is in no list, and nothing runs it again. */
  changeOver?: true;
  /** The files of such a session are gone. */
  purged?: true;
}

export interface Changing {
  /** What becomes of a reply that runs. */
  when: "now" | "turn_end";
  prompt: QueuedPrompt | null;
  /** The last reply of the old agent was cut. */
  cut?: true;
  /** Files of that reply that did not all go up, and the one device that has each of them as it was last (null: none). */
  oldFiles?: { paths: RelPath[]; on: string | null };
  /** The request of the new session, once the old agent let go. */
  to?: string;
  /** The time that the new agent has to answer; `until`: its end, while it runs. */
  left: number;
  until: number | null;
  /** That time stands still: the new agent waits for the owner's trust or for its project. */
  still?: true;
  /** The new session was made anew once, since its agent had nothing yet when its lease ended. */
  again?: true;
}

export function newSessionRec(sessionId: string, at: number, init: Partial<SessionRec>): SessionRec {
  return {
    sessionId,
    request: null,
    agent: "claude",
    spaceId: "",
    cwd: "",
    agentTitle: null,
    customTitle: null,
    errorReason: null,
    errorMessage: null,
    stickyPause: null,
    kind: null,
    epoch: 0,
    lease: null,
    lastHolderDeviceId: null,
    holderReported: false,
    holderState: null,
    holderInstanceId: null,
    pendingContinuation: null,
    resumeFrom: null,
    registeredByDeviceId: null,
    homeLaptopId: null,
    attached: null,
    staleWrapper: null,
    queue: [],
    permissions: [],
    elicitations: [],
    closedInputs: [],
    currentTurn: null,
    turnPrompts: {},
    lastSeq: 0,
    oldestSeq: 1,
    eventBytes: 0,
    lostEpochs: [],
    stateSync: "metadata",
    stateBytes: null,
    uploadRequested: false,
    pinned: false,
    archived: false,
    createdAt: at,
    updatedAt: at,
    lastActivityAt: at,
    createdFrom: null,
    usage: null,
    agentModeId: null,
    agentModes: null,
    availableCommands: null,
    configOptions: null,
    costSeen: 0,
    derived: null,
    nextGrantReason: null,
    staysInCloud: false,
    ...init,
  };
}

export function leaseView(s: SessionRec): Lease | null {
  if (s.lease === null) return null;
  return {
    sessionId: s.sessionId,
    holderDeviceId: s.lease.holderDeviceId,
    epoch: s.lease.epoch,
    kind: s.lease.kind,
    status: s.lease.status,
    grantedAt: s.lease.grantedAt,
    expiresAt: s.lease.expiresAt,
  };
}

/** Where and when a session was started (state.md §17.4). */
export interface Started {
  cwd: string;
  at: number;
  /** The record is from before projects: `cwd` is where the agent was last, and makes no project (state.md §17.3). */
  guessed?: boolean;
}

/** What works in a folder: a session, or a program that has none. */
export type Placed = Pick<SessionRec, "spaceId" | "cwd"> & Partial<Pick<SessionRec, "home" | "createdAt">>;

export const homeOf = (s: Placed): Started => s.home ?? { cwd: s.cwd, at: s.createdAt ?? 0, guessed: true };

/** What waits in the terminal of the device that has the session, also while a pick waits for that reply to end (modes.md §4.1). */
export function terminalAsks(s: SessionRec, state: SessionState | undefined): TerminalAsk | null {
  if (!s.terminalAsk || !s.holderReported || s.holderState !== "awaiting_permission") return null;
  return state === "awaiting_permission" || (state === "handoff" && s.lease?.revoke?.when === "turn_end") ? s.terminalAsk : null;
}

/** `toHolder`: the summary in a grant, whose `agentModeId` is always the mode the router saw last. */
export function summaryOf(s: SessionRec, toHolder = false): SessionSummary {
  const d: NonNullable<SessionRec["derived"]> = s.derived ?? { state: "idle", pausedReason: null, where: "none", canSwitchToLaptop: false };
  // modes.md §6.1: while nothing runs the session, a mode of the owner's yes is its mode only as his pick. With none, as
  // after a terminal that had it in that mode closed, viewers get the mode the next reply from the web runs in: the one
  // that asks, or on the cloud machine Accept edits (D-343). So they do for a pick that would stay behind (carryModes).
  const rests = !toHolder && s.attached === null && (s.lease === null || !s.holderReported);
  const behind = rests && s.pickedOn === "machine" && d.next === "laptop";
  const unpicked = s.agent === FIRST_AGENT && rests && (behind || !s.pickedModeId) && (OWNER_YES_MODES as readonly (string | null)[]).includes(s.agentModeId);
  const agentModeId = !unpicked ? s.agentModeId : d.next === "cloud" ? "acceptEdits" : DEFAULT_SESSION_MODE;
  const summary: SessionSummary = {
    sessionId: s.sessionId,
    agent: s.agent as SessionSummary["agent"],
    spaceId: s.spaceId,
    cwd: s.cwd,
    title: s.customTitle ?? s.keptTitle ?? s.agentTitle,
    state: d.state,
    pausedReason: d.state === "paused" ? d.pausedReason : null,
    errorReason: (s.errorReason as SessionSummary["errorReason"]) ?? null,
    errorMessage: s.errorMessage,
    where: d.where,
    kind: s.lease?.kind ?? s.kind,
    runnerDeviceId: s.lease?.holderDeviceId ?? null,
    lease: leaseView(s),
    epoch: s.epoch,
    lastHolderDeviceId: s.lastHolderDeviceId,
    attached: s.attached === null ? null : { deviceId: s.attached.deviceId, kind: "tui", wrapped: s.attached.wrapped, since: s.attached.since },
    queueLength: waitingOf(s).length,
    pendingInputs: s.permissions.length + s.elicitations.length,
    lastSeq: s.lastSeq,
    stateSync: s.stateSync,
    stateBytes: s.stateBytes,
    pinned: s.pinned,
    archived: s.archived,
    createdAt: s.createdAt,
    updatedAt: s.updatedAt,
    lastActivityAt: s.lastActivityAt,
    createdFrom: s.createdFrom,
    usage: s.usage,
    agentModeId,
  };
  if (s.registeredByDeviceId !== null) summary.registeredByDeviceId = s.registeredByDeviceId;
  // Optional, absent when false or none (stream.md §7.1).
  if (d.canSwitchToLaptop === true) summary.canSwitchToLaptop = true;
  if (d.continueOn != null) summary.continueOn = d.continueOn;
  const move = s.lease?.revoke;
  if (move?.when === "turn_end" && move.to !== undefined) summary.moveAtTurnEnd = move.to;
  if (move?.when === "turn_end" && move.reason === "bring_back") summary.switchAtTurnEnd = true;
  if (d.canSetAgentMode === true) summary.canSetAgentMode = true;
  if (d.projectId !== undefined) summary.projectId = d.projectId;
  if (s.conversationId !== undefined) summary.conversationId = s.conversationId;
  if (s.continues !== undefined) summary.continues = s.continues;
  if (s.continuedBy !== undefined) summary.continuedBy = s.continuedBy;
  if (s.agentChange) summary.agentChange = s.agentChange;
  // The picked mode shows until an agent runs in it (D-143).
  const wish = behind && s.pickedModeId ? null : (s.agentModeWish ?? null);
  // A grant names it also when the router knows the session in it: no reply ran in it yet, so the transcript names another
  // mode, in which a cut reply would go on until `session.set_mode` comes.
  if (wish !== null && (toHolder || wish.agentModeId !== agentModeId)) summary.wantedAgentModeId = wish.agentModeId;
  const ask = terminalAsks(s, d.state);
  if (ask !== null) summary.terminalAsk = ask;
  return Object.assign(summary, d.more);
}

/**
 * A device says which mode the session is in. The picked mode under his Plan is the agent's own word there, and the device
 * puts the agent back: taken for the session's mode, it would be the one of the next grant when that device goes away
 * before it did (D-376).
 */
export function reportMode(s: SessionRec, mode: unknown): void {
  if (typeof mode === "string" && !(s.planned === true && mode === s.pickedModeId)) s.agentModeId = mode;
}

const stripQueue = (q: SessionRec["queue"][number]): QueuedPrompt => {
  const { sentAt: _s, msgId: _m, first: _f, ...rest } = q;
  return rest;
};

/** A message without what the router notes about its reply, as it goes into the queue or a cut reply. */
export const messageOf = ({ first: _f, ended: _e, version: _v, saved: _s, ...prompt }: HeldPrompt): QueuedPrompt => ({ ...prompt, state: "queued" });

/** The queue without the prompt of the running reply, which stays there while it waits for its project (D-789). */
export const waitingOf = (s: SessionRec): SessionRec["queue"] => s.queue.filter((q) => q.promptId !== s.currentTurn?.promptId);

export function detailOf(s: SessionRec): SessionDetail {
  const t = s.currentTurn;
  return {
    ...summaryOf(s),
    queue: waitingOf(s).map(stripQueue),
    permissions: s.permissions,
    elicitations: s.elicitations,
    currentTurn: t === null ? null : { turnId: t.turnId, startedAt: t.startedAt, promptId: t.promptId },
    agentModes: s.agentModes as SessionDetail["agentModes"],
    availableCommands: s.availableCommands as SessionDetail["availableCommands"],
    configOptions: s.configOptions as SessionDetail["configOptions"],
  };
}

export { stripQueue };

/** Persistent store with an in-memory cache of every record (sessions are few: hundreds to thousands). */
export class SessionStore {
  private cache: Map<string, SessionRec> | null = null;

  constructor(private readonly db: Db) {}

  private all(): Map<string, SessionRec> {
    if (this.cache === null) {
      this.cache = new Map();
      for (const r of this.db.all<{ data: string }>("SELECT data FROM sess")) {
        const s = JSON.parse(r.data) as SessionRec;
        this.cache.set(s.sessionId, s);
      }
    }
    return this.cache;
  }

  get(id: string): SessionRec | null {
    return this.all().get(id) ?? null;
  }

  list(): SessionRec[] {
    return [...this.all().values()];
  }

  save(s: SessionRec): void {
    const active = s.lease !== null || s.queue.length > 0 || s.pendingContinuation?.needed === true || s.request?.state === "pending" || s.changing ? 1 : 0;
    this.db.run(
      "INSERT INTO sess (id, active, data) VALUES (?, ?, ?) ON CONFLICT (id) DO UPDATE SET active = excluded.active, data = excluded.data",
      s.sessionId,
      active,
      JSON.stringify(s),
    );
    this.all().set(s.sessionId, s);
  }

  delete(id: string): void {
    this.db.run("DELETE FROM sess WHERE id = ?", id);
    this.all().delete(id);
  }

  reset(): void {
    this.cache = null;
  }
}
