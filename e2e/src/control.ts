// The laptop daemon's control API: HTTP/1.1 over the Unix socket ~/.lunafold/run/daemon.sock (config.md §3), plus
// the test-only routes of LUNAFOLD_TEST_HOOKS=1 (A3 report: POST /v1/test/power, POST /v1/test/network).
import { request } from "node:http";
import { createServer, type AddressInfo } from "node:net";
import { dirname } from "node:path";
import { ManagedProcess } from "./proc.ts";
import { waitFor } from "./wait.ts";

/** SyncWaiting (stream.md §7.6): the first copies that wait for the hub. */
export interface SyncWaiting {
  bytes: number;
  files: number;
  for: "room" | "day";
  until?: number;
  names?: string[];
  more?: number;
}

export interface DaemonStatus {
  version: string;
  deviceId: string;
  router: { connected: boolean; lastConnectedAt: number | null; lastError: { code: string; message: string } | null };
  mode: string | null;
  awake: boolean;
  spaces: { spaceId: string; path: string; state: string; pendingUploads: number; pendingDownloads: number; lastSyncAt: number | null; waiting?: SyncWaiting }[];
  leases: { sessionId: string; epoch: number; expiresAt: number }[];
  /** LocalGuard (config.md §3): guards this laptop holds or waits on. */
  guards: unknown[];
}

export type PowerEvent = "will_sleep" | "will_shutdown" | "did_wake" | "dark_wake";

export class ControlError extends Error {
  readonly status: number;
  readonly code: string | undefined;

  constructor(path: string, status: number, text: string) {
    let code: string | undefined;
    try {
      code = (JSON.parse(text) as { error?: { code?: string } }).error?.code;
    } catch {
      code = undefined;
    }
    super(`daemon ${path} → ${status} ${text.slice(0, 300)}`);
    this.status = status;
    this.code = code;
  }
}

export class ControlClient {
  readonly socketPath: string;
  /** What carries the socket to a port of this computer, on Windows (Binaries.unixProxy). */
  private readonly proxy: { program: string; logFile: string } | null;
  private carrier: Promise<{ process: ManagedProcess; port: number }> | null = null;

  constructor(socketPath: string, proxy: { program: string; logFile: string } | null = null) {
    this.socketPath = socketPath;
    this.proxy = proxy;
  }

  private async carry(proxy: { program: string; logFile: string }): Promise<{ process: ManagedProcess; port: number }> {
    const free = createServer();
    await new Promise<void>((resolve) => free.listen(0, "127.0.0.1", resolve));
    const { port } = free.address() as AddressInfo;
    await new Promise((resolve) => free.close(resolve));
    const env = Object.fromEntries(Object.entries(process.env).filter((e): e is [string, string] => e[1] !== undefined));
    const process_ = new ManagedProcess("lf-unix-proxy", { command: proxy.program, args: ["socket", String(port), this.socketPath], env, cwd: dirname(proxy.program), logFile: proxy.logFile });
    let said = "";
    process_.child.stdout?.on("data", (d: Buffer) => (said += d.toString("utf8")));
    await waitFor("lf-unix-proxy listens", () => {
      if (!process_.running) throw new Error(`lf-unix-proxy ended; see ${proxy.logFile}`);
      return said.includes("ready") ? true : undefined;
    }, { timeoutMs: 30_000, intervalMs: 20 });
    return { process: process_, port };
  }

  /** Ends what carries the socket. The next call starts it again. */
  async close(): Promise<void> {
    const carrier = await this.carrier;
    this.carrier = null;
    await carrier?.process.stop();
  }

  async call<T>(method: string, path: string, body?: unknown, timeoutMs = 30_000): Promise<T> {
    if (this.proxy !== null) this.carrier ??= this.carry(this.proxy);
    const carrier = await this.carrier;
    const payload = body === undefined ? undefined : JSON.stringify(body);
    return new Promise<T>((resolve, reject) => {
      const req = request(
        {
          ...(carrier === null ? { socketPath: this.socketPath } : { host: "127.0.0.1", port: carrier.port, agent: false }),
          method,
          path,
          headers: payload === undefined ? {} : { "content-type": "application/json", "content-length": Buffer.byteLength(payload) },
          timeout: timeoutMs,
        },
        (res) => {
          let text = "";
          res.setEncoding("utf8");
          res.on("data", (c: string) => (text += c));
          res.on("end", () => {
            const status = res.statusCode ?? 0;
            if (status < 200 || status >= 300) return reject(new ControlError(path, status, text));
            resolve((text === "" ? null : JSON.parse(text)) as T);
          });
        },
      );
      req.on("timeout", () => req.destroy(new Error(`daemon ${path}: no answer in ${timeoutMs} ms`)));
      req.on("error", reject);
      req.end(payload);
    });
  }

  /** The deletes that wait on this computer for its owner (contracts/state.md §18.7). */
  deletes(): Promise<{ deletes: { text: { spaceId: string; count: number; sha256: string }; place: string; paths: string[] }[] }> {
    return this.call("GET", "/v1/sync/deletes");
  }
  status(): Promise<DaemonStatus> {
    return this.call<DaemonStatus>("GET", "/v1/status");
  }

  sessions(): Promise<{ sessions: { sessionId: string }[] }> {
    return this.call("GET", "/v1/sessions");
  }

  /** Uploads everything pending (POST /v1/sync/flush); returns the reached heads. */
  flush(namespace: string | null = null): Promise<{ heads: Record<string, number> }> {
    return this.call("POST", "/v1/sync/flush", { namespace }, 120_000);
  }

  /** Simulated power event; resolves once the daemon handled it (for will_sleep: released and flushed). */
  power(event: PowerEvent): Promise<unknown> {
    return this.call("POST", "/v1/test/power", { event }, 120_000);
  }

  network(online: boolean): Promise<unknown> {
    return this.call("POST", "/v1/test/network", { online });
  }

  /** `lunafold sync pause` and `resume` (config.md §3); without `forMs` the pause lasts `syncPauseMs`. */
  pause(forMs?: number): Promise<unknown> {
    return this.call("POST", "/v1/sync/pause", { spaceId: null, ...(forMs === undefined ? {} : { forMs }) });
  }

  resume(): Promise<unknown> {
    return this.call("POST", "/v1/sync/resume", { spaceId: null });
  }

  shutdown(): Promise<unknown> {
    return this.call("POST", "/v1/shutdown", {});
  }
}
