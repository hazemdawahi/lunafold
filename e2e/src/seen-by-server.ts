// All that a server hears from the hub: an HTTPS proxy on 127.0.0.1 between the runner and the hub that keeps every byte
// of every answer and every WebSocket message, unpacked. `hears` looks for a word in it, also inside of git's own packed
// objects, and `words` does the same for a folder of the server's disk.
import { readdirSync, readFileSync, readlinkSync } from "node:fs";
import { request as httpsRequest, createServer, type Server } from "node:https";
import type { IncomingMessage, ServerResponse } from "node:http";
import { join } from "node:path";
import { connect as tlsConnect } from "node:tls";
import type { Duplex } from "node:stream";
import { brotliDecompressSync, constants, gunzipSync, inflateSync, zstdDecompressSync } from "node:zlib";
import type { Certificates } from "./tls.ts";

interface Heard {
  /** The request that it answers, or "message" for one of the socket. */
  what: string;
  body: Buffer;
}

export class SeenByServer {
  /** In the order in which they came. */
  readonly heard: Heard[] = [];
  readonly port: number;
  /** What the proxy could not read, which would make its answer worth nothing. */
  readonly unread: string[] = [];
  private readonly server: Server;
  private readonly sockets = new Set<Duplex>();
  private gate: { left: number; reached: () => void; open: Promise<void> } | null = null;
  private letGo: () => void = () => {};

  constructor(o: { port: number; hub: string; certs: Certificates }) {
    this.port = o.port;
    const hub = new URL(o.hub);
    const target = { host: "127.0.0.1", port: Number(hub.port), servername: hub.hostname, ca: o.certs.caPem };
    this.server = createServer({ key: readFileSync(o.certs.keyPath), cert: readFileSync(o.certs.certPath) }, (req, res) => void this.pass(req, res, target));
    this.server.on("connection", (s) => this.track(s));
    this.server.on("upgrade", (req: IncomingMessage, client: Duplex, head: Buffer) => {
      const line = tlsConnect(target);
      this.track(line);
      const drop = (): void => void (client.destroy(), line.destroy());
      client.on("error", drop).on("close", drop);
      line.on("error", drop).on("close", drop);
      // Without extensions no message is packed.
      const headers = req.rawHeaders.flatMap((v, i) => (i % 2 === 1 || /^sec-websocket-extensions$/i.test(v) ? [] : [`${v}: ${req.rawHeaders[i + 1]}`]));
      line.write(`${req.method} ${req.url} HTTP/1.1\r\n${headers.join("\r\n")}\r\n\r\n`);
      line.write(head);
      const messages = new Messages((body) => this.heard.push({ what: "message", body }), (why) => this.unread.push(why));
      line.on("data", (b: Buffer) => {
        messages.take(b);
        client.write(b);
      });
      client.on("data", (b: Buffer) => line.write(b));
    });
  }

  get url(): string {
    return `https://localhost:${this.port}`;
  }

  async listen(): Promise<void> {
    await new Promise<void>((resolve, reject) => this.server.once("error", reject).listen(this.port, "127.0.0.1", resolve));
  }

  async close(): Promise<void> {
    this.letGo();
    for (const s of this.sockets) s.destroy();
    await new Promise<void>((resolve) => this.server.close(() => resolve()));
  }

  /** Answers `n` more requests for contents and holds the next one. Resolves when it is there; `release` lets it go on. */
  holdContentsAfter(n: number): Promise<void> {
    return new Promise((reached) => {
      this.gate = { left: n, reached, open: new Promise((open) => (this.letGo = open)) };
    });
  }

  release(): void {
    this.gate = null;
    this.letGo();
  }

  /** The net is away for a moment: every line breaks, and the server comes back by itself. */
  cut(): void {
    for (const s of this.sockets) s.destroy();
  }

  /** Where a word is in what the server heard: the requests, each once. */
  hears(word: string): string[] {
    return [...new Set(this.heard.filter((h) => has(h.body, word)).map((h) => h.what))];
  }

  private track(s: Duplex): void {
    this.sockets.add(s);
    s.on("error", () => {}).on("close", () => this.sockets.delete(s));
  }

