// Hibernatable WebSockets of the DO (stream.md §1–§4): tags, attachments, fan-out, presence, the device outbox.
import { DEFAULTS, type Presence } from "../../../contracts/ts/src/index.ts";
import { SLEEPING_MESSAGES, type Awake } from "../../../contracts/ts/src/launch.ts";
import { ulid } from "../lib/ids.ts";
import { sessionExpiresAt, type StoredWebSession } from "./auth.ts";
import { isAgentNs, mayOrder } from "./background.ts";
import type { Db } from "./db.ts";
import { withoutNames, type NsReport, type SyncReport } from "./reports.ts";
import { hearsWithoutYes } from "./whole-folder.ts";

export interface SocketInfo {
  kind: "laptop" | "machine" | "view";
  deviceId: string | null;
  wssId: string | null;
  instanceId: string | null;
  welcomed: boolean;
  openedAt: number;
  lastMsgAt: number;
  invalid: number;
  topics: string[];
  sessions: string[];
  rateStart: number;
  rateCount: number;
  rateStrikes: number;
  /** Devices: the last `device.status`, and when one was last stored with the device (stream.md §7.6, D-683). */
  statusAt: number;
  savedAt: number;
  /** What the hub needs of that report after a sleep; absent when it has no room here. */
  sync?: NsReport[];
  /** Computers: how many folders it keeps that the hub has no row of (`device.status.keptHere`). */
  keptHere?: number;
  /** Laptops: where it connected from (`networkOf`). */
  network?: string;
  /** Viewers: the web session's expiry as last read (it slides with HTTP use); unset = read it before the next push. */
  expiresAt?: number;
  /** Viewers: what the page shows while it is visible (`viewer.screen`, push.md §4). */
  screen?: Screen;
}

/** The session on a visible page (null: none), and when that page was last touched. */
export interface Screen {
  sessionId: string | null;
  touchedAt: number;
}

export type OutMsg = Record<string, unknown> & { type: string };

const RETIRED_TTL_MS = 3_600_000;

const PRIORITY: Record<string, number> = {
  "lease.granted": 0,
  "session.create": 0,
  "session.prompt": 1,
  "session.permission_response": 2,
  "session.elicitation_response": 3,
  "lease.revoke": 4,
};

export class Hub {
  /** Who waits for a device's answer, by the message's id. */
  private readonly waits = new Map<string, (error: Record<string, unknown> | null) => void>();

  constructor(
    private readonly ctx: DurableObjectState,
    private readonly db: Db,
    private readonly now: () => number,
    /** Off: no order for a session is stored or sent, and no server or page hears of one (stream.md §5.1, §6). */
    private readonly sessionsOn = true,
    /** No device gets a message of a feature that sleeps, also none that an earlier version stored (launch.md §3). */
    private readonly awake: Awake = () => true,
    /** Whether a server waits for the person's yes: then it hears little (whole-folder.ts). What the outbox has for it stays there. */
    private readonly waitsForYes: (deviceId: string) => boolean = () => false,
  ) {}

  hears(deviceId: string, type: string): boolean {
    return hearsWithoutYes(type) || !this.waitsForYes(deviceId);
  }

  /** Whether a message belongs to a feature that sleeps. */
  sleeps(type: string): boolean {
    const feature = SLEEPING_MESSAGES[type as keyof typeof SLEEPING_MESSAGES];
    return feature !== undefined && !this.awake(feature);
  }

  info(ws: WebSocket): SocketInfo | null {
    return (ws.deserializeAttachment() as SocketInfo | null) ?? null;
  }

  setInfo(ws: WebSocket, info: SocketInfo): void {
    ws.serializeAttachment(info);
  }

  accept(ws: WebSocket, info: SocketInfo): void {
    const tags = [`kind:${info.kind}`];
    if (info.deviceId !== null) tags.push(`device:${info.deviceId}`);
    if (info.wssId !== null) tags.push(`wss:${info.wssId}`);
    this.ctx.acceptWebSocket(ws, tags);
    ws.serializeAttachment(info);
  }

