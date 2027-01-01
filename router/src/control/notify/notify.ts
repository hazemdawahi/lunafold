// Push notifications (push.md): what rings, when it goes out and when it stays quiet. A ring is a row under its key, and
// the object's one alarm wakes it (D-364): nothing here sets a timer. The sessions, the sockets and the routes say what
// happened; nothing here changes what a session does.
import { DEFAULTS, type CanonicalEvent, type PausedReason, type PushAddress, type PushLast, type PushStatus, type Settings, type UpdatePushRequest } from "../../../../contracts/ts/src/index.ts";
import type { Awake } from "../../../../contracts/ts/src/launch.ts";
import { DAY_MS, now } from "../../lib/clock.ts";
import { pooled } from "../../worker/blobs.ts";
import type { Db } from "../db.ts";
import type { Devices, StoredDevice } from "../devices.ts";
import type { FilesEngine } from "../files/engine.ts";
import type { Projects } from "../files/projects.ts";
import type { Hub, Screen } from "../hub.ts";
import { homeOf, terminalAsks, type Placed, type SessionRec } from "../sessions/model.ts";
import type { Sessions } from "../sessions/sessions.ts";
import { Sender, type StoredAddress } from "./sender.ts";
import type { Answer } from "./webpush.ts";
import { ENDS_WITH_QUESTION, project, sentence, TEST_TEXT, titleOf, type RingKind } from "./words.ts";

export interface NotifyHost {
  readonly env: { LOCAL_PUSH_URL?: string };
  readonly origin: string;
  readonly db: Db;
  readonly hub: Hub;
  readonly devices: Devices;
  readonly sessions: Sessions;
  readonly files: FilesEngine;
  readonly projects: Projects;
  readonly sessionsOn: boolean;
  readonly awake: Awake;
  settings(): Settings;
  run<T>(fn: () => T): T;
  afterEntry(at: number): Promise<void>;
}

/** One push about one thing (push.md §1), from the moment it came until its key closes. */
interface Ring {
  kind: RingKind;
  /** The session or the session request (`req_…`) it is about; null: a computer, several sessions, a program of none. */
  sid: string | null;
  title: string;
  body: string;
  /** What a tap opens: a path of this origin. */
  path: string;
  /** What several sessions can wait for at once: `<deviceId> <what>`. It rings for one of them. */
  cause?: string;
  came: number;
  /** The next look at it: to ring, to try an address again, to end. Null: none until its key closes. */
  due: number | null;
  /** Nothing is sent after this. */
  until: number;
  /** When it went out, or was seen or told in another way instead. Either way it never rings again. */
  rang?: number;
  /** Once it went out: the browsers that still have to get it, with the tries so far and the time of the next one. */
  to?: Record<string, { tries: number; at: number }>;
  /** Its owner saw it after it went out: no page has to show it to him. */
  seen?: true;
  /** A page that showed it is gone, and holds it until then as if it were still there. */
  held?: number;
  /** When it was first held back because its computer had lost its connection: no longer than a lease lasts, however often that comes and goes. */
  lost?: number;
  /**
   * The end of a reply: which one, how long it took, whether its text was looked for once, whether a terminal had it, and
   * when a loop's reply ended after it that asks in its place (`replyEnded()`).
   */
  reply?: { turnId: string; ranMs: number; looked?: true; terminal: boolean; next?: number };
}

/** One push to one browser. */
interface Job {
  key: string;
  rang: number;
  pushId: string;
}

type Derived = NonNullable<SessionRec["derived"]>;

/** The pauses that only the owner ends and that nothing told him of before (push.md §1). */
const RINGS_WHEN_PAUSED: Partial<Record<PausedReason, RingKind>> = {
  agent_auth_missing: "sign_in",
  trust_needed: "trust",
  machine_start_failed: "failed",
  space_too_large: "failed",
  budget_exceeded: "failed",
};
/** The pauses that only say that a machine has no connection. */
const AWAY = new Set<PausedReason | null>(["laptop_away", "machine_offline", "machine_not_configured", "state_unavailable"]);
/** The keys that a session's state opens and closes (`session()`). */
const OF_STATE = /^(per_|eli_|terminal:|paused:|error:)/;
/** The longest that one run waits for its answers. Before that no other run sends the same pushes. */
const IN_FLIGHT_MS = Math.ceil(DEFAULTS.pushSendsPerRun / DEFAULTS.workerConcurrentFetches) * DEFAULTS.pushTimeoutMs;

