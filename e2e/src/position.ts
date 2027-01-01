// The position of a run (docs/integration/harness.md): with or without sessions that Lunafold starts and shows itself
// (contracts/config.md §3, "Sessions of our own"). People get a Lunafold without them, so a test runs without them too, and
// so does a new test file, without a line anywhere. The lists below are the exceptions (D-1130, D-1394). What sleeps in this
// version (contracts/launch.md) sleeps in a run too: a file that is only about it runs at night, in the position `awake`.
// The separate way for very large files has a switch of its own: only the night wakes it too (D-1379).
import { readdirSync } from "node:fs";
import { join, relative, sep } from "node:path";
import type { SleepingFeature } from "../../contracts/ts/src/launch.ts";
import { E2E_ROOT } from "./paths.ts";

/** `off`: as people get it. `awake`: with all that sleeps but sessions of our own. `on`: with those too. */
export type Position = "off" | "awake" | "on";
const given = process.env.LUNAFOLD_E2E_SESSIONS ?? "";
export const position: Position = given === "on" || given === "awake" ? given : "off";
/** `LUNAFOLD_E2E_SESSIONS=on`, exactly: this run is about sessions of our own. */
export const sessionsOn = position === "on";

/** `LUNAFOLD_E2E_BIG_FILES=on`, exactly: this run is about the separate way for very large files. */
export const bigFilesOn = process.env.LUNAFOLD_E2E_BIG_FILES === "on";
export const bigFilesEnv = (): Record<string, string> => (bigFilesOn ? { LUNAFOLD_BIG_FILES: "on" } : {});

/** What every hub, daemon, server and setup of a run gets. */
export const switchEnv = (): Record<string, string> => ({ ...(sessionsOn && { LUNAFOLD_SESSIONS: "on" }), ...bigFilesEnv() });

/** Runs only while the separate way for very large files is awake. */
export const BIG_ONLY: readonly string[] = ["test/big-files.test.ts", "test/big-files-stop.test.ts", "chaos/big-files.test.ts"];

/** Runs with that way asleep and awake: some of its cases are about it, and are left out while it is asleep. */
export const BIG_TOO: readonly string[] = ["test/big-files-asleep.test.ts", "test/big-files-room.test.ts", "test/run-there.test.ts", "chaos/files.test.ts"];

/** The same for what else sleeps in this version, also where a run has one hub or device without sessions (wakes.ts). */
export const awakeEnv = (): Record<string, string> => (process.env.LUNAFOLD_E2E_AWAKE ? { LUNAFOLD_AWAKE: process.env.LUNAFOLD_E2E_AWAKE } : {});

/** Whether this run has a feature that sleeps in this version: every hub, device and setup of it has it then. */
export const isAwake = (feature: SleepingFeature): boolean => ["all", feature].some((name) => (process.env.LUNAFOLD_E2E_AWAKE ?? "").split(",").includes(name));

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
  // The newest release beside this tree, and its update to this version, in which our sessions are gone.
  "lanes/last-release.test.ts",
];

/** Only about what sleeps in this version: every night, in the position `awake`. The files of `BOTH` run with `on` too. */
export const ASLEEP_ONLY: readonly string[] = [
  // An agent in a person's own window: its conversations, and its settings on two computers.
  "test/typed-sessions.test.ts",
  "test/two-computers.test.ts",
  "chaos/typed.test.ts",
  // Packages, languages and databases that come by themselves.
  "test/new-computer-databases.test.ts",
  "test/new-computer-ready.test.ts",
  "test/project-ready.test.ts",
  // Stop and start of a server, its ports, and file apps.
  "test/power.test.ts",
  "test/ports.test.ts",
  "test/webdav-edit.test.ts",
  "chaos/server-power.test.ts",
  // The lies of a hub about a paid server. As people get it, asleep.test.ts asks that a machine refuses each of these messages.
  "hostile/power.test.ts",
];

/**
 * What a file wakes in a run as people get it. Each is about something that this version has, and uses what sleeps as a tool
 * (a file app as one more writer) or has a case about it beside the others: so it stays in the run of every push. As few
 * names as the file needs. A file that is not here wakes nothing.
 */
