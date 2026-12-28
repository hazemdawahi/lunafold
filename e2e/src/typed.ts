// What a person types in Claude Code or Codex on a computer, for the scenarios where Lunafold runs no sessions of its own
// (agents.md §4.1, §8.11). The typed Claude is a `Terminal` of the chaos suite, the typed Codex is
// `fake-acp-agent codex-typed`. Both are asked the same things, and both notice when their file is replaced while they
// have it open. `conversations` and `hubConversations` say what a computer and the hub hold, as the texts that were said.
import { spawn, type ChildProcess } from "node:child_process";
import { randomUUID } from "node:crypto";
import { appendFileSync, existsSync, mkdirSync, readdirSync, readFileSync, realpathSync, statSync, truncateSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { createInterface } from "node:readline";
import { Terminal } from "../chaos/lib/terminal.ts";
import type { Laptop } from "./instances.ts";
import type { Entry, Phone } from "./phone.ts";

export type Kind = "claude" | "codex";

/** Codex's own folder on that computer. */
export const codexHome = (l: Laptop): string => join(l.home, ".codex");

/** The reply of both stand-ins to a text. */
export const heard = (text: string): string => `heard ${text}`;

export interface Typed {
  readonly sid: string;
  /** Every text that this program has in its memory, in order: what was said before it was opened, and since. */
  readonly known: string[];
  /** One message and its reply. Null: it went through; else the text with which it was held back. */
  says(text: string): Promise<string | null>;
  /** The person closes it. Codex's own background server can keep the session open for `serverMs` more. */
  exit(serverMs?: number): Promise<void>;
  /** It is gone, without a word. */
  kill(): void;
  /** Its process. */
  readonly pid: number;
}

/** One JSON line of a session's file, as far as these tests read it. */
interface Line {
  type?: string;
  uuid?: string;
  sessionId?: string;
  message?: { content?: unknown };
  payload?: { id?: string; type?: string; role?: string; content?: { text?: string }[] };
}

const lines = (raw: string): Line[] => raw.split("\n").filter((l) => l !== "").map((l) => JSON.parse(l) as Line);

/** What was said in a session's file, in order: a person's texts and the agent's, and no tool, title or note. */
export function saidIn(raw: string): string[] {
  const out: string[] = [];
  for (const l of lines(raw)) {
    if (l.type === "user" || l.type === "assistant") {
      const c = l.message?.content;
      if (typeof c === "string") out.push(c);
      else if (Array.isArray(c)) for (const b of c as { type: string; text?: string }[]) if (b.type === "text" && b.text !== undefined) out.push(b.text);
    } else if (l.type === "response_item" && l.payload?.type === "message" && l.payload.role !== "developer") {
      const text = (l.payload.content ?? []).map((c) => c.text ?? "").join("");
      if (!text.startsWith("<environment_context>")) out.push(text);
    }
  }
  return out;
}

/** The ids that a session's file gives itself. A file with two of them would open as another session. */
function idsIn(raw: string): string[] {
  const own = lines(raw).flatMap((l) => (l.type === "session_meta" ? [l.payload?.id] : [l.sessionId]));
  return [...new Set(own.filter((id): id is string => id !== undefined))];
}

/** How wrong the clock of that computer is, in ms: only the lane e2e/lanes/clock.test.ts sets it. */
function clockOff(home: string): number {
  const file = join(home, "clock-offset-ms");
  return existsSync(file) ? Number(readFileSync(file, "utf8")) : 0;
}

export class TypedClaude implements Typed {
  readonly known: string[];
  private readonly t: Terminal;
  private readonly home: string;

  private constructor(laptop: Laptop, folder: string, sid: string | undefined, hooks: boolean) {
    // Without hooks every event goes to a program that reads it and says nothing, as in a home whose settings name none.
    const none = join(laptop.o.dir, "no-hooks");
    if (!hooks) writeFileSync(none, "#!/bin/sh\nexec cat > /dev/null\n", { mode: 0o700 });
    this.t = new Terminal(laptop, hooks ? laptop.o.binaries.lunafold : none, folder, sid);
    this.home = laptop.home;
    this.known = sid === undefined ? [] : saidIn(readFileSync(this.t.transcript, "utf8"));
  }

  /** `claude` in that folder of the linked folder, with `sid` as `claude --resume`. */
  static async open(laptop: Laptop, folder: string, sid?: string, o: { hooks?: boolean } = {}): Promise<TypedClaude> {
    const c = new TypedClaude(laptop, folder, sid, o.hooks ?? true);
    try {
      await c.t.start();
    } catch (e) {
      c.kill(); // nobody else could close this window
      throw e;
    }
    return c;
  }

  get sid(): string {
    return this.t.sid;
  }

  get pid(): number {
    return this.t.pid;
  }

  private write(type: "user" | "assistant", content: unknown, more: Record<string, unknown> = {}): void {
    const before = existsSync(this.t.transcript) ? readFileSync(this.t.transcript, "utf8") : "";
    const there = saidIn(before);
    if (JSON.stringify(there) !== JSON.stringify(this.known)) throw new Error(`the file of an open session was changed: it has ${JSON.stringify(there)}, claude knows ${JSON.stringify(this.known)}`);
    const parentUuid = lines(before).findLast((l) => l.uuid !== undefined)?.uuid ?? null;
    const record = { parentUuid, isSidechain: false, userType: "external", cwd: this.t.cwd, sessionId: this.sid, version: "2.1.347", type, uuid: randomUUID(), timestamp: new Date(Date.now() + clockOff(this.home)).toISOString(), message: { role: type, content, ...more } };
    mkdirSync(dirname(this.t.transcript), { recursive: true, mode: 0o700 });
    appendFileSync(this.t.transcript, `${JSON.stringify(record)}\n`, { mode: 0o600 });
    this.known.push(...saidIn(JSON.stringify(record)));
  }

  private answer(content: unknown[], stop: string | null): void {
    this.write("assistant", content, { id: `msg_${randomUUID().replaceAll("-", "")}`, type: "message", model: "fake", stop_reason: stop });
  }

  /** A message whose reply runs on (`calls`, `ends`). Null: it went through; else the text with which it was held back. */
  async begins(text: string): Promise<string | null> {
    const r = await this.t.hook("UserPromptSubmit", { prompt: text });
    if (r.code !== 0) throw new Error(`UserPromptSubmit ended with ${r.code}: ${r.stderr}`);
    if (r.stdout.trim() !== "") {
      const a = JSON.parse(r.stdout) as { decision?: string; reason?: string };
      if (a.decision === "block") return a.reason ?? "";
    }
    this.write("user", text);
    return null;
  }

  /** The reply calls a tool, and it runs. */
  async calls(command: string): Promise<void> {
    const id = `toolu_${randomUUID().replaceAll("-", "")}`;
    const input = { command };
    const r = await this.t.hook("PreToolUse", { tool_name: "Bash", tool_input: input, tool_use_id: id });
    if (r.code !== 0 || r.stdout !== "") throw new Error(`PreToolUse says something: ${r.code} ${r.stdout} ${r.stderr}`);
    this.answer([{ type: "tool_use", id, name: "Bash", input }], "tool_use");
    this.write("user", [{ type: "tool_result", tool_use_id: id, content: "ok" }]);
  }

  /** A part of the reply comes. The answer takes it back: Claude cuts the line out of its file when the stream breaks (claude-state.md §3.10). */
  streams(text: string): () => void {
    const before = statSync(this.t.transcript).size;
    this.answer([{ type: "text", text }], null);
    return () => {
      truncateSync(this.t.transcript, before);
      this.known.pop();
    };
  }

  /** The reply is there. */
  async ends(text: string): Promise<void> {
    this.answer([{ type: "text", text }], "end_turn");
    const r = await this.t.hook("Stop");
    if (r.code !== 0) throw new Error(`Stop ended with ${r.code}: ${r.stderr}`);
  }

  async says(text: string): Promise<string | null> {
    const held = await this.begins(text);
    if (held === null) await this.ends(heard(text));
    return held;
  }

  /** `/clear`: this window goes on with a new session, whose id is `sid` from now on. */
  async clears(): Promise<void> {
    await this.t.clears();
    this.known.length = 0;
  }

  /** `/compact`: the conversation goes on from this summary. */
  async compacts(summary: string): Promise<void> {
    await this.t.compacts(summary);
    this.known.push(summary);
  }

  /** Claude writes a line of its own. Nobody said anything. */
  note(): void {
    this.t.awayNote();
  }

  exit(): Promise<void> {
    return this.t.exit();
  }

  kill(): void {
    this.t.close();
  }

  /** The lid of its computer: `SIGSTOP` closes it for this program, `SIGCONT` opens it. */
  signal(s: "SIGSTOP" | "SIGCONT"): void {
    process.kill(this.pid, s);
  }
}

interface CodexAnswer {
  ok: boolean;
  error?: string;
  sessionId?: string;
  file?: string;
  known?: string[];
}

export class TypedCodex implements Typed {
  sid = "";
  known: string[] = [];
  private readonly process: ChildProcess;
  private readonly ended: Promise<void>;
  private readonly waiting: ((a: CodexAnswer) => void)[] = [];
  private stderr = "";

  private constructor(laptop: Laptop, folder: string, sid?: string) {
    const args = ["codex-typed", "--home", codexHome(laptop), "--cwd", realpathSync(join(laptop.spacePath, folder)), ...(sid === undefined ? [] : ["--resume", sid])];
    this.process = spawn(laptop.o.binaries.fakeAgent, args, { stdio: ["pipe", "pipe", "pipe"], env: { HOME: laptop.home } });
    this.process.stderr!.on("data", (d: Buffer) => (this.stderr += d.toString("utf8")));
    this.process.stdin!.on("error", () => {});
    createInterface({ input: this.process.stdout! }).on("line", (l) => this.waiting.shift()?.(JSON.parse(l) as CodexAnswer));
    this.ended = new Promise((resolve) => this.process.on("close", () => {
      for (const w of this.waiting.splice(0)) w({ ok: false, error: `it ended: ${this.stderr}` });
      resolve();
    }));
  }

  /** `codex` in that folder of the linked folder, with `sid` as `codex resume`. */
  static async open(laptop: Laptop, folder: string, sid?: string): Promise<TypedCodex> {
    const c = new TypedCodex(laptop, folder, sid);
    try {
      await c.take();
    } catch (e) {
      c.kill();
      throw e;
    }
    return c;
  }

  /** The next answer. The file has to hold what Codex has in its memory, or it was changed while Codex had it open. */
  private async take(line?: string): Promise<void> {
    const a = await new Promise<CodexAnswer>((resolve) => {
      this.waiting.push(resolve);
      if (line !== undefined) this.process.stdin!.write(`${line}\n`);
    });
    if (!a.ok || a.sessionId === undefined || a.known === undefined) throw new Error(`the typed Codex refuses ${line ?? "to open"}: ${JSON.stringify(a)}`);
    this.sid = a.sessionId;
    this.known = a.known;
    if (a.file === undefined || a.file === "" || a.known.length === 0) return; // no file before the first words
    const there = saidIn(readFileSync(a.file, "utf8"));
    if (JSON.stringify(there) !== JSON.stringify(a.known)) throw new Error(`the file of an open session was changed: it has ${JSON.stringify(there)}, Codex knows ${JSON.stringify(a.known)}`);
  }

  get pid(): number {
    return this.process.pid!;
  }

  async says(text: string): Promise<null> {
    await this.take(`say ${text}`);
    return null;
  }

  /** A message whose reply runs on until this Codex ends. Its text is always "leave open". */
  async leaves(): Promise<void> {
    await this.take("leave open");
  }

  async exit(serverMs = 0): Promise<void> {
    await this.take(serverMs === 0 ? "close" : `close ${serverMs}`);
    if (serverMs === 0) await this.ended;
  }

  kill(): void {
    this.process.kill("SIGKILL");
  }

  signal(s: "SIGSTOP" | "SIGCONT"): void {
    this.process.kill(s);
  }
}

export const open = (kind: Kind, laptop: Laptop, folder: string, sid?: string): Promise<TypedClaude | TypedCodex> =>
  kind === "claude" ? TypedClaude.open(laptop, folder, sid) : TypedCodex.open(laptop, folder, sid);

/** Session id → its file on this computer, as the agent's own list would show it. */
export function sessionFiles(kind: Kind, l: Laptop): Map<string, string> {
  const root = kind === "claude" ? join(l.claudeConfigDir, "projects") : join(codexHome(l), "sessions");
  const out = new Map<string, string>();
  if (!existsSync(root)) return out;
  for (const rel of readdirSync(root, { recursive: true }).map(String)) {
    const id = /([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\.jsonl$/.exec(rel)?.[1];
    if (id === undefined || (kind === "claude" && rel.split(/[\\/]/).length !== 2)) continue; // a helper's file is deeper
    if (out.has(id)) throw new Error(`two files of the session ${id}: ${out.get(id)} and ${rel}`);
    out.set(id, join(root, rel));
  }
  return out;
}

export interface Conversation {
  sid: string;
  said: string[];
  raw: string;
}

const conversation = (sid: string, raw: string): Conversation => {
  const ids = idsIn(raw);
  if (ids.some((id) => id !== sid)) throw new Error(`the file of the session ${sid} names ${ids.join(", ")}`);
  return { sid, said: saidIn(raw), raw };
};

/** Every conversation on this computer. */
export const conversations = (kind: Kind, l: Laptop): Conversation[] =>
  [...sessionFiles(kind, l)].map(([sid, path]) => conversation(sid, readFileSync(path, "utf8")));

/** Every live file of an agent's namespace below `prefix` in the hub, read with a computer's token. */
export async function hubFiles(phone: Phone, l: Laptop, kind: Kind, prefix: string): Promise<{ path: string; text: string }[]> {
  const out: { path: string; text: string }[] = [];
  const token = l.deviceToken();
  let cursor: string | null = null;
  do {
    const q: string = `limit=1000&prefix=${encodeURIComponent(prefix)}${cursor === null ? "" : `&cursor=${encodeURIComponent(cursor)}`}`;
    const page: { entries: Entry[]; nextCursor?: string | null } = (await phone.bearer<{ entries: Entry[]; nextCursor?: string | null }>(token, "GET", `/v1/ns/agt_${kind}/index?${q}`)).body;
    for (const e of page.entries) {
      if (e.kind !== "file" || e.deleted === true) continue;
      const res = await fetch(`${phone.url}/v1/ns/agt_${kind}/file?path=${encodeURIComponent(e.path)}`, { headers: { authorization: `Bearer ${token}` }, signal: AbortSignal.timeout(30_000) });
      if (res.status !== 200) throw new Error(`${e.path}: ${res.status} ${await res.text()}`);
      out.push({ path: e.path, text: await res.text() });
    }
    cursor = page.nextCursor ?? null;
  } while (cursor !== null);
  return out;
}

/** Every conversation that the hub holds. */
export async function hubConversations(phone: Phone, l: Laptop, kind: Kind): Promise<Conversation[]> {
  return (await hubFiles(phone, l, kind, "sessions")).flatMap(({ path, text }) => {
    const sid = /^sessions\/([^/]+)\/transcript\.jsonl$/.exec(path)?.[1];
    return sid === undefined ? [] : [conversation(sid, text)];
  });
}