/** The session a ring opens; null when it has no page of its own. */
const pageOf = (r: Pick<Ring, "sid">): string | null => (r.sid === null || r.sid.startsWith("req_") ? null : r.sid);
const pathOf = (sid: string | null): string => {
  const page = pageOf({ sid });
  return page === null ? "/#/" : `/#/s/${encodeURIComponent(page)}`;
};
/** A ring without a session of its own is on a page that shows none. No page holds back what a computer or a server asks (push.md §2). */
const shownOn = (screen: Screen, r: Ring): boolean => r.kind !== "device" && pageOf(r) === screen.sessionId;
/** The owner sent a prompt since the reply ended: that is the answer, also while it waits for a machine. */
const answered = (s: SessionRec, r: Ring): boolean => s.queue.some((q) => q.queuedAt >= r.came);
const isFinished = (kind: RingKind): boolean => kind === "finished" || kind === "job_ended";
/** Whether it only tells something, so that a look is enough. Anything else stops the agent until its owner acts. */
const onlyTells = (r: Ring): boolean => isFinished(r.kind) || r.kind === "asleep" || (r.kind === "question" && r.reply !== undefined);
/** Whether a touch of the page that shows its session is the look it needs. */
const sawIt = (touchedAt: number, r: Ring): boolean => pageOf(r) !== null && onlyTells(r) && touchedAt >= r.came;

/** The next look at a ring that is out: a try, or the end of a computer's request, which nobody else tells of. */
function nextLook(r: Ring): number | null {
  const times = Object.values(r.to ?? {}).map((t) => t.at);
  if (r.kind === "device") times.push(r.until);
  return times.length === 0 ? null : Math.min(...times);
}

const addressView = (a: StoredAddress): PushAddress => ({
  pushId: a.pushId,
  userAgent: a.userAgent,
  seenAt: a.seenAt,
  ...(a.refused === true ? { refused: true } : {}),
});

export class Notify {
  readonly sender: Sender;
  private cache: Map<string, Ring> | null = null;
  /** After a run that failed: no other before this, or the alarm would come back every 100 ms. */
  private notBefore = 0;

  constructor(private readonly host: NotifyHost) {
    this.sender = new Sender(host.db, host.origin, host.env.LOCAL_PUSH_URL);
  }

  reset(): void {
    this.cache = null;
  }

  // -- rows ---------------------------------------------------------------------------------------------

  private rings(): Map<string, Ring> {
    this.cache ??= new Map(this.host.db.all<{ k: string; data: string }>("SELECT k, data FROM push_ring").map((r) => [r.k, JSON.parse(r.data) as Ring]));
    return this.cache;
  }

  private save(key: string, r: Ring): void {
    this.host.db.run("INSERT INTO push_ring (k, data) VALUES (?, ?) ON CONFLICT (k) DO UPDATE SET data = excluded.data", key, JSON.stringify(r));
    this.rings().set(key, r);
  }

  /** A key that is open stays as it is: one ring per question. Without sessions of our own no reply rings (push.md §1). */
  private open(key: string, at: number, r: Omit<Ring, "came" | "due" | "until"> & Partial<Pick<Ring, "due" | "until">>): void {
    if (!this.host.awake("push")) return;
    if (!this.host.sessionsOn && r.kind !== "job_ended" && r.kind !== "device") return;
    if (!this.rings().has(key)) this.save(key, { came: at, due: at + DEFAULTS.notifyDelayMs, until: at + DEFAULTS.pushTtlS * 1000, ...r });
  }

  /** What the ring told is answered, over or gone. */
  close(key: string): void {
    if (this.rings().delete(key)) this.host.db.run("DELETE FROM push_ring WHERE k = ?", key);
  }

