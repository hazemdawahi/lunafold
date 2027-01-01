// Runs 2, 3 and 4 of docs/integration/real-machines.md: a laptop that sleeps, on macOS, Linux or Windows.
//
//   node e2e/real/sleep.ts --server gpu-box --auto --yes    the laptop sleeps and wakes by itself, 20 times short and 5 times long
//   node e2e/real/sleep.ts --server gpu-box --yes           you close the lid and open it, 5 times short and once long
//   node e2e/real/sleep.ts --server gpu-box --night --yes   one night, in the middle of a reply of a session that Lunafold runs itself
//
// It changes files up to the very moment of the sleep. After each wake it waits until this computer and the server hold the
// same, last versions, with nothing lost, nothing doubled and nothing old. What the server holds says a command there
// (`lunafold run`), as a person would look.
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { createInterface, type Interface } from "node:readline";
import { parseArgs } from "node:util";
import type { DaemonStatus } from "../../contracts/ts/src/index.ts";
import { harnessEnv } from "../src/paths.ts";
import { sleep } from "../src/wait.ts";
import { agreed, areOn, ask, awake, duration, linkedFolder, lunafold, main, needsOwnSessions, ownFolder, patiently, say, stayAwake, Stopped, times, writeResult, type Verdict } from "./lib/common.ts";

const FOLDER = "lunafold-sleep-test";
const SHORT_S = 120;
const LONG_S = 1_800;

/** Shows the checksum and the name of each file where the command stands. macOS has the second one. */
const SUMS = "sha256sum * 2> /dev/null || shasum -a 256 *";

const sumOf = (bytes: string | Buffer): string => createHash("sha256").update(bytes).digest("hex");

/** What differs between the files that should be there and those that are: a missing one, an old one, one too many. */
function differences(want: Map<string, string>, got: Map<string, string>, where: string): string[] {
  const out: string[] = [];
  for (const [name, sum] of want) {
    if (!got.has(name)) out.push(`${name} is missing ${where}`);
    else if (got.get(name) !== sum) out.push(`${name} is not the last version ${where}`);
  }
  for (const name of got.keys()) if (!want.has(name)) out.push(`${name} should not be ${where}`);
  return out;
}

/** The files of the test, with the version that each side has to end with. */
class TestFiles {
  private readonly dir: string;
  private readonly server: string;
  private readonly limitMs: number;
  private readonly want = new Map<string, string>();

  constructor(dir: string, server: string, limitMs: number) {
    this.dir = dir;
    this.server = server;
    this.limitMs = limitMs;
    mkdirSync(dir, { recursive: true });
  }

  private write(name: string, content: string | Buffer): void {
    writeFileSync(join(this.dir, name), content);
    this.want.set(name, sumOf(content));
  }

  /** Runs one line in this folder on the server, and returns what it showed. Twice is as good as once for each line here. */
  private async there(line: string): Promise<string> {
    const { code, out, err } = await lunafold(["run", this.server, "--", line], { cwd: this.dir, timeoutMs: this.limitMs });
    if (code !== 0) throw new Error(`a command on the server failed: ${(err.trim() || out.trim()).replaceAll(/\s+/g, " ")}`);
    return out;
  }

  /** What happens right before a lid closes: a new file, a changed one, a deleted one, now and then a big one. */
  async change(round: number): Promise<void> {
    this.write(`round-${round}.txt`, `new in round ${round}\n`);
    // Something that another machine saves. Before the others: a start sends what is new here, and those have to be new when the lid closes.
    const elsewhere = `saved elsewhere in round ${round}`;
    await patiently(() => this.there(`echo ${elsewhere} > from-elsewhere.txt`));
    this.want.set("from-elsewhere.txt", sumOf(`${elsewhere}\n`));
    this.write("changed.txt", `changed in round ${round}\n`);
    if (round % 5 === 1) this.write("big.bin", randomBytes(8 * 1024 * 1024));
    rmSync(join(this.dir, `gone-${round - 1}.txt`), { force: true });
    this.want.delete(`gone-${round - 1}.txt`);
    this.write(`gone-${round}.txt`, "deleted in the next round\n");
  }

  /** Changes one more file every second, until `during` has ended. */
  async busy<T>(during: Promise<T>): Promise<T> {
    let going = true;
    const loop = (async () => {
      for (let n = 1; going; n++) {
        this.write("last.txt", `change ${n}\n`);
        await sleep(1_000);
      }
    })();
    try {
      return await during;
    } finally {
      going = false;
      await loop;
    }
  }

