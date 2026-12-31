// A hub that lies: a program between the machines and the real test hub, on 127.0.0.1. Without a hook it passes on every
// byte. With one it changes, repeats, holds back, reorders, invents or drops what the hub says: answers, pieces of files
// and messages. `data` writes straight into the hub's own tables.
//
// It knows nothing of how a change or a command is signed. A lie begins with something true that passed by (`structuredClone`
// of it) and changes only the fields that the contract names today, so whatever else stands beside them goes along.
import { createHash } from "node:crypto";
import { cpSync, readdirSync, readFileSync, rmSync } from "node:fs";
import type { IncomingHttpHeaders, IncomingMessage, ServerResponse } from "node:http";
import { createServer, request, type Server } from "node:https";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import type { Duplex } from "node:stream";
import { crc32 } from "node:zlib";
import WebSocket, { WebSocketServer } from "ws";
import type { RouterInstance } from "./router.ts";
import type { Certificates } from "./tls.ts";
import { waitFor } from "./wait.ts";

/** One message of the stream (contracts/stream.md §2). */
export type Message = Record<string, unknown> & { type: string };
/** An answer to a request, before the machine gets it. */
export interface Answer {
  status: number;
  headers: IncomingHttpHeaders;
  body: Buffer;
}
/** An entry of the index and of the change feed (contracts/state.md §2.3), with whatever stands beside these fields. */
export type HubEntry = Record<string, unknown> & { path: string; kind: string; version: number };
/** One path of a change (state.md §6). */
export type HubItem = Record<string, unknown> & { path: string; op: string; entry: HubEntry | null };
export type HubChange = Record<string, unknown> & { seq: number; deviceId: string; deviceName: string; items: HubItem[] };

/** A lie that is told. `told` counts how often it was: a lie that never reached anybody proves nothing. */
export interface Lie {
  told: number;
  end(): void;
}
interface HttpLie extends Lie {
  to: string | null;
  what: RegExp;
  /** Changes the answer in place. `true`: it was a lie. */
  answer?: (a: Answer, path: URL) => boolean;
  /** Changes what a machine asks before the hub hears it. */
  ask?: (body: Buffer, path: URL) => Buffer | null;
}
interface SocketLie extends Lie {
  to: string | null;
  /** undefined: it passes as it is. null: it never comes. */
  change: (m: Message) => Message | Message[] | null | undefined;
}
interface Line {
  device: string;
  machine: WebSocket;
  hub: WebSocket;
}

export class HostileHub {
  /** Every message that a machine got, in order, as the hub said it before a lie. */
  readonly said: { to: string; message: Message }[] = [];
  /** Every message that a machine sent, in order. */
  readonly heardFrom: { from: string; message: Message }[] = [];
  private readonly http: HttpLie[] = [];
  private readonly sockets: SocketLie[] = [];
  private readonly lines = new Set<Line>();
  /** Who has which token: by the welcome of its connection, and by each new token that the hub gave out. */
  private readonly who = new Map<string, string>();
  private readonly waiting = new Map<string, (reply: Message) => void>();
  private readonly open = new Set<Duplex>();
  private invented = 0;

  private constructor(
    private readonly server: Server,
    private readonly router: RouterInstance,
    private readonly ca: string,
    readonly url: string,
  ) {}

  static async start(o: { port: number; router: RouterInstance; certs: Certificates }): Promise<HostileHub> {
    const server = createServer({ key: readFileSync(o.certs.keyPath), cert: readFileSync(o.certs.certPath), ALPNProtocols: ["http/1.1"] });
    const hub = new HostileHub(server, o.router, o.certs.caPem, `https://${o.router.options.host}:${o.port}`);
    const upgrades = new WebSocketServer({ noServer: true, perMessageDeflate: false });
    server.on("connection", (s) => {
      hub.open.add(s);
      s.on("close", () => hub.open.delete(s)).on("error", () => {});
    });
    server.on("request", (req, res) => void hub.pass(req, res).catch(() => res.destroy()));
    server.on("upgrade", (req: IncomingMessage, socket: Duplex, head: Buffer) => hub.connect(upgrades, req, socket, head));
    await new Promise<void>((resolve, reject) => server.once("error", reject).listen(o.port, "127.0.0.1", resolve));
    return hub;
  }

  async close(): Promise<void> {
    for (const l of this.lines) for (const side of [l.machine, l.hub]) side.terminate();
    for (const s of this.open) s.destroy();
    await new Promise<void>((resolve) => this.server.close(() => resolve()));
  }

  // ------------------------------------------------------------------------------------------------------ what it can do

  /**
   * Changes the answers to requests whose `METHOD /path` fits `what`, for one device or (null) for all. `change` says whether it
   * lied. A connection that a device wants has the status 101 before the lie: with another one it never comes about.
   */
  answers(to: string | null, what: RegExp, change: (a: Answer, path: URL) => boolean): Lie {
    return this.add(this.http, { to, what, answer: change });
  }