  isOpen(key: string): boolean {
    return this.rings().has(key);
  }

  /** The session was deleted. */
  forget(sid: string): void {
    for (const [key, r] of this.rings()) if (r.sid === sid) this.close(key);
  }

  /** The newest ring that went out, with what to show for it until its key closes or its owner saw it. */
  private last(): PushLast | null {
    const last = this.host.db.getMeta<{ at: number; key: string }>("push_last");
    if (last === null) return null;
    const r = this.rings().get(last.key);
    return { at: last.at, path: r?.rang === last.at && r.seen !== true ? r.path : null };
  }

  /** The pages of all rings that went out and that their owner can still act on. */
  private openPaths(at: number): string[] {
    const open = [...this.rings().values()].filter((r) => r.to !== undefined && r.seen !== true && at < r.until);
    return [...new Set(open.map((r) => r.path))];
  }

  // -- what happened (push.md §1, §3) -------------------------------------------------------------------------

  /** What waits for the owner in a session or a session request now, by key. */
  private waits(s: SessionRec, state: Derived): Map<string, { kind: RingKind; tool?: unknown; askedAt?: number }> {
    const out = new Map<string, { kind: RingKind; tool?: unknown; askedAt?: number }>();
    // One without an id is a device's fault: nobody can answer it.
    for (const p of s.permissions) if (p.requestId) out.set(p.requestId, { kind: p.toolCall?.kind === "switch_mode" ? "plan" : "permission", tool: p.toolCall?.kind, askedAt: p.requestedAt });
    for (const e of s.elicitations) if (e.requestId) out.set(e.requestId, { kind: "question", askedAt: e.requestedAt });
    // The pause of an awake computer that still has the lease only says that it lost its connection: its terminal waits on.
    const offline = state.state === "paused" && s.holderState === "awaiting_permission" && this.host.devices.get(s.lease?.holderDeviceId ?? "")?.awake === true;
    const ask = terminalAsks(s, offline ? "awaiting_permission" : state.state);
    if (ask !== null) out.set(`terminal:${s.sessionId}`, { kind: ask });
    // While a reply still runs, the pause only says what comes after it (a budget that is used up, modes.md §11).
    const paused = state.pausedReason === null || this.host.sessions.busy(s) ? undefined : RINGS_WHEN_PAUSED[state.pausedReason];
    if (paused !== undefined) out.set(`paused:${s.sessionId}`, { kind: paused });
    if (state.state === "error" || s.request?.state === "failed") out.set(`error:${s.sessionId}`, { kind: "failed" });
    return out;
  }

  /** A session or a session request changed: what waits for the owner opens, what does not any more closes. */
  session(s: SessionRec, state: Derived, at: number): void {
    const waits = this.waits(s, state);
    for (const [key, r] of this.rings()) {
      if (r.sid !== s.sessionId || !OF_STATE.test(key) || waits.get(key)?.kind === r.kind) continue;
      // Its machine is away for a while. Once it is back, the session waits for what rang already.
      if (key.startsWith("paused:") && r.rang !== undefined && AWAY.has(state.pausedReason)) continue;
      this.close(key);
    }
    // Signed in since: the device said so (modes.md §3.2), and the prompt runs again as soon as its agent is up. A reply that
    // a schedule started ends the pause too, but whether it could sign in shows only at its end (replyEnded()).
    const replying = s.lease !== null && s.currentTurn !== null;
    if (!replying && s.stickyPause !== "agent_auth_failed" && this.rings().get(`reply:${s.sessionId}`)?.kind === "sign_in") this.close(`reply:${s.sessionId}`);
    for (const [key, w] of waits) {
      if (this.rings().has(key)) continue;
      const reply = this.rings().get(`reply:${s.sessionId}`);
      // One failure is one ring: the error state that follows a failed reply counts as told.
      const told = key.startsWith("error:") && (reply?.kind === "failed" || reply?.kind === "sign_in") && !answered(s, reply);
      const machine = this.machineOf(s, state, at);
      this.open(key, at, {
        kind: w.kind,
        sid: s.sessionId,
        title: this.title(s, machine, at),
        body: sentence(w.kind, { agent: s.agent, tool: w.tool, values: s.trustWait?.items.some((i) => i.group === "values") === true }),
        path: pathOf(s.sessionId),
        ...(key.startsWith("paused:") ? { cause: `${machine?.deviceId} ${this.causeOf(s, state, w.kind)}` } : {}),
        ...(w.askedAt === undefined ? {} : { until: w.askedAt + this.host.settings().awaitingInputMaxS * 1000 }),
        ...(told ? { rang: at, due: null } : {}),
      });
    }
  }

