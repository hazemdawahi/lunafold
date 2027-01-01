// Run 8 of docs/integration/real-machines.md: one hour with a running command, on the machines of one person.
//
//   node e2e/real/hour.ts --server gpu-box --pc "My PC" --second "My PC" --yes
//
// It starts a command on the server and leads through what happens to people while one runs: a closed lid, no network, a slow
// line, another computer that reads and stops, a server without a network, a PC that restarts. It asks before each step, looks
// for itself whether the thing really happened, notes what `lunafold jobs` says, and counts a step that was left out as not
// shown. The one thing it cannot see is which network this computer uses, and on which computer somebody typed a line.
import { execFile, execFileSync, spawn } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { copyFileSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { parseArgs } from "node:util";
import type { JobView } from "../../contracts/ts/src/jobs.ts";
import { harnessEnv } from "../src/paths.ts";
import { sleep } from "../src/wait.ts";
import { agreed, awake, duration, linkedFolder, lunafoldProgram, main, NAME, ownFolder, patiently, say, stayAwake, Stopped, writeResult, type Verdict } from "./lib/common.ts";
import { checkTraining, comesHome, linesOf } from "./training.ts";

/**
 * Each command has a folder of its own right below the linked one: without git that is a project, and the first command keeps
 * the files of its whole project (contracts/jobs.md §13.11), so nothing new for a second one would come in beside it.
 */
const FOLDER = "lunafold-hour-test";
const folderOf = (name: string): string => `${FOLDER}-${name}`;
/** The new file that has to go over the slow line. */
const SLOW_BYTES = 20 * 1024 * 1024;
/** How long the script waits for a person who does something at another machine. */
const PERSON_MS = 30 * 60_000;
/** How long it may take until what is written there is here again. */
const HOME_MS = 180_000;
/** The part of the asked time that a lid was closed, or a network was gone, for the step to count. */
const ENOUGH = 0.8;

interface Machine { name: string; kind: "laptop" | "machine"; state: string; thisComputer: boolean }
interface Job { id: string; dir: string; minutes: number; read: string; runsMs: number }
/** What was seen of a promise. `missed`: the thing itself did not happen, so nothing is known of it. */
interface Seen { broken: string[]; note: string; missed?: boolean }
interface Row { what: string; how: "shown" | "broken" | "not shown"; note: string }

/** What a person was asked to do did not happen: the step shows nothing, and breaks nothing. */
class Missed extends Error {}

/** The lines that a person types. Null once the keyboard is gone. */
class Keyboard {
  private readonly lines: string[] = [];
  private closed = false;
  private readonly input = createInterface({ input: process.stdin });

  constructor() {
    this.input.on("line", (l) => this.lines.push(l));
    this.input.on("close", () => (this.closed = true));
  }

  /** The next line that was typed, undefined when there is none yet. */
  typed(): string | undefined {
    if (this.lines.length === 0 && this.closed) throw new Stopped("nobody can answer: this needs a terminal");
    return this.lines.shift();
  }

  async yes(question: string, no = "to leave it out"): Promise<boolean> {
    this.lines.length = 0;
    say(`${question} Type yes, or press Enter ${no}.`);
    for (;;) {
      const line = this.typed();
      if (line !== undefined) return line.trim().toLowerCase() === "yes";
      await sleep(100);
    }
  }

  close(): void {
    this.input.close();
  }
}

const lunafold = (...args: string[]): Promise<{ code: number; out: string; err: string }> =>
  new Promise((resolve) => execFile(lunafoldProgram(), args, { timeout: 120_000, windowsHide: true }, (err, out, more) => resolve({ code: err === null ? 0 : 1, out, err: more })));

/** What a command of Lunafold prints. After a wake or on a bad line it is asked again for a minute. */
const says = (...args: string[]): Promise<string> =>
  patiently(async () => {
    const { code, out, err } = await lunafold(...args);
    if (code !== 0) throw new Error(`lunafold ${args[0]}: ${err.trim()}`);
    return out;
  });

const machines = async (): Promise<Machine[]> => (JSON.parse(await says("machines", "--json")) as { machines: Machine[] }).machines;
const jobs = async (): Promise<JobView[]> => (JSON.parse(await says("jobs", "--json")) as { jobs: JobView[] }).jobs;

/** Looks every few seconds until `look` finds something, for at most `ms` in which this computer is awake. */
async function until<T>(ms: number, look: () => Promise<T | undefined> | T | undefined): Promise<T | undefined> {
  for (let left = ms; ; left -= 2_000) {
    const found = await look();
    if (found !== undefined || left <= 0) return found;
    await awake(2_000);
  }
}

/** The last time that stands in the log at home, in seconds since 1970. */
const lastLine = (dir: string): number => Number(linesOf(join(dir, "log.txt")).at(-1)?.split(" ")[0] ?? 0);
/** When the command reached its end, by the same log. 0: not yet. */
const endedAt = (dir: string): number => (linesOf(join(dir, "log.txt")).at(-1)?.split(" ")[1] === "end" ? lastLine(dir) : 0);
/** What is wrong with a command that was not meant to reach its end. */
const wrongUntilThen = (job: Job): string[] => checkTraining(job.dir, job.minutes).broken.filter((b) => !b.startsWith("the training stopped after"));

/** The time of the last step in what `lunafold jobs read` printed into a file. PowerShell writes that in UTF-16. */
export function timeRead(file: Buffer): number {
  const text = file[0] === 0xff && file[1] === 0xfe ? file.toString("utf16le") : file.toString("utf8");
  return Number([...text.matchAll(/^(\d{10}) (?:\d+|end) \d+\s*$/gm)].at(-1)?.[1] ?? 0);
}

async function run(): Promise<Verdict> {
  const { values } = parseArgs({
    options: {
      yes: { type: "boolean", default: false },
      server: { type: "string" },
      pc: { type: "string" },
      second: { type: "string" },
      minutes: { type: "string", default: "60" },
      // For a computer with macOS or Linux in the PC's place.
      "pc-shell": { type: "string", default: "powershell" },
      // How many seconds a minute lasts, to try this script.
      pace: { type: "string", default: "60" },
    },
  });
  const { server, pc, second } = values;
  const minutes = Number(values.minutes);
  const minute = Number(values.pace) * 1_000;
  if (!Number.isInteger(minutes) || minutes < 1 || !(minute > 0)) throw new Stopped("--minutes needs a whole number");
  if (server === undefined) throw new Stopped('name your server with --server. "lunafold machines" lists the names. --pc names a Windows PC, and --second another computer');
  const { path, hub } = linkedFolder();
  const time = (n: number): string => duration(n * minute);
  const plan = `
This tests that a command goes on, whatever happens around it. It takes about ${duration((minutes + 15) * minute)}, and you stay near.

  1. It makes folders named ${FOLDER}-... in your linked folder, and starts a pretended training on ${server}.
  2. While that runs, it leads you through eight steps and asks before each one: the lid, the network, the server's network,
     another computer, a phone's hotspot, a restart of the PC.
  3. It looks at what comes home. In the end it stops what still runs, and removes its folders when you say yes.

Your linked folder: ${path}
Its hub: ${hub}
The server: ${server}
The PC that runs commands: ${pc ?? "none, so its steps are left out (--pc)"}
The computer that reads and stops: ${second ?? "none, so its steps are left out (--second)"}
It uses no other machine. It writes about 100 MB into the folder, 20 MB of them over your phone.
A server that you rent costs money until you delete it, with its disk.`;
  if (!agreed(plan, values.yes)) return null;

  const all = await machines();
  for (const [name, kind] of [[server, "machine"], [pc, "laptop"], [second, "laptop"]] as const) {
    if (name === undefined) continue;
    const it = all.find((m) => m.name === name);
    if (it === undefined) throw new Stopped(`no machine is called ${name}. "lunafold machines" lists the names`);
    if (it.kind !== kind || it.thisComputer) throw new Stopped(`${name} is ${it.thisComputer ? "this computer" : it.kind === "machine" ? "a server" : "a computer"}, and this needs ${kind === "machine" ? "a server" : "another computer"}`);
    if (it.state !== "online") throw new Stopped(`${name} is not online`);
  }

  if (process.platform === "darwin" && /SleepDisabled\s+1/.test(execFileSync("/usr/bin/pmset", ["-g"], { encoding: "utf8" }))) {
    throw new Stopped("this Mac is set to stay awake with a closed lid. To let it sleep: sudo pmset -a disablesleep 0");
  }

  if (existsSync(join(path, ".git"))) throw new Stopped("your linked folder is one git repository, and this needs a folder with several projects");
  const old = readdirSync(path).find((name) => name.startsWith(FOLDER));
  if (old !== undefined) ownFolder(path, old); // says what to do with it
  const keyboard = new Keyboard();
  const started: Job[] = [];
  const rows: Row[] = [];
  /** Names of machines are the person's own: the file with the numbers says what each one is. */
  const roles = ([[server, "the server"], [pc, "the PC"], [second, "the second computer"]] as const).flatMap(([n, role]) => (n === undefined ? [] : [[n, role] as const]));
  const plain = (text: string): string => roles.reduce((t, [name, role]) => t.replaceAll(name, role), text).replaceAll("|", "/").replaceAll(/\s*\n\s*/g, " ");
  // Ctrl-C ends this script and not the commands.
  let open = true;
  process.on("exit", () => {
    if (open && started.length > 0) say(`\nWhat this started may still run. To end it: ${started.map((j) => `lunafold jobs stop ${j.id}`).join(", ")}. Then remove the folders ${FOLDER}-....`);
  });

  /** The line of a command in `lunafold jobs`. Commands that this script did not start are nobody's business. */
  const lineOf = async (job: Job): Promise<string> => (await says("jobs")).split("\n").find((l) => l.includes(job.id)) ?? "the list does not have it";
  const jobsSay = async (job: Job): Promise<string> => {
    const line = await lineOf(job);
    say(`  lunafold jobs: ${line}`);
    return `\`lunafold jobs\`: ${line}`;
  };
  const viewOf = async (job: Job): Promise<JobView | undefined> => (await jobs()).find((j) => j.jobId === job.id);

  /** Writes a new file and starts a command that reads it, in one breath. Returns once the command runs. */
  async function start(name: string, on: string, forMinutes: number, bytes = 1_000): Promise<Job> {
    const dir = ownFolder(path, folderOf(name));
    const shell = on === server ? "sh" : values["pc-shell"];
    const program = shell === "sh" ? "training.sh" : "training.ps1";
    mkdirSync(dir);
    copyFileSync(join(import.meta.dirname, program), join(dir, program));
    const input = randomBytes(bytes);
    writeFileSync(join(dir, "input.bin"), input);
    const every = String((3 * minute) / 60_000);
    const command = shell === "sh" ? ["sh", program, String(forMinutes), every] : [shell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", program, String(forMinutes), every];
    const asked = Date.now();
    say(`  lunafold run ${on} -- ${command.join(" ")}`);
    let said = "";
    const code = await new Promise<number | null>((resolve) => {
      const child = spawn(lunafoldProgram(), ["run", on, "--", ...command], { cwd: dir, stdio: ["ignore", "pipe", "pipe"], windowsHide: true });
      for (const out of [child.stdout, child.stderr]) {
        out.setEncoding("utf8").on("data", (text: string) => {
          said += text;
          process.stdout.write(text.replace(/^(?=.)/gm, "    "));
        });
      }
      child.on("error", (err) => (said += String(err)));
      child.on("close", resolve);
    });
    const id = /job_[0-9a-hjkmnp-tv-z]{26}/.exec(said)?.[0];
    const job = { id: id ?? "", dir, minutes: forMinutes, read: createHash("sha256").update(input).digest("hex"), runsMs: Date.now() - asked };
    if (id !== undefined) started.push(job);
    if (code !== 0 || id === undefined) throw new Error(`the command did not start: ${said.trim()}`);
    if (!said.includes("You can close this computer.")) throw new Error(`nobody said that this computer can be closed: ${said.trim()}`);
    return job;
  }

  /**
   * Waits until the person did something for so long and pressed Enter. `slice` waits a moment and says for how much of it this
   * computer was away. Several times count together: a closed laptop can wake in the dark for a moment.
   */
  async function away(forMinutes: number, short: string, slice: () => Promise<number>): Promise<{ ms: number; from: number; to: number }> {
    const nap = { ms: 0, from: 0, to: 0 };
    for (;;) {
      const before = Date.now();
      const ms = await slice();
      if (ms > 0) {
        nap.from ||= before;
        nap.to = Date.now();
        nap.ms += ms;
      }
      if (keyboard.typed() === undefined) continue;
      if (nap.ms >= ENOUGH * forMinutes * minute) return nap;
      say(`  ${short} ${nap.ms === 0 ? "at all" : `for more than ${duration(nap.ms)}`}, and this step needs ${time(forMinutes)}. Do it again for the rest, then press Enter.`);
    }
  }
  const lid = (forMinutes: number): Promise<{ ms: number; from: number; to: number }> => {
    say(`  Close the lid now. Open it again after ${time(forMinutes)}, then press Enter here.`);
    return away(forMinutes, "This computer did not sleep", () => awake(500));
  };
  const hubAnswers = async (): Promise<boolean> => {
    try {
      await (await fetch(hub, { headers: NAME, signal: AbortSignal.timeout(5_000) })).arrayBuffer();
      return true;
    } catch {
      return false;
    }
  };

  /** Whether the command went on until now, by the list and by what it wrote since `since`. One that was over by then shows nothing. */
  async function wentOn(job: Job, since: number, note: string): Promise<Seen> {
    const back = Date.now();
    const it = await viewOf(job);
    const line = await jobsSay(job);
    const broken: string[] = [];
    if (it === undefined) broken.push("the list does not know the command any more");
    else if (it.lost === true || it.failed === true || it.stoppedBy !== undefined) broken.push("the command ended before its time");
    const home = broken.length > 0 ? undefined : await until(HOME_MS, () => (lastLine(job.dir) >= since / 1_000 || endedAt(job.dir) > 0 ? true : undefined));
    if (home === true && lastLine(job.dir) < Math.floor(since / 1_000)) return { broken, note: `The command was over before that ended. ${note}. ${line}`, missed: true };
    if (home === undefined && broken.length === 0) broken.push(`what it wrote since then did not come home within ${duration(HOME_MS)}`);
    return { broken, note: `${note}${home === undefined ? "" : `, its new lines were here after ${duration(Date.now() - back)}`}. ${line}` };
  }

  /** One step: `shows` are the promises, and `body` says for each what was seen. */
  async function step(can: boolean, shows: string[], tells: string, body: () => Promise<Seen[]>): Promise<void> {
    if (!can) {
      rows.push(...shows.map((what) => ({ what, how: "not shown" as const, note: "no machine was named for it" })));
      return;
    }
    say(`\n${shows[0]}\n${tells.trim()}`);
    if (!(await keyboard.yes("  Ready?"))) {
      rows.push(...shows.map((what) => ({ what, how: "not shown" as const, note: "left out" })));
      return;
    }
    let seen: Seen[];
    try {
      seen = await body();
    } catch (err) {
      if (err instanceof Stopped) throw err;
      seen = shows.map(() => (err instanceof Missed ? { broken: [], note: err.message, missed: true } : { broken: [(err as Error).message], note: "" }));
    }
    for (const [i, what] of shows.entries()) {
      const { broken, note, missed } = seen[i]!;
      rows.push({ what, how: broken.length > 0 ? "broken" : missed === true ? "not shown" : "shown", note: [...broken, note].filter((t) => t !== "").join(". ") });
      say(broken.length > 0 ? `  BROKEN: ${broken.join("; ")}` : missed === true ? `  Not shown: ${what}. ${note}` : `  Good: ${what}.`);
    }
  }

  stayAwake();
  let stopped: Error | null = null;
  let long: Job | null = null;
  try {
    await step(true, ["The lid closes right after the start"], `
  This starts the long command on ${server}, for ${time(minutes)}. Unplug other screens: with one, a closed laptop stays awake.
  As soon as you read "Close the lid now", close it, for ${time(2)}.`, async () => {
      long = await start("long", server, minutes);
      const nap = await lid(2);
      return [await wentOn(long, nap.to, `Slept ${duration(nap.ms)}`)];
    });
    if (long === null) throw new Stopped(rows[0]!.how === "broken" ? rows[0]!.note : "without the first step there is no command to test");
    const running: Job = long;

    let onPc: Job | null = null;
    const inside = `cd ${folderOf("long")}`;
    await step(true, ["The lid is closed for a quarter of an hour", ...(pc === undefined ? [] : ["Meanwhile the PC runs a command to its end"]), ...(second === undefined ? [] : ["Meanwhile another computer reads the first command"])], `
  ${pc === undefined ? "" : `This starts a command of ${time(10)} on ${pc}, and then you close the lid.\n  `}Close the lid for ${time(15)}.${second === undefined ? "" : `
  While it is closed, go to ${second}, open a terminal in the linked folder, and type these two lines. Take a photo of them
  now. "lunafold jobs" on ${second} shows the id too:

    ${inside}
    lunafold jobs read ${running.id} > second.txt`}`, async () => {
      if (pc !== undefined) onPc = await start("pc", pc, 10);
      const nap = await lid(15);
      const seen = [await wentOn(running, nap.to, `Slept ${duration(nap.ms)}`)];
      if (onPc !== null) {
        const { broken, lines } = await comesHome(onPc.dir, 10, HOME_MS);
        const it = await viewOf(onPc);
        if (it === undefined || it.endedAt === null || it.failed === true || it.lost === true) broken.push("the list does not say that it is done");
        seen.push({ broken, note: `${lines.map((l) => l.slice(2)).join(", ")}. ${await jobsSay(onPc)}` });
      }
      if (second !== undefined) {
        const file = join(running.dir, "second.txt");
        const at = await until(HOME_MS, () => (existsSync(file) ? timeRead(readFileSync(file)) : undefined));
        if (at === undefined) {
          // Only the person knows which of the two it is.
          const typed = await keyboard.yes(`  second.txt is not here. Did you type the two lines on ${second}?`, "if not");
          seen.push(typed ? { broken: ["second.txt was written there and did not come home"], note: "" } : { broken: [], note: "nobody typed the lines there", missed: true });
        } else if (at * 1_000 >= nap.from && at * 1_000 <= nap.to) seen.push({ broken: [], note: `The last step that it read is from ${duration(at * 1_000 - nap.from)} after the lid closed` });
        else seen.push({ broken: [], note: "what the other computer read is not from the time in which this one slept", missed: true });
      }
      return seen;
    });
    if (pc === undefined) await step(false, ["Meanwhile the PC runs a command to its end"], "", async () => []);
    if (second === undefined) await step(false, ["Meanwhile another computer reads the first command"], "", async () => []);

    await step(true, ["This computer has no network"], `
  Turn off its Wi-Fi, and take out its cable if it has one. Turn it on again after ${time(10)}, then press Enter.`, async () => {
      say("  Turn the network off now.");
      const gone = await away(10, "The network was not gone", async () => {
        const before = Date.now();
        const there = await hubAnswers();
        await sleep(500);
        return there ? 0 : Date.now() - before;
      });
      return [await wentOn(running, gone.to, `No network for ${duration(gone.ms)}`)];
    });

    await step(true, ["The server has no network"], `
  At home: take out the network cable of ${server} for ${time(5)}. On a rented server, sign in to it in another terminal and
  type this line, after "sudo true" if sudo asks for a password there. It takes the network from Lunafold and gives it back
  by itself, also when your connection ends:

    sudo nohup sh -c "docker network disconnect lunafold-machine_default lunafold-machine; sleep ${Math.round((5 * minute) / 1_000)}; docker network connect lunafold-machine_default lunafold-machine" > /dev/null 2>&1 &

  If the server restarts in this time, nothing gives it back. Then type there:

    sudo docker network connect lunafold-machine_default lunafold-machine`, async () => {
      say(`  Do it now. This waits until your hub does not hear ${server} any more.`);
      const online = async (): Promise<boolean> => (await machines()).find((m) => m.name === server)?.state === "online";
      if ((await until(PERSON_MS, async () => ((await online()) ? undefined : true))) === undefined) throw new Missed(`${server} never lost its network`);
      const from = Date.now();
      say(`  ${server} is gone.`);
      const meanwhile = await jobsSay(running);
      if ((await until(PERSON_MS, async () => ((await online()) ? true : undefined))) === undefined) throw new Error(`${server} did not come back`);
      const back = Date.now();
      // The hub needs up to a minute to miss it.
      if (back - from + 60_000 < ENOUGH * 5 * minute) throw new Missed(`${server} was back after ${duration(back - from)}, and this needs ${time(5)}`);
      const seen = await wentOn(running, back, `The hub did not hear it for ${duration(back - from)}`);
      return [{ ...seen, note: `${seen.note} Meanwhile ${meanwhile}` }];
    });

    await step(second !== undefined, ["Another computer stops a command that it did not start"], `
  This starts a second command on ${server}. Then go to ${second} and type the line that this shows.`, async () => {
      const job = await start("stopped", server, 30);
      say(`  Type this on ${second} now:\n\n    lunafold jobs stop ${job.id}\n`);
      const it = await until(PERSON_MS, async () => {
        const seen = await viewOf(job);
        return seen !== undefined && seen.endedAt === null ? undefined : { seen };
      });
      if (it === undefined) throw new Missed("nobody stopped it");
      const broken = it.seen?.stoppedBy === undefined || it.seen.stoppedBy === "machine" || it.seen.lost === true ? ["the list does not say that somebody stopped it"] : [];
      await until(HOME_MS, () => (linesOf(join(job.dir, "log.txt")).length > 0 ? true : undefined));
      const first = await viewOf(running);
      if (first === undefined || first.lost === true || first.stoppedBy !== undefined || first.failed === true) broken.push("the first command ended too");
      const goesOn = first?.endedAt === null ? "The first command goes on" : "The first command was over already, so nobody saw that it goes on";
      return [{ broken: [...broken, ...wrongUntilThen(job)], note: `${goesOn}. ${await jobsSay(job)}` }];
    });

    await step(true, ["A command starts over a phone's hotspot"], `
  Turn on the hotspot of your phone, and connect this computer to it and to nothing else. Then this sends a new file of 20 MB
  to ${server} and starts a command that reads it. Keep the phone near.`, async () => {
      const job = await start("slow", server, 1, SLOW_BYTES);
      const { broken } = await comesHome(job.dir, 1, HOME_MS);
      const seen = { broken, note: `The command ran ${duration(job.runsMs)} after the start, with a new file of 20 MB. That the line was a phone's stands here on your word. ${await jobsSay(job)}` };
      say("  You can go back to your own network now.");
      return [seen];
    });

    await step(pc !== undefined, ["The PC restarts while it runs a command"], `
  This starts a command on ${pc}. Save your work there. When this says so, restart it from its Start menu, and sign in again.`, async () => {
      const job = await start("restart", pc!, 30);
      if ((await until(HOME_MS, () => (linesOf(join(job.dir, "log.txt")).length >= 5 ? true : undefined))) === undefined) throw new Error("its first lines did not come home");
      say(`  Restart ${pc} now, and sign in.`);
      const online = async (): Promise<boolean> => (await machines()).find((m) => m.name === pc)?.state === "online";
      if ((await until(PERSON_MS, async () => ((await online()) ? undefined : true))) === undefined) throw new Missed("it never went off");
      say(`  ${pc} is gone.`);
      const meanwhile = await jobsSay(job);
      if ((await until(PERSON_MS, async () => ((await online()) ? true : undefined))) === undefined) throw new Error("it did not come back by itself after the sign in");
      const back = Date.now() / 1_000;
      const it = await until(HOME_MS, async () => {
        const seen = await viewOf(job);
        return seen !== undefined && seen.endedAt === null ? undefined : { seen };
      });
      // Long enough for a second start, which must not come.
      await awake(Math.max(minute, 15_000));
      const broken = wrongUntilThen(job);
      if (it?.seen === undefined || it.seen.endedAt === null) broken.push("the list still says that it runs");
      else if (it.seen.lost !== true && it.seen.stoppedBy === undefined && it.seen.failed !== true) broken.push("the list says that it is done, and it was cut off");
      if (lastLine(job.dir) > back) broken.push("it went on after the restart");
      return [{ broken, note: `${await jobsSay(job)} Meanwhile ${meanwhile}` }];
    });

    say(`\nThe rest needs nobody. The first command still runs for up to ${time(minutes)} from its start, and what it wrote comes home.`);
    const { broken, lines } = await comesHome(running.dir, minutes, HOME_MS);
    rows.push({ what: "The long command ran once, to its end, and its files came home whole", how: broken.length === 0 ? "shown" : "broken", note: [...broken, ...lines.map((l) => l.slice(2)), await jobsSay(running)].join(". ") });
    const other = started.filter((j) => linesOf(join(j.dir, "read.txt")).join() !== j.read);
    rows.push({
      what: "Each command read the file that was written right before its start",
      how: other.length === 0 ? "shown" : "broken",
      note: other.length === 0 ? `${started.length} of ${started.length}` : `${other.length} of ${started.length} read another one, or none`,
    });
  } catch (err) {
    stopped = err as Error;
  }

  const broken = rows.filter((r) => r.how === "broken").map((r) => `${r.what}: ${plain(r.note)}`);
  const missing = rows.filter((r) => r.how === "not shown");
  const count = `${rows.filter((r) => r.how === "shown").length} of ${rows.length}`;
  say(`\nShown ${count}.${missing.length === 0 ? "" : ` Not shown: ${missing.map((r) => r.what).join("; ")}.`}`);
  if (rows.length > 0) {
    const table = ["", "| What | Seen | Notes |", "|---|---|---|", ...rows.map((r) => `| ${r.what} | ${r.how} | ${plain(r.note)} |`)];
    const pace = [`- Shown: ${count}`, ...(minute === 60_000 ? [] : [`- Only a try: a minute lasted ${duration(minute)}`])];
    say(`The numbers: ${writeResult(harnessEnv().stateDir, "hour", "An hour with a running command", stopped === null ? broken : new Error(plain(stopped.message)), [...pace, ...table], [hub, path])}`);
  }
  try {
    for (const j of await jobs()) if (j.endedAt === null && started.some((s) => s.id === j.jobId)) await says("jobs", "stop", j.jobId);
    open = false;
    if (await keyboard.yes(`Remove the folders ${FOLDER}-...? They go on your other machines too.`)) for (const j of readdirSync(path).filter((name) => name.startsWith(FOLDER))) rmSync(join(path, j), { recursive: true });
  } finally {
    keyboard.close();
  }
  if (stopped !== null) throw stopped;
  return broken;
}

if (import.meta.filename === process.argv[1]) await main(run);
