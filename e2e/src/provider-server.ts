// The local machine provider (machine.md §5): an HTTP server on 127.0.0.1 that the router's LocalProvider
// (providers/src/local.ts) calls at LOCAL_PROVIDER_URL. It runs one `lunafold runner` as a local process:
//   GET /status, POST /start, POST /stop, POST /resize {"size"} → ProviderStatus JSON.
// The status follows the process: `stopped` before the first start and after exit 0 (idle exit, SIGTERM), `failed`
// with lastExit after a non-zero exit. Stop sends SIGTERM and waits machineStopTimeoutS before SIGKILL.
import { createServer, type IncomingMessage, type Server, type ServerResponse } from "node:http";
import { DEFAULTS, type ProviderState, type ProviderStatus, type SizeOption } from "../../contracts/ts/src/index.ts";
import { flySizeOptions } from "../../contracts/ts/src/machine-provider.ts";
import { ManagedProcess, type ExitInfo, type SpawnSpec } from "./proc.ts";

export interface ProviderServerOptions {
  port: number;
  host?: string;
  /** Builds the runner process for each start (fresh env each time). */
  runner: (start: number) => SpawnSpec;
  /** SIGTERM → SIGKILL wait; machineStopTimeoutS (30 s) by default. */
  stopTimeoutMs?: number | undefined;
  /** How long a new process must live before the status says `started` (crash detection). */
  startGraceMs?: number | undefined;
}

export interface RequestRecord {
  method: string;
  path: string;
  body: string;
  at: number;
}

/** Chaos faults of POST /start (machine.md §5 failures): a refusal with a machine.md §3.4 code. */
export interface StartRefusal {
  status: number;
  code: string;
  message: string;
  retryable: boolean;
}

export class LocalProviderServer {
  readonly requests: RequestRecord[] = [];
  /** Every runner process started, oldest first. */
  readonly processes: ManagedProcess[] = [];
  /** Chaos: while set, every POST /start answers this error and starts nothing (a provider that refuses). */
  refuseStart: StartRefusal | null = null;
  /** Chaos: this many next starts run a process that exits with `crashExitCode` at once (a crash while booting). */
  crashNextStarts = 0;
  crashExitCode = 1;
  private readonly o: { host: string; port: number; runner: (start: number) => SpawnSpec; stopTimeoutMs: number; startGraceMs: number };
  private server: Server | null = null;
  private state: ProviderState = "stopped";
  private providerState = "stopped";
  private updatedAt = Date.now();
  private lastExit: ProviderStatus["lastExit"] = null;
  /** The SizeOption last resized to (machine.md §5); local runners only record it. */
  private size: SizeOption | null = null;
  private proc: ManagedProcess | null = null;
  private starts = 0;
  private stopRequested = false;
  private pendingStart = false;
  private graceTimer: NodeJS.Timeout | undefined;
  private stopping: Promise<void> | null = null;

  constructor(o: ProviderServerOptions) {
    this.o = {
      host: o.host ?? "127.0.0.1",
      port: o.port,
      runner: o.runner,
      stopTimeoutMs: o.stopTimeoutMs ?? DEFAULTS.machineStopTimeoutS * 1000,
      startGraceMs: o.startGraceMs ?? 500,
    };
  }

  get url(): string {
    return `http://${this.o.host}:${this.o.port}`;
  }

  get current(): ManagedProcess | null {
    return this.proc;
  }

