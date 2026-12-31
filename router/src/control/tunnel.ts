// The tunnel of two devices (stream.md §12.2): the object joins their two sockets and passes every message on unread. One kind
// is for the forwarded ports of a computer and a server, the other for a big file between two computers.
// What it knows of a socket is in the socket's attachment, which survives a hibernation and an update of the hub.
import { DEFAULTS, TUNNEL_READY } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { utcDay } from "../lib/clock.ts";
import { ulid } from "../lib/ids.ts";
import type { App } from "./app.ts";
import { refusal } from "./launch.ts";
import type { Principal } from "./types.ts";
import { RATE_WINDOW_MS } from "./ws.ts";

const RATE_MAX = (DEFAULTS.tunnelMessagesPerSecondMax * RATE_WINDOW_MS) / 1000;
interface TunnelInfo {
  kind: "tunnel";
  deviceId: string;
  /** The tag that the sockets of both sides have: `tun:<laptop's id>.<machine's id>`, or `rel:<receiver's id>.<giver's id>`. */
  pair: string;
  /** Null while it waits; then an id that it shares with the one socket it was joined to, and never with a later one. */
  joined: string | null;
  /** Its messages of that UTC day which the row does not hold yet (daycount.ts). */
  day: string;
  n: number;
  rateStart: number;
  rateCount: number;
}

const relayTag = (to: string, from: string): string => `rel:${to}.${from}`;

export class Tunnels {
  constructor(
    private readonly ctx: DurableObjectState,
    private readonly app: App,
  ) {
    app.data.desk.transfers.relayEnded = (to, from) => this.closeTag(relayTag(to, from));
  }

  /** Null for a socket that is not a tunnel's. */
  info(ws: WebSocket): TunnelInfo | null {
    const t = ws.deserializeAttachment() as { kind?: unknown } | null;
    return t?.kind === "tunnel" ? (t as TunnelInfo) : null;
  }

  private open(tag: string): WebSocket[] {
    return this.ctx.getWebSockets(tag).filter((ws) => ws.readyState === WebSocket.OPEN);
  }

  private other(ws: WebSocket, t: TunnelInfo): WebSocket | null {
    return (t.joined !== null && this.open(t.pair).find((o) => o !== ws && this.info(o)?.joined === t.joined)) || null;
  }

  /** The tag of the pair, or a refusal. `data`: for a big file, which is there while the two have a transfer (data-moves.md §5.8). */
  private pairOf(deviceId: string, laptop: boolean, peer: string, data: boolean): string {
    const { app } = this;
    if (data) {
      const relay = laptop && app.bigFilesOn ? app.data.desk.transfers.relay(deviceId, peer) : null;
      if (relay === null) throw new FilesError("forbidden", "the two computers have no transfer");
      return relayTag(relay.to, relay.from);
    }
    if (!app.awake("ports")) throw refusal("ports");
    if (!app.forwards.shares(deviceId, peer)) throw new FilesError("forbidden", "the two devices share no forwarded port");
    return `tun:${laptop ? `${deviceId}.${peer}` : `${peer}.${deviceId}`}`;
  }

  /** The last checks before an upgrade; then the socket is joined to the other side's, if that waits already. */
  accept(ws: WebSocket, principal: Principal, peer: string, at: number, data = false): void {
    const { app } = this;
    if (principal.kind !== "device") throw new FilesError("forbidden", "a device token is required", { required: ["laptop", "machine"] });
    const deviceId = principal.id;
    const pair = this.pairOf(deviceId, principal.deviceKind === "laptop", peer, data);
    if (!app.hub.connected(deviceId)) throw new FilesError("invalid_state", "the device's own connection comes first", { state: "not_connected" });
    const resetAt = app.day.pausedUntil(at);
    if (resetAt !== null) {
      throw new FilesError("platform_quota_exceeded", "the rest of today's free requests is for sync and sessions", { quota: "doRequestsPerDay", resetAt, retryAfterMs: resetAt - at });
    }
    for (const o of this.open(pair)) if (this.info(o)!.deviceId === deviceId) this.end(o, 4409, "replaced");
    // A side that was joined before never meets a new one: its end is in the middle of the old connection.
    for (const o of this.open(pair)) if (this.info(o)!.joined !== null) this.end(o, 1001, "peer_gone");
    const [waiting] = this.open(pair);
    const joined = waiting === undefined ? null : ulid(at);
    this.ctx.acceptWebSocket(ws, ["kind:tunnel", `tdev:${deviceId}`, pair]);
    ws.serializeAttachment({ kind: "tunnel", deviceId, pair, joined, day: "", n: 0, rateStart: at, rateCount: 0 } satisfies TunnelInfo);
    if (waiting === undefined) return;
    waiting.serializeAttachment({ ...this.info(waiting), joined });
    for (const o of [waiting, ws]) o.send(TUNNEL_READY);
  }

