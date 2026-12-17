// Stand-ins on the instances' PATH. `claude` answers only `--version` and `auth status` (the binaries probe them;
// sessions run the fake ACP agent), so the real Claude Code never runs. `npm` always fails: E2E never installs agent
// tools or Claude Code versions (machine.md §1.7, agents.md §5). Every call is logged, so tests can prove it.
import { chmodSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

/** Reported by the stand-in claude on both instances, so the runner's version alignment has nothing to install. */
export const STUB_CLAUDE_VERSION = "2.1.347";

export interface StubCall {
  at: number;
  tool: "claude" | "npm";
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
  if (logFile.includes("'")) throw new Error("stub log path must not contain a single quote");
  const log = (tool: string): string => `printf '%s\\t${tool}\\t%s\\n' "$(date +%s)" "$*" >> '${logFile}'`;
  const claude = join(binDir, "claude");
  writeFileSync(
    claude,
    [
      "#!/bin/sh",
      "# Lunafold E2E stand-in for the claude CLI (never the real one).",
      log("claude"),
      'case "$1" in',
      `  --version|-v) echo "${STUB_CLAUDE_VERSION} (Claude Code)"; exit 0 ;;`,
      '  auth) if [ "$2" = status ]; then',
      '      if [ -n "$CLAUDE_CODE_OAUTH_TOKEN" ]; then m=oauth_token; elif [ -n "$ANTHROPIC_API_KEY" ]; then m=api_key; else m=claude.ai; fi',
      '      printf \'{"loggedIn":true,"authMethod":"%s","apiProvider":"firstParty"}\\n\' "$m"; exit 0',
      "    fi ;;",
      "esac",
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
  chmodSync(claude, 0o755);
  chmodSync(npm, 0o755);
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

/** PATH for an instance: the stand-ins first, then only system directories (no user tools, no real claude or npm). */
export function instancePath(stubs: Stubs): string {
  return [stubs.binDir, "/usr/bin", "/bin", "/usr/sbin", "/sbin"].join(":");
}