  /** What a paused session waits for, in the words that every other one waiting for the same has too (push.md §1). */
  private causeOf(s: SessionRec, state: Derived, kind: RingKind): string {
    if (kind === "trust") return `${s.spaceId}/${s.cwd}`;
    return kind === "sign_in" ? s.agent : String(state.pausedReason);
  }

  private title(s: Placed, d: StoredDevice | null, at: number): string {
    return titleOf(d?.name ?? "", project(this.host.files.nsRow(s.spaceId)?.name ?? "", homeOf(s).cwd, this.host.projects.projectOf(s, at)));
  }

  /** The machine a ring names: the one that has the session, else the one that would run it and cannot, else the last. */
  private machineOf(s: SessionRec, state: Derived, at: number): StoredDevice | null {
    const { devices, sessions } = this.host;
    const held = s.lease?.holderDeviceId ?? (state.pausedReason === "trust_needed" ? s.trustWait?.deviceId : undefined);
    if (held !== undefined) return devices.get(held);
    const wanted = sessions.desired(s, at).device ?? null;
    const last = devices.get(s.lastHolderDeviceId ?? "");
    return (state.state === "paused" && s.stickyPause === null ? (wanted ?? last) : (last ?? wanted)) ?? sessions.homeLaptop(s);
  }

  /** A reply began, or goes on elsewhere or with a new agent: its length counts from its first start. */
  replyStarted(s: SessionRec, e: Extract<CanonicalEvent, { type: "turn.started" }>): void {
    if (e.data.source !== "continuation" || s.replySince == null) s.replySince = e.ts;
    const key = `reply:${s.sessionId}`;
    // A question that a loop asked again and again rings once. The end of a long reply asks nothing, so it blocks none.
    const before = this.rings().get(key);
    if (e.data.scheduled !== true || (before?.kind === "finished" && before.rang !== undefined)) this.close(key);
  }

  /** The owner answered after `waitedMs`, in which the reply did not work. Of several open questions the last one counts. */
  answeredAfter(s: SessionRec, waitedMs: number): void {
    if (s.replySince != null && s.permissions.length + s.elicitations.length === 0) s.replySince += waitedMs;
  }

  replyEnded(s: SessionRec, e: Extract<CanonicalEvent, { type: "turn.ended" }>, at: number): void {
    const { turnId, stopReason, error } = e.data;
    const code = error?.code ?? (stopReason === "error" ? "internal" : null);
    // It goes on elsewhere, or the runner starts its agent again: still the same reply.
    if (stopReason === "handoff" || stopReason === "lease_lost" || code === "agent_crashed") return;
    const ranMs = e.ts - (s.replySince ?? e.ts);
    s.replySince = null;
    // The owner stopped it. The time limit cancels too, and says so in a notice (modes.md §11).
    const notice = `notice:${turnId}`;
    if (stopReason === "interrupted" || (stopReason === "cancelled" && this.host.sessions.events.keys(s.sessionId, notice, null, 1).keys[0]?.eventKey !== notice)) return;
    if (code !== null && this.rings().has(`error:${s.sessionId}`)) return; // one failure is one ring
    const kind = code === null ? "finished" : code === "agent_auth_failed" ? "sign_in" : "failed";
    const key = `reply:${s.sessionId}`;
    // The start of a loop's reply can leave the ring of the one before it (replyStarted()), and its end is newer news: it
    // could sign in after one that could not, it failed, or the good end of that one went out while it ran. One that did not
    // go out yet stays when this one ended well too: it looks at the last text, which is this one's (endOfReply()) and can
    // still be on its way.
    const before = this.rings().get(key);
    if (before?.kind === "finished" ? code !== null || before.rang !== undefined : before?.kind === "sign_in" && code === null) this.close(key);
    else if (before?.kind === "finished") {
      this.save(key, { ...before, due: Math.max(before.due!, at + DEFAULTS.notifyDelayMs), reply: { ...before.reply!, next: at } });
      return;
    }
    this.open(key, at, {
      kind,
      sid: s.sessionId,
      title: this.title(s, this.host.devices.get(e.deviceId), at),
      body: sentence(kind, { agent: s.agent, ranMs, failed: stopReason !== "end_turn" }),
      path: pathOf(s.sessionId),
      ...(kind === "sign_in" ? { cause: `${e.deviceId} ${s.agent}` } : {}), // the cause of a pause for the same sign-in (session())
      reply: { turnId, ranMs, terminal: this.terminalOf(s) !== null },
    });
  }

