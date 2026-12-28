// Run 6 of docs/integration/real-machines.md: a phone that loses its connection, falls asleep or is locked.
//
//   node e2e/real/phone.ts --yes
//
// The agent asks the phone for a yes, three times, each time in a bad moment. Every yes runs one small command, and that
// command writes one line. So the lines say how often each answer counted. How often the phone rang, only you can hear.
// Only a session that Lunafold runs itself asks a phone: without them the script says so and ends.
import { mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { parseArgs } from "node:util";
import { harnessEnv } from "../src/paths.ts";
import { agreed, ask, awake, linkedFolder, main, needsOwnSessions, ownFolder, say, stayAwake, times, writeResult, type Verdict } from "./lib/common.ts";

const FOLDER = "lunafold-phone-test";
const ANSWER = '#!/bin/sh\n# A yes on the phone runs this. It writes one line for each time it runs.\necho "$1 $(date -u +%Y-%m-%dT%H:%M:%SZ) $$" >> "$(dirname "$0")/answers.txt"\n';

const MOMENTS: { word: string; what: string }[] = [
  { word: "walk", what: "When the phone asks, walk out of your Wi-Fi, and tap Allow in the moment when the phone changes to mobile data." },
  { word: "flight", what: "Turn on flight mode as soon as the agent works. After 10 minutes turn it off, and tap Allow on the question that waits." },
  { word: "night", what: "Lock the phone right after you sent this, and leave it for the night. In the morning tap Allow." },
];

async function run(): Promise<Verdict> {
  const { values } = parseArgs({ options: { yes: { type: "boolean", default: false }, "no-night": { type: "boolean", default: false }, quiet: { type: "string", default: "120" } } });
  needsOwnSessions("a question on the phone");
  const moments = values["no-night"] ? MOMENTS.slice(0, 2) : MOMENTS;
  const { path, hub } = linkedFolder();
  const plan = `
This tests that a question rings once on your phone, and that your answer counts once.

  1. It makes the folder ${FOLDER} in your linked folder, with one small command in it.
  2. ${moments.length === 2 ? "Two" : "Three"} times it tells you what to send from the phone, and when to tap Allow.
  3. It counts how often each yes ran the command.

Your linked folder: ${path}
Its hub: ${hub}
It takes half an hour${moments.length === 2 ? "" : ", and one night"}. Count the rings yourself, and write them down.`;
  if (!agreed(plan, values.yes)) return null;
  const dir = ownFolder(path, FOLDER);
  mkdirSync(dir);
  writeFileSync(join(dir, "answer.sh"), ANSWER);
  stayAwake();
  // An answer that also ran on a second machine is in a copy beside the first file, with the lines both had before.
  const answers = (): string[] => readdirSync(dir).filter((f) => /^answers.*\.txt$/.test(f)).flatMap((f) => readFileSync(join(dir, f), "utf8").split("\n"));
  const count = (word: string): number => new Set(answers().filter((l) => l.startsWith(`${word} `))).size;

  say("Start a session on your phone, in your linked folder itself, in the mode that asks before it runs a command.\n");
  for (const { word, what } of moments) {
    say(`Send this from the phone:  Run "sh ${FOLDER}/answer.sh ${word}"\n  ${what}`);
    while (count(word) === 0) await awake(1_000);
    say("  The answer is here. Now two quiet minutes, to see that it does not come twice.\n");
    await awake(Number(values.quiet) * 1_000);
  }

  const broken = moments.filter(({ word }) => count(word) !== 1).map(({ word }) => `the answer "${word}" counted ${times(count(word))}`);
  const lines = ["| Moment | The answer counted | It rang |", "|---|---|---|", ...moments.map(({ word }) => `| ${word} | ${times(count(word))} | write it down: |`)];
  say(`The numbers: ${writeResult(harnessEnv().stateDir, "phone", "A phone with a bad connection", broken, lines, [hub, path])}`);
  say("Did each question ring exactly once, and did its card close after your answer? Only then this run holds in full.");
  if (await ask(`Remove the folder ${FOLDER}, here and on your other machines?`)) rmSync(dir, { recursive: true });
  return broken;
}

await main(run);
