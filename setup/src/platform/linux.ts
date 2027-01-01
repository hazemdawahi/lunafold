// Linux: the systemd user manager runs the background program; where none answers, a line in the shell's profile starts
// it when a terminal opens (D-187). A file that only the owner can read holds this computer's key (D-189).
import { dirname, isAbsolute, join } from "node:path";
import { SYSTEMD_UNIT } from "../constants.ts";
import { type Ctx, persist } from "../context.ts";
import { DEFAULTS } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { childEnv } from "../io/exec.ts";
import { overSsh } from "../io/tools.ts";
import type { ExecOptions, ExecResult, Io, Service, SystemInfo } from "../io/types.ts";
import { agentDirs } from "../lib/launchd-plist.ts";
import { archiveName } from "../lib/release.ts";
import { backoffMs } from "../lib/retry.ts";
import { openTempDir, TEMP_PREFIXES } from "../lib/temp.ts";
import {
  readProfile,
  START_LINE,
  START_MARKER,
  takeLineOut,
  terminalProfile,
  terminalProfiles,
  tilde,
  withLine,
  writeProfile,
} from "../lib/shell-path.ts";
import { buildUnit } from "../lib/systemd-unit.ts";
import { lastUsefulLine } from "../ui/look.ts";
import type { Platform } from "./index.ts";

type Env = Record<string, string>;
/** The systemd user manager that answers; `env` where a call must say how to reach it. */
type Manager = { env?: Env };

const unitFile = ({ env, home }: SystemInfo): string => {
  const config = env.XDG_CONFIG_HOME ?? "";
  return join(isAbsolute(config) ? config : join(home, ".config"), "systemd", "user", SYSTEMD_UNIT);
};

/** WSL 2; a kernel that its owner built has another name. */
const inWindows = ({ env, osRelease }: SystemInfo): boolean => /microsoft/i.test(osRelease) || (env.WSL_DISTRO_NAME ?? "") !== "";

/** `more`: where the person reads more. */
const notRunning = (command: string, r: ExecResult, more: string): SetupError =>
  new SetupError("service_failed", "Lunafold does not run in the background.", `see ${more}, then run the same command again.`, {
    why: `\`${command}\` ended with status ${r.code}. ${lastUsefulLine(`${r.stdout}\n${r.stderr}`) ?? ""}`.trim(),
  });
/** What the program writes down. One that could not read its settings has only got to the file of what it printed. */
const logs = ({ io, paths }: Ctx): string => tilde(io.sys.home, paths.logsDir);
const SYSTEMD_SAYS = `\`systemctl --user status ${SYSTEMD_UNIT}\``;

const systemctl = (io: Io, manager: Manager, args: string[], opts: ExecOptions = {}): Promise<ExecResult> =>
  io.exec.run("systemctl", ["--user", ...args], { ...manager, ...opts });

/** null where none answers: no systemd, a container, WSL without it. */
async function userManager(io: Io): Promise<Manager | null> {
  const answers = async (m: Manager) => (await systemctl(io, m, ["show-environment"], { reads: true, timeoutMs: DEFAULTS.setupUserManagerMs })).code === 0;
  if (await answers({})) return {};
  // `su` and `sudo -iu` leave out where the user's own manager listens, or name another user's place.
  const place = `/run/user/${io.sys.uid}`;
  if (io.sys.env.XDG_RUNTIME_DIR === place || (await io.fs.stat(place))?.isDirectory !== true) return null;
  const own = { env: { ...childEnv(io.sys.env), XDG_RUNTIME_DIR: place } };
  return (await answers(own)) ? own : null;
}

/** The user manager ends with the user's last session, unless they "linger": over SSH, setup's own may be the last. */
async function tellLinger(io: Io, manager: Manager): Promise<void> {
  if (!overSsh(io.sys.env)) return;
  const { stdout } = await io.exec.run("loginctl", ["show-user", String(io.sys.uid), "--property=Linger"], { ...manager, reads: true, timeoutMs: DEFAULTS.setupUserManagerMs });
  if (stdout.trim() !== "Linger=no") return;
  io.out.info("Lunafold stops when you log out of this computer. To keep it running: `loginctl enable-linger`");
}

/** Stops the program, whoever started it. No error when none runs or when the program itself is gone. */
export async function quit(ctx: Ctx): Promise<void> {
  const r = await ctx.io.exec.run(ctx.paths.bin, ["daemon", "stop"]);
  if (r.code === 0 || r.code === 127) return;
  throw new SetupError("service_failed", "Lunafold still runs in the background.", `see ${logs(ctx)}, then run the same command again.`);
}

/** Starts it when it does not answer, through the unit where there is one, and comes back when it does. */
async function start(ctx: Ctx, manager: Manager, more: string): Promise<void> {
  const r = await ctx.io.exec.run(ctx.paths.bin, ["daemon", "start"], manager);
  if (r.code !== 0) throw notRunning("lunafold daemon start", r, more);
}