  /** A computer or a server left a reply unfinished: it announced its sleep, or its lease expired. The first counts. */
  cut(deviceId: string, due: number, at: number): void {
    this.open(`asleep:${deviceId}`, at, { kind: "asleep", sid: null, title: "", body: "", path: pathOf(null), due });
  }

  /** The sessions whose reply `deviceId` cut since `since` and that wait for it, or for the owner. */
  private cutSessions(deviceId: string, since: number, at: number): SessionRec[] {
    return this.host.sessions.sessions().filter((s) => {
      const c = s.pendingContinuation;
      if (c?.needed !== true || (c.fromDeviceId ?? s.lastHolderDeviceId) !== deviceId || s.updatedAt < since) return false;
      const d = this.host.sessions.derive(s, at);
      return d.state === "paused" && RINGS_WHEN_PAUSED[d.pausedReason!] === undefined;
    });
  }

  /** A computer or a new server asks for the owner's approval; `path` is where he answers. Its asker closes the key. */
  deviceAsks(key: string, name: string, who: "computer" | "server", path: string, until: number, at: number): void {
    this.open(key, at, { kind: "device", sid: null, title: titleOf(name), body: sentence("device", { who }), path, until });
  }

  /**
   * A program that outlived the reply that started it ended. Nothing calls this yet: it is the place for whoever keeps
   * those programs. The key `job:<jobId>` is the program's own, so it rings once, also when its agent is gone.
   */
  jobEnded(job: { jobId: string; sessionId: string | null; spaceId: string; cwd: string; deviceId: string; ranMs: number; failed: boolean }, at: number): void {
    this.open(`job:${job.jobId}`, at, {
      kind: "job_ended",
      sid: job.sessionId,
      title: this.title(job, this.host.devices.get(job.deviceId), at),
      body: sentence("job_ended", job),
      path: pathOf(job.sessionId),
    });
  }

  // -- where the owner is (push.md §2, §4) ----------------------------------------------------------------------

  /**
   * What a page shows, or showed until now (`leaves`), with its last touch. What only tells something and came before
   * that touch was seen. The rest is held while the page is there (`quiet()`), and as long when it has left: a phone that
   * was put away looks the same as one that went dark by itself. A page that only `arrives` ends no ring that went out:
   * it can come from a tap on that very one, and asks now which page to show.
   */
  looked(screen: Screen, page: "arrives" | "stays" | "leaves", at: number): void {
    const until = screen.touchedAt + DEFAULTS.notifyTouchedMs;
    for (const [key, r] of this.rings()) {
      if (r.kind === "asleep" && r.rang === undefined && this.settle(key, r, at) === "over") continue;
      if (!shownOn(screen, r)) continue;
      const saw = sawIt(screen.touchedAt, r);
      if (r.rang !== undefined) {
        if (page === "arrives" || !saw || r.to === undefined || r.seen === true) continue;
        r.seen = true;
        r.to = {}; // no second try either
      } else if (saw) r.rang = at;
      else if (page === "leaves" && until > Math.max(at, r.held ?? 0)) r.held = until;
      else continue;
      if (r.rang !== undefined) r.due = nextLook(r);
      this.save(key, r);
    }
  }

