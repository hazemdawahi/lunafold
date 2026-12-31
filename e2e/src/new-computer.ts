// A computer that joins (auth.md §4.7): setup's own `npx lunafold join` on a home folder that Lunafold has never seen.
// Setup runs as it is, in a process of its own (join-program.ts), and installs the real program from a release that is
// packed there. What lies outside of the computer it asks the test for, and gets it from here: the Cloudflare account,
// and what starts the background program. No launchctl, no systemctl, no wrangler and no npm ever runs.
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { Laptop, runOnce, type LaptopOptions } from "./instances.ts";
import { harnessEnv, program, REPO_ROOT } from "./paths.ts";
import { ManagedProcess } from "./proc.ts";
import { packedRelease } from "./release.ts";
import type { RouterInstance } from "./router.ts";
import { waitFor } from "./wait.ts";

export interface Around {
  router: RouterInstance;
  /** What the hub's Worker says of itself in the account: the workspace's name, and the computer that made it. */
  workspace: string;
  madeOn: string;
  logFile: string;
  /** The setup of an earlier release (`releaseSource`), in the place of this checkout's. */
  setupFrom?: string;
}

/** Every run packs the release first (join-program.ts): two seconds, or a minute on a computer that has too much to do. */
const PATIENCE_MS = 150_000;

/** One `npx lunafold join` that runs. */
export class JoinRun {
  readonly process: ManagedProcess;
  private text = "";

  constructor(process: ManagedProcess) {
    this.process = process;
    process.child.stdout?.on("data", (d: Buffer) => (this.text += d.toString("utf8")));
    process.child.stderr?.on("data", (d: Buffer) => (this.text += d.toString("utf8")));
  }

  /** What stands on its screen so far, without colours. */
  get screen(): string {
    return this.text.replace(/\u001b\[[0-9;?]*[a-zA-Z]/g, "");
  }

  /** The `n`th number that it shows, from 1. */
  async number(n = 1): Promise<string> {
    return waitFor(`number ${n} on the new computer's screen`, (seen) => {
      const shown = [...this.screen.matchAll(/^\s*(\d) (\d) (\d)\s*$/gm)].map((m) => m.slice(1).join(""));
      seen.value = this.screen;
      if (shown[n - 1] === undefined && !this.process.running) throw new Error(`join ended before its number ${n}:\n${this.screen}`);
      return shown[n - 1];
    }, { timeoutMs: PATIENCE_MS, intervalMs: 50 });
  }

  /** Its exit status, once it has ended. */
  async end(timeoutMs = PATIENCE_MS): Promise<number | null> {
    const exit = await this.process.waitFor(timeoutMs);
    if (exit === null) throw new Error(`join did not end within ${timeoutMs} ms:\n${this.screen}`);
    await this.process.stop();
    return exit.code;
  }

  /** Waits for its end, which must be a good one, and answers what stood on its screen. */
  async ok(): Promise<string> {
    const code = await this.end();
    if (code !== 0) throw new Error(`join ended with ${code}:\n${this.screen}`);
    return this.screen;
  }
}

export class NewComputer extends Laptop {
  readonly around: Around;
  /** Every call of setup to Cloudflare and wrangler, by its name, in order. */
  readonly cloudflareCalls: string[] = [];
  private run: JoinRun | null = null;

  constructor(o: LaptopOptions, around: Around) {
    super(o);
    this.around = around;
  }

  /** What setup installed. */
  get lunafold(): string {
    return join(this.home, ".lunafold", "bin", program("lunafold"));
  }

  protected override get program(): string {
    return this.lunafold;
  }

  override async cli(...args: string[]): Promise<{ code: number | null; stdout: string; stderr: string }> {
    return runOnce(this.lunafold, args, this.env(), "", this.home);
  }

  get configPath(): string {
    return join(this.home, ".lunafold", "config.json");
  }

  /** `npx lunafold join <args>` in a terminal of this computer. */
  join(...args: string[]): JoinRun {
    return this.setup("join", ...args);
  }

  /** `npx lunafold uninstall <args>`: Lunafold is taken away from this computer. */
  leave(...args: string[]): JoinRun {
    return this.setup("uninstall", ...args);
  }

