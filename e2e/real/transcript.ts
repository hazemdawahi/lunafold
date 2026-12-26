// Run 7 of docs/integration/real-machines.md: what a real agent does to its conversation file.
//
//   node e2e/real/transcript.ts <file> --yes               what you do next: resume, close the terminal, send a message
//   node e2e/real/transcript.ts <file> --stop <pid> --yes  it asks this process to end, as Lunafold does, and watches
//
// Lunafold carries a conversation from machine to machine as a file that only grows, and gives an agent 5 seconds to end.
// This looks at whether a real agent keeps to that. It never shows what the conversation says, only the kinds of lines.
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { createInterface } from "node:readline";
import { parseArgs } from "node:util";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { harnessEnv } from "../src/paths.ts";
import { sleep } from "../src/wait.ts";
import { agreed, duration, main, say, Stopped, times, writeResult, type Verdict } from "./lib/common.ts";

/** The kinds of the lines in `text`: the `type` of each, with its `subtype` when it has one. */
export function kinds(text: string): string[] {
  return text
    .split("\n")
    .filter((l) => l !== "")
    .map((line) => {
      try {
        const { type, subtype } = JSON.parse(line) as { type?: unknown; subtype?: unknown };
        return [type, subtype].filter((x) => typeof x === "string").join("/") || "a line without a type";
      } catch {
        return "half a line";
      }
    });
}

/** What changed between two looks at the file. `kept`: the old text stands unchanged at the start of the new one. */
export function compare(before: string, after: string): { kept: boolean; added: string[]; changedAt: number | null } {
  if (after.startsWith(before)) return { kept: true, added: kinds(after.slice(before.length)), changedAt: null };
  const [a, b] = [before.split("\n"), after.split("\n")];
  const first = a.findIndex((line, i) => line !== b[i]);
  return { kept: false, added: kinds(b.slice(first).join("\n")), changedAt: first + 1 };
}

const alive = (pid: number): boolean => {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
};

/** A process in this computer's own words: on macOS and Linux its terminal, its start and its name. */
const describe = (pid: number): string => {
  const [program, ...args] = process.platform === "win32" ? ["tasklist", "/NH", "/FI", `PID eq ${pid}`] : ["ps", "-o", "tty=,lstart=,comm=", "-p", String(pid)];
  return execFileSync(program!, args, { encoding: "utf8" }).trim();
};

async function run(): Promise<Verdict> {
  const { values, positionals } = parseArgs({ allowPositionals: true, options: { yes: { type: "boolean", default: false }, stop: { type: "string" }, quiet: { type: "string", default: "10" } } });
  const [file] = positionals;
  if (file === undefined || !existsSync(file)) throw new Stopped("name the agent's conversation file, for example: node e2e/real/transcript.ts <file> --yes");
  const pid = values.stop === undefined ? null : Number(values.stop);
  if (pid !== null && (!Number.isInteger(pid) || pid < 2 || !alive(pid))) throw new Stopped(`there is no process ${values.stop}`);
  const plan = `
This looks at what a real agent does to its conversation file. It only reads the file, and shows none of its words.

  1. It remembers the file as it is now.
  2. ${pid === null ? "You do one thing: resume the session, close its terminal, or send a message. Then you press Enter." : `It asks the process ${pid} to end, as Lunafold does before a move: ${describe(pid)}`}
  3. It says what was added, and whether anything that stood there before was changed.`;
  if (!agreed(plan, values.yes)) return null;

  const before = readFileSync(file, "utf8");
  const started = Date.now();
  const seen: string[] = [];
  let last = before;
  const look = (): void => {
    const now = existsSync(file) ? readFileSync(file, "utf8") : "";
    if (now === last) return;
    seen.push(`| ${duration(Date.now() - started)} | ${compare(last, now).added.join(", ") || "lines were taken away"} |`);
    last = now;
  };
  let gone: number | null = null;
  if (pid !== null) {
    process.kill(pid, "SIGTERM");
    while (alive(pid) && Date.now() - started < 60_000) {
      await sleep(20);
      look();
    }
    gone = alive(pid) ? null : Date.now() - started;
  } else {
    say("Do it now, and press Enter when it is done.");
    const lines = createInterface({ input: process.stdin });
    let done = false;
    lines.once("line", () => (done = true));
    for (; !done; await sleep(50)) look();
    lines.close();
  }
  // A program can write once more after it seemed to be done.
  for (let quiet = Date.now(); Date.now() - quiet < Number(values.quiet) * 1_000; await sleep(50)) {
    const was = last;
    look();
    if (last !== was) quiet = Date.now();
  }

  const { kept, added, changedAt } = compare(before, last);
  const broken: string[] = [];
  if (!kept) broken.push(`the agent changed line ${changedAt} of ${before.split("\n").length - 1}, which stood there before`);
  if (added.includes("half a line")) broken.push("the file ends with half a line");
  if (pid !== null && (gone === null || gone > DEFAULTS.agentExitWaitMs)) broken.push(`the agent needed ${gone === null ? "more than a minute" : duration(gone)} to end, and Lunafold waits ${duration(DEFAULTS.agentExitWaitMs)}`);
  const count = new Map<string, number>();
  for (const kind of added) count.set(kind, (count.get(kind) ?? 0) + 1);
  const result = [
    ...(pid === null ? [] : [`- The agent ended ${gone === null ? "not within a minute" : `after ${duration(gone)}`}`]),
    `- Lines before: ${before.split("\n").length - 1}. ${kept ? "All of them stand unchanged." : `Line ${changedAt} was changed.`}`,
    `- Added: ${[...count].map(([kind, n]) => `${kind} ${times(n)}`).join(", ") || "nothing"}`,
    "",
    ...(seen.length === 0 ? [] : ["| After | Kinds of new lines |", "|---|---|", ...seen]),
  ];
  for (const line of result) say(line);
  say(`\nThe numbers: ${writeResult(harnessEnv().stateDir, pid === null ? "transcript" : "transcript-stop", "A real agent and its conversation file", broken, result, [file])}`);
  return broken;
}

if (import.meta.filename === process.argv[1]) await main(run);