  sockets(tag?: string): WebSocket[] {
    return tag === undefined ? this.ctx.getWebSockets() : this.ctx.getWebSockets(tag);
  }

  deviceSockets(deviceId: string): WebSocket[] {
    return this.sockets(`device:${deviceId}`).filter((ws) => ws.readyState === WebSocket.OPEN);
  }

  viewerSockets(): WebSocket[] {
    return this.sockets("kind:view").filter((ws) => ws.readyState === WebSocket.OPEN);
  }

  send(ws: WebSocket, msg: OutMsg): void {
    try {
      ws.send(JSON.stringify({ v: 1, ts: this.now(), ...msg }));
    } catch {
      // A socket that is closing drops the frame; outbox messages are re-sent after the next welcome.
    }
  }

  /** Sends to a device's welcomed socket(s); returns whether any socket was there. */
  toDevice(deviceId: string, msg: OutMsg): boolean {
    if (this.sleeps(msg.type) || !this.hears(deviceId, msg.type)) return false;
    let sent = false;
    for (const ws of this.deviceSockets(deviceId)) {
      if (this.info(ws)?.welcomed !== true) continue;
      this.send(ws, msg);
      sent = true;
    }
    return sent;
  }

  toDevices(msg: OutMsg): void {
    if (this.sleeps(msg.type) || (isAgentNs(msg["namespace"]) && !this.awake("agent_state"))) return;
    for (const kind of !this.sessionsOn && isAgentNs(msg["namespace"]) ? ["kind:laptop"] : ["kind:laptop", "kind:machine"]) {
      for (const ws of this.sockets(kind)) {
        const i = ws.readyState === WebSocket.OPEN ? this.info(ws) : null;
        if (i?.welcomed === true && this.hears(i.deviceId!, msg.type)) this.send(ws, msg);
      }
    }
  }

  toLaptops(msg: OutMsg): void {
    for (const ws of this.sockets("kind:laptop")) if (ws.readyState === WebSocket.OPEN && this.info(ws)?.welcomed === true) this.send(ws, msg);
  }

  toViewers(topic: string, msg: OutMsg): void {
    const at = this.now();
    for (const ws of this.viewerSockets()) {
      const i = this.info(ws);
      if (i?.welcomed === true && i.topics.includes(topic) && this.viewerLive(ws, i, at)) this.send(ws, msg);
    }
  }

  toSessionViewers(sessionId: string, msg: OutMsg): void {
    if (!this.sessionsOn) return;
    const at = this.now();
    for (const ws of this.viewerSockets()) {
      const i = this.info(ws);
      if (i?.welcomed === true && i.sessions.includes(sessionId) && this.viewerLive(ws, i, at)) this.send(ws, msg);
    }
  }

  /**
   * auth.md §5, stream.md §1: a viewer whose web session expired or ended gets nothing more; it is closed with 4401 and
   * an expired session row is deleted. The expiry is cached on the socket and re-read once it has passed.
   */
  viewerLive(ws: WebSocket, i: SocketInfo, at: number): boolean {
    if (i.kind !== "view") return true;
    if (i.expiresAt !== undefined && at < i.expiresAt) return true;
    const row = i.wssId === null ? null : this.db.one<{ hash: string; data: string }>("SELECT hash, data FROM websess WHERE id = ?", i.wssId);
    const expiresAt = row === null ? null : sessionExpiresAt(JSON.parse(row.data) as StoredWebSession);
    if (expiresAt !== null && at < expiresAt) {
      i.expiresAt = expiresAt;
      this.setInfo(ws, i);
      return true;
    }
    if (row !== null) this.db.run("DELETE FROM websess WHERE hash = ?", row.hash);
    this.close(ws, 4401, "unauthorized");
    return false;
  }

  hasViewers(topic: string): boolean {
    return this.viewerSockets().some((ws) => this.info(ws)?.topics.includes(topic) === true);
  }