  /** `presence.owner` of a laptop. Once nobody uses it, what waited in its terminals is looked at again. */
  owner(d: StoredDevice, active: boolean, at: number): void {
    if (d.kind !== "laptop") return;
    d.ownerActive = active;
    // A computer looks every ownerCheckIntervalMs, so the last use can be that much older than notifyTouchedMs. The
    // older time counts: one ring too many is better than a question that nobody saw.
    if (!active) d.ownerUsedAt = at - DEFAULTS.notifyTouchedMs - DEFAULTS.ownerCheckIntervalMs;
    this.host.devices.save(d);
    if (active) return;
    for (const [key, r] of this.rings()) {
      const next = Math.max(at, (r.reply?.next ?? r.came) + DEFAULTS.notifyDelayMs);
      if (r.rang !== undefined || r.due === null || r.due <= next || this.terminalOf(this.record(r))?.deviceId !== d.deviceId) continue;
      this.save(key, { ...r, due: next });
    }
  }

  /** A device is connected again: what was held back for that until its lease ends (`quiet()`) is looked at sooner. */
  back(deviceId: string, at: number): void {
    const next = at + DEFAULTS.notifyDelayMs;
    for (const [key, r] of this.rings()) {
      if (r.rang !== undefined || onlyTells(r) || r.due === null || r.due <= next || this.record(r)?.lease?.holderDeviceId !== deviceId) continue;
      this.save(key, { ...r, due: next });
    }
  }

  private record(r: Ring): SessionRec | null {
    return r.sid === null ? null : this.host.sessions.get(r.sid);
  }

  /** The computer whose terminal has the session open, when it runs the session or ran it last. */
  private terminalOf(s: SessionRec | null): StoredDevice | null {
    if (s === null || s.attached === null) return null;
    const holder = s.lease?.holderDeviceId ?? s.lastHolderDeviceId;
    return holder === s.attached.deviceId ? this.host.devices.get(holder) : null;
  }

  /**
   * Whether the owner is there: "seen" never rings, a time holds the ring until then, null lets it ring. A page that
   * shows one of the `others`, which wait for the same cause, shows that cause.
   */
  private quiet(r: Ring, others: Ring[], at: number): number | "seen" | null {
    const same = [r, ...others];
    let until = Math.max(...same.map((x) => x.held ?? 0));
    for (const ws of this.host.hub.viewerSockets()) {
      const screen = this.host.hub.info(ws)?.screen;
      if (screen === undefined || !same.some((x) => shownOn(screen, x)) || at - this.host.hub.lastSeen(ws) > DEFAULTS.offlineAfterMs) continue;
      if (sawIt(screen.touchedAt, r)) return "seen";
      until = Math.max(until, screen.touchedAt + DEFAULTS.notifyTouchedMs);
    }
    const s = this.record(r);
    // Its computer lost its connection since it asked, or the hub was replaced and lost them all: an answer given there
    // comes a moment after the next connection. When none comes the lease ends, and the question with it.
    if (!onlyTells(r) && s?.lease != null) {
      const since = this.host.hub.connectedSince(s.lease.holderDeviceId);
      const heard = since === null ? s.lease.expiresAt : since > r.came ? since + DEFAULTS.notifyDelayMs : 0;
      if (heard > at) until = Math.max(until, Math.min(heard, (r.lost ??= at) + DEFAULTS.leaseTtlMs));
      else delete r.lost; // it holds again: a loss that comes later has its own time
    }
    const d = this.terminalOf(s);
    if (d === null) {
      if (r.reply?.terminal === true) return "seen"; // its owner closed the terminal since
    } else if (d.ownerActive === true && this.host.hub.online(d.deviceId, d.closedAt, at)) until = Math.max(until, at + DEFAULTS.notifyTouchedMs);
    // The end of a reply is seen by whoever uses the computer after it. A failure waits for him, as a question does.
    else if (r.reply !== undefined && onlyTells(r) && (d.ownerUsedAt ?? 0) >= r.came) return "seen";
    return until > at ? until : null;
  }

