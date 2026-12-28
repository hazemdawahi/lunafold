// The position of a run (docs/integration/harness.md): with or without sessions that Lunafold starts and shows itself
// (contracts/config.md §3, "Sessions of our own"). People get a Lunafold without them, so a test runs without them too, and
// so does a new test file, without a line anywhere. The two lists below are the exceptions (D-1130).
import { readdirSync } from "node:fs";
import { join, sep } from "node:path";
import { E2E_ROOT } from "./paths.ts";

/** `LUNAFOLD_E2E_SESSIONS=on`, exactly: this run is about sessions of our own. */
export const sessionsOn = process.env.LUNAFOLD_E2E_SESSIONS === "on";

/** What every hub, daemon, server and setup of a run gets. */
export const switchEnv = (): Record<string, string> => (sessionsOn ? { LUNAFOLD_SESSIONS: "on" } : {});

/** Runs with sessions of our own only. */
export const ON_ONLY: readonly string[] = [
  // Their page, their agent and its sign-in, the messages and permissions of a phone.
  "test/agent-login.test.ts",
  "test/any-agent.test.ts",
  "test/change-agent.test.ts",
  "test/demo-loop.test.ts",
  "test/demo-page.test.ts",
  "test/folder-trust.test.ts",
  "test/live-session.test.ts",
  "test/owner-yes.test.ts",
  "test/push.test.ts",
  "test/removed-permission.test.ts",
  "test/stay-in-cloud.test.ts",
  "test/values-first-start.test.ts",
  // A terminal beside them: a session of ours moves into it, and out of it to a phone or a server.
  "test/tui-return.test.ts",
  "chaos/old-terminal.test.ts",
  "chaos/terminal.test.ts",
  // Faults while one of them runs or moves.
  "chaos/any-agent.test.ts",
  "chaos/cut-reply.test.ts",
  "chaos/early-session.test.ts",
  "chaos/last-flush.test.ts",
  "chaos/modes.test.ts",
  "chaos/network.test.ts",
  "chaos/one-machine.test.ts",
  "chaos/phone.test.ts",
  "chaos/power.test.ts",
  "chaos/sessions.test.ts",
  "chaos/sign-in.test.ts",
  "stress/storm.test.ts",
  // The newest release beside this tree.
  "lanes/last-release.test.ts",
];

/** Runs in both positions: the product does something else in each, or a session of ours is one more way to the same thing. */
export const BOTH: readonly string[] = [
  // A computer that joins or comes back: with them on it also gets an agent's adapter and sign-in.
  "test/join.test.ts",
  "test/new-computer.test.ts",
  "test/new-computer-ready.test.ts",
  "test/new-computer-values.test.ts",
  "test/no-card.test.ts",
  "chaos/new-computer.test.ts",
  // What a server gets, saves and stops for.
  "test/big-files.test.ts",
  "test/power.test.ts",
  "test/project-ready.test.ts",
  "test/projects.test.ts",
  "test/secrets.test.ts",
  "test/two-computers.test.ts",
  "chaos/big-files.test.ts",
  "chaos/files.test.ts",
  "chaos/folders.test.ts",
  "chaos/git.test.ts",
  "chaos/server-power.test.ts",
  // A wrong clock: leases of our sessions, and of typed ones.
  "lanes/clock.test.ts",
];

/** Every test file below these folders, by its path from e2e/. */
export const testFiles = (...folders: string[]): string[] =>
  folders
    .flatMap((folder) => readdirSync(join(E2E_ROOT, folder), { recursive: true, encoding: "utf8" }).map((name) => join(folder, name).split(sep).join("/")))
    .filter((name) => name.endsWith(".test.ts"))
    .sort();

export const runsHere = (file: string, on = sessionsOn): boolean => (on ? ON_ONLY.includes(file) || BOTH.includes(file) : !ON_ONLY.includes(file));

/**
 * The line to type for a file that was named on the command line and does not run in this position; null when all of them
 * do. Without it vitest only says that it found no test. As vitest does, it takes a part of a path for a name.
 */
export function wrongPosition(all: string[], args: string[], on = sessionsOn): string | null {
  for (const [i, arg] of args.entries()) {
    if (arg.startsWith("-") || arg === "run" || /^(-t|-c|--(exclude|testNamePattern|config|reporter|shard|outputFile))$/.test(args[i - 1] ?? "")) continue;
    const named = all.filter((file) => join(E2E_ROOT, file).includes(arg.replace(/^\.\//, "")));
    const file = named[0];
    if (file === undefined || named.some((f) => runsHere(f, on))) continue;
    const command = `npm ${{ test: "test", lanes: "run test:lanes" }[file.split("/")[0]!] ?? "run test:chaos"} -- ${file}`;
    return on
      ? `${file} runs without Lunafold's own sessions, as people get it. Type: ${command}`
      : `${file} is about Lunafold's own sessions. Type: LUNAFOLD_E2E_SESSIONS=on ${command}`;
  }
  return null;
}

/** `include` of a vitest config for its folders: their files that run in this position. */
export function files(...folders: string[]): string[] {
  const value = process.env.LUNAFOLD_E2E_SESSIONS ?? "";
  if (!["on", "off", ""].includes(value)) console.warn(`LUNAFOLD_E2E_SESSIONS=${value} means off: only "on" turns Lunafold's own sessions on.`);
  const all = testFiles(...folders);
  const wrong = wrongPosition(all, process.argv.slice(2));
  if (wrong !== null) throw new Error(wrong);
  return all.filter((file) => runsHere(file));
}
