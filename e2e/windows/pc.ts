// A PC that joins (windows/day.test.ts). On Windows it is this machine itself, with the real home folder and registry of
// the user who runs the test: Windows starts the background program from a task, and that gets the user's own variables
// and nothing else. So the test's variables stand in the registry while it runs, and it runs only on a machine that is
// thrown away. On a Mac or on Linux it is one more computer in a folder of the run, which proves the day itself.
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { existsSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { cp } from "node:fs/promises";
import { homedir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { stripVTControlCharacters } from "node:util";
import { expect } from "vitest";
import { buildUnixProxy } from "../src/binaries.ts";
import { runOnce } from "../src/instances.ts";
import { type JoinRun, NewComputer } from "../src/new-computer.ts";
import { program, WINDOWS } from "../src/paths.ts";
import { LAPTOP_NAME, type Stack } from "../src/stack.ts";
import { writeStubPrograms } from "../src/stubs.ts";
import { waitFor } from "../src/wait.ts";

const USER_ENV = "HKCU\\Environment";
/** What a user has of his own there; the test's program gets the same from `env()`. */
const OWN = /^(HOME|USERPROFILE|APPDATA|LOCALAPPDATA|TEMP|TMP|TMPDIR|PATH|PATHEXT|ComSpec|windir|System.*|Program.*|CLAUDE_CODE_TMPDIR)$/i;

const VERSION_KEY = "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion";
/** What starts at sign-in, and what Windows notes when the person switches that off or on in Settings. */
export const RUN_KEY = `${VERSION_KEY}\\Run`;
export const CHOSEN_KEY = `${VERSION_KEY}\\Explorer\\StartupApproved\\Run`;

const system = (name: string): string => join(process.env.SystemRoot ?? "C:\\Windows", "System32", name);
/** What a program of Windows itself says. */
export const windowsSays = (name: string, ...args: string[]): string =>
  execFileSync(system(name), args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], windowsHide: true });
const reg = (...args: string[]): string => windowsSays("reg.exe", ...args);

/** A value of the registry with its kind; null: there is none. */
export function regValue(key: string, name: string): { kind: string; data: string } | null {
  try {
    const found = /^ {4}.+? {4}(REG_\w+)(?: {4}(.*))?$/m.exec(reg("query", key, "/v", name).replaceAll("\r", ""));
    return found === null ? null : { kind: found[1]!, data: found[2] ?? "" };
  } catch {
    return null;
  }
}

/** A terminal with a program in it, 120 columns wide. */
export class TerminalWindow {
  private readonly child: ChildProcess;
  private text = "";
  private seen = 0;
  readonly end: Promise<number | null>;

  constructor(proxy: string, argv: string[], env: Record<string, string>, cwd: string) {
    this.child = spawn(proxy, ["terminal", ...argv], { env, cwd, stdio: ["pipe", "pipe", "pipe"], windowsHide: true });
    for (const out of [this.child.stdout!, this.child.stderr!]) out.on("data", (d: Buffer) => (this.text += d.toString("utf8")));
    this.end = new Promise((resolve) => {
      this.child.on("error", (err) => { this.text += String(err); resolve(null); });
      this.child.on("close", resolve);
    });
  }

  type(keys: string): void {
    this.child.stdin!.write(keys);
  }

  /** Waits for `what` behind the last text that was waited for. */
  shows(what: RegExp, timeoutMs = 60_000): Promise<RegExpExecArray> {
    return waitFor(`the terminal shows ${what}`, (seen) => {
      const text = stripVTControlCharacters(this.text);
      seen.value = text.slice(-1500);
      const found = what.exec(text.slice(this.seen));
      if (found === null) return undefined;
      this.seen += found.index + found[0].length;
      return found;
    }, { timeoutMs, intervalMs: 50 });
  }

  /** The window is closed. */
  close(): void {
    this.child.stdin?.end();
  }
}

export class Pc extends NewComputer {
  private proxy = "";
  private readonly windows: TerminalWindow[] = [];
  /** The person's own values, while the test's stand in their place. */
  private before: Map<string, { kind: string; data: string } | null> | null = null;