  /** The files of the folder on this computer: name to checksum. */
  private here(): Map<string, string> {
    const names = existsSync(this.dir) ? readdirSync(this.dir).filter((n) => !n.startsWith(".") && statSync(join(this.dir, n)).isFile()) : [];
    return new Map(names.map((n) => [n, sumOf(readFileSync(join(this.dir, n)))]));
  }

  /** What is wrong now. The server is asked last: its command would send what Lunafold here has to send by itself. */
  private async wrong(): Promise<string[]> {
    const { code, out } = await lunafold(["status", "--json"]);
    const now = code === 0 ? (JSON.parse(out) as DaemonStatus) : null;
    if (now?.router.connected !== true) return ["Lunafold on this computer is not connected to your hub"];
    const here = differences(this.want, this.here(), "on this computer");
    if (here.length > 0) return here;
    if (now.spaces.some((s) => s.pendingUploads > 0)) return ["files on this computer still wait to go to your hub"];
    try {
      const sums = [...(await this.there(SUMS)).matchAll(/^\s*([0-9a-f]{64})\s+(\S+)\s*$/gm)];
      return differences(this.want, new Map(sums.map(([, sum, name]) => [name!, sum!])), "on the server");
    } catch (err) {
      return [(err as Error).message];
    }
  }

  /** Waits until both sides hold the last versions, for as long as this run waits while this computer is awake. */
  async settle(): Promise<{ equalMs: number; wrong: string[] }> {
    const started = Date.now();
    let slept = 0;
    let wrong = await this.wrong();
    while (wrong.length > 0 && Date.now() - started - slept < this.limitMs) {
      slept += await awake(1_000);
      wrong = await this.wrong();
    }
    return { equalMs: Date.now() - started - slept, wrong };
  }
}

/** One helper with root's rights, started once, so that sudo asks for the password once. It reads seconds and sleeps. */
function sleeper(): ChildProcess {
  const mac = 'while read s; do pmset schedule wake "$(date -v+"$s"S "+%m/%d/%y %H:%M:%S")"; pmset sleepnow; done';
  // rtcwake only sets the clock: the sleep itself goes through systemd, as a closed lid does.
  const linux = 'while read s; do rtcwake -m no -s "$s" > /dev/null; systemctl suspend; done';
  if (process.platform !== "darwin" && process.platform !== "linux") throw new Stopped("--auto works on macOS and Linux. On Windows leave it out, and close the lid yourself");
  say("This needs your password once, to set the laptop's alarm and to put it to sleep.");
  try {
    execFileSync("sudo", ["true"], { stdio: "inherit" });
  } catch {
    throw new Stopped("without your password this cannot put the laptop to sleep. Leave out --auto, and close the lid yourself");
  }
  const helper = spawn("sudo", ["sh", "-c", process.platform === "darwin" ? mac : linux], { stdio: ["pipe", "ignore", "inherit"] });
  helper.stdin.on("error", () => undefined); // a helper that ended shows in its exit code
  return helper;
}

async function sleepByItself(helper: ChildProcess, seconds: number): Promise<number> {
  // The look at the clock begins first: a computer that sleeps at once would leave no hole otherwise.
  const looking = awake(500);
  helper.stdin?.write(`${seconds}\n`);
  let slept = await looking;
  for (let i = 0; i < 240 && slept === 0 && helper.exitCode === null; i++) slept = await awake(500);
  if (slept === 0) throw new Stopped("the laptop did not go to sleep. Does another program keep it awake?");
  // A Mac that its own alarm woke can be only half awake: this turns the screen on.
  if (process.platform === "darwin") spawn("caffeinate", ["-u", "-t", "5"], { stdio: "ignore" });
  return slept;
}

async function sleepByHand(keyboard: Interface, seconds: number): Promise<number> {
  let enter = false;
  keyboard.on("line", () => (enter = true));
  say(`  Close the lid now. ${seconds === 0 ? "Open it in the morning" : `Open it again after ${duration(seconds * 1_000)}`}, then press Enter here.`);
  // Until Enter: a closed laptop can wake in the dark for a moment, and sleeps on.
  let slept = 0;
  while (!enter) {
    slept += await awake(500);
    if (enter && slept === 0) {
      say("  This computer did not sleep. Close the lid for longer. If it never sleeps, look at its settings for sleep.");
      enter = false;
    }
  }
  keyboard.removeAllListeners("line");
  return slept;
}