  async listen(): Promise<void> {
    const server = createServer((req, res) => {
      this.handle(req, res).catch((err: unknown) => {
        send(res, 500, errorBody("provider_error", String(err), true));
      });
    });
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject);
      server.listen(this.o.port, this.o.host, () => resolve());
    });
    this.server = server;
  }

  status(): ProviderStatus {
    return {
      state: this.state,
      providerState: this.providerState,
      region: null,
      size: this.size,
      image: null,
      updatedAt: this.updatedAt,
      lastExit: this.lastExit,
    };
  }

  /** Stops the runner (if any) and the server. */
  async close(): Promise<void> {
    this.pendingStart = false;
    await this.stopRunner();
    const server = this.server;
    this.server = null;
    if (server !== null) {
      server.closeAllConnections();
      await new Promise<void>((resolve) => server.close(() => resolve()));
    }
  }

  private set(state: ProviderState, providerState: string): void {
    this.state = state;
    this.providerState = providerState;
    this.updatedAt = Date.now();
  }

  private async handle(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const body = await readBody(req);
    const path = new URL(req.url ?? "/", "http://local").pathname;
    this.requests.push({ method: req.method ?? "", path, body, at: Date.now() });
    switch (`${req.method} ${path}`) {
      case "GET /status":
        return send(res, 200, this.status());
      case "POST /start": {
        const refusal = this.refuseStart;
        if (refusal !== null) return send(res, refusal.status, { error: { code: refusal.code, message: refusal.message, retryable: refusal.retryable } });
        this.start();
        return send(res, 200, this.status());
      }
      case "POST /stop":
        void this.stopRunner();
        return send(res, 200, this.status());
      case "POST /resize":
        return this.resize(body, res);
    }
    if (["/status", "/start", "/stop", "/resize"].includes(path)) {
      res.setHeader("allow", path === "/status" ? "GET" : "POST");
      return send(res, 405, errorBody("provider_error", `${req.method} ${path} is not allowed`));
    }
    return send(res, 404, errorBody("provider_error", `no route ${path}`));
  }

  private resize(body: string, res: ServerResponse): void {
    let size: unknown;
    try {
      size = (JSON.parse(body) as { size?: unknown }).size;
    } catch {
      return send(res, 400, errorBody("provider_error", "the body is not a JSON object"));
    }
    const option = flySizeOptions(1, "paid").find((s) => s.id === size);
    if (option === undefined) return send(res, 422, errorBody("provider_error", "size must be small, medium or large"));
    if (this.state !== "stopped" && this.state !== "failed") {
      return send(res, 409, errorBody("invalid_state", `the machine is ${this.state}: resize needs a stopped machine`));
    }
    this.size = option;
    this.updatedAt = Date.now();
    return send(res, 200, this.status());
  }

  /** Starts the runner, as Docker does after a boot: nobody asks the hub for it. */
  start(): void {
    if (this.state === "started" || this.state === "starting") return;
    if (this.state === "stopping") {
      // Started again while stopping: run once the old process is gone.
      this.pendingStart = true;
      this.set("starting", "waiting for the previous runner to exit");
      return;
    }
    this.spawnRunner();
  }

  private spawnRunner(): void {
    this.stopRequested = false;
    this.starts += 1;
    let spec = this.o.runner(this.starts);
    if (this.crashNextStarts > 0) {
      this.crashNextStarts -= 1;
      spec = { ...spec, command: "/bin/sh", args: ["-c", `exit ${this.crashExitCode}`] };
    }
    const proc = new ManagedProcess(`runner#${this.starts}`, spec);
    this.proc = proc;
    this.processes.push(proc);
    this.set("starting", "spawning");
    clearTimeout(this.graceTimer);
    this.graceTimer = setTimeout(() => {
      if (this.proc === proc && proc.running && this.state === "starting") this.set("started", `running pid ${proc.pid}`);
    }, this.o.startGraceMs);
    void proc.wait().then((exit) => this.onExit(proc, exit));
  }

  private onExit(proc: ManagedProcess, exit: ExitInfo): void {
    if (this.proc !== proc) return;
    clearTimeout(this.graceTimer);
    this.lastExit = { exitCode: exitCode(exit), oomKilled: false, at: exit.at };
    this.proc = null;
    void proc.closeLog();
    if (this.stopRequested) return; // stopRunner sets the state once the stop is over
    this.settle(this.lastExit.exitCode);
  }

  private settle(code: number): void {
    this.set(code === 0 ? "stopped" : "failed", `exited ${code}`);
  }

  /** SIGTERM, wait stopTimeoutMs, SIGKILL; then a pending start runs. */
  stopRunner(): Promise<void> {
    if (this.stopping !== null) return this.stopping;
    const proc = this.proc;
    if (proc === null) return Promise.resolve();
    this.stopRequested = true;
    this.pendingStart = false;
    this.set("stopping", `SIGTERM sent to pid ${proc.pid}`);
    this.stopping = (async () => {
      const exit = await proc.stop({ graceMs: this.o.stopTimeoutMs });
      this.lastExit = { exitCode: exitCode(exit), oomKilled: false, at: exit.at };
      if (this.proc === proc) this.proc = null;
      this.stopping = null;
      if (this.pendingStart) {
        this.pendingStart = false;
        this.spawnRunner();
      } else {
        this.settle(this.lastExit.exitCode);
      }
    })();
    return this.stopping;
  }
}

/** A signal death counts as 128 + the signal number, like a shell (SIGKILL → 137). */
function exitCode(exit: ExitInfo): number {
  if (exit.code !== null) return exit.code;
  const n: Partial<Record<NodeJS.Signals, number>> = { SIGHUP: 1, SIGINT: 2, SIGABRT: 6, SIGKILL: 9, SIGSEGV: 11, SIGTERM: 15 };
  return exit.signal === null ? 1 : 128 + (n[exit.signal] ?? 0);
}

/** The files-api.md error envelope with a machine.md §3.4 code. */
function errorBody(code: "provider_error" | "invalid_state", message: string, retryable = false): { error: { code: string; message: string; retryable: boolean } } {
  return { error: { code, message, retryable } };
}

function readBody(req: IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    let s = "";
    req.setEncoding("utf8");
    req.on("data", (c: string) => {
      s += c;
      if (s.length > 64 * 1024) req.destroy(new Error("body too large"));
    });
    req.on("end", () => resolve(s));
    req.on("error", reject);
  });
}

function send(res: ServerResponse, status: number, body: unknown): void {
  const text = JSON.stringify(body);
  // No keep-alive: a pooled connection to a server that a test (or a new run) replaced on the same port would be
  // reused and reset.
  res.writeHead(status, {
    "content-type": "application/json",
    "content-length": Buffer.byteLength(text),
    "cache-control": "no-store",
    connection: "close",
  });
  res.end(text);
}
