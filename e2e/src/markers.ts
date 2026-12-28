// Is a word of a private folder anywhere at the hub (keep-here.md §1, §2)? Words that stand nowhere else are written into its
// files, names, commits and conversations, and this looks for them in all that a hub gets and keeps: every request and
// message of a device (`Wire`), every value of every table, every blob and checkpoint of the bucket, and the hub's logs.
// A search that finds nothing proves nothing, so a test always looks for the words of a project that syncs as well.
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync } from "node:fs";
import type { IncomingMessage } from "node:http";
import { createServer, request, type Server } from "node:https";
import { tmpdir } from "node:os";
import { join, relative } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { connect, type TLSSocket } from "node:tls";
import { constants, gunzipSync, inflateSync, zstdDecompressSync } from "node:zlib";
import { createHash } from "node:crypto";
import type { Duplex } from "node:stream";
import { forms, steady } from "./holding.ts";

/** One request or message that a device sent to the hub, with its headers. */
export interface Sent {
  what: string;
  bytes: Buffer;
  /** What it signed in with: `Bearer <its token>`. */
  by: string;
}

/** A line between the devices and the hub that writes down everything that they send. */
export class Wire {
  readonly sent: Sent[] = [];
  private readonly open = new Set<Duplex>();

  private constructor(
    private readonly server: Server,
    readonly url: string,
  ) {}

  static async start(o: { port: number; hubPort: number; host: string; key: string; cert: string }): Promise<Wire> {
    const server = createServer({ key: readFileSync(o.key), cert: readFileSync(o.cert), ALPNProtocols: ["http/1.1"] });
    const wire = new Wire(server, `https://${o.host}:${o.port}`);
    const to = { host: "127.0.0.1", port: o.hubPort, servername: o.host, rejectUnauthorized: false }; // the hub of this run
    server.on("connection", (s) => wire.keep(s));
    server.on("request", (req, res) => {
      const sent = wire.begins(`${req.method} ${req.url}`, req);
      const up = request({ ...to, method: req.method, path: req.url, headers: req.headers, agent: false }, (answer) => {
        res.writeHead(answer.statusCode ?? 502, answer.headers);
        answer.pipe(res);
      });
      up.on("error", () => res.destroy());
      req.on("error", () => up.destroy());
      res.on("close", () => up.destroy());
      req.on("data", (part: Buffer) => sent(part));
      req.pipe(up);
    });
    server.on("upgrade", (req, socket: Duplex, head: Buffer) => {
      const what = `messages on ${req.url}`;
      wire.begins(`GET ${req.url}`, req);
      const up = connect({ ...to, ALPNProtocols: ["http/1.1"] });
      wire.keep(up);
      // Without its extensions no message is compressed.
      const headers = Object.entries(req.headers).filter(([name]) => name !== "sec-websocket-extensions").map(([name, value]) => `${name}: ${String(value)}\r\n`);
      up.write(`GET ${req.url} HTTP/1.1\r\n${headers.join("")}\r\n`);
      const read = frames((bytes) => wire.sent.push({ what, bytes, by: req.headers.authorization ?? "" }));
      const pass = (part: Buffer) => (read(part), up.write(part));
      if (head.length > 0) pass(head);
      socket.on("data", pass);
      up.pipe(socket);
      for (const [one, other] of [[socket, up], [up, socket]] as [Duplex, Duplex | TLSSocket][]) {
        one.on("error", () => other.destroy());
        one.on("close", () => other.destroy());
      }
    });
    await new Promise<void>((resolve, reject) => server.once("error", reject).listen(o.port, "127.0.0.1", resolve));
    return wire;
  }

  private keep(s: Duplex): void {
    this.open.add(s);
    s.on("close", () => this.open.delete(s));
    s.on("error", () => {});
  }

  /** Writes down the start of a request; what it returns adds a part of the body. A body that is cut off counts too. */
  private begins(what: string, req: IncomingMessage): (part: Buffer) => void {
    const one: Sent = { what, bytes: Buffer.from(`${what}\n${req.rawHeaders.join("\n")}\n\n`), by: req.headers.authorization ?? "" };
    this.sent.push(one);
    return (part) => void (one.bytes = Buffer.concat([one.bytes, part]));
  }

  async close(): Promise<void> {
    for (const s of this.open) s.destroy();
    await new Promise<void>((resolve) => this.server.close(() => resolve()));
  }
}

/** Reads the frames of a WebSocket client (RFC 6455 §5.2) and gives each message without its mask, a ping's text too. */
export function frames(message: (bytes: Buffer) => void): (part: Buffer) => void {
  let rest: Buffer = Buffer.alloc(0);
  let whole: Buffer[] = [];
  return (part) => {
    rest = Buffer.concat([rest, part]);
    for (;;) {
      if (rest.length < 2) return;
      const short = rest[1]! & 0x7f;
      const at = short === 126 ? 4 : short === 127 ? 10 : 2;
      const masked = (rest[1]! & 0x80) !== 0;
      const start = at + (masked ? 4 : 0);
      if (rest.length < start) return;
      const size = short === 126 ? rest.readUInt16BE(2) : short === 127 ? Number(rest.readBigUInt64BE(2)) : short;
      if (rest.length < start + size) return;
      const data = Buffer.from(rest.subarray(start, start + size));
      if (masked) for (let i = 0; i < size; i++) data[i]! ^= rest[at + (i % 4)]!;
      const [first] = rest;
      rest = rest.subarray(start + size);
      if ((first! & 0x08) !== 0) message(data); // a control frame may stand between the parts of a message
      else {
        whole.push(data);
        if ((first! & 0x80) !== 0) message(Buffer.concat(whole.splice(0)));
      }
    }
  };
}

