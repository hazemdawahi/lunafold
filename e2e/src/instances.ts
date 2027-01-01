// The two device instances, both the real `lunafold` binary with the fake ACP agent, on this machine:
// - the laptop: `lunafold daemon` with its own HOME, config.json (config.md §1), space folder, Claude config and temp
//   dirs, the device token in a test secret store (never the login Keychain) and the control socket;
// - the runner: `lunafold runner` with another HOME and LUNAFOLD_DATA, rewrite path mode, started by the local
//   provider with the environment of machine.md §1.4 (LUNAFOLD_PROVIDER=local).
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { delimiter, join } from "node:path";
import type { Binaries } from "./binaries.ts";
import { ControlClient, type DaemonStatus } from "./control.ts";
import { homeEnv, MAX_SOCKET_PATH } from "./paths.ts";
import { awakeEnv, bigFilesEnv, switchEnv } from "./position.ts";
import type { BootstrapResult } from "./phone.ts";
import type { Npm } from "./npm-stand-in.ts";
import { ManagedProcess, type SpawnSpec } from "./proc.ts";
import { instancePath, type Stubs } from "./stubs.ts";
import { Terminal } from "./terminal.ts";
import { waitFor } from "./wait.ts";

/**
 * No device of a run downloads anything: every address but this computer's own goes through a proxy that is not there, so
 * a download fails at once, and no published agent can get here and start. `NO_PROXY` is for npm: Go asks no proxy for this
 * computer's own address, and npm would, for the package server of a test too.
 */
const NO_DOWNLOADS = { HTTPS_PROXY: "http://127.0.0.1:9", HTTP_PROXY: "http://127.0.0.1:9", NO_PROXY: "127.0.0.1,localhost" };

/** What the laptop's stand-in login holds. */
export const LAPTOP_LOGIN = "login-of-the-e2e-laptop";

/** The agent of a device's sessions: the fake one, or `noAgent` where Lunafold runs no sessions of its own. */
const agentEnv = (o: { binaries: Binaries; noAgent?: string[] }): Record<string, string> =>
  o.noAgent === undefined
    ? { LUNAFOLD_ACP_AGENT_COMMAND: JSON.stringify([o.binaries.fakeAgent]), ...switchEnv(), ...awakeEnv() }
    : { LUNAFOLD_ACP_AGENT_COMMAND: JSON.stringify(o.noAgent), ...bigFilesEnv(), ...awakeEnv() };

/** agents.claude.acpAdapter (config.md §1): the exact pinned spec the daemon requires. */
const ACP_ADAPTER_SPEC = "@agentclientprotocol/claude-agent-acp@0.118.1";

export interface LaptopOptions {
  dir: string;
  logFile: string;
  binaries: Binaries;
  stubs: Stubs;
  routerUrl: string;
  caFile: string;
  boot: BootstrapResult;
  deviceName: string;
  /** Its home folder, when that is not a new one in `dir` (windows/pc.ts). */
  home?: string;
  /** Its linked folder, below its home folder; by default one beside it. null: setup makes one (NewComputer). */
  folder?: string | null;
  /** An npm of its own, before the stand-ins on its PATH. Its downloads go through the proxy of that npm's registry. */
  npm?: Npm;
  /** Lunafold runs no sessions of its own here, and this command stands where an agent would start (no-agent.sh). */
  noAgent?: string[];
  /** More of the daemon's environment, such as a test switch. */
  env?: Record<string, string>;
}

export class Laptop {
  readonly o: LaptopOptions;
  readonly home: string;
  spacePath: string;
  readonly claudeConfigDir: string;
  readonly tmpDir: string;
  readonly secretsDir: string;
  readonly socketPath: string;
  readonly control: ControlClient;
  daemon: ManagedProcess | null = null;

  constructor(o: LaptopOptions) {
    this.o = o;
    this.home = o.home ?? join(o.dir, "h");
    this.spacePath = typeof o.folder === "string" ? join(this.home, o.folder) : join(o.dir, "space");
    this.claudeConfigDir = join(this.home, ".claude");
    this.tmpDir = join(o.dir, "t");
    this.secretsDir = join(o.dir, "k");
    this.socketPath = join(this.home, ".lunafold", "run", "daemon.sock");
    if (Buffer.byteLength(this.socketPath) > MAX_SOCKET_PATH) {
      throw new Error(`control socket path is ${Buffer.byteLength(this.socketPath)} bytes (macOS max ${MAX_SOCKET_PATH}): use a shorter LUNAFOLD_E2E_STATE_DIR`);
    }
    for (const d of [this.home, this.claudeConfigDir, this.tmpDir]) mkdirSync(d, { recursive: true, mode: 0o700 });
    if (o.folder !== null) mkdirSync(this.spacePath, { recursive: true, mode: 0o700 });
    mkdirSync(this.secretsDir, { recursive: true, mode: 0o700 });
    // The owner uses Claude on his own computer: the stand-in is signed in there (fake-claude-auth.sh).
    writeFileSync(join(this.claudeConfigDir, ".credentials.json"), `{"fake":"${LAPTOP_LOGIN}","loginExpiresAt":"2099-12-31T00:00:00.000Z"}\n`, { mode: 0o600 });
    const { unixProxy } = o.binaries;
    this.control = new ControlClient(this.socketPath, unixProxy === null ? null : { program: unixProxy, logFile: `${o.logFile}.socket` });
  }