  /** The same for an answer in JSON. */
  json<T>(to: string | null, what: RegExp, change: (body: T, path: URL) => boolean): Lie {
    return this.answers(to, what, (a, path) => {
      if (a.status !== 200 && a.status !== 201) return false;
      const body = JSON.parse(a.body.toString("utf8")) as T;
      if (!change(body, path)) return false;
      a.body = Buffer.from(JSON.stringify(body));
      return true;
    });
  }

  /** Changes what a machine asks, in JSON, before the hub hears it. */
  asked<T>(to: string | null, what: RegExp, change: (body: T, path: URL) => boolean): Lie {
    return this.add(this.http, {
      to,
      what,
      ask: (bytes, path) => {
        const body = JSON.parse(bytes.toString("utf8")) as T;
        return change(body, path) ? Buffer.from(JSON.stringify(body)) : null;
      },
    });
  }

  /** Changes the records of the change feed of a namespace on their way to one device. `change` may do anything to the list. */
  feed(to: string, ns: string, change: (changes: HubChange[]) => boolean): Lie {
    return this.json<{ changes: HubChange[] }>(to, new RegExp(`^GET /v1/ns/${ns}/changes\\?`), (page) => change(page.changes));
  }

  /** What it says of one path to one device, in the feed and in the index. The change gets an entry of its own to write into. */
  entry(to: string, ns: string, path: string, change: (e: HubEntry) => void): Lie {
    const lie = (e: HubEntry | null): boolean => {
      if (e?.path !== path) return false;
      change(e);
      return true;
    };
    return this.json<{ changes?: HubChange[]; entries?: HubEntry[] }>(to, new RegExp(`^GET /v1/ns/${ns}/(changes|index|entry)\\?`), (page) => {
      const all = [...(page.entries ?? []), ...(page.changes ?? []).flatMap((c) => c.items.map((i) => i.entry))];
      let lied = false;
      for (const e of "path" in page ? [page as unknown as HubEntry] : all) lied = lie(e) || lied;
      for (const i of (page.changes ?? []).flatMap((c) => c.items)) if (i.entry !== null) i.path = i.entry.path;
      return lied;
    });
  }

  /** Changes, drops or adds to the messages to one device, or (null) to all. */
  messages(to: string | null, change: SocketLie["change"]): Lie {
    return this.add(this.sockets, { to, change });
  }

  /** Says something to a connected device, as it is. An answer goes to the real hub, which ignores one that it did not ask for. */
  deliver(to: string, message: Message): void {
    this.line(to).machine.send(JSON.stringify(message));
  }

  /** Asks a device something that the real hub knows nothing of, and gives its answer; null when none came in time. */
  async say(to: string, message: Message, timeoutMs = 15_000): Promise<Message | null> {
    const id = `hostile_${++this.invented}`;
    const reply = new Promise<Message>((resolve) => this.waiting.set(id, resolve));
    this.deliver(to, { v: 1, ts: Date.now(), ...message, id });
    let timer: NodeJS.Timeout | undefined;
    const late = new Promise<null>((resolve) => (timer = setTimeout(() => resolve(null), timeoutMs)));
    const answer = await Promise.race([reply, late]);
    clearTimeout(timer);
    return answer;
  }

  /** Every lie ends: from here on it passes on what the hub says. */
  honest(): void {
    this.http.splice(0);
    this.sockets.splice(0);
  }

  /** Cuts the line of a device. It comes back by itself, and hears a new welcome. */
  cut(to: string): void {
    this.line(to).machine.terminate();
  }

  connected(device: string): boolean {
    return [...this.lines].some((l) => l.device === device);
  }

  /** Stops the hub, writes into its tables, and starts it again: `change` gets the database that has this table. */
  async data(table: string, change: (db: DatabaseSync) => void): Promise<void> {
    await this.router.stop();
    try {
      const state = join(this.router.options.dir, "state");
      const files = readdirSync(state, { recursive: true, encoding: "utf8" }).filter((f) => f.endsWith(".sqlite"));
      let done = 0;
      for (const f of files) {
        const db = new DatabaseSync(join(state, f));
        try {
          if (db.prepare("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?").get(table) === undefined) continue;
          change(db);
          done++;
        } finally {
          db.close();
        }
      }
      if (done !== 1) throw new Error(`${done} databases of the hub have a table ${table}`);
    } finally {
      await this.router.start();
    }
  }

  /** Puts all that the hub has now aside, for `goesBack`. */
  async remembers(): Promise<void> {
    const state = join(this.router.options.dir, "state");
    await this.router.stop();
    rmSync(`${state}-before`, { recursive: true, force: true });
    cpSync(state, `${state}-before`, { recursive: true });
    await this.router.start();
  }