/** True when there was one. */
async function takeStartLineOut(ctx: Ctx): Promise<boolean> {
  const { io, state } = ctx;
  const files = terminalProfiles(io.sys.home, io.sys.env);
  const took = await takeLineOut(io, { marker: START_MARKER, name: "start line", files, made: state.startLine });
  if (state.startLine !== undefined) {
    delete state.startLine;
    await persist(ctx);
  }
  return took;
}

/** Whatever is there: the unit of a run that found a user manager also when none answers now, and the line. */
async function remove(ctx: Ctx, manager: Manager | null): Promise<void> {
  const { io } = ctx;
  const unit = unitFile(io.sys);
  if ((await io.fs.lstat(unit)) !== null) {
    if (manager !== null) await systemctl(io, manager, ["disable", "--now", SYSTEMD_UNIT]);
    await io.fs.remove(unit);
    // `disable` took this link; without a user manager nobody did.
    await io.fs.remove(join(dirname(unit), "default.target.wants", SYSTEMD_UNIT));
    if (manager !== null) await systemctl(io, manager, ["daemon-reload"]);
  }
  // First what starts it: a terminal that opens now would do so.
  await takeStartLineOut(ctx);
  await quit(ctx);
}

function bySystemd(ctx: Ctx, manager: Manager): Service {
  const { fs, sys } = ctx.io;
  const unit = unitFile(sys);
  const ask = (args: string[], opts?: ExecOptions) => systemctl(ctx.io, manager, args, opts);
  const running = async () => (await ask(["is-active", SYSTEMD_UNIT], { reads: true })).code === 0;
  async function must(...args: string[]): Promise<void> {
    const r = await ask(args);
    if (r.code !== 0) throw notRunning(`systemctl --user ${args.join(" ")}`, r, SYSTEMD_SAYS);
  }
  async function enable(): Promise<void> {
    // After five starts within two minutes systemd starts it no more until this, and `enable --now` ends with 0 all the same.
    await ask(["reset-failed", SYSTEMD_UNIT]);
    await must("enable", "--now", SYSTEMD_UNIT);
  }
  return {
    async install(path) {
      const kept = inWindows(sys) ? path.split(":").filter((dir) => !dir.startsWith("/mnt/")).join(":") : path;
      const text = buildUnit({ path: kept, env: agentDirs(sys.env) });
      // From a run that found no user manager: it would start again what its owner stopped.
      const line = await takeStartLineOut(ctx);
      const before = await fs.readText(unit);
      if (before === text) return line;
      await fs.mkdir(dirname(unit));
      await fs.writeFileAtomic(unit, text, 0o644);
      await must("daemon-reload");
      return true;
    },
    start: enable,
    async restart() {
      const runs = await running();
      // One that runs without systemd holds the lock, and the unit's would end at once.
      if (!runs) await quit(ctx);
      await enable();
      if (runs) await must("restart", SYSTEMD_UNIT);
      // systemd does not wait until the program answers, and has given up when the lock was held a moment longer.
      await start(ctx, manager, SYSTEMD_SAYS);
    },
    async stop() {
      await ask(["stop", SYSTEMD_UNIT]);
      await quit(ctx);
    },
    remove: () => remove(ctx, manager),
    running,
    startsAtLogin: async () => true,
  };
}

/** Where no user manager answers: which line starts it, or the line to add where setup wrote none. */
async function tellStartLine({ io, state }: Ctx): Promise<void> {
  const { env, home } = io.sys;
  const file = state.startLine?.profile ?? terminalProfile(home, env);
  const shown = file === null ? "your shell's startup file" : tilde(home, file);
  if (state.startLine !== undefined) return io.out.info(`Lunafold starts here when you open a terminal, through its line in ${shown}.`);
  const text = file === null ? null : await readProfile(io.fs, file).catch(() => null);
  if (text?.includes(START_MARKER) === true) return;
  io.out.info(`To start Lunafold when you open a terminal, add this line to ${shown}:`);
  io.out.block(`    ${START_LINE}`);
}

function byTerminal(ctx: Ctx): Service {
  const { io, opts, paths, state } = ctx;
  const { env: owner, home } = io.sys;
  // As a terminal starts it: npx's own settings stay out of every session that it runs.
  const env = Object.fromEntries(Object.entries(childEnv(owner)).filter(([name]) => !/^(npm_|INIT_CWD$|NODE$)/i.test(name)));
  const running = async () => (await io.exec.run(paths.bin, ["status", "--json"], { reads: true })).code === 0;
  return {
    async install(path) {
      env.PATH = path;
      const file = terminalProfile(home, owner);
      const shown = file === null ? "your shell's startup file" : tilde(home, file);
      try {
        const text = file === null ? null : await readProfile(io.fs, file);
        // Commented out, it is its owner's choice.
        if (text?.includes(START_MARKER) === true) return false;
        if (file !== null && opts.modifyPath && state.noModifyPath !== true) {
          await writeProfile(io.fs, file, withLine(text, START_LINE));
          state.startLine = { profile: file, created: text === null };
          await persist(ctx);
          return true;
        }
      } catch (e) {
        io.out.warn(`${shown} could not be changed: ${(e as Error).message}`);
      }
      return false;
    },
    start: () => start(ctx, { env }, logs(ctx)),
    async restart() {
      await quit(ctx);
      for (let n = 1; ; n++) {
        await start(ctx, { env }, logs(ctx));
        if (ctx.dryRun || (await running())) return;
        // The one that stopped held its lock a moment longer, and `daemon start` took it for one that runs.
        if (n === 5) throw new SetupError("service_failed", "Lunafold does not run in the background.", `see ${logs(ctx)}, then run the same command again.`);
        await io.clock.sleep(backoffMs(n));
      }
    },
    stop: () => quit(ctx),
    remove: () => remove(ctx, null),
    running,
    startsAtLogin: async () => false,
  };
}