  /** The program that runs in the background. */
  get program(): string {
    return this.o.binaries.lunafold;
  }

  /** The daemon's whole environment: nothing from the harness's own environment leaks in. */
  env(): Record<string, string> {
    const { npm } = this.o;
    return {
      ...NO_DOWNLOADS,
      ...(npm && { HTTPS_PROXY: npm.proxy, HTTP_PROXY: npm.proxy }),
      ...homeEnv(this.home, this.tmpDir),
      PATH: [...(npm ? [npm.binDir] : []), instancePath(this.o.stubs)].join(delimiter),
      CLAUDE_CONFIG_DIR: this.claudeConfigDir,
      CLAUDE_CODE_TMPDIR: this.tmpDir,
      LUNAFOLD_TEST_HOOKS: "1",
      LUNAFOLD_TEST_SECRETS_DIR: this.secretsDir,
      LUNAFOLD_TEST_CA_FILE: this.o.caFile,
      ...agentEnv(this.o),
      ...this.o.env,
    };
  }

  /** ~/.lunafold/config.json as `npx lunafold init` writes it (config.md §1). */
  writeConfig(): void {
    const b = this.o.boot;
    const config = {
      version: 1,
      routerUrl: this.o.routerUrl,
      deploymentId: b.deploymentId,
      deviceId: b.laptop.device.deviceId,
      deviceName: this.o.deviceName,
      spaces: [{ spaceId: b.space.spaceId, path: this.spacePath, name: b.space.name }],
      agents: {
        claude: { enabled: true, executable: this.o.stubs.claude, configDir: this.claudeConfigDir, acpAdapter: ACP_ADAPTER_SPEC },
      },
      plan: "paid",
      logLevel: "debug",
      overrides: { configDeleteWaitMs: 4000 }, // two config passes, not five minutes
    };
    const dir = join(this.home, ".lunafold");
    mkdirSync(dir, { recursive: true, mode: 0o700 });
    writeFileSync(join(dir, "config.json"), `${JSON.stringify(config, null, 2)}\n`, { mode: 0o600 });
  }

  get stateDir(): string {
    return join(this.home, ".lunafold", "state");
  }

  /** Runs one `lunafold` command on this laptop. */
  async cli(...args: string[]): Promise<{ code: number | null; stdout: string; stderr: string }> {
    return runOnce(this.o.binaries.lunafold, args, this.env(), "", this.o.dir);
  }

  /** The same in another folder than the run's own, such as a project, for up to three minutes. */
  async cliIn(cwd: string, ...args: string[]): Promise<{ code: number | null; stdout: string; stderr: string }> {
    return runOnce(this.o.binaries.lunafold, args, this.env(), "", cwd, 180_000);
  }

  /** The same as a person types it, in a terminal, which the system's `script` has. All that it prints comes on stdout. */
  async typed(...args: string[]): Promise<{ code: number | null; stdout: string; stderr: string }> {
    const inTerminal = process.platform === "darwin" ? 'script -q /dev/null "$@"' : 'script -qec "$*" /dev/null';
    return runOnce("/bin/sh", ["-c", `exec ${inTerminal} < /dev/null`, "sh", this.program, ...args], this.env(), "", this.home);
  }

  /** `lunafold <args>` in a terminal where the owner sits and answers. `stop` ends it, and it ends by itself. */
  sit(...args: string[]): { terminal: Terminal; process: ManagedProcess } {
    const terminal = new Terminal(join(this.o.dir, "typed", args[0] ?? ""), this.o.binaries.unixProxy);
    const process = new ManagedProcess(`lunafold ${args[0]}`, terminal.run({ command: this.program, args, env: this.env(), cwd: this.home, logFile: `${this.o.logFile}.typed` }));
    terminal.runs = () => process.running;
    return { terminal, process };
  }

