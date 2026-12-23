import { beforeEach, describe, expect, it } from "vitest";
import { SETS_UP } from "../../src/constants.ts";
import type { Ctx } from "../../src/context.ts";
import { AGENT_PROFILES } from "../../src/contract.ts";
import { SetupError } from "../../src/errors.ts";
import type { SystemInfo } from "../../src/io/types.ts";
import { launchd } from "../../src/io/tools.ts";
import { buildPlist } from "../../src/lib/launchd-plist.ts";
import { START_LINE } from "../../src/lib/shell-path.ts";
import { buildUnit } from "../../src/lib/systemd-unit.ts";
import { platformOf } from "../../src/platform/index.ts";
import { keychain, launchAgent, making } from "../../src/steps/laptop.ts";
import { checkPlatform } from "../../src/steps/preflight.ts";
import { runUninstall } from "../../src/steps/uninstall.ts";
import type { Ran } from "../helpers/fake-exec.ts";
import { FOLDER, HOME, World } from "../helpers/world.ts";

const BIN = `${HOME}/.lunafold/bin/lunafold`;
const UNIT = `${HOME}/.config/systemd/user/lunafold.service`;
const LINK = `${HOME}/.config/systemd/user/default.target.wants/lunafold.service`;
const BASHRC = `${HOME}/.bashrc`;
const PROBE = "systemctl --user show-environment";
const RESET = "systemctl --user reset-failed lunafold.service";
const OWN_PATH = `${HOME}/.local/bin:/usr/local/bin:/usr/bin:/bin`;
const PATH = `${HOME}/.lunafold/bin:${OWN_PATH}`;

/** What systemd and the program do on a Linux computer, as far as setup can see it. */
class Computer {
  w = new World();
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
  sys: Partial<SystemInfo> = { platform: "linux", osRelease: "6.8.0-45-generic", arch: "amd64" };

  constructor() {
    this.w.env.SHELL = "/bin/bash";
    this.w.env.PATH = `${HOME}/dev/app/node_modules/.bin:${OWN_PATH}`;
    this.w.fs.writeSync(BIN, "the program", 0o755);
    this.w.onExec = (r) => this.answer(r);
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
      default:
        throw new Error(`the test knows no ${command}`);
    }
  }

  async ctx(args: string[] = []): Promise<Ctx> {
    const ctx = await this.w.ctx(args);
    ctx.io = { ...ctx.io, sys: { ...ctx.io.sys, ...this.sys } };
    return ctx;
  }

  /** What ran since the last call. */
  ran(): string[] {
    return this.w.exec.ran.splice(0).map(({ cmd, args }) => [cmd === BIN ? "lunafold" : cmd, ...args].join(" "));
  }
  /** What was said since the last call. */
  said(): string[] {
    return this.w.out.splice(0);
  }

  /** The step of `init` that starts Lunafold in the background. */
  async background({ binaryChanged = false, args = [] as string[] } = {}): Promise<Ctx> {
    const ctx = await this.ctx(args);
    await launchAgent(ctx, { binaryChanged });
    return ctx;
  }
  async uninstall(args: string[] = []): Promise<void> {
    const ctx = await this.ctx();
    ctx.opts = { ...ctx.opts, command: "uninstall", purge: args.includes("--purge") };
    this.w.prompt.on(/^Remove /, true);
    await runUninstall(ctx);
  }
}

let pc: Computer;
beforeEach(() => {
  pc = new Computer();
  const before = SETS_UP.length;
  SETS_UP.push("linux");
  return () => void SETS_UP.splice(before);
});