  /** `npx lunafold <args>` there: `join`, or `uninstall`, to whose question it says yes. */
  protected setup(...args: string[]): JoinRun {
    const { router, logFile, setupFrom = REPO_ROOT } = this.around;
    const release = setupFrom === REPO_ROOT ? packedRelease(harnessEnv().stateDir) : null;
    const process_ = new ManagedProcess("join", {
      command: process.execPath,
      args: ["--experimental-transform-types", "--disable-warning=ExperimentalWarning", join(setupFrom, "e2e", "src", "join-program.ts"), ...args],
      env: {
        ...this.env(),
        SHELL: "/bin/zsh",
        NODE_EXTRA_CA_CERTS: this.o.caFile,
        LUNAFOLD_E2E_JOIN: JSON.stringify({ npm: `${this.o.dir}-npm`, lunafold: this.o.binaries.lunafold, routerUrl: this.o.routerUrl, origin: router.origin, hostname: this.o.deviceName, ...(release !== null && { release: { root: release.root, archive: release.archive } }) }),
      },
      cwd: this.home,
      logFile,
      answer: (what, given) => this.outside(what, given),
    });
    this.run = new JoinRun(process_);
    return this.run;
  }

  /** The end of the test: a join that still waits ends too. */
  override async stop(): Promise<void> {
    await this.run?.process.stop({ graceMs: 5_000 });
    await super.stop();
  }

  private async outside(what: string, args: unknown[]): Promise<unknown> {
    if (!what.startsWith("daemon.")) this.cloudflareCalls.push(what);
    const { router, workspace, madeOn } = this.around;
    switch (what) {
      case "daemon.running":
        return this.daemon?.running === true;
      case "daemon.start":
        return this.launch();
      case "daemon.stop":
        return super.stop();
      case "wrangler.login":
        return { end: "signed_in" };
      case "wrangler.whoami":
        return { loggedIn: true, email: "owner@example.com", accounts: [{ id: "acc", name: "E2E" }] };
      case "wrangler.authToken":
        return "token-of-the-cloudflare-stand-in";
      case "wrangler.logout":
        return null;
      case "wrangler.putSecrets": {
        const { workerName, secrets } = args[0] as { workerName: string; secrets: Record<string, string> };
        if (workerName !== "lunafold") throw new Error(`there is no Worker ${workerName}`);
        for (const [name, value] of Object.entries(secrets)) await router.putSecret(name, value);
        return null;
      }
      case "cloudflare.reached":
        return null;
      case "cloudflare.listWorkers":
        return [{ name: "blog", createdAt: Date.now() }, { name: "lunafold", createdAt: Date.now() }];
      case "cloudflare.workerSettings":
        return { vars: args[1] === "lunafold" ? { LUNAFOLD_ORIGIN: router.origin, LUNAFOLD_WORKSPACE: workspace, LUNAFOLD_MADE_ON: madeOn } : {}, bindings: [] };
      default:
        throw new Error(`the stand-in for Cloudflare does not know ${what}`);
    }
  }

  /** As launchd or systemd starts it: the program that setup installed, with the config that setup wrote. */
  override launch(): void {
    if (this.daemon?.running === true) return;
    const config = JSON.parse(readFileSync(this.configPath, "utf8")) as { routerUrl: string; spaces: { path: string }[] };
    this.spacePath = config.spaces[0]?.path ?? "";
    // A hub at Cloudflare has no port, and this one does.
    // A delete of Claude's setup goes out after two passes, not after five minutes, as on the first laptop.
    if (config.routerUrl === this.around.router.origin) writeFileSync(this.configPath, `${JSON.stringify({ ...config, routerUrl: this.o.routerUrl, overrides: { configDeleteWaitMs: 4000 } }, null, 2)}\n`);
    super.launch();
  }

  /** The device that this computer is, as its config says; null before it is one. */
  get deviceId(): string | null {
    return existsSync(this.configPath) ? (JSON.parse(readFileSync(this.configPath, "utf8")) as { deviceId: string }).deviceId : null;
  }
}