  close(ws: WebSocket, code: number, reason: string): void {
    try {
      ws.close(code, reason.slice(0, DEFAULTS.closeReasonMaxBytes));
    } catch {
      // already closed
    }
  }

  closeDevice(deviceId: string, code: number, reason: string): void {
    for (const ws of this.sockets(`device:${deviceId}`)) this.close(ws, code, reason);
  }

  closeViewer(wssId: string, code: number, reason: string): void {
    for (const ws of this.sockets(`wss:${wssId}`)) this.close(ws, code, reason);
  }

  closeAll(code: number, reason: string): void {
    for (const ws of this.sockets()) this.close(ws, code, reason);
  }

  /** stream.md §3: last seen = max(auto-response timestamp, last message). */
  lastSeen(ws: WebSocket): number {
    const auto = this.ctx.getWebSocketAutoResponseTimestamp(ws)?.getTime() ?? 0;
    return Math.max(auto, this.info(ws)?.lastMsgAt ?? 0);
  }

  /** Online = an open welcomed socket seen within offlineAfterMs, or closed less than wsCloseGraceMs ago. */
  online(deviceId: string, closedAt: number | null, at: number): boolean {
    for (const ws of this.deviceSockets(deviceId)) {
      if (this.info(ws)?.welcomed === true && at - this.lastSeen(ws) <= DEFAULTS.offlineAfterMs) return true;
    }
    return closedAt !== null && at - closedAt < DEFAULTS.wsCloseGraceMs;
  }

  connected(deviceId: string): boolean {
    return this.connectedSince(deviceId) !== null;
  }

  /** When the device's welcomed connection began; null without one. */
  connectedSince(deviceId: string): number | null {
    const welcomed = this.deviceSockets(deviceId).map((ws) => this.info(ws)).filter((i) => i?.welcomed === true);
    return welcomed.length === 0 ? null : Math.max(...welcomed.map((i) => i!.openedAt));
  }

  /** modes.md §2: `sleeping` = online but not awake; a device without a live socket is `offline`. */
  presence(deviceId: string, kind: "laptop" | "machine", awake: boolean, closedAt: number | null, at: number): Presence {
    if (!this.online(deviceId, closedAt, at)) return "offline";
    return kind === "laptop" && !awake ? "sleeping" : "online";
  }

  /** What the hub keeps with the device's welcomed connection; null without one. */
  infoOf(deviceId: string): SocketInfo | null {
    return this.deviceSockets(deviceId).map((ws) => this.info(ws)).find((i) => i?.welcomed === true) ?? null;
  }

  /**
   * D-683: the newest report stays with its connection and is not lost when the object sleeps, which costs no row. The
   * platform gives an attachment little room, so names of files stay out, and with too many namespaces all of it does.
   * `keptHere`: of that report, null for none; absent when no report came.
   */
  keepReport(deviceId: string, report: SyncReport, keptHere?: number | null): void {
    for (const ws of this.deviceSockets(deviceId)) {
      const { sync: _old, ...info } = this.info(ws)!;
      if (keptHere === null) delete info.keptHere;
      else if (keptHere !== undefined) info.keptHere = keptHere;
      if (!info.welcomed) continue;
      const next: SocketInfo = { ...info, statusAt: report.at, sync: report.namespaces.map(withoutNames) };
      this.setInfo(ws, JSON.stringify(next).length <= DEFAULTS.doAttachmentMaxBytes ? next : { ...info, statusAt: report.at });
    }
  }

  /** The instance id of the device's welcomed socket. */
  instanceOf(deviceId: string): string | null {
    for (const ws of this.deviceSockets(deviceId)) {
      const i = this.info(ws);
      if (i?.welcomed === true) return i.instanceId;
    }
    return null;
  }

  // -- outbox (modes.md §7, CR-26): every R→D message with an id stays until acked -------------------