describe("which computers may be set up", () => {
  const refuse = async (sys: Partial<SystemInfo>, anyRelease = false) => {
    pc.sys = sys;
    const ctx = await pc.ctx();
    try {
      checkPlatform(ctx, { anyRelease });
      return null;
    } catch (e) {
      return e as SetupError;
    }
  };

  it("a Linux computer not yet: the one constant that holds the systems decides it", async () => {
    SETS_UP.pop();
    expect(SETS_UP).toEqual(["darwin"]);
    const said = "`npx lunafold init` sets up a Mac laptop.";
    expect(await refuse({ platform: "linux", arch: "amd64" })).toMatchObject({ code: "unsupported_platform", message: said });
    expect(await refuse({ platform: "win32", arch: "amd64" })).toMatchObject({ code: "unsupported_platform", message: said });
    expect(await refuse({})).toBeNull();
    SETS_UP.push("linux");
    expect(await refuse({ platform: "linux", arch: "amd64" })).toBeNull();
    expect(await refuse({ platform: "linux", arch: "arm64" })).toBeNull();
    expect(await refuse({ platform: "win32", arch: "amd64" })).toMatchObject({ code: "unsupported_platform" });
  });

  it("no Mac older than macOS 13, but for the uninstall", async () => {
    expect(await refuse({ osRelease: "21.6.0" })).toMatchObject({
      message: "Lunafold needs macOS 13 (Ventura) or later; this Mac runs an older macOS (Darwin 21.6.0).",
      hint: "Update macOS (Software Update), then run setup again.",
    });
    expect(await refuse({ osRelease: "21.6.0" }, true)).toBeNull();
    expect(await refuse({ osRelease: "22.0.0" })).toBeNull();
  });

  it("no processor without a program", async () => {
    expect(await refuse({ platform: "linux", arch: "arm" })).not.toBeNull();
  });
});

describe("what this computer is", () => {
  const line = async (sys: Partial<SystemInfo>) => {
    pc.sys = sys;
    const { io } = await pc.ctx();
    return platformOf(io).line(io);
  };

  it("a Mac: its macOS and its processor", async () => {
    pc.w.onExec = () => ({ stdout: "26.1" });
    expect(await line({ arch: "arm64" })).toBe("This Mac: macOS 26.1, Apple silicon");
    expect(pc.w.exec.ran).toEqual([{ cmd: "/usr/bin/sw_vers", args: ["-productVersion"], opts: { reads: true } }]);
    pc.w.onExec = () => ({ stdout: "15.7" });
    expect(await line({ arch: "amd64" })).toBe("This Mac: macOS 15.7, Intel");
    pc.w.onExec = () => ({ code: 127 });
    expect(await line({ arch: "amd64" })).toBe("This Mac: macOS, Intel");
  });

  it.each([
    ['PRETTY_NAME="Ubuntu 24.04.3 LTS"\nNAME="Ubuntu"\nVERSION_ID="24.04"\n', "amd64", "This computer: Ubuntu 24.04, x86-64"],
    ["NAME=Fedora Linux\nVERSION_ID=43\n", "arm64", "This computer: Fedora Linux 43, arm64"],
    ["NAME='Arch Linux'\nBUILD_ID=rolling\n", "amd64", "This computer: Arch Linux, x86-64"],
    [null, "amd64", "This computer: Linux, x86-64"],
  ])("Linux: %j", async (release, arch, expected) => {
    if (release !== null) pc.w.fs.writeSync("/etc/os-release", release);
    expect(await line({ platform: "linux", arch })).toBe(expected);
  });

  it("each takes its own archive of a release", () => {
    const mac = platformOf({ sys: { platform: "darwin" } });
    const linux = platformOf({ sys: { platform: "linux" } });
    expect([mac.archive("1.2.3", "arm64"), linux.archive("1.2.3", "amd64"), linux.archive("1.2.3", "arm64")]).toEqual([
      "lunafold-1.2.3-darwin-arm64.tar.gz",
      "lunafold-1.2.3-linux-amd64.tar.gz",
      "lunafold-1.2.3-linux-arm64.tar.gz",
    ]);
  });

  it("the key goes to the program, which knows its place", async () => {
    const ctx = await pc.ctx();
    ctx.session.laptopToken = "lfd_test_not_real";
    await keychain(ctx);
    expect(pc.w.keychain.get("device-token")).toBe("lfd_test_not_real");
    expect(pc.said()).toEqual(["ok This computer's key is in ~/.lunafold."]);
    expect([...ctx.made ?? []]).toEqual(["token"]);
  });
});