export const WAKES: Readonly<Record<string, readonly SleepingFeature[]>> = {
  "test/background.test.ts": ["agent_state", "power"],
  "test/big-files.test.ts": ["power"],
  "test/big-files-room.test.ts": ["power"],
  "test/big-files-stop.test.ts": ["power"],
  "test/join.test.ts": ["agent_state"],
  "test/keep-here.test.ts": ["agent_state"],
  "test/new-computer.test.ts": ["agent_state", "power"],
  "test/new-computer-values.test.ts": ["agent_state"],
  "test/no-card.test.ts": ["agent_state", "power"],
  "test/other-tools.test.ts": ["agent_state", "power"],
  "test/own-storage.test.ts": ["agent_state", "power"],
  "test/projects.test.ts": ["agent_state"],
  "test/router.test.ts": ["file_apps", "power"],
  "test/run-there.test.ts": ["power"],
  "test/secrets.test.ts": ["agent_state", "file_apps", "page_files", "power", "ports", "push", "ready"],
  "test/server-projects.test.ts": ["power"],
  "test/values.test.ts": ["power"],
  "chaos/big-files.test.ts": ["power"],
  "chaos/files.test.ts": ["agent_state", "file_apps", "page_files"],
  "chaos/links.test.ts": ["file_apps"],
  "chaos/new-computer.test.ts": ["agent_state"],
  "stress/new-computer-speed.test.ts": ["agent_state"],
  "stress/typed-storm.test.ts": ["agent_state", "power"],
  "lanes/clock.test.ts": ["agent_state"],
  "lanes/full-disk.test.ts": ["agent_state"],
  "lanes/full-router.test.ts": ["agent_state"],
  // Somebody types in an agent's own window on a PC.
  "windows/day.test.ts": ["agent_state"],
};

/** `LUNAFOLD_AWAKE` for a test file, by its whole path: in both other positions everything is awake. */
export const wakes = (path: string, at: Position = position): string =>
  at === "off" ? (WAKES[relative(E2E_ROOT, path).split(sep).join("/")] ?? []).join(",") : "all";

/** Every test file below these folders, by its path from e2e/. */
export const testFiles = (...folders: string[]): string[] =>
  folders
    .flatMap((folder) => readdirSync(join(E2E_ROOT, folder), { recursive: true, encoding: "utf8" }).map((name) => join(folder, name).split(sep).join("/")))
    .filter((name) => name.endsWith(".test.ts"))
    .sort();

/** `at`: a position, or whether sessions of our own are on. `big`: the separate way for very large files is awake. */
export function runsHere(file: string, at: Position | boolean = position, big = bigFilesOn): boolean {
  if (big ? !BIG_ONLY.includes(file) && !BIG_TOO.includes(file) : BIG_ONLY.includes(file)) return false;
  if (at === true || at === "on") return ON_ONLY.includes(file) || BOTH.includes(file);
  return at === "awake" ? ASLEEP_ONLY.includes(file) : !ON_ONLY.includes(file) && !ASLEEP_ONLY.includes(file);
}

/**
 * The line to type for a file that was named on the command line and does not run in this position; null when all of them
 * do. Without it vitest only says that it found no test. As vitest does, it takes a part of a path for a name.
 */
export function wrongPosition(all: string[], args: string[], at: Position | boolean = position, big = bigFilesOn): string | null {
  for (const [i, arg] of args.entries()) {
    if (arg.startsWith("-") || arg === "run" || /^(-t|-c|--(exclude|testNamePattern|config|reporter|shard|outputFile))$/.test(args[i - 1] ?? "")) continue;
    const named = all.filter((file) => join(E2E_ROOT, file).includes(arg.replace(/^\.\//, "")));
    const file = named[0];
    if (file === undefined || named.some((f) => runsHere(f, at, big))) continue;
    const command = `npm ${{ test: "test", lanes: "run test:lanes", hostile: "run test:hostile" }[file.split("/")[0]!] ?? "run test:chaos"} -- ${file}`;
    if (runsHere(file, at, !big)) {
      return big
        ? `${file} runs without the separate way for very large files, as people get it. Type: ${command}`
        : `${file} is about the separate way for very large files. Type: LUNAFOLD_E2E_BIG_FILES=on ${command}`;
    }
    if (ASLEEP_ONLY.includes(file)) return `${file} is about what sleeps in this version. Type: LUNAFOLD_E2E_SESSIONS=awake ${command}`;
    return runsHere(file, "off", big)
      ? `${file} runs without Lunafold's own sessions, as people get it. Type: ${command}`
      : `${file} is about Lunafold's own sessions. Type: LUNAFOLD_E2E_SESSIONS=on ${command}`;
  }
  return null;
}

/** `include` of a vitest config for its folders: their files that run in this position. */
export function files(...folders: string[]): string[] {
  const value = process.env.LUNAFOLD_E2E_SESSIONS ?? "";
  if (!["on", "awake", "off", ""].includes(value)) console.warn(`LUNAFOLD_E2E_SESSIONS=${value} means off: only "on" turns Lunafold's own sessions on.`);
  const all = testFiles(...folders);
  const wrong = wrongPosition(all, process.argv.slice(2));
  if (wrong !== null) throw new Error(wrong);
  return all.filter((file) => runsHere(file));
}