  private async pass(req: IncomingMessage, res: ServerResponse, target: object): Promise<void> {
    const what = `${req.method} ${req.url}`;
    const gate = this.gate;
    if (gate !== null && /^\/v1\/blobs\/(batch-get|[0-9a-f]{64})/.test(req.url ?? "") && ["GET", "POST"].includes(req.method ?? "") && gate.left-- <= 0) {
      gate.reached();
      await gate.open;
    }
    const up = httpsRequest({ ...target, method: req.method, path: req.url, headers: req.headers, agent: false }, (answer) => {
      res.writeHead(answer.statusCode ?? 502, answer.rawHeaders);
      const parts: Buffer[] = [];
      answer.on("data", (b: Buffer) => parts.push(b));
      // What was cut in the middle came to the server as far as it came.
      answer.on("close", () => this.heard.push({ what, body: Buffer.concat([Buffer.from(`${answer.rawHeaders.join("\n")}\n`), this.unpack(what, answer.headers["content-encoding"], Buffer.concat(parts))]) }));
      answer.on("error", () => res.destroy());
      answer.pipe(res);
    });
    up.on("error", () => res.destroy());
    res.on("close", () => up.destroy());
    req.on("error", () => up.destroy());
    req.pipe(up);
  }

  private unpack(what: string, encoding: string | undefined, body: Buffer): Buffer {
    try {
      const all = { finishFlush: constants.Z_SYNC_FLUSH };
      switch (encoding ?? "identity") {
        case "identity":
          return body;
        case "gzip":
          return body.length === 0 ? body : gunzipSync(body, all);
        case "br":
          return body.length === 0 ? body : brotliDecompressSync(body, { finishFlush: constants.BROTLI_OPERATION_FLUSH });
        case "zstd":
          return body.length === 0 ? body : zstdDecompressSync(body);
      }
    } catch (err) {
      this.unread.push(`${what}: ${String(err)}`);
      return body;
    }
    this.unread.push(`${what}: packed as ${encoding}`);
    return body;
  }
}

/** The messages of one side of a WebSocket (RFC 6455 §5.2), behind the answer to its handshake. */
class Messages {
  private left = Buffer.alloc(0);
  private open = false;
  private parts: Buffer[] = [];
  private readonly one: (body: Buffer) => void;
  private readonly unread: (why: string) => void;

  constructor(one: (body: Buffer) => void, unread: (why: string) => void) {
    this.one = one;
    this.unread = unread;
  }

  take(b: Buffer): void {
    this.left = Buffer.concat([this.left, b]);
    if (!this.open) {
      const end = this.left.indexOf("\r\n\r\n");
      if (end < 0) return;
      this.one(this.left.subarray(0, end));
      this.left = this.left.subarray(end + 4);
      this.open = true;
    }
    for (;;) {
      const f = this.left;
      if (f.length < 2) return;
      const [first, second] = [f[0]!, f[1]!];
      const short = second & 0x7f;
      const at = short === 127 ? 10 : short === 126 ? 4 : 2;
      if (f.length < at) return;
      const size = short === 127 ? Number(f.readBigUInt64BE(2)) : short === 126 ? f.readUInt16BE(2) : short;
      if ((second & 0x80) !== 0 || (first & 0x70) !== 0) this.unread("a message of the hub is masked or packed");
      if (f.length < at + size) return;
      this.parts.push(Buffer.from(f.subarray(at, at + size)));
      this.left = f.subarray(at + size);
      if ((first & 0x80) !== 0) this.one(Buffer.concat(this.parts.splice(0)));
    }
  }
}

/** Whether a word is in some bytes, also in a packed object of git (zlib) in them. */
export function has(bytes: Buffer, word: string): boolean {
  if (bytes.includes(word)) return true;
  for (let i = bytes.indexOf(0x78); i >= 0 && i + 2 < bytes.length; i = bytes.indexOf(0x78, i + 1)) {
    if (((0x78 << 8) | bytes[i + 1]!) % 31 !== 0 || (bytes[i + 1]! & 0x20) !== 0) continue;
    try {
      if (inflateSync(bytes.subarray(i), { finishFlush: constants.Z_SYNC_FLUSH }).includes(word)) return true;
    } catch {
      // no packed object begins here
    }
  }
  return false;
}

/** The paths below some folders of a disk whose name, link or content has a word. */
export function words(word: string, ...roots: string[]): string[] {
  const found: string[] = [];
  const walk = (dir: string): void => {
    for (const e of readdirSync(dir, { withFileTypes: true })) {
      const at = join(dir, e.name);
      if (e.name.includes(word)) found.push(at);
      else if (e.isSymbolicLink() && readlinkSync(at).includes(word)) found.push(at);
      else if (e.isFile() && has(readFileSync(at), word)) found.push(at);
      if (e.isDirectory()) walk(at);
    }
  };
  for (const r of roots) walk(r);
  return found;
}
