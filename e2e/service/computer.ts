// A Mac or a Linux computer that joins, whose own launchd or systemd runs Lunafold's background program, as setup installs it
// (config.md §7). It is this machine itself, with the real home folder of the user who runs the test: the unit names that folder,
// and launchd looks for the agents of a user there. So it runs only on a machine that is thrown away. The test's variables go to
// the system's own manager, which gives them to everything that it starts.
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { expect } from "vitest";
import { runOnce } from "../src/instances.ts";
import { LAPTOP_NAME, type Stack } from "../src/stack.ts";
import { writeStubPrograms } from "../src/stubs.ts";
import { waitFor } from "../src/wait.ts";
import { Pc } from "../windows/pc.ts";

export const MAC = process.platform === "darwin";
/** What the user has of his own there, or the unit gives. */
const OWN = /^(HOME|PATH|TMPDIR)$/;
const UID = process.getuid?.() ?? 0;
const [DOMAIN, UNIT] = [`gui/${UID}`, "lunafold.service"];
/** Where a program of the system finds the user's own manager. */
const ENV = { PATH: "/usr/bin:/bin:/usr/sbin:/sbin", HOME: homedir(), XDG_RUNTIME_DIR: `/run/user/${UID}` };
const AGENT = `${DOMAIN}/com.github.hazemdawahi.lunafold`;
const PLIST = join(homedir(), "Library", "LaunchAgents", "com.github.hazemdawahi.lunafold.plist");

/** On a machine that somebody keeps this test would take the place of his own Lunafold. */
export const THROWAWAY = process.env.GITHUB_ACTIONS === "true" || process.env.LUNAFOLD_TEST_THROWAWAY === "1";

export class ServiceComputer extends Pc {
  protected override readonly systemStartsIt = true;

  static override async add(s: Stack, name: string): Promise<ServiceComputer> {
    if (!THROWAWAY) throw new Error("this test installs a service in this user's home folder: it runs only on a machine that is thrown away");
    if (existsSync(join(homedir(), ".lunafold"))) throw new Error("this computer has a Lunafold already");
    const first = s.laptop!;
    const dir = join(s.runDir, "service");
    const c = new ServiceComputer(
      { ...first.o, dir, logFile: join(s.logsDir, "service.log"), stubs: writeStubPrograms(join(dir, "bin")), deviceName: name, folder: null, home: homedir() },
      { router: s.router, workspace: s.space.name, madeOn: LAPTOP_NAME, place: first.o.folder ?? "", logFile: join(s.logsDir, "join-service.log") },
    );
    s.moreLaptops.push(c);
    for (const [variable, value] of c.variables()) await (MAC ? c.system("launchctl", "setenv", variable, value) : c.systemctl("set-environment", `${variable}=${value}`));
    return c;
  }

  private variables(): [string, string][] {
    return Object.entries(this.env()).filter(([variable]) => !OWN.test(variable));
  }

  /** What a program of the system says. Any end but 0 throws. */
  private async system(name: string, ...args: string[]): Promise<string> {
    const r = await runOnce(name, args, ENV, "", this.home, 90_000);
    if (r.code !== 0) throw new Error(`${name} ${args.join(" ")} ended with ${r.code}: ${r.stdout}${r.stderr}`);
    return r.stdout;
  }

  private systemctl = (...args: string[]): Promise<string> => this.system("systemctl", "--user", ...args);

  /** The process that the system runs as Lunafold's background program now, or none. */
  override running(): number[] {
    const [name, ...args] = MAC ? ["launchctl", "print", AGENT] : ["systemctl", "--user", "show", "--property=MainPID", UNIT];
    let said = "";
    try {
      said = execFileSync(name!, args, { env: ENV, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] });
    } catch {
      // launchd knows no such agent: it was stopped.
    }
    return [...said.matchAll(/^\s*(?:pid = |MainPID=)([1-9]\d*)$/gm)].slice(0, 1).map((m) => Number(m[1]));
  }

  /** The system runs another process than `before`, and that one is connected. */
  async again(before?: number): Promise<number> {
    const pid = await waitFor("the system runs another background program", (seen) => {
      const [now] = (seen.value = this.running()) as number[];
      return now !== before ? now : undefined;
    }, { timeoutMs: 60_000 });
    await this.waitConnected();
    expect(this.running(), "it stays").toEqual([pid]);
    return pid;
  }

  /** The system ends it and starts it again, in one go. */
  async systemRestarts(): Promise<void> {
    if (MAC) return void (await this.system("launchctl", "kickstart", "-k", AGENT));
    await this.freshCount();
    await this.systemctl("restart", UNIT);
  }

  async systemStops(): Promise<void> {
    await (MAC ? this.system("launchctl", "bootout", AGENT) : this.systemctl("stop", UNIT));
    await waitFor("the background program is gone", () => (this.running().length === 0 ? true : undefined), { timeoutMs: 60_000 });
  }

  async systemStarts(): Promise<void> {
    if (MAC) {
      // Right after a bootout launchd can still be busy with it, and says "5: Input/output error". Setup asks again too.
      await waitFor("launchd takes it back", async (seen) => {
        try {
          await this.system("launchctl", "bootstrap", DOMAIN, PLIST);
          return true;
        } catch (err) {
          seen.value = String(err);
          return undefined;
        }
      }, { timeoutMs: 30_000, intervalMs: 1_000 });
      return;
    }
    await this.freshCount();
    await this.systemctl("start", UNIT);
  }

  /** After five starts within two minutes systemd starts it no more until this, which setup says too. */
  private freshCount = (): Promise<string> => this.systemctl("reset-failed", UNIT);

  override launch(): void {
    throw new Error("the system starts it");
  }

  override async start(): Promise<void> {
    await this.systemStarts();
    await this.waitConnected();
  }

  /** The end of the test: nothing of the run is left with the system. */
  override async stop(): Promise<void> {
    if (this.running().length > 0) await this.systemStops();
    for (const [variable] of this.variables()) await (MAC ? this.system("launchctl", "unsetenv", variable) : this.systemctl("unset-environment", variable));
    await super.stop();
  }
}