  // -- the alarm (push.md §6) -------------------------------------------------------------------------------------

  /**
   * What a ring is about now: "over" when that is so no more, a time when it is too early to tell. Only when it is due
   * does it show whether a reply ended with a question, since its text can come after `turn.ended`, and which sessions
   * a computer left waiting.
   */
  private settle(key: string, r: Ring, at: number): number | "over" | null {
    const s = this.record(r);
    if (r.kind === "asleep") {
      const d = this.host.devices.get(key.slice("asleep:".length));
      const cut = d === null ? [] : this.cutSessions(d.deviceId, r.came, at);
      if (d === null || cut.length === 0) return "over";
      const only = cut.length === 1 ? cut[0]! : null;
      r.sid = only?.sessionId ?? null;
      r.path = pathOf(r.sid);
      r.title = only === null ? titleOf(d.name) : this.title(only, d, at);
      const lost = d.kind === "machine" ? "server" : d.awake ? "computer" : undefined;
      r.body = sentence("asleep", { replies: cut.length, ...(lost === undefined ? {} : { lost }) });
      return null;
    }
    if (r.reply !== undefined) {
      if (s === null || answered(s, r)) return "over";
      if (r.kind !== "finished") return null;
      const { text, scheduled } = this.host.sessions.events.endOfReply(s.sessionId, r.reply.turnId);
      if (text === null && r.reply.looked !== true) {
        r.reply.looked = true;
        return at + DEFAULTS.notifyDelayMs;
      }
      if (text !== null && ENDS_WITH_QUESTION.test(text)) {
        r.kind = "question";
        r.came = r.reply.next ?? r.came; // whoever saw the end of the long reply has not seen this
        r.body = sentence("question", { agent: s.agent });
        return null;
      }
      return r.reply.ranMs > DEFAULTS.notifyLongReplyMs && !scheduled ? null : "over";
    }
    if (!OF_STATE.test(key)) return null;
    return s !== null && this.waits(s, this.host.sessions.derive(s, at)).get(key)?.kind === r.kind ? null : "over";
  }

  /** A ring that is due and has not rung: whether it goes out now. Else it ends, waits on, or counts as sent. */
  private goesOut(key: string, r: Ring, at: number): boolean {
    let next: number | "over" | "seen" | null = at >= r.until ? "over" : this.settle(key, r, at);
    const others = r.cause === undefined ? [] : [...this.rings().values()].filter((x) => x !== r && x.cause === r.cause);
    if (next === null) {
      const off = !this.switches()[isFinished(r.kind) ? "finished" : "waits"];
      next = off || others.some((x) => x.rang !== undefined) ? "seen" : this.quiet(r, others, at);
    }
    if (next === "over") {
      this.close(key);
      return false;
    }
    if (next !== null) {
      if (next === "seen") r.rang = at;
      r.due = next === "seen" ? nextLook(r) : next;
      this.save(key, r);
      return false;
    }
    if (others.length > 0) {
      // It speaks for all of them, so a tap opens the list; the machine alone names those of several projects.
      r.path = pathOf(null);
      if (others.some((x) => x.title !== r.title)) r.title = titleOf(this.host.devices.get(r.cause!.split(" ")[0]!)?.name ?? "");
    }
    r.rang = at;
    r.to = Object.fromEntries(this.sender.addresses().map((a) => [a.pushId, { tries: 0, at }]));
    this.host.db.setMeta("push_last", { at, key });
    return true;
  }

