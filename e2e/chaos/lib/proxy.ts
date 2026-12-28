// A TCP fault proxy for the chaos suite (docs/PLAN.md "Chaos test"). It sits between a client (the laptop daemon, the
// runner, the phone) and the router on 127.0.0.1 and lets a test control every connection, per direction:
// - pass: bytes flow;
// - drop: bytes vanish (the sender's writes succeed, the peer never sees them; a FIN is lost too);
// - stall: bytes wait (the proxy stops reading, so TCP flow control holds the sender) and flow in order once the
//   direction passes again: nothing is lost;
// - slow: bytes flow at a set rate;
// - lossy: a part of the packets is lost on the way, as a sender's TCP sees it: the packet goes again after a timeout that
//   doubles with each loss, and everything behind it waits. A new connection waits in the same way for its first packet;
// plus whole-connection faults: reset (RST to both ends), half-open (both directions dropped; neither end gets a FIN
// or an RST, also when the other end closes, so each must notice through its own ping or idle timeouts) and a policy
// for new connections (pass; refuse = RST at once; hang = accepted but not connected until the policy is pass again,
// like SYNs lost in a partition that succeed once it heals).
// The proxy never reads or changes the bytes: TLS passes through, and the client still verifies the router's
// certificate (its SAN names localhost, not the port). Up = client → router, down = router → client.
import { createConnection, createServer, type Server, type Socket } from "node:net";

export type Direction = "up" | "down";
export type FlowMode = "pass" | "drop" | "stall" | "slow" | "lossy";
export interface Flow {
  mode: FlowMode;
  /** Bytes per second for `slow`. */
  bytesPerSecond?: number;
  /** The part of the packets that is lost for `lossy`, from 0 to below 1. */
  loss?: number;
}
export type AcceptPolicy = "pass" | "refuse" | "hang";

export interface LinkInfo {
  id: number;
  openedAt: number;
  /** When both ends were gone (null while either is open). */
  closedAt: number | null;
  /** How each end went: `end`, `error: <code>`, `reset by proxy`, `refused`, `proxy closed`; null while open. */
  clientEnd: string | null;
  upstreamEnd: string | null;
  /** Accepted under `hang` and not connected yet. */
  hung: boolean;
  flow: Record<Direction, FlowMode>;
  /** Bytes forwarded and bytes dropped, per direction. */
  bytes: Record<Direction, number>;
  dropped: Record<Direction, number>;
  /** Packets that were sent while the direction was `lossy`, each try counted, and those of them that were lost. */
  packets: Record<Direction, { sent: number; lost: number }>;
  /** Last time a byte arrived from each side (0 = never). */
  lastSeen: Record<Direction, number>;
}

export interface FaultRecord {
  at: number;
  action: string;
  /** Ids of the open links the action touched. */
  links: number[];
}

export interface FaultProxyOptions {
  /** Port the proxy listens on. */
  port: number;
  targetPort: number;
  /** Default 127.0.0.1 for both. */
  targetHost?: string;
  host?: string;
}

const SLOW_TICK_MS = 50;
/** One TCP segment on an ordinary line, and what a sender has under way in one round trip. */
const PACKET_BYTES = 1_460;
const WINDOW_PACKETS = 10;
const ROUND_TRIP_MS = 40;
/** The first timeout of a lost packet: Linux's shortest one. That of a connection's first packet is 1 s (RFC 6298). */
const RESEND_MS = 200;
const CONNECT_AGAIN_MS = 1_000;