describe("what a step notes while it makes something", () => {
  it("stands before the call, and goes when nothing was made", async () => {
    const ctx = await pc.ctx();
    const noted = () => [...(ctx.made ?? [])];
    let during: string[] = [];
    const work = (answer: () => unknown) => () => {
      during = noted();
      return Promise.resolve().then(answer);
    };
    const fail = () => {
      throw new Error("no room");
    };
    await expect(making(ctx, "config", work(fail))).rejects.toThrow("no room");
    expect([during, noted()]).toEqual([["config"], []]);
    expect(await making(ctx, "config", work(() => false))).toBe(false);
    expect([during, noted()]).toEqual([["config"], []]);
    await making(ctx, "config", work(() => undefined));
    expect(noted()).toEqual(["config"]);
    // It is there from before: a call that fails takes nothing away.
    await expect(making(ctx, "config", work(fail))).rejects.toThrow("no room");
    expect(noted()).toEqual(["config"]);
  });
});

describe("a Mac", () => {
  const PLIST = `${HOME}/Library/LaunchAgents/com.github.hazemdawahi.lunafold.plist`;

  it("starts and restarts the agent with launchctl alone, with a PATH that holds nothing of the linked folder", async () => {
    const w = new World();
    let loaded = false;
    w.onExec = ({ args }) => {
      if (args[0] === "print") return { code: loaded ? 0 : 113 };
      loaded = args[0] === "bootstrap";
      return {};
    };
    const calls = () => w.exec.ran.splice(0).map(({ cmd, args }) => [cmd, args[0]].join(" "));
    w.env.PATH = `${FOLDER}/node_modules/.bin:${FOLDER}/tools:/opt/homebrew/bin:/usr/bin`;
    w.env.CLAUDE_CONFIG_DIR = "/data/claude";
    const agent = async (binaryChanged = false) => {
      const ctx = await w.ctx();
      ctx.io = { ...ctx.io, launchd: launchd(ctx.io.exec, 501, ctx.io.clock) };
      ctx.state.folder = { path: FOLDER, name: "notes", caseInsensitive: true };
      await launchAgent(ctx, { binaryChanged });
    };
    const [print, bootout, bootstrap] = ["print", "bootout", "bootstrap"].map((verb) => `/bin/launchctl ${verb}`);
    await agent();
    expect(calls()).toEqual([print, print, bootstrap]);
    const path = `${HOME}/.lunafold/bin:/opt/homebrew/bin:/usr/bin`;
    const env = { CLAUDE_CONFIG_DIR: "/data/claude" };
    expect(w.fs.text(PLIST)).toBe(buildPlist({ binary: BIN, logsDir: `${HOME}/.lunafold/logs`, home: HOME, path, env }));
    expect(w.out).toEqual(["ok Lunafold runs in the background, and starts when you log in."]);
    await agent();
    expect(calls()).toEqual([print]);
    expect(w.out.at(-1)).toBe("Lunafold runs in the background.");
    await agent(true);
    expect(calls()).toEqual([print, print, bootout, bootstrap]);
  });
});