export const linux: Platform = {
  os: "linux",
  thisComputer: "this computer",
  tokenPlace: "~/.lunafold",

  async line(io) {
    const text = (await io.fs.readText("/etc/os-release").catch(() => null)) ?? "";
    // NAME="Ubuntu", with or without its quotes; a rolling system has no VERSION_ID.
    const field = (name: string) => new RegExp(`^${name}=["']?(.*?)["']?$`, "m").exec(text)?.[1] ?? "";
    const system = `${field("NAME") || "Linux"} ${field("VERSION_ID")}`.trim();
    return `This computer: ${system}, ${io.sys.arch === "arm64" ? "arm64" : "x86-64"}`;
  },

  // Its browser and its projects can lie on the Windows side, which nobody has tried.
  setsUp: (sys) =>
    inWindows(sys)
      ? { what: "Lunafold does not set up Linux inside Windows.", fix: "move your projects to a folder on this PC's own drive, such as C:\\Users\\you\\dev. Then run the same command in PowerShell, with `npx.cmd` in place of `npx`." }
      : null,

  archive: (version, arch) => archiveName(version, "linux", arch),
  programs: ["lunafold"],

  display: (env) => [env.DISPLAY, env.WAYLAND_DISPLAY].some((d) => (d ?? "") !== ""),
  open: async (exec, link) => (await exec.run("xdg-open", [link], { letGoAfterMs: DEFAULTS.setupLinkOpenerMs })).code === 0,
  // A page that only its owner can read sends the browser on. It lies in the home folder, not in a hidden one or in /tmp:
  // a browser from a snap reads neither. It goes at the end of the run, since a browser can take long to start.
  async openSecret({ exec, fs, home }, link) {
    const page = join(await openTempDir(fs, home, TEMP_PREFIXES.page), "lunafold.html");
    const to = link.replace(/[&"<>]/g, (c) => `&#${c.charCodeAt(0)};`);
    await fs.writeFileAtomic(page, `<!doctype html><meta charset="utf-8"><title>Lunafold</title><meta http-equiv="refresh" content="0; url=${to}">\n`, 0o600);
    return this.open(exec, page);
  },

  startsIt: (sys) => unitFile(sys),

  async service(ctx) {
    const manager = await userManager(ctx.io);
    return manager === null ? byTerminal(ctx) : bySystemd(ctx, manager);
  },

  async lastWords(ctx) {
    const manager = await userManager(ctx.io);
    return manager === null ? tellStartLine(ctx) : tellLinger(ctx.io, manager);
  },

  keyStays: (purged, agents) =>
    purged
      ? []
      : [
          agents
            ? "This computer's key stays in ~/.lunafold/secrets, with any that you gave an agent. `npx lunafold uninstall --purge` removes them with the rest of ~/.lunafold."
            : "This computer's key stays in ~/.lunafold/secrets. `npx lunafold uninstall --purge` removes it with the rest of ~/.lunafold.",
        ],

  async watches(io, folder, folders, how = "has") {
    const limit = Number.parseInt((await io.fs.readText("/proc/sys/fs/inotify/max_user_watches").catch(() => null)) ?? "", 10);
    if (!(folders > limit)) return;
    const n = (count: number) => count.toLocaleString("en-US");
    const it = tilde(io.sys.home, folder);
    io.out.warn(
      how === "has"
        ? `This computer watches ${n(limit)} folders at most, and ${it} has ${n(folders)}. Changes in the others show up late.`
        : `This computer watches ${n(limit)} folders at most, and ${it} gets ${n(folders)} files. If they lie in more folders than that, some changes show up late.`,
    );
    io.out.info("Fix: run this once, it asks for your password:");
    const needs = how === "gets" ? DEFAULTS.setupInotifyWatches : Math.max(DEFAULTS.setupInotifyWatches, 2 ** Math.ceil(Math.log2(folders + 1)));
    io.out.block(`    echo fs.inotify.max_user_watches=${needs} | sudo tee /etc/sysctl.d/60-lunafold.conf && sudo sysctl --system`);
  },
};
