// Stand-ins on the instances' PATH. `claude` answers only `--version` and `auth` (fake-claude-auth.sh: the binaries ask
// for its status, and `lunafold agent login` runs its sign-in; sessions run the fake ACP agent), so the real Claude Code
// never runs. `npm` always fails: E2E never installs agent tools or Claude Code versions (machine.md §1.7, agents.md
// §5). `ssh` and `docker` reach no other machine: they stand for the server of a runner on this one (values.md §3.3, and
// data.md §6.2 for big files).
// Every call is logged, so tests can prove it.
import { execFileSync } from "node:child_process";
import { chmodSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { delimiter, join } from "node:path";
import { E2E_ROOT, program, WINDOWS } from "./paths.ts";

/** Reported by the stand-in claude on both instances, so the runner's version alignment has nothing to install. */
export const STUB_CLAUDE_VERSION = "2.1.347";

/** The code its `auth login` takes, and what the file of the login it then makes holds (fake-claude-auth.sh). */
export const FAKE_CODE = "fake-code";
export const FAKE_LOGIN = "login-of-the-claude-stand-in";

/**
 * Set to the `lunafold` binary in the environment of `lunafold claude` only: the stand-in then plays the claude TUI.
 * Like claude it writes `$CLAUDE_CONFIG_DIR/sessions/<pid>.json` (the live-session registry the daemon reads) and runs
 * the SessionStart hook (the hook's parent is the TUI process, agents.md §4.1); it adds its pid to
 * `$TMPDIR/fake-tui.pids` and idles until it is stopped.
 */
export const FAKE_TUI_ENV = "LUNAFOLD_E2E_FAKE_TUI";
export const FAKE_TUI_PIDS = "fake-tui.pids";
/**
 * Set to a file path next to FAKE_TUI_ENV: the stand-in TUI then ignores SIGTERM, so stopping it takes the wrapper's
 * agentExitWaitMs until its SIGKILL, and it adds a line to that file at each SIGTERM.
 */
export const FAKE_TUI_SLOW_STOP_ENV = "LUNAFOLD_E2E_FAKE_TUI_SLOW_STOP";

/**
 * The `lunafold` binary and a runner's LUNAFOLD_DATA, in the environment of a command that asks that runner's server over
 * ssh: `ssh ... <host> "sh -s"` (sshArgs) runs its script here, and `docker exec <container> lunafold ...` runs that
 * binary there.
 */
export const SERVER_BIN_ENV = "LUNAFOLD_E2E_SERVER_BIN";
export const SERVER_DATA_ENV = "LUNAFOLD_E2E_SERVER_DATA";
/** How `lunafold` runs a script on a server: ssh gives it nothing of the owner's (D-359). */
export const sshArgs = (host: string): string => `-T -a -k -x -o ClearAllForwardings=yes -o RemoteCommand=none -- ${host} sh -s`;

export interface StubCall {
  at: number;
  tool: "claude" | "npm" | "ssh" | "docker";
  args: string;
}

export interface Stubs {
  binDir: string;
  logFile: string;
  claude: string;
  npm: string;
  calls(): StubCall[];
}

export function writeStubs(dir: string): Stubs {
  const binDir = join(dir, "bin");
  mkdirSync(binDir, { recursive: true });
  const logFile = join(dir, "stub-calls.log");
  writeFileSync(logFile, "");
  if (WINDOWS) {
    // No program there starts a shell script by its name: claude and npm are two small programs, and nothing is logged.
    return writeStubPrograms(binDir);
  }
  if (logFile.includes("'")) throw new Error("stub log path must not contain a single quote");
  const log = (tool: string): string => `printf '%s\\t${tool}\\t%s\\n' "$(date +%s)" "$*" >> '${logFile}'`;
  const claude = join(binDir, "claude");
  writeFileSync(
    claude,
    [
      "#!/bin/sh",
      "# Lunafold E2E stand-in for the claude CLI (never the real one).",
      readFileSync(join(E2E_ROOT, "src", "fake-claude-auth.sh"), "utf8"),
      log("claude"),
      'case "$1" in',
      `  --version|-v) echo "${STUB_CLAUDE_VERSION} (Claude Code)"; exit 0 ;;`,
      '  auth) shift; fake_claude_auth "$@"; exit ;;',
      "esac",
      `if [ -n "$${FAKE_TUI_ENV}" ]; then`,
      '  sid=""; prev=""',
      '  for a in "$@"; do',
      '    case "$prev" in -r|--resume) sid="$a" ;; esac',
      '    case "$a" in --resume=*) sid="${a#--resume=}" ;; esac',
      '    prev="$a"',
      "  done",
      `  echo "$$" >> "$TMPDIR/${FAKE_TUI_PIDS}"`,
      '  mkdir -p "$CLAUDE_CONFIG_DIR/sessions"',
      '  printf \'{"pid":%s,"sessionId":"%s","cwd":"%s","entrypoint":"cli"}\\n\' "$$" "$sid" "$PWD" > "$CLAUDE_CONFIG_DIR/sessions/$$.json"',
      "  sleep 1",
      '  printf \'{"session_id":"%s","cwd":"%s","source":"resume","hook_event_name":"SessionStart"}\\n\' "$sid" "$PWD" > "$TMPDIR/fake-tui-$$.json"',
      `  "$${FAKE_TUI_ENV}" hook SessionStart < "$TMPDIR/fake-tui-$$.json"`,
      '  rm -f "$TMPDIR/fake-tui-$$.json"',
      '  echo "lunafold e2e: fake claude TUI on session $sid"',
      `  if [ -n "$${FAKE_TUI_SLOW_STOP_ENV}" ]; then`,
      `    trap 'echo term >> "$${FAKE_TUI_SLOW_STOP_ENV}"' TERM`,
      "    while :; do sleep 1 & wait $!; done",
      "  fi",
      "  exec sleep 600",
      "fi",
      'echo "lunafold e2e: the claude stand-in refuses: $*" >&2',
      "exit 3",
      "",
    ].join("\n"),
  );
  const npm = join(binDir, "npm");
  writeFileSync(
    npm,
    ["#!/bin/sh", "# Lunafold E2E: npm must not run in E2E.", log("npm"), 'echo "lunafold e2e: npm is disabled" >&2', "exit 1", ""].join("\n"),
  );
  const ssh = [
    "#!/bin/sh",
    "# Lunafold E2E stand-in for ssh.",
    log("ssh"),
    `[ "$*" = "${sshArgs("${10}")}" ] && exec /bin/sh -s`,
    "# The way for big files (DataWay in big-files.ts): the runner's end of the pipe, which is all that Lunafold's key opens.",
    'if [ "$# $1 $3" = "3 -F data" ]; then',
    "  at=${2%/*}",
    '  echo $$ >> "$at/pids" || exit 255', // before the look at `cut`: whoever cuts then finds it
    '  [ -e "$at/cut" ] && exit 255',
    '  { read -r bin && read -r data; } < "$at/server" || exit 255',
    '  LUNAFOLD_DATA="$data" exec "$bin" runner data-pipe',
    "fi",
  ];
  writeFileSync(join(binDir, "ssh"), [...ssh, 'echo "lunafold e2e: the ssh stand-in refuses: $*" >&2', "exit 255", ""].join("\n"));
  const docker = [
    "#!/bin/sh",
    "# Lunafold E2E stand-in for docker on a server.",
    log("docker"),
    '[ "$1" = info ] && exit 0',
    `if [ "$1 $3" = "exec lunafold" ] && [ -n "$${SERVER_DATA_ENV}" ]; then`,
    "  shift 3",
    `  LUNAFOLD_DATA="$${SERVER_DATA_ENV}" exec "$${SERVER_BIN_ENV}" "$@"`,
    "fi",
  ];
  writeFileSync(join(binDir, "docker"), [...docker, 'echo "lunafold e2e: the docker stand-in refuses: $*" >&2', "exit 1", ""].join("\n"));
  for (const tool of ["claude", "npm", "ssh", "docker"]) chmodSync(join(binDir, tool), 0o755);
  return {
    binDir,
    logFile,
    claude,
    npm,
    calls: () =>
      readFileSync(logFile, "utf8")
        .split("\n")
        .filter((l) => l !== "")
        .map((l) => {
          const [at, tool, ...rest] = l.split("\t");
          return { at: Number(at), tool: tool as StubCall["tool"], args: rest.join("\t") };
        }),
  };
}

/** The claude and the npm of a PC's day (windows/stand-ins), as programs of this system in `binDir`. */
export function writeStubPrograms(binDir: string): Stubs {
  mkdirSync(binDir, { recursive: true });
  const at = (name: string): string => join(binDir, program(name));
  for (const name of ["claude", "npm"]) {
    execFileSync("go", ["build", "-o", at(name), `./${name}`], { cwd: join(E2E_ROOT, "windows", "stand-ins"), stdio: ["ignore", "ignore", "pipe"] });
  }
  return { binDir, logFile: "", claude: at("claude"), npm: at("npm"), calls: () => [] };
}

/** PATH for an instance: the stand-ins first, then only system directories (no user tools, no real claude or npm), and git's. */
export function instancePath(stubs: Stubs): string {
  if (WINDOWS) {
    const windir = process.env.SystemRoot ?? "C:\\Windows";
    return [stubs.binDir, join(windir, "System32"), windir, join(windir, "System32", "WindowsPowerShell", "v1.0"), "C:\\Program Files\\Git\\cmd"].join(delimiter);
  }
  return [stubs.binDir, "/usr/bin", "/bin", "/usr/sbin", "/sbin"].join(":");
}