describe("Linux with a systemd user manager", () => {
  it("writes the unit, enables it and waits until Lunafold answers; a second run changes nothing", async () => {
    const { made } = await pc.background();
    expect(pc.ran()).toEqual([
      PROBE,
      "systemctl --user daemon-reload",
      "systemctl --user is-active lunafold.service",
      "systemctl --user is-active lunafold.service",
      "lunafold daemon stop",
      RESET,
      "systemctl --user enable --now lunafold.service",
      "lunafold daemon start",
    ]);
    expect(pc.w.fs.text(UNIT)).toBe(buildUnit({ path: PATH, env: {} }));
    expect(pc.w.fs.files.get(UNIT)?.mode).toBe(0o644);
    expect(pc.runs).toBe(true);
    expect(pc.said()).toEqual(["ok Lunafold runs in the background, and starts when you log in."]);
    expect([...(made ?? [])]).toEqual(["background"]);
    expect(pc.w.fs.files.has(BASHRC)).toBe(false);

    pc.w.fs.writes = [];
    await pc.background();
    expect(pc.ran()).toEqual([PROBE, "systemctl --user is-active lunafold.service"]);
    expect(pc.w.fs.writes).toEqual([]);
    expect(pc.said()).toEqual(["Lunafold runs in the background."]);
  });

  it("asks within 5 s whether one answers, and a dry run asks it too", async () => {
    await pc.background();
    expect(pc.w.exec.ran[0]).toEqual({ cmd: "systemctl", args: ["--user", "show-environment"], opts: { reads: true, timeoutMs: 5_000 } });
    pc = new Computer();
    await pc.background({ args: ["--dry-run"] });
    expect(pc.ran()).toEqual([PROBE, "systemctl --user is-active lunafold.service", "systemctl --user is-active lunafold.service"]);
    expect(pc.w.fs.writes).toEqual([]);
    expect(pc.said().join("\n")).toContain("[dry run] would run `systemctl --user enable --now lunafold.service`");
  });

  it.each([
    ["the program", async () => void (await pc.background({ binaryChanged: true })), []],
    [
      "the token",
      async () => {
        const ctx = await pc.ctx();
        delete ctx.state.done.launchd;
        await launchAgent(ctx, { binaryChanged: false });
      },
      [],
    ],
    [
      "the unit",
      async () => {
        pc.w.env.PATH = `/opt/node/bin:${OWN_PATH}`;
        await pc.background();
      },
      ["systemctl --user daemon-reload"],
    ],
  ])("restarts it when %s changed", async (_what, again, before) => {
    await pc.background();
    pc.ran();
    await again();
    expect(pc.ran()).toEqual([
      PROBE,
      ...before,
      "systemctl --user is-active lunafold.service",
      "systemctl --user is-active lunafold.service",
      RESET,
      "systemctl --user enable --now lunafold.service",
      "systemctl --user restart lunafold.service",
      "lunafold daemon start",
    ]);
  });

  it("starts one that its owner stopped", async () => {
    await pc.background();
    pc.active = pc.runs = false;
    pc.ran();
    await pc.background();
    expect(pc.runs).toBe(true);
    expect(pc.ran()).not.toContain("systemctl --user restart lunafold.service");
  });

  it("systemd starts it also after five starts within two minutes, not setup beside systemd", async () => {
    pc.limit = true;
    await pc.background();
    expect(pc.active).toBe(true);
  });

  it("says what systemd said when it refuses, and where to look", async () => {
    pc.failures.set("systemctl --user enable --now lunafold.service", 1);
    const failed = await pc.background().catch((e: SetupError) => e);
    expect(failed).toMatchObject({
      code: "service_failed",
      message: "Lunafold does not run in the background.",
      why: "`systemctl --user enable --now lunafold.service` ended with status 1. start request repeated too quickly",
      hint: "see `systemctl --user status lunafold.service`, then run the same command again.",
    });
    // The unit is there: the next run goes on from it.
    await pc.background();
    expect(pc.runs).toBe(true);
  });

  it("the unit lies where systemd looks: in $XDG_CONFIG_HOME when that is a full path", async () => {
    pc.w.env.XDG_CONFIG_HOME = "/data/config";
    await pc.background();
    expect(pc.w.fs.files.has("/data/config/systemd/user/lunafold.service")).toBe(true);
    pc = new Computer();
    pc.w.env.XDG_CONFIG_HOME = "relative";
    await pc.background();
    expect(pc.w.fs.files.has(UNIT)).toBe(true);
  });

  it("finds the user's own manager after `su`, which leaves out where it listens", async () => {
    pc.manager = (env) => env?.XDG_RUNTIME_DIR === "/run/user/501";
    pc.w.fs.mkdirSync("/run/user/501", 0o700);
    await pc.background();
    const calls = pc.w.exec.ran.filter(({ cmd }) => cmd === "systemctl").slice(1);
    expect(calls.length).toBeGreaterThan(3);
    for (const { opts } of calls) expect(opts.env).toMatchObject({ XDG_RUNTIME_DIR: "/run/user/501", PATH: pc.w.env.PATH });
    expect(pc.runs).toBe(true);
    expect(pc.w.fs.files.has(BASHRC)).toBe(false);
  });

  it.each([
    [{ osRelease: "6.6.87.2-microsoft-standard-WSL2" }, {}],
    [{ osRelease: "6.6.87-custom" }, { WSL_DISTRO_NAME: "Ubuntu" }],
  ])("in WSL 2 no Windows program is in its PATH: %j %j", async (sys, env) => {
    Object.assign(pc.sys, sys);
    Object.assign(pc.w.env, env);
    pc.w.env.PATH = `${OWN_PATH}:/mnt/c/Program Files/nodejs:/mnt/c/Windows`;
    await pc.background();
    expect(pc.w.fs.text(UNIT)).toBe(buildUnit({ path: PATH, env: {} }));
  });

  it("elsewhere /mnt is a disk like any other", async () => {
    pc.w.env.PATH = `${OWN_PATH}:/mnt/tools/bin`;
    await pc.background();
    expect(pc.w.fs.text(UNIT)).toContain(`Environment="PATH=${PATH}:/mnt/tools/bin"\n`);
  });

  it("hands on where the owner moved the folder of an agent, for each agent that Lunafold shows", async () => {
    const moved = AGENT_PROFILES.flatMap(({ shown, home: { dirEnv } }) => (dirEnv === undefined ? [] : [{ shown, dirEnv }]));
    for (const { dirEnv } of moved) pc.w.env[dirEnv] = `/data/${dirEnv}`;
    await pc.background();
    const kept = pc.w.fs.text(UNIT)?.split("\n").filter((line) => line.includes("=/data/"));
    expect(kept).toEqual(moved.filter((m) => m.shown).map(({ dirEnv }) => `Environment="${dirEnv}=/data/${dirEnv}"`));
    expect(kept).toContain('Environment="CLAUDE_CONFIG_DIR=/data/CLAUDE_CONFIG_DIR"');
  });

  it("says once, to whoever comes over SSH, how it stays when they log out", async () => {
    pc.w.env.SSH_CONNECTION = "10.0.0.2 50000 10.0.0.9 22";
    await pc.background();
    expect(pc.said()).toEqual([
      "Lunafold stops when you log out of this computer. To keep it running:",
      "    loginctl enable-linger",
      "ok Lunafold runs in the background, and starts when you log in.",
    ]);
    pc.w.screen.check();
    await pc.background({ binaryChanged: true });
    expect(pc.said()).toEqual(["ok Lunafold runs in the background, and starts when you log in."]);

    for (const linger of ["Linger=yes", ""]) {
      pc = new Computer();
      pc.w.env.SSH_CONNECTION = "10.0.0.2 50000 10.0.0.9 22";
      pc.linger = linger;
      await pc.background();
      expect(pc.said()).toEqual(["ok Lunafold runs in the background, and starts when you log in."]);
    }
  });
});