  static async add(s: Stack, name: string): Promise<Pc> {
    const first = s.laptop;
    if (first === null) throw new Error("the stack has no computer that made the hub");
    if (WINDOWS && process.env.GITHUB_ACTIONS !== "true" && process.env.LUNAFOLD_TEST_THROWAWAY !== "1") {
      throw new Error("the day of a PC changes this user's registry and home folder: it runs only on a machine that is thrown away");
    }
    if (WINDOWS && existsSync(join(homedir(), ".lunafold"))) throw new Error("this PC has a Lunafold already");
    const dir = join(s.runDir, "pc");
    const pc = new Pc(
      { ...first.o, dir, logFile: join(s.logsDir, "daemon-pc.log"), stubs: writeStubPrograms(join(dir, "bin")), deviceName: name, folder: null, ...(WINDOWS && { home: homedir() }) },
      { router: s.router, workspace: s.space.name, madeOn: LAPTOP_NAME, logFile: join(s.logsDir, "join-pc.log") },
    );
    pc.proxy = first.o.binaries.unixProxy ?? (await buildUnixProxy(join(dir, "bin")));
    s.moreLaptops.push(pc);
    pc.giveVariables();
    return pc;
  }

  /** What its registry says of the person's folders for programs. */
  get userPath(): string | undefined {
    return regValue(USER_ENV, "Path")?.data;
  }

  private giveVariables(): void {
    if (!WINDOWS) return;
    const path = regValue(USER_ENV, "Path");
    this.before = new Map([["Path", path]]);
    const give = (name: string, kind: string, data: string): void => void reg("add", USER_ENV, "/v", name, "/t", kind, "/d", data, "/f");
    for (const [name, value] of Object.entries(this.env())) {
      if (OWN.test(name)) continue;
      this.before.set(name, regValue(USER_ENV, name));
      give(name, "REG_SZ", value);
    }
    give("Path", path?.kind ?? "REG_EXPAND_SZ", [this.o.stubs.binDir, ...(path === null || path.data === "" ? [] : [path.data])].join(delimiter));
  }

  private takeVariables(): void {
    for (const [name, value] of this.before ?? []) {
      if (value !== null) reg("add", USER_ENV, "/v", name, "/t", value.kind, "/d", value.data, "/f");
      else if (regValue(USER_ENV, name) !== null) reg("delete", USER_ENV, "/v", name, "/f");
    }
    this.before = null;
  }

  /** It joins with the line that the page shows, the phone lets it in, and its workspace is in `folder` of its home. */
  async joins(s: Stack, folder: string): Promise<void> {
    const line = await s.phone.addComputer();
    // With the port, which a hub at Cloudflare has not.
    const run = this.join(`${new URL(s.router.url).host}/${line.code}`);
    const number = await run.number();
    const asks = await waitFor("the phone shows the PC that asks", async () => (await s.phone.joins()).find((j) => j.state === "asks"), { timeoutMs: 30_000 });
    expect([asks.name, asks.os]).toEqual([this.o.deviceName, WINDOWS ? "windows" : process.platform]);
    await s.phone.letIn(asks.requestId, number);
    const said = await run.ok();
    expect(said).toContain(`This computer is ${this.o.deviceName} in Demo`);
    this.spacePath = join(this.home, folder);
    // The shells of Windows know no `~`, so a PC is told the whole path.
    expect(said).toContain(`Your folder is ${WINDOWS ? this.spacePath : `~/${folder}`}.`);
    await this.waitConnected();
    // Windows starts it from the task when somebody is signed in, else the program starts itself (D-869).
    expect(this.running().length, "its background program runs").toBeGreaterThan(0);
  }

  /** Windows starts nothing of Lunafold any more, and finds its programs in no folder. */
  nothingStarts(): void {
    if (!WINDOWS) return;
    expect(this.userPath?.toLowerCase()).not.toContain("\\.lunafold\\bin");
    expect([RUN_KEY, CHOSEN_KEY].map((key) => regValue(key, "Lunafold"))).toEqual([null, null]);
    expect(this.task()).toBeNull();
  }

  /** The name of the task that starts its background program; null: there is none, or this is no PC. */
  task(): string | null {
    return WINDOWS ? (/Lunafold-[\w-]+/.exec(windowsSays("schtasks.exe", "/query", "/fo", "csv", "/nh"))?.[0] ?? null) : null;
  }

  /** `lunafold <args>` in a terminal, in a folder of the workspace. */
  terminal(cwd: string, ...args: string[]): TerminalWindow {
    const w = new TerminalWindow(this.proxy, [this.lunafold, ...args], this.env(), cwd);
    this.windows.push(w);
    return w;
  }