  push(deviceId: string, msg: OutMsg): string {
    const id = typeof msg["id"] === "string" ? (msg["id"] as string) : `r${ulid(this.now())}`;
    if ((!this.sessionsOn && !mayOrder(msg.type)) || this.sleeps(msg.type)) return id;
    const full = { ...msg, id };
    this.db.run("INSERT INTO outbox (device, id, at, msg) VALUES (?, ?, ?, ?) ON CONFLICT (device, id) DO UPDATE SET msg = excluded.msg", deviceId, id, this.now(), JSON.stringify(full));
    this.toDevice(deviceId, full);
    return id;
  }

  /** Removes a message that the device answered, with `error` where it refused it, and returns it. */
  acked(deviceId: string, id: string, error: Record<string, unknown> | null = null): OutMsg | null {
    const row = this.db.one<{ msg: string }>("SELECT msg FROM outbox WHERE device = ? AND id = ?", deviceId, id);
    if (row === null) return null;
    this.db.run("DELETE FROM outbox WHERE device = ? AND id = ?", deviceId, id);
    this.waits.get(id)?.(error);
    return JSON.parse(row.msg) as OutMsg;
  }

  /** The error with which the device refuses a message within `ms`; null when it took it or says nothing. */
  refusal(id: string, ms: number): Promise<Record<string, unknown> | null> {
    return new Promise((done) => {
      const end = (error: Record<string, unknown> | null): void => {
        clearTimeout(late);
        this.waits.delete(id);
        done(error);
      };
      const late = setTimeout(end, ms, null);
      this.waits.set(id, end);
    });
  }

  drop(deviceId: string, id: string): void {
    this.db.run("DELETE FROM outbox WHERE device = ? AND id = ?", deviceId, id);
  }

  /**
   * Keeps a withdrawn message (never resent) so a late ack still finds it and gets `stale_epoch` (modes.md §5.4);
   * retired rows go after RETIRED_TTL_MS.
   */
  retire(deviceId: string, id: string, at: number): void {
    const row = this.db.one<{ msg: string }>("SELECT msg FROM outbox WHERE device = ? AND id = ?", deviceId, id);
    if (row === null) return;
    const msg = JSON.parse(row.msg) as OutMsg;
    msg["retired"] = true;
    this.db.run("UPDATE outbox SET msg = ?, at = ? WHERE device = ? AND id = ?", JSON.stringify(msg), at, deviceId, id);
  }

  pruneRetired(at: number): void {
    for (const r of this.db.all<{ device: string; id: string; msg: string; at: number }>("SELECT device, id, msg, at FROM outbox WHERE at < ?", at - RETIRED_TTL_MS)) {
      if ((JSON.parse(r.msg) as OutMsg)["retired"] === true) this.drop(r.device, r.id);
    }
  }

  dropWhere(deviceId: string, pred: (m: OutMsg) => boolean): void {
    for (const m of this.pending(deviceId)) if (pred(m)) this.drop(deviceId, m["id"] as string);
  }

  /** Unacked messages in the resend order of stream.md §4.1 step 4. */
  pending(deviceId: string): OutMsg[] {
    const rows = this.db.all<{ msg: string; at: number }>("SELECT msg, at FROM outbox WHERE device = ? ORDER BY at, id", deviceId);
    const msgs = rows.map((r, i) => ({ m: JSON.parse(r.msg) as OutMsg, i })).filter((x) => x.m["retired"] !== true && (this.sessionsOn || mayOrder(x.m.type)) && !this.sleeps(x.m.type));
    msgs.sort((a, b) => (PRIORITY[a.m.type] ?? 9) - (PRIORITY[b.m.type] ?? 9) || a.i - b.i);
    return msgs.map((x) => x.m);
  }

  /** Whether an unacked message went out on a connection, the one of now or the one that closed at `closedAt`. */
  wentOut(deviceId: string, id: string, closedAt: number | null): boolean {
    if (this.connected(deviceId)) return true;
    const row = this.db.one<{ at: number }>("SELECT at FROM outbox WHERE device = ? AND id = ?", deviceId, id);
    return row !== null && closedAt !== null && row.at < closedAt;
  }

  clearOutbox(deviceId: string): void {
    this.db.run("DELETE FROM outbox WHERE device = ?", deviceId);
  }
}