  /** The rings that are due at `at`. Returns what to send, `max` pushes at most: `send()` does it once this is stored. */
  due(at: number, max: number = DEFAULTS.pushSendsPerRun): Job[] {
    const jobs: Job[] = [];
    const due = [...this.rings()].filter(([, r]) => r.due !== null && r.due <= at).sort(([, a], [, b]) => a.due! - b.due!);
    for (const [key, r] of due) {
      if (r.rang === undefined && !this.goesOut(key, r, at)) continue;
      if (at >= r.until && r.kind === "device") {
        this.close(key); // nobody answered in time
        continue;
      }
      const takes = new Set(at < r.until ? this.sender.addresses().filter((a) => a.refused !== true).map((a) => a.pushId) : []);
      const to = Object.entries(r.to ?? {}).filter(([id]) => takes.has(id));
      r.to = Object.fromEntries(to);
      const ready = to.filter(([, t]) => t.at <= at);
      if (jobs.length + ready.length > max) {
        this.save(key, r); // still due: the next alarm takes it
        break;
      }
      for (const [pushId, t] of ready) {
        t.tries += 1;
        // Stored before anything is sent: after a crash a push can come twice, and none is lost.
        t.at = at + IN_FLIGHT_MS;
        jobs.push({ key, rang: r.rang!, pushId });
      }
      r.due = nextLook(r);
      this.save(key, r);
    }
    return jobs;
  }

  async send(jobs: Job[]): Promise<void> {
    const answers = await pooled(jobs, DEFAULTS.workerConcurrentFetches, async (j): Promise<Answer | null> => {
      const r = this.rings().get(j.key);
      const to = this.sender.get(j.pushId);
      if (r === undefined || r.rang !== j.rang || to === null) return null; // answered or removed while it waited for its turn
      const ttlS = Math.min(DEFAULTS.pushTtlS, Math.max(0, Math.ceil((r.until - now()) / 1000)));
      return this.sender.deliver(to, { title: r.title, body: r.body, path: r.path, about: pageOf(r) ?? j.key, urgency: isFinished(r.kind) ? "normal" : "high", ttlS });
    });
    const at = now();
    this.host.run(() => {
      const changed = new Map<string, Ring>();
      jobs.forEach((j, i) => {
        const r = this.rings().get(j.key);
        const t = r?.rang === j.rang ? r.to?.[j.pushId] : undefined;
        if (r === undefined || t === undefined) return;
        const answer = answers[i];
        const delay = answer?.result === "unreachable" ? DEFAULTS.pushRetryDelaysMs[t.tries - 1] : undefined;
        if (delay === undefined) delete r.to![j.pushId];
        else t.at = at + Math.max(delay, answer!.retryAfterMs);
        r.due = nextLook(r);
        changed.set(j.key, r);
      });
      for (const [key, r] of changed) this.save(key, r);
    });
    await this.host.afterEntry(at);
  }

  nextDeadline(): number | null {
    let next = Infinity;
    for (const r of this.rings().values()) next = Math.min(next, r.due ?? Infinity);
    return next === Infinity ? null : Math.max(next, this.notBefore);
  }

  /** A run failed and changed nothing: the next one waits, as the sessions' own checks do. */
  postpone(at: number): void {
    this.notBefore = at + DEFAULTS.presenceCheckIntervalMs;
  }

  // -- the owner's side (push.md §7) ----------------------------------------------------------------------------------

  private switches(): { waits: boolean; finished: boolean } {
    return { waits: true, finished: true, ...this.host.db.getMeta<UpdatePushRequest>("push_switches") };
  }

  setSwitches(patch: UpdatePushRequest): void {
    this.host.db.setMeta("push_switches", { ...this.switches(), ...patch });
  }

  async status(at: number): Promise<PushStatus> {
    const publicKey = await this.sender.publicKey();
    return { publicKey, ...this.switches(), addresses: this.sender.addresses().map(addressView), removed: this.sender.removed(), last: this.last(), open: this.openPaths(at) };
  }

  /** "Send a test": at once, and no second try. */
  test(to: StoredAddress): Promise<Answer> {
    return this.sender.deliver(to, { ...TEST_TEXT, path: pathOf(null), about: "test", urgency: "high", ttlS: DEFAULTS.pushTtlS });
  }

  /** Recovery (auth.md §6) ends what computers asked for too. */
  wipe(): void {
    this.sender.wipe();
    for (const [key, r] of this.rings()) if (r.kind === "device") this.close(key);
    this.host.db.deleteMeta("push_last");
  }

  prune(at: number): void {
    this.sender.drop((a) => a.seenAt < at - DEFAULTS.pushAddressIdleDays * DAY_MS);
  }
}

export { addressView };