/** Numbers from 0 to 1, the same ones in every run (mulberry32): a link loses the same packets again. */
function numbers(seed: number): () => number {
  let a = seed;
  return () => {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

/** A flow that lacks its number is a mistake of the test. */
function checked(flow: Flow): Flow {
  if (flow.mode === "slow" && !(typeof flow.bytesPerSecond === "number" && flow.bytesPerSecond > 0)) throw new Error("a slow flow needs bytesPerSecond > 0");
  if (flow.mode === "lossy" && !(typeof flow.loss === "number" && flow.loss >= 0 && flow.loss < 1)) throw new Error("a lossy flow needs loss from 0 to below 1");
  return { ...flow };
}

/** One direction of one link: reads `src`, writes `dst` as its flow says. */
class Pipe {
  flow: Flow;
  bytes = 0;
  dropped = 0;
  lastSeen = 0;
  readonly packets = { sent: 0, lost: 0 };
  /** How often the packet at the head was lost in a row. */
  private losses = 0;
  private readonly queue: Buffer[] = [];
  private queued = 0;
  private timer: NodeJS.Timeout | undefined;
  private waitingDrain = false;
  private srcEnded = false;
  private endSent = false;
  private stopped = false;

  constructor(
    private readonly src: Socket,
    private dst: Socket | null,
    flow: Flow,
    private readonly random: () => number,
  ) {
    this.flow = { ...flow };
    src.on("data", (chunk: Buffer) => this.onData(chunk));
    src.on("end", () => {
      this.srcEnded = true;
      this.pump();
    });
    this.pump();
  }

  /** The upstream socket of a link that was not connected yet. */
  attach(dst: Socket): void {
    this.dst = dst;
    this.pump();
  }

  set(flow: Flow): void {
    this.flow = checked(flow);
    clearInterval(this.timer);
    this.timer = undefined;
    if (flow.mode === "drop") {
      // Whatever waited is lost too: the network dropped it.
      this.dropped += this.queued;
      this.queue.length = 0;
      this.queued = 0;
    }
    this.pump();
  }

  stop(): void {
    this.stopped = true;
    clearInterval(this.timer);
    this.timer = undefined;
  }

  private onData(chunk: Buffer): void {
    this.lastSeen = Date.now();
    if (this.flow.mode === "drop") {
      this.dropped += chunk.length;
      return;
    }
    this.queue.push(chunk);
    this.queued += chunk.length;
    this.pump();
  }

  /** Moves waiting bytes on as the flow allows; the source is paused while bytes wait. */
  private pump(): void {
    if (this.stopped) return;
    const dst = this.dst;
    switch (this.flow.mode) {
      case "drop":
        this.src.resume();
        return;
      case "stall":
        this.src.pause();
        return;
      case "slow":
      case "lossy":
        if (dst === null) {
          this.src.pause();
          return;
        }
        if (this.queued > 0) {
          this.src.pause();
          if (this.timer !== undefined) return;
          if (this.flow.mode === "slow") this.timer = setInterval(() => this.slowTick(), SLOW_TICK_MS);
          else this.lossyRound();
        } else {
          this.src.resume();
          this.passEnd(dst);
        }
        return;
      case "pass":
        if (dst === null) {
          this.src.pause();
          return;
        }
        while (this.queue.length > 0 && !this.waitingDrain) {
          const chunk = this.queue.shift() as Buffer;
          this.queued -= chunk.length;
          this.write(dst, chunk);
        }
        if (this.waitingDrain) return;
        this.src.resume();
        this.passEnd(dst);
    }
  }

  /** The source's FIN goes on once every byte before it did. */
  private passEnd(dst: Socket): void {
    if (this.srcEnded && this.queued === 0 && !this.endSent && !dst.destroyed) {
      this.endSent = true;
      dst.end();
    }
  }

  /** One round trip: a window of packets, up to the first that is lost. */
  private lossyRound(): void {
    this.timer = undefined;
    const dst = this.dst;
    if (this.stopped || dst === null || this.flow.mode !== "lossy" || this.waitingDrain) return;
    let wait = ROUND_TRIP_MS;
    for (let n = 0; n < WINDOW_PACKETS && this.queued > 0 && !this.waitingDrain; n++) {
      this.packets.sent++;
      if (this.random() < (this.flow.loss as number)) {
        this.packets.lost++;
        wait = RESEND_MS * 2 ** this.losses++;
        break;
      }
      this.losses = 0;
      const part = this.take(PACKET_BYTES);
      this.write(dst, part);
    }
    if (this.waitingDrain) return; // its end goes on
    if (this.queued > 0) this.timer = setTimeout(() => this.lossyRound(), wait);
    else this.pump();
  }

  /** The next bytes that wait, at most `max` of them and never more than one piece of the source. */
  private take(max: number): Buffer {
    const head = this.queue[0] as Buffer;
    const part = head.subarray(0, max);
    if (part.length === head.length) this.queue.shift();
    else this.queue[0] = head.subarray(part.length);
    this.queued -= part.length;
    return part;
  }

  private slowTick(): void {
    const dst = this.dst;
    if (this.stopped || dst === null || this.flow.mode !== "slow" || this.waitingDrain) return;
    let budget = Math.max(1, Math.floor(((this.flow.bytesPerSecond as number) * SLOW_TICK_MS) / 1000));
    while (budget > 0 && this.queue.length > 0) {
      const part = this.take(budget);
      budget -= part.length;
      this.write(dst, part);
    }
    if (this.queued === 0) {
      clearInterval(this.timer);
      this.timer = undefined;
      this.pump();
    }
  }

  private write(dst: Socket, chunk: Buffer): void {
    if (dst.destroyed) return;
    this.bytes += chunk.length;
    if (!dst.write(chunk)) {
      this.waitingDrain = true;
      this.src.pause();
      dst.once("drain", () => {
        this.waitingDrain = false;
        this.pump();
      });
    }
  }
}

class Link {
  readonly openedAt = Date.now();
  closedAt: number | null = null;
  upstream: Socket | null = null;
  down: Pipe | null = null;
  readonly up: Pipe;
  clientEnd: string | null = null;
  upstreamEnd: string | null = null;
  readonly flows: Record<Direction, Flow>;
  readonly random: () => number;

  constructor(
    readonly id: number,
    readonly client: Socket,
    public hung: boolean,
    flows: Record<Direction, Flow>,
  ) {
    this.flows = { up: { ...flows.up }, down: { ...flows.down } };
    this.random = numbers(id);
    this.up = new Pipe(client, null, this.flows.up, this.random);
  }

  /** Whether a try to connect gets through, asked once for each try. */
  lostConnect(): boolean {
    return this.flows.up.mode === "lossy" && this.random() < (this.flows.up.loss as number);
  }

  setFlow(d: Direction, flow: Flow): void {
    this.flows[d] = { ...flow };
    if (d === "up") this.up.set(flow);
    else this.down?.set(flow);
  }

  /** Both directions drop: one end's close or reset never reaches the other. */
  get severed(): boolean {
    return this.flows.up.mode === "drop" && this.flows.down.mode === "drop";
  }

  info(): LinkInfo {
    const down = this.down;
    return {
      id: this.id,
      openedAt: this.openedAt,
      closedAt: this.closedAt,
      clientEnd: this.clientEnd,
      upstreamEnd: this.upstreamEnd,
      hung: this.hung,
      flow: { up: this.flows.up.mode, down: this.flows.down.mode },
      bytes: { up: this.up.bytes, down: down?.bytes ?? 0 },
      dropped: { up: this.up.dropped, down: down?.dropped ?? 0 },
      packets: { up: { ...this.up.packets }, down: { ...(down?.packets ?? { sent: 0, lost: 0 }) } },
      lastSeen: { up: this.up.lastSeen, down: down?.lastSeen ?? 0 },
    };
  }
}

export class FaultProxy {
  readonly o: Required<FaultProxyOptions>;
  /** Every fault action, in order, with the open links it touched (to prove where a fault landed). */
  readonly faults: FaultRecord[] = [];
  private server: Server | null = null;
  private readonly all = new Map<number, Link>();
  private nextId = 1;
  private accept: AcceptPolicy = "pass";
  /** Flows new links start with. */
  private readonly future: Record<Direction, Flow> = { up: { mode: "pass" }, down: { mode: "pass" } };

  constructor(o: FaultProxyOptions) {
    this.o = { targetHost: "127.0.0.1", host: "127.0.0.1", ...o };
  }

  get port(): number {
    return this.o.port;
  }

  /** `https://localhost:<port>`: the router's TLS name with the proxy's port. */
  httpsUrl(hostname = "localhost"): string {
    return `https://${hostname}:${this.o.port}`;
  }

  async start(): Promise<void> {
    const server = createServer({ pauseOnConnect: true, allowHalfOpen: true }, (client) => this.onConnection(client));
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject);
      server.listen(this.o.port, this.o.host, () => {
        server.off("error", reject);
        resolve();
      });
    });
    this.server = server;
  }

  /** Every link the proxy accepted, oldest first. */
  links(): LinkInfo[] {
    return [...this.all.values()].map((l) => l.info());
  }

  /** Links with at least one end still open, oldest first. */
  openLinks(): LinkInfo[] {
    return this.links().filter((l) => l.closedAt === null);
  }

  /**
   * Sets the flow of one direction (or both). By default it applies to the open links and to the links accepted from
   * now on; `existing: false` or `future: false` narrows it, `filter` picks open links. Returns the open links changed.
   */
  setFlow(dir: Direction | "both", flow: Flow, scope: { existing?: boolean; future?: boolean; filter?: (l: LinkInfo) => boolean } = {}): number[] {
    checked(flow);
    const dirs: Direction[] = dir === "both" ? ["up", "down"] : [dir];
    if (scope.future !== false) for (const d of dirs) this.future[d] = { ...flow };
    const touched: number[] = [];
    if (scope.existing !== false) {
      for (const l of this.openLinkObjects()) {
        if (scope.filter !== undefined && !scope.filter(l.info())) continue;
        for (const d of dirs) l.setFlow(d, flow);
        touched.push(l.id);
      }
    }
    const rate = flow.mode === "slow" ? ` ${flow.bytesPerSecond} B/s` : flow.mode === "lossy" ? ` ${flow.loss}` : "";
    const where = scope.existing === false ? " (new links)" : scope.future === false ? " (open links)" : "";
    this.record(`flow ${dir} ${flow.mode}${rate}${where}`, touched);
    return touched;
  }

  drop(dir: Direction | "both" = "both"): number[] {
    return this.setFlow(dir, { mode: "drop" });
  }

  stall(dir: Direction | "both" = "both"): number[] {
    return this.setFlow(dir, { mode: "stall" });
  }

  slow(bytesPerSecond: number, dir: Direction | "both" = "both"): number[] {
    return this.setFlow(dir, { mode: "slow", bytesPerSecond });
  }

  /** Loses this part of the packets, on the open links and on new ones, until it heals. */
  lossy(loss: number, dir: Direction | "both" = "both"): number[] {
    return this.setFlow(dir, { mode: "lossy", loss });
  }

  /** RST to both ends of the open links (all, or those `filter` picks). New links are not affected. */
  reset(filter?: (l: LinkInfo) => boolean): number[] {
    const touched: number[] = [];
    for (const l of this.openLinkObjects()) {
      if (filter !== undefined && !filter(l.info())) continue;
      touched.push(l.id);
      this.kill(l, "client", "reset by proxy");
      this.kill(l, "upstream", "reset by proxy");
    }
    this.record("reset", touched);
    return touched;
  }

  /**
   * Makes the open links (all, or those `filter` picks) half-open: both directions drop and neither end hears of the
   * other's FIN or RST from now on. New links are not affected.
   */
  halfOpen(filter?: (l: LinkInfo) => boolean): number[] {
    const touched: number[] = [];
    for (const l of this.openLinkObjects()) {
      if (filter !== undefined && !filter(l.info())) continue;
      l.setFlow("up", { mode: "drop" });
      l.setFlow("down", { mode: "drop" });
      touched.push(l.id);
    }
    this.record("half-open", touched);
    return touched;
  }

  /** What happens to connections accepted from now on; `pass` also connects the hung ones. */
  setAccept(policy: AcceptPolicy): void {
    this.accept = policy;
    this.record(`accept ${policy}`, []);
    if (policy === "pass") for (const l of this.openLinkObjects()) if (l.hung) this.connect(l);
  }

  /** A full network loss through this proxy: open links drop both ways (half-open) and new connections hang. */
  partition(): number[] {
    this.setAccept("hang");
    const touched = this.setFlow("both", { mode: "drop" }, { future: false });
    // Links accepted during the partition hang, so their flows stay pass for when it heals.
    return touched;
  }

  /** Everything passes again: open links (stalled bytes flow in order), new links, and hung connections connect. */
  heal(): void {
    this.setFlow("both", { mode: "pass" });
    this.setAccept("pass");
  }

  /** Closes the listener and resets every open link. */
  async close(): Promise<void> {
    for (const l of this.openLinkObjects()) {
      this.kill(l, "client", "proxy closed");
      this.kill(l, "upstream", "proxy closed");
    }
    const server = this.server;
    this.server = null;
    if (server !== null) await new Promise<void>((resolve) => server.close(() => resolve()));
  }

  private openLinkObjects(): Link[] {
    return [...this.all.values()].filter((l) => l.closedAt === null);
  }

  private record(action: string, links: number[]): void {
    this.faults.push({ at: Date.now(), action, links });
  }

  private onConnection(client: Socket): void {
    const id = this.nextId++;
    client.setNoDelay(true);
    const link = new Link(id, client, this.accept === "hang", this.future);
    this.all.set(id, link);
    client.on("error", (err) => this.ended(link, "client", `error: ${(err as NodeJS.ErrnoException).code ?? err.message}`, true));
    client.on("close", () => this.ended(link, "client", "end", false));
    if (this.accept === "refuse") {
      this.kill(link, "client", "refused");
      return;
    }
    if (!link.hung) this.connect(link);
  }

  /** `again` is the wait after this try, when its packet is lost. */
  private connect(link: Link, again = CONNECT_AGAIN_MS): void {
    if (link.closedAt !== null || link.client.destroyed) return;
    link.hung = false;
    if (link.lostConnect()) {
      setTimeout(() => this.connect(link, again * 2), again).unref();
      return;
    }
    const upstream = createConnection({ host: this.o.targetHost, port: this.o.targetPort, allowHalfOpen: true });
    upstream.setNoDelay(true);
    upstream.pause();
    link.upstream = upstream;
    upstream.on("connect", () => {
      link.down = new Pipe(upstream, link.client, link.flows.down, link.random);
      link.up.attach(upstream);
    });
    upstream.on("error", (err) => this.ended(link, "upstream", `error: ${(err as NodeJS.ErrnoException).code ?? err.message}`, true));
    upstream.on("close", () => this.ended(link, "upstream", "end", false));
  }

  /** One end is gone. Unless the link is severed, the other end follows (an RST stays an RST). */
  private ended(link: Link, side: "client" | "upstream", why: string, wasError: boolean): void {
    if (side === "client" && link.clientEnd === null) link.clientEnd = why;
    if (side === "upstream" && link.upstreamEnd === null) link.upstreamEnd = why;
    const other = side === "client" ? "upstream" : "client";
    const otherSocket = other === "client" ? link.client : link.upstream;
    if (!link.severed && otherSocket !== null && !otherSocket.destroyed) {
      if (wasError) this.kill(link, other, `${side} reset`);
      else this.kill(link, other, `${side} closed`, false);
    }
    this.settle(link);
  }

  private kill(link: Link, side: "client" | "upstream", why: string, reset = true): void {
    const s = side === "client" ? link.client : link.upstream;
    if (side === "client" && link.clientEnd === null) link.clientEnd = why;
    if (side === "upstream" && link.upstreamEnd === null) link.upstreamEnd = why;
    if (s !== null && !s.destroyed) {
      s.on("error", () => {});
      if (reset) s.resetAndDestroy();
      else s.destroy();
    }
    this.settle(link);
  }

  private settle(link: Link): void {
    if (link.closedAt !== null) return;
    const clientGone = link.client.destroyed;
    const upstreamGone = link.upstream === null || link.upstream.destroyed;
    if (!clientGone || !upstreamGone) return;
    if (link.upstream === null && link.upstreamEnd === null) link.upstreamEnd = "never connected";
    link.closedAt = Date.now();
    link.up.stop();
    link.down?.stop();
  }
}

/** Starts a proxy on `port` to `targetPort` (both on 127.0.0.1 by default). */
export async function startProxy(o: FaultProxyOptions): Promise<FaultProxy> {
  const p = new FaultProxy(o);
  await p.start();
  return p;
}