  /** A command that asks for the owner's yes, whose question has these words: he says it, and it works. Answers his screen. */
  async yesTo(about: RegExp | Promise<RegExp>, ...args: string[]): Promise<string> {
    const { terminal, process } = this.sit(...args);
    try {
      // `lunafold yes` says first what others changed on the list of machines (trust.md §11.4). Whoever waits here for a new computer's
      // number presses Enter there: that computer gets its answer, and so its number, only after that.
      if (args[0] === "yes" && (await terminal.sees(/OK: press Enter |Waiting for |Let /))[0].startsWith("OK")) terminal.type("");
      await terminal.saysYes(await about);
      const exit = await process.waitFor(60_000);
      if (exit?.code !== 0) throw new Error(`lunafold ${args.join(" ")} ended with ${JSON.stringify(exit)}:\n${terminal.screen}`);
      return terminal.screen;
    } finally {
      await process.stop();
    }
  }

  /** The same for a command that must work: what it prints on stdout. Any exit code but 0 throws. */
  async cliOk(...args: string[]): Promise<string> {
    const r = await this.cli(...args);
    if (r.code !== 0) throw new Error(`lunafold ${args.join(" ")} failed (${r.code}): ${r.stderr}`);
    return r.stdout;
  }

  /** `lunafold keychain set device-token` with the token on stdin, as setup does (config.md §2), into the test store. */
  async storeToken(token: string): Promise<void> {
    const r = await runOnce(this.o.binaries.lunafold, ["keychain", "set", "device-token"], this.env(), `${token}\n`, this.o.dir);
    if (r.code !== 0) throw new Error(`lunafold keychain set failed (${r.code}): ${r.stderr}`);
    if (!existsSync(join(this.secretsDir, "device-token"))) {
      throw new Error("lunafold keychain set did not write the test secret store: the binary lacks LUNAFOLD_TEST_SECRETS_DIR (need N1)");
    }
  }

  /**
   * Marks `dir` trusted in Claude Code on this laptop, as accepting its trust dialog does (agents.md §3.9):
   * `projects[dir].hasTrustDialogAccepted` in the global config the daemon's adapter reads, `<home>/.claude.json`
   * (CLAUDE_CONFIG_DIR is the default `<home>/.claude`). This instance's file, never the owner's.
   */
  trustInClaude(dir: string): void {
    const p = join(this.home, ".claude.json");
    const cfg = (existsSync(p) ? JSON.parse(readFileSync(p, "utf8")) : {}) as { projects?: Record<string, Record<string, unknown>> };
    cfg.projects ??= {};
    cfg.projects[dir] = { ...(cfg.projects[dir] ?? {}), hasTrustDialogAccepted: true };
    writeFileSync(p, `${JSON.stringify(cfg, null, 2)}\n`, { mode: 0o600 });
  }

  /** The laptop's current device token from its test secret store (the daemon keeps a rotated token there). */
  deviceToken(): string {
    return readFileSync(join(this.secretsDir, "device-token"), "utf8").trim();
  }

  async start(): Promise<void> {
    this.launch();
    await this.waitConnected();
  }

  /** Starts the daemon and waits for nothing. */
  launch(): void {
    this.daemon = new ManagedProcess("daemon", {
      command: this.program,
      args: ["daemon"],
      env: this.env(),
      cwd: this.home,
      logFile: this.o.logFile,
    });
  }

  async waitConnected(timeoutMs = 60_000): Promise<DaemonStatus> {
    return waitFor(
      "the laptop daemon connected to the router",
      async (seen) => {
        if (this.daemon !== null && !this.daemon.running) throw new Error(`the laptop daemon exited (${JSON.stringify(this.daemon.exit)}); see ${this.o.logFile}`);
        try {
          const s = await this.control.status();
          seen.value = s.router;
          return s.router.connected ? s : undefined;
        } catch (err) {
          seen.value = String(err);
          return undefined;
        }
      },
      { timeoutMs, intervalMs: 250 },
    );
  }

  /** Graceful stop (POST /v1/shutdown: flush and release), then SIGTERM/SIGKILL if it hangs. */
  async stop(): Promise<void> {
    await this.stopDaemon();
    await this.control.close();
  }

  private async stopDaemon(): Promise<void> {
    const d = this.daemon;
    if (d === null) return;
    if (d.running) {
      try {
        await this.control.shutdown();
      } catch {
        // fall through to signals
      }
      // sleepFlushBudgetMs (20 s) plus the exit
      if ((await d.waitFor(30_000)) === null) d.note("no exit after POST /v1/shutdown");
    }
    await d.stop({ graceMs: 10_000 });
  }
}

