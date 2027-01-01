// A computer that joins (auth.md §4.7): setup's own `npx lunafold join` on a home folder that Lunafold has never seen.
// Setup runs as it is, in a process of its own (join-program.ts), and installs the real program from a release that is
// packed there. What lies outside of the computer it asks the test for, and gets it from here: the Cloudflare account,
// and what starts the background program. No wrangler and no npm ever runs, and launchctl and systemctl only in service/, on a
// machine that is thrown away.
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { Laptop, runOnce, type LaptopOptions } from "./instances.ts";
import type { OwnerList } from "./owner-list.ts";
import { harnessEnv, program, REPO_ROOT } from "./paths.ts";
import { ManagedProcess } from "./proc.ts";
import { packedRelease } from "./release.ts";
import type { RouterInstance } from "./router.ts";
import { asks, type Person } from "./trust.ts";
import { plain, Terminal } from "./terminal.ts";

export interface Around {
  router: RouterInstance;
  /** What the hub's Worker says of itself in the account: the workspace's name, and the computer that made it. */
  workspace: string;
  madeOn: string;
  /** The first computer's linked folder, below its home folder; "" when it lies elsewhere. */
  place: string;
  logFile: string;
  /** The setup of an earlier release (`releaseSource`), in the place of this checkout's. */
  setupFrom?: string;
}

/** Every run packs the release first (join-program.ts): two seconds, or a minute on a computer that has too much to do. */
const PATIENCE_MS = 150_000;

/** The Worker of each hub that setup puts up says its version: one without it is from an older Lunafold, and no computer joins that (trust.md §20). */
const { version: HUB_VERSION } = JSON.parse(readFileSync(join(REPO_ROOT, "setup", "package.json"), "utf8")) as { version: string };

/** One `npx lunafold join` that runs. */
export class JoinRun {
  readonly process: ManagedProcess;
  /** Where the installed program asks the person for the yes (contracts/trust.md §15.3). */
  readonly terminal: Terminal;
  private text = "";

  constructor(process: ManagedProcess, terminal: Terminal) {
    this.process = process;
    this.terminal = terminal;
    terminal.runs = () => process.running;
    process.child.stdout?.on("data", (d: Buffer) => (this.text += d.toString("utf8")));
    process.child.stderr?.on("data", (d: Buffer) => (this.text += d.toString("utf8")));
  }

  /** What stands on its screen so far. */
  get screen(): string {
    return plain(this.text);
  }

  /** The person's part until the six digits stand there: a computer that is on has answered, and this one has a password for its yes. */
  async number(): Promise<string> {
    await this.terminal.choosesPassword(PATIENCE_MS);
    return (await this.terminal.sees(/^ *(\d{3} \d{3})$/m))[1]!;
  }

  /** The answer to "does it show the same number?" here. */
  async says(same: boolean): Promise<void> {
    await this.terminal.sees(/Type a number: /);
    this.terminal.type(same ? "1" : "2");
  }

  /** The yes on `old`, which shows the same number, and the one here. */
  async letInBy(old: Laptop): Promise<void> {
    // Its daemon has answered by itself when it is the only one that is on (§15.3, 2). Else it answers now.
    await this.terminal.sees(/On .+: .*lunafold yes|(?=A new password for your yes)/, PATIENCE_MS);
    await old.yesTo(this.number().then((number) => new RegExp(`Does \\S+ show ${number} too\\?`)), "yes");
    await this.says(true);
  }

  /** As the owner does it: the number while `old` is on, and the recovery code while it is off (§15.3, §16.1). */
  async letIn(old: Laptop, list: OwnerList | null): Promise<void> {
    if (old.daemon?.running === true) return this.letInBy(old);
    if (list === null) throw new Error("this hub has no list of machines, so nobody has its recovery code");
    await this.byCode(list.code);
  }

