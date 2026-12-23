// The screen and the keys in a real terminal: a pseudo-terminal of the system, with a person made of Python.
import { spawn, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterAll, describe, expect, it } from "vitest";
import { Screen } from "./screen.ts";

const python = spawnSync("python3", ["-c", "import pty"]).status === 0;
// Not with console.log: vitest hides that when a coding agent runs it.
if (!python) process.stderr.write("Skipped: the tests in a real terminal need python3.\n");

const here = dirname(fileURLToPath(import.meta.url));
const homes: string[] = [];
afterAll(() => {
  for (const home of homes) rmSync(home, { recursive: true, force: true });
});

interface Step {
  after: string;
  send?: string;
  size?: [number, number];
  signal?: NodeJS.Signals;
  close?: true;
  /** Looks at the window before the step is done. */
  see?: (screen: Screen) => void;
}

/** Runs a line of the shell in a terminal of 80 x 24 and answers what stands on it at the end. */
async function inTerminal(line: string, steps: Step[]) {
  const home = mkdtempSync(join(tmpdir(), "lunafold-terminal-test-"));
  homes.push(home);
  const env = {
    PATH: `${dirname(process.execPath)}:/usr/bin:/bin`,
    HOME: home,
    TERM: "xterm-256color",
    LANG: "en_US.UTF-8",
    PS1: "$ ",
    PROGRAM: join(here, "program.ts"),
    NODE_OPTIONS: "--experimental-transform-types --disable-warning=ExperimentalWarning",
  };
  const child = spawn("python3", [join(here, "person.py")], { stdio: ["pipe", "pipe", "inherit"] });
  // Not `sh`: on Ubuntu that is dash, which reads no further in its line after a Ctrl-C that the program under it took.
  child.stdin.end(JSON.stringify({ argv: ["bash", "-c", line], env, columns: 80, rows: 24, seconds: 40, steps }));
  let answer = "";
  for await (const data of child.stdout.setEncoding("utf8")) answer += data;
  const { pieces, status } = JSON.parse(answer) as { pieces: string[]; status: number };
  const screen = new Screen(80, 24);
  pieces.forEach((text, i) => {
    screen.feed(text);
    if (i === pieces.length - 1) return;
    steps[i]?.see?.(screen);
    const size = steps[i]?.size;
    if (size !== undefined) screen.resize(...size);
  });
  /** The state of the terminal that the line kept. `pendin` is no setting: the system notes there that input may wait. */
  const kept = (name: string) => readFileSync(join(home, name), "utf8").replace(/-?\bpendin\b/, "");
  return { screen, status, done: pieces.length - 1, kept };
}

const runThat = (ends = "") => `stty -a >"$HOME/before"; node "$PROGRAM" ${ends}; echo "status $?"; stty -a >"$HOME/after"`;
const UP = "\u001b[A";
const CTRL_C = "\u0003";
const CTRL_D = "\u0004";
const CTRL_Z = "\u001a";

const waitingLine = (screen: Screen, words: string) => expect(screen.window().at(-1)).toMatch(new RegExp(`^ {2}. ${words}$`));
const codeRows = (screen: Screen) => screen.window().filter((row) => /^ {2}[█▀][█▀▄ ]{20,}$/.test(row)).length;
/** The code is whole on the screen, with its waiting line under it. */
const code = (screen: Screen) => {
  expect(codeRows(screen)).toBe(23);
  waitingLine(screen, "Waiting for a phone");
  expect(screen.cursor).toBe(false);
};