/** The bytes, and what is packed in them: git keeps its objects in zlib, and a request may have several behind each other. */
export function unpacked(bytes: Buffer): Buffer[] {
  const out = [bytes];
  const cut = { finishFlush: constants.Z_SYNC_FLUSH };
  for (let i = 0; i + 4 < bytes.length; i++) {
    const [a, b] = [bytes[i]!, bytes[i + 1]!];
    const how =
      a === 0x78 && ((a << 8) | b) % 31 === 0 ? (p: Buffer) => inflateSync(p, cut)
      : a === 0x1f && b === 0x8b && bytes[i + 2] === 8 ? (p: Buffer) => gunzipSync(p, cut)
      : bytes.readUInt32LE(i) === 0xfd2fb528 ? (p: Buffer) => zstdDecompressSync(p)
      : null;
    if (how === null) continue;
    try {
      const plain = how(bytes.subarray(i));
      if (plain.length > 0) out.push(plain);
    } catch {
      // two bytes that only look like the start of something packed
    }
  }
  return out;
}

export const sha256 = (bytes: Buffer): string => createHash("sha256").update(bytes).digest("hex");

/** A word in each form in which bytes hold it; the hash of a file is also there as bytes. */
const looks = (word: string): (string | Buffer)[] => [...forms(word), ...(/^[0-9a-f]{64}$/.test(word) ? [Buffer.from(word, "hex")] : [])];

/** The words that stand in these bytes, whatever the letter case. */
export function wordsIn(bytes: Buffer, words: readonly string[]): string[] {
  const parts = unpacked(bytes);
  const small = parts.map((p) => p.toString("latin1").toLowerCase());
  return words.filter((w) => small.some((p) => p.includes(w.toLowerCase())) || looks(w).some((form) => parts.some((p) => p.includes(form))));
}

/** Where the words stand: `<place>: <word>`, each once. */
export type Found = string[];

const isDatabase = (bytes: Buffer): boolean => bytes.subarray(0, 16).toString("latin1") === "SQLite format 3\0";

/** Every value of every table, read from a copy: the hub goes on writing. */
function inTables(file: string, name: string, words: readonly string[]): Found {
  const dir = mkdtempSync(join(tmpdir(), "lf-look-"));
  try {
    for (let i = 0; ; i++) {
      try {
        for (const end of ["", "-wal", "-shm"]) if (existsSync(file + end)) copyFileSync(file + end, join(dir, `copy${end}`));
        const db = new DatabaseSync(join(dir, "copy"));
        try {
          const out = new Set<string>();
          for (const { name: table } of db.prepare("SELECT name FROM sqlite_master WHERE type = 'table'").all() as { name: string }[]) {
            const all = db.prepare(`SELECT * FROM "${table}"`);
            all.setReadBigInts(true);
            for (const row of all.iterate() as Iterable<Record<string, unknown>>) {
              const bytes = Buffer.concat(Object.values(row).map((v) => (v instanceof Uint8Array ? Buffer.from(v) : Buffer.from(`${String(v)}\n`))));
              for (const w of wordsIn(bytes, words)) out.add(`the table ${table} of ${name}: ${w}`);
            }
          }
          return [...out];
        } finally {
          db.close();
        }
      } catch (err) {
        if (i === 9) throw err; // the copy was made in the middle of a change
        rmSync(dir, { recursive: true, force: true });
        mkdirSync(dir);
      }
    }
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

/** Everything that a hub holds and got, as `find` looks through it. */
export interface Hub {
  /** The folder of its storage: the objects' databases and the bucket. */
  state: string;
  logs: string[];
  wire: Wire;
}

export const filesBelow = (dir: string): string[] =>
  existsSync(dir) ? steady(() => readdirSync(dir, { recursive: true, withFileTypes: true }).filter((e) => e.isFile()).map((e) => join(e.parentPath, e.name))) : [];

/** Every place at the hub where one of the words stands. */
export function find(hub: Hub, words: readonly string[]): Found {
  const out = new Set<string>();
  for (const file of [...filesBelow(hub.state), ...hub.logs.flatMap((l) => (existsSync(l) && statSync(l).isDirectory() ? filesBelow(l) : [l]))]) {
    let bytes: Buffer;
    try {
      bytes = readFileSync(file);
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === "ENOENT") continue;
      throw err;
    }
    const name = file.startsWith(hub.state) ? relative(hub.state, file) : file;
    for (const w of words.filter((x) => name.includes(x))) out.add(`the name of ${name}: ${w}`);
    if (isDatabase(bytes)) for (const f of inTables(file, name, words)) out.add(f);
    for (const w of wordsIn(bytes, words)) out.add(`the bytes of ${name}: ${w}`);
  }
  for (const { what, bytes } of hub.wire.sent) for (const w of wordsIn(bytes, words)) out.add(`${what.split("?")[0]}: ${w}`);
  return [...out];
}