  /** The hub is as it was at `remembers`: files, deletes, numbers and all. */
  async goesBack(): Promise<void> {
    const state = join(this.router.options.dir, "state");
    await this.router.stop();
    rmSync(state, { recursive: true, force: true });
    cpSync(`${state}-before`, state, { recursive: true });
    await this.router.start();
  }

  // ------------------------------------------------------------------------------------------------------- how it passes on

  private add<T extends Lie>(list: T[], lie: Omit<T, "told" | "end">): Lie {
    const one = { ...lie, told: 0, end: () => void (list.includes(one) && list.splice(list.indexOf(one), 1)) } as T;
    list.push(one);
    return one;
  }

  private line(device: string): Line {
    const line = [...this.lines].filter((l) => l.device === device).at(-1);
    if (line === undefined) throw new Error(`${device} has no line to the hub now`);
    return line;
  }

  private get target() {
    return { host: "127.0.0.1", port: this.router.options.port, servername: this.router.options.host, ca: this.ca };
  }

  private async pass(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const path = new URL(req.url ?? "/", this.url);
    const what = `${req.method} ${req.url}`;
    const by = req.headers.authorization ?? "";
    const about = (l: HttpLie): boolean => l.what.test(what) && (l.to === null || l.to === this.who.get(by));
    const asks = this.http.filter((l) => l.ask !== undefined && about(l));
    let body: Buffer | null = asks.length > 0 ? await whole(req) : null;
    for (const l of asks) {
      const other = l.ask!(body!, path);
      if (other === null) continue;
      body = other;
      l.told++;
    }
    const headers = { ...req.headers, "accept-encoding": "identity", ...(body !== null && { "content-length": String(body.length) }) };
    const up = request({ ...this.target, method: req.method, path: req.url, headers, agent: false }, (answer) => {
      const lies = this.http.filter((l) => l.answer !== undefined && about(l));
      const token = /^POST \/v1\/(devices\/[^/]+\/rotate-token|join-requests\/[^/]+\/device|enroll|trust\/token)$/.test(what);
      if (lies.length === 0 && !token) {
        res.writeHead(answer.statusCode ?? 502, answer.headers);
        answer.on("error", () => res.destroy()).pipe(res);
        return;
      }
      void whole(answer).then((bytes) => {
        const a: Answer = { status: answer.statusCode ?? 502, headers: { ...answer.headers }, body: bytes };
        if (token) this.learn(path, a);
        for (const l of lies) if (l.answer!(a, path)) l.told++;
        delete a.headers["transfer-encoding"];
        res.writeHead(a.status, { ...a.headers, "content-length": String(a.body.length) });
        res.end(a.body);
      }, () => res.destroy());
    });
    up.on("error", () => res.destroy());
    req.on("error", () => up.destroy());
    res.on("close", () => up.destroy());
    if (body === null) req.pipe(up);
    else up.end(body);
  }

  /** The hub gave out a token: from now on this device calls with it. */
  private learn(path: URL, a: Answer): void {
    if (a.status !== 200 && a.status !== 201) return;
    const { token, device } = JSON.parse(a.body.toString("utf8")) as { token?: string; device?: { deviceId: string } };
    const id = device?.deviceId ?? path.pathname.split("/")[3];
    if (token !== undefined && id !== undefined) this.who.set(`Bearer ${token}`, id);
  }

