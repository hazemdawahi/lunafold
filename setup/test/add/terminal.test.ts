// `npx lunafold add` as a process of its own, with setup's real screen, keys and end. ssh and the installed lunafold are
// stand-ins; the home, its lock and its record are real files of the test. No server, no account.
import { spawn, spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { Screen } from "../terminal/screen.ts";
import { HUB, IMAGE, KEY, World } from "./world.ts";

const here = import.meta.dirname;
const repo = resolve(here, "../../..");
const python = spawnSync("python3", ["-c", "import pty"]).status === 0;
const CTRL_C = "\u0003";
const FROM = ["--dev", repo, "--image", IMAGE];

let home: string;
const at = (...path: string[]) => join(home, ...path);
const read = (name: string) => (existsSync(at(name)) ? readFileSync(at(name), "utf8") : "");
const calls = (name: string) => read(`${name}.log`).trim().split("\n").filter(Boolean);

/**
 * `now` holds the state that the look and the hub tell of: 1 before the install, 2 after it. A file `password` lets ssh ask
 * once, and `slow` keeps the install at Docker.
 */
const SSH = `echo "$*" >> "$HOME/ssh.log"
for last; do :; done
case "$*" in
  -G*) printf 'hostname 203.0.113.7\\nport 22\\n'; exit ;;
  '-O exit'*) exit ;;
esac
if [ "$last" = true ]; then
  [ -e "$HOME/password" ] || exit 0
  case "$*" in *BatchMode=yes*) echo 'sam@build-box: Permission denied (password).' >&2; exit 255 ;; esac
  stty -echo < /dev/tty; printf "sam@build-box's password: " > /dev/tty
  read -r typed < /dev/tty; stty echo < /dev/tty
  echo "$typed" > "$HOME/typed-password"
  exit 0
fi
if [ "$last" = 'sh -s -- look' ]; then
  cat > /dev/null
  printf 'gpu_state=none\\ngpu_needs=\\ngpu_line=No GPU.\\n'
  exit
fi
case $last in
  *'runner keys') echo 'Welcome to Ubuntu!'; echo '{"v":1,"day":"DAY","seal":"SEAL","hostname":"web-1"}'; exit ;;
  *'runner trust') cat > "$HOME/list"; echo '{"ok":true}'; exit ;;
esac
case $(tail -n 1) in
  *--check*) cat "$HOME/look-$(cat "$HOME/now")" ;;
  *)
    echo install >> "$HOME/ssh.log"
    echo step=docker
    if [ -e "$HOME/slow" ]; then exec sleep 30; fi
    printf 'step=image\\nstep=files\\nstep=start\\n'
    echo 2 > "$HOME/now"
    echo outcome=done ;;
esac`;
const LUNAFOLD = `echo "$*" >> "$HOME/lunafold.log"
case "$*" in
  'add --hub') cat "$HOME/hub-$(cat "$HOME/now")"; exit $(cat "$HOME/hub-status") ;;
  'trust server')
    cat > "$HOME/asked"
    if [ -e "$HOME/finger" ]; then
      printf 'Your password for a yes: ' >&2
      read -r typed < /dev/tty
      echo "$typed" > "$HOME/typed-yes"
    fi
    echo '{"ok":true,"deviceId":"dev_1","name":"build-box","files":true,"send":{"workspace":"dep_1","device":"dev_1","list":{"text":"LIST"}}}' ;;
  'agent login'*)
    printf %s "$LUNAFOLD_SSH_SOCKET" > "$HOME/socket"
    printf 'Paste the code of your sign-in: '
    read -r typed
    echo "$typed" > "$HOME/typed-code" ;;
esac`;

const program = (path: string, body: string) => {
  mkdirSync(dirname(at(path)), { recursive: true });
  writeFileSync(at(path), `#!/bin/sh\n${body}\n`, { mode: 0o755 });
};
const hubSays = (now: 1 | 2, answer: unknown, status = 0) => {
  writeFileSync(at(`hub-${now}`), JSON.stringify(answer));
  writeFileSync(at("hub-status"), String(status));
};

beforeEach(() => {
  // Short: the path of the shared connection has to fit.
  home = realpathSync(mkdtempSync("/tmp/lfadd-"));
  program("bin/ssh", SSH);
  program(".lunafold/bin/lunafold", LUNAFOLD);
  writeFileSync(at(".lunafold/config.json"), "{}");
  writeFileSync(at("now"), "1");
  const w = new World();
  writeFileSync(at("look-1"), w.server.look());
  Object.assign(w.server.facts, { docker: "sudo", image: "yes", container: "running", files: "yes", volumes: "yes", version: "0.2.0", who: "connected", device: "dev_1" });
  writeFileSync(at("look-2"), w.server.look());
  hubSays(1, { hub: HUB, connects: ["server", "line"], folder: { projects: 31, bytes: 2_100_000_000 } });
  hubSays(2, { hub: HUB, connects: ["server"], folder: { projects: 31, bytes: 2_100_000_000 }, servers: [{ deviceId: "dev_1", name: "build-box", state: "ready" }] });
});
afterEach(() => rmSync(home, { recursive: true, force: true }));

const environment = (more: Record<string, string> = {}): Record<string, string> => ({
  PATH: `${at("bin")}:${dirname(process.execPath)}:/usr/bin:/bin`,
  HOME: home,
  TERM: "xterm-256color",
  LANG: "en_US.UTF-8",
  // As in every test from before the switches (config.md §3, launch.md §2).
  LUNAFOLD_SESSIONS: "on",
  LUNAFOLD_TEST_HOOKS: "1",
  LUNAFOLD_AWAKE: "all",
  NODE_OPTIONS: "--experimental-transform-types --disable-warning=ExperimentalWarning",
  ...more,
});
const argv = (args: string[]) => [process.execPath, join(here, "program.ts"), "add", ...args];

/** Without a terminal, as a coding agent runs it. */
function piped(args: string[], env: Record<string, string> = environment()) {
  const [node = "", ...rest] = argv(args);
  const { status, stdout, stderr } = spawnSync(node, rest, { env, cwd: home, encoding: "utf8", timeout: 30_000 });
  return { status, stdout, stderr };
}

/** In a terminal of 80 x 24, with a person who types. */
async function inTerminal(args: string[], steps: { after: string; send?: string }[], more: Record<string, string> = {}) {
  const child = spawn("python3", [join(here, "../terminal/person.py")], { cwd: home, stdio: ["pipe", "pipe", "inherit"] });
  child.stdin.end(JSON.stringify({ argv: argv(args), env: environment(more), columns: 80, rows: 24, seconds: 40, steps }));
  let answer = "";
  for await (const data of child.stdout.setEncoding("utf8")) answer += data;
  const { pieces, status } = JSON.parse(answer) as { pieces: string[]; status: number };
  const screen = new Screen(80, 24);
  for (const text of pieces) screen.feed(text);
  return { status, done: pieces.length - 1, lines: screen.window().map((line) => line.trimEnd()), all: pieces.join("") };
}

/** Nothing of a run is left: no lock, and the shared connection was closed. */
const clean = () => {
  expect(existsSync(at(".lunafold/setup.lock"))).toBe(false);
  expect(calls("ssh").at(-1)).toMatch(/^-O exit -o ControlPath=".*\/\.lunafold\/ssh\/\w+" -- sam@build-box$/);
};

describe("what is older or not there yet: one line, one command, and no ssh before it", () => {
  const AGAIN = "\n    `npx lunafold init`\n";
  it.each([
    ["a computer that is not set up", () => rmSync(at(".lunafold"), { recursive: true }), "This computer is not connected to a hub yet. Run this first:"],
    ["an older hub", () => hubSays(1, { error: { code: "hub_too_old", message: "old" } }, 1), "Your hub is an older version. Run this, then add the server again:"],
    ["an older lunafold", () => hubSays(1, "", 2), "Lunafold on this computer is an older version. Run this, then add the server again:"],
  ])("%s", (_, set, line) => {
    set();
    const { status, stdout, stderr } = piped(["sam@build-box", ...FROM]);
    expect({ status, stderr }).toEqual({ status: 1, stderr: `  × ${line}\n` });
    expect(stdout).toBe(`    Asking your hub, a few seconds${AGAIN}`);
    expect(calls("ssh")).toEqual([]);
    expect(existsSync(at(".lunafold/setup.lock"))).toBe(false);
  });
});

it("stops where the hub has no room for one more server, before any change there", () => {
  hubSays(1, { hub: HUB, connects: [], folder: { projects: 31, bytes: 2_100_000_000 }, servers: Array.from({ length: 16 }, (_, n) => ({ deviceId: `dev_9${n}`, name: `attic ${n}`, state: "ready" })) });
  const { status, stderr } = piped(["sam@build-box", "--yes", ...FROM]);
  expect(status).toBe(1);
  expect(stderr).toBe("  × Your hub did not take this server: it has 16 servers. Remove one first.\n");
  expect(calls("lunafold").filter((call) => call !== "add --hub")).toEqual([]);
  expect(calls("ssh")).not.toContain("install");
  expect(calls("ssh").filter((call) => call.endsWith("sh -s"))).toHaveLength(1);
  expect(existsSync(at(".lunafold/setup-state.json"))).toBe(false);
  clean();
});

it("shows its help on stdout, and what is wrong with a command line on stderr", () => {
  expect(piped(["--help"])).toMatchObject({ status: 0, stderr: "", stdout: expect.stringContaining("--dev <repo>") });
  expect(piped(["a b"])).toEqual({ status: 2, stdout: "", stderr: "That is not an address of a server. It looks like user@server.\n" });
});

it("starts no ssh of a project", () => {
  writeFileSync(at(".lunafold/setup-state.json"), JSON.stringify({ version: 1, folder: { path: at("dev"), name: "dev" }, done: {} }));
  program("dev/tools/ssh", 'echo wrong >> "$HOME/wrong"');
  const env = environment();
  const { status } = piped(["sam@build-box", "--yes", ...FROM], { ...env, PATH: `${at("dev/tools")}:${env.PATH}` });
  expect([status, existsSync(at("wrong"))]).toEqual([0, false]);
});

it("without sessions of our own it knows no --key and opens no sign-in, also for a coding agent", () => {
  const { LUNAFOLD_SESSIONS: _, ...env } = environment();
  expect(piped(["sam@build-box", "--key", ...FROM], env)).toEqual({
    status: 2,
    stdout: "",
    stderr: "Unknown option '--key'. This shows every option: npx lunafold add --help\n",
  });
  expect(calls("lunafold")).toEqual([]);
  const { status, stdout, stderr } = piped(["sam@build-box", "--yes", ...FROM], env);
  expect([status, stderr]).toEqual([0, ""]);
  expect(stdout).toMatch(/Full moon: build-box is connected, in \d+ s\.\n {2}Your projects are on their way there\.\n {2}To see all your computers and servers:\n +`?lunafold machines`?\n$/);
  expect(stdout).not.toMatch(/sign|session|reply|Claude/i);
  expect(calls("lunafold").filter((call) => call.startsWith("agent"))).toEqual([]);
  expect(JSON.parse(read(".lunafold/setup-state.json")).own).not.toHaveProperty("signIn");
  clean();
});

describe.skipIf(!python)("in a terminal", () => {
  it("adds a server: ssh asks once, one agreement, the sign-in through the same connection, and the record of init", async () => {
    writeFileSync(at("password"), "");
    writeFileSync(at("finger"), "");
    const { status, done, lines, all } = await inTerminal(
      ["sam@build-box", ...FROM],
      [
        { after: "password: ", send: "hunter2\r" },
        { after: "every change: ", send: "\r" },
        { after: "for a yes: ", send: "a-yes\r" },
        { after: "your sign-in: ", send: "a-code\r" },
      ],
    );
    expect({ status, done }, all).toEqual({ status: 0, done: 4 });
    expect([read("typed-password"), read("typed-code")]).toEqual(["hunter2\n", "a-code\n"]);
    expect(all).not.toContain("hunter2");
    // The program has the terminal for its question, and what the two sides tell each other goes past it.
    expect(read("typed-yes")).toBe("a-yes\n");
    expect(JSON.parse(read("asked"))).toMatchObject({ server: { v: 1, day: "DAY", seal: "SEAL" }, name: "build-box" });
    expect(JSON.parse(read("list"))).toEqual({ workspace: "dep_1", device: "dev_1", list: { text: "LIST" } });
    expect(all).not.toMatch(/DAY|SEAL|LIST|dep_1/);
    const text = lines.join("\n");
    expect(text).toContain("  ✓ build-box is connected to your hub.\n\n  Sign in to Claude on build-box\n");
    expect(text).toMatch(/\n {2}○ ● {2}Full moon: build-box is connected, in \d+ s\.\n {2}Your projects are on their way there\.\n {2}To see all your computers and servers:\n +`?lunafold machines`?\n/);
    expect(text).not.toMatch(/a few seconds|This takes/);
    clean();
    // One connection for all of it.
    const socket = read("socket");
    expect(socket).toMatch(/\/\.lunafold\/ssh\/\w+$/);
    for (const call of calls("ssh").filter((c) => !c.startsWith("-G") && c !== "install")) expect(call).toContain(`ControlPath="${socket}"`);
    expect(JSON.parse(read(".lunafold/setup-state.json"))).toMatchObject({
      version: 1,
      machine: { provider: "own", name: "build-box" },
      own: { mode: "ssh", host: "sam@build-box", image: IMAGE, signIn: "confirmed", onlineAt: expect.any(Number) },
      done: { machineSecrets: expect.any(Number) },
    });
  });

  it.each([
    ["at the question", [], [{ after: "every change: ", send: CTRL_C }], "Stopped. Nothing changed on build-box. The same command starts again."],
    ["while a key is pasted, which does not show", ["--key", "--yes"], [{ after: "not show: ", send: `${KEY.slice(0, 20)}${CTRL_C}` }], "Stopped. Nothing changed on build-box. The same command starts again."],
    ["while Docker is set up", ["--yes"], [{ after: "Setting up Docker", send: CTRL_C }], "Stopped here. What has begun on build-box goes on there. The same command shows how it ended."],
    ["while the agent signs in", ["--yes"], [{ after: "your sign-in: ", send: CTRL_C }], "Stopped. build-box is connected to your hub. The same command does the rest."],
  ])("ends at Ctrl-C %s, with add's words", async (where, args, steps, words) => {
    if (where.startsWith("while Docker")) writeFileSync(at("slow"), "");
    const { status, lines, all } = await inTerminal(["sam@build-box", ...args, ...FROM], steps);
    expect(status, all).toBe(130);
    const text = lines.join(" ").replace(/\s+/g, " ").trim();
    expect(text.endsWith(`× ${words}`), text).toBe(true);
    expect(all).not.toContain("Re-run setup");
    expect(all).not.toContain(KEY.slice(0, 20));
    clean();
    expect(readdirSync(at(".lunafold"))).not.toContain("setup.lock");
  });
});
