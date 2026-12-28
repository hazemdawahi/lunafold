// A plain `claude` in a terminal of a laptop, played as the real Claude Code does it (claude-state.md §3, §4; agents.md
// §4.1): a process of its own stands in the live-session registry with its pid and calls `lunafold hook <Event>` as its
// child, and the records of the conversation are appended to the transcript. The stand-in `claude` of the harness is
// never started, and the real Claude Code never runs. Each terminal has its own process, so several can be open at once.
import { spawn, type ChildProcess } from "node:child_process";
import { randomUUID } from "node:crypto";
import { appendFileSync, mkdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { createInterface } from "node:readline";
import { expect } from "vitest";
import type { Laptop } from "../../src/instances.ts";

export interface HookAnswer {
  code: number | null;
  stdout: string;
  stderr: string;
}

/** The terminal's process: one hook for each line on stdin, its answer as a line with the same id on stdout. It ends with its stdin. */
const PROGRAM = `
const { spawn } = require("node:child_process");
require("node:readline").createInterface({ input: process.stdin }).on("line", (line) => {
  const { id, command, event, input, env, cwd, maxMs } = JSON.parse(line);
  const child = spawn(command, ["hook", event], { env, cwd });
  const out = { code: null, stdout: "", stderr: "" };
  const timer = setTimeout(() => child.kill("SIGKILL"), maxMs);
  for (const s of ["stdout", "stderr"]) child[s].on("data", (c) => (out[s] += c.toString("utf8")));
  child.on("close", (code) => { clearTimeout(timer); console.log(JSON.stringify({ id, ...out, code })); });
  child.stdin.end(input + "\\n");
});`;

/**
 * Claude's file of the session `sid` in that folder (state.md §16: every UTF-16 code unit of the folder outside [A-Za-z0-9]
 * becomes "-"). Who waits for a conversation from another computer waits for this, and opens the terminal after it.
 */
export const transcriptAt = (laptop: Laptop, cwd: string, sid: string): string => join(laptop.claudeConfigDir, "projects", cwd.normalize("NFC").replace(/[^A-Za-z0-9]/g, "-"), `${sid}.jsonl`);

export class Terminal {
  /** Its session: another one after `clears`. */
  sid: string;
  readonly cwd: string;
  transcript: string;
  private readonly process: ChildProcess;
  private readonly registry: string;
  private readonly waiting = new Map<string, (a: HookAnswer) => void>();
  private parent: string | null = null;

  /** `resumes`: the id of a conversation that is on this computer, which this terminal goes on with (`claude --resume`). */
  constructor(
    private readonly laptop: Laptop,
    private readonly lunafold: string,
    folder = "",
    private readonly resumes?: string,
  ) {
    this.sid = resumes ?? randomUUID();
    this.cwd = realpathSync(join(laptop.spacePath, folder));
    this.transcript = transcriptAt(laptop, this.cwd, this.sid);
    this.process = spawn(process.execPath, ["-e", PROGRAM], { stdio: ["pipe", "pipe", "inherit"], env: {} });
    this.process.stdin!.on("error", () => {}); // it is gone, and no hook of it answers any more
    createInterface({ input: this.process.stdout! }).on("line", (line) => {
      const { id, ...answer } = JSON.parse(line) as HookAnswer & { id: string };
      this.waiting.get(id)?.(answer);
      this.waiting.delete(id);
    });
    this.registry = join(laptop.claudeConfigDir, "sessions", `${this.process.pid}.json`);
  }

  /** The process of this `claude`. */
  get pid(): number {
    return this.process.pid!;
  }

  /** `lunafold hook <event>` with the hook input on stdin, as a child of the terminal's process, which ends it after `maxMs`. */
  hook(event: string, extra: Record<string, unknown> = {}, maxMs = 30_000): Promise<HookAnswer> {
    const id = randomUUID();
    const input = JSON.stringify({ session_id: this.sid, transcript_path: this.transcript, cwd: this.cwd, hook_event_name: event, ...extra });
    return new Promise((resolve) => {
      this.waiting.set(id, resolve);
      this.process.stdin!.write(`${JSON.stringify({ id, maxMs, command: this.lunafold, event, input, env: this.laptop.env(), cwd: this.cwd })}\n`);
    });
  }

  /** The registry file that names its process and its session. */
  private registers(): void {
    mkdirSync(dirname(this.registry), { recursive: true, mode: 0o700 });
    writeFileSync(this.registry, `${JSON.stringify({ pid: this.process.pid, sessionId: this.sid, cwd: this.cwd, entrypoint: "cli" })}\n`, { mode: 0o600 });
  }

  /** claude starts: its registry file, then the SessionStart hook. */
  async start(): Promise<void> {
    this.registers();
    if (this.resumes !== undefined) {
      const said = readFileSync(this.transcript, "utf8").split("\n").filter((l) => l !== "").map((l) => JSON.parse(l) as { uuid?: string });
      this.parent = said.findLast((r) => r.uuid !== undefined)?.uuid ?? null;
    }
    const r = await this.hook("SessionStart", { source: this.resumes === undefined ? "startup" : "resume" });
    expect(r.code, `SessionStart hook: ${r.stderr}`).toBe(0);
  }

  private write(record: Record<string, unknown>): void {
    mkdirSync(dirname(this.transcript), { recursive: true, mode: 0o700 });
    appendFileSync(this.transcript, `${JSON.stringify(record)}\n`, { mode: 0o600 });
  }

  private record(type: string, fields: Record<string, unknown>): void {
    const uuid = randomUUID();
    this.write({ parentUuid: this.parent, isSidechain: false, userType: "external", cwd: this.cwd, sessionId: this.sid, version: "2.1.347", type, uuid, timestamp: new Date().toISOString(), ...fields });
    this.parent = uuid;
  }

  /**
   * One prompt typed in the terminal: the UserPromptSubmit hook, then the prompt and the reply in the transcript.
   * `ends` calls the Stop hook; without it the reply is still running.
   */
  async turn(prompt: string, reply: string, ends: boolean): Promise<void> {
    const r = await this.hook("UserPromptSubmit", { prompt });
    expect(r.code, `the prompt was blocked: ${r.stdout} ${r.stderr}`).toBe(0);
    expect(r.stdout, "the hook let the prompt through").not.toContain('"block"');
    this.record("user", { message: { role: "user", content: prompt } });
    this.record("assistant", { message: { id: `msg_${randomUUID().replaceAll("-", "")}`, type: "message", role: "assistant", model: "fake", content: [{ type: "text", text: reply }], stop_reason: ends ? "end_turn" : null } });
    if (ends) expect((await this.hook("Stop")).code, "Stop hook").toBe(0);
  }

  /** Claude calls Bash with `command` and asks its owner first: the end of the PermissionRequest hook, within `maxMs`. */
  async asks(toolUseId: string, command: string, maxMs: number): Promise<{ hook: Promise<HookAnswer> }> {
    const tool = { tool_name: "Bash", tool_input: { command } };
    expect((await this.hook("PreToolUse", { ...tool, tool_use_id: toolUseId })).stdout, "the tool may run").toBe("");
    return { hook: this.hook("PermissionRequest", tool, maxMs) };
  }

  /** The command ran: its result in the transcript. */
  ran(toolUseId: string): void {
    this.record("user", { message: { role: "user", content: [{ type: "tool_result", tool_use_id: toolUseId, content: "ok" }] } });
  }

  /** A prompt typed in a terminal whose copy is an old one: the hook blocks it, and Claude notes that (claude-state.md §5.3). */
  async typedInVain(prompt: string): Promise<void> {
    const r = await this.hook("UserPromptSubmit", { prompt });
    expect(r.stdout, "the old terminal does not go on").toContain('"block"');
    this.record("system", { subtype: "informational", level: "warning", content: "UserPromptSubmit operation blocked by hook" });
  }

  /** Claude notes in an open session that its owner was away (claude-state.md §4). Nobody said anything. */
  awayNote(): void {
    this.record("system", { subtype: "away_summary", content: "You were away" });
  }

  /** `/clear`: the session ends as it is, and the same window goes on with a new one (claude-state.md §5). */
  async clears(): Promise<void> {
    await this.hook("SessionEnd", { reason: "clear" });
    this.sid = randomUUID();
    this.transcript = transcriptAt(this.laptop, this.cwd, this.sid);
    this.parent = null;
    this.registers();
    expect((await this.hook("SessionStart", { source: "clear" })).code, "SessionStart hook").toBe(0);
  }

  /** `/compact`: the boundary, a new root of the conversation, and behind it the summary (claude-state.md §3.3). */
  async compacts(summary: string): Promise<void> {
    this.parent = null;
    this.record("system", { subtype: "compact_boundary", content: "Conversation compacted" });
    this.record("user", { isCompactSummary: true, message: { role: "user", content: summary } });
    expect((await this.hook("SessionStart", { source: "compact" })).code, "SessionStart hook").toBe(0);
  }

  /** The owner leaves: at its exit Claude writes the last prompt once more (claude-state.md §5.3), then its process is gone. */
  async exit(): Promise<void> {
    this.write({ type: "last-prompt", lastPrompt: "go on", sessionId: this.sid });
    await this.hook("SessionEnd", { reason: "prompt_input_exit" });
    this.close();
  }

  /** The terminal's process is gone, without a word. */
  close(): void {
    rmSync(this.registry, { force: true });
    this.process.kill("SIGKILL");
  }
}