describe.skipIf(!python)("a run in a real terminal", () => {
  it.concurrent("hears its keys, follows the window, gives the terminal to a program and takes it back", async () => {
    const steps: Step[] = [
      // None of these is an answer.
      ...["x", UP, "a pasted f\r"].map((send) => ({ after: "Waiting for a key", send })),
      { after: "Waiting for a key", send: "f" },
      { after: "Waiting for a phone", see: code, size: [80, 20] },
      { after: "Make this window larger", see: (screen) => expect(codeRows(screen)).toBe(0), size: [80, 24] },
      { after: "Waiting for a phone", see: code, send: "\r" },
      { after: "cat is ready", see: (screen) => expect(screen.cursor).toBe(true), send: "a line\n" },
      // This ends the program and not the run.
      { after: "a line\r\na line", send: CTRL_C },
      { after: "Waiting for the end", see: (screen) => waitingLine(screen, "Waiting for the end"), send: "\r" },
    ];
    const { screen, done, kept } = await inTerminal(runThat(), steps);
    expect(done).toBe(steps.length);
    expect(screen.all().slice(1)).toEqual([
      "  ✓ The first key: f.",
      "    The second key: enter.",
      "cat is ready",
      "a line",
      "a line",
      "  ✓ The last key: enter.",
      "status 0",
      "",
    ]);
    expect(screen.cursor).toBe(true);
    expect(kept("after")).toBe(kept("before"));
  }, 60_000);

  const start: Step[] = [
    { after: "Waiting for a key", send: "f" },
    { after: "Waiting for a phone", send: "f" },
    { after: "cat is ready", send: CTRL_D },
  ];

  it.concurrent.each<[string, Omit<Step, "after">]>([
    ["Ctrl-C", { send: CTRL_C }],
    ["SIGTERM", { signal: "SIGTERM" }],
    ["SIGHUP", { signal: "SIGHUP" }],
  ])("is as before after %s in the middle of a wait", async (_, how) => {
    const { screen, done, kept } = await inTerminal(runThat(), [...start, { after: "Waiting for the end", ...how }]);
    expect(done).toBe(4);
    expect(screen.all().at(-2)).toBe("status 130");
    expect(screen.all().join()).not.toContain("Waiting");
    expect(screen.cursor).toBe(true);
    expect(kept("after")).toBe(kept("before"));
  }, 60_000);

  it.concurrent("is as before after an error", async () => {
    const { screen, kept } = await inTerminal(runThat("error"), start);
    expect(screen.all().slice(4)).toEqual([
      "  × Something in setup went wrong that should not have.",
      "    Why: an error of its own",
      "    Fix: run the same command again. If it comes back, tell us:",
      "    https://github.com/hazemdawahi/lunafold/issues",
      "status 1",
      "",
    ]);
    expect(screen.cursor).toBe(true);
    expect(kept("after")).toBe(kept("before"));
  }, 60_000);

  it.concurrent("is as before when the process just leaves", async () => {
    const { screen, kept } = await inTerminal(runThat("exit"), start);
    expect(screen.all().slice(4)).toEqual(["status 3", ""]);
    expect(screen.cursor).toBe(true);
    expect(kept("after")).toBe(kept("before"));
  }, 60_000);

  it.concurrent("ends when its window is closed", async () => {
    const { status } = await inTerminal('exec node "$PROGRAM"', [...start, { after: "Waiting for the end", close: true }]);
    expect(status).toBe(130);
  }, 60_000);

  it.concurrent("stops with Ctrl-Z, and fg brings the wait and the keys back", async () => {
    const { screen, done, kept } = await inTerminal("TERM=dumb exec bash --norc --noprofile -i", [
      { after: "$ ", send: 'stty -a >"$HOME/before"; TERM=xterm-256color node "$PROGRAM"\n' },
      { after: "Waiting for a key", send: CTRL_Z },
      { after: "$ ", see: (screen) => expect(screen.cursor).toBe(true), send: 'stty -a >"$HOME/stopped"; fg\n' },
      { after: "Waiting for a key", see: (screen) => expect(screen.cursor).toBe(false), send: "f" },
      ...start.slice(1),
      { after: "Waiting for the end", send: "\r" },
      { after: "$ ", see: (screen) => expect(screen.cursor).toBe(true), send: 'stty -a >"$HOME/after"; exit\n' },
    ]);
    expect(done).toBe(8);
    expect(screen.all()).toEqual(expect.arrayContaining(["  ✓ The first key: f.", "  ✓ The last key: enter."]));
    expect(kept("stopped")).toBe(kept("before"));
    expect(kept("after")).toBe(kept("before"));
  }, 60_000);
});
