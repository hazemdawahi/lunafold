// A Linux computer for the fake world: what systemd and the installed program do, as far as setup can see it.
import type { Ctx } from "../../src/context.ts";
import type { SystemInfo } from "../../src/io/types.ts";
import { platformOf } from "../../src/platform/index.ts";
import { launchAgent } from "../../src/steps/laptop.ts";
import { runUninstall } from "../../src/steps/uninstall.ts";
import type { Ran } from "./fake-exec.ts";
import { HOME, World } from "./world.ts";

export const BIN = `${HOME}/.lunafold/bin/lunafold`;
export const UNIT = `${HOME}/.config/systemd/user/lunafold.service`;
export const LINK = `${HOME}/.config/systemd/user/default.target.wants/lunafold.service`;
export const BASHRC = `${HOME}/.bashrc`;
export const PROBE = "systemctl --user show-environment";
export const RESET = "systemctl --user reset-failed lunafold.service";
export const OWN_PATH = `${HOME}/.local/bin:/usr/local/bin:/usr/bin:/bin`;
export const PATH = `${HOME}/.lunafold/bin:${OWN_PATH}`;

export class LinuxPc {
  /** The environments in which the systemd user manager answers. */
  manager: (env: Ran["opts"]["env"]) => boolean = () => true;
  active = false;
  /** Lunafold answers on its socket. */
  runs = false;
  /** Five starts within two minutes: systemd starts it no more until `reset-failed`. */
  limit = false;
  /** So many times `daemon start` finds the lock of the one that just ended, and starts nothing. */
  lockHeld = 0;
  linger = "Linger=no";
  /** Command → how often it fails before it works. */
  failures = new Map<string, number>();

  get sys(): Partial<SystemInfo> {
    return this.w.sys;
  }
  set sys(sys: Partial<SystemInfo>) {
    this.w.sys = sys;
  }

  constructor(readonly w = new World()) {
    this.sys = { platform: "linux", osRelease: "6.8.0-45-generic", arch: "amd64" };
    this.w.env.SHELL = "/bin/bash";
    this.w.env.PATH = `${HOME}/dev/app/node_modules/.bin:${OWN_PATH}`;
    this.w.fs.writeSync(BIN, "the program", 0o755);
    this.w.onExec = (r) => this.answer(r);
    this.w.online = () => this.runs;
  }

  private answer({ cmd, args, opts }: Ran) {
    const command = [cmd === BIN ? "lunafold" : cmd, ...args].join(" ");
    const left = this.failures.get(command) ?? 0;
    if (left > 0) {
      this.failures.set(command, left - 1);
      return { code: 1, stderr: `Job for lunafold.service failed.\nstart request repeated too quickly` };
    }
    const user = cmd === "systemctl" && !this.manager(opts.env);
    if (user) return { code: 1, stderr: "Failed to connect to bus: No medium found" };
    const start = () => {
      this.active = this.runs = true;
      return {};
    };
    switch (command) {
      case PROBE:
      case "systemctl --user daemon-reload":
        return {};
      case RESET:
        this.limit = false;
        return {};
      case "systemctl --user is-active lunafold.service":
        return { code: this.active ? 0 : 3 };
      case "systemctl --user enable --now lunafold.service":
        this.w.fs.writeSync(LINK, "");
        // It ends with 0 all the same (systemd 255).
        return this.limit ? { stderr: "Job for lunafold.service failed." } : start();
      case "systemctl --user restart lunafold.service":
        return start();
      case "systemctl --user stop lunafold.service":
        this.active = this.runs = false;
        return {};
      case "systemctl --user disable --now lunafold.service":
        this.w.fs.files.delete(LINK);
        this.active = this.runs = false;
        return {};
      case "lunafold daemon start":
        if (this.lockHeld > 0) this.lockHeld--;
        else this.runs = true;
        return {};
      case "lunafold daemon stop":
        this.active = this.runs = false;
        return {};
      case "lunafold status --json":
        return { code: this.runs ? 0 : 1 };
      case `loginctl show-user 501 --property=Linger`:
        return { stdout: `${this.linger}\n` };
      case `chmod go-rwx ${HOME}/.lunafold/secrets/device-token`:
        return {};
      default:
        throw new Error(`the test knows no ${command}`);
    }
  }

  ctx(args: string[] = []): Promise<Ctx> {
    return this.w.ctx(args);
  }

  /** What ran since the last call. */
  ran(): string[] {
    return this.w.exec.ran.splice(0).map(({ cmd, args }) => [cmd === BIN ? "lunafold" : cmd, ...args].join(" "));
  }
  /** What was said since the last call. */
  said(): string[] {
    return this.w.out.splice(0);
  }
  /** What only `--verbose` shows, since the last call. */
  passed(): string[] {
    return this.w.screen.programs.splice(0).map(({ text }) => text);
  }

  /** The step of `init` that starts Lunafold in the background. */
  async background({ binaryChanged = false, args = [] as string[] } = {}): Promise<Ctx> {
    const ctx = await this.ctx(args);
    await launchAgent(ctx, { binaryChanged });
    return ctx;
  }
  /** What `init` says of it under its last lines. */
  async lastWords(args: string[] = []): Promise<string[]> {
    const ctx = await this.ctx(args);
    this.said();
    await platformOf(ctx.io).lastWords(ctx);
    return this.said();
  }
  async uninstall(args: string[] = []): Promise<void> {
    const ctx = await this.ctx();
    ctx.opts = { ...ctx.opts, command: "uninstall", purge: args.includes("--purge") };
    this.w.prompt.on(/^Remove /, true);
    await runUninstall(ctx);
  }
}