describe("Linux without a systemd user manager", () => {
  beforeEach(() => {
    pc.manager = () => false;
  });
  const started = `ok Lunafold runs in the background.`;
  const newLine = (file: string) => `${file} has one new line: it starts Lunafold when you open a terminal.`;

  it("adds one marked line to the profile and starts Lunafold now; a second run changes nothing", async () => {
    pc.w.fs.writeSync(BASHRC, "alias ll='ls -l'\n", 0o600);
    Object.assign(pc.w.env, { npm_config_cache: "/x", npm_lifecycle_event: "npx", INIT_CWD: "/x", NODE: "/x", LANG: "de_DE.UTF-8" });
    const { made } = await pc.background();
    const start = pc.w.exec.ran.find(({ args }) => args.join(" ") === "daemon start");
    expect(pc.ran()).toEqual([PROBE, "lunafold status --json", "lunafold daemon stop", "lunafold daemon start", "lunafold status --json"]);
    expect(pc.w.fs.text(BASHRC)).toBe(`alias ll='ls -l'\n${START_LINE}\n`);
    expect(pc.w.fs.files.get(BASHRC)?.mode).toBe(0o600);
    expect(pc.w.state().startLine).toEqual({ profile: BASHRC, created: false });
    expect(pc.said()).toEqual([newLine("~/.bashrc"), started]);
    expect([...(made ?? [])]).toEqual(["background"]);
    expect(pc.w.fs.files.has(UNIT)).toBe(false);
    // As a terminal starts it: a clean PATH, and nothing that npx set.
    expect(start?.opts.env).toMatchObject({ PATH, LANG: "de_DE.UTF-8", SHELL: "/bin/bash" });
    expect(Object.keys(start?.opts.env ?? {}).filter((name) => /^npm_|^INIT_CWD$|^NODE$/.test(name))).toEqual([]);

    pc.w.fs.writes = [];
    await pc.background();
    expect(pc.ran()).toEqual([PROBE, "lunafold status --json"]);
    expect(pc.w.fs.writes).toEqual([]);
    expect(pc.said()).toEqual(["Lunafold runs in the background."]);
  });

  it("zsh reads $ZDOTDIR/.zshrc, and a new file is marked as setup's own", async () => {
    Object.assign(pc.w.env, { SHELL: "/usr/bin/zsh", ZDOTDIR: `${HOME}/.config/zsh` });
    pc.w.fs.mkdirSync(`${HOME}/.config/zsh`);
    await pc.background();
    pc.w.screen.check();
    expect(pc.w.fs.text(`${HOME}/.config/zsh/.zshrc`)).toBe(`${START_LINE}\n`);
    expect(pc.w.state().startLine).toEqual({ profile: `${HOME}/.config/zsh/.zshrc`, created: true });
    expect(pc.said()).toEqual([newLine("~/.config/zsh/.zshrc"), started]);
  });

  it.each([
    ["another shell", () => void (pc.w.env.SHELL = "/usr/bin/fish"), [], "your shell's startup file"],
    ["--no-modify-path", () => undefined, ["--no-modify-path"], "~/.bashrc"],
    ["a profile that cannot be written", () => pc.w.fs.writeSync(BASHRC, "# mine\n", 0o444), [], "~/.bashrc"],
  ])("%s: prints the line and changes no file", async (_name, prepare, args, file) => {
    prepare();
    const before = pc.w.fs.text(BASHRC);
    await pc.background({ args });
    expect(pc.w.fs.text(BASHRC)).toBe(before);
    expect(pc.said().filter((l) => !l.startsWith("! "))).toEqual([
      `To start Lunafold when you open a terminal, add this line to ${file}:`,
      `    ${START_LINE}`,
      started,
    ]);
    expect(pc.runs).toBe(true);
    expect(pc.w.state().startLine).toBeUndefined();
  });

  it("a line that its owner commented out stays so, and nothing is said", async () => {
    pc.w.fs.writeSync(BASHRC, `# ${START_LINE}\n`);
    await pc.background();
    expect(pc.w.fs.text(BASHRC)).toBe(`# ${START_LINE}\n`);
    expect(pc.said()).toEqual([started]);
  });

  it("tries again while the one that stopped still holds its lock, and gives up after five", async () => {
    pc.lockHeld = 2;
    await pc.background();
    expect(pc.ran().filter((c) => c === "lunafold daemon start")).toHaveLength(3);
    expect(pc.runs).toBe(true);

    pc = new Computer();
    pc.manager = () => false;
    pc.lockHeld = 9;
    await expect(pc.background()).rejects.toMatchObject({
      code: "service_failed",
      message: "Lunafold does not run in the background.",
      hint: "see ~/.lunafold/logs, then run the same command again.",
    });
    expect(pc.ran().filter((c) => c === "lunafold daemon start")).toHaveLength(5);
  });

  it("the line goes once a user manager answers: the unit starts it then", async () => {
    pc.w.fs.writeSync(BASHRC, "# mine\n");
    await pc.background();
    pc.manager = () => true;
    pc.said();
    await pc.background();
    expect(pc.w.fs.text(BASHRC)).toBe("# mine\n");
    expect(pc.w.state().startLine).toBeUndefined();
    expect(pc.w.fs.files.has(UNIT)).toBe(true);
    expect(pc.said()).toEqual([
      "ok Removed the start line setup added to ~/.bashrc.",
      "ok Lunafold runs in the background, and starts when you log in.",
    ]);
  });
});

