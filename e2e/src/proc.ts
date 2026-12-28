// Child processes of a run: each runs in its own process group (so wrangler's workerd and the daemon's helpers go
// with it), logs to a file, and is stopped with SIGTERM, then SIGKILL after a grace period. Every live group is
// also killed when the test process exits, so a crashed test leaves nothing behind. Windows has neither: there the process
// and all that it started are ended at once.
import { spawn, spawnSync, type ChildProcess } from "node:child_process";
import { createWriteStream, mkdirSync, type WriteStream } from "node:fs";
import { dirname } from "node:path";
import { WINDOWS } from "./paths.ts";

export interface SpawnSpec {
  command: string;
  args: string[];
  env: Record<string, string>;
  cwd: string;
  /** stdout and stderr are appended here. */
  logFile: string;
  /** Written to stdin, then stdin is closed; without it stdin is closed at once. */
  stdin?: string | undefined;
  /** The process asks the test over node's IPC, `{ id, what, args }`, and gets `{ id, value }` or `{ id, error }`. */
  answer?: ((what: string, args: unknown[]) => Promise<unknown>) | undefined;
}

export interface ExitInfo {
  code: number | null;
  signal: NodeJS.Signals | null;
  at: number;
}

const live = new Set<ManagedProcess>();
let exitHookInstalled = false;

function installExitHook(): void {
  if (exitHookInstalled) return;
  exitHookInstalled = true;
  process.on("exit", () => {
    for (const p of live) p.killGroup("SIGKILL");
  });
}

export class ManagedProcess {
  readonly name: string;
  readonly spec: SpawnSpec;
  readonly child: ChildProcess;
  readonly startedAt: number;
  private exitInfo: ExitInfo | null = null;
  private readonly exited: Promise<ExitInfo>;
  private readonly closed: Promise<void>;
  private readonly log: WriteStream;
  private logEnded = false;

  constructor(name: string, spec: SpawnSpec) {
    installExitHook();
    this.name = name;
    this.spec = spec;
    mkdirSync(dirname(spec.logFile), { recursive: true });
    this.log = createWriteStream(spec.logFile, { flags: "a", mode: 0o600 });
    this.log.on("error", () => {});
    this.note(`start ${name}: ${spec.command} ${spec.args.join(" ")}`);
    this.startedAt = Date.now();
    this.child = spawn(spec.command, spec.args, {
      cwd: spec.cwd,
      env: spec.env,
      detached: !WINDOWS, // there it would open a window of its own
      windowsHide: true,
      stdio: spec.answer === undefined ? ["pipe", "pipe", "pipe"] : ["pipe", "pipe", "pipe", "ipc"],
    });
    const { answer } = spec;
    if (answer !== undefined) {
      this.child.on("message", (m: { id: number; what: string; args: unknown[] }) => {
        const say = (said: { value: unknown } | { error: string }): void => {
          if (this.child.connected) this.child.send({ id: m.id, ...said }, () => {}); // it may be gone by now
        };
        answer(m.what, m.args).then((value) => say({ value }), (err: unknown) => say({ error: (err as Error).message }));
      });
    }
    this.child.stdout?.pipe(this.log, { end: false });
    this.child.stderr?.pipe(this.log, { end: false });
    this.child.stdin?.on("error", () => {});
    if (spec.stdin !== undefined) this.child.stdin?.end(spec.stdin);
    else this.child.stdin?.end();
    live.add(this);
    this.exited = new Promise((resolve) => {
      const done = (code: number | null, signal: NodeJS.Signals | null): void => {
        if (this.exitInfo !== null) return;
        this.exitInfo = { code, signal, at: Date.now() };
        live.delete(this);
        this.note(`exit ${name}: code=${code} signal=${signal}`);
        resolve(this.exitInfo);
      };
      this.child.on("exit", done);
      this.child.on("error", (err) => {
        this.note(`spawn error ${name}: ${err.message}`);
        done(null, null);
      });
    });
    this.closed = new Promise((resolve) => {
      this.child.on("close", () => resolve());
      this.child.on("error", () => resolve());
    });
  }

  get pid(): number | undefined {
    return this.child.pid;
  }

  get running(): boolean {
    return this.exitInfo === null;
  }

  get exit(): ExitInfo | null {
    return this.exitInfo;
  }

  wait(): Promise<ExitInfo> {
    return this.exited;
  }

  /** Appends a harness line to the process log. */
  note(text: string): void {
    if (!this.logEnded) this.log.write(`--- ${new Date().toISOString()} ${text}\n`);
  }

  /** Waits for the exit at most `ms`; null when the process still runs. */
  async waitFor(ms: number): Promise<ExitInfo | null> {
    return race(this.exited, ms);
  }

  /** Sends `signal` to the process only (not its group). */
  signal(signal: NodeJS.Signals): void {
    if (this.exitInfo !== null || this.child.pid === undefined) return;
    try {
      process.kill(this.child.pid, signal);
    } catch {
      // already gone
    }
  }

  /** Sends `signal` to the whole process group: a server's runner is two processes. */
  killGroup(signal: NodeJS.Signals): void {
    if (this.child.pid === undefined) return;
    if (WINDOWS) {
      // The number of a process that has ended can be another one's by now.
      if (this.exitInfo === null) spawnSync("taskkill", ["/PID", String(this.child.pid), "/T", "/F"], { stdio: "ignore", windowsHide: true });
      return;
    }
    try {
      process.kill(-this.child.pid, signal);
    } catch {
      // group already gone
    }
  }

  /**
   * SIGTERM to the process (or its group), then SIGKILL to the group after `graceMs`. The group is always killed at
   * the end so helpers that outlive their parent go too; the log is closed once the output pipes are.
   */
  async stop(opts: { graceMs: number; group?: boolean } = { graceMs: 10_000 }): Promise<ExitInfo> {
    if (this.exitInfo === null) {
      if (opts.group === true || WINDOWS) this.killGroup("SIGTERM");
      else this.signal("SIGTERM");
      if ((await this.waitFor(opts.graceMs)) === null) {
        this.note(`${this.name} ignored SIGTERM for ${opts.graceMs} ms: SIGKILL`);
        this.killGroup("SIGKILL");
      }
    }
    const info = await this.exited;
    this.killGroup("SIGKILL");
    await this.closeLog();
    return info;
  }

  /** Closes the log after the output pipes closed (at most 5 s after the exit). */
  async closeLog(): Promise<void> {
    await race(this.closed, 5_000);
    if (this.logEnded) return;
    this.logEnded = true;
    this.child.stdout?.unpipe(this.log);
    this.child.stderr?.unpipe(this.log);
    await new Promise<void>((resolve) => this.log.end(() => resolve()));
  }
}

async function race<T>(p: Promise<T>, ms: number): Promise<T | null> {
  let timer: NodeJS.Timeout | undefined;
  const timeout = new Promise<null>((resolve) => {
    timer = setTimeout(() => resolve(null), ms);
  });
  try {
    return await Promise.race([p, timeout]);
  } finally {
    clearTimeout(timer);
  }
}

/** Processes started by this test process that have not exited yet (teardown checks). */
export function liveProcesses(): ManagedProcess[] {
  return [...live];
}