  /**
   * Counts one message and passes it on. Nothing may be awaited before the send, or two messages change places. True
   * when the entry must end like every other one (App.afterEntry), because the count of the day asks for it.
   */
  onMessage(ws: WebSocket, t: TunnelInfo, data: string | ArrayBuffer, at: number): boolean {
    const day = utcDay(at);
    t.n = t.day === day ? t.n + 1 : 1;
    t.day = day;
    if (at - t.rateStart >= RATE_WINDOW_MS) {
      t.rateStart = at;
      t.rateCount = 0;
    }
    t.rateCount += 1;
    ws.serializeAttachment(t);
    // What was on its way when the two were closed still arrives: it counts, and finds nobody.
    const other = this.other(ws, t);
    if (typeof data === "string" || t.joined === null) this.end(ws, 4000, "invalid_message");
    else if (data.byteLength > DEFAULTS.tunnelMessageMaxBytes) this.end(ws, 1009, "too_big");
    else if (other === null) this.end(ws, 1001, "peer_gone");
    else if (t.rateCount > RATE_MAX || other.bufferedAmount > DEFAULTS.tunnelBufferBytes) this.end(ws, 4429, "rate_limited");
    else other.send(data);
    return this.app.day.due(at);
  }

  /** The attachment goes with the socket, so its count moves on; one runtime still lists the socket now, another does not. */
  onClose(ws: WebSocket, t: TunnelInfo, at: number): void {
    ws.serializeAttachment({ ...t, n: 0 });
    if (t.day === utcDay(at)) this.app.day.add(at, t.n);
    const other = this.other(ws, t);
    if (other !== null) this.app.hub.close(other, 1001, "peer_gone");
  }

  /** Every tunnel of a device: its own connection ended (1001), or it was revoked (4401). */
  closeDevice(deviceId: string, code: number, reason: string): void {
    for (const ws of this.open(`tdev:${deviceId}`)) this.end(ws, code, reason);
  }

  /** The last forward between the two was deleted. */
  closePair(laptop: string, machine: string): void {
    this.closeTag(`tun:${laptop}.${machine}`);
  }

  private closeTag(tag: string): void {
    for (const ws of this.open(tag)) this.app.hub.close(ws, 1000, "normal");
  }

  closeAll(code: number, reason: string): void {
    for (const ws of this.open("kind:tunnel")) this.app.hub.close(ws, code, reason);
  }

  /** Closes a socket with the code, and the one it is joined to with `1001 peer_gone`. */
  private end(ws: WebSocket, code: number, reason: string): void {
    const other = this.other(ws, this.info(ws)!);
    this.app.hub.close(ws, code, reason);
    if (other !== null) this.app.hub.close(other, 1001, "peer_gone");
  }

  // -- the day's count (daycount.ts) ------------------------------------------------------------------

  counted(day: string): number {
    let n = 0;
    for (const ws of this.ctx.getWebSockets("kind:tunnel")) {
      const t = this.info(ws);
      if (t?.day === day) n += t.n;
    }
    return n;
  }

  uncount(): void {
    for (const ws of this.ctx.getWebSockets("kind:tunnel")) {
      const t = this.info(ws);
      if (t !== null && t.n > 0) ws.serializeAttachment({ ...t, n: 0 });
    }
  }
}