  private connect(upgrades: WebSocketServer, req: IncomingMessage, socket: Duplex, head: Buffer): void {
    const by = req.headers.authorization ?? "";
    for (const l of this.http.filter((x) => x.answer !== undefined && x.what.test(`${req.method} ${req.url}`) && (x.to === null || x.to === this.who.get(by)))) {
      const a: Answer = { status: 101, headers: {}, body: Buffer.alloc(0) };
      if (!l.answer!(a, new URL(req.url ?? "/", this.url)) || a.status === 101) continue;
      l.told++;
      socket.on("error", () => {});
      socket.end(Buffer.concat([Buffer.from(`HTTP/1.1 ${a.status} No\r\ncontent-type: application/json\r\nconnection: close\r\ncontent-length: ${a.body.length}\r\n\r\n`), a.body]));
      return;
    }
    const { host, port, ...tls } = this.target;
    const headers = Object.fromEntries(Object.entries(req.headers).filter(([name]) => !/^(host|connection|upgrade|sec-websocket-.*)$/.test(name))) as Record<string, string>;
    const protocols = req.headers["sec-websocket-protocol"]?.split(",").map((p) => p.trim()) ?? [];
    const hub = new WebSocket(`wss://${tls.servername}:${port}${req.url}`, protocols, { ...tls, headers, perMessageDeflate: false, lookup: (_name, o, done) => (o.all ? done(null, [{ address: host, family: 4 }]) : done(null, host, 4)) });
    // What the hub says before the machine's side is open.
    const early: [WebSocket.RawData, boolean][] = [];
    const keep = (data: WebSocket.RawData, binary: boolean): void => void early.push([data, binary]);
    hub.on("message", keep);
    hub.on("error", () => socket.destroy());
    socket.on("error", () => hub.terminate());
    hub.on("unexpected-response", (_req, answer) => {
      void whole(answer).then((body) => {
        const lines = Object.entries(answer.headers).filter(([name]) => !/^(connection|transfer-encoding|content-length)$/.test(name)).map(([name, value]) => `${name}: ${String(value)}\r\n`);
        socket.end(Buffer.concat([Buffer.from(`HTTP/1.1 ${answer.statusCode} ${answer.statusMessage}\r\n${lines.join("")}connection: close\r\ncontent-length: ${body.length}\r\n\r\n`), body]));
      }, () => socket.destroy());
    });
    hub.once("open", () => {
      if (hub.protocol !== "") req.headers["sec-websocket-protocol"] = hub.protocol;
      upgrades.handleUpgrade(req, socket, head, (machine) => {
        const line: Line = { device: this.who.get(by) ?? "", machine, hub };
        const down = (data: WebSocket.RawData, binary: boolean): void => this.down(line, by, data, binary);
        hub.off("message", keep);
        for (const [data, binary] of early) down(data, binary);
        hub.on("message", down);
        machine.on("message", (data, binary) => this.up(line, data, binary));
        for (const [one, other] of [[machine, hub], [hub, machine]] as const) {
          one.on("error", () => other.terminate());
          one.on("close", (code, reason) => {
            this.lines.delete(line);
            // A code that only a broken line has cannot be sent.
            if (code >= 1000 && ![1004, 1005, 1006, 1015].includes(code)) other.close(code, reason);
            else other.terminate();
          });
        }
      });
    });
  }

  private down(line: Line, by: string, data: WebSocket.RawData, binary: boolean): void {
    if (binary) return line.machine.send(data, { binary });
    const text = String(data);
    const message = JSON.parse(text) as Message;
    if (message.type === "welcome") {
      line.device = String(message.deviceId);
      this.who.set(by, line.device);
      this.lines.add(line);
    }
    if (message.type !== "pong") this.said.push({ to: line.device, message });
    let out: Message[] = [message];
    let lied = false;
    for (const l of this.sockets.filter((x) => x.to === null || x.to === line.device)) {
      out = out.flatMap((m) => {
        const other = l.change(structuredClone(m));
        if (other === undefined) return [m];
        l.told++;
        lied = true;
        return other === null ? [] : Array.isArray(other) ? other : [other];
      });
    }
    // Without a lie the very bytes of the hub.
    for (const m of lied ? out.map((x) => JSON.stringify(x)) : [text]) line.machine.send(m);
  }

  private up(line: Line, data: WebSocket.RawData, binary: boolean): void {
    if (!binary) {
      const message = JSON.parse(String(data)) as Message;
      if (message.type !== "ping") this.heardFrom.push({ from: line.device, message });
      const answered = this.waiting.get(String(message.replyTo));
      if (answered !== undefined) {
        this.waiting.delete(String(message.replyTo));
        answered(message);
        return;
      }
    }
    if (line.hub.readyState === WebSocket.OPEN) line.hub.send(data, { binary });
  }

  /** The newest message of this type that the hub said to a device, once there is one. */
  async heard(to: string, type: string, after = 0, timeoutMs = 60_000): Promise<Message> {
    return waitFor(`the hub's ${type} to ${to}`, () => this.said.slice(after).filter((s) => s.to === to && s.message.type === type).at(-1)?.message, { timeoutMs });
  }
}

async function whole(from: IncomingMessage): Promise<Buffer> {
  const parts: Buffer[] = [];
  for await (const part of from) parts.push(part as Buffer);
  return Buffer.concat(parts);
}

const sha256 = (bytes: Buffer | string): string => createHash("sha256").update(bytes).digest("hex");

/** Makes an entry say other bytes, with every sum right: only who wrote it is a lie. */
export function saysBytes(e: HubEntry, bytes: Buffer): void {
  const sum = sha256(bytes);
  const contentId = sha256(`lf1\n${sum} ${bytes.length}\n`);
  Object.assign(e, { size: bytes.length, chunks: [{ sha256: sum, size: bytes.length }], contentId, etag: `"${contentId}"`, crc32: crc32(bytes).toString(16).padStart(8, "0") });
}

/** The same for a link that leads somewhere else. */
export function saysTarget(e: HubEntry, target: string): void {
  const contentId = sha256(`lf1-link\n${target}`);
  Object.assign(e, { target, contentId, etag: `"${contentId}"` });
}