describe("starting and stopping it by itself", () => {
  const service = async () => {
    const ctx = await pc.ctx();
    return platformOf(ctx.io).service(ctx);
  };

  it.each([
    [
      "with a user manager",
      true,
      [RESET, "systemctl --user enable --now lunafold.service"],
      ["systemctl --user stop lunafold.service", "lunafold daemon stop"],
    ],
    ["without one", false, ["lunafold daemon start"], ["lunafold daemon stop"]],
  ])("on Linux %s", async (_name, manager, start, stop) => {
    pc.manager = () => manager;
    const it = await service();
    expect(await it.startsAtLogin()).toBe(manager);
    pc.ran();
    await it.start();
    expect([pc.ran(), await it.running()]).toEqual([start, true]);
    pc.ran();
    await it.stop();
    expect([pc.ran(), await it.running()]).toEqual([stop, false]);
  });

  it("on a Mac: a start leaves one that runs alone", async () => {
    pc.sys = {};
    const it = await service();
    await it.install(PATH);
    await it.start();
    await it.start();
    expect([pc.w.launchdBootstraps, await it.running()]).toEqual([1, true]);
    await it.stop();
    expect(await it.running()).toBe(false);
  });
});

describe("uninstall on Linux", () => {
  /** Every file and what is in it. */
  const files = () => Object.fromEntries([...pc.w.fs.files].map(([path, f]) => [path, `${f.mode} ${pc.w.fs.text(path)}`]));

  it.each([
    ["with a user manager", true, [PROBE, "systemctl --user disable --now lunafold.service", "systemctl --user daemon-reload", "lunafold daemon stop"]],
    ["without one", false, [PROBE, "lunafold daemon stop"]],
  ])("%s: takes away what setup made and nothing else", async (_name, manager, calls) => {
    pc.manager = () => manager;
    pc.w.fs.files.delete(BIN);
    pc.w.fs.writeSync(BASHRC, "alias ll='ls -l'\n", 0o600);
    pc.w.fs.writeSync(`${HOME}/.config/systemd/user/other.service`, "[Service]\n");
    const before = files();
    pc.w.fs.writeSync(BIN, "the program", 0o755);
    await pc.background();
    expect(files()).not.toEqual(before);
    pc.ran();
    await pc.uninstall(["--purge"]);
    expect(pc.ran()).toEqual(calls);
    expect(files()).toEqual(before);
    expect(pc.runs).toBe(false);
    expect(pc.w.hooksUninstalled).toBe(1);
  });

  it("takes the unit also when no user manager answers now", async () => {
    await pc.background();
    pc.manager = () => false;
    pc.ran();
    await pc.uninstall();
    expect(pc.ran()).toEqual([PROBE, "lunafold daemon stop"]);
    expect([pc.w.fs.files.has(UNIT), pc.w.fs.files.has(LINK), pc.runs]).toEqual([false, false, false]);
  });

  it("removes nothing of the program while Lunafold still runs", async () => {
    await pc.background();
    pc.failures.set("lunafold daemon stop", 1);
    await expect(pc.uninstall()).rejects.toMatchObject({ code: "service_failed", message: "Lunafold still runs in the background." });
    expect(pc.w.fs.files.has(BIN)).toBe(true);
    await pc.uninstall();
    expect(pc.w.fs.files.has(BIN)).toBe(false);
  });

  it("says where the key stays, and how it goes", async () => {
    await pc.background();
    pc.said();
    await pc.uninstall();
    const said = pc.said();
    expect(said[0]).toBe("== Remove Lunafold from this computer");
    expect(said).toContain("ok Stopped Lunafold in the background, and removed what starts it.");
    expect(said.at(-1)).toBe(
      "This computer's key stays in ~/.lunafold/secrets. `npx lunafold uninstall --purge` removes it with the rest of ~/.lunafold.",
    );
    expect(said.join("\n")).not.toMatch(/Keychain|launchd|this Mac/);
    await pc.uninstall(["--purge"]);
    expect(pc.said().at(-1)).toBe("ok Removed ~/.lunafold.");
  });

  it("a computer that is a server too keeps the server's files", async () => {
    await pc.background();
    for (const name of ["compose.yaml", "machine.env", "config.json", "secrets/device-token"]) pc.w.fs.writeSync(`${HOME}/.lunafold/${name}`, name);
    await pc.uninstall(["--purge"]);
    expect([...pc.w.fs.files.keys()].filter((f) => f.startsWith(`${HOME}/.lunafold/`)).sort()).toEqual([
      `${HOME}/.lunafold/compose.yaml`,
      `${HOME}/.lunafold/machine.env`,
    ]);
    expect(pc.said().at(-1)).toBe("ok Removed ~/.lunafold, all but compose.yaml and machine.env: the server on this computer needs them.");
  });

  it("a computer that only joined says that the hub stays", async () => {
    const ctx = await pc.background();
    Object.assign(ctx.state, { joined: true, router: { workerName: "lunafold-ab12cd", host: "h", customDomain: false }, bucket: { name: "b" } });
    pc.w.fs.writeSync(ctx.paths.state, JSON.stringify(ctx.state));
    pc.said();
    await pc.uninstall();
    const said = pc.said().join("\n");
    expect(said).toContain("Your hub stays, with everything in it: this computer only joined it.");
    expect(said).not.toMatch(/wrangler|R2/);
  });
});