async function run(): Promise<Verdict> {
  const { values } = parseArgs({
    options: {
      yes: { type: "boolean", default: false },
      server: { type: "string" },
      auto: { type: "boolean", default: false },
      night: { type: "boolean", default: false },
      short: { type: "string" },
      long: { type: "string" },
      wait: { type: "string", default: "180" },
    },
  });
  const { auto, night, server } = values;
  if (night && auto) throw new Stopped("use --night without --auto: in the evening you close the lid yourself");
  if (night) needsOwnSessions("--night");
  if (server === undefined) throw new Stopped('name your server with --server. "lunafold machines" lists the names');
  const short = Number(values.short ?? (auto ? 20 : 5));
  const long = Number(values.long ?? (auto ? 5 : 1));
  const limitMs = Number(values.wait) * 1_000;
  const sleeps = night ? [0] : [...Array<number>(short).fill(SHORT_S), ...Array<number>(long).fill(LONG_S)];
  const naps = `${times(short)} for ${duration(SHORT_S * 1_000)} and ${times(long)} for ${duration(LONG_S * 1_000)}`;
  const { path, hub } = linkedFolder();
  const plan = `
This tests that a closed lid loses nothing.

  1. It makes the folder ${FOLDER} in your linked folder, and changes files in it, also with small commands on ${server}.
  2. ${night ? "You close the lid in the evening, in the middle of a reply, and open it in the morning." : auto ? `It puts this laptop to sleep and wakes it, ${naps}.` : `You close the lid and open it again when it says so, ${naps}.`}
  3. After each wake it waits until this computer and ${server} hold the same, newest files.

Your linked folder: ${path}
Its hub: ${hub}
The server: ${server}
It takes ${night ? "one night" : `about ${duration((short * (SHORT_S + 60) + long * (LONG_S + 60)) * 1_000)}`}. Unplug other screens, and save your work first.`;
  if (!agreed(plan, values.yes)) return null;

  await areOn([server, "machine"]);
  const dir = ownFolder(path, FOLDER);
  const helper = auto ? sleeper() : null;
  // Only by hand: with --auto the keyboard belongs to sudo.
  const keyboard = auto ? null : createInterface({ input: process.stdin });
  stayAwake();
  const rounds: { sleptMs: number; equalMs: number; wrong: string[] }[] = [];
  let stopped: Error | null = null;
  try {
    const files = new TestFiles(dir, server, limitMs);
    await files.change(0);
    const { wrong: before } = await files.settle();
    if (before.length > 0) throw new Stopped(`the folder does not sync, also without a sleep: ${before.join("; ")}`);
    if (night) say("First start a long reply in your linked folder, for example: \"Count to 500, one number every 10 seconds, and write each into count.txt\".");
    for (const [i, seconds] of sleeps.entries()) {
      say(`Round ${i + 1} of ${sleeps.length}.`);
      await files.change(i + 1);
      const sleptMs = await files.busy(helper === null ? sleepByHand(keyboard!, seconds) : sleepByItself(helper, seconds));
      const { equalMs, wrong } = await files.settle();
      rounds.push({ sleptMs, equalMs, wrong });
      say(`  It slept ${duration(sleptMs)}. ${wrong.length === 0 ? `Both sides had the same files after ${duration(equalMs)}.` : `After ${duration(equalMs)} this is still wrong: ${wrong.join("; ")}`}`);
      if (wrong.length > 0) break;
    }
  } catch (err) {
    // The rounds until then are worth keeping. Before the first one there is nothing to look at.
    if (rounds.length === 0) {
      rmSync(dir, { recursive: true, force: true });
      throw err;
    }
    stopped = err as Error;
  } finally {
    helper?.stdin?.end();
    keyboard?.close();
  }

  const broken = rounds.flatMap((r, i) => r.wrong.slice(0, 3).map((w) => `round ${i + 1}: ${w}`));
  const result = [
    `- It slept ${times(rounds.length)}, ${duration(rounds.reduce((sum, r) => sum + r.sleptMs, 0))} in all, ${auto ? "by itself" : "by hand"}`,
    `- After the slowest wake both sides were the same again in ${duration(Math.max(...rounds.map((r) => r.equalMs)))}`,
    "",
    "| Round | Slept | Same files after |",
    "|---|---|---|",
    ...rounds.map((r, i) => `| ${i + 1} | ${duration(r.sleptMs)} | ${r.wrong.length === 0 ? duration(r.equalMs) : r.wrong.join("; ")} |`),
  ];
  say(`\nThe numbers: ${writeResult(harnessEnv().stateDir, night ? "sleep-night" : "sleep", "A laptop that sleeps", stopped ?? broken, result, [hub, path, server])}`);
  if (stopped !== null) throw stopped;
  if (broken.length === 0 && (await ask(`Remove the folder ${FOLDER}, here and on your other machines?`))) rmSync(dir, { recursive: true });
  return broken;
}

await main(run);
