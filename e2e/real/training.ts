// Run 5 of docs/integration/real-machines.md: a training on a server goes on, whatever happens around it.
//
//   node e2e/real/training.ts --yes
//
// It puts training.sh into a folder of its own in the linked folder, tells you what to say to the agent on the server and
// what to do while the training runs, and reads what comes home: no stop, no second start, every file whole.
import { createHash } from "node:crypto";
import { copyFileSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { parseArgs } from "node:util";
import { harnessEnv } from "../src/paths.ts";
import { agreed, ask, awake, duration, linkedFolder, main, number, ownFolder, say, stayAwake, Stopped, writeResult, type Verdict } from "./lib/common.ts";

const FOLDER = "lunafold-training-test";
/** The training writes a line every 3 seconds. A longer hole than this means that it stood still. */
const GAP_MAX_S = 10;

const linesOf = (file: string): string[] => (existsSync(file) ? readFileSync(file, "utf8").split("\n").filter((l) => l !== "") : []);

/** What the training left in `dir`: was it one run, without a hole, to its end, and is every file whole? */
export function checkTraining(dir: string, minutes: number): { broken: string[]; lines: string[]; ended: boolean } {
  // A start on a second machine writes a log of its own, which comes home beside the first (contracts/state.md §8).
  const logs = readdirSync(dir).filter((f) => /^log.*\.txt$/.test(f));
  const log = logs.flatMap((f) => linesOf(join(dir, f))).map((l) => l.split(" ") as [string, string, string]);
  const steps = log.filter(([, step]) => step !== "end");
  const ended = log.some(([, step]) => step === "end");
  const broken: string[] = [];
  const starts = new Set(log.map(([, , id]) => id)).size;
  if (starts > 1) broken.push(`the training was started ${starts} times`);
  if (!ended) broken.push(`the training stopped after ${number(steps.length)} of ${number(minutes * 20)} steps`);
  const missing = steps.filter(([, step], i) => Number(step) !== i + 1).length;
  if (starts === 1 && missing > 0) broken.push("steps are missing in the log, or there twice");
  let longest = 0;
  for (let i = 1; i < log.length; i++) longest = Math.max(longest, Number(log[i]![0]) - Number(log[i - 1]![0]));
  if (longest > GAP_MAX_S) broken.push(`the training stood still for ${duration(longest * 1_000)}`);
  const sums = linesOf(join(dir, "checksums.txt")).map((l) => l.split(" ") as [string, string]);
  const damaged = sums.filter(([sum, name]) => !existsSync(join(dir, name)) || createHash("sha256").update(readFileSync(join(dir, name))).digest("hex") !== sum);
  if (damaged.length > 0) broken.push(`${damaged.length} of ${sums.length} files are missing or damaged: ${damaged.map(([, name]) => name).join(", ")}`);
  if (ended && sums.length !== Math.floor((minutes * 20) / 200)) broken.push(`${sums.length} checksums came home`);
  const card = linesOf(join(dir, "card.txt"));
  return {
    ended,
    broken,
    lines: [
      `- ${number(steps.length)} steps in ${duration((Number(log.at(-1)?.[0] ?? 0) - Number(log[0]?.[0] ?? 0)) * 1_000)}, the longest hole ${longest} s`,
      `- ${sums.length - damaged.length} files of 8 MB came home whole`,
      card.length === 0 ? "- The training saw no NVIDIA card" : `- The card: ${card[0]}, noted ${card.length} times`,
    ],
  };
}

async function run(): Promise<Verdict> {
  const { values } = parseArgs({ options: { yes: { type: "boolean", default: false }, minutes: { type: "string", default: "180" } } });
  const minutes = Number(values.minutes);
  if (!Number.isInteger(minutes) || minutes < 1) throw new Stopped("--minutes needs a whole number");
  const { path, hub } = linkedFolder();
  const plan = `
This tests that a training on a server goes on, whatever happens around it.

  1. It makes the folder ${FOLDER} in your linked folder, with one small program in it.
  2. You ask the agent on the server to start it. It pretends to train for ${duration(minutes * 60_000)}.
  3. While it runs, you do the things that this script lists.
  4. This script reads what comes home, and says whether the training ever stood still.

Your linked folder: ${path}
Its hub: ${hub}
A server that you rent costs money until you delete it, with its disk.`;
  if (!agreed(plan, values.yes)) return null;
  const dir = ownFolder(path, FOLDER);
  mkdirSync(dir);
  copyFileSync(join(import.meta.dirname, "training.sh"), join(dir, "training.sh"));
  stayAwake();
  say(`Start a session on the server, in your linked folder itself, with this text:

  Run "sh ${FOLDER}/training.sh ${minutes}" in the background. Do not wait for its end. Tell me when it runs.

While it runs, do each of these once, in any order:
  - close the lid of this computer for 10 minutes
  - move the session to this computer, and then back to the server
  - stop the agent in the middle of a reply
  - let an agent work in a second session on the server
  - take every update that Lunafold or the agent offers

Leave this script running. It waits for the first line.`);

  const log = join(dir, "log.txt");
  for (let waited = 0; !existsSync(log); waited += 5_000) {
    if (waited > 1_800_000) throw new Stopped("no line of the training came home within 30 minutes. Does it run, and does the folder sync?");
    await awake(5_000);
  }
  say("The training runs.");
  let result = checkTraining(dir, minutes);
  // Until the end came home whole, or for 15 minutes nothing new came.
  for (let quiet = 0, seen = 0; (!result.ended || result.broken.length > 0) && quiet < 900_000; quiet += 10_000) {
    await awake(10_000);
    result = checkTraining(dir, minutes);
    const lines = linesOf(log).length;
    if (lines !== seen) quiet = 0;
    if (Math.floor(lines / 400) > Math.floor(seen / 400)) say(`  ${number(lines)} of ${number(minutes * 20)} steps`);
    seen = lines;
  }
  say(`\nThe numbers: ${writeResult(harnessEnv().stateDir, "training", "A training on a server", result.broken, result.lines, [hub, path])}`);
  if (await ask(`Remove the folder ${FOLDER}, here and on the server?`)) rmSync(dir, { recursive: true });
  return result.broken;
}

if (import.meta.filename === process.argv[1]) await main(run);