describe("the record after an uninstall", () => {
  it("holds nothing that is gone, and makes no file where there was none", async () => {
    const ctx = await pc.background();
    Object.assign(ctx.state, { binary: { version: "1", sha256: "a", source: "release", installedAt: 1 }, pathLine: { profile: BASHRC, created: false } });
    Object.assign(ctx.state.done, { hooks: 1, keychain: 2, config: 3 });
    pc.w.fs.writeSync(ctx.paths.state, JSON.stringify(ctx.state));
    await pc.uninstall();
    expect(pc.w.state()).toEqual({ version: 1, setupVersion: "1.2.3", done: { keychain: 2, config: 3 } });

    pc = new Computer();
    await pc.uninstall();
    expect([...pc.w.fs.files.keys()].filter((f) => f.startsWith(`${HOME}/`))).toEqual([]);
  });
});

describe("the watch limit of Linux", () => {
  const LIMIT = "/proc/sys/fs/inotify/max_user_watches";
  const watches = async (folders: number, limit: string | null, sys: Partial<SystemInfo> = {}) => {
    Object.assign(pc.sys, sys);
    if (limit !== null) pc.w.fs.writeSync(LIMIT, `${limit}\n`);
    const { io } = await pc.ctx();
    await platformOf(io).watches(io, `${HOME}/dev`, folders);
    return pc.said();
  };

  it("names the one command when the folder has more folders than this computer may watch, and asks for no root", async () => {
    expect(await watches(61_240, "8192")).toEqual([
      "! This computer watches 8,192 folders at most, and ~/dev has 61,240. Changes in the others show up late.",
      "Fix: run this once, it asks for your password:",
      "    echo fs.inotify.max_user_watches=524288 | sudo tee /etc/sysctl.d/60-lunafold.conf && sudo sysctl --system",
    ]);
    expect(pc.ran()).toEqual([]);
    expect(pc.w.screen.shown(80).filter(Boolean)).toEqual([
      "  ! This computer watches 8,192 folders at most, and ~/dev has",
      "    61,240. Changes in the others show up late.",
      "    Fix: run this once, it asks for your password:",
    ]);
    pc.w.screen.check();
  });

  it("the number it names is enough", async () => {
    expect((await watches(600_000, "524288")).at(-1)).toContain("max_user_watches=1048576 ");
  });

  it.each([
    [8_192, "8192"],
    [61_240, "524288"],
    [61_240, null],
    [61_240, "unknown"],
  ])("%i folders with a limit of %s: nothing to say", async (folders, limit) => {
    expect(await watches(folders, limit)).toEqual([]);
  });

  it("a Mac has no such limit", async () => {
    expect(await watches(61_240, "8192", { platform: "darwin" })).toEqual([]);
  });
});
