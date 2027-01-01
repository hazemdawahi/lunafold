// A small MCP client that starts `lunafold mcp` on a computer of the harness, as an agent does (contracts/jobs.md §14): one
// process, one line of JSON for each message, and as many calls at a time as the caller likes.
import { spawn, type ChildProcess } from "node:child_process";
import { createWriteStream, type WriteStream } from "node:fs";
import { join } from "node:path";
import { createInterface } from "node:readline";
import type { Laptop } from "./instances.ts";

export interface McpTool {
  name: string;
  description?: string;
  inputSchema: { properties?: Record<string, unknown>; required?: string[] };
  annotations?: Record<string, unknown>;
  _meta?: Record<string, unknown>;
}

/** What a call was answered with, and when. */
export interface McpAnswer {
  text: string;
  isError: boolean;
  askedAt: number;
  answeredAt: number;
  /** What was said on the way (notifications/progress). */
  progress: string[];
}

interface Waiting {
  resolve: (result: Record<string, unknown>) => void;
  reject: (err: Error) => void;
  progress: string[];
}

const living = new Set<ChildProcess>();
process.on("exit", () => living.forEach((c) => c.kill("SIGKILL")));

export class McpClient {
  /** What the server says to the agent before anything else. */
  instructions = "";
  private readonly child: ChildProcess;
  private readonly log: WriteStream;
  private readonly waiting = new Map<number, Waiting>();
  private last = 0;
  private gone: Error | null = null;

  private constructor(laptop: Laptop, cwd: string, env: Record<string, string>) {
    this.log = createWriteStream(join(laptop.o.dir, "mcp.log"), { flags: "a", mode: 0o600 });
    this.child = spawn(laptop.o.binaries.lunafold, ["mcp"], { cwd, env: { ...laptop.env(), ...env }, stdio: ["pipe", "pipe", "pipe"] });
    living.add(this.child);
    this.child.stdin!.on("error", () => {}); // its end says it
    this.child.stderr!.on("data", (b: Buffer) => this.log.write(b));
    this.child.on("error", (err) => this.end(err));
    this.child.on("close", (code, signal) => this.end(new Error(`lunafold mcp ended (code ${code}, signal ${signal}); see ${String(this.log.path)}`)));
    createInterface({ input: this.child.stdout! }).on("line", (line) => this.take(line));
  }

  /** Starts it in a folder and shakes hands. `env` is what the agent's own environment has more. */
  static async start(laptop: Laptop, cwd: string, env: Record<string, string> = {}): Promise<McpClient> {
    const c = new McpClient(laptop, cwd, env);
    const hello = await c.request("initialize", { protocolVersion: "2025-06-18", capabilities: {}, clientInfo: { name: "e2e-agent", version: "1.0.0" } });
    c.instructions = String(hello.instructions ?? "");
    c.send({ jsonrpc: "2.0", method: "notifications/initialized" });
    return c;
  }

  /** Its process, for a test that freezes a whole computer. */
  get pid(): number {
    return this.child.pid!;
  }

  async tools(): Promise<McpTool[]> {
    return (await this.request("tools/list", {})).tools as McpTool[];
  }

  /** One call of a tool. The next one need not wait for its answer. */
  async call(name: string, args: Record<string, unknown> = {}): Promise<McpAnswer> {
    const askedAt = Date.now();
    const progress: string[] = [];
    const result = await this.request("tools/call", { name, arguments: args }, progress);
    const content = result.content as { type: string; text?: string }[];
    const text = content.map((c) => c.text ?? "").join("\n");
    const answer = { text, isError: result.isError === true, askedAt, answeredAt: Date.now(), progress };
    this.log.write(`--- ${new Date().toISOString()} ${name} ${JSON.stringify(args)} after ${answer.answeredAt - askedAt} ms:\n${text}\n`);
    return answer;
  }

  /** The agent goes: its input ends, as when a person closes it. */
  async close(): Promise<void> {
    if (this.gone !== null) return;
    const ended = new Promise<void>((resolve) => this.child.once("close", () => resolve()));
    this.child.stdin!.end();
    const late = setTimeout(() => this.child.kill("SIGKILL"), 5_000);
    await ended;
    clearTimeout(late);
  }

  /** The computer goes away under it. */
  async kill(): Promise<void> {
    if (this.gone !== null) return;
    const ended = new Promise<void>((resolve) => this.child.once("close", () => resolve()));
    this.child.kill("SIGKILL");
    await ended;
  }

  private request(method: string, params: Record<string, unknown>, progress: string[] = []): Promise<Record<string, unknown>> {
    if (this.gone !== null) return Promise.reject(this.gone);
    const id = ++this.last;
    return new Promise((resolve, reject) => {
      this.waiting.set(id, { resolve, reject, progress });
      this.send({ jsonrpc: "2.0", id, method, params: { ...params, ...(method === "tools/call" && { _meta: { progressToken: id } }) } });
    });
  }

  private send(message: Record<string, unknown>): void {
    this.child.stdin!.write(`${JSON.stringify(message)}\n`);
  }

  private take(line: string): void {
    let m: { id?: number; result?: Record<string, unknown>; error?: { code: number; message: string }; method?: string; params?: { progressToken?: number; message?: string } };
    try {
      m = JSON.parse(line);
    } catch {
      return this.end(new Error(`lunafold mcp wrote a line that is no message: ${line.slice(0, 200)}`));
    }
    if (m.method === "notifications/progress") {
      this.waiting.get(m.params?.progressToken ?? 0)?.progress.push(m.params?.message ?? "");
      return;
    }
    const w = m.id === undefined ? undefined : this.waiting.get(m.id);
    if (w === undefined) return;
    this.waiting.delete(m.id!);
    if (m.error !== undefined) w.reject(new Error(`lunafold mcp: ${m.error.code} ${m.error.message}`));
    else w.resolve(m.result ?? {});
  }

  private end(err: Error): void {
    if (this.gone !== null) return;
    this.gone = err;
    living.delete(this.child);
    this.child.kill("SIGKILL");
    this.log.end();
    for (const w of this.waiting.values()) w.reject(err);
    this.waiting.clear();
  }
}