  /** The recovery code instead: no computer is on, or the person chose it. Who comes along is asked then (trust.md §16.1): all of them are his. */
  async byCode(code: string): Promise<void> {
    const { terminal } = this;
    if ((await terminal.sees(/Use your recovery code: press Enter |Your recovery code \(not shown\): /, PATIENCE_MS))[0].includes("Enter")) {
      terminal.type("");
      await terminal.sees(/Your recovery code \(not shown\): /);
    }
    terminal.type(code);
    const all = (await terminal.sees(/Who comes along\?[\s\S]*?(\d+) +All of these are mine\s+Type a number: |(?=A new password for your yes)/))[1];
    if (all !== undefined) terminal.type(all);
    await terminal.choosesPassword();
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
  /** What the person there does when the program asks him (trust.ts), and all that it asked in the last join. null: he sits at `JoinRun.terminal`. */
  person: Person | null = null;
  asked = "";
  /** Every call of setup to Cloudflare and wrangler, by its name, in order. */
  readonly cloudflareCalls: string[] = [];
  /** The machine's own launchd or systemd runs the background program (service/computer.ts). */
  protected readonly systemStartsIt: boolean = false;
  private run: JoinRun | null = null;

  constructor(o: LaptopOptions, around: Around) {
    super(o);
    this.around = around;
  }

  /** What setup installed. */
  get lunafold(): string {
    return join(this.home, ".lunafold", "bin", program("lunafold"));
  }

  override get program(): string {
    return this.lunafold;
  }

  override async cli(...args: string[]): Promise<{ code: number | null; stdout: string; stderr: string }> {
    return runOnce(this.lunafold, args, this.env(), "", this.home);
  }

  get configPath(): string {
    return join(this.home, ".lunafold", "config.json");
  }

  /** The hub's address as Cloudflare has it: without a port, and setup takes no other. */
  private get address(): string {
    return this.around.router.origin.replace(/:\d+$/, "");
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
    const { logFile, setupFrom = REPO_ROOT } = this.around;
    const release = setupFrom === REPO_ROOT ? packedRelease(harnessEnv().stateDir) : null;
    const terminal = new Terminal(join(this.o.dir, "typed", args[0] ?? ""), this.o.binaries.unixProxy);
    const spec = {
      command: process.execPath,
      args: ["--experimental-transform-types", "--disable-warning=ExperimentalWarning", join(setupFrom, "e2e", "src", "join-program.ts"), ...args],
      env: {
        ...this.env(),
        SHELL: "/bin/zsh",
        NODE_EXTRA_CA_CERTS: this.o.caFile,
        LUNAFOLD_E2E_JOIN: JSON.stringify({ npm: `${this.o.dir}-npm`, lunafold: this.o.binaries.lunafold, routerUrl: this.o.routerUrl, origin: this.address, hubHost: new URL(this.around.router.origin).host, asks: this.person !== null, place: this.around.place, hostname: this.o.deviceName, systemStartsIt: this.systemStartsIt, ...(release !== null && { release: { root: release.root, archive: release.archive } }) }),
      },
      cwd: this.home,
      logFile,
      answer: (what: string, given: unknown[]) => this.outside(what, given),
    };
    this.run = new JoinRun(new ManagedProcess("join", terminal.run(spec)), terminal);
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
      // The installed program asks the person here, and at the hub's real address.
      case "lunafold.trust": {
        const sees = (question: string): void | Promise<void> => {
          this.asked = question;
          return this.person!.sees?.(question);
        };
        const r = await asks(this, ["trust", args[0] as string], { ...this.person!, sees, input: JSON.stringify({ ...(args[1] as object), host: new URL(this.o.routerUrl).host }) });
        this.asked = r.screen + r.errors;
        return JSON.parse(r.answer.trim().split("\n").at(-1)!);
      }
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
        return { vars: args[1] === "lunafold" ? { LUNAFOLD_ORIGIN: this.address, LUNAFOLD_WORKSPACE: workspace, LUNAFOLD_MADE_ON: madeOn, LUNAFOLD_HUB_VERSION: HUB_VERSION } : {}, bindings: [] };
      default:
        throw new Error(`the stand-in for Cloudflare does not know ${what}`);
    }
  }

  /** As launchd or systemd starts it: the program that setup installed, with the config that setup wrote. */
  override launch(): void {
    if (this.daemon?.running === true) return;
    const config = JSON.parse(readFileSync(this.configPath, "utf8")) as { routerUrl: string; spaces: { path: string }[] };
    this.spacePath = config.spaces[0]?.path ?? "";
    // Its line to the hub can go through a proxy of the test, or by another name.
    // A delete of Claude's setup goes out after two passes, not after five minutes, as on the first laptop.
    if (config.routerUrl === this.address) writeFileSync(this.configPath, `${JSON.stringify({ ...config, routerUrl: this.o.routerUrl, overrides: { configDeleteWaitMs: 4000 } }, null, 2)}\n`);
    super.launch();
  }

  /** The device that this computer is, as its config says; null before it is one. */
  get deviceId(): string | null {
    return existsSync(this.configPath) ? (JSON.parse(readFileSync(this.configPath, "utf8")) as { deviceId: string }).deviceId : null;
  }
}