  /** Its background programs that run now, the icon beside the clock too: their numbers. `what`: those with this in their line alone. */
  running(what = / (daemon|tray)\b/): number[] {
    if (!WINDOWS) return this.daemon?.running === true && this.daemon.pid !== undefined ? [this.daemon.pid] : [];
    const ask = "Get-CimInstance Win32_Process -Filter \"Name='lunafold.exe' or Name='lunafoldw.exe'\" | ForEach-Object { \"$($_.ProcessId) $($_.ExecutablePath) $($_.CommandLine)\" }";
    const said = windowsSays("WindowsPowerShell\\v1.0\\powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ask);
    // Not by the whole path: PowerShell answers in the PC's old code page, which has no letter for every user's name.
    return said.split(/\r?\n/).filter((l) => l.toLowerCase().includes("\\.lunafold\\bin\\") && what.test(l)).map((l) => Number(l.split(" ")[0]));
  }

  /** The power goes: nothing of it (`pids`) runs any more, and nothing was told. */
  async cut(pids = this.running()): Promise<void> {
    if (!WINDOWS) {
      this.daemon?.signal("SIGKILL");
      await this.daemon?.wait();
      return;
    }
    // All in one call, since the one that watches starts the other again.
    if (pids.length > 0) await runOnce(system("taskkill.exe"), ["/F", ...pids.flatMap((pid) => ["/PID", String(pid)])], this.env(), "", this.home);
    await waitFor("nothing of the PC runs", (seen) => ((seen.value = this.running()) as number[]).length === 0 ? true : undefined, { timeoutMs: 30_000 });
  }

  /** On Windows as setup starts it: the program asks Windows for its task (D-869). */
  override launch(): void {
    if (WINDOWS) throw new Error("Windows starts it: use start()");
    super.launch();
  }

  override async start(): Promise<void> {
    if (!WINDOWS) return super.start();
    await this.cliOk("daemon", "start");
    await this.waitConnected();
  }

  /** What a person leaves in Windows with time: he switched the start on in Settings, and gave an agent a key. Beside it lies the
   * key of the computer, which a run of the harness keeps in a file. */
  used(): void {
    if (!WINDOWS) return;
    reg("add", CHOSEN_KEY, "/v", "Lunafold", "/t", "REG_BINARY", "/d", "020000000000000000000000", "/f");
    for (const name of ["device-token", "agent-key-acp"]) windowsSays("cmdkey.exe", `/generic:lunafold:${name}`, "/user:lunafold", "/pass:not-a-key");
  }

  /** Lunafold's keys in Windows Credential Manager, by their names. */
  keys(): string[] {
    return WINDOWS ? (windowsSays("cmdkey.exe", "/list").match(/lunafold:\S+/g) ?? []) : [];
  }

  /** Puts another file in the place of each program while they run, as setup does it for an update (setup/src/io/windows.ts, placeProgram). */
  newPrograms(): void {
    for (const name of WINDOWS ? ["lunafoldw", "lunafold"] : ["lunafold"]) {
      const at = join(dirname(this.lunafold), program(name));
      const [fresh, old] = [`${at}.new-${Date.now()}`, `${at}.old-${Date.now()}`];
      // A program of Windows runs with a byte more behind it. One of a Mac does not, since it is signed: there only the file is new.
      writeFileSync(fresh, WINDOWS ? Buffer.concat([readFileSync(at), Buffer.from([0])]) : readFileSync(at), { mode: 0o755 });
      renameSync(at, old);
      renameSync(fresh, at);
      try {
        rmSync(old);
      } catch {
        // It still runs, and stays until the next start (daemon/supervise.go).
      }
    }
  }

  /** `npx lunafold uninstall <args>` on it. */
  uninstall(...args: string[]): Promise<string> {
    return this.uninstalls(...args).ok();
  }

  /** The same, for one that is refused. */
  uninstalls(...args: string[]): JoinRun {
    return this.setup("uninstall", ...args);
  }

  override async stop(): Promise<void> {
    for (const w of this.windows) w.close();
    if (WINDOWS) {
      const logs = join(this.home, ".lunafold", "logs");
      // Not cpSync: that one ends the whole Node.js 22 of Windows when a letter outside ASCII is in the path.
      if (existsSync(logs)) await cp(logs, `${this.o.logFile}s`, { recursive: true });
      await this.cut();
      this.takeVariables();
    }
    await super.stop();
  }
}