export interface RunnerOptions {
  dir: string;
  logFile: string;
  binaries: Binaries;
  stubs: Stubs;
  routerUrl: string;
  caFile: string;
  /** LUNAFOLD_MACHINE_TOKEN (machine.md §5); the runner rotates it and keeps the new one in LUNAFOLD_DATA/state. */
  machineToken?: string | undefined;
  /** LUNAFOLD_ENROLL_CODE instead: the server comes in with the code of an add (auth.md §3.1). */
  enrollCode?: string;
  /** LUNAFOLD_IDLE_EXIT seconds (idleExitS = 600 like Fly by default). */
  idleExitS?: number;
  /** The agent credential of its environment: a fake API key by default (machine.md §5), `{}` for none. */
  credential?: Record<string, string>;
  /** Each start of an agent waits this long first, as for an `npm install` (LUNAFOLD_TEST_SLOW_INSTALL_MS). */
  slowInstallMs?: number;
  /** As on a computer (LaptopOptions). */
  noAgent?: string[];
  /** More of its environment, such as a test switch. */
  env?: Record<string, string>;
}

export class Runner {
  readonly o: RunnerOptions;
  readonly home: string;
  readonly data: string;
  readonly tmpDir: string;

  constructor(o: RunnerOptions) {
    this.o = o;
    this.home = join(o.dir, "h");
    this.data = join(o.dir, "d");
    this.tmpDir = join(o.dir, "t");
    for (const d of [this.home, this.data, this.tmpDir]) mkdirSync(d, { recursive: true, mode: 0o700 });
  }

  /** The space root on the machine in rewrite mode for LUNAFOLD_PROVIDER=local (A3: $LUNAFOLD_DATA/work/<davName>). */
  spaceRoot(davName: string): string {
    return join(this.data, "work", davName);
  }

  get claudeConfigDir(): string {
    return join(this.home, ".claude");
  }

  get stateDir(): string {
    return join(this.data, "state");
  }

  /** The token that this server has now: one that it got itself (auth.md §11), or the one that it was started with. */
  token(): string {
    const own = join(this.stateDir, "device-token");
    return existsSync(own) ? readFileSync(own, "utf8").trim() : (this.o.machineToken ?? "");
  }

  /** machine.md §1.4 for a local process (start n of the provider). */
  spec(start: number): SpawnSpec {
    const env: Record<string, string> = {
      ...NO_DOWNLOADS,
      ...homeEnv(this.home, this.tmpDir),
      PATH: instancePath(this.o.stubs),
      CLAUDE_CODE_TMPDIR: this.tmpDir,
      LUNAFOLD_ROUTER_URL: this.o.routerUrl,
      ...(this.o.enrollCode !== undefined ? { LUNAFOLD_ENROLL_CODE: this.o.enrollCode } : this.o.machineToken !== undefined ? { LUNAFOLD_MACHINE_TOKEN: this.o.machineToken } : {}),
      // machine.md §5: one fake agent credential. The fake ACP agent never calls a model.
      ...(this.o.credential ?? { ANTHROPIC_API_KEY: "lunafold-e2e-fake-api-key" }),
      LUNAFOLD_PROVIDER: "local",
      LUNAFOLD_IDLE_EXIT: String(this.o.idleExitS ?? 600),
      LUNAFOLD_DATA: this.data,
      LUNAFOLD_PATH_MODE: "rewrite",
      LUNAFOLD_LOG_LEVEL: "debug",
      ...agentEnv(this.o),
      LUNAFOLD_TEST_HOOKS: "1",
      LUNAFOLD_TEST_CA_FILE: this.o.caFile,
      LUNAFOLD_TEST_IDLE_PULL_MS: "1000", // not a minute: the scenarios wait for an idle server's files many times
      ...(this.o.slowInstallMs === undefined ? {} : { LUNAFOLD_TEST_SLOW_INSTALL_MS: String(this.o.slowInstallMs) }),
      LUNAFOLD_E2E_RUNNER_START: String(start),
      ...this.o.env,
    };
    return { command: this.o.binaries.lunafold, args: ["runner"], env, cwd: this.home, logFile: this.o.logFile };
  }

  /** `lunafold <args>` beside the running runner, as `docker exec` runs it in a server's container; `input` is typed. */
  exec(args: string[], input: string): Promise<{ code: number | null; stdout: string; stderr: string }> {
    return runOnce(this.o.binaries.lunafold, args, this.spec(0).env, input, this.home);
  }
}

export async function runOnce(
  command: string,
  args: string[],
  env: Record<string, string>,
  input: string,
  cwd: string,
  maxMs = 30_000,
): Promise<{ code: number | null; stdout: string; stderr: string }> {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, { env, cwd, stdio: ["pipe", "pipe", "pipe"] });
    let stdout = "";
    let stderr = "";
    const timer = setTimeout(() => child.kill("SIGKILL"), maxMs);
    child.stdout.on("data", (c: Buffer) => (stdout += c.toString("utf8")));
    child.stderr.on("data", (c: Buffer) => (stderr += c.toString("utf8")));
    child.on("error", reject);
    child.on("close", (code) => {
      clearTimeout(timer);
      resolve({ code, stdout, stderr });
    });
    child.stdin.on("error", () => {}); // it may end before it reads
    child.stdin.end(input);
  });
}
