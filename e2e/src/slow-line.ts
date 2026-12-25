// A line with a set speed for everything that goes over it: a TCP proxy in front of the hub on 127.0.0.1, as somebody's
// home connection is in front of Cloudflare. All connections share the speed, each direction has its own, and TLS passes
// through unread. The chaos suite's proxy (chaos/lib/proxy.ts) gives each connection a speed of its own instead.
import { createConnection, createServer, type Server, type Socket } from "node:net";

const TICK_MS = 20;
/** The most that one connection gets in a turn, so that no big download keeps a small answer waiting. */
const TURN_BYTES = 16 * 1024;
/** What a connection may have waiting before its sender is held. */
const WAITING_BYTES = 256 * 1024;

type Direction = "up" | "down";

interface Pipe {
  from: Socket;
  to: Socket;
  waiting: Buffer[];
  size: number;
  /** The receiver takes nothing now. */
  full: boolean;
  ended: boolean;
}

export class SlowLine {
  readonly bytes: Record<Direction, number> = { up: 0, down: 0 };
  readonly port: number;
  private readonly server: Server;
  private readonly pipes: Record<Direction, Set<Pipe>> = { up: new Set(), down: new Set() };
  private readonly sockets = new Set<Socket>();
  private timer: NodeJS.Timeout | undefined;
  private last = 0;

  constructor(o: { port: number; targetPort: number; bytesPerSecond: number }) {
    this.port = o.port;
    this.server = createServer({ allowHalfOpen: true }, (client) => {
      const hub = createConnection({ port: o.targetPort, host: "127.0.0.1", allowHalfOpen: true });
      for (const [s, other] of [[client, hub], [hub, client]] as const) {
        this.sockets.add(s);
        s.on("error", () => other.destroy()).on("close", () => {
          this.sockets.delete(s);
        });
      }
      this.pipe("up", client, hub);
      this.pipe("down", hub, client);
    });
    this.timer = setInterval(() => this.tick(o.bytesPerSecond), TICK_MS);
  }

  get url(): string {
    return `https://localhost:${this.port}`;
  }

  async listen(): Promise<void> {
    await new Promise<void>((resolve, reject) => this.server.once("error", reject).listen(this.port, "127.0.0.1", resolve));
    this.last = performance.now();
  }

  async close(): Promise<void> {
    clearInterval(this.timer);
    for (const s of this.sockets) s.destroy();
    await new Promise<void>((resolve) => this.server.close(() => resolve()));
  }

  private pipe(d: Direction, from: Socket, to: Socket): void {
    const p: Pipe = { from, to, waiting: [], size: 0, full: false, ended: false };
    this.pipes[d].add(p);
    from.on("data", (b: Buffer) => {
      p.waiting.push(b);
      p.size += b.length;
      if (p.size >= WAITING_BYTES) from.pause();
    });
    from.on("end", () => (p.ended = true));
    from.on("close", () => (p.ended = true));
    to.on("drain", () => (p.full = false));
    to.on("close", () => this.pipes[d].delete(p));
  }

  private tick(bytesPerSecond: number): void {
    const now = performance.now();
    // A test process that was held up does not make up for it with a burst of more than a tenth of a second.
    const each = (bytesPerSecond * Math.min(now - this.last, 100)) / 1000;
    this.last = now;
    for (const d of ["up", "down"] as const) {
      let left = Math.round(each);
      for (let moved = true; left > 0 && moved; ) {
        moved = false;
        for (const p of this.pipes[d]) {
          const head = p.waiting[0];
          if (left <= 0 || p.full || head === undefined) continue;
          const part = head.subarray(0, Math.min(left, TURN_BYTES));
          if (part.length === head.length) p.waiting.shift();
          else p.waiting[0] = head.subarray(part.length);
          p.size -= part.length;
          left -= part.length;
          this.bytes[d] += part.length;
          p.full = !p.to.write(part);
          moved = true;
          if (p.size < WAITING_BYTES) p.from.resume();
        }
        // The next one goes first in the next turn.
        const [first] = this.pipes[d];
        if (first !== undefined) {
          this.pipes[d].delete(first);
          this.pipes[d].add(first);
        }
      }
      for (const p of this.pipes[d]) {
        if (!p.ended || p.size > 0) continue;
        this.pipes[d].delete(p);
        p.to.end();
      }
    }
  }
}
